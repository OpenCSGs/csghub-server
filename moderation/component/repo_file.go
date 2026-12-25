package component

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"opencsg.com/csghub-server/builder/git"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

type repoFileComponentImpl struct {
	upload *database.Repository
	rfs    database.RepoFileStore
	rs     database.RepoStore
	gs     gitserver.GitServer
}

func NewRepoFileComponent(conf *config.Config) (RepoFileComponent, error) {
	return NewRepoFileComponentForCheck(conf, nil)
}
func NewRepoFileComponentForCheck(conf *config.Config, repo *database.Repository) (RepoFileComponent, error) {
	rs, rfs := checkStores(repo)
	c := &repoFileComponentImpl{rs: rs, rfs: rfs}
	if repo != nil && repo.UploadCheck != nil && repo.UploadCheck.Commit != "" {
		c.upload = repo
	}
	gs, err := git.NewGitServer(conf)
	if err != nil {
		return nil, fmt.Errorf("failed to create git server, error: %w", err)
	}

	c.gs = gs
	return c, nil
}
func (c *repoFileComponentImpl) GenRepoFileRecords(ctx context.Context, repo *database.Repository) error {
	return c.createRepoFileRecords(ctx, *repo)
}

func (c *repoFileComponentImpl) GenRepoFileRecordsBatch(ctx context.Context, repoType types.RepositoryType, lastRepoID int64, concurrency int) error {
	tokens := make(chan struct{}, concurrency)
	for i := 0; i < concurrency; i++ {
		tokens <- struct{}{}
	}
	wg := &sync.WaitGroup{}
	//TODO: load last repo id from redis cache
	batch := 10
	for {
		pendingStatus := types.SensitiveCheckPending
		filter := &types.BatchGetFilter{
			RepoType:             repoType,
			SensitiveCheckStatus: &pendingStatus,
		}
		repos, err := c.rs.BatchGet(ctx, lastRepoID, batch, filter)
		if err != nil {
			return fmt.Errorf("failed to get repos in batch, error: %w", err)
		}
		for _, repo := range repos {
			//wait
			<-tokens
			wg.Add(1)
			go func(repo database.Repository) {
				slog.InfoContext(ctx, "start to get files of repository", slog.Any("repoType", repoType), slog.String("path", repo.Path))
				//get file paths of repo
				err := c.createRepoFileRecords(ctx, repo)
				if err != nil {
					slog.ErrorContext(ctx, "fail to get all files of repository",
						slog.String("path", repo.Path), slog.String("repo_type", string(repo.RepositoryType)),
						slog.String("error", err.Error()))
				}
				tokens <- struct{}{}
				wg.Done()
			}(repo)

		}

		if len(repos) < batch {
			break
		}
		lastRepoID = repos[len(repos)-1].ID
	}

	wg.Wait()
	return nil
}

func (c *repoFileComponentImpl) listRepoFiles(ctx context.Context, repo database.Repository) ([]*types.File, error) {
	namespace, name := repo.NamespaceAndName()
	var commit string
	var expectedID int64
	if repo.UploadCheck != nil {
		commit = repo.UploadCheck.Commit
		expectedID = repo.ID
		if repo.UploadCheck.RepositoryID != 0 && repo.UploadCheck.RepositoryID != expectedID {
			return nil, fmt.Errorf("upload does not belong to repository %d", repo.ID)
		}
	}
	ref := repo.DefaultBranch
	if commit != "" {
		ref = commit
	}
	var (
		files  []*types.File
		cursor string
	)
	for {
		resp, err := c.gs.GetTree(ctx, types.GetTreeRequest{
			ExpectedRepoID: expectedID,
			Namespace:      namespace,
			Name:           name,
			RepoType:       repo.RepositoryType,
			Ref:            ref,
			Recursive:      true,
			Limit:          types.MaxFileTreeSize,
			Cursor:         cursor,
		})
		if resp == nil {
			if commit != "" {
				return nil, fmt.Errorf("missing tree at upload commit %s: %v", commit, err)
			}
			break
		}

		if err != nil {
			return nil, fmt.Errorf("failed to get repo %s/%s/%s file tree,%w", repo.RepositoryType, namespace, name, err)
		}
		cursor = resp.Cursor

		for _, file := range resp.Files {
			if file.Type == "dir" {
				continue
			}
			files = append(files, file)
		}

		if resp.Cursor == "" {
			break
		}
	}
	return files, nil
}

