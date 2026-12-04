package component

import (
	"context"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func TestCreateBranchUsesDefaultCommitAndCreateOnly(t *testing.T) {
	ctx := context.Background()
	c := initializeCommitSessionTestComponent(ctx, t)
	user := database.User{Username: "alice", UUID: "alice-id"}
	c.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Once()
	expectReBACCheck(c, true)
	repo := &database.Repository{ID: 1, Path: "alice/model", DefaultBranch: "main", Private: true}
	c.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, "alice", "model").Return(repo, nil).Once()
	c.mocks.gitServer.EXPECT().GetRepoLastCommit(mock.Anything, mock.MatchedBy(func(req gitserver.GetRepoLastCommitReq) bool { return req.Ref == "main" })).Return(&types.Commit{ID: "base-sha"}, nil).Once()
	c.mocks.gitServer.EXPECT().CreateBranch(mock.Anything, mock.MatchedBy(func(req gitserver.CreateBranchReq) bool {
		return req.ExpectedRepoID == repo.ID && req.CreateOnly && req.BranchName == "feature/test" && req.CommitID == "base-sha"
	})).Return(nil).Once()
	err := c.CreateBranch(ctx, &types.CreateBranchReq{Namespace: "alice", Name: "model", RepoType: types.ModelRepo, CurrentUser: user.Username, BranchName: "feature/test"})
	require.NoError(t, err)
}
