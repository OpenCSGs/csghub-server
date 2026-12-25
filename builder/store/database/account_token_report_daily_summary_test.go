package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAccountTokenReportDailySummaryStore_UpsertAndReport(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenReportDailySummary)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountTokenReportDailySummaryStoreWithDB(db)

	day := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

	seed := []database.AccountStatement{
		// two rows of the same report group for user-a: same ns/token/model/provider,
		// different upstream (storage grain finer than report grain)
		{EventUUID: fixtureUUID(), UserUUID: "user-a", TokenID: 11, ResourceID: "thirdparty://deepseek-r1", Provider: "硅基流动", UpstreamID: 1, Scene: types.SceneModelServerless, Value: -42050, CostAmount: 28500, PromptToken: 30000000, PromptCachedToken: 10000000, CompletionToken: 12000000, CreatedAt: day.Add(1 * time.Hour)},
		{EventUUID: fixtureUUID(), UserUUID: "user-a", TokenID: 11, ResourceID: "thirdparty://deepseek-r1", Provider: "硅基流动", UpstreamID: 2, Scene: types.SceneModelServerless, Value: -10000, CostAmount: 5000, PromptToken: 15200000, PromptCachedToken: 2000000, CompletionToken: 6500000, CreatedAt: day.Add(2 * time.Hour)},
		// another group: different model/provider
		{EventUUID: fixtureUUID(), UserUUID: "user-a", TokenID: 11, ResourceID: "thirdparty://qwen2.5-72b", Provider: "阿里云百炼", UpstreamID: 3, Scene: types.SceneModelServerless, Value: -9800, CostAmount: 7200, PromptToken: 12000000, CompletionToken: 6000000, CreatedAt: day.Add(3 * time.Hour)},
		// multimodal scene row
		{EventUUID: fixtureUUID(), UserUUID: "user-b", TokenID: 12, ResourceID: "thirdparty://qwen-image", Provider: "阿里云百炼", UpstreamID: 4, Scene: types.SceneMultiModalServerless, Value: -150, CostAmount: 100, DataType: "image", Resolution: "1024", Duration: 0, CreatedAt: day.Add(4 * time.Hour)},
		// excluded: non-token scene
		{EventUUID: fixtureUUID(), UserUUID: "user-a", Scene: types.SceneSpace, Value: -7, CreatedAt: day.Add(5 * time.Hour)},
		// excluded: next day
		{EventUUID: fixtureUUID(), UserUUID: "user-a", TokenID: 11, ResourceID: "thirdparty://deepseek-r1", Provider: "硅基流动", Scene: types.SceneModelServerless, Value: -999, CreatedAt: day.AddDate(0, 0, 1)},
	}
	for _, s := range seed {
		_, err := db.Core.NewInsert().Model(&s).Exec(ctx)
		require.Nil(t, err)
	}

	rows, err := store.UpsertSummary(ctx, day)
	require.Nil(t, err)
	require.Equal(t, int64(4), rows) // 2 user-a deepseek upstreams + qwen + multimodal

	// re-run is idempotent (overwrite, not double count)
	rows, err = store.UpsertSummary(ctx, day)
	require.Nil(t, err)
	require.Equal(t, int64(4), rows)

	var summaries []database.AccountTokenReportDailySummary
	err = db.Core.NewSelect().Model((*database.AccountTokenReportDailySummary)(nil)).Scan(ctx, &summaries)
	require.Nil(t, err)
	require.Len(t, summaries, 4)

	// report grain collapses upstream_id: 3 groups
	report, total, err := store.ListReport(ctx, types.TokenReportReq{
		StartTime: "2026-09-01",
		EndTime:   "2026-09-02",
	})
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Len(t, report, 3)

	byKey := map[string]database.TokenReportRow{}
	for _, r := range report {
		byKey[r.NsUUID+"/"+r.ResourceID] = r
	}
	ds := byKey["user-a/thirdparty://deepseek-r1"]
	require.Equal(t, int64(2), ds.CallCount)
	require.InDelta(t, 45200000, ds.PromptToken, 1e-6)
	require.InDelta(t, 12000000, ds.PromptCachedToken, 1e-6)
	require.InDelta(t, 18500000, ds.CompletionToken, 1e-6)
	require.InDelta(t, -52050, ds.RevenueAmount, 1e-6)
	require.InDelta(t, 33500, ds.CostAmount, 1e-6)

	totals, err := store.SumReport(ctx, types.TokenReportReq{
		StartTime: "2026-09-01",
		EndTime:   "2026-09-02",
	})
	require.Nil(t, err)
	require.Equal(t, int64(4), totals.CallCount)
	require.InDelta(t, -52050-9800-150, totals.RevenueAmount, 1e-6)
	require.InDelta(t, 33500+7200+100, totals.CostAmount, 1e-6)

	// filter by provider
	filtered, total, err := store.ListReport(ctx, types.TokenReportReq{
		StartTime: "2026-09-01",
		EndTime:   "2026-09-02",
		Provider:  "阿里云百炼",
	})
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Len(t, filtered, 2)
}

