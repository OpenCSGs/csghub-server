package component

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// newPhase4SQLFixtureDB initializes the Bun fixture and registers relation models.
func newPhase4SQLFixtureDB(t *testing.T, fixtures *testutil.SQLFixtures) *database.DB {
	t.Helper()
	db := fixtures.NewBunDB(t)
	db.RegisterModel((*database.RepositoryTag)(nil), (*database.CollectionRepository)(nil))
	return &database.DB{Operator: database.Operator{Core: db}, BunDB: db}
}

// SQL contract test: replicates PUT /api/v1/config/upstreams/:id JSON binding,
// component writes, and client read-back paths with strict SQL expectations.
// Preset rows check policy mapping; they do not prove PostgreSQL persistence.
func TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence(t *testing.T) {
	sqlFixturesLlmServiceCapacityIntegration.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newPhase4SQLFixtureDB(t, sqlFixturesLlmServiceCapacityIntegration)

		ctx := context.Background()

		llmConfigStore := database.NewLLMConfigStoreWithDB(db, &config.Config{})
		upstreamStore := database.NewUpstreamStoreWithDB(db, nil)
		healthStateStore := database.NewAIGatewayUpstreamHealthStateStoreWithDB(db)
		circuitStateStore := database.NewAIGatewayUpstreamCircuitStateStoreWithDB(db)
		mc := &llmServiceComponentImpl{
			llmConfigStore:    llmConfigStore,
			upstreamStore:     upstreamStore,
			healthStateStore:  healthStateStore,
			circuitStateStore: circuitStateStore,
		}

		cfg := &database.LLMConfig{
			ModelName:   "capacity-e2e-model",
			ApiEndpoint: "http://example.com/v1",
			AuthHeader:  "none",
			Type:        database.LLMTypeAigatewayExternal,
			Enabled:     true,
		}
		createdCfg, err := llmConfigStore.Create(ctx, *cfg)
		require.NoError(t, err)
		cfg.ID = createdCfg.ID

		dbUp := &database.Upstream{
			LLMConfigID: cfg.ID,
			URL:         "http://upstream.example.com/v1",
			Weight:      1,
			Enabled:     true,
			Source:      types.UpstreamSourceExternal,
		}

		// Each scenario owns the policy that preceding sibling updates previously supplied.
		switch strings.TrimPrefix(t.Name(), "TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/") {
		case "frontend_payload_with_queue_mode_persists_to_DB":
		case "rate_mode_policy_with_queue_fields_zero_is_accepted":
			dbUp.CapacityPolicy = &types.CapacityPolicy{Enabled: true, MaxConcurrency: 5, MaxQueueDepth: 10, QueueWaitSeconds: 30}
		default:
			dbUp.CapacityPolicy = &types.CapacityPolicy{Enabled: true, MaxConcurrency: 8, MaxRPM: 10}
		}

		require.NoError(t, upstreamStore.Create(ctx, dbUp))

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "frontend payload with queue mode persists to DB", Run: func() {
			payload := `{"capacity_policy":{"enabled":true,"max_concurrency":5,"max_queue_depth":10,"queue_wait_seconds":30}}`
			var req *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(payload), &req))
			req.ID = dbUp.ID

			res, err := mc.UpdateUpstream(ctx, req)
			require.NoError(t, err)
			require.NotNil(t, res.CapacityPolicy)
			require.Equal(t, 30, res.CapacityPolicy.QueueWaitSeconds)
			require.True(t, res.CapacityPolicy.QueueEnabled())

			persisted, err := upstreamStore.GetByID(ctx, dbUp.ID)
			require.NoError(t, err)
			require.NotNil(t, persisted.CapacityPolicy)
			require.Equal(t, 5, persisted.CapacityPolicy.MaxConcurrency)
			require.Equal(t, 30, persisted.CapacityPolicy.QueueWaitSeconds)

			// Client read path (ShowLLMConfig) returns the persisted policy.
			shown, err := mc.ShowLLMConfig(ctx, cfg.ID)
			require.NoError(t, err)
			require.NotNil(t, shown)
			require.Len(t, shown.Upstreams, 1)
			require.NotNil(t, shown.Upstreams[0].CapacityPolicy)
			require.Equal(t, 30, shown.Upstreams[0].CapacityPolicy.QueueWaitSeconds)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "rate mode policy with queue fields zero is accepted", Run: func() {
			payload := `{"capacity_policy":{"enabled":true,"max_concurrency":8,"max_rpm":10}}`
			var req *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(payload), &req))
			req.ID = dbUp.ID

			res, err := mc.UpdateUpstream(ctx, req)
			require.NoError(t, err)
			require.NotNil(t, res.CapacityPolicy)
			require.Equal(t, 8, res.CapacityPolicy.MaxConcurrency)
			require.Equal(t, 0, res.CapacityPolicy.QueueWaitSeconds)
			require.False(t, res.CapacityPolicy.QueueEnabled())

			persisted, err := upstreamStore.GetByID(ctx, dbUp.ID)
			require.NoError(t, err)
			require.NotNil(t, persisted.CapacityPolicy)
			require.Equal(t, 8, persisted.CapacityPolicy.MaxConcurrency)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "enabled policy with all limits unset is rejected (mode must be explicit)", Run: func() {
			// A dedicated row with no stored policy: an all-zero incoming policy
			// cannot be merged with stored limits, so the mode must be explicit.
			up := &database.Upstream{
				LLMConfigID: cfg.ID,
				URL:         "http://allzero.example.com/v1",
				Weight:      1,
				Enabled:     true,
				Source:      types.UpstreamSourceExternal,
			}
			require.NoError(t, upstreamStore.Create(ctx, up))

			payload := `{"capacity_policy":{"enabled":true}}`
			var req *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(payload), &req))
			req.ID = up.ID

			_, err := mc.UpdateUpstream(ctx, req)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidLLMConfig)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "half-configured queue is rejected", Run: func() {
			payload := `{"capacity_policy":{"enabled":true,"max_concurrency":8,"queue_wait_seconds":30}}`
			var req *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(payload), &req))
			req.ID = dbUp.ID

			_, err := mc.UpdateUpstream(ctx, req)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidLLMConfig)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "queue mode with rate limits is rejected", Run: func() {
			payload := `{"capacity_policy":{"enabled":true,"max_concurrency":8,"max_queue_depth":10,"queue_wait_seconds":30,"max_tpm":1000}}`
			var req *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(payload), &req))
			req.ID = dbUp.ID

			_, err := mc.UpdateUpstream(ctx, req)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidLLMConfig)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "negative limits are rejected", Run: func() {
			payload := `{"capacity_policy":{"enabled":true,"max_concurrency":-1}}`
			var req *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(payload), &req))
			req.ID = dbUp.ID

			_, err := mc.UpdateUpstream(ctx, req)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidLLMConfig)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "capacity_policy omitted keeps stored policy", Run: func() {
			payload := `{"weight":2}`
			var req *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(payload), &req))
			req.ID = dbUp.ID

			res, err := mc.UpdateUpstream(ctx, req)
			require.NoError(t, err)
			require.NotNil(t, res.CapacityPolicy)
			require.Equal(t, true, res.CapacityPolicy.Enabled)
		}})

		// Locks in the HTTP-level semantics of capacity_policy updates on a
		// dedicated upstream row: explicit JSON null binds as omitted (keep),
		// a limit-free update only toggles Enabled and preserves the stored
		// limits (temporary disable + re-enable), and an explicit limit
		// replaces the stored policy wholesale.
		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "HTTP update semantics: null keeps, toggle preserves limits", Run: func() {
			up := &database.Upstream{
				LLMConfigID: cfg.ID,
				URL:         "http://toggle.example.com/v1",
				Weight:      1,
				Enabled:     true,
				Source:      types.UpstreamSourceExternal,
			}
			require.NoError(t, upstreamStore.Create(ctx, up))

			seed := `{"capacity_policy":{"enabled":true,"max_concurrency":5,"max_rpm":20}}`
			var seedReq *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(seed), &seedReq))
			seedReq.ID = up.ID
			_, err := mc.UpdateUpstream(ctx, seedReq)
			require.NoError(t, err)

			var nullReq *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(`{"capacity_policy":null}`), &nullReq))
			nullReq.ID = up.ID
			res, err := mc.UpdateUpstream(ctx, nullReq)
			require.NoError(t, err)
			require.NotNil(t, res.CapacityPolicy)
			require.Equal(t, true, res.CapacityPolicy.Enabled)
			require.Equal(t, 5, res.CapacityPolicy.MaxConcurrency)
			require.Equal(t, 20, res.CapacityPolicy.MaxRPM)

			var offReq *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(`{"capacity_policy":{"enabled":false}}`), &offReq))
			offReq.ID = up.ID
			res, err = mc.UpdateUpstream(ctx, offReq)
			require.NoError(t, err)
			require.NotNil(t, res.CapacityPolicy)
			require.Equal(t, false, res.CapacityPolicy.Enabled)
			require.Equal(t, 5, res.CapacityPolicy.MaxConcurrency)
			require.Equal(t, 20, res.CapacityPolicy.MaxRPM)

			persisted, err := upstreamStore.GetByID(ctx, up.ID)
			require.NoError(t, err)
			require.NotNil(t, persisted.CapacityPolicy)
			require.Equal(t, false, persisted.CapacityPolicy.Enabled)
			require.Equal(t, 5, persisted.CapacityPolicy.MaxConcurrency)

			var onReq *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(`{"capacity_policy":{"enabled":true}}`), &onReq))
			onReq.ID = up.ID
			res, err = mc.UpdateUpstream(ctx, onReq)
			require.NoError(t, err)
			require.NotNil(t, res.CapacityPolicy)
			require.Equal(t, true, res.CapacityPolicy.Enabled)
			require.Equal(t, 5, res.CapacityPolicy.MaxConcurrency)
			require.Equal(t, 20, res.CapacityPolicy.MaxRPM)

			var replaceReq *types.UpdateUpstreamReq
			require.NoError(t, json.Unmarshal([]byte(`{"capacity_policy":{"enabled":true,"max_concurrency":9,"max_queue_depth":7,"queue_wait_seconds":25}}`), &replaceReq))
			replaceReq.ID = up.ID
			res, err = mc.UpdateUpstream(ctx, replaceReq)
			require.NoError(t, err)
			require.NotNil(t, res.CapacityPolicy)
			require.Equal(t, true, res.CapacityPolicy.Enabled)
			require.Equal(t, 9, res.CapacityPolicy.MaxConcurrency)
			require.Equal(t, 0, res.CapacityPolicy.MaxRPM)
			require.Equal(t, 25, res.CapacityPolicy.QueueWaitSeconds)
			require.True(t, res.CapacityPolicy.QueueEnabled())
		}})
		return fixtureCases
	})
}

