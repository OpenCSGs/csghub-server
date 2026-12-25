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

func TestAIGatewaySecurityEventStore_Create(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAIGatewaySecurityEventStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern("INSERT INTO", "aigateway_security_events", "RETURNING", `"created_at"`)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "username", "model", "category", "reason", "policy_revision", "created_at"}).
			AddRow(1, "", "", "", "", 0, time.Now()))

	err := store.Create(context.Background(), &database.AIGatewaySecurityEvent{
		RequestID:     "sec-job-sample-1",
		JobID:         "job",
		NamespaceUUID: "ns",
		Phase:         "response",
		Verdict:       "block",
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAIGatewaySecurityEventStore_ListByRequestIDs(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAIGatewaySecurityEventStoreWithDB(db)

	t.Run("scopes by namespace and request ids", func(t *testing.T) {
		mock.ExpectQuery(mockSQLPattern("SELECT", "aigateway_security_events", "namespace_uuid", "request_id IN", "ORDER BY", "ASC")).
			WillReturnRows(sqlmock.NewRows([]string{"request_id", "phase", "verdict"}).
				AddRow("sec-1", "response", "block"))

		events, err := store.ListByRequestIDs(context.Background(), "ns", []string{"sec-1"})
		require.NoError(t, err)
		require.Len(t, events, 1)
		require.Equal(t, "block", events[0].Verdict)
	})

	t.Run("empty namespace returns nothing without a query", func(t *testing.T) {
		events, err := store.ListByRequestIDs(context.Background(), "", []string{"sec-1"})
		require.NoError(t, err)
		require.Empty(t, events)
	})
}

func TestAIGatewaySecurityEventStore_PurgeBefore(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAIGatewaySecurityEventStoreWithDB(db)
	cutoff := time.Now().Add(-24 * time.Hour)

	t.Run("drop_chunks success", func(t *testing.T) {
		mock.ExpectExec(`^SELECT drop_chunks\('aigateway_security_events', older_than => '.*'`).
			WillReturnResult(sqlmock.NewResult(0, 0))

		affected, err := store.PurgeBefore(context.Background(), cutoff)
		require.NoError(t, err)
		require.Zero(t, affected)
	})

	t.Run("falls back to delete without timescaledb", func(t *testing.T) {
		mock.ExpectExec(`^SELECT drop_chunks\('aigateway_security_events', older_than => '.*'`).
			WillReturnError(errors.New("function drop_chunks does not exist"))
		mock.ExpectExec(`^DELETE FROM.*aigateway_security_events.*created_at < '.*'`).
			WillReturnResult(sqlmock.NewResult(0, 3))

		affected, err := store.PurgeBefore(context.Background(), cutoff)
		require.NoError(t, err)
		require.EqualValues(t, 3, affected)
	})
}