func TestAccountTokenReportDailySummaryStore_ExcludesTokenPlanStatements(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenReportDailySummary)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountTokenReportDailySummaryStoreWithDB(db)

	day := time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC)

	// Three serverless statements for the same report grain on the same day:
	// one never resolved a token plan, two did (one serverless, one multimodal).
	// All three carry real usage and a negative value: the rollup must ignore
	// the rows whose token_plan_period_id is set, regardless of how much of the
	// fee the plan absorbed or charged.
	seed := []database.AccountStatement{
		{
			EventUUID:         fixtureUUID(),
			UserUUID:          "user-tp",
			TokenID:           21,
			ResourceID:        "thirdparty://deepseek-r1",
			Provider:          "硅基流动",
			UpstreamID:        1,
			Scene:             types.SceneModelServerless,
			Value:             -42050,
			CostAmount:        28500,
			PromptToken:       30000000,
			PromptCachedToken: 10000000,
			CompletionToken:   12000000,
			CreatedAt:         day.Add(1 * time.Hour),
			// TokenPlanPeriodID defaults to 0 -> stored as NULL: pure pay-as-you-go.
		},
		{
			EventUUID:         fixtureUUID(),
			UserUUID:          "user-tp",
			TokenID:           21,
			ResourceID:        "thirdparty://deepseek-r1",
			Provider:          "硅基流动",
			UpstreamID:        1,
			Scene:             types.SceneModelServerless,
			Value:             -10000, // partial-coverage overage: still excluded
			CostAmount:        5000,
			PromptToken:       15200000,
			CompletionToken:   6500000,
			CreatedAt:         day.Add(2 * time.Hour),
			TokenPlanPeriodID: 42,
		},
		{
			EventUUID:         fixtureUUID(),
			UserUUID:          "user-tp",
			TokenID:           22,
			ResourceID:        "thirdparty://qwen-image",
			Provider:          "阿里云百炼",
			UpstreamID:        4,
			Scene:             types.SceneMultiModalServerless,
			Value:             0, // fully covered: still excluded
			CostAmount:        100,
			PromptToken:       0,
			CompletionToken:   0,
			CreatedAt:         day.Add(3 * time.Hour),
			TokenPlanPeriodID: 99,
		},
	}
	for _, s := range seed {
		_, err := db.Core.NewInsert().Model(&s).Exec(ctx)
		require.Nil(t, err)
	}

	rows, err := store.UpsertSummary(ctx, day)
	require.Nil(t, err)
	// Only the single pay-as-you-go row lands in the rollup; the two
	// token-plan rows are excluded by the WHERE token_plan_period_id IS NULL
	// clause in tokenReportSummaryUpsertSQL.
	require.Equal(t, int64(1), rows)

	report, total, err := store.ListReport(ctx, types.TokenReportReq{
		StartTime: "2026-09-04",
		EndTime:   "2026-09-05",
	})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Len(t, report, 1)
	require.Equal(t, "user-tp", report[0].NsUUID)
	require.Equal(t, int64(21), report[0].TokenID)
	require.InDelta(t, -42050, report[0].RevenueAmount, 1e-6)
	require.InDelta(t, 30000000, report[0].PromptToken, 1e-6)

	totals, err := store.SumReport(ctx, types.TokenReportReq{
		StartTime: "2026-09-04",
		EndTime:   "2026-09-05",
	})
	require.Nil(t, err)
	require.Equal(t, int64(1), totals.CallCount)
	require.InDelta(t, -42050, totals.RevenueAmount, 1e-6)
	require.InDelta(t, 28500, totals.CostAmount, 1e-6)

	// Re-running the rollup for the same day remains a no-op for counts: the
	// two excluded statements still never land in the rollup, so the upsert
	// keeps overwriting the same single row.
	rows, err = store.UpsertSummary(ctx, day)
	require.Nil(t, err)
	require.Equal(t, int64(1), rows)
}

func TestAccountTokenReportDailySummaryStore_CheckpointTx(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenReportDailySummary)

	ctx := context.TODO()

	store := database.NewAccountTokenReportDailySummaryStoreWithDB(db)
	cpStore := database.NewCronCheckpointStoreWithDB(db)

	day := time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)
	_, err := store.UpsertSummaryAndCheckpoint(ctx, day, "token_report_daily_summary")
	require.Nil(t, err)

	lastDate, err := cpStore.GetLastDate(ctx, "token_report_daily_summary")
	require.Nil(t, err)
	require.Equal(t, day, lastDate)

	// checkpoint advances on re-run
	next := day.AddDate(0, 0, 1)
	_, err = store.UpsertSummaryAndCheckpoint(ctx, next, "token_report_daily_summary")
	require.Nil(t, err)
	lastDate, err = cpStore.GetLastDate(ctx, "token_report_daily_summary")
	require.Nil(t, err)
	require.Equal(t, next, lastDate)
}

