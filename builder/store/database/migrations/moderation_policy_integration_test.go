package migrations

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/migrate"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func TestModerationPolicyPostgres(t *testing.T) {
	dsn := os.Getenv("AIGATEWAY_UPSTREAM_TEST_DSN")
	if dsn == "" {
		t.Skip("set AIGATEWAY_UPSTREAM_TEST_DSN to a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	// Keep the migration and store on one session, isolated from existing tables.
	connConfig, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	connConfig.RuntimeParams["search_path"] = "pg_temp"
	pool := stdlib.OpenDB(*connConfig)
	pool.SetMaxOpenConns(1)
	db := bun.NewDB(pool, pgdialect.New())
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	previous := database.GetDB()
	database.SetDB(&database.DB{Operator: database.Operator{Core: db}, BunDB: db})
	t.Cleanup(func() { database.SetDB(previous) })

	registered := Migrations.Sorted()
	i := slices.IndexFunc(registered, func(m migrate.Migration) bool { return m.Name == "20261111135857" })
	require.NotEqual(t, -1, i, "moderation policy migration is not registered")
	migration := registered[i]
	require.NoError(t, migration.Up(ctx, db, nil))

	base := &config.Config{}
	row, err := database.LoadModerationPolicy(ctx, base)
	require.NoError(t, err)
	require.Zero(t, row.Revision)
	row.Settings.LLM.UnsafeRules = config.LLMUnsafeRules{{Level: "Unsafe", Category: "reviewer's rule"}}
	row.Models["guard"] = types.ModerationModel{ServiceID: 10, UpstreamID: 20, Model: "guard"}
	require.NoError(t, database.SaveModerationPolicy(ctx, row))
	require.ErrorIs(t, database.SaveModerationPolicy(ctx, row), database.ErrPolicyConflict)

	saved, err := database.LoadModerationPolicy(ctx, base)
	require.NoError(t, err)
	require.EqualValues(t, 1, saved.Revision)
	require.Equal(t, row.Settings.LLM.UnsafeRules, saved.Settings.LLM.UnsafeRules)
	require.Equal(t, row.Models, saved.Models)

	saved.Settings.PromptInjection.RiskThreshold = 0.72
	require.NoError(t, database.SaveModerationPolicy(ctx, saved))
	saved.Settings.PromptInjection.RiskThreshold = 0.1
	require.ErrorIs(t, database.SaveModerationPolicy(ctx, saved), database.ErrPolicyConflict)
	current, err := database.LoadModerationPolicy(ctx, base)
	require.NoError(t, err)
	require.EqualValues(t, 2, current.Revision)
	require.Equal(t, 0.72, current.Settings.PromptInjection.RiskThreshold)

	var settingsType, modelsType string
	require.NoError(t, db.QueryRowContext(ctx, "SELECT pg_typeof(settings)::text, pg_typeof(models)::text FROM pg_temp.moderation_policy_rows WHERE id = 1").Scan(&settingsType, &modelsType))
	require.Equal(t, "jsonb", settingsType)
	require.Equal(t, "jsonb", modelsType)
	require.NoError(t, migration.Down(ctx, db, nil))
	var removed bool
	require.NoError(t, db.QueryRowContext(ctx, "SELECT to_regclass('pg_temp.moderation_policy_rows') IS NULL").Scan(&removed))
	require.True(t, removed)
}