func (c *repoFileComponentImpl) createRepoFileRecords(ctx context.Context, repo database.Repository) error {
	files, err := c.listRepoFiles(ctx, repo)
	if err != nil {
		return err
	}
	var commit, version string
	if repo.UploadCheck != nil {
		commit, version = repo.UploadCheck.Commit, repo.UploadCheck.Version
	}
	for _, file := range files {
		// save repo files into db
		rf := database.RepositoryFile{
			UploadCommit:    commit,
			UploadVersion:   version,
			RepositoryID:    repo.ID,
			Path:            file.Path,
			FileType:        file.Type,
			Size:            file.Size,
			CommitSha:       file.SHA,
			LfsRelativePath: file.LfsRelativePath,
			Branch:          repo.DefaultBranch,
		}

		var exists bool
		var err error
		if exists, err = c.rfs.Exists(ctx, rf); err != nil {
			if commit != "" {
				return err
			}
			slog.ErrorContext(ctx, "failed to check repository file exists", slog.Any("repo_id", repo.ID),
				slog.String("file_path", rf.Path), slog.String("error", err.Error()))
			continue
		}

		if exists {
			slog.InfoContext(ctx, "skip create exist repository file", slog.Any("repo_id", repo.ID), slog.String("file_path", rf.Path))
			continue
		}
		if err := c.rfs.Create(ctx, &rf); err != nil {
			slog.ErrorContext(ctx, "failed to save repository file", slog.Any("repo_id", repo.ID),
				slog.String("error", err.Error()))
			return fmt.Errorf("failed to save repository file, error: %w", err)
		}
	}
	return nil
}

func (c *repoFileComponentImpl) DetectRepoSensitiveCheckStatus(ctx context.Context, repoId int64, branch string) (types.SensitiveCheckStatus, error) {
	status := types.SensitiveCheckFail
	exists, err := c.rfs.ExistsSensitiveCheckRecord(ctx, repoId, branch, types.SensitiveCheckFail)
	if err != nil {
		return status, fmt.Errorf("failed to check repo file sensitive check record exists, error: %w", err)
	}
	if exists {
		err = c.rs.UpdateRepoSensitiveCheckStatus(ctx, repoId, status)
		return status, err
	}

	status = types.SensitiveCheckException
	exists, err = c.rfs.ExistsSensitiveCheckRecord(ctx, repoId, branch, types.SensitiveCheckException)
	if err != nil {
		return status, fmt.Errorf("failed to check repo file sensitive check record exists, error: %w", err)
	}
	if exists {
		return status, c.rs.UpdateRepoSensitiveCheckStatus(ctx, repoId, status)
	}

	if c.upload != nil {
		if err := c.verifyUploadFiles(ctx, repoId, branch); err != nil {
			return status, err
		}
	}
	status = types.SensitiveCheckPass
	return status, c.rs.UpdateRepoSensitiveCheckStatus(ctx, repoId, status)
}

func (c *repoFileComponentImpl) verifyUploadFiles(ctx context.Context, repoID int64, branch string) error {
	if c.upload.ID != repoID || c.upload.DefaultBranch != branch {
		return fmt.Errorf("upload does not match repository or branch")
	}
	pending, err := c.rfs.BatchGetUnchcked(ctx, repoID, 0, 1)
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		return fmt.Errorf("model still has unchecked files")
	}
	files, err := c.rfs.BatchGet(ctx, repoID, 0, 1)
	if err != nil || len(files) > 0 {
		return err
	}
	// A pre-upgrade activity may have persisted only unversioned records.
	// Let a fresh workflow rebuild them unless the pinned tree really is empty.
	tree, err := c.listRepoFiles(ctx, *c.upload)
	if err != nil {
		return err
	}
	if len(tree) > 0 {
		return fmt.Errorf("missing file records for upload version %s", c.upload.UploadCheck.Version)
	}
	return nil
}