func TestAccountTokenReportDailySummaryStore_TimezoneBoundary(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountTokenReportDailySummary)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAccountTokenReportDailySummaryStoreWithDB(db)

	// The activity passes calendar dates in the global timezone (Asia/Shanghai).
	// created_at is timestamptz: a 23:30 +08 row belongs to stat_date D even
	// though it is 15:30 UTC, and a 01:00 +08 row on D+1 must not leak into D.
	tz := time.FixedZone("Asia/Shanghai", 8*3600)
	day := time.Date(2026, 9, 3, 0, 0, 0, 0, tz)

	seed := []database.AccountStatement{
		{EventUUID: fixtureUUID(), UserUUID: "user-a", ResourceID: "thirdparty://m", Provider: "p", Scene: types.SceneModelServerless, Value: -100, CostAmount: 50, PromptToken: 10, CreatedAt: day.Add(23*time.Hour + 30*time.Minute)},    // D 23:30 +08
		{EventUUID: fixtureUUID(), UserUUID: "user-a", ResourceID: "thirdparty://m", Provider: "p", Scene: types.SceneModelServerless, Value: -200, CostAmount: 60, PromptToken: 20, CreatedAt: day.Add(1 * time.Hour)},                    // D 01:00 +08
		{EventUUID: fixtureUUID(), UserUUID: "user-a", ResourceID: "thirdparty://m", Provider: "p", Scene: types.SceneModelServerless, Value: -999, CostAmount: 999, PromptToken: 999, CreatedAt: day.AddDate(0, 0, 1).Add(1 * time.Hour)}, // D+1 01:00 +08
	}
	for _, s := range seed {
		_, err := db.Core.NewInsert().Model(&s).Exec(ctx)
		require.Nil(t, err)
	}

	rows, err := store.UpsertSummary(ctx, day)
	require.Nil(t, err)
	require.Equal(t, int64(1), rows)

	report, total, err := store.ListReport(ctx, types.TokenReportReq{StartTime: "2026-09-03", EndTime: "2026-09-04"})
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, "2026-09-03", report[0].StatDate.Format("2006-01-02"))
	require.Equal(t, int64(2), report[0].CallCount)
	require.InDelta(t, 30, report[0].PromptToken, 1e-6)
	require.InDelta(t, -300, report[0].RevenueAmount, 1e-6)
	require.InDelta(t, 110, report[0].CostAmount, 1e-6)
}

