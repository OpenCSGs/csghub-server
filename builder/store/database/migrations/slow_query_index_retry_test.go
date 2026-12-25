package migrations

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestSlowQueryIndexMigrationRetry(t *testing.T) {
	for _, migration := range Migrations.Sorted() {
		if migration.Name != "20261207053927" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		const cleanup = `WHERE NOT indisvalid AND .*'lfs_meta_objects'::regclass, to_regclass\('idx_lfs_meta_objects_oid_repository_id'\).*'mirrors'::regclass, to_regclass\('idx_mirrors_schedule_order'\).*DROP INDEX %s`
		done := sqlmock.NewResult(0, 0)
		busy := errors.New("lock timeout")
		mock.ExpectExec(cleanup).WillReturnError(busy)
		require.ErrorContains(t, migration.Up(context.Background(), db, nil), busy.Error())
		const normalize = `attrelid = 'mirrors'::regclass AND attname = 'remote_updated_at'.*atttypid = 'timestamptz'::regtype.*SET LOCAL TIME ZONE 'UTC'.*ALTER TABLE mirrors ALTER COLUMN remote_updated_at TYPE timestamp without time zone USING remote_updated_at::timestamp without time zone`
		mock.ExpectExec(cleanup).WillReturnResult(done)
		mock.ExpectExec(normalize).WillReturnError(busy)
		require.ErrorContains(t, migration.Up(context.Background(), db, nil), busy.Error())

		mock.ExpectExec(cleanup).WillReturnResult(done)
		mock.ExpectExec(normalize).WillReturnResult(done)
		mock.ExpectExec("CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_lfs_meta_objects_oid_repository_id").WillReturnResult(done)
		require.NoError(t, migration.Up(context.Background(), db, nil))
		const dropMirror = "^DROP INDEX CONCURRENTLY IF EXISTS idx_mirrors_schedule_order;"
		const dropLFS = "^DROP INDEX CONCURRENTLY IF EXISTS idx_lfs_meta_objects_oid_repository_id;"
		mock.ExpectExec(dropMirror).WillReturnResult(done)
		mock.ExpectExec(dropLFS).WillReturnError(busy)
		require.ErrorContains(t, migration.Down(context.Background(), db, nil), busy.Error())
		mock.ExpectExec(dropMirror).WillReturnResult(done)
		mock.ExpectExec(dropLFS).WillReturnResult(done)
		require.NoError(t, migration.Down(context.Background(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("slow query index migration missing")
}
