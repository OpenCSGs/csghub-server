package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAIGatewayMetricEventStore_List(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAigatewayMetricEvent)

	ctx := context.TODO()

	// The metrics tables are created from the CURRENT models (self-contained
	// fixture; the schema change is applied out-of-band in production).
	ensureAIGatewayMetricsTables(t, db)

	store := database.NewAIGatewayMetricEventStoreWithDB(db)
	upstreamStore := database.NewUpstreamStoreWithDB(db, nil)

	// Create an upstream so we can exercise the llm_config_id resolution.
	up := &database.Upstream{LLMConfigID: 42, URL: "http://upstream", Weight: 1, Enabled: true}
	require.NoError(t, upstreamStore.Create(ctx, up))

	base := time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)
	events := []database.AIGatewayMetricEvent{
		{
			BucketTime: base, StartTime: base,
			Model: "kimi-k3", Provider: "p1", UpstreamID: up.ID,
			APIKeyMasked: "sk-a***1a2b", Username: "alice",
			StatusCode: 200, LatencyMs: 8200, TTFTMs: 2440, QueueWaitMs: 30,
			PromptTokens: 43551, CompletionTokens: 280, TotalTokens: 43831, CachedTokens: 100,
			CreatedAt: base,
		},
		{
			BucketTime: base.Add(2 * time.Minute), StartTime: base.Add(2 * time.Minute),
			Model: "qwen-72b", Provider: "p2", UpstreamID: up.ID,
			APIKeyMasked: "sk-b***9b1c", Username: "bob",
			StatusCode: 500, ErrorType: "upstream_error", ErrorMessage: "boom",
			LatencyMs: 1200, TTFTMs: 200,
			PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15,
			CreatedAt: base.Add(2 * time.Minute),
		},
		{
			// Outside the query range.
			BucketTime: base.Add(72 * time.Hour), StartTime: base.Add(72 * time.Hour),
			Model: "kimi-k3", StatusCode: 200, CreatedAt: base.Add(72 * time.Hour),
		},
	}
	require.NoError(t, store.BatchInsert(ctx, events))

	query := types.AIGatewayMetricEventQuery{
		StartTime: base.Add(-time.Minute),
		EndTime:   base.Add(time.Hour),
		Per:       10,
		Page:      1,
	}
	got, total, err := store.List(ctx, query)
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, got, 2)
	// Newest first.
	require.Equal(t, "qwen-72b", got[0].Model)
	require.Equal(t, "kimi-k3", got[1].Model)
	require.Equal(t, "boom", got[0].ErrorMessage)

	// Filter by model.
	query.Model = "kimi-k3"
	got, total, err = store.List(ctx, query)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, "kimi-k3", got[0].Model)

	// Filter by status code.
	query.Model = ""
	query.StatusCode = 500
	got, total, err = store.List(ctx, query)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, 500, got[0].StatusCode)

	// Filter by username.
	query.StatusCode = 0
	query.Username = "alice"
	got, total, err = store.List(ctx, query)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, "alice", got[0].Username)

	// Filter by masked api key.
	query.Username = ""
	query.APIKeyMasked = "sk-a***1a2b"
	got, total, err = store.List(ctx, query)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, "sk-a***1a2b", got[0].APIKeyMasked)

	// Filter by request id.
	query.APIKeyMasked = ""
	query.RequestID = "no-such-id"
	_, total, err = store.List(ctx, query)
	require.NoError(t, err)
	require.Equal(t, int64(0), total)

	// Pagination.
	query = types.AIGatewayMetricEventQuery{
		StartTime: base.Add(-time.Minute),
		EndTime:   base.Add(time.Hour),
		Per:       1,
		Page:      2,
	}
	got, total, err = store.List(ctx, query)
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, got, 1)
	require.Equal(t, "kimi-k3", got[0].Model)

	// Missing time range is rejected.
	_, _, err = store.List(ctx, types.AIGatewayMetricEventQuery{Per: 10, Page: 1})
	require.Error(t, err)
}

