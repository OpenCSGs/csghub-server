package database

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

func newAuditTableNameTestStore(t *testing.T) (*auditLogStoreImpl, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()); _ = db.Close() })
	return &auditLogStoreImpl{db: &DB{Operator: Operator{Core: db}, BunDB: db}}, mock
}

func TestAuditTableNamesCombineCurrentAndHistory(t *testing.T) {
	store, mock := newAuditTableNameTestStore(t)
	mock.ExpectQuery(`(?s)SELECT c.relname.*pg_class.*NOT c.relispartition.*pg_trigger`).WillReturnRows(
		sqlmock.NewRows([]string{"relname"}).AddRow("models").AddRow("users").AddRow("llm_config_model_grants").AddRow("audit_logs").AddRow("river_job").AddRow("repository_downloads"))
	mock.ExpectQuery(`(?s)WITH RECURSIVE.*table_name >.*ORDER BY.*LIMIT 1`).WillReturnRows(
		sqlmock.NewRows([]string{"table_name"}).AddRow("model").AddRow("models").AddRow("repository_downloads").AddRow("retired_table").AddRow(""))
	names, err := store.ListTableNames(context.Background(), []string{"USERS"})
	require.NoError(t, err)
	require.Equal(t, []string{"llm_config_model_grants", "model", "models", "repository_downloads", "retired_table"}, names)
}

func TestAuditTableNamesEmptyAndFailures(t *testing.T) {
	for _, stage := range []string{"empty", "catalog", "history"} {
		t.Run(stage, func(t *testing.T) {
			store, mock := newAuditTableNameTestStore(t)
			failure := errors.New("database unavailable")
			query := mock.ExpectQuery(`SELECT c.relname`)
			if stage == "catalog" {
				query.WillReturnError(failure)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"relname"}))
				history := mock.ExpectQuery(`WITH RECURSIVE`)
				if stage == "history" {
					history.WillReturnError(failure)
				} else {
					history.WillReturnRows(sqlmock.NewRows([]string{"table_name"}))
				}
			}
			names, err := store.ListTableNames(context.Background(), nil)
			if stage == "empty" {
				require.NoError(t, err)
				require.NotNil(t, names)
				require.Empty(t, names)
			} else {
				require.ErrorIs(t, err, failure)
			}
		})
	}
}
