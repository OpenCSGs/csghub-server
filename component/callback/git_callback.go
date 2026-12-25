package callback

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"opencsg.com/csghub-server/builder/moderationpolicy"
	"path"
	"slices"
	"strings"
	"time"

	"opencsg.com/csghub-server/builder/git"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/s3"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/component"
)

type GitCallbackComponent interface {
	PublishedPush(ctx context.Context, pub types.PublishedPackage) (*types.GiteaCallbackPushReq, error)
	ReconcilePublishedAgent(ctx context.Context, publication types.PublishedPackage) error
	SyncPublishedPackage(ctx context.Context, publication types.PublishedPackage) error
	SetRepoVisibility(yes bool)
	WatchSpaceChange(ctx context.Context, req *types.GiteaCallbackPushReq) error
	WatchAgentChange(ctx context.Context, req *types.GiteaCallbackPushReq) error
	WatchRepoRelation(ctx context.Context, req *types.GiteaCallbackPushReq) error
	GenSyncVersion(ctx context.Context, req *types.GiteaCallbackPushReq) error
	SetRepoUpdateTime(ctx context.Context, req *types.GiteaCallbackPushReq) error
	UpdateRepoInfos(ctx context.Context, req *types.GiteaCallbackPushReq) error
	SensitiveCheck(ctx context.Context, req *types.GiteaCallbackPushReq) error
	MCPScan(ctx context.Context, req *types.GiteaCallbackPushReq) error
	CalculateRepoSize(ctx context.Context, req *types.GiteaCallbackPushReq) error
	SyncRepositoryPackage(ctx context.Context, req *types.GiteaCallbackPushReq) error
}

type gitCallbackComponentImpl struct {
	config                    *config.Config
	gitServer                 gitserver.GitServer
	tagComponent              component.TagComponent
	industryTagComponent      component.IndustryTagComponent
	modSvcClient              rpc.ModerationSvcClient
	modelStore                database.ModelStore
	datasetStore              database.DatasetStore
	spaceComponent            component.SpaceComponent
	spaceStore                database.SpaceStore
	repoStore                 database.RepoStore
	repoRelationStore         database.RepoRelationsStore
	mirrorStore               database.MirrorStore
	syncVersionGenerator      SyncVersionGenerator
	repoRuntimeFrameworkStore database.RepositoriesRuntimeFrameworkStore
	runtimeArchComponent      component.RuntimeArchitectureComponent
	runtimeArchStore          database.RuntimeArchitecturesStore
	runtimeFrameworkStore     database.RuntimeFrameworksStore
	tagStore                  database.TagStore
	tagRuleStore              database.TagRuleStore
	llmConfigStore            database.LLMConfigStore
	promptPrefixStore         database.PromptPrefixStore
	mcpScanResultStore        database.MCPScanResultStore
	mcpScanner                component.MCPScannerComponent
	repositoryStatisticsStore database.RepositoryStatisticsStore
	repositoryPackageSyncer   component.RepositoryPackageSyncer
	// set visibility if file content is sensitive
	setRepoVisibility bool
	maxPromptFS       int64
}

// new CallbackComponent
func NewGitCallback(config *config.Config) (*gitCallbackComponentImpl, error) {
	gs, err := git.NewGitServer(config)
	if err != nil {
		return nil, err
	}
	tc, err := component.NewTagComponent(config)
	if err != nil {
		return nil, err
	}
	itc, err := component.NewIndustryTagComponent(config)
	if err != nil {
		return nil, err
	}
	ms := database.NewModelStore()
	ds := database.NewDatasetStore()
	ss := database.NewSpaceStore()
	rs := database.NewRepoStore()
	rrs := database.NewRepoRelationsStore()
	mirrorStore := database.NewMirrorStore()
	sc, err := component.NewSpaceComponent(config)
	ras := database.NewRuntimeArchitecturesStore()
	if err != nil {
		return nil, err
	}
	svGen := NewSyncVersionGenerator(config)
	rrf := database.NewRepositoriesRuntimeFramework()
	rac, err := component.NewRuntimeArchitectureComponent(config)
	if err != nil {
		return nil, err
	}
	rfs := database.NewRuntimeFrameworksStore()
	ts := database.NewTagStore()
	var modSvcClient rpc.ModerationSvcClient
	if moderationpolicy.CanEnable(config) {
		modSvcClient = rpc.NewModerationSvcHttpClient(fmt.Sprintf("%s:%d", config.Moderation.Host, config.Moderation.Port), config.APIToken)
	}
	dt := database.NewTagRuleStore()
	llmConfigStore := database.NewLLMConfigStore(config)
	promptPrefixStore := database.NewPromptPrefixStore(config)
	mcpScanResultStore := database.NewMCPScanResultStore()
	mcpScanner := component.NewMCPScannerComponent(config)
	repositoryStatisticsStore := database.NewRepositoryStatisticsStore()
	s3Client, err := s3.NewMinio(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create repository package s3 client: %w", err)
	}
	return &gitCallbackComponentImpl{
		config:                    config,
		gitServer:                 gs,
		tagComponent:              tc,
		industryTagComponent:      itc,
		modelStore:                ms,
		datasetStore:              ds,
		spaceStore:                ss,
		spaceComponent:            sc,
		repoStore:                 rs,
		repoRelationStore:         rrs,
		mirrorStore:               mirrorStore,
		modSvcClient:              modSvcClient,
		syncVersionGenerator:      svGen,
		repoRuntimeFrameworkStore: rrf,
		runtimeArchComponent:      rac,
		runtimeArchStore:          ras,
		runtimeFrameworkStore:     rfs,
		tagStore:                  ts,
		tagRuleStore:              dt,
		maxPromptFS:               config.Dataset.PromptMaxJsonlFileSize,
		llmConfigStore:            llmConfigStore,
		promptPrefixStore:         promptPrefixStore,
		mcpScanResultStore:        mcpScanResultStore,
		mcpScanner:                mcpScanner,
		repositoryStatisticsStore: repositoryStatisticsStore,
		repositoryPackageSyncer:   component.NewRepositoryPackageSyncer(config, rs, gs, s3Client),
	}, nil
}