func TestAIGatewayMetricEventStore_List_MinuteAlignedBounds(t *testing.T) {
	t.Parallel()
	// bucket_time is minute-truncated on write; second-precision query
	// bounds must be truncated down too, or the first minute's bucket is
	// excluded (start 15:04:30 would miss bucket 15:04:00).
	db := newFixtureStoreDB(t, sqlFixturesAigatewayMetricEvent)

	ctx := context.TODO()
	ensureAIGatewayMetricsTables(t, db)

	store := database.NewAIGatewayMetricEventStoreWithDB(db)

	base := time.Date(2026, 9, 16, 15, 4, 0, 0, time.UTC)
	require.NoError(t, store.BatchInsert(ctx, []database.AIGatewayMetricEvent{
		{
			// Falls in the bucket containing the second-precision start.
			BucketTime: base, StartTime: base.Add(30 * time.Second),
			Model: "kimi-k3", StatusCode: 200, CreatedAt: base,
		},
	}))

	query := types.AIGatewayMetricEventQuery{
		// Second-precision bounds straddling the bucket.
		StartTime: base.Add(30 * time.Second),
		EndTime:   base.Add(90 * time.Second),
		Per:       10,
		Page:      1,
	}
	got, total, err := store.List(ctx, query)
	require.NoError(t, err)
	require.Equal(t, int64(1), total, "bucket 15:04:00 must not be excluded by start 15:04:30")
	require.Len(t, got, 1)
	require.Equal(t, "kimi-k3", got[0].Model)
}

