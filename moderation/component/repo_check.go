package component

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/moderation/workflow/common"
)

const moderationAbortTimeout = 5 * time.Second

func revisionSnapshot(job common.RepoRevision) *database.ModerationSnapshot {
	return &database.ModerationSnapshot{RepoID: job.RepoID, Branch: job.Request.Branch, Generation: job.Generation}
}

func abortModeration(ctx context.Context, store *database.RepoModerationStore, m *database.ModerationSnapshot) error {
	abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), moderationAbortTimeout)
	defer cancel()
	return store.Abort(abortCtx, m)
}

func CheckRepoRevision(ctx context.Context, job common.RepoRevision, cfg *config.Config) error {
	c, err := newRepoChecker(cfg)
	if err != nil {
		return errors.Join(err, abortModeration(ctx, database.NewRepoModerationStore(database.GetDB()), revisionSnapshot(job)))
	}
	repo, err := c.rs.FindById(ctx, job.RepoID)
	if err != nil {
		return errors.Join(err, abortModeration(ctx, c.revisions, revisionSnapshot(job)))
	}
	if repo.DefaultBranch != job.Request.Branch {
		return nil
	}
	return c.reviewRevision(ctx, repo, job)
}

func (c *repoComponentImpl) moderationHead(ctx context.Context, repo *database.Repository) (string, error) {
	namespace, name := repo.NamespaceAndName()
	branch, err := c.git.GetRepoBranchByName(ctx, gitserver.GetBranchReq{
		ExpectedRepoID: repo.ID,
		Namespace:      namespace,
		Name:           name,
		RepoType:       repo.RepositoryType,
		Ref:            repo.DefaultBranch,
	})
	if err != nil {
		return "", err
	}
	if branch == nil || branch.Name != repo.DefaultBranch || branch.Commit.ID == "" {
		return "", errors.New("missing default branch head")
	}
	return branch.Commit.ID, nil
}

func (c *repoComponentImpl) reviewRevision(ctx context.Context, repo *database.Repository, job common.RepoRevision) error {
	m := revisionSnapshot(job)
	status, err := c.runRevision(ctx, repo, job, m)
	if errors.Is(err, database.ErrModerationSuperseded) {
		return nil
	}
	if err != nil {
		abortErr := abortModeration(ctx, c.revisions, m)
		if errors.Is(abortErr, database.ErrModerationSuperseded) {
			return nil
		}
		if abortErr != nil {
			return errors.Join(err, abortErr)
		}
		status = types.SensitiveCheckException
	}
	repo.SensitiveCheckStatus = status
	if syncErr := c.syncAgentTemplateSensitiveCheck(ctx, repo); syncErr != nil {
		slog.WarnContext(ctx, "failed to sync template moderation result", "error", syncErr, "repo_id", repo.ID)
	}
	return err
}

func (c *repoComponentImpl) runRevision(ctx context.Context, repo *database.Repository, job common.RepoRevision, m *database.ModerationSnapshot) (types.SensitiveCheckStatus, error) {
	head, err := c.moderationHead(ctx, repo)
	if err != nil {
		return types.SensitiveCheckException, err
	}
	// A delayed callback must cover the latest head instead of restoring an old revision.
	m.Revision = head
	req := job.Request
	req.Namespace, req.Name = repo.NamespaceAndName()
	req.RepoType = repo.RepositoryType
	base := database.ModerationBaseline{Branch: job.BaseBranch, Revision: job.BaseRevision}
	files, err := c.revisionFiles(ctx, req, base, m)
	if err != nil {
		return types.SensitiveCheckException, err
	}
	status, err := c.scanAndCommit(ctx, repo, m, files)
	if m.Full || !errors.Is(err, database.ErrIncompleteModeration) {
		return status, err
	}
	// Rollback preserved the baseline. Rebuild once for orphaned legacy file records.
	m.Full = true
	m.Removed = nil
	files, err = c.fullRevisionFiles(ctx, req, m.Revision)
	if err != nil {
		return types.SensitiveCheckException, err
	}
	return c.scanAndCommit(ctx, repo, m, files)
}