// SetRepoVisibility sets a flag whether change repo's visibility if file content is sensitive
func (c *gitCallbackComponentImpl) SetRepoVisibility(yes bool) {
	c.setRepoVisibility = yes
}

func (c *gitCallbackComponentImpl) WatchSpaceChange(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	err := WatchSpaceChange(req, c.spaceStore, c.spaceComponent).Run()
	if err != nil {
		slog.Error("[git_callback] watch space change failed", slog.Any("error", err))
		return err
	}
	return nil
}

func (c *gitCallbackComponentImpl) WatchRepoRelation(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	err := WatchRepoRelation(req, c.repoStore, c.repoRelationStore, c.gitServer).Run()
	if err != nil {
		slog.Error("[git_callback] watch repo relation failed", slog.Any("error", err))
		return err
	}
	return nil
}

func (c *gitCallbackComponentImpl) GenSyncVersion(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	if !req.Repository.Private {
		err := c.syncVersionGenerator.GenSyncVersion(req)
		if err != nil {
			slog.Error("generate sync version failed", slog.Any("error", err))
			return err
		}
	}
	return nil
}

func (c *gitCallbackComponentImpl) SetRepoUpdateTime(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	// split req.Repository.FullName by '/'
	splits := strings.Split(req.Repository.FullName, "/")
	fullNamespace, repoName := splits[0], splits[1]
	repoType, namespace, _ := strings.Cut(fullNamespace, "_")
	adjustedRepoType := types.RepositoryType(strings.TrimRight(repoType, "s"))
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	isMirrorRepo, err := c.repoStore.IsMirrorRepo(ctx, adjustedRepoType, namespace, repoName)
	if err != nil {
		slog.Error("failed to check if a mirror repo", slog.Any("error", err), slog.String("repo_type", string(adjustedRepoType)), slog.String("namespace", namespace), slog.String("name", repoName))
		return err
	}
	if isMirrorRepo {
		updated, err := time.Parse(time.RFC3339, req.HeadCommit.Timestamp)
		if err != nil {
			slog.Error("Error parsing time:", slog.Any("error", err), slog.String("timestamp", req.HeadCommit.Timestamp))
			updated = time.Now() // set updated to current time if parsing fails
		}
		err = c.repoStore.SetUpdateTimeByPath(ctx, adjustedRepoType, namespace, repoName, updated)
		if err != nil {
			slog.Error("failed to set repo update time", slog.Any("error", err), slog.String("repo_type", string(adjustedRepoType)), slog.String("namespace", namespace), slog.String("name", repoName))
			return err
		}
		mirror, err := c.mirrorStore.FindByRepoPath(ctx, adjustedRepoType, namespace, repoName)
		if err != nil {
			slog.Error("failed to find repo mirror", slog.Any("error", err), slog.String("repo_type", string(adjustedRepoType)), slog.String("namespace", namespace), slog.String("name", repoName))
			return err
		}
		mirror.LastUpdatedAt = time.Now()
		err = c.mirrorStore.Update(ctx, mirror)
		if err != nil {
			slog.Error("failed to update repo mirror last_updated_at", slog.Any("error", err), slog.String("repo_type", string(adjustedRepoType)), slog.String("namespace", namespace), slog.String("name", repoName))
			return err
		}
	} else {
		err := c.repoStore.SetUpdateTimeByPath(ctx, adjustedRepoType, namespace, repoName, time.Now())
		if err != nil {
			slog.Error("failed to set repo update time", slog.Any("error", err), slog.String("repo_type", string(adjustedRepoType)), slog.String("namespace", namespace), slog.String("name", repoName))
			return err
		}
	}
	return nil
}

