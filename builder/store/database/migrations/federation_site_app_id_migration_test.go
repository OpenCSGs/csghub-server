package migrations

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

const federationSiteAppIDMigrationName = "20260609150000"

var columnTypeSubquery = regexp.MustCompile(`(?is)^\s*ALTER\s+TABLE\s+federation_sites\s+ALTER\s+COLUMN\s+scopes\s+TYPE\b.*ARRAY\s*\(\s*SELECT`)

func federationSiteMigration(t *testing.T, name string) (up, down func(context.Context, *bun.DB) error) {
	t.Helper()
	for _, migration := range Migrations.Sorted() {
		if migration.Name == name {
			return func(ctx context.Context, db *bun.DB) error { return migration.Up(ctx, db, nil) },
				func(ctx context.Context, db *bun.DB) error { return migration.Down(ctx, db, nil) }
		}
	}
	t.Fatalf("migration %s is not registered", name)
	return nil, nil
}

// newRecordingMigrationMockDB records the SQL actually sent to the mock so a
// test can assert both statement order and rejected statement shapes.
func newRecordingMigrationMockDB(t *testing.T) (*bun.DB, sqlmock.Sqlmock, func() []string) {
	t.Helper()
	var queries []string
	sqlDB, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(
		func(expectedSQL, actualSQL string) error {
			queries = append(queries, actualSQL)
			return sqlmock.QueryMatcherRegexp.Match(expectedSQL, actualSQL)
		},
	)))
	require.NoError(t, err)
	db := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() { _ = db.Close() })
	return db, mock, func() []string { return queries }
}

func expectFederationSitesScopesType(mock sqlmock.Sqlmock, formatType string) {
	mock.ExpectQuery(regexp.QuoteMeta(federationSitesScopesTypeQuery)).
		WillReturnRows(sqlmock.NewRows([]string{"format_type"}).AddRow(formatType))
}

func expectFederationSitesScopesTypeMissing(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(regexp.QuoteMeta(federationSitesScopesTypeQuery)).
		WillReturnRows(sqlmock.NewRows([]string{"format_type"}))
}

