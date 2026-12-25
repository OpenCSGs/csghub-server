package component

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"opencsg.com/csghub-server/builder/git"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

var (
	ErrPullRequestMergeUnconfirmed = errors.New("merge outcome is unconfirmed; the source branch was retained")
	ErrPullRequestAlreadyOpen      = errors.New("an open pull request already exists for this source branch")
	ErrPullRequestTargetAdvanced   = errors.New("target branch has advanced; rebase the source branch first")
	ErrPullRequestMergeConflict    = errors.New("pull request has merge conflicts; rebase the source branch first")
	ErrPullRequestNoChanges        = errors.New("source branch has no changes to merge")
	ErrPullRequestBranchNotFound   = errors.New("pull request branch not found")
	ErrPullRequestMergeInProgress  = errors.New("a merge attempt is in progress; retry shortly")
)

const pullRequestMergeTimeout = 45 * time.Second

type pullRequestComponentImpl struct {
	pullRequestStore     database.PullRequestStore
	protectedBranchStore database.ProtectedBranchStore
	repoStore            database.RepoStore
	userStore            database.UserStore
	gitServer            gitserver.GitServer
	repoComponent        RepoComponent
}

type PullRequestComponent interface {
	CreatePullRequest(ctx context.Context, req types.CreatePullRequestReq) (*types.PullRequest, error)
	ListPullRequests(ctx context.Context, req types.ListPullRequestsReq) ([]types.PullRequest, int, error)
	GetPullRequest(ctx context.Context, req types.GetPullRequestReq) (*types.PullRequest, error)
	ListPullRequestFiles(ctx context.Context, req types.ListPullRequestFilesReq) (*types.PullRequestFilesResp, error)
	ListPullRequestActivities(ctx context.Context, req types.ListPullRequestActivitiesReq) ([]types.PullRequestActivity, int, error)
	CreatePullRequestActivity(ctx context.Context, req types.CreatePullRequestActivityReq) (*types.PullRequestActivity, error)
	ListPullRequestReviewComments(ctx context.Context, req types.ListPullRequestReviewCommentsReq) ([]types.PullRequestReviewComment, int, error)
	CreatePullRequestReview(ctx context.Context, req types.CreatePullRequestReviewReq) (*types.PullRequestReview, error)
	MergePullRequest(ctx context.Context, req types.MergePullRequestReq) (*types.MergePullRequestResp, error)
}

func NewPullRequestComponent(config *config.Config) (PullRequestComponent, error) {
	repoComponent, err := NewRepoComponent(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create repo component: %w", err)
	}
	gitServer, err := git.NewGitServer(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create git server: %w", err)
	}
	return &pullRequestComponentImpl{
		pullRequestStore:     database.NewPullRequestStore(),
		protectedBranchStore: database.NewProtectedBranchStore(),
		repoStore:            database.NewRepoStore(),
		userStore:            database.NewUserStore(),
		gitServer:            gitServer,
		repoComponent:        repoComponent,
	}, nil
}

func (c *pullRequestComponentImpl) CreatePullRequest(ctx context.Context, req types.CreatePullRequestReq) (*types.PullRequest, error) {
	repo, err := c.findRepo(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	allowed, err := c.repoComponent.CheckUserRepoPermission(ctx, req.CurrentUser, repo, rebac.RepositoryCanWrite)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errorx.ErrForbiddenMsg("users do not have permission to create pull requests in this repo")
	}
	if strings.TrimSpace(req.Title) == "" {
		return nil, fmt.Errorf("%w: title is required", errorx.ErrBadRequest)
	}
	if req.SourceBranch == "" || req.TargetBranch == "" {
		return nil, fmt.Errorf("%w: source and target branches are required", errorx.ErrBadRequest)
	}
	if req.SourceBranch == req.TargetBranch {
		return nil, fmt.Errorf("%w: source and target branches must differ", errorx.ErrBadRequest)
	}
	if _, err := c.findBranchTip(ctx, repo, req.SourceBranch); err != nil {
		return nil, err
	}
	if _, err := c.findBranchTip(ctx, repo, req.TargetBranch); err != nil {
		return nil, err
	}
	if _, err := c.pullRequestStore.FindOpenByRepoIDAndSourceBranch(ctx, repo.ID, req.SourceBranch); err == nil {
		return nil, ErrPullRequestAlreadyOpen
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, fmt.Errorf("find pull request creator: %w", err)
	}
	pr, err := c.pullRequestStore.Create(ctx, database.PullRequest{
		RepositoryID: repo.ID,
		UserID:       user.ID,
		Title:        req.Title,
		Description:  req.Description,
		SourceBranch: req.SourceBranch,
		TargetBranch: req.TargetBranch,
	})
	if err != nil {
		if errors.Is(err, errorx.ErrAlreadyExists) {
			return nil, ErrPullRequestAlreadyOpen
		}
		return nil, err
	}
	return c.toPullRequest(ctx, pr)
}