func (c *gitCallbackComponentImpl) UpdateRepoInfos(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	commits := req.Commits
	ref := req.Ref
	// split req.Repository.FullName by '/'
	splits := strings.Split(req.Repository.FullName, "/")
	fullNamespace, repoName := splits[0], splits[1]
	repoType, namespace, _ := strings.Cut(fullNamespace, "_")
	adjustedRepoType := types.RepositoryType(strings.TrimSuffix(repoType, "s"))
	isDefaultBranch := true
	var complianceRepoID int64
	rootLicenseChanged := false
	rootReadmeChanged := containsRootReadmeChange(commits)
	if types.SupportsLicenseCompliance(adjustedRepoType) && containsLicenseComplianceChange(commits) {
		repo, err := c.repoStore.FindByPath(ctx, adjustedRepoType, namespace, repoName)
		if err != nil {
			return err
		}
		isDefaultBranch = strings.TrimPrefix(ref, "refs/heads/") == repo.DefaultBranch
		if isDefaultBranch {
			complianceRepoID = repo.ID
			rootLicenseChanged = containsRootLicenseDocumentChange(commits)
		}
	}
	markLicenseForReview := func() error {
		if complianceRepoID == 0 {
			return nil
		}
		return c.repoStore.UpdateLicenseCompliance(ctx, complianceRepoID, nil, types.ComplianceStatusPendingReview, types.CommercialPermissionCustomTerms)
	}
	fileProcessingError := func(processingErr error) error {
		if !rootLicenseChanged {
			return processingErr
		}
		// README processing may reclassify the license before a later file fails.
		return errors.Join(processingErr, markLicenseForReview())
	}
	if rootLicenseChanged {
		if err := markLicenseForReview(); err != nil {
			return err
		}
	}
	var err error
	for _, commit := range commits {
		modified, removed, added := commit.Modified, commit.Removed, commit.Added
		if types.SupportsLicenseCompliance(adjustedRepoType) && !isDefaultBranch {
			modified = withoutRootReadme(modified)
			removed = withoutRootReadme(removed)
			added = withoutRootReadme(added)
		}
		err = c.modifyFiles(ctx, repoType, namespace, repoName, ref, modified)
		if err != nil {
			slog.Error("failed to update modified files", slog.Any("error", err), slog.Any("commit", commit))
			return fileProcessingError(err)
		}
		err = c.removeFiles(ctx, repoType, namespace, repoName, ref, removed)
		if err != nil {
			slog.Error("failed to update removed files", slog.Any("error", err), slog.Any("commit", commit))
			return fileProcessingError(err)
		}
		err = c.addFiles(ctx, repoType, namespace, repoName, ref, added)
		if err != nil {
			slog.Error("failed to update added files", slog.Any("error", err), slog.Any("commit", commit))
			return fileProcessingError(err)
		}
	}
	if rootLicenseChanged && rootReadmeChanged {
		if err := markLicenseForReview(); err != nil {
			return err
		}
	}
	err = c.updateDescriptionFromReadme(ctx, repoType, namespace, repoName, ref)
	if err != nil {
		return err
	}
	return err
}

func containsLicenseComplianceChange(commits []types.GiteaCallbackPushReq_Commit) bool {
	for _, commit := range commits {
		if containsLicenseComplianceFile(commit.Added) ||
			containsLicenseComplianceFile(commit.Modified) ||
			containsLicenseComplianceFile(commit.Removed) {
			return true
		}
	}
	return false
}

func containsRootLicenseDocumentChange(commits []types.GiteaCallbackPushReq_Commit) bool {
	for _, commit := range commits {
		if containsRootLicenseDocument(commit.Added) ||
			containsRootLicenseDocument(commit.Modified) ||
			containsRootLicenseDocument(commit.Removed) {
			return true
		}
	}
	return false
}

func containsRootLicenseDocument(fileNames []string) bool {
	return slices.ContainsFunc(fileNames, types.IsRootLicenseDocument)
}

func containsRootReadmeChange(commits []types.GiteaCallbackPushReq_Commit) bool {
	for _, commit := range commits {
		if containsRootReadme(commit.Added) ||
			containsRootReadme(commit.Modified) ||
			containsRootReadme(commit.Removed) {
			return true
		}
	}
	return false
}

func containsRootReadme(fileNames []string) bool {
	return slices.ContainsFunc(fileNames, types.IsRootReadme)
}

func containsLicenseComplianceFile(fileNames []string) bool {
	return slices.ContainsFunc(fileNames, func(fileName string) bool {
		return types.IsRootReadme(fileName) || types.IsRootLicenseDocument(fileName)
	})
}

func withoutRootReadme(fileNames []string) []string {
	return slices.DeleteFunc(slices.Clone(fileNames), types.IsRootReadme)
}

// SyncPublishedPackage runs from a durable finalize task. Resolve the current
// path by ID so that retries survive a repository rename.
// PublishedPush resolves a receipt against the repository that issued it.
func (c *gitCallbackComponentImpl) PublishedPush(ctx context.Context, pub types.PublishedPackage) (*types.GiteaCallbackPushReq, error) {
	repo, err := c.repoStore.FindById(ctx, pub.RepoID)
	if err != nil {
		return nil, err
	}
	return c.publicationDiff(ctx, repo, pub)
}

