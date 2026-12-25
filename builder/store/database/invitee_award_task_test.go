package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

// TestInviteeAwardTaskStore_Enqueue checks a new trigger inserts a pending task
// or reopens the existing one under a new generation, keeping its attempt
// history, and returns the key of this request.
func TestInviteeAwardTaskStore_Enqueue(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	next := time.Date(2026, 11, 30, 2, 5, 0, 0, time.UTC)
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "invitee_award_tasks" AS "invitee_award_task" ("invitee_uuid", "status", "next_attempt_at")`,
		`VALUES ('invitee', 'pending', '2026-11-30 02:05:00+00:00')`,
		`ON CONFLICT (invitee_uuid) DO UPDATE SET status = EXCLUDED.status, next_attempt_at = EXCLUDED.next_attempt_at, generation = invitee_award_task.generation + 1, updated_at = now()`,
		`RETURNING generation`,
	)).WillReturnRows(sqlmock.NewRows([]string{"generation"}).AddRow(4))

	key, err := database.NewInviteeAwardTaskStoreWithDB(db).Enqueue(context.Background(), database.InviteeAwardTask{
		InviteeUUID: "invitee", NextAttemptAt: next,
	})
	require.NoError(t, err)
	require.Equal(t, database.InviteeAwardTaskKey{InviteeUUID: "invitee", Generation: 4}, key)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInviteeAwardTaskStore_EnqueueError(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	cause := errors.New("db down")
	mock.ExpectQuery(mockSQLPattern(`INSERT INTO "invitee_award_tasks"`, ``)).WillReturnError(cause)

	_, err := database.NewInviteeAwardTaskStoreWithDB(db).Enqueue(context.Background(), database.InviteeAwardTask{InviteeUUID: "invitee"})
	require.ErrorIs(t, err, cause)
}

// TestInviteeAwardTaskStore_ListDue checks only due pending tasks are paged by
// id, with the generation each attempt must settle.
func TestInviteeAwardTaskStore_ListDue(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	now := time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC)
	mock.ExpectQuery(mockSQLPattern(
		`SELECT`,
		`FROM "invitee_award_tasks" AS "invitee_award_task"`,
		`WHERE (status = 'pending') AND (next_attempt_at <= '2026-11-30 02:00:00+00:00') AND (id > 5)`,
		`ORDER BY "id" ASC LIMIT 20`,
	)).WillReturnRows(sqlmock.NewRows([]string{"id", "invitee_uuid", "attempts", "generation"}).AddRow(6, "invitee", 2, 3))

	tasks, err := database.NewInviteeAwardTaskStoreWithDB(db).ListDue(context.Background(), now, 5, 20)
	require.NoError(t, err)
	require.Equal(t, []database.InviteeAwardTask{{ID: 6, InviteeUUID: "invitee", Attempts: 2, Generation: 3}}, tasks)
	require.Equal(t, database.InviteeAwardTaskKey{InviteeUUID: "invitee", Generation: 3}, tasks[0].Key())
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestInviteeAwardTaskStore_MarkDone checks an attempt settles only the request
// generation it belongs to, so a stale attempt cannot close a reopened task.
func TestInviteeAwardTaskStore_MarkDone(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "invitee_award_tasks" AS "invitee_award_task" SET status = 'done', last_error = NULL, updated_at = now()`,
		`WHERE (invitee_uuid = 'invitee') AND (generation = 2)`,
	)).WillReturnResult(sqlmock.NewResult(0, 0))

	key := database.InviteeAwardTaskKey{InviteeUUID: "invitee", Generation: 2}
	require.NoError(t, database.NewInviteeAwardTaskStoreWithDB(db).MarkDone(context.Background(), key))
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestInviteeAwardTaskStore_MarkFailed checks a failure counts an attempt and
// schedules the retry only for the current, still pending request.
func TestInviteeAwardTaskStore_MarkFailed(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	next := time.Date(2026, 11, 30, 2, 5, 0, 0, time.UTC)
	mock.ExpectExec(mockSQLPattern(
		`UPDATE "invitee_award_tasks" AS "invitee_award_task" SET attempts = attempts + 1, next_attempt_at = '2026-11-30 02:05:00+00:00', last_error = 'sso timeout', updated_at = now()`,
		`WHERE (invitee_uuid = 'invitee') AND (generation = 2) AND (status = 'pending')`,
	)).WillReturnResult(sqlmock.NewResult(0, 1))

	key := database.InviteeAwardTaskKey{InviteeUUID: "invitee", Generation: 2}
	require.NoError(t, database.NewInviteeAwardTaskStoreWithDB(db).MarkFailed(context.Background(), key, next, "sso timeout"))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInviteeAwardTaskStore_MarkFailedError(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	cause := errors.New("db down")
	mock.ExpectExec(mockSQLPattern(`UPDATE "invitee_award_tasks"`, ``)).WillReturnError(cause)

	err := database.NewInviteeAwardTaskStoreWithDB(db).MarkFailed(context.Background(), database.InviteeAwardTaskKey{InviteeUUID: "invitee"}, time.Now(), "x")
	require.ErrorIs(t, err, cause)
}