func (c *pullRequestComponentImpl) ListPullRequests(ctx context.Context, req types.ListPullRequestsReq) ([]types.PullRequest, int, error) {
	repo, err := c.findRepo(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, 0, err
	}
	allowed, err := c.repoComponent.CheckUserRepoPermission(ctx, req.CurrentUser, repo, rebac.RepositoryCanRead)
	if err != nil {
		return nil, 0, err
	}
	if !allowed {
		return nil, 0, errorx.ErrForbiddenMsg("users do not have permission to read pull requests in this repo")
	}
	if req.Status != "" && req.Status != types.PullRequestStatusOpen && req.Status != types.PullRequestStatusMerged {
		return nil, 0, fmt.Errorf("%w: invalid pull request status", errorx.ErrBadRequest)
	}
	per, page := normalizePerPage(req.Per, req.Page)
	prs, total, err := c.pullRequestStore.ListByRepoID(ctx, repo.ID, string(req.Status), per, page)
	if err != nil {
		return nil, 0, err
	}
	out, err := c.toPullRequests(ctx, prs)
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func (c *pullRequestComponentImpl) GetPullRequest(ctx context.Context, req types.GetPullRequestReq) (*types.PullRequest, error) {
	repo, err := c.findRepo(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	allowed, err := c.repoComponent.CheckUserRepoPermission(ctx, req.CurrentUser, repo, rebac.RepositoryCanRead)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errorx.ErrForbiddenMsg("users do not have permission to read pull requests in this repo")
	}
	pr, err := c.findPullRequest(ctx, repo.ID, req.Number)
	if err != nil {
		return nil, err
	}
	dto, err := c.toPullRequest(ctx, pr)
	if err != nil {
		return dto, err
	}
	dto.Version.BaseSHA, dto.Version.HeadSHA, err = c.diffRevisions(ctx, repo, pr)
	if err != nil {
		slog.WarnContext(ctx, "pull request diff version unavailable", "number", pr.Number, "error", err)
	}
	if pr.Status != database.PullRequestStatusOpen {
		return dto, nil
	}
	dto.SourceBranchDeleteBlocked, err = c.sourceBranchDeleteBlocked(ctx, repo, pr.SourceBranch)
	return dto, err
}

func (c *pullRequestComponentImpl) ListPullRequestFiles(ctx context.Context, req types.ListPullRequestFilesReq) (*types.PullRequestFilesResp, error) {
	repo, err := c.findRepo(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	allowed, err := c.repoComponent.CheckUserRepoPermission(ctx, req.CurrentUser, repo, rebac.RepositoryCanRead)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errorx.ErrForbiddenMsg("users do not have permission to read pull requests in this repo")
	}
	pr, err := c.findPullRequest(ctx, repo.ID, req.Number)
	if err != nil {
		return nil, err
	}
	left, right, err := c.diffRevisions(ctx, repo, pr)
	if err != nil {
		return nil, err
	}
	changed, err := c.gitServer.GetDiffBetweenTwoCommits(ctx, gitserver.GetDiffBetweenTwoCommitsReq{
		ExpectedRepoID: repo.ID, Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType,
		LeftCommitId: left, RightCommitId: right,
	})
	if err != nil {
		return nil, err
	}
	diffRange := gitserver.GetDiffStatsReq{
		ExpectedRepoID: repo.ID, Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType,
		LeftCommitID: left, RightCommitID: right,
	}
	stats, err := c.gitServer.GetDiffStatsBetweenTwoCommits(ctx, diffRange)
	if err != nil {
		return nil, err
	}
	files := mergePullRequestFiles(changed, stats)
	per, page := normalizePerPage(req.Per, req.Page)
	total := len(files)
	additions, deletions := 0, 0
	for _, file := range files {
		additions += file.Additions
		deletions += file.Deletions
	}
	start := total
	if page-1 <= total/per {
		start = (page - 1) * per
	}
	end := min(start+per, total)
	pageFiles := files[start:end]
	if req.IncludePatch && len(pageFiles) > 0 {
		if err := c.loadFilePatches(ctx, diffRange, pageFiles); err != nil {
			return nil, err
		}
	}
	return &types.PullRequestFilesResp{
		Version: types.PullRequestVersion{BaseSHA: left, HeadSHA: right}, Files: pageFiles, Total: total, Additions: additions, Deletions: deletions, Per: per, Page: page,
	}, nil
}

func (c *pullRequestComponentImpl) loadFilePatches(ctx context.Context, diffRange gitserver.GetDiffStatsReq, files []types.PullRequestFile) error {
	paths := make([]string, 0, len(files)*2)
	for _, file := range files {
		paths = append(paths, file.Path)
		if file.OldPath != "" && file.OldPath != file.Path {
			paths = append(paths, file.OldPath)
		}
	}
	patches, err := c.gitServer.GetFilePatches(ctx, gitserver.GetFilePatchesReq{GetDiffStatsReq: diffRange, Paths: paths})
	if err != nil {
		return err
	}
	for i := range files {
		patch, found := patches[files[i].Path]
		files[i].Patch = patch.Text
		files[i].Binary = patch.Binary
		files[i].Truncated = patch.Truncated || !found
	}
	return nil
}

func (c *pullRequestComponentImpl) MergePullRequest(ctx context.Context, req types.MergePullRequestReq) (*types.MergePullRequestResp, error) {
	repo, err := c.findRepo(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, err
	}
	allowed, err := c.repoComponent.CheckUserRepoPermission(ctx, req.CurrentUser, repo, rebac.RepositoryCanAdmin)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errorx.ErrForbiddenMsg("users do not have permission to merge pull requests in this repo")
	}
	pr, err := c.findPullRequest(ctx, repo.ID, req.Number)
	if err != nil {
		return nil, err
	}
	if pr.Status != database.PullRequestStatusOpen {
		return nil, fmt.Errorf("%w: pull request is not open", errorx.ErrBadRequest)
	}
	if req.Strategy != types.MergeStrategyMergeCommit && req.Strategy != types.MergeStrategyFastForward && req.Strategy != types.MergeStrategySquash {
		return nil, fmt.Errorf("%w: unsupported merge strategy", errorx.ErrBadRequest)
	}
	if pr.MergeAttempt != nil {
		return c.recoverMerge(ctx, repo, pr)
	}
	return c.startMerge(ctx, repo, pr, req)
}

