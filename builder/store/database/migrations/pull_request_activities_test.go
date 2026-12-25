package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestPullRequestActivitiesMigration(t *testing.T) {
	for _, migration := range Migrations.Sorted() {
		if migration.Name != "20261210014343" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		result := sqlmock.NewResult(0, 0)
		mock.ExpectExec("SET statement_timeout = 0").WillReturnResult(result)
		mock.ExpectExec("ALTER TABLE pull_requests ADD COLUMN merge_base_sha").WillReturnResult(result)
		mock.ExpectExec("CREATE TABLE pull_request_activities").WillReturnResult(result)
		mock.ExpectExec("CREATE INDEX idx_pull_request_activities_pr_id").WillReturnResult(result)
		require.NoError(t, migration.Up(context.Background(), db, nil))

		mock.ExpectExec("SET statement_timeout = 0").WillReturnResult(result)
		mock.ExpectExec("DROP TABLE pull_request_activities").WillReturnResult(result)
		mock.ExpectExec("ALTER TABLE pull_requests DROP COLUMN merge_base_sha").WillReturnResult(result)
		require.NoError(t, migration.Down(context.Background(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("pull request activity migration missing")
}

func TestPullRequestVersionsMigration(t *testing.T) {
	for _, migration := range Migrations.Sorted() {
		if migration.Name != "20261210095118" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		result := sqlmock.NewResult(0, 0)
		mock.ExpectExec("SET statement_timeout = 0").WillReturnResult(result)
		mock.ExpectExec("ALTER TABLE pull_request_activities ADD COLUMN base_sha").WillReturnResult(result)
		mock.ExpectExec("ALTER TABLE IF EXISTS pull_request_reviews ADD COLUMN IF NOT EXISTS base_sha").WillReturnResult(result)
		require.NoError(t, migration.Up(context.Background(), db, nil))

		mock.ExpectExec("SET statement_timeout = 0").WillReturnResult(result)
		mock.ExpectExec("ALTER TABLE IF EXISTS pull_request_reviews DROP COLUMN IF EXISTS base_sha").WillReturnResult(result)
		mock.ExpectExec("ALTER TABLE pull_request_activities DROP COLUMN head_sha").WillReturnResult(result)
		require.NoError(t, migration.Down(context.Background(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("pull request activity migration missing")
}
