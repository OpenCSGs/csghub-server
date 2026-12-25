package database_test

import (
	"context"
	"opencsg.com/csghub-server/common/testutil"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/migrate"
	"opencsg.com/csghub-server/builder/store/database/migrations"
)

func xnetDispatchMigration(t *testing.T) migrate.Migration {
	t.Helper()
	for _, migration := range migrations.Migrations.Sorted() {
		if migration.Name == "20260924033917" {
			return migration
		}
	}
	t.Fatal("Xnet dispatch migration not registered")
	return migrate.Migration{}
}

// TestXnetDispatchMigration_ValidIndexSQLContract verifies business decisions and ordered SQL calls without PostgreSQL.
func TestXnetDispatchMigration_ValidIndexSQLContract(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesXnetDispatchMigrationTestContracts)
	ctx := context.Background()
	migration := xnetDispatchMigration(t)
	require.NoError(t, migration.Up(ctx, db.BunDB, nil))
	require.NoError(t, migration.Up(ctx, db.BunDB, nil))
	require.NoError(t, migration.Down(ctx, db.BunDB, nil))
}

// Cancel at a later index to reproduce an interrupted startup migration without
// relying on machine speed or building a production-sized table.
type cancelXnetIndexBuild struct{ cancel context.CancelFunc }

func (h *cancelXnetIndexBuild) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	if h.cancel != nil && strings.Contains(event.Query, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_repositories_xnet_migration_intent") {
		h.cancel()
		h.cancel = nil
	}
	return ctx
}
func (*cancelXnetIndexBuild) AfterQuery(context.Context, *bun.QueryEvent) {}

// TestXnetDispatchMigration_RetryPreservesValidIndexSnapshot verifies business decisions and ordered SQL calls without PostgreSQL.
func TestXnetDispatchMigration_RetryPreservesValidIndexSnapshot(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesXnetDispatchMigrationTestContracts)
	ctx := context.Background()
	migration := xnetDispatchMigration(t)
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	db.BunDB.AddQueryHook(&cancelXnetIndexBuild{cancel: cancel})
	require.Error(t, migration.Up(interrupted, db.BunDB, nil))
	require.ErrorIs(t, interrupted.Err(), context.Canceled)
	require.NoError(t, migration.Up(ctx, db.BunDB, nil))
}

// TestXnetDispatchMigration_RebuildsInvalidIndexSnapshot verifies business decisions and ordered SQL calls without PostgreSQL.
func TestXnetDispatchMigration_RebuildsInvalidIndexSnapshot(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesXnetDispatchMigrationTestContracts)
	ctx := context.Background()
	migration := xnetDispatchMigration(t)
	require.NoError(t, migration.Up(ctx, db.BunDB, nil))
}