func (c *gitCallbackComponentImpl) publicationDiff(ctx context.Context, repo *database.Repository, pub types.PublishedPackage) (*types.GiteaCallbackPushReq, error) {
	namespace, name, ok := strings.Cut(repo.Path, "/")
	if !ok {
		return nil, fmt.Errorf("invalid repository path %q", repo.Path)
	}
	return c.gitServer.GetDiffBetweenTwoCommits(ctx, gitserver.GetDiffBetweenTwoCommitsReq{
		Namespace: namespace, Name: name, RepoType: repo.RepositoryType, Ref: "refs/heads/" + pub.Branch,
		ExpectedRepoID: repo.ID, LeftCommitId: pub.BaseSHA, RightCommitId: pub.CommitSHA,
		Private: repo.Private, DefaultBranch: repo.DefaultBranch,
	})
}

func (c *gitCallbackComponentImpl) SyncPublishedPackage(ctx context.Context, publication types.PublishedPackage) error {
	repo, err := c.repoStore.FindById(ctx, publication.RepoID)
	if err != nil {
		return err
	}
	return c.repositoryPackageSyncer.SyncPublishedCommit(ctx, repo.RepositoryType, repo.Path, publication)
}

func (c *gitCallbackComponentImpl) SyncRepositoryPackage(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	if req.Publication != nil || req.HeadCommit.Id == "" {
		return nil
	}
	splits := strings.Split(req.Repository.FullName, "/")
	if len(splits) != 2 {
		slog.Warn("invalid callback repo full name for repository package sync", slog.String("full_name", req.Repository.FullName))
		return nil
	}
	fullNamespace, repoName := splits[0], splits[1]
	repoType, namespace, _ := strings.Cut(fullNamespace, "_")
	adjustedRepoType := types.RepositoryType(strings.TrimRight(repoType, "s"))
	if c.repositoryPackageSyncer == nil {
		return nil
	}
	branch := strings.TrimPrefix(req.Ref, "refs/heads/")
	return c.repositoryPackageSyncer.SyncBranch(ctx, adjustedRepoType, namespace, repoName, branch)
}

func prepareRepoCheck(push *types.GiteaCallbackPushReq, check *types.RepoModerationRequest) bool {
	branch := push.Ref
	// Mirror callbacks populate Ref with the unqualified default branch name,
	// which may itself start with "refs/" or "refs/heads/".
	if push.Repository.DefaultBranch == "" || push.Ref != push.Repository.DefaultBranch {
		var isHead bool
		branch, isHead = strings.CutPrefix(push.Ref, "refs/heads/")
		if !isHead && strings.HasPrefix(push.Ref, "refs/") {
			return false
		}
		if branch != "" && push.Repository.DefaultBranch != "" && branch != push.Repository.DefaultBranch {
			return false
		}
	}
	if branch != "" && push.HeadCommit.Id != "" {
		if strings.Trim(push.HeadCommit.Id, "0") == "" {
			return false
		}
		check.Mode = "incremental"
		check.Branch = branch
		check.CommitSHA = push.HeadCommit.Id
	}
	return true
}

func (c *gitCallbackComponentImpl) SensitiveCheck(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	if c.modSvcClient == nil || !moderationpolicy.Enabled(c.config) {
		return nil
	}
	// split req.Repository.FullName by '/'
	splits := strings.Split(req.Repository.FullName, "/")
	if len(splits) != 2 {
		return fmt.Errorf("invalid callback repo full name for sensitive check: %s", req.Repository.FullName)
	}
	fullNamespace, repoName := splits[0], splits[1]
	repoType, namespace, _ := strings.Cut(fullNamespace, "_")
	adjustedRepoType := types.RepositoryType(strings.TrimRight(repoType, "s"))

	check := types.RepoModerationRequest{
		Automatic: adjustedRepoType == types.ModelRepo,
		RepoType:  adjustedRepoType,
		Namespace: namespace,
		Name:      repoName,
	}
	if !prepareRepoCheck(req, &check) {
		return nil
	}
	err := c.modSvcClient.SubmitRepoRevision(ctx, check)
	if err != nil {
		slog.Error("fail to submit repo sensitive check", slog.Any("error", err), slog.Any("repo_type", adjustedRepoType), slog.String("namespace", namespace), slog.String("name", repoName))
		return err
	}

	return nil
}

// modifyFiles method handles modified files, skip if not modify README.md
func (c *gitCallbackComponentImpl) modifyFiles(ctx context.Context, repoType, namespace, repoName, ref string, fileNames []string) error {
	//update repo tags firstly
	readmeIndex := slices.IndexFunc(fileNames, types.IsRootReadme)
	if readmeIndex >= 0 {
		readmeFile := fileNames[readmeIndex]
		content, err := c.getFileRaw(repoType, namespace, repoName, ref, readmeFile)
		if err != nil {
			return err
		}
		// should be only one README.md
		err = c.updateMetaTags(ctx, repoType, namespace, repoName, ref, content)
		if err != nil {
			slog.Error("failed to update meta tags", slog.String("content", content))
		}
	}
	// update model runtime
	return c.updateRepoRelations(ctx, repoType, namespace, repoName, ref, false, fileNames)
}

