package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
)

// TestAIGatewayMetricMinuteStore_UpsertBatch verifies the idempotent upsert
// logic: inserting the same (bucket_time, model, provider) twice should update
// rather than duplicate.
//
// The fixture verifies the ordinary table upsert contract; TimescaleDB extension
// and migration behavior remain outside this SQL mock test.
func TestAIGatewayMetricMinuteStore_UpsertBatch(t *testing.T) {
	t.Parallel()
	db := tests.InitSQLMockDB(t, sqlFixturesAigatewayMetricMinute)

	ctx := context.TODO()

	// Ensure the table exists (the base table is created by the migration's
	// createTables helper; create_hypertable is optional).
	err := db.RunInTx(ctx, func(ctx context.Context, tx database.Operator) error {
		_, err := tx.Core.NewCreateTable().
			Model((*database.AIGatewayMetricMinute)(nil)).
			IfNotExists().
			Exec(ctx)
		return err
	})
	require.NoError(t, err, "failed to ensure table exists")

	store := database.NewAIGatewayMetricMinuteStoreWithDB(db)

	bucket := time.Date(2026, 7, 31, 12, 0, 0, 0, time.UTC)

	// First insert.
	rows := []database.AIGatewayMetricMinute{
		{
			BucketTime:          bucket,
			RequestModel:        "auto",
			Model:               "qwen-72b",
			Provider:            "provider-a",
			RequestTotal:        100,
			RequestSuccess:      95,
			RequestFailed:       5,
			PromptTokens:        500,
			CompletionTokens:    200,
			TotalTokens:         700,
			CachedTokens:        150,
			CacheCreationTokens: 80,
			TTFTP50Ms:           180.5,
			QueueWaitP50Ms:      120,
			QueueDepth:          4,
			ActiveRequests:      12,
		},
	}
	err = store.UpsertBatch(ctx, rows)
	require.NoError(t, err)

	// Verify.
	result, err := store.QueryByTimeRange(ctx, bucket, bucket.Add(time.Minute), "qwen-72b")
	require.NoError(t, err)
	require.Len(t, result, 1)
	require.Equal(t, int64(100), result[0].RequestTotal)
	require.Equal(t, "auto", result[0].RequestModel)
	require.Equal(t, "qwen-72b", result[0].Model)
	require.Equal(t, "provider-a", result[0].Provider)
	require.Equal(t, int64(150), result[0].CachedTokens)
	require.Equal(t, int64(80), result[0].CacheCreationTokens)
	require.Equal(t, 120.0, result[0].QueueWaitP50Ms)
	require.Equal(t, int64(4), result[0].QueueDepth)

	// Second insert with updated values (idempotent upsert).
	rows[0].RequestTotal = 150
	rows[0].TTFTP50Ms = 200.0
	err = store.UpsertBatch(ctx, rows)
	require.NoError(t, err)

	// Verify updated values.
	result, err = store.QueryByTimeRange(ctx, bucket, bucket.Add(time.Minute), "qwen-72b")
	require.NoError(t, err)
	require.Len(t, result, 1)
	require.Equal(t, int64(150), result[0].RequestTotal)
	require.Equal(t, 200.0, result[0].TTFTP50Ms)

	// Cleanup.
	_, _ = db.Core.NewDelete().Model((*database.AIGatewayMetricMinute)(nil)).Where("bucket_time = ?", bucket).Exec(ctx)
}

func TestAIGatewayMetricMinuteStore_QueryByTimeRange_AllModels(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAigatewayMetricMinute)

	ctx := context.TODO()

	err := db.RunInTx(ctx, func(ctx context.Context, tx database.Operator) error {
		_, err := tx.Core.NewCreateTable().
			Model((*database.AIGatewayMetricMinute)(nil)).
			IfNotExists().
			Exec(ctx)
		return err
	})
	require.NoError(t, err)

	store := database.NewAIGatewayMetricMinuteStoreWithDB(db)

	bucket := time.Date(2026, 7, 31, 13, 0, 0, 0, time.UTC)
	rows := []database.AIGatewayMetricMinute{
		{BucketTime: bucket, RequestModel: "model-a", Model: "model-a", Provider: "provider-a", RequestTotal: 10},
		{BucketTime: bucket, RequestModel: "model-b", Model: "model-b", Provider: "provider-b", RequestTotal: 20},
		// Same resolved model as model-a but requested through "auto": the
		// request_model dimension must keep the two rows apart.
		{BucketTime: bucket, RequestModel: "auto", Model: "model-a", Provider: "provider-a", RequestTotal: 30},
	}
	err = store.UpsertBatch(ctx, rows)
	require.NoError(t, err)

	// Query all models (empty model filter).
	result, err := store.QueryByTimeRange(ctx, bucket, bucket.Add(time.Minute), "")
	require.NoError(t, err)
	require.Len(t, result, 3)

	// Cleanup.
	_, _ = db.Core.NewDelete().Model((*database.AIGatewayMetricMinute)(nil)).Where("bucket_time = ?", bucket).Exec(ctx)
}

