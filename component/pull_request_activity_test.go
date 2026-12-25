package component

import (
	"context"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestPullRequestComponent_CreateActivity(t *testing.T) {
	for _, tc := range []struct {
		name       string
		kind       types.PullRequestActivityKind
		permission rebac.Permission
		allowed    bool
	}{
		{"reader comments", types.PullRequestComment, rebac.RepositoryCanRead, true},
		{"writer reviews", types.PullRequestApprove, rebac.RepositoryCanWrite, true},
		{"reader cannot review", types.PullRequestRequestChanges, rebac.RepositoryCanWrite, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tester := newPullRequestTester(t)
			repo := testPullRequestRepo()
			user := testPullRequestUser()
			target := types.GetPullRequestReq{
				RepoType: types.ModelRepo, Namespace: "ns", Name: "n", Number: 2, CurrentUser: user.Username,
			}
			tester.stores.RepoMock().EXPECT().FindByPath(ctx, target.RepoType, target.Namespace, target.Name).Return(repo, nil).Once()
			tester.repo.EXPECT().CheckUserRepoPermission(ctx, user.Username, repo, tc.permission).Return(tc.allowed, nil).Once()
			input := database.PullRequestActivity{PullRequestID: 31, UserID: user.ID, Kind: tc.kind, Body: "looks good"}
			var version types.PullRequestVersion
			if tc.allowed {
				if tc.kind != types.PullRequestComment {
					version = types.PullRequestVersion{BaseSHA: "base", HeadSHA: "source"}
					input.BaseSHA, input.HeadSHA = version.BaseSHA, version.HeadSHA
					tester.git.EXPECT().GetRepoBranchByName(ctx, mock.Anything).Return(testBranch("feature", "source"), nil).Once()
					tester.git.EXPECT().GetRepoBranchByName(ctx, mock.Anything).Return(testBranch("main", "target"), nil).Once()
					tester.git.EXPECT().FindMergeBase(ctx, mock.Anything).Return("base", nil).Once()
				}
				tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(ctx, repo.ID, target.Number).
					Return(&database.PullRequest{ID: 31, Status: database.PullRequestStatusOpen}, nil).Once()
				tester.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Once()
				saved := input
				saved.ID = 42
				tester.stores.PullRequestMock().EXPECT().CreateActivity(ctx, input).Return(&saved, nil).Once()
			}
			entry, err := tester.CreatePullRequestActivity(ctx, types.CreatePullRequestActivityReq{
				GetPullRequestReq: target, Version: version, Kind: tc.kind, Body: " looks good ",
			})
			if !tc.allowed {
				require.ErrorIs(t, err, errorx.ErrForbidden)
				return
			}
			require.NoError(t, err)
			require.Equal(t, int64(42), entry.ID)
			require.Equal(t, tc.kind, entry.Kind)
			require.Equal(t, user.Username, entry.Author.Username)
		})
	}
}