func (c *gitCallbackComponentImpl) removeFiles(ctx context.Context, repoType, namespace, repoName, ref string, fileNames []string) error {
	// handle removed files
	// delete tags
	// update model runtime
	err := c.updateRepoRelations(ctx, repoType, namespace, repoName, ref, true, fileNames)
	if err != nil {
		slog.Warn("failed to update repo relations", slog.Any("error", err))
	}

	for _, fileName := range fileNames {
		slog.Debug("remove file", slog.String("file", fileName))
		// only care about readme file under root directory
		if types.IsRootReadme(fileName) {
			// use empty content to clear all the meta tags
			const content string = ""
			adjustedRepoType := types.RepositoryType(strings.TrimSuffix(repoType, "s"))
			err := c.tagComponent.ClearMetaTags(ctx, adjustedRepoType, namespace, repoName)
			if err != nil {
				slog.Error("failed to clear meta tags", slog.String("content", content),
					slog.String("repo", path.Join(namespace, repoName)), slog.String("ref", ref),
					slog.Any("error", err))
				return fmt.Errorf("failed to clear met tags,cause: %w", err)
			}
			if c.industryTagComponent != nil {
				err = c.industryTagComponent.ClearRepoAutoIndustryTags(ctx, types.ClearRepoIndustryTagsReq{
					Namespace: namespace,
					Name:      repoName,
					RepoType:  adjustedRepoType,
				})
				if err != nil {
					return fmt.Errorf("failed to clear repo industry tags,cause: %w", err)
				}
			}
		} else {
			tagScope, err := getTagScopeByRepoType(repoType)
			if err != nil {
				slog.Error("failed to get tag scope for remove repo library file",
					slog.Any("namespace", namespace), slog.Any("reponame", repoName),
					slog.Any("file", fileName), slog.Any("err", err))
				return fmt.Errorf("failed to get tag scope for remove repo %s/%s library file %s, error: %w",
					namespace, repoName, fileName, err)
			}
			err = c.tagComponent.UpdateLibraryTags(ctx, tagScope, namespace, repoName, fileName, "")
			if err != nil {
				slog.Error("failed to remove Library tag", slog.String("namespace", namespace),
					slog.String("name", repoName), slog.String("ref", ref), slog.String("fileName", fileName),
					slog.Any("error", err))
				return fmt.Errorf("failed to remove Library tag, cause: %w", err)
			}
		}
	}
	return nil
}

func (c *gitCallbackComponentImpl) addFiles(ctx context.Context, repoType, namespace, repoName, ref string, fileNames []string) error {
	if len(fileNames) == 0 {
		return nil
	}
	// update tag firstly
	err := c.updateRepoTags(ctx, repoType, namespace, repoName, ref, fileNames)
	if err != nil {
		return err
	}
	// update model runtime
	err = c.updateRepoRelations(ctx, repoType, namespace, repoName, ref, false, fileNames)

	return err
}

// update Repo tags
func (c *gitCallbackComponentImpl) updateRepoTags(ctx context.Context, repoType, namespace, repoName, ref string, fileNames []string) error {
	for _, fileName := range fileNames {
		slog.Debug("add file", slog.String("file", fileName))
		// only care about readme file under root directory
		if types.IsRootReadme(fileName) {
			content, err := c.getFileRaw(repoType, namespace, repoName, ref, fileName)
			if err != nil {
				return err
			}
			err = c.updateMetaTags(ctx, repoType, namespace, repoName, ref, content)
			if err != nil {
				return err
			}
		} else {
			tagScope, err := getTagScopeByRepoType(repoType)
			if err != nil {
				slog.Error("failed to get tag scope for update repo library file",
					slog.Any("namespace", namespace), slog.Any("reponame", repoName),
					slog.Any("file", fileName), slog.Any("err", err))
				return fmt.Errorf("failed to get tag scope for update repo %s/%s library file %s, error: %w",
					namespace, repoName, fileName, err)
			}
			err = c.tagComponent.UpdateLibraryTags(ctx, tagScope, namespace, repoName, "", fileName)
			if err != nil {
				slog.Error("failed to add Library tag", slog.String("namespace", namespace),
					slog.String("name", repoName), slog.String("ref", ref), slog.String("fileName", fileName),
					slog.Any("error", err))
				return fmt.Errorf("failed to add Library tag, cause: %w", err)
			}
		}
	}
	return nil
}