func (c *pullRequestComponentImpl) startMerge(ctx context.Context, repo *database.Repository, pr *database.PullRequest, req types.MergePullRequestReq) (*types.MergePullRequestResp, error) {
	ctx, cancel := context.WithTimeout(ctx, pullRequestMergeTimeout)
	defer cancel()
	source, err := c.findBranchTip(ctx, repo, pr.SourceBranch)
	if err != nil {
		return nil, err
	}
	if req.ExpectedHeadSHA == "" || req.ExpectedHeadSHA != source.Commit.ID {
		return nil, ErrPullRequestVersionChanged
	}
	target, err := c.findBranchTip(ctx, repo, pr.TargetBranch)
	if err != nil {
		return nil, err
	}
	base, err := c.diffMergeBase(ctx, repo, target.Commit.ID, source.Commit.ID)
	if err != nil {
		return nil, err
	}
	if base == "" || base != req.ExpectedBaseSHA {
		return nil, ErrPullRequestVersionChanged
	}
	if base == source.Commit.ID {
		return nil, ErrPullRequestNoChanges
	}
	if req.Strategy != types.MergeStrategyMergeCommit && base != target.Commit.ID {
		return nil, ErrPullRequestTargetAdvanced
	}
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, fmt.Errorf("find pull request merger: %w", err)
	}
	attempt := database.PullRequestMergeAttempt{
		ID: uuid.NewString(), BaseSHA: target.Commit.ID, SourceSHA: source.Commit.ID,
		UserID: user.ID, Strategy: string(req.Strategy), DeleteSourceBranch: req.DeleteSourceBranch,
	}
	beforeApply := func(commitSHA string) error {
		attempt.CommitSHA = commitSHA
		attempt.StartedAt = time.Now()
		saved, err := c.pullRequestStore.SetMergeAttempt(ctx, pr.ID, "", &attempt)
		if err == nil && !saved {
			return ErrPullRequestMergeInProgress
		}
		return err
	}
	err = c.executeMerge(ctx, mergeExecution{repo: repo, pr: pr, attempt: attempt, user: user, request: req, beforeApply: beforeApply})
	if err != nil {
		if attempt.CommitSHA != "" && (errors.Is(err, ErrPullRequestTargetAdvanced) || errors.Is(err, gitserver.ErrPreReceiveRejected)) {
			// The RPC may return the rejection as the request deadline expires.
			clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if _, clearErr := c.pullRequestStore.SetMergeAttempt(clearCtx, pr.ID, attempt.ID, nil); clearErr != nil {
				slog.WarnContext(ctx, "failed to clear rejected pull request merge attempt", "error", clearErr)
			}
		}
		return nil, err
	}
	if err := c.acknowledgeMerge(ctx, pr.ID, &attempt); err != nil {
		slog.ErrorContext(ctx, "Git acknowledged pull request merge but recording acknowledgement failed",
			"repository_id", repo.ID, "pr_number", pr.Number, "attempt_id", attempt.ID, "commit_sha", attempt.CommitSHA, "error", err)
		return nil, err
	}
	return c.finishMerge(ctx, repo, pr, attempt)
}