// TestAIGatewayMetricEventStore_List_ProviderFilter verifies the provider
// filter is pushed down to SQL on both the count and the page query.
func TestAIGatewayMetricEventStore_List_ProviderFilter(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAIGatewayMetricEventStoreWithDB(db)

	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	mock.ExpectQuery(mockSQLPattern(
		`SELECT count(*) FROM "aigateway_metrics_events" AS "ame"`,
		`AND (ame.provider = 'ctyun')`,
	)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(mockSQLPattern(
		`SELECT "ame"."upstream_attempts"`,
		`AND (ame.provider = 'ctyun')`,
		`ORDER BY COALESCE(ame.start_time, ame.created_at) DESC LIMIT 10`,
	)).WillReturnRows(sqlmock.NewRows([]string{
		"upstream_attempts", "bucket_time", "model", "provider", "request_model", "upstream_id",
		"api_key_masked", "username", "status_code", "is_stream", "error_type", "ttft_ms",
		"latency_ms", "queue_wait_ms", "queue_depth", "error_message", "request_id", "start_time",
		"prompt_tokens", "completion_tokens", "total_tokens", "cached_tokens", "cache_creation_tokens",
		"created_at",
	}).AddRow(nil, base, "deepseek-v3", "ctyun", "", 1, "", "", 200, false, "", 0, 100, nil, nil, "", "", base, 1, 1, 2, 0, 0, base))

	events, total, err := store.List(context.Background(), types.AIGatewayMetricEventQuery{
		StartTime: base.Add(-time.Hour),
		EndTime:   base.Add(time.Hour),
		Provider:  "ctyun",
		Per:       10,
		Page:      1,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, events, 1)
	require.Equal(t, "ctyun", events[0].Provider)
	require.Equal(t, "deepseek-v3", events[0].Model)
}

// sqlFixturesAigatewayMetricEvent shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAigatewayMetricEvent = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"createStatement_6b1c80c":              `CREATE TABLE "aigateway_metrics_events" ("upstream_attempts" jsonb, "bucket_time" TIMESTAMPTZ NOT NULL, "model" VARCHAR NOT NULL DEFAULT '', "provider" VARCHAR NOT NULL DEFAULT '', "request_model" VARCHAR NOT NULL DEFAULT '', "upstream_id" BIGINT NOT NULL DEFAULT 0, "api_key_masked" VARCHAR NOT NULL DEFAULT '', "username" VARCHAR NOT NULL DEFAULT '', "status_code" BIGINT NOT NULL DEFAULT 0, "is_stream" BOOLEAN NOT NULL DEFAULT false, "error_type" VARCHAR NOT NULL DEFAULT '', "ttft_ms" BIGINT NOT NULL DEFAULT 0, "latency_ms" BIGINT NOT NULL DEFAULT 0, "queue_wait_ms" BIGINT, "queue_depth" BIGINT, "error_message" VARCHAR NOT NULL DEFAULT '', "request_id" VARCHAR NOT NULL DEFAULT '', "start_time" TIMESTAMPTZ, "prompt_tokens" BIGINT NOT NULL DEFAULT 0, "completion_tokens" BIGINT NOT NULL DEFAULT 0, "total_tokens" BIGINT NOT NULL DEFAULT 0, "cached_tokens" BIGINT NOT NULL DEFAULT 0, "cache_creation_tokens" BIGINT NOT NULL DEFAULT 0, "created_at" TIMESTAMPTZ NOT NULL DEFAULT current_timestamp)`,
		"createStatement_31b7ad6":              `CREATE TABLE "aigateway_metrics_minute" ("bucket_time" TIMESTAMPTZ NOT NULL, "request_model" VARCHAR NOT NULL DEFAULT '', "model" VARCHAR NOT NULL, "provider" VARCHAR NOT NULL DEFAULT '', "request_total" BIGINT NOT NULL DEFAULT 0, "request_success" BIGINT NOT NULL DEFAULT 0, "request_failed" BIGINT NOT NULL DEFAULT 0, "rate_limited" BIGINT NOT NULL DEFAULT 0, "prompt_tokens" BIGINT NOT NULL DEFAULT 0, "completion_tokens" BIGINT NOT NULL DEFAULT 0, "total_tokens" BIGINT NOT NULL DEFAULT 0, "cached_tokens" BIGINT NOT NULL DEFAULT 0, "cache_creation_tokens" BIGINT NOT NULL DEFAULT 0, "ttft_p50_ms" DOUBLE PRECISION, "ttft_p90_ms" DOUBLE PRECISION, "latency_p50_ms" DOUBLE PRECISION, "latency_p90_ms" DOUBLE PRECISION, "queue_wait_p50_ms" DOUBLE PRECISION, "queue_wait_p90_ms" DOUBLE PRECISION, "queue_depth" BIGINT, "active_requests" BIGINT NOT NULL DEFAULT 0, "created_at" TIMESTAMPTZ NOT NULL DEFAULT current_timestamp, "updated_at" TIMESTAMPTZ NOT NULL DEFAULT current_timestamp, PRIMARY KEY ("bucket_time", "request_model", "model", "provider"))`,
		"selectAigatewayMetricsEvents_5b1c2df": `SELECT count(*) FROM "aigateway_metrics_events" AS "ame" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}')`,
		"selectAigatewayMetricsEvents_28e6de2": `SELECT "ame"."upstream_attempts", "ame"."bucket_time", "ame"."model", "ame"."provider", "ame"."request_model", "ame"."upstream_id", "ame"."api_key_masked", "ame"."username", "ame"."status_code", "ame"."is_stream", "ame"."error_type", "ame"."ttft_ms", "ame"."latency_ms", "ame"."queue_wait_ms", "ame"."queue_depth", "ame"."error_message", "ame"."request_id", "ame"."start_time", "ame"."prompt_tokens", "ame"."completion_tokens", "ame"."total_tokens", "ame"."cached_tokens", "ame"."cache_creation_tokens", "ame"."created_at" FROM "aigateway_metrics_events" AS "ame" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') ORDER BY COALESCE(ame.start_time, ame.created_at) DESC LIMIT 10`,
	},
	Columns: map[string][]string{
		"aigatewayMetricsEventsFields_b1d3b1b": {"upstream_attempts", "bucket_time", "model", "provider", "request_model", "upstream_id", "api_key_masked", "username", "status_code", "is_stream", "error_type", "ttft_ms", "latency_ms", "queue_wait_ms", "queue_depth", "error_message", "request_id", "start_time", "prompt_tokens", "completion_tokens", "total_tokens", "cached_tokens", "cache_creation_tokens", "created_at"},
	},
	Tests: map[string]map[string]string{
		"TestAIGatewayMetricEventStore_List": {
			"default": `[
{"tx":"begin"},
{"sql":"DROP TABLE IF EXISTS \"aigateway_metrics_events\" CASCADE","affected":0},
{"sql":"DROP TABLE IF EXISTS \"aigateway_metrics_minute\" CASCADE","affected":0},
{"affected":0,"sql_ref":"createStatement_6b1c80c"},
{"affected":0,"sql_ref":"createStatement_31b7ad6"},
{"tx":"commit"},
{"sql":"SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with( lower(COALESCE(NULLIF(btrim(''), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = 42), '')), lower(btrim(model))) ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(''))) DESC, id LIMIT 1","columns":["?column?"]},
{"sql":"INSERT INTO \"ai_gateway_upstreams\" (\"reasoning_config\", \"id\", \"llm_config_id\", \"url\", \"weight\", \"enabled\", \"model_name\", \"auth_header\", \"credential_version\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 42, 'http://upstream', 1, TRUE, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"reasoning_config\", \"id\", \"model_name\", \"auth_header\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\"","columns":["id","model_name","auth_header","provider","health_check_enabled","circuit_breaker_enabled","source","source_id","is_full_url","priority","supported_endpoints","tags","metadata","capacity_policy","created_at","updated_at"],"rows":[[1,null,null,null,false,false,"external",0,false,0,null,null,null,null,{"time":"2026-11-05T13:58:20.433461Z"},{"time":"2026-11-05T13:58:20.433461Z"}]]},
{"sql":"INSERT INTO \"aigateway_metrics_events\" (\"upstream_attempts\", \"bucket_time\", \"model\", \"provider\", \"request_model\", \"upstream_id\", \"api_key_masked\", \"username\", \"status_code\", \"is_stream\", \"error_type\", \"ttft_ms\", \"latency_ms\", \"queue_wait_ms\", \"queue_depth\", \"error_message\", \"request_id\", \"start_time\", \"prompt_tokens\", \"completion_tokens\", \"total_tokens\", \"cached_tokens\", \"cache_creation_tokens\", \"created_at\") VALUES (DEFAULT, '{{timestamp}}', 'kimi-k3', 'p1', DEFAULT, 1, 'sk-a***1a2b', 'alice', 200, DEFAULT, DEFAULT, 2440, 8200, 30, DEFAULT, DEFAULT, DEFAULT, '{{timestamp}}', 43551, 280, 43831, 100, DEFAULT, '{{timestamp}}'), (DEFAULT, '{{timestamp}}', 'qwen-72b', 'p2', DEFAULT, 1, 'sk-b***9b1c', 'bob', 500, DEFAULT, 'upstream_error', 200, 1200, DEFAULT, DEFAULT, 'boom', DEFAULT, '{{timestamp}}', 10, 5, 15, DEFAULT, DEFAULT, '{{timestamp}}'), (DEFAULT, '{{timestamp}}', 'kimi-k3', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 200, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"upstream_attempts\", \"request_model\", \"is_stream\", \"error_type\", \"queue_depth\", \"error_message\", \"request_id\", \"cache_creation_tokens\", \"queue_wait_ms\", \"cached_tokens\", \"provider\", \"upstream_id\", \"api_key_masked\", \"username\", \"ttft_ms\", \"latency_ms\", \"prompt_tokens\", \"completion_tokens\", \"total_tokens\"","bindings":[{"kind":"timestamp","value":"2026-09-16 12:00:00+00:00"},{"kind":"timestamp","value":"2026-09-16 12:00:00+00:00"},{"kind":"timestamp","value":"2026-09-16 12:00:00+00:00"},{"kind":"timestamp","value":"2026-09-16 12:02:00+00:00"},{"kind":"timestamp","value":"2026-09-16 12:02:00+00:00"},{"kind":"timestamp","value":"2026-09-16 12:02:00+00:00"},{"kind":"timestamp","value":"2026-09-19 12:00:00+00:00"},{"kind":"timestamp","value":"2026-09-19 12:00:00+00:00"},{"kind":"timestamp","value":"2026-09-19 12:00:00+00:00"}],"columns":["upstream_attempts","request_model","is_stream","error_type","queue_depth","error_message","request_id","cache_creation_tokens","queue_wait_ms","cached_tokens","provider","upstream_id","api_key_masked","username","ttft_ms","latency_ms","prompt_tokens","completion_tokens","total_tokens"],"rows":[
  [null,"",false,"",null,"","",0,30,100,"p1",1,"sk-a***1a2b","alice",2440,8200,43551,280,43831],
  [null,"",false,"upstream_error",null,"boom","",0,null,0,"p2",1,"sk-b***9b1c","bob",200,1200,10,5,15],
  [null,"",false,"",null,"","",0,null,0,"",0,"","",0,0,0,0,0]
]},
{"bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"columns":["count"],"rows":[[2]],"sql_ref":"selectAigatewayMetricsEvents_5b1c2df"},
{"bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"sql_ref":"selectAigatewayMetricsEvents_28e6de2","columns_ref":"aigatewayMetricsEventsFields_b1d3b1b","rows":[
  [null,{"time":"2026-09-16T12:02:00Z"},"qwen-72b","p2","",1,"sk-b***9b1c","bob",500,false,"upstream_error",200,1200,null,null,"boom","",{"time":"2026-09-16T12:02:00Z"},10,5,15,0,0,{"time":"2026-09-16T12:02:00Z"}],
  [null,{"time":"2026-09-16T12:00:00Z"},"kimi-k3","p1","",1,"sk-a***1a2b","alice",200,false,"",2440,8200,30,null,"","",{"time":"2026-09-16T12:00:00Z"},43551,280,43831,100,0,{"time":"2026-09-16T12:00:00Z"}]
]},
{"sql":"SELECT count(*) FROM \"aigateway_metrics_events\" AS \"ame\" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') AND (ame.model = 'kimi-k3')","bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"ame\".\"upstream_attempts\", \"ame\".\"bucket_time\", \"ame\".\"model\", \"ame\".\"provider\", \"ame\".\"request_model\", \"ame\".\"upstream_id\", \"ame\".\"api_key_masked\", \"ame\".\"username\", \"ame\".\"status_code\", \"ame\".\"is_stream\", \"ame\".\"error_type\", \"ame\".\"ttft_ms\", \"ame\".\"latency_ms\", \"ame\".\"queue_wait_ms\", \"ame\".\"queue_depth\", \"ame\".\"error_message\", \"ame\".\"request_id\", \"ame\".\"start_time\", \"ame\".\"prompt_tokens\", \"ame\".\"completion_tokens\", \"ame\".\"total_tokens\", \"ame\".\"cached_tokens\", \"ame\".\"cache_creation_tokens\", \"ame\".\"created_at\" FROM \"aigateway_metrics_events\" AS \"ame\" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') AND (ame.model = 'kimi-k3') ORDER BY COALESCE(ame.start_time, ame.created_at) DESC LIMIT 10","bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"rows":[[null,{"time":"2026-09-16T12:00:00Z"},"kimi-k3","p1","",1,"sk-a***1a2b","alice",200,false,"",2440,8200,30,null,"","",{"time":"2026-09-16T12:00:00Z"},43551,280,43831,100,0,{"time":"2026-09-16T12:00:00Z"}]],"columns_ref":"aigatewayMetricsEventsFields_b1d3b1b"},
{"sql":"SELECT count(*) FROM \"aigateway_metrics_events\" AS \"ame\" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') AND (ame.status_code = 500)","bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"ame\".\"upstream_attempts\", \"ame\".\"bucket_time\", \"ame\".\"model\", \"ame\".\"provider\", \"ame\".\"request_model\", \"ame\".\"upstream_id\", \"ame\".\"api_key_masked\", \"ame\".\"username\", \"ame\".\"status_code\", \"ame\".\"is_stream\", \"ame\".\"error_type\", \"ame\".\"ttft_ms\", \"ame\".\"latency_ms\", \"ame\".\"queue_wait_ms\", \"ame\".\"queue_depth\", \"ame\".\"error_message\", \"ame\".\"request_id\", \"ame\".\"start_time\", \"ame\".\"prompt_tokens\", \"ame\".\"completion_tokens\", \"ame\".\"total_tokens\", \"ame\".\"cached_tokens\", \"ame\".\"cache_creation_tokens\", \"ame\".\"created_at\" FROM \"aigateway_metrics_events\" AS \"ame\" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') AND (ame.status_code = 500) ORDER BY COALESCE(ame.start_time, ame.created_at) DESC LIMIT 10","bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"rows":[[null,{"time":"2026-09-16T12:02:00Z"},"qwen-72b","p2","",1,"sk-b***9b1c","bob",500,false,"upstream_error",200,1200,null,null,"boom","",{"time":"2026-09-16T12:02:00Z"},10,5,15,0,0,{"time":"2026-09-16T12:02:00Z"}]],"columns_ref":"aigatewayMetricsEventsFields_b1d3b1b"},
{"sql":"SELECT count(*) FROM \"aigateway_metrics_events\" AS \"ame\" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') AND (ame.username = 'alice')","bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"ame\".\"upstream_attempts\", \"ame\".\"bucket_time\", \"ame\".\"model\", \"ame\".\"provider\", \"ame\".\"request_model\", \"ame\".\"upstream_id\", \"ame\".\"api_key_masked\", \"ame\".\"username\", \"ame\".\"status_code\", \"ame\".\"is_stream\", \"ame\".\"error_type\", \"ame\".\"ttft_ms\", \"ame\".\"latency_ms\", \"ame\".\"queue_wait_ms\", \"ame\".\"queue_depth\", \"ame\".\"error_message\", \"ame\".\"request_id\", \"ame\".\"start_time\", \"ame\".\"prompt_tokens\", \"ame\".\"completion_tokens\", \"ame\".\"total_tokens\", \"ame\".\"cached_tokens\", \"ame\".\"cache_creation_tokens\", \"ame\".\"created_at\" FROM \"aigateway_metrics_events\" AS \"ame\" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') AND (ame.username = 'alice') ORDER BY COALESCE(ame.start_time, ame.created_at) DESC LIMIT 10","bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"rows":[[null,{"time":"2026-09-16T12:00:00Z"},"kimi-k3","p1","",1,"sk-a***1a2b","alice",200,false,"",2440,8200,30,null,"","",{"time":"2026-09-16T12:00:00Z"},43551,280,43831,100,0,{"time":"2026-09-16T12:00:00Z"}]],"columns_ref":"aigatewayMetricsEventsFields_b1d3b1b"},
{"sql":"SELECT count(*) FROM \"aigateway_metrics_events\" AS \"ame\" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') AND (ame.api_key_masked = 'sk-a***1a2b')","bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"ame\".\"upstream_attempts\", \"ame\".\"bucket_time\", \"ame\".\"model\", \"ame\".\"provider\", \"ame\".\"request_model\", \"ame\".\"upstream_id\", \"ame\".\"api_key_masked\", \"ame\".\"username\", \"ame\".\"status_code\", \"ame\".\"is_stream\", \"ame\".\"error_type\", \"ame\".\"ttft_ms\", \"ame\".\"latency_ms\", \"ame\".\"queue_wait_ms\", \"ame\".\"queue_depth\", \"ame\".\"error_message\", \"ame\".\"request_id\", \"ame\".\"start_time\", \"ame\".\"prompt_tokens\", \"ame\".\"completion_tokens\", \"ame\".\"total_tokens\", \"ame\".\"cached_tokens\", \"ame\".\"cache_creation_tokens\", \"ame\".\"created_at\" FROM \"aigateway_metrics_events\" AS \"ame\" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') AND (ame.api_key_masked = 'sk-a***1a2b') ORDER BY COALESCE(ame.start_time, ame.created_at) DESC LIMIT 10","bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"rows":[[null,{"time":"2026-09-16T12:00:00Z"},"kimi-k3","p1","",1,"sk-a***1a2b","alice",200,false,"",2440,8200,30,null,"","",{"time":"2026-09-16T12:00:00Z"},43551,280,43831,100,0,{"time":"2026-09-16T12:00:00Z"}]],"columns_ref":"aigatewayMetricsEventsFields_b1d3b1b"},
{"sql":"SELECT count(*) FROM \"aigateway_metrics_events\" AS \"ame\" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') AND (ame.request_id = 'no-such-id')","bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"ame\".\"upstream_attempts\", \"ame\".\"bucket_time\", \"ame\".\"model\", \"ame\".\"provider\", \"ame\".\"request_model\", \"ame\".\"upstream_id\", \"ame\".\"api_key_masked\", \"ame\".\"username\", \"ame\".\"status_code\", \"ame\".\"is_stream\", \"ame\".\"error_type\", \"ame\".\"ttft_ms\", \"ame\".\"latency_ms\", \"ame\".\"queue_wait_ms\", \"ame\".\"queue_depth\", \"ame\".\"error_message\", \"ame\".\"request_id\", \"ame\".\"start_time\", \"ame\".\"prompt_tokens\", \"ame\".\"completion_tokens\", \"ame\".\"total_tokens\", \"ame\".\"cached_tokens\", \"ame\".\"cache_creation_tokens\", \"ame\".\"created_at\" FROM \"aigateway_metrics_events\" AS \"ame\" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') AND (ame.request_id = 'no-such-id') ORDER BY COALESCE(ame.start_time, ame.created_at) DESC LIMIT 10","bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"columns_ref":"aigatewayMetricsEventsFields_b1d3b1b"},
{"bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"columns":["count"],"rows":[[2]],"sql_ref":"selectAigatewayMetricsEvents_5b1c2df"},
{"sql":"SELECT \"ame\".\"upstream_attempts\", \"ame\".\"bucket_time\", \"ame\".\"model\", \"ame\".\"provider\", \"ame\".\"request_model\", \"ame\".\"upstream_id\", \"ame\".\"api_key_masked\", \"ame\".\"username\", \"ame\".\"status_code\", \"ame\".\"is_stream\", \"ame\".\"error_type\", \"ame\".\"ttft_ms\", \"ame\".\"latency_ms\", \"ame\".\"queue_wait_ms\", \"ame\".\"queue_depth\", \"ame\".\"error_message\", \"ame\".\"request_id\", \"ame\".\"start_time\", \"ame\".\"prompt_tokens\", \"ame\".\"completion_tokens\", \"ame\".\"total_tokens\", \"ame\".\"cached_tokens\", \"ame\".\"cache_creation_tokens\", \"ame\".\"created_at\" FROM \"aigateway_metrics_events\" AS \"ame\" WHERE (ame.bucket_time >= '{{timestamp}}' AND ame.bucket_time <= '{{timestamp}}') ORDER BY COALESCE(ame.start_time, ame.created_at) DESC LIMIT 1 OFFSET 1","bindings":[{"kind":"timestamp","value":"2026-09-16 11:59:00+00:00"},{"kind":"timestamp","value":"2026-09-16 13:00:00+00:00"}],"rows":[[null,{"time":"2026-09-16T12:00:00Z"},"kimi-k3","p1","",1,"sk-a***1a2b","alice",200,false,"",2440,8200,30,null,"","",{"time":"2026-09-16T12:00:00Z"},43551,280,43831,100,0,{"time":"2026-09-16T12:00:00Z"}]],"columns_ref":"aigatewayMetricsEventsFields_b1d3b1b"}
]`,
		},
		"TestAIGatewayMetricEventStore_List_MinuteAlignedBounds": {
			"default": `[
{"tx":"begin"},
{"sql":"DROP TABLE IF EXISTS \"aigateway_metrics_events\" CASCADE","affected":0},
{"sql":"DROP TABLE IF EXISTS \"aigateway_metrics_minute\" CASCADE","affected":0},
{"affected":0,"sql_ref":"createStatement_6b1c80c"},
{"affected":0,"sql_ref":"createStatement_31b7ad6"},
{"tx":"commit"},
{"sql":"INSERT INTO \"aigateway_metrics_events\" (\"upstream_attempts\", \"bucket_time\", \"model\", \"provider\", \"request_model\", \"upstream_id\", \"api_key_masked\", \"username\", \"status_code\", \"is_stream\", \"error_type\", \"ttft_ms\", \"latency_ms\", \"queue_wait_ms\", \"queue_depth\", \"error_message\", \"request_id\", \"start_time\", \"prompt_tokens\", \"completion_tokens\", \"total_tokens\", \"cached_tokens\", \"cache_creation_tokens\", \"created_at\") VALUES (DEFAULT, '{{timestamp}}', 'kimi-k3', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 200, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"upstream_attempts\", \"provider\", \"request_model\", \"upstream_id\", \"api_key_masked\", \"username\", \"is_stream\", \"error_type\", \"ttft_ms\", \"latency_ms\", \"queue_wait_ms\", \"queue_depth\", \"error_message\", \"request_id\", \"prompt_tokens\", \"completion_tokens\", \"total_tokens\", \"cached_tokens\", \"cache_creation_tokens\"","bindings":[{"kind":"timestamp","value":"2026-09-16 15:04:00+00:00"},{"kind":"timestamp","value":"2026-09-16 15:04:30+00:00"},{"kind":"timestamp","value":"2026-09-16 15:04:00+00:00"}],"columns":["upstream_attempts","provider","request_model","upstream_id","api_key_masked","username","is_stream","error_type","ttft_ms","latency_ms","queue_wait_ms","queue_depth","error_message","request_id","prompt_tokens","completion_tokens","total_tokens","cached_tokens","cache_creation_tokens"],"rows":[[null,"","",0,"","",false,"",0,0,null,null,"","",0,0,0,0,0]]},
{"bindings":[{"kind":"timestamp","value":"2026-09-16 15:04:00+00:00"},{"kind":"timestamp","value":"2026-09-16 15:05:00+00:00"}],"columns":["count"],"rows":[[1]],"sql_ref":"selectAigatewayMetricsEvents_5b1c2df"},
{"bindings":[{"kind":"timestamp","value":"2026-09-16 15:04:00+00:00"},{"kind":"timestamp","value":"2026-09-16 15:05:00+00:00"}],"rows":[[null,{"time":"2026-09-16T15:04:00Z"},"kimi-k3","","",0,"","",200,false,"",0,0,null,null,"","",{"time":"2026-09-16T15:04:30Z"},0,0,0,0,0,{"time":"2026-09-16T15:04:00Z"}]],"sql_ref":"selectAigatewayMetricsEvents_28e6de2","columns_ref":"aigatewayMetricsEventsFields_b1d3b1b"}
]`,
		},
	},
})
