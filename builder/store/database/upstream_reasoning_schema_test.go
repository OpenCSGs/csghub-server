package database_test

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun/migrate"
	"opencsg.com/csghub-server/builder/store/database/migrations"
	"opencsg.com/csghub-server/common/testutil"
)

// TestUpstreamReasoningSchemaForwardRollback verifies the SQL emitted by both migration directions.
func TestUpstreamReasoningSchemaForwardRollback(t *testing.T) {
	t.Parallel()
	db, mock := testutil.NewMockBunDB(t)
	schema := reasoningMigration(t, "20261116074529")
	require.NotNil(t, schema.Up)
	require.NotNil(t, schema.Down)

	mock.ExpectExec("^SET statement_timeout = 0;$").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("^CREATE TABLE aigateway_reasoning_profiles " + regexp.QuoteMeta("(") +
		".*profile JSONB NOT NULL.*" + regexp.QuoteMeta("UNIQUE (provider, model)") +
		".*;$").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("^ALTER TABLE ai_gateway_upstreams ADD COLUMN IF NOT EXISTS reasoning_config jsonb;$").
		WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, schema.Up(t.Context(), db, nil))

	mock.ExpectExec("^SET statement_timeout = 0;$").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("^DROP TABLE IF EXISTS aigateway_reasoning_profiles;$").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("^ALTER TABLE ai_gateway_upstreams DROP COLUMN IF EXISTS reasoning_config;$").
		WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, schema.Down(t.Context(), db, nil))
}

// reasoningMigration returns the registered migration so tests run the production SQL.
func reasoningMigration(t *testing.T, name string) migrate.Migration {
	t.Helper()
	for _, migration := range migrations.Migrations.Sorted() {
		if migration.Name == name {
			return migration
		}
	}
	t.Fatalf("migration %s is missing", name)
	return migrate.Migration{}
}