// Only a successful Git acknowledgement can authorize recovery of this attempt.
func (c *pullRequestComponentImpl) acknowledgeMerge(ctx context.Context, prID int64, attempt *database.PullRequestMergeAttempt) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	now := time.Now()
	attempt.AppliedAt = &now
	saved, err := c.pullRequestStore.SetMergeAttempt(ctx, prID, attempt.ID, attempt)
	if err == nil && !saved {
		return ErrPullRequestMergeInProgress
	}
	return err
}

func (c *pullRequestComponentImpl) recoverMerge(ctx context.Context, repo *database.Repository, pr *database.PullRequest) (*types.MergePullRequestResp, error) {
	attempt := pr.MergeAttempt
	if attempt.AppliedAt != nil {
		return c.finishMerge(ctx, repo, pr, *attempt)
	}
	if !attempt.LeaseExpired(time.Now()) {
		return nil, ErrPullRequestMergeInProgress
	}
	// A target SHA cannot identify which writer moved the ref. Preserve the reservation
	// even if the target has moved again since the Git acknowledgement was lost.
	return nil, fmt.Errorf("%w; inspect with csghub-server repository reconcile-pr-merge %d %d (attempt %s)", ErrPullRequestMergeUnconfirmed, repo.ID, pr.Number, attempt.ID)
}

func (c *pullRequestComponentImpl) finishMerge(ctx context.Context, repo *database.Repository, pr *database.PullRequest, attempt database.PullRequestMergeAttempt) (*types.MergePullRequestResp, error) {
	// The target is already updated. Give persistence its own deadline and leave
	// the attempt in place if it needs to be recovered by a later request.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := c.pullRequestStore.UpdateMerged(ctx, attempt.MergedUpdate(pr.ID)); err != nil {
		return nil, err
	}
	deleted := c.deleteSourceBranch(ctx, repo, pr, attempt)
	updated, err := c.findPullRequest(ctx, repo.ID, pr.Number)
	if err != nil {
		return nil, err
	}
	dto, err := c.toPullRequest(ctx, updated)
	if err != nil {
		return nil, err
	}
	return &types.MergePullRequestResp{PullRequest: dto, SourceBranchDeleted: deleted}, nil
}

type mergeExecution struct {
	repo        *database.Repository
	pr          *database.PullRequest
	attempt     database.PullRequestMergeAttempt
	user        database.User
	request     types.MergePullRequestReq
	beforeApply func(string) error
}