func (c *gitCallbackComponentImpl) updateMetaTags(ctx context.Context, repoType, namespace, repoName, ref, content string) error {
	var (
		err      error
		tagScope types.TagScope
	)
	tagScope, err = getTagScopeByRepoType(repoType)
	if err != nil {
		slog.Error("failed to get tag scope for update meta tags",
			slog.Any("namespace", namespace), slog.Any("reponame", repoName), slog.Any("err", err))
		return fmt.Errorf("failed to get tag scope for update repo %s/%s meta tags, error: %w", namespace, repoName, err)
	}
	_, err = c.tagComponent.UpdateMetaTags(ctx, tagScope, namespace, repoName, content)
	if err != nil {
		slog.Error("failed to update meta tags", slog.String("namespace", namespace),
			slog.String("content", content), slog.String("repo", repoName), slog.String("ref", ref),
			slog.Any("error", err))
		return fmt.Errorf("failed to update met tags, cause: %w", err)
	}
	if c.industryTagComponent != nil {
		err = c.industryTagComponent.RefreshRepoAutoIndustryTags(ctx, types.IdentifyIndustryTagsReq{
			Namespace: namespace,
			Name:      repoName,
			RepoType:  types.RepositoryType(strings.TrimSuffix(repoType, "s")),
			Branch:    ref,
			Readme:    content,
		})
		if err != nil {
			return fmt.Errorf("failed to update repo industry tags, cause: %w", err)
		}
	}
	slog.Info("update meta tags success", slog.String("repo", path.Join(namespace, repoName)), slog.String("type", repoType))
	return nil
}

func (c *gitCallbackComponentImpl) getFileRaw(repoType, namespace, repoName, ref, fileName string) (string, error) {
	var (
		content string
		err     error
	)
	repoType = strings.TrimRight(repoType, "s")
	getFileRawReq := gitserver.GetRepoInfoByPathReq{
		Namespace: namespace,
		Name:      repoName,
		Ref:       ref,
		Path:      fileName,
		RepoType:  types.RepositoryType(repoType),
	}
	content, err = c.gitServer.GetRepoFileRaw(context.Background(), getFileRawReq)
	if err != nil {
		slog.Error("failed to get file content", slog.String("namespace", namespace),
			slog.String("file", fileName), slog.String("repo", repoName), slog.String("ref", ref),
			slog.Any("error", err))
		return "", fmt.Errorf("failed to get file content,cause: %w", err)
	}
	slog.Debug("get file content success", slog.String("repoType", repoType), slog.String("namespace", namespace),
		slog.String("file", fileName), slog.String("repo", repoName), slog.String("ref", ref))

	return content, nil
}

// update repo relations
func (c *gitCallbackComponentImpl) updateRepoRelations(ctx context.Context, repoType, namespace, repoName, ref string, deleteAction bool, fileNames []string) error {
	slog.Debug("update model relation for git callback", slog.Any("namespace", namespace), slog.Any("repoName", repoName), slog.Any("repoType", repoType), slog.Any("branch", ref))
	if repoType == fmt.Sprintf("%ss", types.ModelRepo) {
		return c.updateModelInfo(ctx, repoType, namespace, repoName, fileNames)
	}
	if repoType == fmt.Sprintf("%ss", types.DatasetRepo) {
		return c.updateDatasetTags(ctx, namespace, repoName, fileNames)
	}
	return nil
}

// update dataset tags for evaluation
func (c *gitCallbackComponentImpl) updateDatasetTags(ctx context.Context, namespace, repoName string, fileNames []string) error {
	// script dataset repo was not supported so far
	scriptName := fmt.Sprintf("%s.py", repoName)
	if slices.Contains(fileNames, scriptName) {
		return nil
	}
	repo, err := c.repoStore.FindByPath(ctx, types.DatasetRepo, namespace, repoName)
	if err != nil || repo == nil {
		slog.Warn("fail to query repo for in callback", slog.Any("namespace", namespace), slog.Any("repoName", repoName), slog.Any("error", err))
		return fmt.Errorf("fail to query repo for in callback, cause: %w", err)
	}
	// check if it's evaluation dataset
	evalDatasets, err := c.tagRuleStore.FindAllByRepo(
		ctx,
		string(types.EvaluationCategory),
		namespace,
		repoName,
		string(types.DatasetRepo),
	)
	if err != nil {
		slog.Error("failed to query evaluation dataset", slog.Any("repo id", repo.Path), slog.Any("error", err))
		return fmt.Errorf("failed to query evaluation dataset, cause: %w", err)
	}
	if len(evalDatasets) == 0 {
		mirrorNamespace, mirrorName := repo.OriginNamespaceAndName()
		if mirrorNamespace != "" && mirrorName != "" {
			evalDatasets, err = c.tagRuleStore.FindAllByRepo(
				ctx,
				string(types.EvaluationCategory),
				mirrorNamespace,
				mirrorName,
				string(types.DatasetRepo),
			)
			if err != nil {
				slog.Error("failed to query mirrored evaluation dataset", slog.Any("repo id", repo.Path), slog.Any("error", err))
				return fmt.Errorf("failed to query mirrored evaluation dataset, cause: %w", err)
			}
		}
	}

	// check if it's a task dataset (e.g., ms-swift)
	taskDataset, err := c.tagRuleStore.FindByRepo(ctx, "task", namespace, repoName, string(types.DatasetRepo))
	slog.Info("taskDataset", slog.Any("taskDataset", taskDataset))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Error("failed to query task dataset", slog.Any("repo id", repo.Path), slog.Any("error", err))
	}
	// if not found, check with mirror namespace and name
	if errors.Is(err, sql.ErrNoRows) {
		mirrorNamespace, mirrorName := repo.OriginNamespaceAndName()
		if mirrorNamespace != "" && mirrorName != "" {
			taskDataset, err = c.tagRuleStore.FindByRepo(ctx, "task", mirrorNamespace, mirrorName, string(types.DatasetRepo))
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				slog.Error("failed to query task dataset with mirror path", slog.Any("repo id", repo.Path), slog.Any("error", err))
			}
		}
	}

	tagIds := []int64{}

	for _, evalDataset := range evalDatasets {
		if evalDataset.RuntimeFramework == "" {
			continue
		}
		if evalDataset.Tag.ID > 0 && !slices.Contains(tagIds, evalDataset.Tag.ID) {
			tagIds = append(tagIds, evalDataset.Tag.ID)
		}
		rTag, _ := c.tagStore.FindTag(ctx, evalDataset.RuntimeFramework, string(types.DatasetRepo), "runtime_framework")
		if rTag != nil && !slices.Contains(tagIds, rTag.ID) {
			tagIds = append(tagIds, rTag.ID)
		}
	}
	// add task tag if found
	if taskDataset != nil && taskDataset.Tag.ID > 0 {
		tagIds = append(tagIds, taskDataset.Tag.ID)
		if taskDataset.RuntimeFramework != "" {
			taskRTag, _ := c.tagStore.FindTag(ctx, taskDataset.RuntimeFramework, string(types.DatasetRepo), "runtime_framework")
			if taskRTag != nil {
				tagIds = append(tagIds, taskRTag.ID)
			}
		}
	}
	if len(tagIds) == 0 {
		return nil
	}

	err = c.tagStore.UpsertRepoTags(ctx, repo.ID, []int64{}, tagIds)
	if err != nil {
		slog.Warn("fail to add dataset tag", slog.Any("repoId", repo.ID), slog.Any("tag id", tagIds), slog.Any("error", err))
	}
	return err
}

