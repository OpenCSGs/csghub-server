package component

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func (c *pullRequestComponentImpl) ListPullRequestActivities(ctx context.Context, req types.ListPullRequestActivitiesReq) ([]types.PullRequestActivity, int, error) {
	pr, err := c.pullRequestForActivity(ctx, req.GetPullRequestReq, rebac.RepositoryCanRead)
	if err != nil {
		return nil, 0, err
	}
	per, page := normalizePerPage(req.Per, req.Page)
	activities, total, err := c.pullRequestStore.ListActivities(ctx, pr.ID, per, page)
	if err != nil {
		return nil, 0, err
	}
	ids := make([]int64, 0, len(activities))
	for _, activity := range activities {
		ids = append(ids, activity.UserID)
	}
	users, err := c.loadUsers(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	result := make([]types.PullRequestActivity, 0, len(activities))
	for _, activity := range activities {
		result = append(result, pullRequestActivityDTO(activity, users[activity.UserID]))
	}
	return result, total, nil
}

func (c *pullRequestComponentImpl) CreatePullRequestActivity(ctx context.Context, req types.CreatePullRequestActivityReq) (*types.PullRequestActivity, error) {
	if req.CurrentUser == "" {
		return nil, errorx.ErrForbidden
	}
	body := strings.TrimSpace(req.Body)
	permission := rebac.RepositoryCanRead
	switch req.Kind {
	case types.PullRequestComment:
		if body == "" {
			return nil, fmt.Errorf("%w: comment is required", errorx.ErrBadRequest)
		}
	case types.PullRequestApprove, types.PullRequestRequestChanges:
		permission = rebac.RepositoryCanWrite
	default:
		return nil, fmt.Errorf("%w: invalid pull request activity kind", errorx.ErrBadRequest)
	}
	if utf8.RuneCountInString(body) > 10000 {
		return nil, fmt.Errorf("%w: activity exceeds 10000 characters", errorx.ErrBadRequest)
	}
	repo, pr, err := c.pullRequestAndRepo(ctx, req.GetPullRequestReq, permission)
	if err != nil {
		return nil, err
	}
	var version types.PullRequestVersion
	if permission == rebac.RepositoryCanWrite {
		if pr.Status != database.PullRequestStatusOpen {
			return nil, fmt.Errorf("%w: reviews require an open pull request", errorx.ErrBadRequest)
		}
		version.BaseSHA, version.HeadSHA, err = c.diffRevisions(ctx, repo, pr)
		if err != nil {
			return nil, err
		}
		if !version.Matches(req.Version) {
			return nil, ErrPullRequestVersionChanged
		}
	}
	user, err := c.userStore.FindByUsername(ctx, req.CurrentUser)
	if err != nil {
		return nil, err
	}
	entry, err := c.pullRequestStore.CreateActivity(ctx, database.PullRequestActivity{
		PullRequestID: pr.ID, UserID: user.ID, BaseSHA: version.BaseSHA, HeadSHA: version.HeadSHA, Kind: req.Kind, Body: body,
	})
	if err != nil {
		return nil, err
	}
	result := pullRequestActivityDTO(*entry, &types.PullRequestUser{
		ID: user.ID, Username: user.Username, Nickname: user.NickName, Avatar: user.Avatar,
	})
	return &result, nil
}

func (c *pullRequestComponentImpl) pullRequestForActivity(ctx context.Context, req types.GetPullRequestReq, permission rebac.Permission) (*database.PullRequest, error) {
	_, pr, err := c.pullRequestAndRepo(ctx, req, permission)
	return pr, err
}

func (c *pullRequestComponentImpl) pullRequestAndRepo(ctx context.Context, req types.GetPullRequestReq, permission rebac.Permission) (*database.Repository, *database.PullRequest, error) {
	repo, err := c.findRepo(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, nil, err
	}
	allowed, err := c.repoComponent.CheckUserRepoPermission(ctx, req.CurrentUser, repo, permission)
	if err != nil {
		return nil, nil, err
	}
	if !allowed {
		return nil, nil, errorx.ErrForbidden
	}
	pr, err := c.findPullRequest(ctx, repo.ID, req.Number)
	if err != nil {
		return nil, nil, err
	}
	return repo, pr, nil
}

func pullRequestActivityDTO(entry database.PullRequestActivity, author *types.PullRequestUser) types.PullRequestActivity {
	return types.PullRequestActivity{
		Version: types.PullRequestVersion{BaseSHA: entry.BaseSHA, HeadSHA: entry.HeadSHA}, ID: entry.ID, Kind: entry.Kind, Body: entry.Body, Author: author, CreatedAt: entry.CreatedAt,
	}
}
