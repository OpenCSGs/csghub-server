package migrations

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestAuditQueryIndexLeafRetry(t *testing.T) {
	for _, tc := range []struct {
		name          string
		exists, valid bool
	}{{"missing", false, false}, {"valid", true, true}, {"invalid", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newMigrationMockDB(t)
			rows := sqlmock.NewRows([]string{"name", "valid"})
			if tc.exists {
				rows.AddRow("idx_audit_logs_created_id", tc.valid)
			}
			mock.ExpectQuery(`SELECT c.relname`).WillReturnRows(rows)
			if !tc.exists {
				mock.ExpectQuery(`SELECT to_regclass`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
			}
			if tc.exists && !tc.valid {
				mock.ExpectExec(`DROP INDEX CONCURRENTLY "public"."idx_audit_logs_created_id"`).WillReturnResult(sqlmock.NewResult(0, 0))
			}
			if !tc.valid {
				mock.ExpectExec(`CREATE INDEX CONCURRENTLY "idx_audit_logs_created_id" ON "public"."audit_logs" USING btree`).WillReturnResult(sqlmock.NewResult(0, 0))
			}
			_, err := ensureAuditQueryIndex(context.Background(), db, auditIndexTable{"public", "audit_logs", "r"}, auditQueryIndexes[0])
			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestAuditQueryIndexFailureStopsMigration(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	sentinel := errors.New("index build cancelled")
	mock.ExpectQuery(`SELECT c.relname`).WillReturnRows(sqlmock.NewRows([]string{"name", "valid"}))
	mock.ExpectQuery(`SELECT to_regclass`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(`CREATE INDEX CONCURRENTLY`).WillReturnError(sentinel)
	_, err := ensureAuditQueryIndex(context.Background(), db, auditIndexTable{"public", "audit_logs", "r"}, auditQueryIndexes[0])
	require.ErrorIs(t, err, sentinel)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAuditQueryIndexPartitionAttachment(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	mock.ExpectQuery(`SELECT c.relname`).WillReturnRows(sqlmock.NewRows([]string{"name", "valid"}))
	mock.ExpectQuery(`SELECT to_regclass`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(`CREATE INDEX .* ON ONLY`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT n.nspname`).WillReturnRows(sqlmock.NewRows([]string{"schema", "name", "kind"}).AddRow("public", "audit_logs_2026", "r"))
	mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"attached"}).AddRow(false))
	mock.ExpectQuery(`SELECT c.relname`).WillReturnRows(sqlmock.NewRows([]string{"name", "valid"}))
	mock.ExpectQuery(`SELECT to_regclass`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(`CREATE INDEX CONCURRENTLY .* ON "public"."audit_logs_2026"`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`ALTER INDEX .* ATTACH PARTITION`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT indisvalid`).WillReturnRows(sqlmock.NewRows([]string{"valid"}).AddRow(true))
	_, err := ensureAuditQueryIndex(context.Background(), db, auditIndexTable{"public", "audit_logs", "p"}, auditQueryIndexes[0])
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAuditQueryIndexMigrationRegistered(t *testing.T) {
	for _, m := range Migrations.Sorted() {
		if m.Name != "20261126084549" {
			continue
		}
		db, mock := newMigrationMockDB(t)
		mock.ExpectExec(`CREATE EXTENSION IF NOT EXISTS pg_trgm`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT n.nspname`).WillReturnRows(sqlmock.NewRows([]string{"schema", "name", "kind"}))
		require.NoError(t, m.Up(context.Background(), db, nil))
		mock.ExpectQuery(`SELECT n.nspname`).WillReturnRows(sqlmock.NewRows([]string{"schema", "name", "kind"}).AddRow("public", "audit_logs", "r"))
		for _, index := range auditQueryIndexes {
			mock.ExpectQuery(`SELECT c.relname`).WillReturnRows(sqlmock.NewRows([]string{"name", "valid"}).AddRow(index.name, true))
			mock.ExpectExec(`DROP INDEX CONCURRENTLY IF EXISTS`).WillReturnResult(sqlmock.NewResult(0, 0))
		}
		require.NoError(t, m.Down(context.Background(), db, nil))
		require.NoError(t, mock.ExpectationsWereMet())
		return
	}
	t.Fatal("audit index migration missing")
}

func TestAuditQueryIndexAlreadyAttachedPartition(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	mock.ExpectQuery(`SELECT c.relname`).WillReturnRows(sqlmock.NewRows([]string{"name", "valid"}).AddRow("idx_audit_logs_created_id", false))
	mock.ExpectQuery(`SELECT n.nspname`).WillReturnRows(sqlmock.NewRows([]string{"schema", "name", "kind"}).AddRow("public", "audit_logs_2026", "r"))
	mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"attached"}).AddRow(true))
	mock.ExpectQuery(`SELECT indisvalid`).WillReturnRows(sqlmock.NewRows([]string{"valid"}).AddRow(false))
	_, err := ensureAuditQueryIndex(context.Background(), db, auditIndexTable{"public", "audit_logs", "p"}, auditQueryIndexes[0])
	require.ErrorContains(t, err, "remains invalid")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAuditQueryIndexPartitionRollback(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	mock.ExpectQuery(`SELECT c.relname`).WillReturnRows(sqlmock.NewRows([]string{"name", "valid"}).AddRow("idx_audit_logs_created_id", true))
	mock.ExpectExec(`DROP INDEX IF EXISTS "public"."idx_audit_logs_created_id"`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT n.nspname`).WillReturnRows(sqlmock.NewRows([]string{"schema", "name", "kind"}).AddRow("public", "audit_logs_2026", "r"))
	mock.ExpectQuery(`SELECT c.relname`).WillReturnRows(sqlmock.NewRows([]string{"name", "valid"}).AddRow("idx_audit_logs_created_id_1234567890abcdef", true))
	mock.ExpectExec(`DROP INDEX CONCURRENTLY IF EXISTS`).WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, dropAuditQueryIndex(context.Background(), db, auditIndexTable{"public", "audit_logs", "p"}, auditQueryIndexes[0]))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAuditQueryIndexReusesRenamedOwner(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	name := "idx_audit_logs_created_id_1234567890abcdef"
	mock.ExpectQuery(`(?s)SELECT c.relname.*` + regexp.QuoteMeta("i.indrelid=to_regclass('public.audit_logs') AND c.relname ~ '^idx_audit_logs_created_id(_[0-9a-f]{16})?$'")).WillReturnRows(sqlmock.NewRows([]string{"name", "valid"}).AddRow(name, true))
	actual, err := ensureAuditQueryIndex(context.Background(), db, auditIndexTable{"public", "audit_logs", "p"}, auditQueryIndexes[0])
	require.NoError(t, err)
	require.Equal(t, name, actual)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAuditQueryIndexDoesNotDropOtherTablesIndex(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	mock.ExpectQuery(`(?s)SELECT c.relname.*` + regexp.QuoteMeta("i.indrelid=to_regclass('public.audit_logs') AND c.relname ~ '^idx_audit_logs_created_id(_[0-9a-f]{16})?$'")).WillReturnRows(sqlmock.NewRows([]string{"name", "valid"}))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT to_regclass('public.idx_audit_logs_created_id') IS NOT NULL")).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`SELECT to_regclass`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(`CREATE INDEX CONCURRENTLY "idx_audit_logs_created_id_[0-9a-f]{16}"`).WillReturnResult(sqlmock.NewResult(0, 0))
	name, err := ensureAuditQueryIndex(context.Background(), db, auditIndexTable{"public", "audit_logs", "r"}, auditQueryIndexes[0])
	require.NoError(t, err)
	require.NotEqual(t, "idx_audit_logs_created_id", name)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAuditQueryIndexRollbackFindsActualOwnerName(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	mock.ExpectQuery(`(?s)SELECT c.relname.*` + regexp.QuoteMeta("i.indrelid=to_regclass('public.audit_logs_back') AND c.relname ~ '^idx_audit_logs_created_id(_[0-9a-f]{16})?$'")).WillReturnRows(sqlmock.NewRows([]string{"name", "valid"}).AddRow("idx_audit_logs_created_id", true))
	mock.ExpectExec(`DROP INDEX CONCURRENTLY IF EXISTS "public"."idx_audit_logs_created_id"`).WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, dropAuditQueryIndex(context.Background(), db, auditIndexTable{"public", "audit_logs_back", "r"}, auditQueryIndexes[0]))
	require.NoError(t, mock.ExpectationsWereMet())
}
