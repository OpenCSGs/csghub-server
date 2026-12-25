package database_test

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// TestSyncVersionStore_CRUD checks inserts, batch affected rows, and path/type lookup predicates.
func TestSyncVersionStore_CRUD(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewSyncVersionStoreWithDB(db)
	ctx := context.Background()
	mock.ExpectExec(mockSQLPattern(`INSERT INTO "sync_versions"`, `VALUES (1, 123, 'foo', 'model',`, `FALSE)`)).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.Create(ctx, &database.SyncVersion{Version: 1, SourceID: 123, RepoPath: "foo", RepoType: types.ModelRepo}))
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "sync_versions" AS "sync_version" WHERE (repo_path = 'foo') LIMIT 1`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"version", "source_id"}).AddRow(1, 123))
	got, err := store.FindByPath(ctx, "foo")
	require.NoError(t, err)
	require.Equal(t, int64(123), got.SourceID)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "sync_versions" AS "sync_version" WHERE (repo_path = 'foo' and repo_type = 'model') LIMIT 1`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"version", "repo_type"}).AddRow(1, "model"))
	got, err = store.FindByRepoTypeAndPath(ctx, "foo", types.ModelRepo)
	require.NoError(t, err)
	require.Equal(t, int64(1), got.Version)
	mock.ExpectExec(mockSQLPattern(`INSERT INTO "sync_versions"`, `VALUES (2, 0, 'bar', 'model',`, `FALSE)`)).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.BatchCreate(ctx, []database.SyncVersion{{Version: 2, RepoPath: "bar", RepoType: types.ModelRepo}}))
}

// TestSyncVersionStore_BatchDeleteOthers checks retained paths and repository-type scope.
func TestSyncVersionStore_BatchDeleteOthers(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectExec(mockSQLPattern(`DELETE FROM "sync_versions" AS "sync_version" WHERE (repo_path not in ('foo/bar', 'foo/baz') and repo_type = 'model')`)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	require.NoError(t, database.NewSyncVersionStoreWithDB(db).BatchDeleteOthers(context.Background(), types.ModelRepo, []string{"foo/bar", "foo/baz"}))
}

// TestSyncVersionStore_FindWithBatch checks zero-based batch offsets and version ordering.
func TestSyncVersionStore_FindWithBatch(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "sync_versions" AS "sync_version" WHERE (repo_type = 'model') ORDER BY "version" LIMIT 1 OFFSET 1`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"version", "repo_path"}).AddRow(2, "foo/bar"))
	got, err := database.NewSyncVersionStoreWithDB(db).FindWithBatch(context.Background(), types.ModelRepo, 1, 1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, int64(2), got[0].Version)
	require.Equal(t, "foo/bar", got[0].RepoPath)
}

// TestSyncVersionStore_DeleteOldVersions checks the latest-version subquery and propagates delete failures.
func TestSyncVersionStore_DeleteOldVersions(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		db, mock := newMockStoreDB(t)
		q := mock.ExpectExec(mockSQLPattern(`DELETE FROM "sync_versions" WHERE ((repo_path, repo_type, version) NOT IN (SELECT DISTINCT ON (repo_path, repo_type) "repo_path", "repo_type", "version" FROM "sync_versions" ORDER BY "repo_path", "repo_type", "version" DESC))`))
		if fail {
			q.WillReturnError(errors.New("delete failed"))
		} else {
			q.WillReturnResult(sqlmock.NewResult(0, 3))
		}
		err := database.NewSyncVersionStoreWithDB(db).DeleteOldVersions(context.Background())
		if fail {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	}
}

// TestSyncVersionStore_Complete checks the inclusive version boundary and all repository identity fields.
func TestSyncVersionStore_Complete(t *testing.T) {
	t.Parallel()
	for _, affected := range []int64{2, 0} {
		db, mock := newMockStoreDB(t)
		mock.ExpectExec(mockSQLPattern(`UPDATE "sync_versions" AS "sync_version" SET completed = TRUE WHERE (source_id = 123 AND repo_path = 'foo/bar' AND repo_type = 'model' AND version <= 110)`)).
			WillReturnResult(sqlmock.NewResult(0, affected))
		require.NoError(t, database.NewSyncVersionStoreWithDB(db).Complete(context.Background(), database.SyncVersion{SourceID: 123, RepoPath: "foo/bar", RepoType: types.ModelRepo, Version: 110}))
	}
}
