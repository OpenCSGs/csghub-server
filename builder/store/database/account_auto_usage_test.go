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

func autoUsageAggregatePattern() string {
	// The aggregate SQL is multiline, so make '.' match newlines as well.
	return "(?s)" + mockSQLPattern(
		"WITH events AS",
		"COALESCE(MAX(sku_price_currency), '')",
		"COALESCE(MAX(prompt_token), 0)",
		"COALESCE(MAX(prompt_cached_token), 0)",
		"COALESCE(MAX(completion_token), 0)",
		"COALESCE(SUM(value), 0)",
		"FROM account_statements",
		"user_uuid = 'user-1'", "request_model = 'auto'", "scene = 15",
		"is_cancel IS NULL OR is_cancel = false",
		"GROUP BY event_uuid",
		"SELECT event_date AS stat_date",
		"FROM events",
		"GROUP BY event_date, customer_id, resource_id",
		"ORDER BY event_date DESC, request_count DESC",
	)
}

func TestAccountAutoUsageStore_AggregateByRequestModel(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	day := time.Date(2026, 11, 18, 0, 0, 0, 0, time.Local)
	rows := sqlmock.NewRows([]string{
		"stat_date", "model", "resource_id", "currency", "request_count",
		"prompt_token", "prompt_cached_token", "completion_token", "value",
	}).
		AddRow(day, "fake-chat-b", "thirdparty://fake-chat-b", "CNY", int64(22), 5280.0, 3520.0, 1056.0, -0.002816).
		AddRow(day, "fake-chat", "thirdparty://fake-chat", "CNY", int64(11), 1320.0, 660.0, 264.0, -0.000924)

	mock.ExpectQuery(autoUsageAggregatePattern()).WillReturnRows(rows)

	store := database.NewAccountAutoUsageStoreWithDB(db)
	got, err := store.AggregateByRequestModel(context.Background(), "user-1", "auto", "2026-11-18", "2026-11-19")
	require.NoError(t, err)
	require.Len(t, got, 2)

	require.Equal(t, "2026-11-18", got[0].StatDate.Format("2006-01-02"))
	require.Equal(t, "fake-chat-b", got[0].Model)
	require.Equal(t, "thirdparty://fake-chat-b", got[0].ResourceID)
	require.Equal(t, "CNY", got[0].Currency)
	require.Equal(t, int64(22), got[0].RequestCount)
	require.Equal(t, 5280.0, got[0].PromptToken)
	require.Equal(t, 3520.0, got[0].PromptCachedToken)
	require.Equal(t, 1056.0, got[0].CompletionToken)
	require.InDelta(t, -0.002816, got[0].Value, 1e-12)

	require.Equal(t, "fake-chat", got[1].Model)
	require.Equal(t, int64(11), got[1].RequestCount)
}

func TestAccountAutoUsageStore_AggregateByRequestModel_Error(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(autoUsageAggregatePattern()).WillReturnError(errors.New("db down"))

	store := database.NewAccountAutoUsageStoreWithDB(db)
	_, err := store.AggregateByRequestModel(context.Background(), "user-1", "auto", "2026-11-18", "2026-11-19")
	require.ErrorContains(t, err, "db down")
}