// sqlFixturesXnetDispatchMigrationTestContracts holds SQL contracts beside the tests.
var sqlFixturesXnetDispatchMigrationTestContracts = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"alterStatement_11190b4":  `ALTER TABLE repositories ADD COLUMN IF NOT EXISTS xnet_migration_intent VARCHAR NOT NULL DEFAULT 'inactive'; ALTER TABLE lfs_meta_objects ADD COLUMN IF NOT EXISTS xnet_dispatch_status VARCHAR NOT NULL DEFAULT 'pending', ADD COLUMN IF NOT EXISTS xnet_dispatched_at TIMESTAMPTZ NULL, ADD COLUMN IF NOT EXISTS xnet_next_attempt_at TIMESTAMPTZ NULL, ADD COLUMN IF NOT EXISTS xnet_dispatch_attempts INTEGER NOT NULL DEFAULT 0`,
		"selectStatement_1ad78b1": `SELECT EXISTS ( SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('idx_lfs_meta_objects_xnet_dispatch') AND NOT indisvalid )`,
		"createStatement_a23fe7e": `CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_lfs_meta_objects_xnet_dispatch ON lfs_meta_objects (xnet_dispatch_status, xnet_next_attempt_at, xnet_dispatched_at, id) WHERE xnet_used = FALSE`,
		"selectStatement_8af1b08": `SELECT EXISTS ( SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('idx_repositories_xnet_migration_intent') AND NOT indisvalid )`,
		"createStatement_3968851": `CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_repositories_xnet_migration_intent ON repositories (xnet_migration_intent, id)`,
		"selectStatement_4f01522": `SELECT EXISTS ( SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('idx_lfs_meta_objects_repository_xnet_dispatch') AND NOT indisvalid )`,
		"createStatement_9b02b0a": `CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_lfs_meta_objects_repository_xnet_dispatch ON lfs_meta_objects (repository_id, xnet_dispatch_status, xnet_next_attempt_at, xnet_dispatched_at, id) WHERE xnet_used = FALSE`,
		"createStatement_724247e": `CREATE TABLE IF NOT EXISTS xnet_dispatch_rate_limits ( name VARCHAR PRIMARY KEY, next_allowed_at TIMESTAMPTZ NOT NULL )`,
	},
	Tests: map[string]map[string]string{
		"TestXnetDispatchMigration_RebuildsInvalidIndexSnapshot": {
			"default": `[
{"affected":0,"sql_ref":"alterStatement_11190b4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_1ad78b1"},
{"affected":0,"sql_ref":"createStatement_a23fe7e"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_8af1b08"},
{"affected":0,"sql_ref":"createStatement_3968851"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectStatement_4f01522"},
{"affected":0,"sql":"DROP INDEX CONCURRENTLY IF EXISTS \"idx_lfs_meta_objects_repository_xnet_dispatch\""},
{"affected":0,"sql_ref":"createStatement_9b02b0a"},
{"affected":0,"sql_ref":"createStatement_724247e"}
]`,
		},
		"TestXnetDispatchMigration_ValidIndexSQLContract": {
			"default": `[
{"affected":0,"sql_ref":"alterStatement_11190b4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_1ad78b1"},
{"affected":0,"sql_ref":"createStatement_a23fe7e"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_8af1b08"},
{"affected":0,"sql_ref":"createStatement_3968851"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_4f01522"},
{"affected":0,"sql_ref":"createStatement_9b02b0a"},
{"affected":0,"sql_ref":"createStatement_724247e"},
{"affected":0,"sql_ref":"alterStatement_11190b4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_1ad78b1"},
{"affected":0,"sql_ref":"createStatement_a23fe7e"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_8af1b08"},
{"affected":0,"sql_ref":"createStatement_3968851"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_4f01522"},
{"affected":0,"sql_ref":"createStatement_9b02b0a"},
{"affected":0,"sql_ref":"createStatement_724247e"},
{"affected":0,"sql":"DROP INDEX CONCURRENTLY IF EXISTS idx_lfs_meta_objects_repository_xnet_dispatch"},
{"affected":0,"sql":"DROP INDEX CONCURRENTLY IF EXISTS idx_repositories_xnet_migration_intent"},
{"affected":0,"sql":"DROP INDEX CONCURRENTLY IF EXISTS idx_lfs_meta_objects_xnet_dispatch"},
{"affected":0,"sql":"DROP TABLE IF EXISTS xnet_dispatch_rate_limits"},
{"affected":0,"sql":"ALTER TABLE repositories DROP COLUMN IF EXISTS xnet_migration_intent; ALTER TABLE lfs_meta_objects DROP COLUMN IF EXISTS xnet_dispatch_attempts, DROP COLUMN IF EXISTS xnet_next_attempt_at, DROP COLUMN IF EXISTS xnet_dispatched_at, DROP COLUMN IF EXISTS xnet_dispatch_status"}
]`,
		},
		"TestXnetDispatchMigration_RetryPreservesValidIndexSnapshot": {
			"default": `[
{"affected":0,"sql_ref":"alterStatement_11190b4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_1ad78b1"},
{"affected":0,"sql_ref":"createStatement_a23fe7e"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_8af1b08"},
{"affected":0,"sql_ref":"alterStatement_11190b4"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_1ad78b1"},
{"affected":0,"sql_ref":"createStatement_a23fe7e"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_8af1b08"},
{"affected":0,"sql_ref":"createStatement_3968851"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectStatement_4f01522"},
{"affected":0,"sql_ref":"createStatement_9b02b0a"},
{"affected":0,"sql_ref":"createStatement_724247e"}
]`,
		},
	},
})