func expectFederationSitesScopesConversion(mock sqlmock.Sqlmock) {
	mock.ExpectExec(regexp.QuoteMeta(`ALTER TABLE federation_sites ADD COLUMN IF NOT EXISTS scopes_text text[]`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE federation_sites SET scopes_text = CASE WHEN scopes IS NULL THEN ARRAY[]::text[] ELSE ARRAY(SELECT jsonb_array_elements_text(scopes)) END`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`ALTER TABLE federation_sites ALTER COLUMN scopes TYPE text[] USING scopes_text`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
}

func expectFederationSitesScopesTextDrop(mock sqlmock.Sqlmock) {
	mock.ExpectExec(regexp.QuoteMeta(`ALTER TABLE federation_sites DROP COLUMN IF EXISTS scopes_text`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`ALTER TABLE federation_sites DROP COLUMN IF EXISTS app_id`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
}

func expectFederationSiteAppIDMigrationDown(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	expectFederationSitesScopesType(mock, "jsonb")
	expectFederationSitesScopesConversion(mock)
	expectFederationSitesScopesTextDrop(mock)
	mock.ExpectCommit()
}

func expectFederationSiteSchemaRollback(mock sqlmock.Sqlmock) {
	mock.ExpectExec(regexp.QuoteMeta(`ALTER TABLE federation_sites DROP COLUMN IF EXISTS is_public`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	expectFederationSiteAppIDMigrationDown(mock)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`DROP TABLE IF EXISTS "federation_sites" CASCADE`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
}

func requireNoColumnTypeSubquery(t *testing.T, queries []string) {
	t.Helper()
	for _, query := range queries {
		require.NotRegexp(t, columnTypeSubquery, query)
	}
}

// TestFederationSiteAppIDMigration pins the jsonb to text[] rollback. The type
// conversion goes through a temporary column because PostgreSQL rejects a
// subquery in ALTER COLUMN ... TYPE ... USING, even for an empty table.
func TestFederationSiteAppIDMigration(t *testing.T) {
	up, down := federationSiteMigration(t, federationSiteAppIDMigrationName)

	t.Run("up", func(t *testing.T) {
		db, mock, _ := newRecordingMigrationMockDB(t)
		mock.ExpectExec(regexp.QuoteMeta(`ALTER TABLE federation_sites ADD COLUMN IF NOT EXISTS app_id TEXT`)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(regexp.QuoteMeta(`ALTER TABLE federation_sites ALTER COLUMN scopes TYPE jsonb USING CASE WHEN scopes IS NULL THEN '[]'::jsonb ELSE array_to_json(scopes)::jsonb END`)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		require.NoError(t, up(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("down converts jsonb scopes in one transaction", func(t *testing.T) {
		db, mock, recorded := newRecordingMigrationMockDB(t)
		expectFederationSiteAppIDMigrationDown(mock)
		require.NoError(t, down(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())

		queries := recorded()
		require.Equal(t, []string{
			federationSitesScopesTypeQuery,
			`ALTER TABLE federation_sites ADD COLUMN IF NOT EXISTS scopes_text text[]`,
			`UPDATE federation_sites SET scopes_text = CASE WHEN scopes IS NULL THEN ARRAY[]::text[] ELSE ARRAY(SELECT jsonb_array_elements_text(scopes)) END`,
			`ALTER TABLE federation_sites ALTER COLUMN scopes TYPE text[] USING scopes_text`,
			`ALTER TABLE federation_sites DROP COLUMN IF EXISTS scopes_text`,
			`ALTER TABLE federation_sites DROP COLUMN IF EXISTS app_id`,
		}, queries)
		requireNoColumnTypeSubquery(t, queries)
	})

	// The probe must resolve federation_sites exactly like the unqualified DDL
	// statements. current_schema() only reports the first search_path entry and
	// can point at a schema without the table while the DDL still finds it in a
	// later search_path entry. sqlmock cannot model schemas, so the equivalent
	// assertion is that the probe uses the same to_regclass resolution and that
	// a jsonb result still drives the conversion.
	t.Run("down converts a table resolved later in search_path", func(t *testing.T) {
		require.NotContains(t, federationSitesScopesTypeQuery, "current_schema()")
		require.Contains(t, federationSitesScopesTypeQuery, "to_regclass('federation_sites')")
		require.Contains(t, federationSitesScopesTypeQuery, "format_type(")

		db, mock, recorded := newRecordingMigrationMockDB(t)
		expectFederationSiteAppIDMigrationDown(mock)
		require.NoError(t, down(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())

		queries := recorded()
		require.Equal(t, federationSitesScopesTypeQuery, queries[0])
		require.Equal(t, []string{
			`ALTER TABLE federation_sites ALTER COLUMN scopes TYPE text[] USING scopes_text`,
			`ALTER TABLE federation_sites DROP COLUMN IF EXISTS scopes_text`,
			`ALTER TABLE federation_sites DROP COLUMN IF EXISTS app_id`,
		}, queries[len(queries)-3:])
	})

	t.Run("down skips conversion when scopes is already a text array", func(t *testing.T) {
		for _, formatType := range []string{"text[]", "ARRAY", "_text"} {
			t.Run(formatType, func(t *testing.T) {
				db, mock, recorded := newRecordingMigrationMockDB(t)
				mock.ExpectBegin()
				expectFederationSitesScopesType(mock, formatType)
				expectFederationSitesScopesTextDrop(mock)
				mock.ExpectCommit()

				require.NoError(t, down(context.Background(), db))
				require.NoError(t, mock.ExpectationsWereMet())
				require.Equal(t, []string{
					federationSitesScopesTypeQuery,
					`ALTER TABLE federation_sites DROP COLUMN IF EXISTS scopes_text`,
					`ALTER TABLE federation_sites DROP COLUMN IF EXISTS app_id`,
				}, recorded())
			})
		}
	})

	t.Run("down skips conversion when scopes column is absent", func(t *testing.T) {
		db, mock, _ := newRecordingMigrationMockDB(t)
		mock.ExpectBegin()
		expectFederationSitesScopesTypeMissing(mock)
		expectFederationSitesScopesTextDrop(mock)
		mock.ExpectCommit()

		require.NoError(t, down(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("down rolls back when a statement fails", func(t *testing.T) {
		db, mock, recorded := newRecordingMigrationMockDB(t)
		alterErr := errors.New("canceling statement due to statement timeout")
		mock.ExpectBegin()
		expectFederationSitesScopesType(mock, "jsonb")
		mock.ExpectExec(regexp.QuoteMeta(`ALTER TABLE federation_sites ADD COLUMN IF NOT EXISTS scopes_text text[]`)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE federation_sites SET scopes_text = CASE WHEN scopes IS NULL THEN ARRAY[]::text[] ELSE ARRAY(SELECT jsonb_array_elements_text(scopes)) END`)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(regexp.QuoteMeta(`ALTER TABLE federation_sites ALTER COLUMN scopes TYPE text[] USING scopes_text`)).
			WillReturnError(alterErr)
		mock.ExpectRollback()

		err := down(context.Background(), db)
		require.ErrorIs(t, err, alterErr)
		require.NoError(t, mock.ExpectationsWereMet())
		require.NotContains(t, recorded(), `ALTER TABLE federation_sites DROP COLUMN IF EXISTS app_id`)
	})
}