// update model runtime frameworks
func (c *gitCallbackComponentImpl) updateModelInfo(ctx context.Context, repoType, namespace, repoName string, fileNames []string) error {
	//check file contains
	if len(fileNames) == 0 {
		return nil
	}
	repo, err := c.repoStore.FindByPath(ctx, types.ModelRepo, namespace, repoName)
	if err != nil || repo == nil {
		slog.Warn("fail to query repo for git callback", slog.Any("namespace", namespace), slog.Any("repoName", repoName), slog.Any("error", err))
		return err
	}
	return c.updateModelMetadata(ctx, fileNames, repo)
}

func (c *gitCallbackComponentImpl) updateModelMetadata(ctx context.Context, fileNames []string, repo *database.Repository) error {
	// must be model repo and config.json
	valid := c.isValidForRuntime(fileNames)
	if !valid {
		slog.Warn("ignore model metadata update for the given files", slog.Any("fileNames", fileNames))
		return nil
	}
	modelInfo, err := c.runtimeArchComponent.UpdateModelMetadata(ctx, repo)
	if err != nil {
		slog.Warn("fail to update model metadata", slog.Any("error", err), slog.Any("repo path", repo.Path))
		return nil
	}
	err = c.runtimeArchComponent.UpdateRuntimeFrameworkTag(ctx, modelInfo, repo)
	if err != nil {
		slog.Warn("fail to update runtime framework tag", slog.Any("error", err), slog.Any("repo path", repo.Path))
	}
	return nil
}

// check if the repo is valid for runtime framework
func (c *gitCallbackComponentImpl) isValidForRuntime(fileNames []string) bool {
	for _, fileName := range fileNames {
		if strings.Contains(fileName, component.ConfigFileName) {
			return true
		}
		if strings.Contains(fileName, component.ModelIndexFileName) {
			return true
		}
		if strings.Contains(fileName, types.ReadmeFileName) {
			return true
		}
		if strings.Contains(fileName, string(types.Safetensors)) {
			return true
		}
		if strings.Contains(fileName, string(types.GGUF)) {
			return true
		}
	}

	return false
}

func GetPipelineTaskFromTags(tags []database.Tag) types.PipelineTask {
	for _, tag := range tags {
		if tag.Name == string(types.TextGeneration) {
			return types.TextGeneration
		}
		if tag.Name == string(types.Text2Image) {
			return types.Text2Image
		}
		if tag.Name == string(types.Image2Image) {
			return types.Image2Image
		}
		if tag.Name == string(types.AudioText2Video) {
			return types.AudioText2Video
		}
		if tag.Name == string(types.AudioImageText2Video) {
			return types.AudioImageText2Video
		}
		if tag.Name == string(types.AudioDrivenVideoContinuation) {
			return types.AudioDrivenVideoContinuation
		}
		if tag.Name == string(types.TextToSpeech) {
			return types.TextToSpeech
		}
		if tag.Name == string(types.TextToAudio) {
			return types.TextToAudio
		}
		if tag.Name == string(types.AutomaticSpeechRecognition) || tag.Name == string(types.AutoSpeechRecognition) {
			return types.AutomaticSpeechRecognition
		}
		if tag.Name == string(types.OpticalCharacterRecognition) {
			return types.OpticalCharacterRecognition
		}
	}
	return ""
}

