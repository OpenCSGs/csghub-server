package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

// TestAIGatewayUpstreamHealthStateStoreMutationPreservesOtherDimensions checks business outcomes and ordered SQL calls with mocks.
func TestAIGatewayUpstreamHealthStateStoreMutationPreservesOtherDimensions(t *testing.T) {
	db := newFixtureStoreDB(t, sqlFixturesAigatewayUpstreamHealthState)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	store := database.NewAIGatewayUpstreamHealthStateStoreWithDB(db)
	require.NoError(t, store.Create(ctx, &database.AIGatewayUpstreamHealthState{
		UpstreamID:  1,
		HealthState: "unknown",
		LastCheckAt: time.Now(),
		Metadata:    map[string]any{},
	}))

	for _, dimension := range []string{"l7", "inference"} {
		_, err := store.MutateByUpstreamID(ctx, database.AIGatewayUpstreamHealthStateMutation{
			UpstreamID: 1, Mutate: func(state *database.AIGatewayUpstreamHealthState) error {
				state.Metadata[dimension] = "available"
				return nil
			},
		})
		require.NoError(t, err)
	}

	persisted, err := store.GetByUpstreamID(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "available", persisted.Metadata["l7"])
	require.Equal(t, "available", persisted.Metadata["inference"])
}

// TestAIGatewayUpstreamHealthStateStoreRejectedMutationSkipsUpdate checks business decisions and ordered SQL calls with mocks.
func TestAIGatewayUpstreamHealthStateStoreRejectedMutationSkipsUpdate(t *testing.T) {
	db := newFixtureStoreDB(t, sqlFixturesAigatewayUpstreamHealthState)
	ctx := context.Background()
	store := database.NewAIGatewayUpstreamHealthStateStoreWithDB(db)
	require.NoError(t, store.Create(ctx, &database.AIGatewayUpstreamHealthState{
		UpstreamID:  2,
		HealthState: "unhealthy",
		LastCheckAt: time.Now(),
		Metadata:    map[string]any{"preserved": true},
	}))

	expectedErr := context.Canceled
	_, err := store.MutateByUpstreamID(ctx, database.AIGatewayUpstreamHealthStateMutation{
		UpstreamID: 2,
		Mutate: func(state *database.AIGatewayUpstreamHealthState) error {
			state.HealthState = "healthy"
			state.Metadata = map[string]any{"overwritten": true}
			return expectedErr
		},
	})
	require.ErrorIs(t, err, expectedErr)
}

func TestAIGatewayUpstreamHealthStateStoreCreateAllowsTriggeringEvent(t *testing.T) {
	db := newFixtureStoreDB(t, sqlFixturesAigatewayUpstreamHealthState)

	ctx := context.Background()
	store := database.NewAIGatewayUpstreamHealthStateStoreWithDB(db)
	probeStartedAt := time.Now().Add(-time.Minute)

	persisted, err := store.MutateByUpstreamID(ctx, database.AIGatewayUpstreamHealthStateMutation{
		UpstreamID:      3,
		CreateIfMissing: true,
		Mutate: func(state *database.AIGatewayUpstreamHealthState) error {
			require.True(t, probeStartedAt.After(state.LastCheckAt))
			state.LastCheckAt = probeStartedAt
			return nil
		},
	})

	require.NoError(t, err)
	require.Equal(t, probeStartedAt, persisted.LastCheckAt)
}

