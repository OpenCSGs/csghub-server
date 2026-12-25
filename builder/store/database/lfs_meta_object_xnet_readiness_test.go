package database_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestLfsMetaStore_FindByRepoIDAndOIDs(t *testing.T) {
	ctx := context.Background()

	t.Run("returns only matching repository objects", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		store := database.NewLfsMetaObjectStoreWithDB(db)
		now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
		rows := sqlmock.NewRows([]string{
			"latest_commit_id", "id", "oid", "size", "repository_id", "existing",
			"xnet_used", "xnet_dispatch_status", "xnet_dispatched_at", "xnet_next_attempt_at",
			"xnet_dispatch_attempts", "created_at", "updated_at",
		}).
			AddRow("", int64(1), "oid-1", int64(10), int64(42), true, true, "completed", nil, nil, 0, now, now).
			AddRow("", int64(2), "oid-2", int64(20), int64(42), true, false, "pending", nil, nil, 0, now, now)
		mock.ExpectQuery(mockSQLPattern(
			"SELECT",
			`FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id = 42) AND (oid IN ('oid-1', 'oid-2'))`,
		)).WillReturnRows(rows)

		objects, err := store.FindByRepoIDAndOIDs(ctx, 42, []string{"oid-1", "oid-2", " oid-1 ", ""})
		require.NoError(t, err)
		require.Len(t, objects, 2)
		require.Equal(t, "oid-1", objects[0].Oid)
		require.True(t, objects[0].XnetUsed)
		require.Equal(t, "oid-2", objects[1].Oid)
		require.False(t, objects[1].XnetUsed)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty object list does not query", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		store := database.NewLfsMetaObjectStoreWithDB(db)

		objects, err := store.FindByRepoIDAndOIDs(ctx, 42, nil)
		require.NoError(t, err)
		require.Empty(t, objects)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("propagates query errors", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		store := database.NewLfsMetaObjectStoreWithDB(db)
		lookupErr := errors.New("lookup failed")
		mock.ExpectQuery(mockSQLPattern(
			"SELECT",
			`FROM "lfs_meta_objects" AS "lfs_meta_object" WHERE (repository_id = 42) AND (oid IN ('oid-1'))`,
		)).WillReturnError(lookupErr)

		objects, err := store.FindByRepoIDAndOIDs(ctx, 42, []string{"oid-1"})
		require.Nil(t, objects)
		require.ErrorIs(t, err, lookupErr)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func expectXnetMetadataRepositoryLock(mock sqlmock.Sqlmock, repoID int64) {
	mock.ExpectQuery(mockSQLPattern(
		"SELECT", `FROM "repositories" AS "repository"`, "WHERE (id = "+formatInt(repoID)+")",
		`"repository"."deleted_at" IS NULL`, "FOR SHARE",
	)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(repoID))
}

func TestLfsMetaStore_EnsureLFSMetaObjects(t *testing.T) {
	ctx := context.Background()
	const insertPattern = `^INSERT INTO "lfs_meta_objects".*ON CONFLICT \(repository_id, oid\) DO NOTHING RETURNING`

	t.Run("empty object list does not insert", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		store := database.NewLfsMetaObjectStoreWithDB(db)

		require.NoError(t, store.EnsureLFSMetaObjects(ctx, 42, nil))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("inserts missing objects and ignores duplicates", func(t *testing.T) {
		db, mock := newModelXnetStoreDB(t)
		store := database.NewLfsMetaObjectStoreWithDB(db)
		mock.ExpectBegin()
		expectXnetMetadataRepositoryLock(mock, 42)
		mock.ExpectQuery(insertPattern).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectCommit()

		require.NoError(t, store.EnsureLFSMetaObjects(ctx, 42, []database.LfsMetaObject{
			{Oid: "oid-1", Size: 10, RepositoryID: 99, XnetUsed: true},
			{Oid: " oid-1 ", Size: 10},
			{Oid: "oid-2", Size: 20},
			{Oid: "  "},
		}))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("chunks large inserts", func(t *testing.T) {
		db, mock := newModelXnetStoreDB(t)
		store := database.NewLfsMetaObjectStoreWithDB(db)
		mock.ExpectBegin()
		expectXnetMetadataRepositoryLock(mock, 42)
		mock.ExpectQuery(insertPattern).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery(insertPattern).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectCommit()
		objects := make([]database.LfsMetaObject, 0, 501)
		for i := 0; i < 501; i++ {
			objects = append(objects, database.LfsMetaObject{Oid: fmt.Sprintf("oid-%03d", i), Size: 1})
		}

		require.NoError(t, store.EnsureLFSMetaObjects(ctx, 42, objects))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("propagates insert errors", func(t *testing.T) {
		db, mock := newModelXnetStoreDB(t)
		store := database.NewLfsMetaObjectStoreWithDB(db)
		insertErr := errors.New("insert failed")
		mock.ExpectBegin()
		expectXnetMetadataRepositoryLock(mock, 42)
		mock.ExpectQuery(insertPattern).WillReturnError(insertErr)
		mock.ExpectRollback()

		err := store.EnsureLFSMetaObjects(ctx, 42, []database.LfsMetaObject{{Oid: "oid-1", Size: 10}})
		require.ErrorIs(t, err, insertErr)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestLfsMetaStore_ResumeXnetDispatchRollsBackTaskWithObjects(t *testing.T) {
	db, mock := newMockStoreDB(t)
	db.BunDB.RegisterModel((*database.RepositoryTag)(nil), (*database.CollectionRepository)(nil))
	store := database.NewLfsMetaObjectStoreWithDB(db)
	mock.ExpectBegin()
	mock.ExpectExec("SELECT pg_advisory_xact_lock_shared").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT clock_timestamp").WillReturnRows(
		sqlmock.NewRows([]string{"clock_timestamp"}).AddRow(time.Unix(100, 0)))
	mock.ExpectExec(`UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'active'`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "xnet_migration_tasks" AS "xnet_migration_task" SET status = 'running', last_message = 'Migration resumed' WHERE (id = (SELECT "repository"."current_xnet_migration_task_id"`,
		`WHERE (id = 42) AND (repository_type = 'model')`, `AND (status = 'paused')`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	dispatchErr := errors.New("dispatch unavailable")
	mock.ExpectExec(`UPDATE "lfs_meta_objects"`).WillReturnError(dispatchErr)
	mock.ExpectRollback()

	err := store.ResumeXnetDispatch(context.Background(), database.XnetDispatchResume{
		RepositoryID: 42, LeaseDuration: time.Minute, MaxAttempts: 3,
	})
	require.ErrorIs(t, err, dispatchErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestXnetMigration_StopDuringScanInvalidatesExplicitResume(t *testing.T) {
	ctx := context.Background()
	db, mock := newMockStoreDB(t)
	db.BunDB.RegisterModel((*database.RepositoryTag)(nil), (*database.CollectionRepository)(nil))
	lfsStore := database.NewLfsMetaObjectStoreWithDB(db)
	taskStore := database.NewXnetMigrationTaskStoreWithDB(db)
	fence := database.NewXnetDispatchFenceWithDB(db)

	mock.ExpectBegin()
	mock.ExpectExec("SELECT pg_advisory_xact_lock_shared").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT clock_timestamp").WillReturnRows(
		sqlmock.NewRows([]string{"clock_timestamp"}).AddRow(time.Unix(100, 0)))
	mock.ExpectExec(`UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'active'`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "xnet_migration_tasks"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "lfs_meta_objects"`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	require.NoError(t, lfsStore.ResumeXnetDispatch(ctx, database.XnetDispatchResume{
		RepositoryID: 42, LeaseDuration: time.Minute, MaxAttempts: 3,
	}))

	// The scan is running now. Another stop commits its paused intent and pauses
	// the resumed task before the resume transaction completes.
	mock.ExpectBegin()
	mock.ExpectExec("SELECT pg_advisory_xact_lock_shared").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'paused'`,
		`WHERE (id = 42) AND "repository"."deleted_at" IS NULL`,
	)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "lfs_meta_objects"`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	repoID := int64(42)
	require.NoError(t, fence.WithXnetDispatchStopFence(ctx, &repoID, func() error { return nil }))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "xnet_migration_tasks" AS "xnet_migration_task" SET last_message = 'Migration stopped', status = 'paused'`,
		`WHERE (id = 7)`, `(status NOT IN ('completed', 'failed', 'paused'))`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, taskStore.UpdateXnetMigrationTaskIfNonTerminal(
		ctx, 7, "Migration stopped", types.XnetMigrationTaskStatusPaused,
	))

	mock.ExpectBegin()
	mock.ExpectQuery(mockSQLPattern(
		"SELECT", "current_xnet_migration_task_id", "xnet_migration_intent", "WHERE (id = 42)", "FOR UPDATE",
	)).WillReturnRows(sqlmock.NewRows([]string{
		"id", "current_xnet_migration_task_id", "repository_type", "xnet_migration_intent", "default_branch",
	}).AddRow(42, 7, "model", "paused", "main"))
	mock.ExpectCommit()
	require.NoError(t, taskStore.CompleteCurrentXnetMigrationTask(ctx, types.XnetMigrationCompletion{
		RepositoryID: 42, ExpectedTaskID: 7, ExpectedBranch: "main", LastMessage: "late success",
	}))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestLfsMetaStore_UpdateOrCreateInsertLocksRepository(t *testing.T) {
	ctx := context.Background()
	db, mock := newModelXnetStoreDB(t)
	store := database.NewLfsMetaObjectStoreWithDB(db)
	now := time.Unix(100, 0)

	mock.ExpectQuery(mockSQLPattern(
		`UPDATE "lfs_meta_objects"`, "WHERE (oid = 'new-oid' and repository_id = 42)", "RETURNING *",
	)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectBegin()
	expectXnetMetadataRepositoryLock(mock, 42)
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "lfs_meta_objects"`, "VALUES (DEFAULT, DEFAULT, 'new-oid', 10, 42",
		`RETURNING "latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at"`,
	)).WillReturnRows(sqlmock.NewRows([]string{
		"latest_commit_id", "id", "xnet_dispatched_at", "xnet_next_attempt_at", "xnet_dispatch_attempts", "created_at",
	}).AddRow("", int64(1), nil, nil, 0, now))
	mock.ExpectCommit()

	created, err := store.UpdateOrCreate(ctx, database.LfsMetaObject{
		RepositoryID: 42, Oid: "new-oid", Size: 10,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), created.ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestXnetMigration_CompletionRequiresPinnedObjectsAfterReplacement(t *testing.T) {
	ctx := context.Background()
	db, mock := newModelXnetStoreDB(t)
	store := database.NewXnetMigrationTaskStoreWithDB(db)
	completion := types.XnetMigrationCompletion{RepositoryID: 42, ExpectedTaskID: 7, ExpectedBranch: "main"}
	for i := 0; i < 501; i++ {
		completion.RequiredOIDs = append(completion.RequiredOIDs, fmt.Sprintf("oid-%03d", i))
	}

	// A replacement dropped the final object while the branch still referred
	// to it. All surviving rows are migrated. Retry after it is restored.
	for _, restored := range []bool{false, true} {
		mock.ExpectBegin()
		mock.ExpectQuery(mockSQLPattern("SELECT", "current_xnet_migration_task_id", "WHERE (id = 42)", "FOR UPDATE")).
			WillReturnRows(sqlmock.NewRows([]string{"id", "current_xnet_migration_task_id", "repository_type", "xnet_migration_intent", "default_branch"}).
				AddRow(42, 7, "model", "active", "main"))
		mock.ExpectQuery(mockSQLPattern("SELECT", "FROM \"xnet_migration_tasks\"", "WHERE (id = 7)", "FOR UPDATE")).
			WillReturnRows(sqlmock.NewRows([]string{"id", "repository_id", "status"}).AddRow(7, 42, "running"))
		mock.ExpectQuery(mockSQLPattern("SELECT EXISTS", "repository_id = 42 AND xnet_used = false))")).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		const migrated = "repository_id = 42 AND xnet_used = true"
		mock.ExpectQuery(mockSQLPattern("SELECT count", migrated, "oid IN ('oid-000'", "'oid-499'))")).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(500))
		last := mock.ExpectQuery(mockSQLPattern("SELECT count", migrated, "oid IN ('oid-500'))"))
		if !restored {
			last.WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
			mock.ExpectRollback()
			require.ErrorIs(t, store.CompleteCurrentXnetMigrationTask(ctx, completion), errorx.ErrXnetMigrationRevalidate)
			continue
		}
		last.WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectExec(mockSQLPattern("UPDATE", "xnet_migration_tasks", "status = 'completed'", "WHERE (id = 7)")).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(mockSQLPattern("UPDATE", "repositories", "xnet_enabled = TRUE", "WHERE (id = 42)", "IS NULL")).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		require.NoError(t, store.CompleteCurrentXnetMigrationTask(ctx, completion))
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
