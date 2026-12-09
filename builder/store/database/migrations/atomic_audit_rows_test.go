package migrations

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestAtomicAuditRowMigrationRegisteredInEveryEdition(t *testing.T) {
	found := false
	for _, migration := range Migrations.Sorted() {
		if migration.Name != "20261126034849" {
			continue
		}
		found = true
		for _, up := range []bool{true, false} {
			db, mock := newMigrationMockDB(t)
			mock.ExpectBegin()
			statement := AtomicAuditRowsUp
			if !up {
				statement = AtomicAuditRowsDown
			}
			mock.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectCommit()
			if up {
				require.NoError(t, migration.Up(context.Background(), db, nil))
			} else {
				require.NoError(t, migration.Down(context.Background(), db, nil))
			}
			require.NoError(t, mock.ExpectationsWereMet())
		}
	}
	require.True(t, found)
}

func TestAtomicAuditMigrationFailureRollsBack(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	sentinel := errors.New("lock timeout")
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(AtomicAuditRowsUp)).WillReturnError(sentinel)
	mock.ExpectRollback()
	require.ErrorIs(t, applyAtomicAuditRows(context.Background(), db, AtomicAuditRowsUp), sentinel)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRefreshAuditTriggersAfterLaterMigrations(t *testing.T) {
	for _, installed := range []bool{false, true} {
		db, mock := newMigrationMockDB(t)
		mock.ExpectQuery(regexp.QuoteMeta("SELECT to_regprocedure('public.csghub_refresh_audit_triggers()') IS NOT NULL")).WillReturnRows(sqlmock.NewRows([]string{"installed"}).AddRow(installed))
		if installed {
			mock.ExpectBegin()
			mock.ExpectExec("SET LOCAL lock_timeout = '1s'").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(regexp.QuoteMeta("SELECT public.csghub_refresh_audit_triggers()")).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectCommit()
		}
		require.NoError(t, RefreshAuditTriggers(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

// These are SQL contract checks, not a simulation of PostgreSQL concurrency.
// The mock tests above verify deployment transaction/error handling; OLD/NEW
// visibility and row locking are supplied by PostgreSQL's AFTER ROW semantics.
func TestAtomicAuditSQLUsesActualRowsAndPublicProjection(t *testing.T) {
	for _, fragment := range []string{
		"AFTER INSERT OR UPDATE OR DELETE", "FOR EACH ROW", "to_jsonb(OLD)", "to_jsonb(NEW)",
		"jsonb_each_text(metadata->'fields')", "(to_jsonb(OLD) - ignored_columns) = (to_jsonb(NEW) - ignored_columns)",
		"COALESCE(pg_partition_root(TG_RELID), TG_RELID::regclass)", "INSERT INTO public.audit_logs",
		"NEW.bearer_token := NULL", "audit row trigger is missing or disabled",
	} {
		require.Contains(t, AtomicAuditRowsUp, fragment)
	}
	require.NotContains(t, AtomicAuditRowsUp, "EXCEPTION WHEN", "audit failures must roll back their business mutation")
	require.NotContains(t, AtomicAuditRowsUp, "SECURITY DEFINER")
}

func TestAtomicAuditCreationAndNoiseSQLContract(t *testing.T) {
	for _, fragment := range []string{
		"TG_OP = 'INSERT' AND NOT COALESCE((metadata->>'record_insert')::boolean, false)",
		"IF TG_OP <> 'INSERT' THEN", "IF TG_OP <> 'DELETE' THEN",
		"before_row := 'null'::jsonb", "identity_row := to_jsonb(NEW)",
		"WHEN 'INSERT' THEN 'creation'", "jsonb_array_elements_text(metadata->'ignore_changes')",
		"IF TG_OP = 'UPDATE' THEN", "identity_row->>(metadata->'primary_keys'->>0)",
	} {
		require.Contains(t, AtomicAuditRowsUp, fragment)
	}
	require.NotContains(t, AtomicAuditRowsUp, "IF before_row = after_row", "secret-only rotations must not disappear after redaction")
	require.Contains(t, AtomicAuditRowsDown, "DROP FUNCTION public.csghub_audit_row()")
}
