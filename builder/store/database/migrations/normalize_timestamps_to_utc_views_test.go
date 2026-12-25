package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
)

func TestUTCViewsSaveAndDropRestrictsUnknownDependencies(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	done := sqlmock.NewResult(0, 0)
	cols := []string{"oid", "schema_name", "view_name", "relkind"}
	mock.ExpectBegin()
	mock.ExpectQuery("FROM pg_depend d").WillReturnRows(sqlmock.NewRows(cols).AddRow(10, "public", "prices", "v"))
	mock.ExpectQuery("FROM pg_depend d").WillReturnRows(sqlmock.NewRows(cols))
	mock.ExpectQuery("pg_get_viewdef").WillReturnRows(sqlmock.NewRows([]string{
		"relkind", "definition", "owner_name", "reloptions", "index_defs", "grant_defs", "populated",
	}).AddRow("v", "SELECT id FROM items", "owner", "{}", "{}", "{}", true))
	mock.ExpectExec("INSERT INTO utc_timestamp_saved_views").WillReturnResult(done)
	mock.ExpectExec("SAVEPOINT").WillReturnResult(done)
	mock.ExpectExec(`DROP VIEW "public"."prices" RESTRICT`).WillReturnError(&pgconn.PgError{Code: "2BP01"})
	mock.ExpectExec("ROLLBACK TO SAVEPOINT").WillReturnResult(done)
	mock.ExpectRollback()

	err := db.RunInTx(context.Background(), nil, func(ctx context.Context, tx bun.Tx) error {
		return saveAndDropUTCDependentViews(ctx, tx, []int64{1})
	})
	require.ErrorContains(t, err, "public.prices")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUTCViewsRestoreNestedLegacyBackups(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	done := sqlmock.NewResult(0, 0)
	mock.ExpectBegin()
	mock.ExpectQuery("FROM utc_timestamp_saved_views").WillReturnRows(sqlmock.NewRows([]string{
		"schema_name", "view_name", "relkind", "definition", "owner_name", "index_defs", "grant_defs", "reloptions", "populated",
	}).AddRow("public", "catalog", "v", "SELECT id FROM models;", "owner", "{}", "{}", "{}", true).
		AddRow("public", "models", "v", "SELECT id FROM prices;", "owner", "{}", "{}", "{}", true).
		AddRow("public", "prices", "v", "SELECT id FROM items;", "owner", "{}", `{"GRANT SELECT ON prices TO reader"}`, "{security_barrier=true}", true))
	// Alphabetic creation needs three passes. Each failed statement must be
	// rolled back before even querying pg_class for the next view.
	expect := func(name string, blocked bool) {
		mock.ExpectExec("SAVEPOINT").WillReturnResult(done)
		mock.ExpectQuery("SELECT relkind::text, oid::int8 AS oid FROM pg_class").WillReturnRows(sqlmock.NewRows([]string{"relkind"}))
		create := mock.ExpectExec(`CREATE VIEW "public"."` + name + `" AS SELECT id`)
		if blocked {
			create.WillReturnError(&pgconn.PgError{Code: "42P01"})
			mock.ExpectExec("ROLLBACK TO SAVEPOINT").WillReturnResult(done)
			return
		}
		create.WillReturnResult(done)
		if name == "prices" {
			mock.ExpectExec(`ALTER VIEW "public"."prices" SET \(security_barrier=true\)`).WillReturnResult(done)

		}
		mock.ExpectQuery("pg_get_userbyid").WillReturnRows(sqlmock.NewRows([]string{"owner"}).AddRow("admin"))
		mock.ExpectExec(`ALTER VIEW "public"."` + name + `" OWNER TO "owner"`).WillReturnResult(done)
		grants := sqlmock.NewRows([]string{"recipient"})
		if name == "prices" {
			grants.AddRow("PUBLIC").AddRow(`"report role"`)
		}
		mock.ExpectQuery("aclexplode").WillReturnRows(grants)
		if name == "prices" {
			mock.ExpectExec(`REVOKE ALL PRIVILEGES ON "public"."prices" FROM PUBLIC`).WillReturnResult(done)
			mock.ExpectExec(`REVOKE ALL PRIVILEGES ON "public"."prices" FROM "report role"`).WillReturnResult(done)
			mock.ExpectExec("GRANT SELECT ON prices TO reader").WillReturnResult(done)
		}
		mock.ExpectExec("RELEASE SAVEPOINT").WillReturnResult(done)
	}
	expect("catalog", true)
	expect("models", true)
	expect("prices", false)
	expect("catalog", true)
	expect("models", false)
	expect("catalog", false)
	for range 3 {
		mock.ExpectExec("DELETE FROM utc_timestamp_saved_views").WillReturnResult(done)
	}
	mock.ExpectCommit()
	require.NoError(t, db.RunInTx(context.Background(), nil, restoreUTCDependentViews))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUTCViewsExistingLegacyViewGrants(t *testing.T) {
	for _, tc := range []struct {
		name, actual string
		extra        bool
	}{
		{"matching", `{"GRANT SELECT ON public.prices TO reader"}`, false},
		{"default privilege", `{"GRANT SELECT ON public.prices TO reader","GRANT SELECT ON public.prices TO PUBLIC"}`, true},
		{"grant option", `{"GRANT SELECT ON public.prices TO reader WITH GRANT OPTION"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newMigrationMockDB(t)
			done := sqlmock.NewResult(0, 0)
			mock.ExpectBegin()
			mock.ExpectQuery("FROM utc_timestamp_saved_views").WillReturnRows(sqlmock.NewRows([]string{"schema_name", "view_name", "relkind", "definition", "grant_defs"}).AddRow("public", "prices", "v", "SELECT id FROM items", `{"GRANT SELECT ON public.prices TO reader"}`))
			mock.ExpectExec("SAVEPOINT").WillReturnResult(done)
			mock.ExpectQuery("SELECT relkind::text, oid::int8 AS oid FROM pg_class").WillReturnRows(sqlmock.NewRows([]string{"relkind", "oid"}).AddRow("v", 12))
			mock.ExpectExec("GRANT SELECT ON public.prices TO reader").WillReturnResult(done)
			mock.ExpectQuery("pg_get_viewdef").WillReturnRows(sqlmock.NewRows([]string{"grant_defs"}).AddRow(tc.actual))
			if tc.extra {
				mock.ExpectExec("ROLLBACK TO SAVEPOINT").WillReturnResult(done)
				mock.ExpectRollback()
			} else {
				mock.ExpectExec("RELEASE SAVEPOINT").WillReturnResult(done)
				mock.ExpectExec("DELETE FROM utc_timestamp_saved_views").WillReturnResult(done)
				mock.ExpectCommit()
			}
			err := db.RunInTx(t.Context(), nil, restoreUTCDependentViews)
			if tc.extra {
				require.ErrorContains(t, err, "unexpected grant")
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
