package component

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.temporal.io/sdk/client"
	"opencsg.com/csghub-server/builder/git"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/temporal"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	ss_type "opencsg.com/csghub-server/common/types/sensitive"
	servercomponent "opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/moderation/checker"
	wfCommon "opencsg.com/csghub-server/moderation/workflow/common"
)

type repoComponentImpl struct {
	revisions        *database.RepoModerationStore
	checker          ss_type.SensitiveChecker
	rs               database.RepoStore
	rfs              database.RepoFileStore
	rfcs             database.RepoFileCheckStore
	whitelistRule    database.RepositoryFileCheckRuleStore
	git              gitserver.GitServer
	concurrencyLimit int
	config           *config.Config
	// syncAgentTemplateSensitiveCheck mirrors a repository's sensitive check status onto the
	// agent template it manages, so agents can be created once the check is skipped or passed.
	syncAgentTemplateSensitiveCheck func(ctx context.Context, repo *database.Repository) error
}

func NewRepoComponent(cfg *config.Config) (RepoComponent, error) {
	return NewRepoComponentForCheck(cfg, nil)
}

func NewRepoComponentForCheck(cfg *config.Config, repo *database.Repository) (RepoComponent, error) {
	return newRepoComponentForCheck(cfg, repo)
}

func newRepoChecker(cfg *config.Config) (*repoComponentImpl, error) {
	return newRepoComponentForCheck(cfg, nil)
}

func newRepoComponentForCheck(cfg *config.Config, repo *database.Repository) (*repoComponentImpl, error) {
	c := &repoComponentImpl{checker: checker.Initial(cfg)}
	gs, err := git.NewGitServer(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create git server for sensitive component: %w", err)
	}
	c.rs, c.rfs = checkStores(repo)
	c.revisions = database.NewRepoModerationStore(database.GetDB())
	c.rfcs = database.NewRepoFileCheckStore()
	c.whitelistRule = database.NewRepositoryFileCheckRuleStore()
	c.git = gs
	c.concurrencyLimit = cfg.Moderation.RepoFileCheckConcurrency
	c.config = cfg
	c.syncAgentTemplateSensitiveCheck = func(ctx context.Context, repo *database.Repository) error {
		return servercomponent.SyncAgentTemplateSensitiveCheckResult(ctx, repo, database.NewAgentTemplateStore(), database.NewRepoFileCheckStore())
	}
	return c, nil
}

type CheckOption struct {
	ForceCheck bool
	// NotCheckFileExts []string
	// ImageFileExts    []string
	LastRepoFileID int64
	BatchSize      int64
	// MaxConcurrent  int
}

var errUploadRetryDeferred = errors.New("automatic upload retry deferred")

type RepoFullCheckRequest types.RepoModerationRequest

func (c *repoComponentImpl) GetRepo(ctx context.Context, repoType types.RepositoryType, namespace string, name string) (*database.Repository, error) {
	return c.rs.FindByPath(ctx, repoType, namespace, name)
}

func (c *repoComponentImpl) UpdateRepoSensitiveCheckStatus(ctx context.Context, repoId int64, status types.SensitiveCheckStatus) error {
	return c.rs.UpdateRepoSensitiveCheckStatus(ctx, repoId, status)
}

func (c *repoComponentImpl) SkipSensitiveCheckForWhiteList(ctx context.Context, req RepoFullCheckRequest) (bool, error) {
	exists, err := c.whitelistRule.Exists(ctx, database.RuleTypeNamespace, req.Namespace)
	if err != nil {
		return false, fmt.Errorf("failed to check namespace in white list: %w", err)
	}

	if exists {
		repo, err := c.GetRepo(ctx, req.RepoType, req.Namespace, req.Name)
		if err != nil {
			return false, fmt.Errorf("failed to get repo for skip sensitive check, namespace: %s, name: %s, error: %w", req.Namespace, req.Name, err)
		}
		err = c.markWhitelisted(ctx, repo, req.Automatic)
		if errors.Is(err, errUploadRetryDeferred) {
			return true, nil
		}
		if err != nil {
			return false, fmt.Errorf("failed to update repo sensitive check status to skip, repo_id: %d, error: %w", repo.ID, err)
		}
		repo.SensitiveCheckStatus = types.SensitiveCheckSkip
		if c.syncAgentTemplateSensitiveCheck != nil {
			// The template keeps the Pending status written by the push callback until it is synced.
			if err := c.syncAgentTemplateSensitiveCheck(ctx, repo); err != nil {
				slog.WarnContext(ctx, "failed to sync agent template sensitive check skip status", slog.String("repo_path", repo.Path), slog.Any("error", err))
			}
		}
		slog.InfoContext(ctx, "namespace in white list, skip repo full check", slog.String("namespace", req.Namespace),
			slog.String("name", req.Name),
			slog.Int64("repo_id", repo.ID))
		return true, nil
	}
	return false, nil
}

