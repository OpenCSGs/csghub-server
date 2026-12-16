package database

import (
	"context"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"regexp"
	"testing"
)

func TestHistoryAuditComparisonProjection(t *testing.T) {
	require.Equal(t, "(to_jsonb(source_row) - 'bearer_token')", historyRowContent(HistoryArchiveTable{SourceTable: "audit_logs"}, "source_row"))
	for _, table := range []string{"account_statements", "events", "account_events", "account_meterings"} {
		require.Equal(t, "to_jsonb(source_row)", historyRowContent(HistoryArchiveTable{SourceTable: table}, "source_row"))
	}
}

func TestHistoryAuditRollbackRetainsContentValidation(t *testing.T) {
	for _, different := range []bool{false, true} {
		sqlDB, mock, err := sqlmock.New()
		require.NoError(t, err)
		db := bun.NewDB(sqlDB, pgdialect.New())
		t.Cleanup(func() { _ = db.Close() })
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT COUNT`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT COUNT`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`(?s)SELECT EXISTS.*AS key_difference`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectQuery(`(?s)SELECT EXISTS.*` + regexp.QuoteMeta("(to_jsonb(active_row) - 'bearer_token')") + `.*` + regexp.QuoteMeta("(to_jsonb(backup_row) - 'bearer_token')") + `.*AS content_difference`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(different))
		if different {
			mock.ExpectRollback()
		} else {
			mock.ExpectCommit()
		}
		err = db.RunInTx(context.Background(), nil, func(ctx context.Context, tx bun.Tx) error {
			return validateHistoryRollbackEquality(ctx, tx, HistoryArchiveTable{SourceTable: "audit_logs", PrimaryKey: "id"})
		})
		if different {
			require.ErrorContains(t, err, "row content mismatch")
		} else {
			require.NoError(t, err)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestHistoryAuditCutoverRetainsContentValidation(t *testing.T) {
	for _, different := range []bool{false, true} {
		sqlDB, mock, err := sqlmock.New()
		require.NoError(t, err)
		db := bun.NewDB(sqlDB, pgdialect.New())
		t.Cleanup(func() { _ = db.Close() })
		mock.ExpectBegin()
		for _, kind := range []string{"r", "p"} {
			mock.ExpectQuery(`(?s)SELECT COALESCE.*relkind`).WillReturnRows(sqlmock.NewRows([]string{"kind"}).AddRow(kind))
		}
		mock.ExpectQuery(`SELECT to_regclass`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectQuery(`(?s)SELECT EXISTS.*pg_trigger`).WillReturnRows(sqlmock.NewRows([]string{"enabled"}).AddRow(true))
		for range 2 {
			mock.ExpectQuery(`SELECT COUNT`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		}
		mock.ExpectQuery(`(?s)SELECT EXISTS.*AS key_difference`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectQuery(`(?s)SELECT EXISTS.*` + regexp.QuoteMeta("(to_jsonb(source_row) - 'bearer_token') IS DISTINCT FROM (to_jsonb(candidate_row) - 'bearer_token')")).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(different))
		if different {
			mock.ExpectRollback()
		} else {
			mock.ExpectCommit()
		}
		err = db.RunInTx(context.Background(), nil, func(ctx context.Context, tx bun.Tx) error {
			return validateHistoryCutoverState(ctx, tx, HistoryArchiveTable{SourceTable: "audit_logs", PartitionedTable: "audit_logs_partitioned", PrimaryKey: "id"})
		})
		if different {
			require.ErrorContains(t, err, "row content mismatch")
		} else {
			require.NoError(t, err)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}
