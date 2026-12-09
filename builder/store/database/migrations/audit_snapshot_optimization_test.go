package migrations

import (
	"context"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"regexp"
	"strings"
	"testing"
)

func TestAuditSnapshotOptimizationConvertsEachRowOnce(t *testing.T) {
	require.Equal(t, 1, strings.Count(optimizedAuditRowFunction, "to_jsonb(OLD)"))
	require.Equal(t, 1, strings.Count(optimizedAuditRowFunction, "to_jsonb(NEW)"))
	require.Contains(t, optimizedAuditRowFunction, "(raw_before - ignored_columns) = (raw_after - ignored_columns)")
	require.Contains(t, optimizedAuditRowFunction, "jsonb_object_agg(f.value, raw_before->f.key)")
	require.Contains(t, optimizedAuditRowFunction, "jsonb_object_agg(f.value, raw_after->f.key)")
	require.NotContains(t, optimizedAuditRowFunction, "EXCEPTION WHEN")
}

func TestAuditSnapshotOptimizationMigration(t *testing.T) {
	for _, migration := range Migrations.Sorted() {
		if migration.Name != "20261127031720" {
			continue
		}
		for _, up := range []bool{true, false} {
			for _, fail := range []bool{false, true} {
				db, mock := newMigrationMockDB(t)
				statement := optimizedAuditRowFunction
				if !up {
					statement = strings.Replace(originalAuditRowFunction, "CREATE FUNCTION", "CREATE OR REPLACE FUNCTION", 1)
				}
				mock.ExpectBegin()
				query := mock.ExpectExec(regexp.QuoteMeta(statement))
				sentinel := errors.New("function replacement failed")
				if fail {
					query.WillReturnError(sentinel)
					mock.ExpectRollback()
				} else {
					query.WillReturnResult(sqlmock.NewResult(0, 0))
					mock.ExpectCommit()
				}
				var err error
				if up {
					err = migration.Up(context.Background(), db, nil)
				} else {
					err = migration.Down(context.Background(), db, nil)
				}
				if fail {
					require.ErrorIs(t, err, sentinel)
				} else {
					require.NoError(t, err)
				}
				require.NoError(t, mock.ExpectationsWereMet())
			}
		}
		return
	}
	t.Fatal("optimization migration missing")
}
