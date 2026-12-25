package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestPullRequestMergeAttemptMigration(t *testing.T) {
	for _, migration := range Migrations.Sorted() {
		if migration.Name != "20261210041102" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		result := sqlmock.NewResult(0, 0)
		mock.ExpectExec("SET statement_timeout = 0").WillReturnResult(result)
		mock.ExpectExec("ALTER TABLE pull_requests ADD COLUMN merge_attempt JSONB").WillReturnResult(result)
		require.NoError(t, migration.Up(context.Background(), db, nil))
		mock.ExpectExec("SET statement_timeout = 0").WillReturnResult(result)
		mock.ExpectExec("ALTER TABLE pull_requests DROP COLUMN merge_attempt").WillReturnResult(result)
		require.NoError(t, migration.Down(context.Background(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("pull request merge attempt migration missing")
}
