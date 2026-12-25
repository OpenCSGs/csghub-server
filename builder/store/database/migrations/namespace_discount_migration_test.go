package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
)

func namespaceDiscountMigration(t *testing.T) (up, down func(context.Context, *bun.DB) error) {
	t.Helper()
	const name = "20261202064259"
	for _, migration := range Migrations.Sorted() {
		if migration.Name == name {
			return func(ctx context.Context, db *bun.DB) error { return migration.Up(ctx, db, nil) },
				func(ctx context.Context, db *bun.DB) error { return migration.Down(ctx, db, nil) }
		}
	}
	t.Fatal("namespace_discount migration is not registered")
	return nil, nil
}

var accountStatementTopologies = []string{
	"account_statements",
	"account_statements_partitioned",
	"account_statements_back",
	"account_statements_failed_partitioned",
}

func expectTopologyExists(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`SELECT to_regclass\('.*?'\) IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
}

// TestAddNamespaceDiscountMigration_UpAddsColumnToEveryTopology pins that both
// archive topologies receive the appended column in the same transaction, so
// the positional INSERT ... SELECT NEW.* sync triggers stay aligned.
func TestAddNamespaceDiscountMigration_UpAddsColumnToEveryTopology(t *testing.T) {
	up, _ := namespaceDiscountMigration(t)
	db, mock := newMigrationMockDB(t)

	mock.ExpectBegin()
	for _, table := range accountStatementTopologies {
		expectTopologyExists(mock)
		mock.ExpectExec(`ALTER TABLE ` + table + ` ADD COLUMN IF NOT EXISTS namespace_discount DOUBLE PRECISION NOT NULL DEFAULT 0`).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}
	// The backfill copies the legacy rate without touching discount, so raw
	// readers and reports that have not migrated still see the discount rate.
	for _, table := range accountStatementTopologies {
		expectTopologyExists(mock)
		mock.ExpectExec(`UPDATE ` + table + ` SET namespace_discount = discount WHERE discount_no <> '' AND discount > 0 AND namespace_discount = 0`).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectCommit()

	require.NoError(t, up(context.Background(), db))
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAddNamespaceDiscountMigration_DownDropsColumn rolls back by dropping the
// derived column; the legacy discount values were never rewritten.
func TestAddNamespaceDiscountMigration_DownDropsColumn(t *testing.T) {
	_, down := namespaceDiscountMigration(t)
	db, mock := newMigrationMockDB(t)

	mock.ExpectBegin()
	for _, table := range accountStatementTopologies {
		expectTopologyExists(mock)
		mock.ExpectExec(`ALTER TABLE ` + table + ` DROP COLUMN IF EXISTS namespace_discount`).
			WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectCommit()

	require.NoError(t, down(context.Background(), db))
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAddNamespaceDiscountMigration_RollbackTopologyUpdatesSyncTarget pins the
// post-rollback topology: the ordinary account_statements restored from _back
// and its account_statements_failed_partitioned sync target both receive the
// column, so the positional INSERT ... SELECT NEW.* trigger keeps matching
// column counts. The pre-cutover and post-cutover tables do not exist here and
// must be skipped.
func TestAddNamespaceDiscountMigration_RollbackTopologyUpdatesSyncTarget(t *testing.T) {
	up, down := namespaceDiscountMigration(t)
	exists := map[string]bool{
		"account_statements":                    true,
		"account_statements_partitioned":        false,
		"account_statements_back":               false,
		"account_statements_failed_partitioned": true,
	}

	// expectPass queues, in migration order, the existence probe for every
	// table and the statement for the tables that exist.
	expectPass := func(mock sqlmock.Sqlmock, sqlFor func(table string) string) {
		for _, table := range accountStatementTopologies {
			mock.ExpectQuery(`SELECT to_regclass\('.*?'\) IS NOT NULL`).
				WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(exists[table]))
			if !exists[table] {
				continue
			}
			mock.ExpectExec(sqlFor(table)).WillReturnResult(sqlmock.NewResult(0, 0))
		}
	}

	t.Run("up", func(t *testing.T) {
		db, mock := newMigrationMockDB(t)
		mock.ExpectBegin()
		expectPass(mock, func(table string) string {
			return `ALTER TABLE ` + table + ` ADD COLUMN IF NOT EXISTS namespace_discount DOUBLE PRECISION NOT NULL DEFAULT 0`
		})
		expectPass(mock, func(table string) string {
			return `UPDATE ` + table + ` SET namespace_discount = discount WHERE discount_no <> '' AND discount > 0 AND namespace_discount = 0`
		})
		mock.ExpectCommit()

		require.NoError(t, up(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("down", func(t *testing.T) {
		db, mock := newMigrationMockDB(t)
		mock.ExpectBegin()
		expectPass(mock, func(table string) string {
			return `ALTER TABLE ` + table + ` DROP COLUMN IF EXISTS namespace_discount`
		})
		mock.ExpectCommit()

		require.NoError(t, down(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
