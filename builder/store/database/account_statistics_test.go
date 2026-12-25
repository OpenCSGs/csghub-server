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

// TestAccountStatisticsStore_SummaryByUserIDAndDate owns setup and SQL expectations for each selected scenario.
func TestAccountStatisticsStore_SummaryByUserIDAndDate(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountStatistics.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountStatistics)
		ctx := context.TODO()

		dt := time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)

		stats := []database.AccountStatistics{
			{
				UserUUID: "user1", Scene: types.SceneModelInference, CustomerID: "c1",
				EventDate: dt, Consumption: 10, PromptToken: 100, PromptCachedToken: 20,
				CompletionToken: 50, ReasoningToken: 10, Count: 5, Duration: 30,
			},
			{
				UserUUID: "user1", Scene: types.SceneModelInference, CustomerID: "c2",
				EventDate: dt.Add(1 * 24 * time.Hour), Consumption: 20, PromptToken: 200,
				PromptCachedToken: 40, CompletionToken: 100, ReasoningToken: 20, Count: 10, Duration: 60,
			},
			{
				UserUUID: "user1", Scene: types.SceneSpace, CustomerID: "c3",
				EventDate: dt, Consumption: 5, PromptToken: 0, PromptCachedToken: 0,
				CompletionToken: 0, ReasoningToken: 0, Count: 2, Duration: 15,
			},
			{
				UserUUID: "user2", Scene: types.SceneModelInference, CustomerID: "c4",
				EventDate: dt, Consumption: 99, PromptToken: 999, PromptCachedToken: 999,
				CompletionToken: 999, ReasoningToken: 99, Count: 999, Duration: 999,
			},
		}

		_, err := db.Operator.Core.NewInsert().Model(&stats).Exec(ctx)
		require.Nil(t, err)

		store := database.NewAccountStatisticsStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "summary grouped by scene without scene filter", Run: func() {
			res, err := store.SummaryByUserIDAndDate(ctx, types.AcctBillsReq{
				TargetUUID: "user1",
				StartDate:  dt.Add(-1 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(3 * 24 * time.Hour).Format(time.RFC3339),
			})
			require.Nil(t, err)
			require.Equal(t, 2, len(res.Data))

			sceneMap := map[types.SceneType]database.SceneSummary{}
			for _, s := range res.Data {
				sceneMap[s.Scene] = s
			}

			inferenceSummary := sceneMap[types.SceneModelInference]
			require.Equal(t, float64(30), inferenceSummary.TotalConsumption)
			require.Equal(t, float64(300), inferenceSummary.TotalPromptToken)
			require.Equal(t, float64(60), inferenceSummary.TotalPromptCachedToken)
			require.Equal(t, float64(150), inferenceSummary.TotalCompletionToken)
			require.Equal(t, float64(30), inferenceSummary.TotalReasoningToken)
			require.Equal(t, float64(15), inferenceSummary.TotalCount)
			require.Equal(t, float64(90), inferenceSummary.TotalDuration)

			spaceSummary := sceneMap[types.SceneSpace]
			require.Equal(t, float64(5), spaceSummary.TotalConsumption)
			require.Equal(t, float64(0), spaceSummary.TotalPromptToken)
			require.Equal(t, float64(2), spaceSummary.TotalCount)
			require.Equal(t, float64(15), spaceSummary.TotalDuration)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "summary with scene filter", Run: func() {
			res, err := store.SummaryByUserIDAndDate(ctx, types.AcctBillsReq{
				TargetUUID: "user1",
				Scene:      types.SceneModelInference,
				StartDate:  dt.Add(-1 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(3 * 24 * time.Hour).Format(time.RFC3339),
			})
			require.Nil(t, err)
			require.Equal(t, 1, len(res.Data))

			require.Equal(t, types.SceneModelInference, res.Data[0].Scene)
			require.Equal(t, float64(30), res.Data[0].TotalConsumption)
			require.Equal(t, float64(300), res.Data[0].TotalPromptToken)
			require.Equal(t, float64(60), res.Data[0].TotalPromptCachedToken)
			require.Equal(t, float64(150), res.Data[0].TotalCompletionToken)
			require.Equal(t, float64(30), res.Data[0].TotalReasoningToken)
			require.Equal(t, float64(15), res.Data[0].TotalCount)
			require.Equal(t, float64(90), res.Data[0].TotalDuration)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "summary with date range excluding records", Run: func() {
			res, err := store.SummaryByUserIDAndDate(ctx, types.AcctBillsReq{
				TargetUUID: "user1",
				Scene:      types.SceneModelInference,
				StartDate:  dt.Add(-3 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(-1 * 24 * time.Hour).Format(time.RFC3339),
			})
			require.Nil(t, err)
			require.Equal(t, 0, len(res.Data))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "summary for different user", Run: func() {
			res, err := store.SummaryByUserIDAndDate(ctx, types.AcctBillsReq{
				TargetUUID: "user2",
				StartDate:  dt.Add(-1 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(3 * 24 * time.Hour).Format(time.RFC3339),
			})
			require.Nil(t, err)
			require.Equal(t, 1, len(res.Data))
			require.Equal(t, types.SceneModelInference, res.Data[0].Scene)
			require.Equal(t, float64(99), res.Data[0].TotalConsumption)
		}})
		return fixtureCases
	})
}

// TestAccountStatisticsStore_ListByUserIDAndDate owns setup and SQL expectations for each selected scenario.
func TestAccountStatisticsStore_ListByUserIDAndDate(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountStatistics.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountStatistics)
		ctx := context.TODO()

		dt := time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)

		stats := []database.AccountStatistics{
			{
				UserUUID: "foo", Scene: types.SceneModelInference, CustomerID: "c1",
				EventDate: dt, Consumption: 10, PromptToken: 100, CompletionToken: 50, ReasoningToken: 10,
			},
			{
				UserUUID: "foo", Scene: types.SceneModelInference, CustomerID: "c2",
				EventDate: dt.Add(1 * 24 * time.Hour), Consumption: 20, PromptToken: 200, CompletionToken: 100, ReasoningToken: 20,
			},
			{
				UserUUID: "foo", Scene: types.SceneSpace, CustomerID: "c3",
				EventDate: dt, Consumption: 5,
			},
		}

		_, err := db.Operator.Core.NewInsert().Model(&stats).Exec(ctx)
		require.Nil(t, err)

		store := database.NewAccountStatisticsStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list statistics for user and scene", Run: func() {
			res, err := store.ListByUserIDAndDate(ctx, types.AcctBillsReq{
				TargetUUID: "foo",
				Scene:      types.SceneModelInference,
				StartDate:  dt.Add(-1 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(3 * 24 * time.Hour).Format(time.RFC3339),
				Per:        20,
				Page:       1,
			})
			require.Nil(t, err)
			require.Equal(t, 2, len(res.Data))
			require.Equal(t, 2, res.Total)
			require.Equal(t, float64(30), res.TotalConsumption)
			require.Equal(t, float64(300), res.TotalPromptToken)
			require.Equal(t, float64(150), res.TotalCompletionToken)
			require.Equal(t, float64(30), res.TotalReasoningToken)
			require.Equal(t, float64(10), res.Data[0].ReasoningToken)
			require.Equal(t, float64(20), res.Data[1].ReasoningToken)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list statistics with wrong scene returns empty", Run: func() {
			res, err := store.ListByUserIDAndDate(ctx, types.AcctBillsReq{
				TargetUUID: "foo",
				Scene:      types.SceneEvaluation,
				StartDate:  dt.Add(-1 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(3 * 24 * time.Hour).Format(time.RFC3339),
				Per:        20,
				Page:       1,
			})
			require.Nil(t, err)
			require.Equal(t, 0, len(res.Data))
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "pagination totals are independent of page", Run: func() {
			baseReq := types.AcctBillsReq{
				TargetUUID: "foo",
				Scene:      types.SceneModelInference,
				StartDate:  dt.Add(-1 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(3 * 24 * time.Hour).Format(time.RFC3339),
				Per:        1,
			}
			page1Req, page2Req := baseReq, baseReq
			page1Req.Page, page2Req.Page = 1, 2

			page1, err := store.ListByUserIDAndDate(ctx, page1Req)
			require.Nil(t, err)
			page2, err := store.ListByUserIDAndDate(ctx, page2Req)
			require.Nil(t, err)

			// Per=1 over 2 grouped rows: each page returns a different instance.
			require.Equal(t, 1, len(page1.Data))
			require.Equal(t, 1, len(page2.Data))
			require.NotEqual(t, page1.Data[0].InstanceName, page2.Data[0].InstanceName)

			// Regression guard: totals must be identical across pages. If a
			// LIMIT/OFFSET leaked into the grouped_items CTE, the aggregates
			// would shrink to the current page (10 vs 20 instead of 30).
			require.Equal(t, page1.Total, page2.Total)
			require.Equal(t, page1.TotalConsumption, page2.TotalConsumption)
			require.Equal(t, page1.TotalPromptToken, page2.TotalPromptToken)
			require.Equal(t, page1.TotalPromptCachedToken, page2.TotalPromptCachedToken)
			require.Equal(t, page1.TotalCompletionToken, page2.TotalCompletionToken)
			require.Equal(t, page1.TotalReasoningToken, page2.TotalReasoningToken)
			require.Equal(t, page1.TotalCount, page2.TotalCount)
			require.Equal(t, page1.TotalDuration, page2.TotalDuration)

			// And they equal the full-result aggregates (2 inference groups: 10 + 20).
			require.Equal(t, 2, page1.Total)
			require.Equal(t, float64(30), page1.TotalConsumption)
			require.Equal(t, float64(300), page1.TotalPromptToken)
			require.Equal(t, float64(150), page1.TotalCompletionToken)
			require.Equal(t, float64(30), page1.TotalReasoningToken)
		}})
		return fixtureCases
	})
}

