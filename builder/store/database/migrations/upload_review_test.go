package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestUploadReviewMigration(t *testing.T) {
	for _, m := range Migrations.Sorted() {
		if m.Name != "20261214014414" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		mock.ExpectExec("CREATE TABLE repository_upload_reviews .*REFERENCES repositories.*ON DELETE CASCADE").WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Up(context.Background(), db, nil))
		mock.ExpectExec("DROP TABLE repository_upload_reviews").WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Down(context.Background(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("missing upload review migration")
}

func TestUploadPushMigration(t *testing.T) {
	for _, m := range Migrations.Sorted() {
		if m.Name != "20261214030827" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		for _, statement := range []string{"CREATE TABLE repository_upload_pushes .*PRIMARY KEY REFERENCES repositories.*ON DELETE CASCADE.*created_at TIMESTAMP WITHOUT TIME ZONE NOT NULL DEFAULT .*AT TIME ZONE 'UTC'", "ALTER TABLE repository_upload_reviews ADD COLUMN needs_check", "ALTER TABLE repository_files ADD COLUMN upload_commit", "ALTER TABLE repository_files DROP COLUMN upload_commit", "ALTER TABLE repository_upload_reviews DROP COLUMN needs_check", "DROP TABLE repository_upload_pushes"} {
			mock.ExpectExec(statement).WillReturnResult(sqlmock.NewResult(0, 0))
		}
		require.NoError(t, m.Up(context.Background(), db, nil))
		require.NoError(t, m.Down(context.Background(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("missing upload push migration")
}

func TestUploadCheckRetriesMigration(t *testing.T) {
	for _, m := range Migrations.Sorted() {
		if m.Name != "20261215070822" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		mock.ExpectExec("ALTER TABLE repository_upload_reviews ADD COLUMN check_failures INTEGER NOT NULL DEFAULT 0 CHECK [(]check_failures >= 0[)], ADD COLUMN next_check_at TIMESTAMP WITHOUT TIME ZONE").WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Up(context.Background(), db, nil))
		mock.ExpectExec("ALTER TABLE repository_upload_reviews DROP COLUMN next_check_at, DROP COLUMN check_failures").WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Down(context.Background(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("missing upload check retries migration")
}

func TestUploadSafetyMigration(t *testing.T) {
	for _, m := range Migrations.Sorted() {
		if m.Name != "20261215125702" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		for _, change := range []string{"ADD COLUMN model_safety JSONB", "DROP COLUMN model_safety"} {
			for _, table := range []string{"reviews", "pushes"} {
				mock.ExpectExec("ALTER TABLE repository_upload_" + table + " " + change).WillReturnResult(sqlmock.NewResult(0, 0))
			}
		}
		require.NoError(t, m.Up(context.Background(), db, nil))
		require.NoError(t, m.Down(context.Background(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("missing upload safety migration")
}

func TestUploadFileVersionMigration(t *testing.T) {
	for _, m := range Migrations.Sorted() {
		if m.Name != "20261216033658" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		mock.ExpectExec("ALTER TABLE repository_files ADD COLUMN upload_version TEXT").WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Up(context.Background(), db, nil))
		mock.ExpectExec("ALTER TABLE repository_files DROP COLUMN upload_version").WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, m.Down(context.Background(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("missing upload file version migration")
}
