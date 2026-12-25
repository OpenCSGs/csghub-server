package database_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

// TestRepositoryStatisticsStore_Create checks insert columns, sizes, and returned identity.
func TestRepositoryStatisticsStore_Create(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryStatisticsStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "repository_statistics"`,
		`VALUES (DEFAULT, 42, 'main', 100, 40, 60, 10, DEFAULT, DEFAULT) RETURNING`,
		`"updated_at"`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	stats := &database.RepositoryStatistics{RepositoryID: 42, Branch: "main", TotalSize: 100, NonLfsSize: 40, LfsSize: 60, LastCommitSize: 10}
	require.NoError(t, store.Create(context.Background(), stats))
	require.Equal(t, int64(7), stats.ID)
}

// TestRepositoryStatisticsStore_FindByRepositoryID checks repository scope and numeric field mapping.
func TestRepositoryStatisticsStore_FindByRepositoryID(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryStatisticsStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "repository_statistics" WHERE (repository_id = 42)`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "repository_id", "branch", "total_size", "non_lfs_size", "lfs_size", "last_commit_size"}).AddRow(7, 42, "dev", 100, 40, 60, 10))
	got, err := store.FindByRepositoryID(context.Background(), 42)
	require.NoError(t, err)
	require.Equal(t, int64(42), got.RepositoryID)
	require.Equal(t, "dev", got.Branch)
	require.Equal(t, int64(100), got.TotalSize)
	require.Equal(t, int64(40), got.NonLfsSize)
	require.Equal(t, int64(60), got.LfsSize)
	require.Equal(t, int64(10), got.LastCommitSize)
}

// TestRepositoryStatisticsStore_FindByRepositoryIDAndBranch checks repository scope and numeric field mapping.
func TestRepositoryStatisticsStore_FindByRepositoryIDAndBranch(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryStatisticsStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "repository_statistics" WHERE (repository_id = 42 AND branch = 'dev')`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "repository_id", "branch", "total_size", "non_lfs_size", "lfs_size", "last_commit_size"}).AddRow(7, 42, "dev", 100, 40, 60, 10))
	got, err := store.FindByRepositoryIDAndBranch(context.Background(), 42, "dev")
	require.NoError(t, err)
	require.Equal(t, int64(42), got.RepositoryID)
	require.Equal(t, "dev", got.Branch)
	require.Equal(t, int64(100), got.TotalSize)
	require.Equal(t, int64(40), got.NonLfsSize)
	require.Equal(t, int64(60), got.LfsSize)
	require.Equal(t, int64(10), got.LastCommitSize)
}

// TestRepositoryStatisticsStore_Update checks all size updates and the record ID.
func TestRepositoryStatisticsStore_Update(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryStatisticsStoreWithDB(db)
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "repository_statistics" AS "repository_statistics" SET`,
		`"repository_id" = 42, "branch" = 'dev', "total_size" = 200, "non_lfs_size" = 80, "lfs_size" = 120, "last_commit_size" = 20`,
		`WHERE (id = 7)`,
	)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.Update(context.Background(), &database.RepositoryStatistics{ID: 7, RepositoryID: 42, Branch: "dev", TotalSize: 200, NonLfsSize: 80, LfsSize: 120, LastCommitSize: 20}))
}

// TestRepositoryStatisticsStore_Delete checks delete scope and database errors.
func TestRepositoryStatisticsStore_Delete(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryStatisticsStoreWithDB(db)
	query := mockSQLPattern(`DELETE FROM "repository_statistics" AS "repository_statistics" WHERE (id = 7)`)
	mock.ExpectExec(query).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.Delete(context.Background(), &database.RepositoryStatistics{ID: 7}))
	mock.ExpectExec(query).WillReturnError(errors.New("delete failed"))
	require.Error(t, store.Delete(context.Background(), &database.RepositoryStatistics{ID: 7}))
}

// TestRepositoryStatisticsStore_BatchUpdate checks per-record updates and stops after a write failure.
func TestRepositoryStatisticsStore_BatchUpdate(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			store := database.NewRepositoryStatisticsStoreWithDB(db)
			first := mock.ExpectExec(mockSQLPattern(`UPDATE "repository_statistics"`, `"total_size" = 100`, `WHERE (id = 1)`))
			if fail {
				first.WillReturnError(errors.New("update failed"))
			} else {
				first.WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec(mockSQLPattern(
					`UPDATE "repository_statistics"`,
					`"total_size" = 200`,
					`WHERE (id = 2)`,
				)).
					WillReturnResult(sqlmock.NewResult(0, 1))
			}
			err := store.BatchUpdate(context.Background(), []*database.RepositoryStatistics{{ID: 1, TotalSize: 100}, {ID: 2, TotalSize: 200}})
			if fail {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestRepositoryStatisticsStore_FindByRepositoryIDs checks IN filtering and the empty-input fast path.
func TestRepositoryStatisticsStore_FindByRepositoryIDs(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryStatisticsStoreWithDB(db)
	got, err := store.FindByRepositoryIDs(context.Background(), nil)
	require.NoError(t, err)
	require.Empty(t, got)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "repository_statistics" WHERE (repository_id IN (42, 43))`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"repository_id", "total_size"}).AddRow(42, 100).AddRow(43, 200))
	got, err = store.FindByRepositoryIDs(context.Background(), []int64{42, 43})
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, int64(42), got[0].RepositoryID)
	require.Equal(t, int64(200), got[1].TotalSize)
}
