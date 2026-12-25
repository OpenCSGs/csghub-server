package migrations

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

func TestModerationRevisionMigration(t *testing.T) {
	raw, mock, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(raw, pgdialect.New())
	defer db.Close()
	mock.ExpectExec("CREATE TABLE repository_sensitive_check_states .*REFERENCES repositories.*ON DELETE CASCADE.*last_checked_sha.*generation").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("DROP TABLE repository_sensitive_check_states").WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, addModerationRevision(t.Context(), db))
	require.NoError(t, dropModerationRevision(t.Context(), db))
	require.NoError(t, mock.ExpectationsWereMet())
}
