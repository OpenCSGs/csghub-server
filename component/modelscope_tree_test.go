package component

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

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

func TestDatasetTreePageReusesFullSnapshot(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c.repositoryAccessCache = storecache.NewCacheWithClient(ctx, client)
	repo := &database.Repository{ID: 17, Source: types.LocalSource, DefaultBranch: "main"}
	c.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.DatasetRepo, "alice", "data").Return(repo, nil)
	revision := gitserver.GetRepoLastCommitReq{RepoType: types.DatasetRepo, Namespace: "alice", Name: "data", Ref: "main"}
	c.mocks.gitServer.EXPECT().GetRepoLastCommit(mock.Anything, revision).Return(&types.Commit{ID: "commit-a"}, nil).Times(6)
	c.mocks.gitServer.EXPECT().GetRepoLastCommit(mock.Anything, revision).Return(&types.Commit{ID: "commit-b"}, nil).Once()

	tree := types.GetTreeRequest{RepoType: types.DatasetRepo, Namespace: "alice", Name: "data", Recursive: true}
	for _, commit := range []string{"commit-a", "commit-b"} {
		query := tree
		query.Ref, query.Unpaged = commit, true
		files := []*types.File{{Name: commit + "-a"}, {Name: commit + "-b", Size: 123, Lfs: true, LfsSHA256: "oid"}, {Name: commit + "-c"}}
		c.mocks.gitServer.EXPECT().GetTree(mock.Anything, query).Return(&types.GetRepoFileTreeResp{Files: files}, nil).Once()
	}

	for _, tc := range []struct {
		page, size int
		names      []string
	}{
		{2, 1, []string{"commit-a-b"}}, // The first request jumps to a later page.
		{1, 1, []string{"commit-a-a"}},
		{2, 1, []string{"commit-a-b"}},
		{3, 1, []string{"commit-a-c"}},
		{2, 2, []string{"commit-a-c"}}, // Page size does not change the snapshot.
		{9, 1, nil},
		{2, 1, []string{"commit-b-b"}},
	} {
		tree.Limit = tc.size
		result, err := c.DatasetTreePage(ctx, types.DatasetTreePageRequest{Tree: tree, Page: tc.page})
		require.NoError(t, err)
		var names []string
		for _, file := range result.Files {
			names = append(names, file.Name)
			if file.Name == "commit-a-b" {
				require.True(t, file.Lfs)
				require.Equal(t, "oid", file.LfsSHA256)
				require.EqualValues(t, 123, file.Size)
			}
		}
		require.Equal(t, tc.names, names)
	}
}

func TestDatasetTreePageChecksPermissionBeforeUsingSnapshot(t *testing.T) {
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

type observedSnapshotLock struct {
	storecache.RedisClient
	waiting chan struct{}
}

func (c observedSnapshotLock) WaitLockToRun(ctx context.Context, key string, expiration time.Duration, fn func(context.Context) error) error {
	close(c.waiting)
	return c.RedisClient.WaitLockToRun(ctx, key, expiration, fn)
}

func TestDatasetSnapshotCoalescesConcurrentBuildsAcrossInstances(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c.repositoryAccessCache = storecache.NewCacheWithClient(ctx, client)
	waiting := make(chan struct{})
	other := &repoComponentImpl{git: c.git, repositoryAccessCache: observedSnapshotLock{RedisClient: c.repositoryAccessCache, waiting: waiting}}
	tree := types.GetTreeRequest{Ref: "commit"}
	started := make(chan struct{})
	release := make(chan struct{})
	c.mocks.gitServer.EXPECT().GetTree(mock.Anything, types.GetTreeRequest{Ref: "commit", Unpaged: true}).
		RunAndReturn(func(ctx context.Context, _ types.GetTreeRequest) (*types.GetRepoFileTreeResp, error) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &types.GetRepoFileTreeResp{Files: []*types.File{{Name: "first"}, {Name: "second"}}}, nil
		}).Once()

	type pageResult struct {
		tree *types.GetRepoFileTreeResp
		err  error
	}
	first, second := make(chan pageResult, 1), make(chan pageResult, 1)
	go func() {
		result, err := c.datasetSnapshotPage(ctx, tree, datasetTreePage{key: "snapshot", number: 1, size: 1})
		first <- pageResult{result, err}
	}()
	<-started
	go func() {
		result, err := other.datasetSnapshotPage(ctx, tree, datasetTreePage{key: "snapshot", number: 2, size: 1})
		second <- pageResult{result, err}
	}()
	select {
	case <-waiting:
		close(release)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("second instance did not try to join the snapshot build")
	}
	for _, tc := range []struct {
		result <-chan pageResult
		name   string
	}{{first, "first"}, {second, "second"}} {
		got := <-tc.result
		require.NoError(t, got.err)
		require.Len(t, got.tree.Files, 1)
		require.Equal(t, tc.name, got.tree.Files[0].Name)
	}
}

func TestDatasetSnapshotReadsAcrossChunksAndRebuildsAfterEviction(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c.repositoryAccessCache = storecache.NewCacheWithClient(ctx, client)

	files := make([]*types.File, datasetSnapshotChunkSize+1)
	for i := range files {
		files[i] = &types.File{Name: strconv.Itoa(i), Size: int64(i)}
	}
	tree := types.GetTreeRequest{Ref: "commit"}
	c.mocks.gitServer.EXPECT().GetTree(mock.Anything, types.GetTreeRequest{Ref: "commit", Unpaged: true}).
		Return(&types.GetRepoFileTreeResp{Files: files}, nil).Twice()

	page := datasetTreePage{key: "snapshot", number: datasetSnapshotChunkSize/3 + 1, size: 3}
	checkPage := func() {
		result, err := c.datasetSnapshotPage(ctx, tree, page)
		require.NoError(t, err)
		require.Equal(t, files[len(files)-3:], result.Files)
	}
	checkPage()
	checkPage()

	raw, err := client.Get(ctx, page.key).Result()
	require.NoError(t, err)
	var manifest datasetSnapshotManifest
	require.NoError(t, json.Unmarshal([]byte(raw), &manifest))
	require.NoError(t, client.Del(ctx, manifest.chunkKey(page.key, 1)).Err())
	checkPage()
	checkPage()
}