// sqlFixturesAigatewayUpstreamHealthState shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAigatewayUpstreamHealthState = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAiGatewayUpstreamHealthStates_fd5ac55": `SELECT "ai_gateway_upstream_health_state"."id", "ai_gateway_upstream_health_state"."upstream_id", "ai_gateway_upstream_health_state"."health_state", "ai_gateway_upstream_health_state"."last_check_at", "ai_gateway_upstream_health_state"."last_error", "ai_gateway_upstream_health_state"."consecutive_failures", "ai_gateway_upstream_health_state"."latency_ms", "ai_gateway_upstream_health_state"."metadata", "ai_gateway_upstream_health_state"."created_at", "ai_gateway_upstream_health_state"."updated_at" FROM "ai_gateway_upstream_health_states" AS "ai_gateway_upstream_health_state" WHERE (upstream_id = 1) FOR UPDATE`,
	},
	Columns: map[string][]string{
		"aiGatewayUpstreamHealthStatesFields_6864801": {"id", "upstream_id", "health_state", "last_check_at", "last_error", "consecutive_failures", "latency_ms", "metadata", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAIGatewayUpstreamHealthStateStoreCreateAllowsTriggeringEvent": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"ai_gateway_upstream_health_states\" AS \"ai_gateway_upstream_health_state\" (\"upstream_id\", \"health_state\", \"last_check_at\") VALUES (3, 'healthy', '1970-01-01 00:00:00+00:00') ON CONFLICT (upstream_id) DO NOTHING","affected":1},
{"sql":"SELECT \"ai_gateway_upstream_health_state\".\"id\", \"ai_gateway_upstream_health_state\".\"upstream_id\", \"ai_gateway_upstream_health_state\".\"health_state\", \"ai_gateway_upstream_health_state\".\"last_check_at\", \"ai_gateway_upstream_health_state\".\"last_error\", \"ai_gateway_upstream_health_state\".\"consecutive_failures\", \"ai_gateway_upstream_health_state\".\"latency_ms\", \"ai_gateway_upstream_health_state\".\"metadata\", \"ai_gateway_upstream_health_state\".\"created_at\", \"ai_gateway_upstream_health_state\".\"updated_at\" FROM \"ai_gateway_upstream_health_states\" AS \"ai_gateway_upstream_health_state\" WHERE (upstream_id = 3) FOR UPDATE","rows":[[1,3,"healthy",{"time":"1970-01-01T00:00:00Z"},null,0,0,null,{"time":"2026-11-04T17:38:13.714075Z"},{"time":"2026-11-04T17:38:13.714075Z"}]],"columns_ref":"aiGatewayUpstreamHealthStatesFields_6864801"},
{"sql":"UPDATE \"ai_gateway_upstream_health_states\" AS \"ai_gateway_upstream_health_state\" SET \"health_state\" = 'healthy', \"last_check_at\" = '{{timestamp}}', \"last_error\" = NULL, \"consecutive_failures\" = 0, \"latency_ms\" = 0, \"metadata\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 1)","affected":1},
{"tx":"commit"}
]`,
		},
		"TestAIGatewayUpstreamHealthStateStoreMutationPreservesOtherDimensions": {
			"default": `[
{"columns":["id","last_error","consecutive_failures","latency_ms","created_at","updated_at"],"rows":[[1,null,0,0,{"clock_offset_us":3045},{"clock_offset_us":3045}]],"sql":"INSERT INTO \"ai_gateway_upstream_health_states\" (\"id\", \"upstream_id\", \"health_state\", \"last_check_at\", \"last_error\", \"consecutive_failures\", \"latency_ms\", \"metadata\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'unknown', '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT, '{}', DEFAULT, DEFAULT) RETURNING \"id\", \"last_error\", \"consecutive_failures\", \"latency_ms\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.244239+00:00"}]},
{"tx":"begin"},
{"rows":[[1,1,"unknown",{"time":"2026-11-14T06:00:00.244239Z"},null,0,0,{"bytes":"e30="},{"clock_offset_us":3045},{"clock_offset_us":3045}]],"sql_ref":"selectAiGatewayUpstreamHealthStates_fd5ac55","columns_ref":"aiGatewayUpstreamHealthStatesFields_6864801"},
{"affected":1,"sql":"UPDATE \"ai_gateway_upstream_health_states\" AS \"ai_gateway_upstream_health_state\" SET \"health_state\" = 'unknown', \"last_check_at\" = '{{timestamp}}', \"last_error\" = NULL, \"consecutive_failures\" = 0, \"latency_ms\" = 0, \"metadata\" = '{\"l7\":\"available\"}', \"updated_at\" = '{{timestamp}}' WHERE (id = 1)","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.244239+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.251297+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[1,1,"unknown",{"time":"2026-11-14T06:00:00.244239Z"},null,0,0,{"bytes":"eyJsNyI6ICJhdmFpbGFibGUifQ=="},{"clock_offset_us":3045},{"time":"2026-11-14T06:00:00.251297Z"}]],"sql_ref":"selectAiGatewayUpstreamHealthStates_fd5ac55","columns_ref":"aiGatewayUpstreamHealthStatesFields_6864801"},
{"affected":1,"sql":"UPDATE \"ai_gateway_upstream_health_states\" AS \"ai_gateway_upstream_health_state\" SET \"health_state\" = 'unknown', \"last_check_at\" = '{{timestamp}}', \"last_error\" = NULL, \"consecutive_failures\" = 0, \"latency_ms\" = 0, \"metadata\" = '{\"inference\":\"available\",\"l7\":\"available\"}', \"updated_at\" = '{{timestamp}}' WHERE (id = 1)","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.244239+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.251949+00:00"}]},
{"tx":"commit"},
{"rows":[[1,1,"unknown",{"time":"2026-11-14T06:00:00.244239Z"},null,0,0,{"bytes":"eyJsNyI6ICJhdmFpbGFibGUiLCAiaW5mZXJlbmNlIjogImF2YWlsYWJsZSJ9"},{"clock_offset_us":3045},{"time":"2026-11-14T06:00:00.251949Z"}]],"sql":"SELECT \"ai_gateway_upstream_health_state\".\"id\", \"ai_gateway_upstream_health_state\".\"upstream_id\", \"ai_gateway_upstream_health_state\".\"health_state\", \"ai_gateway_upstream_health_state\".\"last_check_at\", \"ai_gateway_upstream_health_state\".\"last_error\", \"ai_gateway_upstream_health_state\".\"consecutive_failures\", \"ai_gateway_upstream_health_state\".\"latency_ms\", \"ai_gateway_upstream_health_state\".\"metadata\", \"ai_gateway_upstream_health_state\".\"created_at\", \"ai_gateway_upstream_health_state\".\"updated_at\" FROM \"ai_gateway_upstream_health_states\" AS \"ai_gateway_upstream_health_state\" WHERE (upstream_id = 1)","columns_ref":"aiGatewayUpstreamHealthStatesFields_6864801"}
]`,
		},
		"TestAIGatewayUpstreamHealthStateStoreRejectedMutationSkipsUpdate": {
			"default": `[
{"columns":["id","last_error","consecutive_failures","latency_ms","created_at","updated_at"],"rows":[[1,null,0,0,{"clock_offset_us":3496},{"clock_offset_us":3496}]],"sql":"INSERT INTO \"ai_gateway_upstream_health_states\" (\"id\", \"upstream_id\", \"health_state\", \"last_check_at\", \"last_error\", \"consecutive_failures\", \"latency_ms\", \"metadata\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'unhealthy', '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT, '{\"preserved\":true}', DEFAULT, DEFAULT) RETURNING \"id\", \"last_error\", \"consecutive_failures\", \"latency_ms\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 08:28:22.992791+00:00"}]},
{"tx":"begin"},
{"rows":[[1,2,"unhealthy",{"time":"2026-11-14T08:28:22.992791Z"},null,0,0,{"bytes":"eyJwcmVzZXJ2ZWQiOiB0cnVlfQ=="},{"clock_offset_us":3496},{"clock_offset_us":3496}]],"sql":"SELECT \"ai_gateway_upstream_health_state\".\"id\", \"ai_gateway_upstream_health_state\".\"upstream_id\", \"ai_gateway_upstream_health_state\".\"health_state\", \"ai_gateway_upstream_health_state\".\"last_check_at\", \"ai_gateway_upstream_health_state\".\"last_error\", \"ai_gateway_upstream_health_state\".\"consecutive_failures\", \"ai_gateway_upstream_health_state\".\"latency_ms\", \"ai_gateway_upstream_health_state\".\"metadata\", \"ai_gateway_upstream_health_state\".\"created_at\", \"ai_gateway_upstream_health_state\".\"updated_at\" FROM \"ai_gateway_upstream_health_states\" AS \"ai_gateway_upstream_health_state\" WHERE (upstream_id = 2) FOR UPDATE","columns_ref":"aiGatewayUpstreamHealthStatesFields_6864801"},
{"tx":"rollback"}
]`,
		},
	},
})