func (c *repoComponentImpl) scanAndCommit(ctx context.Context, repo *database.Repository, m *database.ModerationSnapshot, files []*types.File) (types.SensitiveCheckStatus, error) {
	m.Results = make([]database.ModerationResult, len(files))
	group, checkCtx := errgroup.WithContext(ctx)
	group.SetLimit(max(1, c.concurrencyLimit))
	var hideOnce sync.Once
	for i, file := range files {
		if checkCtx.Err() != nil {
			break
		}
		group.Go(func() error {
			result := c.checkRevisionFile(checkCtx, repo, m.Revision, file)
			m.Results[i] = result
			if result.Status == types.SensitiveCheckException {
				return fmt.Errorf("check %q failed: %s", file.Path, result.Message)
			}
			if result.Status == types.SensitiveCheckFail {
				var hideErr error
				hideOnce.Do(func() { hideErr = c.revisions.Hide(ctx, m) })
				return hideErr
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return types.SensitiveCheckException, err
	}
	if err := ctx.Err(); err != nil {
		return types.SensitiveCheckException, err
	}
	// The branch can advance before the next push callback reaches the worker.
	head, err := c.moderationHead(ctx, repo)
	if err != nil {
		return types.SensitiveCheckException, err
	}
	if head != m.Revision {
		return types.SensitiveCheckException, errors.New("branch changed during moderation")
	}
	return c.revisions.Complete(ctx, m)
}

func (c *repoComponentImpl) checkRevisionFile(ctx context.Context, repo *database.Repository, revision string, f *types.File) database.ModerationResult {
	file := database.RepositoryFile{Repository: repo, Path: f.Path, Size: f.Size, CommitSha: f.SHA, FileType: f.Type, LfsRelativePath: f.LfsRelativePath}
	status, msg := c.checkFileContent(ctx, &file, revision)
	file.Repository = nil
	return database.ModerationResult{File: file, Status: status, Message: msg}
}

func (c *repoComponentImpl) revisionFiles(ctx context.Context, req types.RepoModerationRequest, base database.ModerationBaseline, m *database.ModerationSnapshot) ([]*types.File, error) {
	if req.Mode == "incremental" && base.Branch == m.Branch && base.Revision != "" {
		if base.Revision == m.Revision {
			return nil, nil
		}
		files, removed, err := c.changedFiles(ctx, req, base.Revision, m)
		if err == nil {
			m.Removed = removed
			return files, nil
		}
		slog.WarnContext(ctx, "cannot establish complete diff, scanning full revision", "repo_id", m.RepoID, "error", err)
	}
	m.Full = true
	return c.fullRevisionFiles(ctx, req, m.Revision)
}

func (c *repoComponentImpl) changedFiles(ctx context.Context, req types.RepoModerationRequest, base string, m *database.ModerationSnapshot) ([]*types.File, []string, error) {
	diff, err := c.git.GetDiffBetweenTwoCommits(ctx, gitserver.GetDiffBetweenTwoCommitsReq{
		Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType, ExpectedRepoID: m.RepoID,
		LeftCommitId: base, RightCommitId: m.Revision, RequireComplete: true,
	})
	if err != nil {
		return nil, nil, err
	}
	if diff == nil || diff.HeadCommit.Id != m.Revision {
		return nil, nil, errors.New("missing or inconsistent diff head")
	}
	var paths, removed []string
	for _, change := range diff.Commits {
		paths = append(paths, change.Added...)
		paths = append(paths, change.Modified...)
		removed = append(removed, change.Removed...)
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	var files []*types.File
	for batch := range slices.Chunk(paths, 500) {
		entries, err := c.git.GetFilesByRevisionAndPaths(ctx, gitserver.GetFilesByRevisionAndPathsReq{Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType, Revision: m.Revision, Paths: batch, TreeMetadata: true})
		if err != nil {
			return nil, nil, err
		}
		pending := make(map[string]bool, len(batch))
		for _, path := range batch {
			pending[path] = true
		}
		for _, f := range entries {
			if f == nil || !pending[f.Path] || f.Type != "file" || f.SHA == "" {
				return nil, nil, errors.New("invalid changed file metadata")
			}
			delete(pending, f.Path)
			files = append(files, f)
		}
		if len(pending) > 0 {
			return nil, nil, errors.New("incomplete changed file metadata")
		}
	}
	return files, removed, nil
}

func (c *repoComponentImpl) fullRevisionFiles(ctx context.Context, req types.RepoModerationRequest, revision string) ([]*types.File, error) {
	var files []*types.File
	var cursor string
	seen := map[string]bool{}
	for {
		page, err := c.git.GetTree(ctx, types.GetTreeRequest{Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType, Ref: revision, Recursive: true, RequireComplete: true, Limit: types.MaxFileTreeSize, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		if page == nil {
			return nil, errors.New("missing repository tree")
		}
		for _, file := range page.Files {
			if file == nil || file.Path == "" || seen[file.Path] {
				return nil, errors.New("invalid repository tree entry")
			}
			seen[file.Path] = true
			if file.Type == "dir" {
				continue
			}
			if file.SHA == "" {
				return nil, errors.New("missing blob SHA")
			}
			files = append(files, file)
		}
		if page.Cursor == "" {
			return files, nil
		}
		if page.Cursor == cursor {
			return nil, errors.New("repeated tree cursor")
		}
		cursor = page.Cursor
	}
}
