package trigger

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockgit "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/types"
)

func TestCleanStagingBranchesContinuesAndReportsFailures(t *testing.T) {
	ctx := context.Background()
	git := mockgit.NewMockGitServer(t)
	now := time.Now()
	const key = "01234567890123456789012345678901"
	repo := &database.Repository{ID: 7, Path: "new-owner/moved", RepositoryType: types.ModelRepo}
	oldRef := func(id int64) string {
		return commitsession.NewRepositoryBranch(key, repo.RepositoryType, id, now.Add(-2*time.Hour))
	}
	failed, busy, deleted, foreign := oldRef(repo.ID), oldRef(repo.ID), oldRef(repo.ID), oldRef(8)
	listErr, deleteErr := errors.New("list failed"), errors.New("delete failed")
	first := &database.Repository{ID: 6, Path: "owner/offline", RepositoryType: types.ModelRepo}
	git.EXPECT().GetRepoBranches(ctx, gitserver.GetBranchesReq{ExpectedRepoID: first.ID, Namespace: "owner", Name: "offline", RepoType: types.ModelRepo}).Return(nil, listErr).Once()
	git.EXPECT().GetRepoBranches(ctx, gitserver.GetBranchesReq{ExpectedRepoID: repo.ID, Namespace: "new-owner", Name: "moved", RepoType: types.ModelRepo}).Return([]types.Branch{
		{Name: failed, Commit: types.RepoBranchCommit{ID: "tip"}}, {Name: busy, Commit: types.RepoBranchCommit{ID: "tip"}}, {Name: deleted, Commit: types.RepoBranchCommit{ID: "tip"}}, {Name: foreign}, {Name: "__staging_release"},
	}, nil).Once()
	deleteRef := func(name string) interface{} {
		return mock.MatchedBy(func(r gitserver.DeleteBranchReq) bool {
			return r.ExpectedRepoID == repo.ID && r.ExpectedOldOID == "tip" && r.Ref == name && r.Namespace == "new-owner" && r.Name == "moved" && r.CommitSession
		})
	}
	git.EXPECT().DeleteRepoBranch(ctx, deleteRef(failed)).Return(deleteErr).Once()
	git.EXPECT().DeleteRepoBranch(ctx, deleteRef(deleted)).Return(nil).Once()
	cleaner := stagingBranchCleaner{git: git, now: now, key: key, ttl: time.Hour}
	git.EXPECT().DeleteRepoBranch(ctx, deleteRef(busy)).Return(gitserver.ErrBranchUpdateConflict).Once()
	n, err := cleaner.clean(ctx, []*database.Repository{first, repo})
	require.Equal(t, 1, n)
	require.ErrorIs(t, err, listErr)
	require.ErrorIs(t, err, deleteErr)
	require.NotErrorIs(t, err, gitserver.ErrBranchUpdateConflict)
}
