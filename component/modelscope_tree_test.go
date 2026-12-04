package component

import (
	"context"
	"database/sql"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcache "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/git/gitserver"
	storecache "opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestDatasetTreePageReusesCommitCursors(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c.repositoryAccessCache = storecache.NewCacheWithClient(ctx, client)
	repo := &database.Repository{ID: 17, Source: types.LocalSource, DefaultBranch: "main"}
	c.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.DatasetRepo, "alice", "data").Return(repo, nil)
	revision := gitserver.GetRepoLastCommitReq{RepoType: types.DatasetRepo, Namespace: "alice", Name: "data", Ref: "main"}
	c.mocks.gitServer.EXPECT().GetRepoLastCommit(mock.Anything, revision).Return(&types.Commit{ID: "commit-a"}, nil).Times(4)
	c.mocks.gitServer.EXPECT().GetRepoLastCommit(mock.Anything, revision).Return(&types.Commit{ID: "commit-b"}, nil).Once()

	tree := types.GetTreeRequest{RepoType: types.DatasetRepo, Namespace: "alice", Name: "data", Recursive: true, Limit: 1}
	expectTree := func(commit, cursor, next, file string) {
		query := tree
		query.Ref, query.Cursor = commit, cursor
		c.mocks.gitServer.EXPECT().GetTree(mock.Anything, query).Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Name: file}}, Cursor: next}, nil).Once()
	}
	expectTree("commit-a", "", "page-2", "a")
	expectTree("commit-a", "page-2", "page-3", "b")
	expectTree("commit-a", "page-3", "", "c")
	expectTree("commit-b", "", "new-page-2", "new-a")
	expectTree("commit-b", "new-page-2", "", "new-b")

	for _, tc := range []struct {
		page int
		file string
	}{{1, "a"}, {2, "b"}, {3, "c"}, {4, ""}, {2, "new-b"}} {
		result, err := c.DatasetTreePage(ctx, types.DatasetTreePageRequest{Tree: tree, Page: tc.page})
		require.NoError(t, err)
		if tc.file == "" {
			require.Empty(t, result.Files)
		} else {
			require.Len(t, result.Files, 1)
			require.Equal(t, tc.file, result.Files[0].Name)
		}
	}
}

func TestDatasetTreePageChecksPermissionBeforeUsingCursor(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	c.repositoryAccessCache = mockcache.NewMockRedisClient(t)
	c.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.DatasetRepo, "alice", "private").Return(&database.Repository{ID: 18, Private: true}, nil).Once()
	result, err := c.DatasetTreePage(ctx, types.DatasetTreePageRequest{
		Tree: types.GetTreeRequest{Namespace: "alice", Name: "private", Limit: 1}, Page: 2,
	})
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, result)
}

func TestDatasetTreePageUsesDirectOffsetForStoredMetadata(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	c.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.DatasetRepo, "alice", "remote").Return(&database.Repository{ID: 19, Source: types.OpenCSGSource}, nil).Once()
	c.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, int64(19)).Return(nil, sql.ErrNoRows).Once()
	c.mocks.stores.FileMock().EXPECT().FindByParentPath(ctx, int64(19), "/", &types.OffsetPagination{Limit: 200, Offset: 400}).Return([]database.File{{Name: "third-page"}}, nil).Once()
	result, err := c.DatasetTreePage(ctx, types.DatasetTreePageRequest{
		Tree: types.GetTreeRequest{Namespace: "alice", Name: "remote", Limit: 200}, Page: 3,
	})
	require.NoError(t, err)
	require.Len(t, result.Files, 1)
	require.Equal(t, "third-page", result.Files[0].Name)
}
