package database_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// TestRepoStore_PublicToUser_SkipCountSkipsCount checks that SkipCount removes
// the COUNT query and fetches one extra row at the requested page offset.
func TestRepoStore_PublicToUser_SkipCountSkipsCount(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	db.BunDB.RegisterModel((*database.RepositoryTag)(nil))
	store := database.NewRepoStoreWithDB(db)
	scope := database.NewRepositoryAccessScope(database.RepositoryAccessPublic, nil)
	filter := &types.RepoFilter{Sort: "recently_update", SkipCount: true}

	mock.ExpectQuery(mockSQLPattern(
		`SELECT`, `FROM "repositories" AS "repository"`, `LIMIT 3 OFFSET 2`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "repository_type", "path", "name"}).
		AddRow(int64(1), "model", "org/r1", "r1").
		AddRow(int64(2), "model", "org/r2", "r2").
		AddRow(int64(3), "model", "org/r3", "r3"))
	mock.ExpectQuery(`.*`).WillReturnRows(sqlmock.NewRows([]string{"id"}))

	repos, meta, err := store.PublicToUserWithAccess(context.Background(), types.ModelRepo, scope, filter, 2, 2)
	require.NoError(t, err)
	require.Len(t, repos, 3)
	require.Equal(t, 4, meta.Total)
	require.False(t, meta.TotalExact)
	require.True(t, meta.HasMore)
}

// TestRepoStore_PublicToUser_CountsWhenNotSkipping checks that the default path
// still runs COUNT and limits the page to per rows.
func TestRepoStore_PublicToUser_CountsWhenNotSkipping(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	db.BunDB.RegisterModel((*database.RepositoryTag)(nil))
	store := database.NewRepoStoreWithDB(db)
	scope := database.NewRepositoryAccessScope(database.RepositoryAccessPublic, nil)
	filter := &types.RepoFilter{Sort: "recently_update"}

	mock.ExpectQuery(mockSQLPattern(
		`SELECT count(*)`, `FROM "repositories" AS "repository"`, `INNER JOIN models`, `IS NULL`,
	)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(10))
	mock.ExpectQuery(mockSQLPattern(
		`SELECT`, `FROM "repositories" AS "repository"`, `LIMIT 2 OFFSET 2`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "repository_type", "path", "name"}).
		AddRow(int64(1), "model", "org/r1", "r1").
		AddRow(int64(2), "model", "org/r2", "r2"))
	mock.ExpectQuery(`.*`).WillReturnRows(sqlmock.NewRows([]string{"id"}))

	repos, meta, err := store.PublicToUserWithAccess(context.Background(), types.ModelRepo, scope, filter, 2, 2)
	require.NoError(t, err)
	require.Len(t, repos, 2)
	require.Equal(t, 10, meta.Total)
	require.True(t, meta.TotalExact)
	require.True(t, meta.HasMore)
}

// TestRepoStore_PublicToUser_TrendingSkipCountSkipsCount covers the trending
// sort, which is the client's default and drives from recom_repo_scores.
func TestRepoStore_PublicToUser_TrendingSkipCountSkipsCount(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	db.BunDB.RegisterModel((*database.RepositoryTag)(nil))
	store := database.NewRepoStoreWithDB(db)
	scope := database.NewRepositoryAccessScope(database.RepositoryAccessPublic, nil)
	filter := &types.RepoFilter{Sort: "trending", SkipCount: true}

	mock.ExpectQuery(mockSQLPattern(
		`SELECT`, `FROM recom_repo_scores AS rrs`, `LIMIT 3 OFFSET 2`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "repository_type", "path", "name"}).
		AddRow(int64(1), "model", "org/r1", "r1").
		AddRow(int64(2), "model", "org/r2", "r2").
		AddRow(int64(3), "model", "org/r3", "r3"))
	mock.ExpectQuery(`.*`).WillReturnRows(sqlmock.NewRows([]string{"id"}))

	repos, meta, err := store.PublicToUserWithAccess(context.Background(), types.ModelRepo, scope, filter, 2, 2)
	require.NoError(t, err)
	require.Len(t, repos, 3)
	require.Equal(t, 4, meta.Total)
	require.False(t, meta.TotalExact)
	require.True(t, meta.HasMore)
}

// TestRepoStore_PublicToUser_SkipCountEmptyPageCountsExactly checks that an
// empty page past the end runs the exact COUNT on the same query instead of
// returning the page offset.
func TestRepoStore_PublicToUser_SkipCountEmptyPageCountsExactly(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	db.BunDB.RegisterModel((*database.RepositoryTag)(nil))
	store := database.NewRepoStoreWithDB(db)
	scope := database.NewRepositoryAccessScope(database.RepositoryAccessPublic, nil)
	filter := &types.RepoFilter{Sort: "recently_update", SkipCount: true}

	mock.ExpectQuery(mockSQLPattern(
		`SELECT`, `FROM "repositories" AS "repository"`, `LIMIT 3 OFFSET 2`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "repository_type", "path", "name"}))
	mock.ExpectQuery(mockSQLPattern(
		`SELECT count(*)`, `FROM "repositories" AS "repository"`, `INNER JOIN models`, `IS NULL`,
	)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))

	repos, meta, err := store.PublicToUserWithAccess(context.Background(), types.ModelRepo, scope, filter, 2, 2)
	require.NoError(t, err)
	require.Empty(t, repos)
	require.Equal(t, 2, meta.Total)
	require.True(t, meta.TotalExact)
	require.False(t, meta.HasMore)
}

// TestRepoStore_PublicToUser_TrendingSkipCountEmptyPageCountsExactly covers the
// same empty-page COUNT on the trending query.
func TestRepoStore_PublicToUser_TrendingSkipCountEmptyPageCountsExactly(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	db.BunDB.RegisterModel((*database.RepositoryTag)(nil))
	store := database.NewRepoStoreWithDB(db)
	scope := database.NewRepositoryAccessScope(database.RepositoryAccessPublic, nil)
	filter := &types.RepoFilter{Sort: "trending", SkipCount: true}

	mock.ExpectQuery(mockSQLPattern(
		`SELECT`, `FROM recom_repo_scores AS rrs`, `LIMIT 3 OFFSET 2`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "repository_type", "path", "name"}))
	mock.ExpectQuery(mockSQLPattern(
		`SELECT count(*)`, `FROM recom_repo_scores AS rrs`, `r.private = FALSE))`,
	)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))

	repos, meta, err := store.PublicToUserWithAccess(context.Background(), types.ModelRepo, scope, filter, 2, 2)
	require.NoError(t, err)
	require.Empty(t, repos)
	require.Equal(t, 2, meta.Total)
	require.True(t, meta.TotalExact)
	require.False(t, meta.HasMore)
}
