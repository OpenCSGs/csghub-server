package migrations

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
)

const federationSiteTablesMigrationName = "20260508192545"

func federationSiteTablesMigration(t *testing.T) (up, down func(context.Context, *bun.DB) error) {
	t.Helper()
	return federationSiteMigration(t, federationSiteTablesMigrationName)
}

// TestFederationSiteTablesMigration pins the prerequisite shared schema
// migration. CE, EE, and SaaS all create the table that the edition-scoped
// column migrations alter, and rollback walks the whole federation_sites chain
// instead of dropping the table while the intermediate column migrations are
// still applied.
func TestFederationSiteTablesMigration(t *testing.T) {
	up, _ := federationSiteTablesMigration(t)

	t.Run("up", func(t *testing.T) {
		db, mock := newMigrationMockDB(t)
		mock.ExpectBegin()
		mock.ExpectExec(`CREATE TABLE "federation_sites"`).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()
		require.NoError(t, up(context.Background(), db))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("down after newer column migrations", func(t *testing.T) {
		db, mock, recorded := newRecordingMigrationMockDB(t)
		expectFederationSiteSchemaRollback(mock)

		_, isPublicDown := federationSiteMigration(t, federationSiteIsPublicMigrationName)
		_, appIDDown := federationSiteMigration(t, federationSiteAppIDMigrationName)
		_, tablesDown := federationSiteTablesMigration(t)
		for _, down := range []func(context.Context, *bun.DB) error{isPublicDown, appIDDown, tablesDown} {
			require.NoError(t, down(context.Background(), db))
		}
		require.NoError(t, mock.ExpectationsWereMet())

		queries := recorded()
		require.Equal(t, []string{
			`ALTER TABLE federation_sites DROP COLUMN IF EXISTS is_public`,
			federationSitesScopesTypeQuery,
			`ALTER TABLE federation_sites ADD COLUMN IF NOT EXISTS scopes_text text[]`,
			`UPDATE federation_sites SET scopes_text = CASE WHEN scopes IS NULL THEN ARRAY[]::text[] ELSE ARRAY(SELECT jsonb_array_elements_text(scopes)) END`,
			`ALTER TABLE federation_sites ALTER COLUMN scopes TYPE text[] USING scopes_text`,
			`ALTER TABLE federation_sites DROP COLUMN IF EXISTS scopes_text`,
			`ALTER TABLE federation_sites DROP COLUMN IF EXISTS app_id`,
			`DROP TABLE IF EXISTS "federation_sites" CASCADE`,
		}, queries)
		requireNoColumnTypeSubquery(t, queries)
	})
}