// TestAccountStatisticsStore_ListStatisticsDetailByUserID owns setup and SQL expectations for each selected scenario.
func TestAccountStatisticsStore_ListStatisticsDetailByUserID(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountStatistics.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountStatistics)
		ctx := context.TODO()

		dt := time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)

		stats := []database.AccountStatistics{
			{
				UserUUID: "foo", Scene: types.SceneModelInference, CustomerID: "c1",
				EventDate: dt, Consumption: 10, PromptToken: 100, CompletionToken: 50,
			},
			{
				UserUUID: "foo", Scene: types.SceneModelInference, CustomerID: "c2",
				EventDate: dt.Add(1 * 24 * time.Hour), Consumption: 20, PromptToken: 200, CompletionToken: 100,
			},
		}

		_, err := db.Operator.Core.NewInsert().Model(&stats).Exec(ctx)
		require.Nil(t, err)

		store := database.NewAccountStatisticsStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list detail for user and scene", Run: func() {
			res, err := store.ListStatisticsDetailByUserID(ctx, types.AcctBillsDetailReq{
				TargetUUID: "foo",
				Scene:      int(types.SceneModelInference),
				StartDate:  dt.Add(-1 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(3 * 24 * time.Hour).Format(time.RFC3339),
				Per:        20,
				Page:       1,
			})
			require.Nil(t, err)
			require.Equal(t, 2, len(res.Data))
			require.Equal(t, 2, res.Total)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list detail with instance name filter", Run: func() {
			res, err := store.ListStatisticsDetailByUserID(ctx, types.AcctBillsDetailReq{
				TargetUUID:   "foo",
				Scene:        int(types.SceneModelInference),
				StartDate:    dt.Add(-1 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:      dt.Add(3 * 24 * time.Hour).Format(time.RFC3339),
				InstanceName: "c1",
				Per:          20,
				Page:         1,
			})
			require.Nil(t, err)
			require.Equal(t, 1, len(res.Data))
			require.Equal(t, 1, res.Total)
			require.Equal(t, "c1", res.Data[0].CustomerID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "list detail with pagination", Run: func() {
			res, err := store.ListStatisticsDetailByUserID(ctx, types.AcctBillsDetailReq{
				TargetUUID: "foo",
				Scene:      int(types.SceneModelInference),
				StartDate:  dt.Add(-1 * 24 * time.Hour).Format(time.RFC3339),
				EndDate:    dt.Add(3 * 24 * time.Hour).Format(time.RFC3339),
				Per:        1,
				Page:       1,
			})
			require.Nil(t, err)
			require.Equal(t, 1, len(res.Data))
			require.Equal(t, 2, res.Total)
		}})
		return fixtureCases
	})
}