func (c *repoComponentImpl) RepoFullCheck(ctx context.Context, req RepoFullCheckRequest) (*types.RepoFullCheckResult, error) {
	skipped, err := c.SkipSensitiveCheckForWhiteList(ctx, req)
	if err != nil {
		return nil, err
	}
	if skipped {
		return &types.RepoFullCheckResult{
			Skipped: true,
		}, nil
	}

	workflowOptions := client.StartWorkflowOptions{TaskQueue: wfCommon.RepoFullCheckQueue}
	review, err := c.prepareUploadWorkflow(ctx, req, &workflowOptions)
	if errors.Is(err, errUploadRetryDeferred) {
		return &types.RepoFullCheckResult{Skipped: true}, nil
	}
	if err != nil {
		return nil, err
	}
	workflowClient := temporal.GetClient()
	if review != nil && review.Version != "" {
		we, err := workflowClient.ExecuteWorkflow(context.Background(), workflowOptions, wfCommon.RepoFullCheckWorkflow,
			wfCommon.Repo{
				UploadCheck: review,
				Namespace:   req.Namespace,
				Name:        req.Name,
				RepoType:    req.RepoType,
			}, c.config)
		if err != nil {
			return nil, fmt.Errorf("failed to start repository moderation workflow: %w", err)
		}
		WorkflowID := we.GetID()
		slog.InfoContext(ctx, "start repository moderation workflow",
			slog.String("namespace", req.Namespace),
			slog.String("name", req.Name),
			slog.String("workflow_id", WorkflowID))
		return &types.RepoFullCheckResult{
			Skipped:    false,
			WorkflowID: WorkflowID,
		}, nil
	}

	repo, err := c.GetRepo(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	if req.Branch != "" && req.Branch != repo.DefaultBranch {
		return &types.RepoFullCheckResult{Skipped: true}, nil
	}
	req.Branch = repo.DefaultBranch
	base, err := c.revisions.Claim(ctx, repo.ID, req.Branch)
	if err != nil {
		return nil, err
	}
	job := wfCommon.RepoRevision{Request: types.RepoModerationRequest(req), RepoID: repo.ID, Generation: base.Generation, BaseBranch: base.Branch, BaseRevision: base.Revision}
	we, err := workflowClient.ExecuteWorkflow(ctx, workflowOptions, wfCommon.RepoRevisionWorkflowName, job)
	if err != nil {
		abortErr := abortModeration(ctx, c.revisions, revisionSnapshot(job))
		return nil, fmt.Errorf("failed to start repository moderation workflow: %w", errors.Join(err, abortErr))
	}

	WorkflowID := we.GetID()
	slog.InfoContext(ctx, "start repository moderation workflow",
		slog.String("namespace", req.Namespace),
		slog.String("name", req.Name),
		slog.String("workflow_id", WorkflowID))
	return &types.RepoFullCheckResult{
		Skipped:    false,
		WorkflowID: WorkflowID,
	}, nil
}

func (c *repoComponentImpl) CheckRepoFiles(ctx context.Context, repoID int64, options CheckOption) error {
	if options.BatchSize == 0 {
		options.BatchSize = 10
	}
	for {
		var files []*database.RepositoryFile
		var err error
		if options.ForceCheck {
			files, err = c.rfs.BatchGet(ctx, repoID, options.LastRepoFileID, options.BatchSize)
		} else {
			files, err = c.rfs.BatchGetUnchcked(ctx, repoID, options.LastRepoFileID, options.BatchSize)
		}

		if err != nil {
			return fmt.Errorf("failed to get repo files,repoID: %d, lastRepoFileID: %d, error: %w", repoID, options.LastRepoFileID, err)
		}

		// process files in parallel
		var wg sync.WaitGroup
		// Limit concurrency to avoid overwhelming system resources.
		guard := make(chan struct{}, c.concurrencyLimit)

		for _, file := range files {
			wg.Add(1)
			guard <- struct{}{} // will block if guard channel is full
			go func(f *database.RepositoryFile) {
				defer wg.Done()
				c.processFile(ctx, f)
				<-guard // release a spot
			}(file)
		}
		wg.Wait()

		count := len(files)
		if count < int(options.BatchSize) {
			break
		}

		options.LastRepoFileID = files[count-1].ID
	}

	return nil
}

func (c *repoComponentImpl) checkFileContent(ctx context.Context, file *database.RepositoryFile, revision string) (types.SensitiveCheckStatus, string) {
	reader := NewRepoFileContentReader(ctx, file, c.git)
	reader.revision = revision
	defer reader.Close()
	fc := checker.GetFileChecker(file.FileType, file.Path, file.LfsRelativePath)
	// Datasets (even public ones) require authentication to access their files,
	// so the Aliyun moderation service cannot fetch them via the download URL
	// (it gets a 401). Therefore we only pass the Reader so that
	// ImageFileChecker checks image content by stream (upload to S3 +
	// presigned URL).
	return fc.Run(ctx, checker.FileCheckContext{Reader: reader})
}

func (c *repoComponentImpl) processFile(ctx context.Context, file *database.RepositoryFile) {
	status, msg := c.checkFileContent(ctx, file, "")
	if status == types.SensitiveCheckException {
		slog.ErrorContext(ctx, "failed to check repo file content", slog.Int64("repo_id", file.RepositoryID), slog.Int64("repo_file_id", file.ID), slog.String("file", file.Path),
			slog.String("err", msg))
	}

	err := c.saveCheckResult(ctx, file, status, msg)
	if err != nil {
		slog.ErrorContext(ctx, "save check result failed", slog.Any("error", err))
	}
}

func (c *repoComponentImpl) saveCheckResult(ctx context.Context, file *database.RepositoryFile, status types.SensitiveCheckStatus, msg string) error {
	fcr := &database.RepositoryFileCheck{
		RepoFileID: file.ID,
		Status:     status,
		Message:    msg,
		CreatedAt:  time.Time{},
	}

	fail := status == types.SensitiveCheckFail
	if fail {
		// TODO: public a sensitive check status event to message queue
		// set repository to private and set sensitive_check_status to fail
		file.Repository.Private = true
		file.Repository.SensitiveCheckStatus = types.SensitiveCheckFail
		// Moderation temporarily hides content without cancelling an owner's publication request.
		if err := c.rs.UpdateRepoSensitiveCheckStatus(ctx, file.Repository.ID, types.SensitiveCheckFail); err != nil {
			slog.ErrorContext(ctx, "failed to update repo sensitive check status", slog.Any("repository_id", file.Repository.ID),
				slog.Int64("repository_file_id", file.ID), slog.String("path", file.Path),
				slog.Any("error", err))
		}
		slog.InfoContext(ctx, "detect sensitive file content, set repository to private",
			slog.String("path", file.Path), slog.Int64("repository_file_id", file.ID),
			slog.Any("repository_id", file.Repository.ID))
	}

	// create repository file check record
	err := c.rfcs.Upsert(ctx, *fcr)
	if err != nil {
		slog.ErrorContext(ctx, "failed to create or update repository file check record", slog.Any("error", err),
			slog.String("path", file.Path), slog.Int64("repo_file_id", file.ID))
	}
	return err
}

func (cc *repoComponentImpl) CheckRequestV2(ctx context.Context, req types.SensitiveRequestV2) (bool, error) {
	fields := req.GetSensitiveFields()
	for _, field := range fields {
		pass, err := checker.Current(cc.checker).PassTextCheck(ctx, field.Scenario, field.Value())
		if err != nil {
			slog.ErrorContext(ctx, "fail to check request sensitivity", slog.String("field", field.Name), slog.Any("error", err))
			return false, fmt.Errorf("fail to check '%s' sensitivity, error: %w", field.Name, err)
		}
		if pass.IsSensitive {
			slog.ErrorContext(ctx, "found sensitive words in request", slog.String("field", field.Name))
			return false, errors.New("found sensitive words in field: " + field.Name)
		}
	}
	return true, nil
}

func (c *repoComponentImpl) GetNamespaceWhiteList(ctx context.Context) ([]string, error) {
	namespaceWhiteList, err := c.whitelistRule.ListByRuleType(ctx, database.RuleTypeNamespace)
	if err != nil {
		return nil, err
	}
	patterns := make([]string, len(namespaceWhiteList))
	for i := range len(namespaceWhiteList) {
		patterns[i] = namespaceWhiteList[i].Pattern
	}
	return patterns, nil
}