func (c *pullRequestComponentImpl) executeMerge(ctx context.Context, merge mergeExecution) error {
	repo, pr, user, req := merge.repo, merge.pr, merge.user, merge.request
	sourceTip, targetTip := merge.attempt.SourceSHA, merge.attempt.BaseSHA
	fastForward := func(commitSHA string) error {
		if err := merge.beforeApply(commitSHA); err != nil {
			return err
		}
		return mapPullRequestMergeError(c.gitServer.FastForwardBranch(ctx, gitserver.FastForwardBranchReq{
			ExpectedRepoID: repo.ID, Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType,
			SourceCommitID: commitSHA, TargetBranch: pr.TargetBranch, ExpectedOldOID: targetTip,
			Username: user.Username, Email: user.Email,
		}))
	}
	switch req.Strategy {
	case types.MergeStrategyFastForward:
		return fastForward(sourceTip)
	case types.MergeStrategySquash:
		author, err := c.userStore.FindByID(ctx, pr.UserID)
		if err != nil {
			return fmt.Errorf("find pull request author: %w", err)
		}
		message := strings.TrimSpace(req.CommitMessage)
		if message == "" {
			message = pr.Title
			if pr.Description != "" {
				message += "\n\n" + pr.Description
			}
		}
		squashSHA, err := c.gitServer.SquashCommits(ctx, gitserver.SquashCommitsReq{
			ExpectedRepoID: repo.ID, Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType,
			StartSHA: targetTip, EndSHA: sourceTip, Message: message,
			AuthorName: author.Username, AuthorEmail: author.Email,
			Username: user.Username, Email: user.Email,
		})
		if err != nil {
			return err
		}
		return fastForward(squashSHA)
	case types.MergeStrategyMergeCommit:
		message := strings.TrimSpace(req.CommitMessage)
		if message == "" {
			message = fmt.Sprintf("Merge pull request #%d: %s", pr.Number, pr.Title)
		}
		_, err := c.gitServer.MergeBranch(ctx, gitserver.MergeBranchReq{
			ExpectedRepoID: repo.ID, Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType,
			SourceCommitID: sourceTip, TargetBranch: pr.TargetBranch, ExpectedOldOID: targetTip,
			Message: message, Username: user.Username, Email: user.Email,
			BeforeApply: merge.beforeApply,
		})
		return mapPullRequestMergeError(err)
	}
	return fmt.Errorf("%w: unsupported merge strategy", errorx.ErrBadRequest)
}

func (c *pullRequestComponentImpl) sourceBranchDeleteBlocked(ctx context.Context, repo *database.Repository, branch string) (bool, error) {
	if branch == repo.DefaultBranch {
		return true, nil
	}
	rules, err := c.protectedBranchStore.ListByRepoID(ctx, repo.ID)
	return blockedBranchDeletion(repo, rules, []string{branch}) != "", err
}

func (c *pullRequestComponentImpl) deleteSourceBranch(ctx context.Context, repo *database.Repository, pr *database.PullRequest, attempt database.PullRequestMergeAttempt) bool {
	if !attempt.DeleteSourceBranch {
		return false
	}
	err := c.removeMergedSourceBranch(ctx, repo, pr.SourceBranch, attempt)
	if err != nil {
		slog.ErrorContext(ctx, "failed to delete pull request source branch",
			slog.String("repo", repo.Path), slog.String("branch", pr.SourceBranch), slog.Any("error", err))
	}
	return err == nil
}

func (c *pullRequestComponentImpl) removeMergedSourceBranch(ctx context.Context, repo *database.Repository, branch string, attempt database.PullRequestMergeAttempt) error {
	blocked, err := c.sourceBranchDeleteBlocked(ctx, repo, branch)
	if err != nil {
		return err
	}
	if blocked {
		return errorx.ErrForbiddenMsg("the source branch is protected or is the default branch")
	}
	user, err := c.userStore.FindByID(ctx, attempt.UserID)
	if err != nil {
		return err
	}
	return c.gitServer.DeleteRepoBranch(ctx, gitserver.DeleteBranchReq{
		ExpectedRepoID: repo.ID, ExpectedOldOID: attempt.SourceSHA, UserID: attempt.UserID,
		Namespace: repoPathNamespace(repo.Path), Name: repoPathName(repo.Path), RepoType: repo.RepositoryType,
		Ref: branch, Username: user.Username, Email: user.Email,
	})
}