func TestAIGatewayMetricMinuteStore_UpsertBatch_Empty(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAigatewayMetricMinute)

	store := database.NewAIGatewayMetricMinuteStoreWithDB(db)
	err := store.UpsertBatch(context.TODO(), nil)
	require.NoError(t, err)
}

// sqlFixturesAigatewayMetricMinute shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAigatewayMetricMinute = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"createStatement_3f6bd74":              `CREATE TABLE IF NOT EXISTS "aigateway_metrics_minute" ("bucket_time" TIMESTAMPTZ NOT NULL, "request_model" VARCHAR NOT NULL DEFAULT '', "model" VARCHAR NOT NULL, "provider" VARCHAR NOT NULL DEFAULT '', "request_total" BIGINT NOT NULL DEFAULT 0, "request_success" BIGINT NOT NULL DEFAULT 0, "request_failed" BIGINT NOT NULL DEFAULT 0, "rate_limited" BIGINT NOT NULL DEFAULT 0, "prompt_tokens" BIGINT NOT NULL DEFAULT 0, "completion_tokens" BIGINT NOT NULL DEFAULT 0, "total_tokens" BIGINT NOT NULL DEFAULT 0, "cached_tokens" BIGINT NOT NULL DEFAULT 0, "cache_creation_tokens" BIGINT NOT NULL DEFAULT 0, "ttft_p50_ms" DOUBLE PRECISION, "ttft_p90_ms" DOUBLE PRECISION, "latency_p50_ms" DOUBLE PRECISION, "latency_p90_ms" DOUBLE PRECISION, "queue_wait_p50_ms" DOUBLE PRECISION, "queue_wait_p90_ms" DOUBLE PRECISION, "queue_depth" BIGINT, "active_requests" BIGINT NOT NULL DEFAULT 0, "created_at" TIMESTAMPTZ NOT NULL DEFAULT current_timestamp, "updated_at" TIMESTAMPTZ NOT NULL DEFAULT current_timestamp, PRIMARY KEY ("bucket_time", "request_model", "model", "provider"))`,
		"deleteAigatewayMetricsMinute_f306535": `DELETE FROM "aigateway_metrics_minute" AS "amm" WHERE (bucket_time = '{{timestamp}}')`,
		"insertAigatewayMetricsMinute_d0d5291": `INSERT INTO "aigateway_metrics_minute" AS "amm" ("bucket_time", "request_model", "model", "provider", "request_total", "request_success", "request_failed", "rate_limited", "prompt_tokens", "completion_tokens", "total_tokens", "cached_tokens", "cache_creation_tokens", "ttft_p50_ms", "ttft_p90_ms", "latency_p50_ms", "latency_p90_ms", "queue_wait_p50_ms", "queue_wait_p90_ms", "queue_depth", "active_requests", "created_at", "updated_at") VALUES ('{{timestamp}}', 'auto', 'qwen-72b', 'provider-a', 100, 95, 5, DEFAULT, 500, 200, 700, 150, 80, 180.5, DEFAULT, DEFAULT, DEFAULT, 120, DEFAULT, 4, 12, DEFAULT, DEFAULT) ON CONFLICT (bucket_time, request_model, model, provider) DO UPDATE SET request_total = EXCLUDED.request_total, request_success = EXCLUDED.request_success, request_failed = EXCLUDED.request_failed, rate_limited = EXCLUDED.rate_limited, prompt_tokens = EXCLUDED.prompt_tokens, completion_tokens = EXCLUDED.completion_tokens, total_tokens = EXCLUDED.total_tokens, cached_tokens = EXCLUDED.cached_tokens, cache_creation_tokens = EXCLUDED.cache_creation_tokens, ttft_p50_ms = EXCLUDED.ttft_p50_ms, ttft_p90_ms = EXCLUDED.ttft_p90_ms, latency_p50_ms = EXCLUDED.latency_p50_ms, latency_p90_ms = EXCLUDED.latency_p90_ms, queue_wait_p50_ms = EXCLUDED.queue_wait_p50_ms, queue_wait_p90_ms = EXCLUDED.queue_wait_p90_ms, queue_depth = EXCLUDED.queue_depth, active_requests = EXCLUDED.active_requests, updated_at = current_timestamp RETURNING "rate_limited", "ttft_p90_ms", "latency_p50_ms", "latency_p90_ms", "queue_wait_p90_ms", "created_at", "updated_at"`,
		"selectAigatewayMetricsMinute_fa638a9": `SELECT "amm"."bucket_time", "amm"."request_model", "amm"."model", "amm"."provider", "amm"."request_total", "amm"."request_success", "amm"."request_failed", "amm"."rate_limited", "amm"."prompt_tokens", "amm"."completion_tokens", "amm"."total_tokens", "amm"."cached_tokens", "amm"."cache_creation_tokens", "amm"."ttft_p50_ms", "amm"."ttft_p90_ms", "amm"."latency_p50_ms", "amm"."latency_p90_ms", "amm"."queue_wait_p50_ms", "amm"."queue_wait_p90_ms", "amm"."queue_depth", "amm"."active_requests", "amm"."created_at", "amm"."updated_at" FROM "aigateway_metrics_minute" AS "amm" WHERE (bucket_time >= '{{timestamp}}') AND (bucket_time < '{{timestamp}}') AND (model = 'qwen-72b') ORDER BY "bucket_time" DESC`,
		"insertAigatewayMetricsMinute_319aaf5": `INSERT INTO "aigateway_metrics_minute" AS "amm" ("bucket_time", "request_model", "model", "provider", "request_total", "request_success", "request_failed", "rate_limited", "prompt_tokens", "completion_tokens", "total_tokens", "cached_tokens", "cache_creation_tokens", "ttft_p50_ms", "ttft_p90_ms", "latency_p50_ms", "latency_p90_ms", "queue_wait_p50_ms", "queue_wait_p90_ms", "queue_depth", "active_requests", "created_at", "updated_at") VALUES ('{{timestamp}}', 'auto', 'qwen-72b', 'provider-a', 150, 95, 5, DEFAULT, 500, 200, 700, 150, 80, 200, DEFAULT, DEFAULT, DEFAULT, 120, DEFAULT, 4, 12, '{{timestamp}}', '{{timestamp}}') ON CONFLICT (bucket_time, request_model, model, provider) DO UPDATE SET request_total = EXCLUDED.request_total, request_success = EXCLUDED.request_success, request_failed = EXCLUDED.request_failed, rate_limited = EXCLUDED.rate_limited, prompt_tokens = EXCLUDED.prompt_tokens, completion_tokens = EXCLUDED.completion_tokens, total_tokens = EXCLUDED.total_tokens, cached_tokens = EXCLUDED.cached_tokens, cache_creation_tokens = EXCLUDED.cache_creation_tokens, ttft_p50_ms = EXCLUDED.ttft_p50_ms, ttft_p90_ms = EXCLUDED.ttft_p90_ms, latency_p50_ms = EXCLUDED.latency_p50_ms, latency_p90_ms = EXCLUDED.latency_p90_ms, queue_wait_p50_ms = EXCLUDED.queue_wait_p50_ms, queue_wait_p90_ms = EXCLUDED.queue_wait_p90_ms, queue_depth = EXCLUDED.queue_depth, active_requests = EXCLUDED.active_requests, updated_at = current_timestamp RETURNING "rate_limited", "ttft_p90_ms", "latency_p50_ms", "latency_p90_ms", "queue_wait_p90_ms"`,
	},
	Columns: map[string][]string{
		"aigatewayMetricsMinuteFields_11f56bf": {"bucket_time", "request_model", "model", "provider", "request_total", "request_success", "request_failed", "rate_limited", "prompt_tokens", "completion_tokens", "total_tokens", "cached_tokens", "cache_creation_tokens", "ttft_p50_ms", "ttft_p90_ms", "latency_p50_ms", "latency_p90_ms", "queue_wait_p50_ms", "queue_wait_p90_ms", "queue_depth", "active_requests", "created_at", "updated_at"},
		"aigatewayMetricsMinuteFields_d0a38b0": {"rate_limited", "ttft_p90_ms", "latency_p50_ms", "latency_p90_ms", "queue_wait_p90_ms", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAIGatewayMetricMinuteStore_UpsertBatch_Empty": {
			"default": `[
]`,
		},
		"TestAIGatewayMetricMinuteStore_QueryByTimeRange_AllModels": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"createStatement_3f6bd74"},
{"tx":"commit"},
{"sql":"INSERT INTO \"aigateway_metrics_minute\" AS \"amm\" (\"bucket_time\", \"request_model\", \"model\", \"provider\", \"request_total\", \"request_success\", \"request_failed\", \"rate_limited\", \"prompt_tokens\", \"completion_tokens\", \"total_tokens\", \"cached_tokens\", \"cache_creation_tokens\", \"ttft_p50_ms\", \"ttft_p90_ms\", \"latency_p50_ms\", \"latency_p90_ms\", \"queue_wait_p50_ms\", \"queue_wait_p90_ms\", \"queue_depth\", \"active_requests\", \"created_at\", \"updated_at\") VALUES ('{{timestamp}}', 'model-a', 'model-a', 'provider-a', 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), ('{{timestamp}}', 'model-b', 'model-b', 'provider-b', 20, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), ('{{timestamp}}', 'auto', 'model-a', 'provider-a', 30, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (bucket_time, request_model, model, provider) DO UPDATE SET request_total = EXCLUDED.request_total, request_success = EXCLUDED.request_success, request_failed = EXCLUDED.request_failed, rate_limited = EXCLUDED.rate_limited, prompt_tokens = EXCLUDED.prompt_tokens, completion_tokens = EXCLUDED.completion_tokens, total_tokens = EXCLUDED.total_tokens, cached_tokens = EXCLUDED.cached_tokens, cache_creation_tokens = EXCLUDED.cache_creation_tokens, ttft_p50_ms = EXCLUDED.ttft_p50_ms, ttft_p90_ms = EXCLUDED.ttft_p90_ms, latency_p50_ms = EXCLUDED.latency_p50_ms, latency_p90_ms = EXCLUDED.latency_p90_ms, queue_wait_p50_ms = EXCLUDED.queue_wait_p50_ms, queue_wait_p90_ms = EXCLUDED.queue_wait_p90_ms, queue_depth = EXCLUDED.queue_depth, active_requests = EXCLUDED.active_requests, updated_at = current_timestamp RETURNING \"request_success\", \"request_failed\", \"rate_limited\", \"prompt_tokens\", \"completion_tokens\", \"total_tokens\", \"cached_tokens\", \"cache_creation_tokens\", \"ttft_p50_ms\", \"ttft_p90_ms\", \"latency_p50_ms\", \"latency_p90_ms\", \"queue_wait_p50_ms\", \"queue_wait_p90_ms\", \"queue_depth\", \"active_requests\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-07-31 13:00:00+00:00"},{"kind":"timestamp","value":"2026-07-31 13:00:00+00:00"},{"kind":"timestamp","value":"2026-07-31 13:00:00+00:00"}],"columns":["request_success","request_failed","rate_limited","prompt_tokens","completion_tokens","total_tokens","cached_tokens","cache_creation_tokens","ttft_p50_ms","ttft_p90_ms","latency_p50_ms","latency_p90_ms","queue_wait_p50_ms","queue_wait_p90_ms","queue_depth","active_requests","created_at","updated_at"],"rows":[
  [0,0,0,0,0,0,0,0,null,null,null,null,null,null,null,0,{"time":"2026-11-05T13:58:20.525245Z"},{"time":"2026-11-05T13:58:20.525245Z"}],
  [0,0,0,0,0,0,0,0,null,null,null,null,null,null,null,0,{"time":"2026-11-05T13:58:20.525245Z"},{"time":"2026-11-05T13:58:20.525245Z"}],
  [0,0,0,0,0,0,0,0,null,null,null,null,null,null,null,0,{"time":"2026-11-05T13:58:20.525245Z"},{"time":"2026-11-05T13:58:20.525245Z"}]
]},
{"sql":"SELECT \"amm\".\"bucket_time\", \"amm\".\"request_model\", \"amm\".\"model\", \"amm\".\"provider\", \"amm\".\"request_total\", \"amm\".\"request_success\", \"amm\".\"request_failed\", \"amm\".\"rate_limited\", \"amm\".\"prompt_tokens\", \"amm\".\"completion_tokens\", \"amm\".\"total_tokens\", \"amm\".\"cached_tokens\", \"amm\".\"cache_creation_tokens\", \"amm\".\"ttft_p50_ms\", \"amm\".\"ttft_p90_ms\", \"amm\".\"latency_p50_ms\", \"amm\".\"latency_p90_ms\", \"amm\".\"queue_wait_p50_ms\", \"amm\".\"queue_wait_p90_ms\", \"amm\".\"queue_depth\", \"amm\".\"active_requests\", \"amm\".\"created_at\", \"amm\".\"updated_at\" FROM \"aigateway_metrics_minute\" AS \"amm\" WHERE (bucket_time >= '{{timestamp}}') AND (bucket_time < '{{timestamp}}') ORDER BY \"bucket_time\" DESC","bindings":[{"kind":"timestamp","value":"2026-07-31 13:00:00+00:00"},{"kind":"timestamp","value":"2026-07-31 13:01:00+00:00"}],"columns_ref":"aigatewayMetricsMinuteFields_11f56bf","rows":[
  [{"time":"2026-07-31T13:00:00Z"},"model-a","model-a","provider-a",10,0,0,0,0,0,0,0,0,null,null,null,null,null,null,null,0,{"time":"2026-11-05T13:58:20.525245Z"},{"time":"2026-11-05T13:58:20.525245Z"}],
  [{"time":"2026-07-31T13:00:00Z"},"model-b","model-b","provider-b",20,0,0,0,0,0,0,0,0,null,null,null,null,null,null,null,0,{"time":"2026-11-05T13:58:20.525245Z"},{"time":"2026-11-05T13:58:20.525245Z"}],
  [{"time":"2026-07-31T13:00:00Z"},"auto","model-a","provider-a",30,0,0,0,0,0,0,0,0,null,null,null,null,null,null,null,0,{"time":"2026-11-05T13:58:20.525245Z"},{"time":"2026-11-05T13:58:20.525245Z"}]
]},
{"bindings":[{"kind":"timestamp","value":"2026-07-31 13:00:00+00:00"}],"affected":3,"sql_ref":"deleteAigatewayMetricsMinute_f306535"}
]`,
		},
		"TestAIGatewayMetricMinuteStore_UpsertBatch": {
			"saas": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"createStatement_3f6bd74"},
{"tx":"commit"},
{"rows":[[0,null,null,null,null,{"time":"2026-11-13T16:56:19.356426Z"},{"time":"2026-11-13T16:56:19.356426Z"}]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"}],"sql_ref":"insertAigatewayMetricsMinute_d0d5291","columns_ref":"aigatewayMetricsMinuteFields_d0a38b0"},
{"rows":[[{"time":"2026-07-31T12:00:00Z"},"auto","qwen-72b","provider-a",100,95,5,0,500,200,700,150,80,{"float":180.5},null,null,null,{"float":120},null,4,12,{"time":"2026-11-13T16:56:19.356426Z"},{"time":"2026-11-13T16:56:19.356426Z"}]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"},{"kind":"timestamp","value":"2026-07-31 12:01:00+00:00"}],"sql_ref":"selectAigatewayMetricsMinute_fa638a9","columns_ref":"aigatewayMetricsMinuteFields_11f56bf"},
{"columns":["rate_limited","ttft_p90_ms","latency_p50_ms","latency_p90_ms","queue_wait_p90_ms"],"rows":[[0,null,null,null,null]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.356426+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.356426+00:00"}],"sql_ref":"insertAigatewayMetricsMinute_319aaf5"},
{"rows":[[{"time":"2026-07-31T12:00:00Z"},"auto","qwen-72b","provider-a",150,95,5,0,500,200,700,150,80,{"float":200},null,null,null,{"float":120},null,4,12,{"time":"2026-11-13T16:56:19.356426Z"},{"time":"2026-11-13T16:56:19.356426Z"}]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"},{"kind":"timestamp","value":"2026-07-31 12:01:00+00:00"}],"sql_ref":"selectAigatewayMetricsMinute_fa638a9","columns_ref":"aigatewayMetricsMinuteFields_11f56bf"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"}],"sql_ref":"deleteAigatewayMetricsMinute_f306535"}
]`,
			"ee": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"createStatement_3f6bd74"},
{"tx":"commit"},
{"rows":[[0,null,null,null,null,{"time":"2026-11-13T16:49:04.156403Z"},{"time":"2026-11-13T16:49:04.156403Z"}]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"}],"sql_ref":"insertAigatewayMetricsMinute_d0d5291","columns_ref":"aigatewayMetricsMinuteFields_d0a38b0"},
{"rows":[[{"time":"2026-07-31T12:00:00Z"},"auto","qwen-72b","provider-a",100,95,5,0,500,200,700,150,80,{"float":180.5},null,null,null,{"float":120},null,4,12,{"time":"2026-11-13T16:49:04.156403Z"},{"time":"2026-11-13T16:49:04.156403Z"}]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"},{"kind":"timestamp","value":"2026-07-31 12:01:00+00:00"}],"sql_ref":"selectAigatewayMetricsMinute_fa638a9","columns_ref":"aigatewayMetricsMinuteFields_11f56bf"},
{"columns":["rate_limited","ttft_p90_ms","latency_p50_ms","latency_p90_ms","queue_wait_p90_ms"],"rows":[[0,null,null,null,null]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:04.156403+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:04.156403+00:00"}],"sql_ref":"insertAigatewayMetricsMinute_319aaf5"},
{"rows":[[{"time":"2026-07-31T12:00:00Z"},"auto","qwen-72b","provider-a",150,95,5,0,500,200,700,150,80,{"float":200},null,null,null,{"float":120},null,4,12,{"time":"2026-11-13T16:49:04.156403Z"},{"time":"2026-11-13T16:49:04.156403Z"}]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"},{"kind":"timestamp","value":"2026-07-31 12:01:00+00:00"}],"sql_ref":"selectAigatewayMetricsMinute_fa638a9","columns_ref":"aigatewayMetricsMinuteFields_11f56bf"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"}],"sql_ref":"deleteAigatewayMetricsMinute_f306535"}
]`,
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"createStatement_3f6bd74"},
{"tx":"commit"},
{"rows":[[0,null,null,null,null,{"time":"2026-11-13T16:54:04.003603Z"},{"time":"2026-11-13T16:54:04.003603Z"}]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"}],"sql_ref":"insertAigatewayMetricsMinute_d0d5291","columns_ref":"aigatewayMetricsMinuteFields_d0a38b0"},
{"rows":[[{"time":"2026-07-31T12:00:00Z"},"auto","qwen-72b","provider-a",100,95,5,0,500,200,700,150,80,{"float":180.5},null,null,null,{"float":120},null,4,12,{"time":"2026-11-13T16:54:04.003603Z"},{"time":"2026-11-13T16:54:04.003603Z"}]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"},{"kind":"timestamp","value":"2026-07-31 12:01:00+00:00"}],"sql_ref":"selectAigatewayMetricsMinute_fa638a9","columns_ref":"aigatewayMetricsMinuteFields_11f56bf"},
{"columns":["rate_limited","ttft_p90_ms","latency_p50_ms","latency_p90_ms","queue_wait_p90_ms"],"rows":[[0,null,null,null,null]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:04.003603+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:04.003603+00:00"}],"sql_ref":"insertAigatewayMetricsMinute_319aaf5"},
{"rows":[[{"time":"2026-07-31T12:00:00Z"},"auto","qwen-72b","provider-a",150,95,5,0,500,200,700,150,80,{"float":200},null,null,null,{"float":120},null,4,12,{"time":"2026-11-13T16:54:04.003603Z"},{"time":"2026-11-13T16:54:04.003603Z"}]],"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"},{"kind":"timestamp","value":"2026-07-31 12:01:00+00:00"}],"sql_ref":"selectAigatewayMetricsMinute_fa638a9","columns_ref":"aigatewayMetricsMinuteFields_11f56bf"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-07-31 12:00:00+00:00"}],"sql_ref":"deleteAigatewayMetricsMinute_f306535"}
]`,
		},
	},
})
