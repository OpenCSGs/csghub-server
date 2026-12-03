package migrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"opencsg.com/csghub-server/builder/store/database"
)

func TestUpstreamLoadSchemaMigrationRegistered(t *testing.T) {
	for _, migration := range Migrations.Sorted() {
		if migration.Name == "20261110125423" {
			require.Equal(t, "aigateway_upstream_load_rollups", migration.Comment)
			require.NotNil(t, migration.Up)
			require.NotNil(t, migration.Down)
			return
		}
	}
	t.Fatal("upstream load schema migration is not registered")
}

func TestUpstreamQualityPostgresMigrationAndRollup(t *testing.T) {
	dsn := os.Getenv("AIGATEWAY_UPSTREAM_TEST_DSN")
	if dsn == "" {
		t.Skip("set AIGATEWAY_UPSTREAM_TEST_DSN to a disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sqldb, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	db := bun.NewDB(sqldb, pgdialect.New())
	defer db.Close()
	previousDB := database.GetDB()
	database.SetDB(&database.DB{BunDB: db, Operator: database.Operator{Core: db}})
	defer database.SetDB(previousDB)
	_, err = db.NewCreateTable().Model((*database.AIGatewayMetricEvent)(nil)).Exec(ctx)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "ALTER TABLE aigateway_metrics_events DROP COLUMN upstream_attempts")
	require.NoError(t, err)
	require.NoError(t, migrateAIGatewayUpstreamLoad(ctx, db))

	end := time.Now().UTC().Truncate(time.Minute)
	completedAt := end.Add(-time.Minute)
	attempts := []map[string]any{
		{"id": "first", "model": "runtime", "upstream_id": 1, "protocol": "chat", "stream": true,
			"outcome": "upstream_429", "ended_at": completedAt},
		{"id": "second", "model": "runtime", "upstream_id": 2, "protocol": "chat", "stream": true,
			"outcome": "completed", "ended_at": completedAt, "ttft_ms": 100, "generation_ms": 200,
			"prompt_tokens": 10, "completion_tokens": 21, "cached_prompt_tokens": 4, "cache_creation_tokens": 3,
			"load": map[string]any{"dimension": "rpm", "current": 70, "limit": 100, "queued": false}},
		{"id": "known-zero", "model": "runtime", "upstream_id": 2, "protocol": "chat", "stream": true,
			"outcome": "completed", "ended_at": completedAt, "prompt_tokens": 30, "cached_prompt_tokens": 0, "cache_creation_tokens": 20},
		{"id": "unknown-cache", "model": "runtime", "upstream_id": 2, "protocol": "chat", "stream": true,
			"outcome": "completed", "ended_at": completedAt, "prompt_tokens": 20},
		{"id": "invalid-cache", "model": "runtime", "upstream_id": 2, "protocol": "chat", "stream": true,
			"outcome": "completed", "ended_at": completedAt, "prompt_tokens": 40, "cached_prompt_tokens": 41},
		{"id": "cancel", "model": "runtime", "upstream_id": 2, "protocol": "chat", "stream": true,
			"outcome": "cancelled", "ended_at": completedAt},
	}
	encoded, err := json.Marshal(attempts)
	require.NoError(t, err)
	event := database.AIGatewayMetricEvent{BucketTime: completedAt, CreatedAt: end}
	event.UpstreamAttempts = encoded
	require.NoError(t, database.NewAIGatewayMetricEventStore().BatchInsert(ctx, []database.AIGatewayMetricEvent{event, event}))

	store := database.NewUpstreamQualityStore()
	windows, err := store.Measure(ctx, end)
	require.NoError(t, err)
	require.Len(t, windows, 2)
	for i := range windows {
		row := &windows[i]
		row.WindowEnd = end
		if row.UpstreamID == 1 {
			require.Equal(t, int64(1), row.Attempts)
			require.Zero(t, row.CacheRequests)
			require.Equal(t, int64(1), row.Failures)
		} else {
			require.Equal(t, int64(4), row.Attempts)
			require.Equal(t, int64(4), row.CacheRequests)
			require.Equal(t, int64(2), row.CacheSamples)
			require.Equal(t, int64(40), row.CachePromptTokens)
			require.Equal(t, int64(4), row.CacheReadTokens)
			require.Equal(t, int64(23), row.CacheCreationTokens)
			require.Equal(t, int64(0), row.Failures)
			require.Equal(t, 100.0, row.TTFTP90)
			require.Equal(t, 100.0, row.SpeedP50)
			require.Equal(t, 70.0, row.LoadP90)
			require.Equal(t, "rpm", row.LoadDimension)
		}
	}
	require.NoError(t, store.Save(ctx, end, windows))
	require.NoError(t, store.Save(ctx, end, windows))
	persisted, err := store.Previous(ctx, end.Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, persisted, 2)
	require.NoError(t, rollbackAIGatewayUpstreamLoad(ctx, db))
	_, err = db.NewDropTable().Model((*database.AIGatewayMetricEvent)(nil)).Exec(ctx)
	require.NoError(t, err)
}