func getTagScopeByRepoType(repoType string) (types.TagScope, error) {
	var tagScope types.TagScope
	switch repoType {
	case fmt.Sprintf("%ss", types.DatasetRepo):
		tagScope = types.DatasetTagScope
	case fmt.Sprintf("%ss", types.ModelRepo):
		tagScope = types.ModelTagScope
	case fmt.Sprintf("%ss", types.PromptRepo):
		tagScope = types.PromptTagScope
	case fmt.Sprintf("%ss", types.MCPServerRepo):
		tagScope = types.MCPTagScope
	case fmt.Sprintf("%ss", types.CodeRepo):
		tagScope = types.CodeTagScope
	case fmt.Sprintf("%ss", types.SpaceRepo):
		tagScope = types.SpaceTagScope
	default:
		return types.UnknownScope, fmt.Errorf("get tag scope by invalid repo type %s", repoType)
	}

	return tagScope, nil

}

func (c *gitCallbackComponentImpl) CalculateRepoSize(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	// split req.Repository.FullName by '/'
	splits := strings.Split(req.Repository.FullName, "/")
	fullNamespace, repoName := splits[0], splits[1]
	repoType, namespace, _ := strings.Cut(fullNamespace, "_")
	adjustedRepoType := types.RepositoryType(strings.TrimRight(repoType, "s"))

	// Get repo by path
	repo, err := c.repoStore.FindByPath(ctx, adjustedRepoType, namespace, repoName)
	if err != nil {
		slog.Error("failed to find repo", slog.Any("error", err), slog.Any("repo_type", adjustedRepoType), slog.String("namespace", namespace), slog.String("name", repoName))
		return err
	}

	// Extract branch name from ref (e.g., "refs/heads/main" -> "main")
	branchName := strings.TrimPrefix(req.Ref, "refs/heads/")

	// Calculate size only for the modified branch
	repoInfoReq := gitserver.GetRepoInfoByPathReq{
		Namespace: namespace,
		Name:      repoName,
		Ref:       branchName,
		Path:      "",
		RepoType:  adjustedRepoType,
		File:      false,
	}

	// Get non-LFS size (including LFS pointer files)
	nonLfsSize, err := c.gitServer.GetRepoSize(ctx, repoInfoReq)
	if err != nil {
		slog.Error("failed to get repo size", slog.Any("error", err), slog.Any("repo_id", repo.ID), slog.String("branch", branchName))
		return err
	}

	// Get LFS size
	lfsSize, err := c.gitServer.GetRepoLfsSize(ctx, repoInfoReq)
	if err != nil {
		slog.Error("failed to get repo LFS size", slog.Any("error", err), slog.Any("repo_id", repo.ID), slog.String("branch", branchName))
		return err
	}

	// Calculate total size
	totalSize := nonLfsSize + lfsSize

	// Calculate last commit size
	lastCommitSize, err := c.gitServer.GetLastCommitSize(ctx, repoInfoReq)
	if err != nil {
		slog.Error("failed to get last commit size", slog.Any("error", err), slog.Any("repo_id", repo.ID), slog.String("branch", branchName))
		return err
	}

	// Check if repository statistics already exists for this branch
	existingStats, err := c.repositoryStatisticsStore.FindByRepositoryIDAndBranch(ctx, repo.ID, branchName)
	if err != nil || existingStats == nil {
		// If not found, create a new record
		stats := &database.RepositoryStatistics{
			RepositoryID:   repo.ID,
			Branch:         branchName,
			TotalSize:      totalSize,
			NonLfsSize:     nonLfsSize,
			LfsSize:        lfsSize,
			LastCommitSize: lastCommitSize,
			CreatedAt:      time.Now(),
			UpdatedAt:      time.Now(),
		}
		err = c.repositoryStatisticsStore.Create(ctx, stats)
		if err != nil {
			slog.Error("failed to create repository statistics", slog.Any("error", err), slog.Any("repo_id", repo.ID), slog.String("branch", branchName))
			return err
		}
	} else {
		// If exists, update the record
		existingStats.TotalSize = totalSize
		existingStats.NonLfsSize = nonLfsSize
		existingStats.LfsSize = lfsSize
		existingStats.LastCommitSize = lastCommitSize
		existingStats.UpdatedAt = time.Now()
		err = c.repositoryStatisticsStore.Update(ctx, existingStats)
		if err != nil {
			slog.Error("failed to update repository statistics", slog.Any("error", err), slog.Any("repo_id", repo.ID), slog.String("branch", branchName))
			return err
		}
	}

	slog.Info("calculated repo size for branch", slog.Any("repo_id", repo.ID), slog.String("branch", branchName), slog.Any("total_size", totalSize), slog.Any("non_lfs_size", nonLfsSize), slog.Any("lfs_size", lfsSize), slog.Any("last_commit_size", lastCommitSize))

	return nil
}