func (c *pullRequestComponentImpl) diffRevisions(ctx context.Context, repo *database.Repository, pr *database.PullRequest) (string, string, error) {
	if pr.Status == database.PullRequestStatusMerged {
		if pr.MergeBaseSHA != "" {
			return pr.MergeBaseSHA, pr.MergeCommitSHA, nil
		}
		commit, err := c.gitServer.GetSingleCommit(ctx, gitserver.GetRepoLastCommitReq{
			RepoType: repo.RepositoryType, Namespace: repoPathNamespace(repo.Path), Name: repoPathName(repo.Path), Ref: pr.MergeCommitSHA,
		})
		if err != nil {
			return "", "", err
		}
		if commit == nil || len(commit.Parents) == 0 {
			return "", "", fmt.Errorf("merge commit %s has no parent", pr.MergeCommitSHA)
		}
		return commit.Parents[0].SHA, pr.MergeCommitSHA, nil
	}
	source, err := c.findBranchTip(ctx, repo, pr.SourceBranch)
	if err != nil {
		return "", "", err
	}
	target, err := c.findBranchTip(ctx, repo, pr.TargetBranch)
	if err != nil {
		return "", "", err
	}
	base, err := c.diffMergeBase(ctx, repo, target.Commit.ID, source.Commit.ID)
	if err != nil {
		return "", "", err
	}
	if base == "" {
		return "", "", fmt.Errorf("no merge base for pull request %d", pr.Number)
	}
	return base, source.Commit.ID, nil
}

func (c *pullRequestComponentImpl) diffMergeBase(ctx context.Context, repo *database.Repository, targetTip, sourceTip string) (string, error) {
	return c.gitServer.FindMergeBase(ctx, gitserver.GetMergeBaseReq{
		ExpectedRepoID: repo.ID, Namespace: repoPathNamespace(repo.Path), Name: repoPathName(repo.Path), RepoType: repo.RepositoryType,
		LeftCommitID: targetTip, RightCommitID: sourceTip,
	})
}

func (c *pullRequestComponentImpl) findRepo(ctx context.Context, repoType types.RepositoryType, namespace, name string) (*database.Repository, error) {
	repo, err := c.repoStore.FindByPath(ctx, repoType, namespace, name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errorx.ErrNotFound
		}
		return nil, err
	}
	if repo == nil {
		return nil, errorx.ErrNotFound
	}
	return repo, nil
}

func (c *pullRequestComponentImpl) findPullRequest(ctx context.Context, repoID, number int64) (*database.PullRequest, error) {
	pr, err := c.pullRequestStore.FindByRepoIDAndNumber(ctx, repoID, number)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errorx.ErrNotFound
		}
		return nil, err
	}
	return pr, nil
}

func (c *pullRequestComponentImpl) findBranchTip(ctx context.Context, repo *database.Repository, branch string) (*types.Branch, error) {
	tip, err := c.gitServer.GetRepoBranchByName(ctx, gitserver.GetBranchReq{
		ExpectedRepoID: repo.ID, Namespace: repoPathNamespace(repo.Path), Name: repoPathName(repo.Path),
		RepoType: repo.RepositoryType, Ref: branch,
	})
	if err != nil {
		return nil, err
	}
	if tip == nil {
		return nil, fmt.Errorf("%w: branch %q", ErrPullRequestBranchNotFound, branch)
	}
	return tip, nil
}

func (c *pullRequestComponentImpl) toPullRequests(ctx context.Context, prs []database.PullRequest) ([]types.PullRequest, error) {
	ids := make([]int64, 0, len(prs)*2)
	for _, pr := range prs {
		ids = append(ids, pr.UserID, pr.MergedByUserID)
	}
	users, err := c.loadUsers(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]types.PullRequest, 0, len(prs))
	for i := range prs {
		out = append(out, pullRequestDTO(&prs[i], users))
	}
	return out, nil
}