// sqlFixturesAccountStatistics shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountStatistics = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"withAccountStatistics_c911848":   `WITH _count_wrapper AS (SELECT customer_id as instance_name, data_type, resolution, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(duration) as duration, sum(count) as count, d.created_at as created_at FROM "account_statistics" LEFT JOIN deploys d ON customer_id = d.svc_name WHERE (account_statistics.event_date >= '2024-06-14T00:00:00Z' and account_statistics.event_date <= '2024-06-18T00:00:00Z') AND (account_statistics.user_uuid = 'foo') AND (account_statistics.scene = 10) GROUP BY "customer_id", "data_type", "resolution", "d"."created_at") SELECT count(*) FROM _count_wrapper`,
		"withAccountStatistics_f97d792":   `WITH "grouped_items" AS (SELECT customer_id as instance_name, data_type, resolution, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(duration) as duration, sum(count) as count, d.created_at as created_at FROM "account_statistics" LEFT JOIN deploys d ON customer_id = d.svc_name WHERE (account_statistics.event_date >= '2024-06-14T00:00:00Z' and account_statistics.event_date <= '2024-06-18T00:00:00Z') AND (account_statistics.user_uuid = 'foo') AND (account_statistics.scene = 10) GROUP BY "customer_id", "data_type", "resolution", "d"."created_at") SELECT SUM(consumption) as total_consumption, SUM(prompt_token) as total_prompt_token, SUM(prompt_cached_token) as total_prompt_cached_token, SUM(completion_token) as total_completion_token, SUM(reasoning_token) as total_reasoning_token, SUM(duration) as total_duration, SUM(count) as total_count FROM grouped_items`,
		"selectAccountStatistics_69bafe2": `SELECT count(*) FROM "account_statistics" WHERE (event_date >= '2024-06-14T00:00:00Z' and event_date <= '2024-06-18T00:00:00Z' and user_uuid = 'foo' and scene = 10)`,
	},
	Columns: map[string][]string{
		"accountStatisticsFields_0bbb2a0": {"total_consumption", "total_prompt_token", "total_prompt_cached_token", "total_completion_token", "total_reasoning_token", "total_duration", "total_count"},
		"accountStatisticsFields_b13088c": {"instance_name", "data_type", "resolution", "consumption", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "duration", "count", "created_at"},
		"accountStatisticsFields_a14f29f": {"id", "event_date", "user_uuid", "scene", "customer_id", "consumption", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "count", "token_id", "data_type", "resolution", "duration", "created_at", "updated_at"},
		"accountStatisticsFields_c22b88e": {"scene", "total_consumption", "total_prompt_token", "total_prompt_cached_token", "total_completion_token", "total_reasoning_token", "total_count", "total_duration"},
	},
	Tests: map[string]map[string]string{
		"TestAccountStatisticsStore_ListByUserIDAndDate/list_statistics_for_user_and_scene": {
			"default": `[
{"sql":"INSERT INTO \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'foo', 10, 'c1', 10, 100, 0, 50, 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-06-16 00:00:00+00:00', 'foo', 10, 'c2', 20, 200, 0, 100, 20, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-06-15 00:00:00+00:00', 'foo', 11, 'c3', 5, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","columns":["id","count","token_id","data_type","resolution","duration","created_at","updated_at"],"rows":[[5,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.932928Z"},{"time":"2026-11-04T17:18:37.932928Z"}],[6,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.932928Z"},{"time":"2026-11-04T17:18:37.932928Z"}],[7,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.932928Z"},{"time":"2026-11-04T17:18:37.932928Z"}]]},
{"columns":["count"],"rows":[[2]],"sql_ref":"withAccountStatistics_c911848"},
{"rows":[[{"float":30},{"float":300},{"float":0},{"float":150},{"float":30},{"float":0},{"float":0}]],"sql_ref":"withAccountStatistics_f97d792","columns_ref":"accountStatisticsFields_0bbb2a0"},
{"sql":"SELECT customer_id as instance_name, data_type, resolution, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(duration) as duration, sum(count) as count, d.created_at as created_at FROM \"account_statistics\" LEFT JOIN deploys d ON customer_id = d.svc_name WHERE (account_statistics.event_date >= '2024-06-14T00:00:00Z' and account_statistics.event_date <= '2024-06-18T00:00:00Z') AND (account_statistics.user_uuid = 'foo') AND (account_statistics.scene = 10) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"d\".\"created_at\" ORDER BY \"d\".\"created_at\" DESC NULLS LAST, \"customer_id\" LIMIT 20","columns_ref":"accountStatisticsFields_b13088c","rows":[["c1","","",{"float":10},{"float":100},{"float":0},{"float":50},{"float":10},{"float":0},{"float":0},null],["c2","","",{"float":20},{"float":200},{"float":0},{"float":100},{"float":20},{"float":0},{"float":0},null]]}
]`,
		},
		"TestAccountStatisticsStore_ListByUserIDAndDate/list_statistics_with_wrong_scene_returns_empty": {
			"default": `[
{"sql":"INSERT INTO \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'foo', 10, 'c1', 10, 100, 0, 50, 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-06-16 00:00:00+00:00', 'foo', 10, 'c2', 20, 200, 0, 100, 20, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-06-15 00:00:00+00:00', 'foo', 11, 'c3', 5, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","columns":["id","count","token_id","data_type","resolution","duration","created_at","updated_at"],"rows":[[5,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.932928Z"},{"time":"2026-11-04T17:18:37.932928Z"}],[6,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.932928Z"},{"time":"2026-11-04T17:18:37.932928Z"}],[7,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.932928Z"},{"time":"2026-11-04T17:18:37.932928Z"}]]},
{"sql":"WITH _count_wrapper AS (SELECT customer_id as instance_name, data_type, resolution, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(duration) as duration, sum(count) as count, d.submit_time as created_at FROM \"account_statistics\" LEFT JOIN argo_workflows d ON customer_id = d.task_id WHERE (account_statistics.event_date >= '2024-06-14T00:00:00Z' and account_statistics.event_date <= '2024-06-18T00:00:00Z') AND (account_statistics.user_uuid = 'foo') AND (account_statistics.scene = 14) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"d\".\"submit_time\") SELECT count(*) FROM _count_wrapper","columns":["count"],"rows":[[0]]},
{"sql":"WITH \"grouped_items\" AS (SELECT customer_id as instance_name, data_type, resolution, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(duration) as duration, sum(count) as count, d.submit_time as created_at FROM \"account_statistics\" LEFT JOIN argo_workflows d ON customer_id = d.task_id WHERE (account_statistics.event_date >= '2024-06-14T00:00:00Z' and account_statistics.event_date <= '2024-06-18T00:00:00Z') AND (account_statistics.user_uuid = 'foo') AND (account_statistics.scene = 14) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"d\".\"submit_time\") SELECT SUM(consumption) as total_consumption, SUM(prompt_token) as total_prompt_token, SUM(prompt_cached_token) as total_prompt_cached_token, SUM(completion_token) as total_completion_token, SUM(reasoning_token) as total_reasoning_token, SUM(duration) as total_duration, SUM(count) as total_count FROM grouped_items","rows":[[null,null,null,null,null,null,null]],"columns_ref":"accountStatisticsFields_0bbb2a0"},
{"sql":"SELECT customer_id as instance_name, data_type, resolution, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(duration) as duration, sum(count) as count, d.submit_time as created_at FROM \"account_statistics\" LEFT JOIN argo_workflows d ON customer_id = d.task_id WHERE (account_statistics.event_date >= '2024-06-14T00:00:00Z' and account_statistics.event_date <= '2024-06-18T00:00:00Z') AND (account_statistics.user_uuid = 'foo') AND (account_statistics.scene = 14) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"d\".\"submit_time\" ORDER BY \"d\".\"submit_time\" DESC NULLS LAST, \"customer_id\" LIMIT 20","columns_ref":"accountStatisticsFields_b13088c"}
]`,
		},
		"TestAccountStatisticsStore_ListByUserIDAndDate/pagination_totals_are_independent_of_page": {
			"default": `[
{"sql":"INSERT INTO \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'foo', 10, 'c1', 10, 100, 0, 50, 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-06-16 00:00:00+00:00', 'foo', 10, 'c2', 20, 200, 0, 100, 20, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-06-15 00:00:00+00:00', 'foo', 11, 'c3', 5, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","columns":["id","count","token_id","data_type","resolution","duration","created_at","updated_at"],"rows":[[5,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.932928Z"},{"time":"2026-11-04T17:18:37.932928Z"}],[6,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.932928Z"},{"time":"2026-11-04T17:18:37.932928Z"}],[7,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.932928Z"},{"time":"2026-11-04T17:18:37.932928Z"}]]},
{"columns":["count"],"rows":[[2]],"sql_ref":"withAccountStatistics_c911848"},
{"rows":[[{"float":30},{"float":300},{"float":0},{"float":150},{"float":30},{"float":0},{"float":0}]],"sql_ref":"withAccountStatistics_f97d792","columns_ref":"accountStatisticsFields_0bbb2a0"},
{"sql":"SELECT customer_id as instance_name, data_type, resolution, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(duration) as duration, sum(count) as count, d.created_at as created_at FROM \"account_statistics\" LEFT JOIN deploys d ON customer_id = d.svc_name WHERE (account_statistics.event_date >= '2024-06-14T00:00:00Z' and account_statistics.event_date <= '2024-06-18T00:00:00Z') AND (account_statistics.user_uuid = 'foo') AND (account_statistics.scene = 10) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"d\".\"created_at\" ORDER BY \"d\".\"created_at\" DESC NULLS LAST, \"customer_id\" LIMIT 1","rows":[["c1","","",{"float":10},{"float":100},{"float":0},{"float":50},{"float":10},{"float":0},{"float":0},null]],"columns_ref":"accountStatisticsFields_b13088c"},
{"columns":["count"],"rows":[[2]],"sql_ref":"withAccountStatistics_c911848"},
{"rows":[[{"float":30},{"float":300},{"float":0},{"float":150},{"float":30},{"float":0},{"float":0}]],"sql_ref":"withAccountStatistics_f97d792","columns_ref":"accountStatisticsFields_0bbb2a0"},
{"sql":"SELECT customer_id as instance_name, data_type, resolution, sum(consumption) as consumption, sum(prompt_token) as prompt_token, sum(prompt_cached_token) as prompt_cached_token, sum(completion_token) as completion_token, sum(reasoning_token) as reasoning_token, sum(duration) as duration, sum(count) as count, d.created_at as created_at FROM \"account_statistics\" LEFT JOIN deploys d ON customer_id = d.svc_name WHERE (account_statistics.event_date >= '2024-06-14T00:00:00Z' and account_statistics.event_date <= '2024-06-18T00:00:00Z') AND (account_statistics.user_uuid = 'foo') AND (account_statistics.scene = 10) GROUP BY \"customer_id\", \"data_type\", \"resolution\", \"d\".\"created_at\" ORDER BY \"d\".\"created_at\" DESC NULLS LAST, \"customer_id\" LIMIT 1 OFFSET 1","rows":[["c2","","",{"float":20},{"float":200},{"float":0},{"float":100},{"float":20},{"float":0},{"float":0},null]],"columns_ref":"accountStatisticsFields_b13088c"}
]`,
		},
		"TestAccountStatisticsStore_ListStatisticsDetailByUserID/list_detail_for_user_and_scene": {
			"default": `[
{"sql":"INSERT INTO \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'foo', 10, 'c1', 10, 100, 0, 50, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-06-16 00:00:00+00:00', 'foo', 10, 'c2', 20, 200, 0, 100, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","columns":["id","count","token_id","data_type","resolution","duration","created_at","updated_at"],"rows":[[8,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.972314Z"},{"time":"2026-11-04T17:18:37.972314Z"}],[9,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.972314Z"},{"time":"2026-11-04T17:18:37.972314Z"}]]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountStatistics_69bafe2"},
{"sql":"SELECT \"account_statistics\".\"id\", \"account_statistics\".\"event_date\", \"account_statistics\".\"user_uuid\", \"account_statistics\".\"scene\", \"account_statistics\".\"customer_id\", \"account_statistics\".\"consumption\", \"account_statistics\".\"prompt_token\", \"account_statistics\".\"prompt_cached_token\", \"account_statistics\".\"completion_token\", \"account_statistics\".\"reasoning_token\", \"account_statistics\".\"count\", \"account_statistics\".\"token_id\", \"account_statistics\".\"data_type\", \"account_statistics\".\"resolution\", \"account_statistics\".\"duration\", \"account_statistics\".\"created_at\", \"account_statistics\".\"updated_at\" FROM \"account_statistics\" WHERE (event_date >= '2024-06-14T00:00:00Z' and event_date <= '2024-06-18T00:00:00Z' and user_uuid = 'foo' and scene = 10) ORDER BY \"customer_id\", \"event_date\" DESC LIMIT 20","columns_ref":"accountStatisticsFields_a14f29f","rows":[[8,"2024-06-15","foo",10,"c1",{"float":10},{"float":100},{"float":0},{"float":50},{"float":0},{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.972314Z"},{"time":"2026-11-04T17:18:37.972314Z"}],[9,"2024-06-16","foo",10,"c2",{"float":20},{"float":200},{"float":0},{"float":100},{"float":0},{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.972314Z"},{"time":"2026-11-04T17:18:37.972314Z"}]]}
]`,
		},
		"TestAccountStatisticsStore_ListStatisticsDetailByUserID/list_detail_with_instance_name_filter": {
			"default": `[
{"sql":"INSERT INTO \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'foo', 10, 'c1', 10, 100, 0, 50, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-06-16 00:00:00+00:00', 'foo', 10, 'c2', 20, 200, 0, 100, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","columns":["id","count","token_id","data_type","resolution","duration","created_at","updated_at"],"rows":[[8,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.972314Z"},{"time":"2026-11-04T17:18:37.972314Z"}],[9,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.972314Z"},{"time":"2026-11-04T17:18:37.972314Z"}]]},
{"sql":"SELECT count(*) FROM \"account_statistics\" WHERE (event_date >= '2024-06-14T00:00:00Z' and event_date <= '2024-06-18T00:00:00Z' and user_uuid = 'foo' and scene = 10) AND (customer_id = 'c1')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_statistics\".\"id\", \"account_statistics\".\"event_date\", \"account_statistics\".\"user_uuid\", \"account_statistics\".\"scene\", \"account_statistics\".\"customer_id\", \"account_statistics\".\"consumption\", \"account_statistics\".\"prompt_token\", \"account_statistics\".\"prompt_cached_token\", \"account_statistics\".\"completion_token\", \"account_statistics\".\"reasoning_token\", \"account_statistics\".\"count\", \"account_statistics\".\"token_id\", \"account_statistics\".\"data_type\", \"account_statistics\".\"resolution\", \"account_statistics\".\"duration\", \"account_statistics\".\"created_at\", \"account_statistics\".\"updated_at\" FROM \"account_statistics\" WHERE (event_date >= '2024-06-14T00:00:00Z' and event_date <= '2024-06-18T00:00:00Z' and user_uuid = 'foo' and scene = 10) AND (customer_id = 'c1') ORDER BY \"customer_id\", \"event_date\" DESC LIMIT 20","rows":[[8,"2024-06-15","foo",10,"c1",{"float":10},{"float":100},{"float":0},{"float":50},{"float":0},{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.972314Z"},{"time":"2026-11-04T17:18:37.972314Z"}]],"columns_ref":"accountStatisticsFields_a14f29f"}
]`,
		},
		"TestAccountStatisticsStore_ListStatisticsDetailByUserID/list_detail_with_pagination": {
			"default": `[
{"sql":"INSERT INTO \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'foo', 10, 'c1', 10, 100, 0, 50, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, '2024-06-16 00:00:00+00:00', 'foo', 10, 'c2', 20, 200, 0, 100, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\"","columns":["id","count","token_id","data_type","resolution","duration","created_at","updated_at"],"rows":[[8,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.972314Z"},{"time":"2026-11-04T17:18:37.972314Z"}],[9,{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.972314Z"},{"time":"2026-11-04T17:18:37.972314Z"}]]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountStatistics_69bafe2"},
{"sql":"SELECT \"account_statistics\".\"id\", \"account_statistics\".\"event_date\", \"account_statistics\".\"user_uuid\", \"account_statistics\".\"scene\", \"account_statistics\".\"customer_id\", \"account_statistics\".\"consumption\", \"account_statistics\".\"prompt_token\", \"account_statistics\".\"prompt_cached_token\", \"account_statistics\".\"completion_token\", \"account_statistics\".\"reasoning_token\", \"account_statistics\".\"count\", \"account_statistics\".\"token_id\", \"account_statistics\".\"data_type\", \"account_statistics\".\"resolution\", \"account_statistics\".\"duration\", \"account_statistics\".\"created_at\", \"account_statistics\".\"updated_at\" FROM \"account_statistics\" WHERE (event_date >= '2024-06-14T00:00:00Z' and event_date <= '2024-06-18T00:00:00Z' and user_uuid = 'foo' and scene = 10) ORDER BY \"customer_id\", \"event_date\" DESC LIMIT 1","rows":[[8,"2024-06-15","foo",10,"c1",{"float":10},{"float":100},{"float":0},{"float":50},{"float":0},{"float":0},0,"","",{"float":0},{"time":"2026-11-04T17:18:37.972314Z"},{"time":"2026-11-04T17:18:37.972314Z"}]],"columns_ref":"accountStatisticsFields_a14f29f"}
]`,
		},
		"TestAccountStatisticsStore_SummaryByUserIDAndDate/summary_grouped_by_scene_without_scene_filter": {
			"default": `[
{"sql":"INSERT INTO \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'user1', 10, 'c1', 10, 100, 20, 50, 10, 5, DEFAULT, DEFAULT, DEFAULT, 30, DEFAULT, DEFAULT), (DEFAULT, '2024-06-16 00:00:00+00:00', 'user1', 10, 'c2', 20, 200, 40, 100, 20, 10, DEFAULT, DEFAULT, DEFAULT, 60, DEFAULT, DEFAULT), (DEFAULT, '2024-06-15 00:00:00+00:00', 'user1', 11, 'c3', 5, 0, 0, 0, 0, 2, DEFAULT, DEFAULT, DEFAULT, 15, DEFAULT, DEFAULT), (DEFAULT, '2024-06-15 00:00:00+00:00', 'user2', 10, 'c4', 99, 999, 999, 999, 99, 999, DEFAULT, DEFAULT, DEFAULT, 999, DEFAULT, DEFAULT) RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"created_at\", \"updated_at\"","columns":["id","token_id","data_type","resolution","created_at","updated_at"],"rows":[[1,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[2,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[3,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[4,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}]]},
{"sql":"SELECT scene, COALESCE(SUM(consumption), 0) as total_consumption, COALESCE(SUM(prompt_token), 0) as total_prompt_token, COALESCE(SUM(prompt_cached_token), 0) as total_prompt_cached_token, COALESCE(SUM(completion_token), 0) as total_completion_token, COALESCE(SUM(reasoning_token), 0) as total_reasoning_token, COALESCE(SUM(count), 0) as total_count, COALESCE(SUM(duration), 0) as total_duration FROM \"account_statistics\" WHERE (event_date >= '2024-06-14T00:00:00Z' and event_date <= '2024-06-18T00:00:00Z') AND (user_uuid = 'user1') GROUP BY \"scene\"","columns_ref":"accountStatisticsFields_c22b88e","rows":[[10,{"float":30},{"float":300},{"float":60},{"float":150},{"float":30},{"float":15},{"float":90}],[11,{"float":5},{"float":0},{"float":0},{"float":0},{"float":0},{"float":2},{"float":15}]]}
]`,
		},
		"TestAccountStatisticsStore_SummaryByUserIDAndDate/summary_with_scene_filter": {
			"default": `[
{"sql":"INSERT INTO \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'user1', 10, 'c1', 10, 100, 20, 50, 10, 5, DEFAULT, DEFAULT, DEFAULT, 30, DEFAULT, DEFAULT), (DEFAULT, '2024-06-16 00:00:00+00:00', 'user1', 10, 'c2', 20, 200, 40, 100, 20, 10, DEFAULT, DEFAULT, DEFAULT, 60, DEFAULT, DEFAULT), (DEFAULT, '2024-06-15 00:00:00+00:00', 'user1', 11, 'c3', 5, 0, 0, 0, 0, 2, DEFAULT, DEFAULT, DEFAULT, 15, DEFAULT, DEFAULT), (DEFAULT, '2024-06-15 00:00:00+00:00', 'user2', 10, 'c4', 99, 999, 999, 999, 99, 999, DEFAULT, DEFAULT, DEFAULT, 999, DEFAULT, DEFAULT) RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"created_at\", \"updated_at\"","columns":["id","token_id","data_type","resolution","created_at","updated_at"],"rows":[[1,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[2,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[3,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[4,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}]]},
{"sql":"SELECT scene, COALESCE(SUM(consumption), 0) as total_consumption, COALESCE(SUM(prompt_token), 0) as total_prompt_token, COALESCE(SUM(prompt_cached_token), 0) as total_prompt_cached_token, COALESCE(SUM(completion_token), 0) as total_completion_token, COALESCE(SUM(reasoning_token), 0) as total_reasoning_token, COALESCE(SUM(count), 0) as total_count, COALESCE(SUM(duration), 0) as total_duration FROM \"account_statistics\" WHERE (event_date >= '2024-06-14T00:00:00Z' and event_date <= '2024-06-18T00:00:00Z') AND (user_uuid = 'user1') AND (scene = 10) GROUP BY \"scene\"","rows":[[10,{"float":30},{"float":300},{"float":60},{"float":150},{"float":30},{"float":15},{"float":90}]],"columns_ref":"accountStatisticsFields_c22b88e"}
]`,
		},
		"TestAccountStatisticsStore_SummaryByUserIDAndDate/summary_with_date_range_excluding_records": {
			"default": `[
{"sql":"INSERT INTO \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'user1', 10, 'c1', 10, 100, 20, 50, 10, 5, DEFAULT, DEFAULT, DEFAULT, 30, DEFAULT, DEFAULT), (DEFAULT, '2024-06-16 00:00:00+00:00', 'user1', 10, 'c2', 20, 200, 40, 100, 20, 10, DEFAULT, DEFAULT, DEFAULT, 60, DEFAULT, DEFAULT), (DEFAULT, '2024-06-15 00:00:00+00:00', 'user1', 11, 'c3', 5, 0, 0, 0, 0, 2, DEFAULT, DEFAULT, DEFAULT, 15, DEFAULT, DEFAULT), (DEFAULT, '2024-06-15 00:00:00+00:00', 'user2', 10, 'c4', 99, 999, 999, 999, 99, 999, DEFAULT, DEFAULT, DEFAULT, 999, DEFAULT, DEFAULT) RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"created_at\", \"updated_at\"","columns":["id","token_id","data_type","resolution","created_at","updated_at"],"rows":[[1,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[2,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[3,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[4,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}]]},
{"sql":"SELECT scene, COALESCE(SUM(consumption), 0) as total_consumption, COALESCE(SUM(prompt_token), 0) as total_prompt_token, COALESCE(SUM(prompt_cached_token), 0) as total_prompt_cached_token, COALESCE(SUM(completion_token), 0) as total_completion_token, COALESCE(SUM(reasoning_token), 0) as total_reasoning_token, COALESCE(SUM(count), 0) as total_count, COALESCE(SUM(duration), 0) as total_duration FROM \"account_statistics\" WHERE (event_date >= '2024-06-12T00:00:00Z' and event_date <= '2024-06-14T00:00:00Z') AND (user_uuid = 'user1') AND (scene = 10) GROUP BY \"scene\"","columns_ref":"accountStatisticsFields_c22b88e"}
]`,
		},
		"TestAccountStatisticsStore_SummaryByUserIDAndDate/summary_for_different_user": {
			"default": `[
{"sql":"INSERT INTO \"account_statistics\" (\"id\", \"event_date\", \"user_uuid\", \"scene\", \"customer_id\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2024-06-15 00:00:00+00:00', 'user1', 10, 'c1', 10, 100, 20, 50, 10, 5, DEFAULT, DEFAULT, DEFAULT, 30, DEFAULT, DEFAULT), (DEFAULT, '2024-06-16 00:00:00+00:00', 'user1', 10, 'c2', 20, 200, 40, 100, 20, 10, DEFAULT, DEFAULT, DEFAULT, 60, DEFAULT, DEFAULT), (DEFAULT, '2024-06-15 00:00:00+00:00', 'user1', 11, 'c3', 5, 0, 0, 0, 0, 2, DEFAULT, DEFAULT, DEFAULT, 15, DEFAULT, DEFAULT), (DEFAULT, '2024-06-15 00:00:00+00:00', 'user2', 10, 'c4', 99, 999, 999, 999, 99, 999, DEFAULT, DEFAULT, DEFAULT, 999, DEFAULT, DEFAULT) RETURNING \"id\", \"token_id\", \"data_type\", \"resolution\", \"created_at\", \"updated_at\"","columns":["id","token_id","data_type","resolution","created_at","updated_at"],"rows":[[1,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[2,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[3,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}],[4,0,"","",{"time":"2026-11-04T17:18:37.895402Z"},{"time":"2026-11-04T17:18:37.895402Z"}]]},
{"sql":"SELECT scene, COALESCE(SUM(consumption), 0) as total_consumption, COALESCE(SUM(prompt_token), 0) as total_prompt_token, COALESCE(SUM(prompt_cached_token), 0) as total_prompt_cached_token, COALESCE(SUM(completion_token), 0) as total_completion_token, COALESCE(SUM(reasoning_token), 0) as total_reasoning_token, COALESCE(SUM(count), 0) as total_count, COALESCE(SUM(duration), 0) as total_duration FROM \"account_statistics\" WHERE (event_date >= '2024-06-14T00:00:00Z' and event_date <= '2024-06-18T00:00:00Z') AND (user_uuid = 'user2') GROUP BY \"scene\"","rows":[[10,{"float":99},{"float":999},{"float":999},{"float":999},{"float":99},{"float":999},{"float":999}]],"columns_ref":"accountStatisticsFields_c22b88e"}
]`,
		},
	},
})

