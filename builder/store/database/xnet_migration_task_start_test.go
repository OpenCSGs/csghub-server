package database_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func expectXnetStartPrefix(mock sqlmock.Sqlmock, repoID int64, now time.Time) {
	mock.ExpectBegin()
	mock.ExpectExec("SELECT pg_advisory_xact_lock_shared").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT clock_timestamp").WillReturnRows(
		sqlmock.NewRows([]string{"clock_timestamp"}).AddRow(now))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'active'`,
		"WHERE (id = "+formatInt(repoID)+`) AND "repository"."deleted_at" IS NULL`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "xnet_migration_tasks" AS "xnet_migration_task" SET status = 'running', last_message = 'Migration resumed'`,
		`WHERE (id = (SELECT "repository"."current_xnet_migration_task_id"`,
		"WHERE (id = "+formatInt(repoID)+") AND (repository_type = 'model')",
		`AND (status = 'paused')`,
	)).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE "lfs_meta_objects"`).WillReturnResult(sqlmock.NewResult(0, 0))
}

func expectModelRepositoryLock(mock sqlmock.Sqlmock, repoID, currentTaskID int64, intent string) {
	mock.ExpectQuery(mockSQLPattern(
		"SELECT", "current_xnet_migration_task_id", "repository_type", "xnet_migration_intent",
		"WHERE (id = "+formatInt(repoID)+")", "FOR UPDATE",
	)).WillReturnRows(sqlmock.NewRows([]string{
		"id", "current_xnet_migration_task_id", "repository_type", "xnet_migration_intent",
	}).AddRow(repoID, currentTaskID, "model", intent))
}

func expectModelTaskSelect(mock sqlmock.Sqlmock, taskID, repoID int64, status string, now time.Time) {
	mock.ExpectQuery(mockSQLPattern(
		`SELECT "xnet_migration_task"."id"`, "WHERE (id = "+formatInt(taskID)+")",
	)).WillReturnRows(sqlmock.NewRows([]string{
		"id", "repository_id", "last_message", "status", "created_at", "updated_at",
	}).AddRow(taskID, repoID, "", status, now, now))
}

func expectNewModelTask(mock sqlmock.Sqlmock, repoID, taskID int64, now time.Time) {
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "xnet_migration_tasks"`,
		"VALUES (DEFAULT, "+formatInt(repoID)+", '', 'pending', DEFAULT, DEFAULT)",
		`RETURNING "id", "created_at", "updated_at"`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(taskID, now, now))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "repositories" AS "repository" SET current_xnet_migration_task_id = `+formatInt(taskID),
		"WHERE (id = "+formatInt(repoID)+`) AND "repository"."deleted_at" IS NULL`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
}

func formatInt(value int64) string {
	return strconv.FormatInt(value, 10)
}

func newModelXnetStoreDB(t *testing.T) (*database.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock := newMockStoreDB(t)
	db.BunDB.RegisterModel((*database.RepositoryTag)(nil), (*database.CollectionRepository)(nil))
	return db, mock
}

func TestXnetMigrationTaskStore_StartModelMigrationCreatesTaskWithResume(t *testing.T) {
	ctx := context.Background()
	db, mock := newModelXnetStoreDB(t)
	store := database.NewXnetMigrationTaskStoreWithDB(db)
	now := time.Unix(100, 0)

	expectXnetStartPrefix(mock, 42, now)
	expectModelRepositoryLock(mock, 42, 0, "active")
	expectNewModelTask(mock, 42, 1, now)
	mock.ExpectCommit()

	task, err := store.StartModelXnetMigration(ctx, database.XnetDispatchResume{
		RepositoryID: 42, LeaseDuration: time.Minute, MaxAttempts: 3,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), task.ID)
	require.Equal(t, int64(42), task.RepositoryID)
	require.Equal(t, types.XnetMigrationTaskStatusPending, task.Status)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestXnetMigrationTaskStore_StartModelMigrationPreservesCompletedTask(t *testing.T) {
	ctx := context.Background()
	db, mock := newModelXnetStoreDB(t)
	store := database.NewXnetMigrationTaskStoreWithDB(db)
	now := time.Unix(100, 0)

	for i := 0; i < 2; i++ {
		expectXnetStartPrefix(mock, 42, now)
		expectModelRepositoryLock(mock, 42, 7, "active")
		expectModelTaskSelect(mock, 7, 42, string(types.XnetMigrationTaskStatusCompleted), now)
		mock.ExpectCommit()

		task, err := store.StartModelXnetMigration(ctx, database.XnetDispatchResume{
			RepositoryID: 42, LeaseDuration: time.Minute, MaxAttempts: 3,
		})
		require.NoError(t, err)
		require.Equal(t, int64(7), task.ID)
		require.Equal(t, types.XnetMigrationTaskStatusCompleted, task.Status)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestXnetMigrationTaskStore_StartModelMigrationRollsBackTaskCreationFailure(t *testing.T) {
	ctx := context.Background()
	db, mock := newModelXnetStoreDB(t)
	store := database.NewXnetMigrationTaskStoreWithDB(db)
	now := time.Unix(100, 0)

	// Intent, task, and dispatch resume share one pause-fenced transaction, so
	// a failure while selecting or creating the task rolls the start back.
	expectXnetStartPrefix(mock, 42, now)
	expectModelRepositoryLock(mock, 42, 0, "active")
	insertErr := errors.New("task insert failed")
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "xnet_migration_tasks"`, "VALUES (DEFAULT, 42, '', 'pending', DEFAULT, DEFAULT)",
		`RETURNING "id", "created_at", "updated_at"`,
	)).WillReturnError(insertErr)
	mock.ExpectRollback()

	_, err := store.StartModelXnetMigration(ctx, database.XnetDispatchResume{
		RepositoryID: 42, LeaseDuration: time.Minute, MaxAttempts: 3,
	})
	require.ErrorIs(t, err, insertErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestXnetMigrationTaskStore_EnsureActiveModelTaskRespectsPause(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(100, 0)
	for _, tc := range []struct {
		name          string
		currentTaskID int64
	}{
		{name: "paused task is returned", currentTaskID: 7},
		{name: "paused repository without task is left empty", currentTaskID: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newModelXnetStoreDB(t)
			store := database.NewXnetMigrationTaskStoreWithDB(db)
			mock.ExpectBegin()
			mock.ExpectExec("SELECT pg_advisory_xact_lock_shared").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
			expectModelRepositoryLock(mock, 42, tc.currentTaskID, "paused")
			if tc.currentTaskID != 0 {
				expectModelTaskSelect(mock, tc.currentTaskID, 42, string(types.XnetMigrationTaskStatusCompleted), now)
			}
			mock.ExpectCommit()

			task, err := store.EnsureActiveModelXnetMigrationTask(ctx, 42)
			require.NoError(t, err)
			require.Equal(t, tc.currentTaskID, task.ID)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestXnetMigrationTaskStore_EnsureActiveModelTaskReplacesTerminalTask(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(100, 0)
	for _, tc := range []struct {
		name          string
		currentTaskID int64
		taskStatus    types.XnetMigrationTaskStatus
		unmigrated    bool
		wantTaskID    int64
		wantStatus    types.XnetMigrationTaskStatus
	}{
		{name: "active pending task is reused", currentTaskID: 7, taskStatus: types.XnetMigrationTaskStatusPending, wantTaskID: 7, wantStatus: types.XnetMigrationTaskStatusPending},
		{name: "active running task is reused", currentTaskID: 7, taskStatus: types.XnetMigrationTaskStatusRunning, wantTaskID: 7, wantStatus: types.XnetMigrationTaskStatusRunning},
		{name: "active failed task is replaced", currentTaskID: 7, taskStatus: types.XnetMigrationTaskStatusFailed, unmigrated: true, wantTaskID: 2, wantStatus: types.XnetMigrationTaskStatusPending},
		{name: "active completed task is replaced", currentTaskID: 7, taskStatus: types.XnetMigrationTaskStatusCompleted, unmigrated: true, wantTaskID: 2, wantStatus: types.XnetMigrationTaskStatusPending},
		{name: "active completed task with no unmigrated objects is preserved", currentTaskID: 7, taskStatus: types.XnetMigrationTaskStatusCompleted, wantTaskID: 7, wantStatus: types.XnetMigrationTaskStatusCompleted},
		{name: "active repository without task gets a new task", currentTaskID: 0, wantTaskID: 2, wantStatus: types.XnetMigrationTaskStatusPending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newModelXnetStoreDB(t)
			store := database.NewXnetMigrationTaskStoreWithDB(db)
			mock.ExpectBegin()
			mock.ExpectExec("SELECT pg_advisory_xact_lock_shared").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
			expectModelRepositoryLock(mock, 42, tc.currentTaskID, "active")
			if tc.currentTaskID != 0 {
				expectModelTaskSelect(mock, tc.currentTaskID, 42, string(tc.taskStatus), now)
			}
			if tc.currentTaskID != 0 && (tc.taskStatus == types.XnetMigrationTaskStatusCompleted || tc.taskStatus == types.XnetMigrationTaskStatusFailed) {
				expectModelUnmigratedExists(mock, 42, tc.unmigrated)
			}
			if tc.wantTaskID != tc.currentTaskID {
				expectNewModelTask(mock, 42, tc.wantTaskID, now)
			}
			mock.ExpectCommit()

			task, err := store.EnsureActiveModelXnetMigrationTask(ctx, 42)
			require.NoError(t, err)
			require.Equal(t, tc.wantTaskID, task.ID)
			require.Equal(t, tc.wantStatus, task.Status)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func expectModelUnmigratedExists(mock sqlmock.Sqlmock, repoID int64, exists bool) {
	mock.ExpectQuery(mockSQLPattern(
		"SELECT EXISTS", `FROM "lfs_meta_objects" AS "lfs_meta_object"`,
		"WHERE (repository_id = "+formatInt(repoID)+" AND xnet_used = false))",
	)).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(exists))
}

func expectModelTaskPauseTx(mock sqlmock.Sqlmock, affected int64) {
	mock.ExpectBegin()
	mock.ExpectExec("SELECT pg_advisory_xact_lock_shared").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "xnet_migration_tasks".*repository_type = 'model'.*xnet_migration_intent = 'paused'.*status NOT IN \('completed', 'failed', 'paused'\)`).
		WillReturnResult(sqlmock.NewResult(0, affected))
	mock.ExpectCommit()
}

func TestXnetMigrationTaskStore_PauseCurrentModelTaskHonorsPausedIntent(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		affected int64
	}{
		{name: "paused intent pauses the current task", affected: 1},
		{name: "resumed intent leaves the current task running", affected: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newModelXnetStoreDB(t)
			store := database.NewXnetMigrationTaskStoreWithDB(db)
			expectModelTaskPauseTx(mock, tc.affected)

			require.NoError(t, store.PauseCurrentModelXnetMigrationTask(ctx, 42))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestXnetMigrationTaskStore_StopAfterResumeDoesNotPauseResumedTask(t *testing.T) {
	ctx := context.Background()
	db, mock := newModelXnetStoreDB(t)
	lfsStore := database.NewLfsMetaObjectStoreWithDB(db)
	taskStore := database.NewXnetMigrationTaskStoreWithDB(db)
	fence := database.NewXnetDispatchFenceWithDB(db)
	now := time.Unix(100, 0)
	repoID := int64(42)

	// The old stop commits its paused intent first.
	mock.ExpectBegin()
	mock.ExpectExec("SELECT pg_advisory_xact_lock_shared").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "repositories" AS "repository" SET xnet_migration_intent = 'paused'`,
		`WHERE (id = 42) AND "repository"."deleted_at" IS NULL`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "lfs_meta_objects"`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	require.NoError(t, fence.WithXnetDispatchStopFence(ctx, &repoID, func() error { return nil }))

	// A newer resume wins before the old stop reaches its task pause.
	expectXnetStartPrefix(mock, 42, now)
	mock.ExpectCommit()
	require.NoError(t, lfsStore.ResumeXnetDispatch(ctx, database.XnetDispatchResume{
		RepositoryID: 42, LeaseDuration: time.Minute, MaxAttempts: 3,
	}))

	// The old stop's conditional pause sees the active intent and updates no task.
	expectModelTaskPauseTx(mock, 0)
	require.NoError(t, taskStore.PauseCurrentModelXnetMigrationTask(ctx, 42))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestXnetMigrationTaskStore_FailModelTaskHonorsCurrentTaskAndActiveIntent(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		affected int64
	}{
		{name: "current active task is marked failed", affected: 1},
		{name: "paused or replaced task is left untouched", affected: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newModelXnetStoreDB(t)
			store := database.NewXnetMigrationTaskStoreWithDB(db)
			mock.ExpectBegin()
			mock.ExpectExec("SELECT pg_advisory_xact_lock_shared").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`UPDATE "xnet_migration_tasks".*current_xnet_migration_task_id = 9.*xnet_migration_intent = 'active'.*repository_id = 42 OR repository_id = 0.*status NOT IN \('completed', 'failed', 'paused'\)`).
				WillReturnResult(sqlmock.NewResult(0, tc.affected))
			mock.ExpectCommit()

			require.NoError(t, store.FailModelXnetMigrationTask(ctx, 42, 9, "Migration failed: git unavailable"))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
