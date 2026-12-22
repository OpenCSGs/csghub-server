package component

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestCreateHFBranch(t *testing.T) {
	for _, tt := range []struct {
		name     string
		repoType types.RepositoryType
		start    string
		base     string
		write    bool
		commit   *types.Commit
		create   error
		want     error
	}{
		{name: "model from default", repoType: types.ModelRepo, base: "refs/heads/master", write: true, commit: &types.Commit{ID: "base"}},
		{name: "dataset from custom revision", repoType: types.DatasetRepo, start: "v1", base: "v1", write: true, commit: &types.Commit{ID: "base"}},
		{name: "missing starting point", repoType: types.DatasetRepo, start: "missing", base: "missing", write: true, commit: &types.Commit{}, want: errorx.ErrGitCommitNotFound},
		{name: "write required", repoType: types.ModelRepo, want: errorx.ErrForbidden},
		{name: "concurrent creation", repoType: types.ModelRepo, base: "refs/heads/master", write: true, commit: &types.Commit{ID: "base"}, create: errorx.ErrAlreadyExists, want: errorx.ErrAlreadyExists},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			c := initializeCommitSessionTestComponent(ctx, t)
			req := types.HFCreateBranchReq{
				RepoType: tt.repoType, Namespace: "org", Name: "repo", CurrentUser: "user",
				Branch: "feature/upload", StartingPoint: tt.start,
			}
			repo := &database.Repository{ID: 17, Path: "org/repo", DefaultBranch: "master", Private: true}
			c.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(repo, nil).Once()
			c.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{Username: "user", UUID: "user-uuid"}, nil).Once()
			expectReBACCheck(c, tt.write)
			if tt.write {
				c.mocks.gitServer.EXPECT().GetRepoLastCommit(ctx, gitserver.GetRepoLastCommitReq{
					RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, Ref: tt.base,
				}).Return(tt.commit, nil).Once()
				if tt.commit.ID != "" {
					c.mocks.gitServer.EXPECT().CreateBranch(ctx, gitserver.CreateBranchReq{
						RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, ExpectedRepoID: repo.ID,
						BranchName: req.Branch, CommitID: tt.commit.ID, CreateOnly: true,
					}).Return(tt.create).Once()
				}
			}
			require.ErrorIs(t, c.CreateHFBranch(ctx, req), tt.want)
		})
	}
}

func TestCreateHFBranchRejectsInvalidName(t *testing.T) {
	ctx := context.Background()
	c := initializeCommitSessionTestComponent(ctx, t)
	for _, name := range []string{"", "HEAD", "-name", "refs/heads/other", "nested//branch", "nested/.hidden", "nested/a.lock", "a..b", "a b", "bad@{name", "trailing.", "a\n"} {
		require.ErrorIs(t, c.CreateHFBranch(ctx, types.HFCreateBranchReq{Branch: name}), ErrInvalidHFBranch, name)
	}
}
