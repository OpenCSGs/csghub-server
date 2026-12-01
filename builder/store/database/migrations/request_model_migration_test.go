package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

const requestModelMigrationName = "20261118142324"

func requestModelMigration(t *testing.T) (up, down func(context.Context, *bun.DB) error) {
	t.Helper()
	for _, migration := range Migrations.Sorted() {
		if migration.Name == requestModelMigrationName {
			return func(ctx context.Context, db *bun.DB) error { return migration.Up(ctx, db, nil) },
				func(ctx context.Context, db *bun.DB) error { return migration.Down(ctx, db, nil) }
		}
	}
	t.Fatal("request_model migration is not registered")
	return nil, nil
}

func newMigrationMockDB(t *testing.T) (*bun.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	db := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() { _ = db.Close() })
	return db, mock
}

func expectColumnAddedToAllTopologies(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectExec(`ALTER TABLE account_statements ADD COLUMN IF NOT EXISTS request_model`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`ALTER TABLE IF EXISTS account_statements_partitioned ADD COLUMN IF NOT EXISTS request_model`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	// The post-cutover reverse-sync table is written with INSERT ... SELECT NEW.*,
	// so it must receive the column in the same transaction.
	mock.ExpectExec(`ALTER TABLE IF EXISTS account_statements_back ADD COLUMN IF NOT EXISTS request_model`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
}

func expectRelationKind(mock sqlmock.Sqlmock, kind string) {
	mock.ExpectQuery(`(?s).*relkind::text FROM pg_class.*`).
		WillReturnRows(sqlmock.NewRows([]string{"relkind"}).AddRow(kind))
}

func TestAddRequestModelMigration_PostCutoverAddsBackColumn(t *testing.T) {
	up, _ := requestModelMigration(t)
	db, mock := newMigrationMockDB(t)

	expectColumnAddedToAllTopologies(mock)
	// Post-cutover: account_statements is the partitioned table and the old
	// ordinary table is account_statements_back.
	expectRelationKind(mock, "p")
	mock.ExpectQuery(`(?s).*indisvalid.*`).WillReturnRows(sqlmock.NewRows([]string{"valid"}).AddRow(false))
	mock.ExpectQuery(`SELECT to_regclass\('.*?'\) IS NOT NULL`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(`CREATE INDEX IF NOT EXISTS`).WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, up(context.Background(), db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAddRequestModelMigration_OrdinaryTableBuildsIndexConcurrently(t *testing.T) {
	up, _ := requestModelMigration(t)
	db, mock := newMigrationMockDB(t)

	expectColumnAddedToAllTopologies(mock)
	expectRelationKind(mock, "r")
	mock.ExpectQuery(`(?s).*indisvalid.*`).WillReturnRows(sqlmock.NewRows([]string{"valid"}).AddRow(false))
	mock.ExpectQuery(`SELECT to_regclass\('.*?'\) IS NOT NULL`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(`CREATE INDEX CONCURRENTLY IF NOT EXISTS`).WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, up(context.Background(), db))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAddRequestModelMigration_DownDropsBackColumn(t *testing.T) {
	_, down := requestModelMigration(t)
	db, mock := newMigrationMockDB(t)

	expectRelationKind(mock, "r")
	mock.ExpectQuery(`SELECT to_regclass\('.*?'\) IS NOT NULL`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(`DROP INDEX CONCURRENTLY IF EXISTS`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectBegin()
	mock.ExpectExec(`ALTER TABLE IF EXISTS account_statements_partitioned DROP COLUMN IF EXISTS request_model`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`ALTER TABLE IF EXISTS account_statements_back DROP COLUMN IF EXISTS request_model`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`ALTER TABLE account_statements DROP COLUMN IF EXISTS request_model`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	require.NoError(t, down(context.Background(), db))
	require.NoError(t, mock.ExpectationsWereMet())
}