// sqlFixturesLlmServiceCapacityIntegration shares exact SQL and columns and decodes only the selected test.
var sqlFixturesLlmServiceCapacityIntegration = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAiGatewayUpstreams_7c7ab40": `SELECT "upstream"."reasoning_config", "upstream"."id", "upstream"."llm_config_id", "upstream"."url", "upstream"."weight", "upstream"."enabled", "upstream"."model_name", "upstream"."auth_header", "upstream"."credential_version", "upstream"."provider", "upstream"."health_check_enabled", "upstream"."circuit_breaker_enabled", "upstream"."source", "upstream"."source_id", "upstream"."is_full_url", "upstream"."priority", "upstream"."supported_endpoints", "upstream"."tags", "upstream"."metadata", "upstream"."capacity_policy", "upstream"."created_at", "upstream"."updated_at", "health_state"."id" AS "health_state__id", "health_state"."upstream_id" AS "health_state__upstream_id", "health_state"."health_state" AS "health_state__health_state", "health_state"."last_check_at" AS "health_state__last_check_at", "health_state"."last_error" AS "health_state__last_error", "health_state"."consecutive_failures" AS "health_state__consecutive_failures", "health_state"."latency_ms" AS "health_state__latency_ms", "health_state"."metadata" AS "health_state__metadata", "health_state"."created_at" AS "health_state__created_at", "health_state"."updated_at" AS "health_state__updated_at", "circuit_state"."id" AS "circuit_state__id", "circuit_state"."upstream_id" AS "circuit_state__upstream_id", "circuit_state"."circuit_state" AS "circuit_state__circuit_state", "circuit_state"."failure_count" AS "circuit_state__failure_count", "circuit_state"."success_count" AS "circuit_state__success_count", "circuit_state"."last_state_change" AS "circuit_state__last_state_change", "circuit_state"."next_retry_at" AS "circuit_state__next_retry_at", "circuit_state"."metadata" AS "circuit_state__metadata", "circuit_state"."created_at" AS "circuit_state__created_at", "circuit_state"."updated_at" AS "circuit_state__updated_at" FROM "ai_gateway_upstreams" AS "upstream" LEFT JOIN "ai_gateway_upstream_health_states" AS "health_state" ON ("health_state"."upstream_id" = "upstream"."id") LEFT JOIN "ai_gateway_upstream_circuit_states" AS "circuit_state" ON ("circuit_state"."upstream_id" = "upstream"."id") WHERE (upstream.id = 1)`,
		"selectAiGatewayUpstreams_e094a81": `SELECT "upstream"."reasoning_config", "upstream"."id", "upstream"."llm_config_id", "upstream"."url", "upstream"."weight", "upstream"."enabled", "upstream"."model_name", "upstream"."auth_header", "upstream"."credential_version", "upstream"."provider", "upstream"."health_check_enabled", "upstream"."circuit_breaker_enabled", "upstream"."source", "upstream"."source_id", "upstream"."is_full_url", "upstream"."priority", "upstream"."supported_endpoints", "upstream"."tags", "upstream"."metadata", "upstream"."capacity_policy", "upstream"."created_at", "upstream"."updated_at", "health_state"."id" AS "health_state__id", "health_state"."upstream_id" AS "health_state__upstream_id", "health_state"."health_state" AS "health_state__health_state", "health_state"."last_check_at" AS "health_state__last_check_at", "health_state"."last_error" AS "health_state__last_error", "health_state"."consecutive_failures" AS "health_state__consecutive_failures", "health_state"."latency_ms" AS "health_state__latency_ms", "health_state"."metadata" AS "health_state__metadata", "health_state"."created_at" AS "health_state__created_at", "health_state"."updated_at" AS "health_state__updated_at", "circuit_state"."id" AS "circuit_state__id", "circuit_state"."upstream_id" AS "circuit_state__upstream_id", "circuit_state"."circuit_state" AS "circuit_state__circuit_state", "circuit_state"."failure_count" AS "circuit_state__failure_count", "circuit_state"."success_count" AS "circuit_state__success_count", "circuit_state"."last_state_change" AS "circuit_state__last_state_change", "circuit_state"."next_retry_at" AS "circuit_state__next_retry_at", "circuit_state"."metadata" AS "circuit_state__metadata", "circuit_state"."created_at" AS "circuit_state__created_at", "circuit_state"."updated_at" AS "circuit_state__updated_at" FROM "ai_gateway_upstreams" AS "upstream" LEFT JOIN "ai_gateway_upstream_health_states" AS "health_state" ON ("health_state"."upstream_id" = "upstream"."id") LEFT JOIN "ai_gateway_upstream_circuit_states" AS "circuit_state" ON ("circuit_state"."upstream_id" = "upstream"."id") WHERE (upstream.id = 3)`,
		"updateAiGatewayUpstreams_ade3526": `UPDATE "ai_gateway_upstreams" AS "upstream" SET "reasoning_config" = NULL, "llm_config_id" = 1, "url" = 'http://toggle.example.com/v1', "weight" = 1, "enabled" = TRUE, "model_name" = NULL, "auth_header" = NULL, "credential_version" = 1, "provider" = NULL, "health_check_enabled" = FALSE, "circuit_breaker_enabled" = FALSE, "source" = 'external', "source_id" = 0, "is_full_url" = FALSE, "priority" = 0, "supported_endpoints" = NULL, "tags" = NULL, "metadata" = NULL, "capacity_policy" = '{"enabled":true,"max_concurrency":5,"max_rpm":20}', "updated_at" = '{{timestamp}}' WHERE ("upstream"."id" = 3)`,
	},
	Columns: map[string][]string{
		"aiGatewayUpstreamsFields_7174696": {"id", "model_name", "auth_header", "provider", "health_check_enabled", "circuit_breaker_enabled", "source_id", "is_full_url", "priority", "supported_endpoints", "tags", "metadata", "capacity_policy", "created_at", "updated_at"},
		"aiGatewayUpstreamsFields_bf5991c": {"id", "llm_config_id", "url", "weight", "enabled", "model_name", "auth_header", "credential_version", "provider", "health_check_enabled", "circuit_breaker_enabled", "source", "source_id", "is_full_url", "priority", "supported_endpoints", "tags", "metadata", "capacity_policy", "created_at", "updated_at", "health_state__id", "health_state__upstream_id", "health_state__health_state", "health_state__last_check_at", "health_state__last_error", "health_state__consecutive_failures", "health_state__latency_ms", "health_state__metadata", "health_state__created_at", "health_state__updated_at", "circuit_state__id", "circuit_state__upstream_id", "circuit_state__circuit_state", "circuit_state__failure_count", "circuit_state__success_count", "circuit_state__last_state_change", "circuit_state__next_retry_at", "circuit_state__metadata", "circuit_state__created_at", "circuit_state__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/frontend_payload_with_queue_mode_persists_to_DB": {
			"default": `[
{"sql":"INSERT INTO \"llm_configs\" (\"id\", \"model_name\", \"official_name\", \"api_endpoint\", \"auth_header\", \"type\", \"enabled\", \"provider\", \"routing_policy\", \"metadata\", \"need_sensitive_check\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'capacity-e2e-model', DEFAULT, 'http://example.com/v1', 'none', 16, TRUE, '', '{\"strategy\":\"\"}', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"official_name\", \"metadata\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\"","columns":["id","official_name","metadata","repo_id","model_size_b","access_policy","rate_limit","created_at","updated_at"],"rows":[[1,"",null,null,{"float":0},"public",null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]]},
{"sql":"SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with( lower(COALESCE(NULLIF(btrim(''), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = 1), '')), lower(btrim(model))) ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(''))) DESC, id LIMIT 1","columns":["?column?"]},
{"sql":"INSERT INTO \"ai_gateway_upstreams\" (\"reasoning_config\", \"id\", \"llm_config_id\", \"url\", \"weight\", \"enabled\", \"model_name\", \"auth_header\", \"credential_version\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, 'http://upstream.example.com/v1', 1, TRUE, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, 'external', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"reasoning_config\", \"id\", \"model_name\", \"auth_header\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,false,false,0,false,0,null,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]],"columns_ref":"aiGatewayUpstreamsFields_7174696"},
{"rows":[[1,1,"http://upstream.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_7c7ab40","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"sql":"UPDATE \"ai_gateway_upstreams\" AS \"upstream\" SET \"reasoning_config\" = NULL, \"llm_config_id\" = 1, \"url\" = 'http://upstream.example.com/v1', \"weight\" = 1, \"enabled\" = TRUE, \"model_name\" = NULL, \"auth_header\" = NULL, \"credential_version\" = 1, \"provider\" = NULL, \"health_check_enabled\" = FALSE, \"circuit_breaker_enabled\" = FALSE, \"source\" = 'external', \"source_id\" = 0, \"is_full_url\" = FALSE, \"priority\" = 0, \"supported_endpoints\" = NULL, \"tags\" = NULL, \"metadata\" = NULL, \"capacity_policy\" = '{\"enabled\":true,\"max_concurrency\":5,\"max_queue_depth\":10,\"queue_wait_seconds\":30}', \"updated_at\" = '{{timestamp}}' WHERE (\"upstream\".\"id\" = 1)","affected":1},
{"rows":[[1,1,"http://upstream.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_concurrency\": 5, \"max_queue_depth\": 10, \"queue_wait_seconds\": 30}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.978198Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_7c7ab40","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"rows":[[1,1,"http://upstream.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_concurrency\": 5, \"max_queue_depth\": 10, \"queue_wait_seconds\": 30}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.978198Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_7c7ab40","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"sql":"SELECT \"llm_config\".\"id\", \"llm_config\".\"model_name\", \"llm_config\".\"official_name\", \"llm_config\".\"api_endpoint\", \"llm_config\".\"auth_header\", \"llm_config\".\"type\", \"llm_config\".\"enabled\", \"llm_config\".\"provider\", \"llm_config\".\"routing_policy\", \"llm_config\".\"metadata\", \"llm_config\".\"need_sensitive_check\", \"llm_config\".\"repo_id\", \"llm_config\".\"model_size_b\", \"llm_config\".\"access_policy\", \"llm_config\".\"rate_limit\", \"llm_config\".\"created_at\", \"llm_config\".\"updated_at\" FROM \"llm_configs\" AS \"llm_config\" WHERE (id = 1) LIMIT 1","columns":["id","model_name","official_name","api_endpoint","auth_header","type","enabled","provider","routing_policy","metadata","need_sensitive_check","repo_id","model_size_b","access_policy","rate_limit","created_at","updated_at"],"rows":[[1,"capacity-e2e-model","","http://example.com/v1","none",16,true,"",{"text":"{\"strategy\": \"\"}"},null,false,null,{"float":0},"public",null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]]},
{"sql":"SELECT \"upstream\".\"reasoning_config\", \"upstream\".\"id\", \"upstream\".\"llm_config_id\", \"upstream\".\"url\", \"upstream\".\"weight\", \"upstream\".\"enabled\", \"upstream\".\"model_name\", \"upstream\".\"auth_header\", \"upstream\".\"credential_version\", \"upstream\".\"provider\", \"upstream\".\"health_check_enabled\", \"upstream\".\"circuit_breaker_enabled\", \"upstream\".\"source\", \"upstream\".\"source_id\", \"upstream\".\"is_full_url\", \"upstream\".\"priority\", \"upstream\".\"supported_endpoints\", \"upstream\".\"tags\", \"upstream\".\"metadata\", \"upstream\".\"capacity_policy\", \"upstream\".\"created_at\", \"upstream\".\"updated_at\", \"health_state\".\"id\" AS \"health_state__id\", \"health_state\".\"upstream_id\" AS \"health_state__upstream_id\", \"health_state\".\"health_state\" AS \"health_state__health_state\", \"health_state\".\"last_check_at\" AS \"health_state__last_check_at\", \"health_state\".\"last_error\" AS \"health_state__last_error\", \"health_state\".\"consecutive_failures\" AS \"health_state__consecutive_failures\", \"health_state\".\"latency_ms\" AS \"health_state__latency_ms\", \"health_state\".\"metadata\" AS \"health_state__metadata\", \"health_state\".\"created_at\" AS \"health_state__created_at\", \"health_state\".\"updated_at\" AS \"health_state__updated_at\", \"circuit_state\".\"id\" AS \"circuit_state__id\", \"circuit_state\".\"upstream_id\" AS \"circuit_state__upstream_id\", \"circuit_state\".\"circuit_state\" AS \"circuit_state__circuit_state\", \"circuit_state\".\"failure_count\" AS \"circuit_state__failure_count\", \"circuit_state\".\"success_count\" AS \"circuit_state__success_count\", \"circuit_state\".\"last_state_change\" AS \"circuit_state__last_state_change\", \"circuit_state\".\"next_retry_at\" AS \"circuit_state__next_retry_at\", \"circuit_state\".\"metadata\" AS \"circuit_state__metadata\", \"circuit_state\".\"created_at\" AS \"circuit_state__created_at\", \"circuit_state\".\"updated_at\" AS \"circuit_state__updated_at\" FROM \"ai_gateway_upstreams\" AS \"upstream\" LEFT JOIN \"ai_gateway_upstream_health_states\" AS \"health_state\" ON (\"health_state\".\"upstream_id\" = \"upstream\".\"id\") LEFT JOIN \"ai_gateway_upstream_circuit_states\" AS \"circuit_state\" ON (\"circuit_state\".\"upstream_id\" = \"upstream\".\"id\") WHERE (\"upstream\".\"llm_config_id\" IN (1))","rows":[[1,1,"http://upstream.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_concurrency\": 5, \"max_queue_depth\": 10, \"queue_wait_seconds\": 30}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.978198Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"aiGatewayUpstreamsFields_bf5991c"}
]`,
		},
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/rate_mode_policy_with_queue_fields_zero_is_accepted": {
			"default": `[
{"sql":"INSERT INTO \"llm_configs\" (\"id\", \"model_name\", \"official_name\", \"api_endpoint\", \"auth_header\", \"type\", \"enabled\", \"provider\", \"routing_policy\", \"metadata\", \"need_sensitive_check\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'capacity-e2e-model', DEFAULT, 'http://example.com/v1', 'none', 16, TRUE, '', '{\"strategy\":\"\"}', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"official_name\", \"metadata\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\"","columns":["id","official_name","metadata","repo_id","model_size_b","access_policy","rate_limit","created_at","updated_at"],"rows":[[1,"",null,null,{"float":0},"public",null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]]},
{"sql":"SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with( lower(COALESCE(NULLIF(btrim(''), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = 1), '')), lower(btrim(model))) ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(''))) DESC, id LIMIT 1","columns":["?column?"]},
{"sql":"INSERT INTO \"ai_gateway_upstreams\" (\"reasoning_config\", \"id\", \"llm_config_id\", \"url\", \"weight\", \"enabled\", \"model_name\", \"auth_header\", \"credential_version\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, 'http://upstream.example.com/v1', 1, TRUE, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, 'external', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{\"enabled\":true,\"max_concurrency\":5,\"max_queue_depth\":10,\"queue_wait_seconds\":30}', DEFAULT, DEFAULT) RETURNING \"reasoning_config\", \"id\", \"model_name\", \"auth_header\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,false,false,0,false,0,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]],"columns":["id","model_name","auth_header","provider","health_check_enabled","circuit_breaker_enabled","source_id","is_full_url","priority","supported_endpoints","tags","metadata","created_at","updated_at"]},
{"rows":[[1,1,"http://upstream.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_concurrency\": 5, \"max_queue_depth\": 10, \"queue_wait_seconds\": 30}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.978198Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_7c7ab40","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"sql":"UPDATE \"ai_gateway_upstreams\" AS \"upstream\" SET \"reasoning_config\" = NULL, \"llm_config_id\" = 1, \"url\" = 'http://upstream.example.com/v1', \"weight\" = 1, \"enabled\" = TRUE, \"model_name\" = NULL, \"auth_header\" = NULL, \"credential_version\" = 1, \"provider\" = NULL, \"health_check_enabled\" = FALSE, \"circuit_breaker_enabled\" = FALSE, \"source\" = 'external', \"source_id\" = 0, \"is_full_url\" = FALSE, \"priority\" = 0, \"supported_endpoints\" = NULL, \"tags\" = NULL, \"metadata\" = NULL, \"capacity_policy\" = '{\"enabled\":true,\"max_concurrency\":8,\"max_rpm\":10}', \"updated_at\" = '{{timestamp}}' WHERE (\"upstream\".\"id\" = 1)","affected":1},
{"rows":[[1,1,"http://upstream.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 10, \"max_concurrency\": 8}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.980507Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_7c7ab40","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"rows":[[1,1,"http://upstream.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 10, \"max_concurrency\": 8}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.980507Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_7c7ab40","columns_ref":"aiGatewayUpstreamsFields_bf5991c"}
]`,
		},
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/enabled_policy_with_all_limits_unset_is_rejected_(mode_must_be_explicit)": {
			"default": `[
{"sql":"INSERT INTO \"llm_configs\" (\"id\", \"model_name\", \"official_name\", \"api_endpoint\", \"auth_header\", \"type\", \"enabled\", \"provider\", \"routing_policy\", \"metadata\", \"need_sensitive_check\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'capacity-e2e-model', DEFAULT, 'http://example.com/v1', 'none', 16, TRUE, '', '{\"strategy\":\"\"}', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"official_name\", \"metadata\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\"","columns":["id","official_name","metadata","repo_id","model_size_b","access_policy","rate_limit","created_at","updated_at"],"rows":[[1,"",null,null,{"float":0},"public",null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]]},
{"sql":"SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with( lower(COALESCE(NULLIF(btrim(''), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = 1), '')), lower(btrim(model))) ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(''))) DESC, id LIMIT 1","columns":["?column?"]},
{"sql":"INSERT INTO \"ai_gateway_upstreams\" (\"reasoning_config\", \"id\", \"llm_config_id\", \"url\", \"weight\", \"enabled\", \"model_name\", \"auth_header\", \"credential_version\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, 'http://upstream.example.com/v1', 1, TRUE, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, 'external', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{\"enabled\":true,\"max_concurrency\":8,\"max_rpm\":10}', DEFAULT, DEFAULT) RETURNING \"reasoning_config\", \"id\", \"model_name\", \"auth_header\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,false,false,0,false,0,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]],"columns":["id","model_name","auth_header","provider","health_check_enabled","circuit_breaker_enabled","source_id","is_full_url","priority","supported_endpoints","tags","metadata","created_at","updated_at"]},
{"sql":"SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with( lower(COALESCE(NULLIF(btrim(''), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = 1), '')), lower(btrim(model))) ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(''))) DESC, id LIMIT 1","columns":["?column?"]},
{"sql":"INSERT INTO \"ai_gateway_upstreams\" (\"reasoning_config\", \"id\", \"llm_config_id\", \"url\", \"weight\", \"enabled\", \"model_name\", \"auth_header\", \"credential_version\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, 'http://allzero.example.com/v1', 1, TRUE, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, 'external', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"reasoning_config\", \"id\", \"model_name\", \"auth_header\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\"","rows":[[2,null,null,null,false,false,0,false,0,null,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]],"columns_ref":"aiGatewayUpstreamsFields_7174696"},
{"sql":"SELECT \"upstream\".\"reasoning_config\", \"upstream\".\"id\", \"upstream\".\"llm_config_id\", \"upstream\".\"url\", \"upstream\".\"weight\", \"upstream\".\"enabled\", \"upstream\".\"model_name\", \"upstream\".\"auth_header\", \"upstream\".\"credential_version\", \"upstream\".\"provider\", \"upstream\".\"health_check_enabled\", \"upstream\".\"circuit_breaker_enabled\", \"upstream\".\"source\", \"upstream\".\"source_id\", \"upstream\".\"is_full_url\", \"upstream\".\"priority\", \"upstream\".\"supported_endpoints\", \"upstream\".\"tags\", \"upstream\".\"metadata\", \"upstream\".\"capacity_policy\", \"upstream\".\"created_at\", \"upstream\".\"updated_at\", \"health_state\".\"id\" AS \"health_state__id\", \"health_state\".\"upstream_id\" AS \"health_state__upstream_id\", \"health_state\".\"health_state\" AS \"health_state__health_state\", \"health_state\".\"last_check_at\" AS \"health_state__last_check_at\", \"health_state\".\"last_error\" AS \"health_state__last_error\", \"health_state\".\"consecutive_failures\" AS \"health_state__consecutive_failures\", \"health_state\".\"latency_ms\" AS \"health_state__latency_ms\", \"health_state\".\"metadata\" AS \"health_state__metadata\", \"health_state\".\"created_at\" AS \"health_state__created_at\", \"health_state\".\"updated_at\" AS \"health_state__updated_at\", \"circuit_state\".\"id\" AS \"circuit_state__id\", \"circuit_state\".\"upstream_id\" AS \"circuit_state__upstream_id\", \"circuit_state\".\"circuit_state\" AS \"circuit_state__circuit_state\", \"circuit_state\".\"failure_count\" AS \"circuit_state__failure_count\", \"circuit_state\".\"success_count\" AS \"circuit_state__success_count\", \"circuit_state\".\"last_state_change\" AS \"circuit_state__last_state_change\", \"circuit_state\".\"next_retry_at\" AS \"circuit_state__next_retry_at\", \"circuit_state\".\"metadata\" AS \"circuit_state__metadata\", \"circuit_state\".\"created_at\" AS \"circuit_state__created_at\", \"circuit_state\".\"updated_at\" AS \"circuit_state__updated_at\" FROM \"ai_gateway_upstreams\" AS \"upstream\" LEFT JOIN \"ai_gateway_upstream_health_states\" AS \"health_state\" ON (\"health_state\".\"upstream_id\" = \"upstream\".\"id\") LEFT JOIN \"ai_gateway_upstream_circuit_states\" AS \"circuit_state\" ON (\"circuit_state\".\"upstream_id\" = \"upstream\".\"id\") WHERE (upstream.id = 2)","rows":[[2,1,"http://allzero.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"aiGatewayUpstreamsFields_bf5991c"}
]`,
		},
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/half-configured_queue_is_rejected": {
			"default": `[
{"sql":"INSERT INTO \"llm_configs\" (\"id\", \"model_name\", \"official_name\", \"api_endpoint\", \"auth_header\", \"type\", \"enabled\", \"provider\", \"routing_policy\", \"metadata\", \"need_sensitive_check\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'capacity-e2e-model', DEFAULT, 'http://example.com/v1', 'none', 16, TRUE, '', '{\"strategy\":\"\"}', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"official_name\", \"metadata\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\"","columns":["id","official_name","metadata","repo_id","model_size_b","access_policy","rate_limit","created_at","updated_at"],"rows":[[1,"",null,null,{"float":0},"public",null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]]},
{"sql":"SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with( lower(COALESCE(NULLIF(btrim(''), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = 1), '')), lower(btrim(model))) ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(''))) DESC, id LIMIT 1","columns":["?column?"]},
{"sql":"INSERT INTO \"ai_gateway_upstreams\" (\"reasoning_config\", \"id\", \"llm_config_id\", \"url\", \"weight\", \"enabled\", \"model_name\", \"auth_header\", \"credential_version\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, 'http://upstream.example.com/v1', 1, TRUE, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, 'external', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{\"enabled\":true,\"max_concurrency\":8,\"max_rpm\":10}', DEFAULT, DEFAULT) RETURNING \"reasoning_config\", \"id\", \"model_name\", \"auth_header\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,false,false,0,false,0,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]],"columns":["id","model_name","auth_header","provider","health_check_enabled","circuit_breaker_enabled","source_id","is_full_url","priority","supported_endpoints","tags","metadata","created_at","updated_at"]},
{"rows":[[1,1,"http://upstream.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 10, \"max_concurrency\": 8}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.980507Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_7c7ab40","columns_ref":"aiGatewayUpstreamsFields_bf5991c"}
]`,
		},
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/queue_mode_with_rate_limits_is_rejected": {
			"default": `[
{"sql":"INSERT INTO \"llm_configs\" (\"id\", \"model_name\", \"official_name\", \"api_endpoint\", \"auth_header\", \"type\", \"enabled\", \"provider\", \"routing_policy\", \"metadata\", \"need_sensitive_check\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'capacity-e2e-model', DEFAULT, 'http://example.com/v1', 'none', 16, TRUE, '', '{\"strategy\":\"\"}', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"official_name\", \"metadata\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\"","columns":["id","official_name","metadata","repo_id","model_size_b","access_policy","rate_limit","created_at","updated_at"],"rows":[[1,"",null,null,{"float":0},"public",null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]]},
{"sql":"SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with( lower(COALESCE(NULLIF(btrim(''), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = 1), '')), lower(btrim(model))) ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(''))) DESC, id LIMIT 1","columns":["?column?"]},
{"sql":"INSERT INTO \"ai_gateway_upstreams\" (\"reasoning_config\", \"id\", \"llm_config_id\", \"url\", \"weight\", \"enabled\", \"model_name\", \"auth_header\", \"credential_version\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, 'http://upstream.example.com/v1', 1, TRUE, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, 'external', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{\"enabled\":true,\"max_concurrency\":8,\"max_rpm\":10}', DEFAULT, DEFAULT) RETURNING \"reasoning_config\", \"id\", \"model_name\", \"auth_header\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,false,false,0,false,0,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]],"columns":["id","model_name","auth_header","provider","health_check_enabled","circuit_breaker_enabled","source_id","is_full_url","priority","supported_endpoints","tags","metadata","created_at","updated_at"]},
{"rows":[[1,1,"http://upstream.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 10, \"max_concurrency\": 8}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.980507Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_7c7ab40","columns_ref":"aiGatewayUpstreamsFields_bf5991c"}
]`,
		},
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/negative_limits_are_rejected": {
			"default": `[
{"sql":"INSERT INTO \"llm_configs\" (\"id\", \"model_name\", \"official_name\", \"api_endpoint\", \"auth_header\", \"type\", \"enabled\", \"provider\", \"routing_policy\", \"metadata\", \"need_sensitive_check\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'capacity-e2e-model', DEFAULT, 'http://example.com/v1', 'none', 16, TRUE, '', '{\"strategy\":\"\"}', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"official_name\", \"metadata\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\"","columns":["id","official_name","metadata","repo_id","model_size_b","access_policy","rate_limit","created_at","updated_at"],"rows":[[1,"",null,null,{"float":0},"public",null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]]},
{"sql":"SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with( lower(COALESCE(NULLIF(btrim(''), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = 1), '')), lower(btrim(model))) ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(''))) DESC, id LIMIT 1","columns":["?column?"]},
{"sql":"INSERT INTO \"ai_gateway_upstreams\" (\"reasoning_config\", \"id\", \"llm_config_id\", \"url\", \"weight\", \"enabled\", \"model_name\", \"auth_header\", \"credential_version\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, 'http://upstream.example.com/v1', 1, TRUE, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, 'external', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{\"enabled\":true,\"max_concurrency\":8,\"max_rpm\":10}', DEFAULT, DEFAULT) RETURNING \"reasoning_config\", \"id\", \"model_name\", \"auth_header\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,false,false,0,false,0,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]],"columns":["id","model_name","auth_header","provider","health_check_enabled","circuit_breaker_enabled","source_id","is_full_url","priority","supported_endpoints","tags","metadata","created_at","updated_at"]},
{"rows":[[1,1,"http://upstream.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 10, \"max_concurrency\": 8}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.980507Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_7c7ab40","columns_ref":"aiGatewayUpstreamsFields_bf5991c"}
]`,
		},
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/capacity_policy_omitted_keeps_stored_policy": {
			"default": `[
{"sql":"INSERT INTO \"llm_configs\" (\"id\", \"model_name\", \"official_name\", \"api_endpoint\", \"auth_header\", \"type\", \"enabled\", \"provider\", \"routing_policy\", \"metadata\", \"need_sensitive_check\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'capacity-e2e-model', DEFAULT, 'http://example.com/v1', 'none', 16, TRUE, '', '{\"strategy\":\"\"}', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"official_name\", \"metadata\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\"","columns":["id","official_name","metadata","repo_id","model_size_b","access_policy","rate_limit","created_at","updated_at"],"rows":[[1,"",null,null,{"float":0},"public",null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]]},
{"sql":"SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with( lower(COALESCE(NULLIF(btrim(''), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = 1), '')), lower(btrim(model))) ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(''))) DESC, id LIMIT 1","columns":["?column?"]},
{"sql":"INSERT INTO \"ai_gateway_upstreams\" (\"reasoning_config\", \"id\", \"llm_config_id\", \"url\", \"weight\", \"enabled\", \"model_name\", \"auth_header\", \"credential_version\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, 'http://upstream.example.com/v1', 1, TRUE, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, 'external', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{\"enabled\":true,\"max_concurrency\":8,\"max_rpm\":10}', DEFAULT, DEFAULT) RETURNING \"reasoning_config\", \"id\", \"model_name\", \"auth_header\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,false,false,0,false,0,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]],"columns":["id","model_name","auth_header","provider","health_check_enabled","circuit_breaker_enabled","source_id","is_full_url","priority","supported_endpoints","tags","metadata","created_at","updated_at"]},
{"rows":[[1,1,"http://upstream.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 10, \"max_concurrency\": 8}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.980507Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_7c7ab40","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"sql":"UPDATE \"ai_gateway_upstreams\" AS \"upstream\" SET \"reasoning_config\" = NULL, \"llm_config_id\" = 1, \"url\" = 'http://upstream.example.com/v1', \"weight\" = 2, \"enabled\" = TRUE, \"model_name\" = NULL, \"auth_header\" = NULL, \"credential_version\" = 1, \"provider\" = NULL, \"health_check_enabled\" = FALSE, \"circuit_breaker_enabled\" = FALSE, \"source\" = 'external', \"source_id\" = 0, \"is_full_url\" = FALSE, \"priority\" = 0, \"supported_endpoints\" = NULL, \"tags\" = NULL, \"metadata\" = NULL, \"capacity_policy\" = '{\"enabled\":true,\"max_concurrency\":8,\"max_rpm\":10}', \"updated_at\" = '{{timestamp}}' WHERE (\"upstream\".\"id\" = 1)","affected":1},
{"rows":[[1,1,"http://upstream.example.com/v1",2,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 10, \"max_concurrency\": 8}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.982755Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_7c7ab40","columns_ref":"aiGatewayUpstreamsFields_bf5991c"}
]`,
		},
		"TestLLMServiceComponent_UpdateUpstream_CapacityPolicy_DBPersistence/HTTP_update_semantics:_null_keeps,_toggle_preserves_limits": {
			"default": `[
{"sql":"INSERT INTO \"llm_configs\" (\"id\", \"model_name\", \"official_name\", \"api_endpoint\", \"auth_header\", \"type\", \"enabled\", \"provider\", \"routing_policy\", \"metadata\", \"need_sensitive_check\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'capacity-e2e-model', DEFAULT, 'http://example.com/v1', 'none', 16, TRUE, '', '{\"strategy\":\"\"}', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"official_name\", \"metadata\", \"repo_id\", \"model_size_b\", \"access_policy\", \"rate_limit\", \"created_at\", \"updated_at\"","columns":["id","official_name","metadata","repo_id","model_size_b","access_policy","rate_limit","created_at","updated_at"],"rows":[[1,"",null,null,{"float":0},"public",null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]]},
{"sql":"SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with( lower(COALESCE(NULLIF(btrim(''), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = 1), '')), lower(btrim(model))) ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(''))) DESC, id LIMIT 1","columns":["?column?"]},
{"sql":"INSERT INTO \"ai_gateway_upstreams\" (\"reasoning_config\", \"id\", \"llm_config_id\", \"url\", \"weight\", \"enabled\", \"model_name\", \"auth_header\", \"credential_version\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, 'http://upstream.example.com/v1', 1, TRUE, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, 'external', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '{\"enabled\":true,\"max_concurrency\":8,\"max_rpm\":10}', DEFAULT, DEFAULT) RETURNING \"reasoning_config\", \"id\", \"model_name\", \"auth_header\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,false,false,0,false,0,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]],"columns":["id","model_name","auth_header","provider","health_check_enabled","circuit_breaker_enabled","source_id","is_full_url","priority","supported_endpoints","tags","metadata","created_at","updated_at"]},
{"sql":"SELECT profile - 'provider' - 'model' FROM aigateway_reasoning_profiles WHERE jsonb_typeof(profile) = 'object' AND btrim(model) <> '' AND starts_with( lower(COALESCE(NULLIF(btrim(''), ''), (SELECT btrim(model_name) FROM llm_configs WHERE id = 1), '')), lower(btrim(model))) ORDER BY length(btrim(model)) DESC, (lower(btrim(provider)) = lower(btrim(''))) DESC, id LIMIT 1","columns":["?column?"]},
{"sql":"INSERT INTO \"ai_gateway_upstreams\" (\"reasoning_config\", \"id\", \"llm_config_id\", \"url\", \"weight\", \"enabled\", \"model_name\", \"auth_header\", \"credential_version\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\") VALUES (DEFAULT, DEFAULT, 1, 'http://toggle.example.com/v1', 1, TRUE, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT, 'external', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"reasoning_config\", \"id\", \"model_name\", \"auth_header\", \"provider\", \"health_check_enabled\", \"circuit_breaker_enabled\", \"source_id\", \"is_full_url\", \"priority\", \"supported_endpoints\", \"tags\", \"metadata\", \"capacity_policy\", \"created_at\", \"updated_at\"","rows":[[3,null,null,null,false,false,0,false,0,null,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"}]],"columns_ref":"aiGatewayUpstreamsFields_7174696"},
{"rows":[[3,1,"http://toggle.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,null,{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.973751Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_e094a81","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"affected":1,"sql_ref":"updateAiGatewayUpstreams_ade3526"},
{"rows":[[3,1,"http://toggle.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 20, \"max_concurrency\": 5}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.983737Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_e094a81","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"rows":[[3,1,"http://toggle.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 20, \"max_concurrency\": 5}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.983737Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_e094a81","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"affected":1,"sql_ref":"updateAiGatewayUpstreams_ade3526"},
{"rows":[[3,1,"http://toggle.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 20, \"max_concurrency\": 5}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.984471Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_e094a81","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"rows":[[3,1,"http://toggle.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 20, \"max_concurrency\": 5}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.984471Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_e094a81","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"sql":"UPDATE \"ai_gateway_upstreams\" AS \"upstream\" SET \"reasoning_config\" = NULL, \"llm_config_id\" = 1, \"url\" = 'http://toggle.example.com/v1', \"weight\" = 1, \"enabled\" = TRUE, \"model_name\" = NULL, \"auth_header\" = NULL, \"credential_version\" = 1, \"provider\" = NULL, \"health_check_enabled\" = FALSE, \"circuit_breaker_enabled\" = FALSE, \"source\" = 'external', \"source_id\" = 0, \"is_full_url\" = FALSE, \"priority\" = 0, \"supported_endpoints\" = NULL, \"tags\" = NULL, \"metadata\" = NULL, \"capacity_policy\" = '{\"enabled\":false,\"max_concurrency\":5,\"max_rpm\":20}', \"updated_at\" = '{{timestamp}}' WHERE (\"upstream\".\"id\" = 3)","affected":1},
{"rows":[[3,1,"http://toggle.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": false, \"max_rpm\": 20, \"max_concurrency\": 5}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.985177Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_e094a81","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"rows":[[3,1,"http://toggle.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": false, \"max_rpm\": 20, \"max_concurrency\": 5}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.985177Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_e094a81","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"rows":[[3,1,"http://toggle.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": false, \"max_rpm\": 20, \"max_concurrency\": 5}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.985177Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_e094a81","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"affected":1,"sql_ref":"updateAiGatewayUpstreams_ade3526"},
{"rows":[[3,1,"http://toggle.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 20, \"max_concurrency\": 5}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.986179Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_e094a81","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"rows":[[3,1,"http://toggle.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_rpm\": 20, \"max_concurrency\": 5}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.986179Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_e094a81","columns_ref":"aiGatewayUpstreamsFields_bf5991c"},
{"sql":"UPDATE \"ai_gateway_upstreams\" AS \"upstream\" SET \"reasoning_config\" = NULL, \"llm_config_id\" = 1, \"url\" = 'http://toggle.example.com/v1', \"weight\" = 1, \"enabled\" = TRUE, \"model_name\" = NULL, \"auth_header\" = NULL, \"credential_version\" = 1, \"provider\" = NULL, \"health_check_enabled\" = FALSE, \"circuit_breaker_enabled\" = FALSE, \"source\" = 'external', \"source_id\" = 0, \"is_full_url\" = FALSE, \"priority\" = 0, \"supported_endpoints\" = NULL, \"tags\" = NULL, \"metadata\" = NULL, \"capacity_policy\" = '{\"enabled\":true,\"max_concurrency\":9,\"max_queue_depth\":7,\"queue_wait_seconds\":25}', \"updated_at\" = '{{timestamp}}' WHERE (\"upstream\".\"id\" = 3)","affected":1},
{"rows":[[3,1,"http://toggle.example.com/v1",1,true,null,null,1,null,false,false,"external",0,false,0,null,null,null,{"text":"{\"enabled\": true, \"max_concurrency\": 9, \"max_queue_depth\": 7, \"queue_wait_seconds\": 25}"},{"time":"2026-11-04T17:38:09.973751Z"},{"time":"2026-11-04T17:38:09.987187Z"},null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAiGatewayUpstreams_e094a81","columns_ref":"aiGatewayUpstreamsFields_bf5991c"}
]`,
		},
	},
})