func (c *pullRequestComponentImpl) toPullRequest(ctx context.Context, pr *database.PullRequest) (*types.PullRequest, error) {
	users, err := c.loadUsers(ctx, []int64{pr.UserID, pr.MergedByUserID})
	if err != nil {
		return nil, err
	}
	dto := pullRequestDTO(pr, users)
	return &dto, nil
}

func (c *pullRequestComponentImpl) loadUsers(ctx context.Context, ids []int64) (map[int64]*types.PullRequestUser, error) {
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	out := make(map[int64]*types.PullRequestUser, len(unique))
	if len(unique) == 0 {
		return out, nil
	}
	users, err := c.userStore.FindByIDs(ctx, unique)
	if err != nil {
		return nil, err
	}
	for i := range users {
		out[users[i].ID] = &types.PullRequestUser{
			ID: users[i].ID, Username: users[i].Username, Nickname: users[i].NickName, Avatar: users[i].Avatar,
		}
	}
	return out, nil
}

func pullRequestDTO(pr *database.PullRequest, users map[int64]*types.PullRequestUser) types.PullRequest {
	dto := types.PullRequest{
		ID: pr.ID, Number: pr.Number, Title: pr.Title, Description: pr.Description,
		SourceBranch: pr.SourceBranch, TargetBranch: pr.TargetBranch,
		Status: types.PullRequestStatus(pr.Status), MergeCommitSHA: pr.MergeCommitSHA,
		MergeStrategy: types.MergeStrategy(pr.MergeStrategy),
		CreatedAt:     pr.CreatedAt, UpdatedAt: pr.UpdatedAt,
	}
	dto.Author = users[pr.UserID]
	if pr.MergedByUserID > 0 {
		dto.MergedBy = users[pr.MergedByUserID]
	}
	if !pr.MergedAt.IsZero() {
		mergedAt := pr.MergedAt
		dto.MergedAt = &mergedAt
	}
	return dto
}

func mergePullRequestFiles(changed *types.GiteaCallbackPushReq, stats []gitserver.DiffStat) []types.PullRequestFile {
	statuses := make(map[string]types.PullRequestFileStatus)
	if changed != nil {
		for _, commit := range changed.Commits {
			for _, path := range commit.Added {
				statuses[path] = types.PullRequestFileAdded
			}
			for _, path := range commit.Removed {
				statuses[path] = types.PullRequestFileDeleted
			}
			for _, path := range commit.Modified {
				statuses[path] = types.PullRequestFileModified
			}
		}
	}
	files := make([]types.PullRequestFile, 0, len(stats))
	seen := make(map[string]bool, len(stats))
	for _, stat := range stats {
		status := statuses[stat.Path]
		if stat.OldPath != "" && stat.OldPath != stat.Path {
			status = types.PullRequestFileRenamed
			if statuses[stat.OldPath] == types.PullRequestFileDeleted {
				seen[stat.OldPath] = true
			}
		}
		if status == "" {
			status = types.PullRequestFileModified
		}
		files = append(files, types.PullRequestFile{
			Path: stat.Path, OldPath: stat.OldPath, Status: status,
			Additions: stat.Additions, Deletions: stat.Deletions,
		})
		seen[stat.Path] = true
	}
	for path, status := range statuses {
		if !seen[path] {
			files = append(files, types.PullRequestFile{Path: path, Status: status})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

func mapPullRequestMergeError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, gitserver.ErrBranchUpdateUnconfirmed):
		return fmt.Errorf("%w: %w", ErrPullRequestMergeUnconfirmed, err)
	case errors.Is(err, gitserver.ErrMergeConflict):
		return ErrPullRequestMergeConflict
	case errors.Is(err, gitserver.ErrNotFastForward), errors.Is(err, gitserver.ErrBranchUpdateConflict):
		return ErrPullRequestTargetAdvanced
	default:
		return err
	}
}

func normalizePerPage(per, page int) (int, int) {
	if per <= 0 {
		per = 20
	}
	if page <= 0 {
		page = 1
	}
	return per, page
}

func repoPathNamespace(path string) string {
	namespace, _, _ := strings.Cut(path, "/")
	return namespace
}

func repoPathName(path string) string {
	_, name, _ := strings.Cut(path, "/")
	return name
}