// TestAccountStatisticsStore_ListConsumptionReport checks grouping, filters,
// the pagination-independent total, and page-overflow behavior of the
// administrator consumption report.
func TestAccountStatisticsStore_ListConsumptionReport(t *testing.T) {
	t.Parallel()
	t.Run("groups_rows_by_user_scene_instance_with_total", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern(
			`WITH _count_wrapper AS (SELECT "account_statistics"."user_uuid", "account_statistics"."scene", "account_statistics"."customer_id", MIN(id) AS id, MIN(created_at) AS created_at, SUM(consumption) AS total_consumption FROM "account_statistics" WHERE (user_uuid = 'u1') AND (scene = 10) AND (customer_id = 'inst1') AND (event_date >= '2026-11-01 00:00:00+00:00' AND event_date < '2026-12-01 00:00:00+00:00') GROUP BY "user_uuid", "scene", "customer_id")`,
			`SELECT count(*) FROM _count_wrapper`,
		)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "id", "user_uuid", "scene", "customer_id", "created_at", "total_consumption" FROM (SELECT "account_statistics"."user_uuid", "account_statistics"."scene", "account_statistics"."customer_id", MIN(id) AS id, MIN(created_at) AS created_at, SUM(consumption) AS total_consumption FROM "account_statistics" WHERE (user_uuid = 'u1') AND (scene = 10) AND (customer_id = 'inst1') AND (event_date >= '2026-11-01 00:00:00+00:00' AND event_date < '2026-12-01 00:00:00+00:00') GROUP BY "user_uuid", "scene", "customer_id"`,
			`LIMIT 10`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "scene", "customer_id", "created_at", "total_consumption"}).
			AddRow(9, "u1", 10, "inst1", time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC), 42.5).
			AddRow(11, "u1", 10, "inst2", time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC), 17.0))
		rows, total, err := database.NewAccountStatisticsStoreWithDB(db).ListConsumptionReport(context.Background(), types.ActStatementsReq{
			UserUUID:     "u1",
			Scene:        types.SceneModelInference,
			InstanceName: "inst1",
			StartTime:    "2026-11-01 00:00:00+00:00",
			EndTime:      "2026-12-01 00:00:00+00:00",
			Per:          10,
			Page:         1,
		})
		require.NoError(t, err)
		require.Equal(t, 2, total)
		require.Len(t, rows, 2)
		require.Equal(t, int64(9), rows[0].ID)
		require.Equal(t, "inst1", rows[0].CustomerID)
		require.Equal(t, 42.5, rows[0].TotalConsumption)
		require.Equal(t, "inst2", rows[1].CustomerID)
	})

	t.Run("page_overflow_keeps_total_of_matching_rows", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern(
			`WITH _count_wrapper AS (SELECT`,
			`GROUP BY "user_uuid", "scene", "customer_id")`,
			`SELECT count(*) FROM _count_wrapper`,
		)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "id", "user_uuid", "scene", "customer_id", "created_at", "total_consumption" FROM (SELECT`,
			`LIMIT 10 OFFSET 20`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "scene", "customer_id", "created_at", "total_consumption"}))
		rows, total, err := database.NewAccountStatisticsStoreWithDB(db).ListConsumptionReport(context.Background(), types.ActStatementsReq{
			StartTime: "2026-11-01 00:00:00+00:00",
			EndTime:   "2026-12-01 00:00:00+00:00",
			Per:       10,
			Page:      3,
		})
		require.NoError(t, err)
		require.Equal(t, 2, total)
		require.Empty(t, rows)
	})

	t.Run("empty_result_reports_zero_total", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern(
			`WITH _count_wrapper AS (SELECT`,
			`GROUP BY "user_uuid", "scene", "customer_id")`,
			`SELECT count(*) FROM _count_wrapper`,
		)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(mockSQLPattern(
			`SELECT "id", "user_uuid", "scene", "customer_id", "created_at", "total_consumption" FROM (SELECT`,
			`ORDER BY id`,
		)).WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "scene", "customer_id", "created_at", "total_consumption"}))
		rows, total, err := database.NewAccountStatisticsStoreWithDB(db).ListConsumptionReport(context.Background(), types.ActStatementsReq{})
		require.NoError(t, err)
		require.Equal(t, 0, total)
		require.Empty(t, rows)
	})
}