func TestDatasetSnapshotCanRetryAnEnumerationFailure(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c.repositoryAccessCache = storecache.NewCacheWithClient(ctx, client)

	tree := types.GetTreeRequest{Ref: "commit"}
	unpaged := types.GetTreeRequest{Ref: "commit", Unpaged: true}
	page := datasetTreePage{key: "snapshot", number: 1, size: 1}
	failure := errors.New("metadata RPC failed")
	c.mocks.gitServer.EXPECT().GetTree(mock.Anything, unpaged).Return(nil, failure).Once()
	c.mocks.gitServer.EXPECT().GetTree(mock.Anything, unpaged).Return(&types.GetRepoFileTreeResp{}, nil).Once()

	_, err := c.datasetSnapshotPage(ctx, tree, page)
	require.ErrorIs(t, err, failure)
	require.False(t, server.Exists(page.key))
	server.FastForward(31 * time.Second)

	for range 2 {
		result, err := c.datasetSnapshotPage(ctx, tree, page)
		require.NoError(t, err)
		require.Empty(t, result.Files)
	}
	require.True(t, server.Exists(page.key))
}

func TestDatasetSnapshotRejectsUnavailableCacheWithoutEnumerating(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	cache := mockcache.NewMockRedisClient(t)
	c.repositoryAccessCache = cache
	cache.EXPECT().Get(mock.Anything, "snapshot").Return("", errors.New("cache unavailable")).Once()
	result, err := c.datasetSnapshotPage(ctx, types.GetTreeRequest{Ref: "commit"}, datasetTreePage{key: "snapshot", number: 2, size: 1})
	require.ErrorIs(t, err, ErrDatasetSnapshotUnavailable)
	require.Nil(t, result)
}

type writeFailingSnapshotCache struct{ storecache.RedisClient }

func (c writeFailingSnapshotCache) Pipelined(context.Context, func(redis.Pipeliner) error) ([]redis.Cmder, error) {
	return nil, errors.New("cache rejects writes")
}

func TestDatasetSnapshotBacksOffAfterPublishFailure(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c.repositoryAccessCache = writeFailingSnapshotCache{storecache.NewCacheWithClient(ctx, client)}
	c.mocks.gitServer.EXPECT().GetTree(mock.Anything, types.GetTreeRequest{Ref: "commit", Unpaged: true}).
		Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Name: "file"}}}, nil).Once()

	page := datasetTreePage{key: "write-failure", number: 1, size: 1}
	other := &repoComponentImpl{git: c.git, repositoryAccessCache: storecache.NewCacheWithClient(ctx, client)}
	for _, instance := range []*repoComponentImpl{c.repoComponentImpl, other} {
		result, err := instance.datasetSnapshotPage(ctx, types.GetTreeRequest{Ref: "commit"}, page)
		require.ErrorIs(t, err, ErrDatasetSnapshotUnavailable)
		require.Nil(t, result)
		require.False(t, server.Exists(page.key))
	}
}

func TestDatasetSnapshotBuildSurvivesCallerCancellation(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c.repositoryAccessCache = storecache.NewCacheWithClient(ctx, client)
	started := make(chan struct{})
	release := make(chan struct{})
	c.mocks.gitServer.EXPECT().GetTree(mock.Anything, types.GetTreeRequest{Ref: "commit", Unpaged: true}).
		RunAndReturn(func(ctx context.Context, _ types.GetTreeRequest) (*types.GetRepoFileTreeResp, error) {
			close(started)
			<-release
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return &types.GetRepoFileTreeResp{Files: []*types.File{{Name: "file"}}}, nil
		}).Once()

	page := datasetTreePage{key: "disconnect", number: 1, size: 1}
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	resultErr := make(chan error, 1)
	go func() {
		_, err := c.datasetSnapshotPage(requestCtx, types.GetTreeRequest{Ref: "commit"}, page)
		resultErr <- err
	}()
	<-started
	cancel()
	err := <-resultErr
	close(release)
	require.ErrorIs(t, err, context.Canceled)
	result, err := c.datasetSnapshotPage(ctx, types.GetTreeRequest{Ref: "commit"}, page)
	require.NoError(t, err)
	require.Equal(t, []*types.File{{Name: "file"}}, result.Files)
}

type writeRejectingSnapshotCache struct{ storecache.RedisClient }

func (c writeRejectingSnapshotCache) SetNX(_ context.Context, _, _ string, _ time.Duration) (bool, error) {
	return false, errors.New("cache rejects writes")
}

func TestDatasetSnapshotChecksCacheWritesBeforeEnumerating(t *testing.T) {
	ctx := context.Background()
	c := initializeTestRepoComponent(ctx, t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c.repositoryAccessCache = writeRejectingSnapshotCache{storecache.NewCacheWithClient(ctx, client)}

	result, err := c.datasetSnapshotPage(ctx, types.GetTreeRequest{Ref: "commit"}, datasetTreePage{key: "write-rejected", number: 1, size: 1})
	require.ErrorIs(t, err, ErrDatasetSnapshotUnavailable)
	require.Nil(t, result)
}