// sqlFixturesAccountTokenReportDailySummary shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountTokenReportDailySummary = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertStatement_12fc993":       `INSERT INTO account_token_report_daily_summaries (stat_date, ns_uuid, token_id, resource_id, provider, upstream_id, scene, data_type, resolution, call_count, prompt_token, prompt_cached_token, completion_token, duration, revenue_amount, cost_amount) SELECT '2026-09-04'::date AS stat_date, user_uuid AS ns_uuid, COALESCE(token_id, 0) AS token_id, COALESCE(resource_id, '') AS resource_id, COALESCE(provider, '') AS provider, COALESCE(upstream_id, 0) AS upstream_id, scene, COALESCE(data_type, '') AS data_type, COALESCE(resolution, '') AS resolution, COUNT(*) AS call_count, COALESCE(SUM(prompt_token), 0) AS prompt_token, COALESCE(SUM(prompt_cached_token), 0) AS prompt_cached_token, COALESCE(SUM(completion_token), 0) AS completion_token, COALESCE(SUM(duration), 0) AS duration, COALESCE(SUM(value), 0) AS revenue_amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM account_statements WHERE created_at >= '2026-09-04 00:00:00+00:00' AND created_at < '2026-09-05 00:00:00+00:00' AND scene IN (15, 16) AND (token_plan_period_id IS NULL OR token_plan_period_id <= 0) GROUP BY user_uuid, COALESCE(token_id, 0), COALESCE(resource_id, ''), COALESCE(provider, ''), COALESCE(upstream_id, 0), scene, COALESCE(data_type, ''), COALESCE(resolution, '') ON CONFLICT (stat_date, ns_uuid, token_id, resource_id, provider, upstream_id, scene, data_type, resolution) DO UPDATE SET call_count = EXCLUDED.call_count, prompt_token = EXCLUDED.prompt_token, prompt_cached_token = EXCLUDED.prompt_cached_token, completion_token = EXCLUDED.completion_token, duration = EXCLUDED.duration, revenue_amount = EXCLUDED.revenue_amount, cost_amount = EXCLUDED.cost_amount, updated_at = current_timestamp;`,
		"insertStatement_e2598ea":       `INSERT INTO account_token_report_daily_summaries (stat_date, ns_uuid, token_id, resource_id, provider, upstream_id, scene, data_type, resolution, call_count, prompt_token, prompt_cached_token, completion_token, duration, revenue_amount, cost_amount) SELECT '2026-09-01'::date AS stat_date, user_uuid AS ns_uuid, COALESCE(token_id, 0) AS token_id, COALESCE(resource_id, '') AS resource_id, COALESCE(provider, '') AS provider, COALESCE(upstream_id, 0) AS upstream_id, scene, COALESCE(data_type, '') AS data_type, COALESCE(resolution, '') AS resolution, COUNT(*) AS call_count, COALESCE(SUM(prompt_token), 0) AS prompt_token, COALESCE(SUM(prompt_cached_token), 0) AS prompt_cached_token, COALESCE(SUM(completion_token), 0) AS completion_token, COALESCE(SUM(duration), 0) AS duration, COALESCE(SUM(value), 0) AS revenue_amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM account_statements WHERE created_at >= '2026-09-01 00:00:00+00:00' AND created_at < '2026-09-02 00:00:00+00:00' AND scene IN (15, 16) AND (token_plan_period_id IS NULL OR token_plan_period_id <= 0) GROUP BY user_uuid, COALESCE(token_id, 0), COALESCE(resource_id, ''), COALESCE(provider, ''), COALESCE(upstream_id, 0), scene, COALESCE(data_type, ''), COALESCE(resolution, '') ON CONFLICT (stat_date, ns_uuid, token_id, resource_id, provider, upstream_id, scene, data_type, resolution) DO UPDATE SET call_count = EXCLUDED.call_count, prompt_token = EXCLUDED.prompt_token, prompt_cached_token = EXCLUDED.prompt_cached_token, completion_token = EXCLUDED.completion_token, duration = EXCLUDED.duration, revenue_amount = EXCLUDED.revenue_amount, cost_amount = EXCLUDED.cost_amount, updated_at = current_timestamp;`,
		"insertCronCheckpoints_abb5bba": `INSERT INTO "cron_checkpoints" AS "cron_checkpoint" ("job_name", "last_date", "created_at", "updated_at") VALUES ('token_report_daily_summary', '{{timestamp}}', DEFAULT, DEFAULT) ON CONFLICT (job_name) DO UPDATE SET last_date = EXCLUDED.last_date, updated_at = current_timestamp RETURNING "created_at", "updated_at"`,
		"selectCronCheckpoints_cb17999": `SELECT "cron_checkpoint"."job_name", "cron_checkpoint"."last_date", "cron_checkpoint"."created_at", "cron_checkpoint"."updated_at" FROM "cron_checkpoints" AS "cron_checkpoint" WHERE (job_name = 'token_report_daily_summary')`,
	},
	Columns: map[string][]string{
		"accountStatementsFields_54319f8":                {"id", "op_uid", "quota", "sub_bill_id", "api_key", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_prompt_sku_id", "cost_completion_sku_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
		"accountStatementsFields_20f2e6a":                {"id", "op_uid", "quota", "sub_bill_id", "api_key", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_prompt_sku_id", "cost_completion_sku_id", "balance_value_prev", "recorded_at_unix"},
		"accountTokenReportDailySummariesFields_ac0afe6": {"stat_date", "ns_uuid", "token_id", "resource_id", "provider", "call_count", "prompt_token", "prompt_cached_token", "completion_token", "revenue_amount", "cost_amount", "total_count"},
		"accountStatementsFields_ad8a9dd":                {"id", "op_uid", "quota", "sub_bill_id", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_prompt_sku_id", "cost_completion_sku_id", "upstream_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
	},
	Tests: map[string]map[string]string{
		"TestAccountTokenReportDailySummaryStore_ExcludesTokenPlanStatements": {
			"default": `[
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'c8edb237-2e9c-54a9-a858-f3cde05ad757', 'user-tp', -42050, 15, DEFAULT, '2026-09-04 01:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, 'thirdparty://deepseek-r1', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 30000000, 10000000, 12000000, 0, DEFAULT, 21, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 28500, DEFAULT, DEFAULT, '硅基流动', 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[47,null,null,null,"",null,null,"","",{"float":0},null,null,null,null,null,null]],"columns_ref":"accountStatementsFields_54319f8"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '474a0e66-b221-569f-a748-1d108a85bf5c', 'user-tp', -10000, 15, DEFAULT, '2026-09-04 02:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, 'thirdparty://deepseek-r1', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 15200000, 0, 6500000, 0, DEFAULT, 21, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 5000, DEFAULT, DEFAULT, '硅基流动', 1, DEFAULT, DEFAULT, 42, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"request_model\", \"balance_value_prev\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[48,null,null,null,"",null,null,"","",{"float":0},null,null,null,null,null]],"columns_ref":"accountStatementsFields_20f2e6a"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '5b318ae1-393d-5718-a418-261510d95c3b', 'user-tp', 0, 16, DEFAULT, '2026-09-04 03:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, 'thirdparty://qwen-image', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, 22, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 100, DEFAULT, DEFAULT, '阿里云百炼', 4, DEFAULT, DEFAULT, 99, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"request_model\", \"balance_value_prev\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[49,null,null,null,"",null,null,"","",{"float":0},null,null,null,null,null]],"columns_ref":"accountStatementsFields_20f2e6a"},
{"affected":1,"sql_ref":"insertStatement_12fc993"},
{"sql":"SELECT \"stat_date\", \"ns_uuid\", \"token_id\", \"resource_id\", \"provider\", \"call_count\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"revenue_amount\", \"cost_amount\", COUNT(*) OVER() AS total_count FROM (SELECT \"account_token_report_daily_summary\".\"stat_date\", \"account_token_report_daily_summary\".\"ns_uuid\", \"account_token_report_daily_summary\".\"token_id\", \"account_token_report_daily_summary\".\"resource_id\", \"account_token_report_daily_summary\".\"provider\", SUM(call_count) AS call_count, SUM(prompt_token) AS prompt_token, SUM(prompt_cached_token) AS prompt_cached_token, SUM(completion_token) AS completion_token, SUM(revenue_amount) AS revenue_amount, SUM(cost_amount) AS cost_amount FROM \"account_token_report_daily_summaries\" AS \"account_token_report_daily_summary\" WHERE (stat_date >= '2026-09-04' AND stat_date < '2026-09-05') GROUP BY \"stat_date\", \"ns_uuid\", \"token_id\", \"resource_id\", \"provider\") AS grouped ORDER BY stat_date DESC, ns_uuid ASC, resource_id ASC","rows":[["2026-09-04","user-tp",21,"thirdparty://deepseek-r1","硅基流动",{"text":"1"},{"float":30000000},{"float":10000000},{"float":12000000},{"float":-42050},{"float":28500},1]],"columns_ref":"accountTokenReportDailySummariesFields_ac0afe6"},
{"sql":"SELECT COALESCE(SUM(call_count), 0) AS call_count, COALESCE(SUM(prompt_token), 0) AS prompt_token, COALESCE(SUM(prompt_cached_token), 0) AS prompt_cached_token, COALESCE(SUM(completion_token), 0) AS completion_token, COALESCE(SUM(revenue_amount), 0) AS revenue_amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_report_daily_summaries\" AS \"account_token_report_daily_summary\" WHERE (stat_date >= '2026-09-04' AND stat_date < '2026-09-05')","columns":["call_count","prompt_token","prompt_cached_token","completion_token","revenue_amount","cost_amount"],"rows":[[{"text":"1"},{"float":30000000},{"float":10000000},{"float":12000000},{"float":-42050},{"float":28500}]]},
{"affected":1,"sql_ref":"insertStatement_12fc993"}
]`,
		},
		"TestAccountTokenReportDailySummaryStore_TimezoneBoundary": {
			"default": `[
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'ff0c5794-69ed-5bac-9c67-de96562c9ea1', 'user-a', -100, 15, DEFAULT, '2026-09-03 15:30:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, 'thirdparty://m', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 10, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 50, DEFAULT, DEFAULT, 'p', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[50,null,null,null,"",0,null,null,"","",{"float":0},null,null,null,0,null,null,null]],"columns_ref":"accountStatementsFields_ad8a9dd"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'c4340ef4-71e2-58c2-b7d4-81b94a5cb6a5', 'user-a', -200, 15, DEFAULT, '2026-09-02 17:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, 'thirdparty://m', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 20, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 60, DEFAULT, DEFAULT, 'p', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[51,null,null,null,"",0,null,null,"","",{"float":0},null,null,null,0,null,null,null]],"columns_ref":"accountStatementsFields_ad8a9dd"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'b2adf621-6cc1-5bd8-96ea-75108ec7e4af', 'user-a', -999, 15, DEFAULT, '2026-09-03 17:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, 'thirdparty://m', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 999, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 999, DEFAULT, DEFAULT, 'p', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[52,null,null,null,"",0,null,null,"","",{"float":0},null,null,null,0,null,null,null]],"columns_ref":"accountStatementsFields_ad8a9dd"},
{"sql":"INSERT INTO account_token_report_daily_summaries (stat_date, ns_uuid, token_id, resource_id, provider, upstream_id, scene, data_type, resolution, call_count, prompt_token, prompt_cached_token, completion_token, duration, revenue_amount, cost_amount) SELECT '2026-09-03'::date AS stat_date, user_uuid AS ns_uuid, COALESCE(token_id, 0) AS token_id, COALESCE(resource_id, '') AS resource_id, COALESCE(provider, '') AS provider, COALESCE(upstream_id, 0) AS upstream_id, scene, COALESCE(data_type, '') AS data_type, COALESCE(resolution, '') AS resolution, COUNT(*) AS call_count, COALESCE(SUM(prompt_token), 0) AS prompt_token, COALESCE(SUM(prompt_cached_token), 0) AS prompt_cached_token, COALESCE(SUM(completion_token), 0) AS completion_token, COALESCE(SUM(duration), 0) AS duration, COALESCE(SUM(value), 0) AS revenue_amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM account_statements WHERE created_at >= '2026-09-02 16:00:00+00:00' AND created_at < '2026-09-03 16:00:00+00:00' AND scene IN (15, 16) AND (token_plan_period_id IS NULL OR token_plan_period_id <= 0) GROUP BY user_uuid, COALESCE(token_id, 0), COALESCE(resource_id, ''), COALESCE(provider, ''), COALESCE(upstream_id, 0), scene, COALESCE(data_type, ''), COALESCE(resolution, '') ON CONFLICT (stat_date, ns_uuid, token_id, resource_id, provider, upstream_id, scene, data_type, resolution) DO UPDATE SET call_count = EXCLUDED.call_count, prompt_token = EXCLUDED.prompt_token, prompt_cached_token = EXCLUDED.prompt_cached_token, completion_token = EXCLUDED.completion_token, duration = EXCLUDED.duration, revenue_amount = EXCLUDED.revenue_amount, cost_amount = EXCLUDED.cost_amount, updated_at = current_timestamp;","affected":1},
{"sql":"SELECT \"stat_date\", \"ns_uuid\", \"token_id\", \"resource_id\", \"provider\", \"call_count\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"revenue_amount\", \"cost_amount\", COUNT(*) OVER() AS total_count FROM (SELECT \"account_token_report_daily_summary\".\"stat_date\", \"account_token_report_daily_summary\".\"ns_uuid\", \"account_token_report_daily_summary\".\"token_id\", \"account_token_report_daily_summary\".\"resource_id\", \"account_token_report_daily_summary\".\"provider\", SUM(call_count) AS call_count, SUM(prompt_token) AS prompt_token, SUM(prompt_cached_token) AS prompt_cached_token, SUM(completion_token) AS completion_token, SUM(revenue_amount) AS revenue_amount, SUM(cost_amount) AS cost_amount FROM \"account_token_report_daily_summaries\" AS \"account_token_report_daily_summary\" WHERE (stat_date >= '2026-09-03' AND stat_date < '2026-09-04') GROUP BY \"stat_date\", \"ns_uuid\", \"token_id\", \"resource_id\", \"provider\") AS grouped ORDER BY stat_date DESC, ns_uuid ASC, resource_id ASC","rows":[["2026-09-03","user-a",0,"thirdparty://m","p",{"text":"2"},{"float":30},{"float":0},{"float":0},{"float":-300},{"float":110},1]],"columns_ref":"accountTokenReportDailySummariesFields_ac0afe6"}
]`,
		},
		"TestAccountTokenReportDailySummaryStore_UpsertAndReport": {
			"default": `[
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '636bebaf-82ee-5083-859c-60c779e581ab', 'user-a', -42050, 15, DEFAULT, '2026-09-01 01:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, 'thirdparty://deepseek-r1', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 30000000, 10000000, 12000000, 0, DEFAULT, 11, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 28500, DEFAULT, DEFAULT, '硅基流动', 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[41,null,null,null,"",null,null,"","",{"float":0},null,null,null,null,null,null]],"columns_ref":"accountStatementsFields_54319f8"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'abd66327-700a-5e84-b41f-f0d57c34009d', 'user-a', -10000, 15, DEFAULT, '2026-09-01 02:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, 'thirdparty://deepseek-r1', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 15200000, 2000000, 6500000, 0, DEFAULT, 11, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 5000, DEFAULT, DEFAULT, '硅基流动', 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[42,null,null,null,"",null,null,"","",{"float":0},null,null,null,null,null,null]],"columns_ref":"accountStatementsFields_54319f8"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'c9bf1553-5bc1-51c4-a1fc-404bd862e045', 'user-a', -9800, 15, DEFAULT, '2026-09-01 03:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, 'thirdparty://qwen2.5-72b', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 12000000, 0, 6000000, 0, DEFAULT, 11, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 7200, DEFAULT, DEFAULT, '阿里云百炼', 3, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[43,null,null,null,"",null,null,"","",{"float":0},null,null,null,null,null,null]],"columns_ref":"accountStatementsFields_54319f8"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '002ede1f-0cb4-5453-bf20-625ab3b93606', 'user-b', -150, 16, DEFAULT, '2026-09-01 04:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, 'thirdparty://qwen-image', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, 12, DEFAULT, DEFAULT, 'image', '1024', DEFAULT, DEFAULT, 100, DEFAULT, DEFAULT, '阿里云百炼', 4, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"purpose\", \"purpose_desc\", \"duration\", \"voucher_no\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","columns":["id","op_uid","quota","sub_bill_id","api_key","purpose","purpose_desc","duration","voucher_no","cost_prompt_sku_id","cost_completion_sku_id","balance_value_prev","token_plan_period_id","recorded_at_unix"],"rows":[[44,null,null,null,"",null,null,{"float":0},null,null,null,null,null,null]]},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'e13db315-5da9-5511-98ce-1b72d461a7f9', 'user-a', -7, 11, DEFAULT, '2026-09-01 05:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, '', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","columns":["id","op_uid","quota","sub_bill_id","api_key","token_id","purpose","purpose_desc","data_type","resolution","duration","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","balance_value_prev","token_plan_period_id","recorded_at_unix"],"rows":[[45,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]]},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'f60f4ef6-ae8d-53a2-8561-2cc7df5f8059', 'user-a', -999, 15, DEFAULT, '2026-09-02 00:00:00+00:00', '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, 'thirdparty://deepseek-r1', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, 11, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '硅基流动', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","columns":["id","op_uid","quota","sub_bill_id","api_key","purpose","purpose_desc","data_type","resolution","duration","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","upstream_id","balance_value_prev","token_plan_period_id","recorded_at_unix"],"rows":[[46,null,null,null,"",null,null,"","",{"float":0},null,{"float":0},null,null,0,null,null,null]]},
{"affected":4,"sql_ref":"insertStatement_e2598ea"},
{"affected":4,"sql_ref":"insertStatement_e2598ea"},
{"sql":"SELECT \"account_token_report_daily_summary\".\"id\", \"account_token_report_daily_summary\".\"stat_date\", \"account_token_report_daily_summary\".\"ns_uuid\", \"account_token_report_daily_summary\".\"token_id\", \"account_token_report_daily_summary\".\"resource_id\", \"account_token_report_daily_summary\".\"provider\", \"account_token_report_daily_summary\".\"upstream_id\", \"account_token_report_daily_summary\".\"scene\", \"account_token_report_daily_summary\".\"call_count\", \"account_token_report_daily_summary\".\"prompt_token\", \"account_token_report_daily_summary\".\"prompt_cached_token\", \"account_token_report_daily_summary\".\"completion_token\", \"account_token_report_daily_summary\".\"duration\", \"account_token_report_daily_summary\".\"data_type\", \"account_token_report_daily_summary\".\"resolution\", \"account_token_report_daily_summary\".\"revenue_amount\", \"account_token_report_daily_summary\".\"cost_amount\", \"account_token_report_daily_summary\".\"created_at\", \"account_token_report_daily_summary\".\"updated_at\" FROM \"account_token_report_daily_summaries\" AS \"account_token_report_daily_summary\"","columns":["id","stat_date","ns_uuid","token_id","resource_id","provider","upstream_id","scene","call_count","prompt_token","prompt_cached_token","completion_token","duration","data_type","resolution","revenue_amount","cost_amount","created_at","updated_at"],"rows":[
  [1,"2026-09-01","user-a",11,"thirdparty://deepseek-r1","硅基流动",1,15,1,{"float":30000000},{"float":10000000},{"float":12000000},{"float":0},"","",{"float":-42050},{"float":28500},{"time":"2026-11-04T17:18:38.41033Z"},{"time":"2026-11-04T17:18:38.41033Z"}],
  [2,"2026-09-01","user-a",11,"thirdparty://deepseek-r1","硅基流动",2,15,1,{"float":15200000},{"float":2000000},{"float":6500000},{"float":0},"","",{"float":-10000},{"float":5000},{"time":"2026-11-04T17:18:38.41033Z"},{"time":"2026-11-04T17:18:38.41033Z"}],
  [3,"2026-09-01","user-a",11,"thirdparty://qwen2.5-72b","阿里云百炼",3,15,1,{"float":12000000},{"float":0},{"float":6000000},{"float":0},"","",{"float":-9800},{"float":7200},{"time":"2026-11-04T17:18:38.41033Z"},{"time":"2026-11-04T17:18:38.41033Z"}],
  [4,"2026-09-01","user-b",12,"thirdparty://qwen-image","阿里云百炼",4,16,1,{"float":0},{"float":0},{"float":0},{"float":0},"image","1024",{"float":-150},{"float":100},{"time":"2026-11-04T17:18:38.41033Z"},{"time":"2026-11-04T17:18:38.41033Z"}]
]},
{"sql":"SELECT \"stat_date\", \"ns_uuid\", \"token_id\", \"resource_id\", \"provider\", \"call_count\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"revenue_amount\", \"cost_amount\", COUNT(*) OVER() AS total_count FROM (SELECT \"account_token_report_daily_summary\".\"stat_date\", \"account_token_report_daily_summary\".\"ns_uuid\", \"account_token_report_daily_summary\".\"token_id\", \"account_token_report_daily_summary\".\"resource_id\", \"account_token_report_daily_summary\".\"provider\", SUM(call_count) AS call_count, SUM(prompt_token) AS prompt_token, SUM(prompt_cached_token) AS prompt_cached_token, SUM(completion_token) AS completion_token, SUM(revenue_amount) AS revenue_amount, SUM(cost_amount) AS cost_amount FROM \"account_token_report_daily_summaries\" AS \"account_token_report_daily_summary\" WHERE (stat_date >= '2026-09-01' AND stat_date < '2026-09-02') GROUP BY \"stat_date\", \"ns_uuid\", \"token_id\", \"resource_id\", \"provider\") AS grouped ORDER BY stat_date DESC, ns_uuid ASC, resource_id ASC","columns_ref":"accountTokenReportDailySummariesFields_ac0afe6","rows":[
  ["2026-09-01","user-a",11,"thirdparty://deepseek-r1","硅基流动",{"text":"2"},{"float":45200000},{"float":12000000},{"float":18500000},{"float":-52050},{"float":33500},3],
  ["2026-09-01","user-a",11,"thirdparty://qwen2.5-72b","阿里云百炼",{"text":"1"},{"float":12000000},{"float":0},{"float":6000000},{"float":-9800},{"float":7200},3],
  ["2026-09-01","user-b",12,"thirdparty://qwen-image","阿里云百炼",{"text":"1"},{"float":0},{"float":0},{"float":0},{"float":-150},{"float":100},3]
]},
{"sql":"SELECT COALESCE(SUM(call_count), 0) AS call_count, COALESCE(SUM(prompt_token), 0) AS prompt_token, COALESCE(SUM(prompt_cached_token), 0) AS prompt_cached_token, COALESCE(SUM(completion_token), 0) AS completion_token, COALESCE(SUM(revenue_amount), 0) AS revenue_amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM \"account_token_report_daily_summaries\" AS \"account_token_report_daily_summary\" WHERE (stat_date >= '2026-09-01' AND stat_date < '2026-09-02')","columns":["call_count","prompt_token","prompt_cached_token","completion_token","revenue_amount","cost_amount"],"rows":[[{"text":"4"},{"float":57200000},{"float":12000000},{"float":24500000},{"float":-62000},{"float":40800}]]},
{"sql":"SELECT \"stat_date\", \"ns_uuid\", \"token_id\", \"resource_id\", \"provider\", \"call_count\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"revenue_amount\", \"cost_amount\", COUNT(*) OVER() AS total_count FROM (SELECT \"account_token_report_daily_summary\".\"stat_date\", \"account_token_report_daily_summary\".\"ns_uuid\", \"account_token_report_daily_summary\".\"token_id\", \"account_token_report_daily_summary\".\"resource_id\", \"account_token_report_daily_summary\".\"provider\", SUM(call_count) AS call_count, SUM(prompt_token) AS prompt_token, SUM(prompt_cached_token) AS prompt_cached_token, SUM(completion_token) AS completion_token, SUM(revenue_amount) AS revenue_amount, SUM(cost_amount) AS cost_amount FROM \"account_token_report_daily_summaries\" AS \"account_token_report_daily_summary\" WHERE (provider = '阿里云百炼') AND (stat_date >= '2026-09-01' AND stat_date < '2026-09-02') GROUP BY \"stat_date\", \"ns_uuid\", \"token_id\", \"resource_id\", \"provider\") AS grouped ORDER BY stat_date DESC, ns_uuid ASC, resource_id ASC","columns_ref":"accountTokenReportDailySummariesFields_ac0afe6","rows":[
  ["2026-09-01","user-a",11,"thirdparty://qwen2.5-72b","阿里云百炼",{"text":"1"},{"float":12000000},{"float":0},{"float":6000000},{"float":-9800},{"float":7200},2],
  ["2026-09-01","user-b",12,"thirdparty://qwen-image","阿里云百炼",{"text":"1"},{"float":0},{"float":0},{"float":0},{"float":-150},{"float":100},2]
]}
]`,
		},
		"TestAccountTokenReportDailySummaryStore_CheckpointTx": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO account_token_report_daily_summaries (stat_date, ns_uuid, token_id, resource_id, provider, upstream_id, scene, data_type, resolution, call_count, prompt_token, prompt_cached_token, completion_token, duration, revenue_amount, cost_amount) SELECT '2026-09-02'::date AS stat_date, user_uuid AS ns_uuid, COALESCE(token_id, 0) AS token_id, COALESCE(resource_id, '') AS resource_id, COALESCE(provider, '') AS provider, COALESCE(upstream_id, 0) AS upstream_id, scene, COALESCE(data_type, '') AS data_type, COALESCE(resolution, '') AS resolution, COUNT(*) AS call_count, COALESCE(SUM(prompt_token), 0) AS prompt_token, COALESCE(SUM(prompt_cached_token), 0) AS prompt_cached_token, COALESCE(SUM(completion_token), 0) AS completion_token, COALESCE(SUM(duration), 0) AS duration, COALESCE(SUM(value), 0) AS revenue_amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM account_statements WHERE created_at >= '{{timestamp}}' AND created_at < '{{timestamp}}' AND scene IN (15, 16) AND (token_plan_period_id IS NULL OR token_plan_period_id <= 0) GROUP BY user_uuid, COALESCE(token_id, 0), COALESCE(resource_id, ''), COALESCE(provider, ''), COALESCE(upstream_id, 0), scene, COALESCE(data_type, ''), COALESCE(resolution, '') ON CONFLICT (stat_date, ns_uuid, token_id, resource_id, provider, upstream_id, scene, data_type, resolution) DO UPDATE SET call_count = EXCLUDED.call_count, prompt_token = EXCLUDED.prompt_token, prompt_cached_token = EXCLUDED.prompt_cached_token, completion_token = EXCLUDED.completion_token, duration = EXCLUDED.duration, revenue_amount = EXCLUDED.revenue_amount, cost_amount = EXCLUDED.cost_amount, updated_at = current_timestamp;","affected":0},
{"columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:11.866552Z"},{"time":"2026-11-04T17:38:11.866552Z"}]],"sql_ref":"insertCronCheckpoints_abb5bba"},
{"tx":"commit"},
{"columns":["job_name","last_date","created_at","updated_at"],"rows":[["token_report_daily_summary","2026-09-02",{"time":"2026-11-04T17:38:11.866552Z"},{"time":"2026-11-04T17:38:11.866552Z"}]],"sql_ref":"selectCronCheckpoints_cb17999"},
{"tx":"begin"},
{"sql":"INSERT INTO account_token_report_daily_summaries (stat_date, ns_uuid, token_id, resource_id, provider, upstream_id, scene, data_type, resolution, call_count, prompt_token, prompt_cached_token, completion_token, duration, revenue_amount, cost_amount) SELECT '2026-09-03'::date AS stat_date, user_uuid AS ns_uuid, COALESCE(token_id, 0) AS token_id, COALESCE(resource_id, '') AS resource_id, COALESCE(provider, '') AS provider, COALESCE(upstream_id, 0) AS upstream_id, scene, COALESCE(data_type, '') AS data_type, COALESCE(resolution, '') AS resolution, COUNT(*) AS call_count, COALESCE(SUM(prompt_token), 0) AS prompt_token, COALESCE(SUM(prompt_cached_token), 0) AS prompt_cached_token, COALESCE(SUM(completion_token), 0) AS completion_token, COALESCE(SUM(duration), 0) AS duration, COALESCE(SUM(value), 0) AS revenue_amount, COALESCE(SUM(cost_amount), 0) AS cost_amount FROM account_statements WHERE created_at >= '{{timestamp}}' AND created_at < '{{timestamp}}' AND scene IN (15, 16) AND (token_plan_period_id IS NULL OR token_plan_period_id <= 0) GROUP BY user_uuid, COALESCE(token_id, 0), COALESCE(resource_id, ''), COALESCE(provider, ''), COALESCE(upstream_id, 0), scene, COALESCE(data_type, ''), COALESCE(resolution, '') ON CONFLICT (stat_date, ns_uuid, token_id, resource_id, provider, upstream_id, scene, data_type, resolution) DO UPDATE SET call_count = EXCLUDED.call_count, prompt_token = EXCLUDED.prompt_token, prompt_cached_token = EXCLUDED.prompt_cached_token, completion_token = EXCLUDED.completion_token, duration = EXCLUDED.duration, revenue_amount = EXCLUDED.revenue_amount, cost_amount = EXCLUDED.cost_amount, updated_at = current_timestamp;","affected":0},
{"columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:11.866552Z"},{"time":"2026-11-04T17:38:11.866552Z"}]],"sql_ref":"insertCronCheckpoints_abb5bba"},
{"tx":"commit"},
{"columns":["job_name","last_date","created_at","updated_at"],"rows":[["token_report_daily_summary","2026-09-03",{"time":"2026-11-04T17:38:11.866552Z"},{"time":"2026-11-04T17:38:11.866552Z"}]],"sql_ref":"selectCronCheckpoints_cb17999"}
]`,
		},
	},
})
