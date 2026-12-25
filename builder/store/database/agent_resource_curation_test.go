package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestAgentResourceCurationStore_UpsertFields(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentResourceCuration)
	ctx := context.TODO()

	store := database.NewAgentResourceCurationStoreWithDB(db)

	// No row yet: GetByEntity returns nil, nil
	curation, err := store.GetByEntity(ctx, "agent_instance", "1")
	require.NoError(t, err)
	require.Nil(t, curation)

	// Insert with only recommended set
	recommended := true
	err = store.UpsertFields(ctx, "agent_instance", "1", database.AgentResourceCurationFields{Recommended: &recommended})
	require.NoError(t, err)

	curation, err = store.GetByEntity(ctx, "agent_instance", "1")
	require.NoError(t, err)
	require.NotNil(t, curation)
	require.True(t, curation.Recommended)
	require.False(t, curation.Unlisted)
	require.Equal(t, int64(0), curation.Weight)

	// Upsert unlisted only: recommended is preserved
	unlisted := true
	err = store.UpsertFields(ctx, "agent_instance", "1", database.AgentResourceCurationFields{Unlisted: &unlisted})
	require.NoError(t, err)

	curation, err = store.GetByEntity(ctx, "agent_instance", "1")
	require.NoError(t, err)
	require.True(t, curation.Recommended)
	require.True(t, curation.Unlisted)

	// Numeric-looking IDs are normalized ("01" -> "1")
	err = store.UpsertFields(ctx, "agent_instance", "01", database.AgentResourceCurationFields{})
	require.NoError(t, err)
	curation, err = store.GetByEntity(ctx, "agent_instance", "1")
	require.NoError(t, err)
	require.NotNil(t, curation)
}

func TestAgentResourceCurationStore_BatchUpsertWeights(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentResourceCuration)

	ctx := context.TODO()

	store := database.NewAgentResourceCurationStoreWithDB(db)

	// Empty map is a no-op
	require.NoError(t, store.BatchUpsertWeights(ctx, "agent_instance", map[string]int64{}))

	// Seed a row with recommended set, then batch-update weights
	recommended := true
	require.NoError(t, store.UpsertFields(ctx, "agent_instance", "1", database.AgentResourceCurationFields{Recommended: &recommended}))

	err := store.BatchUpsertWeights(ctx, "agent_instance", map[string]int64{"1": 30, "2": 20, "3": 10})
	require.NoError(t, err)

	curation, err := store.GetByEntity(ctx, "agent_instance", "1")
	require.NoError(t, err)
	require.Equal(t, int64(30), curation.Weight)
	// Batch weight upsert must not clobber other fields
	require.True(t, curation.Recommended)

	curation, err = store.GetByEntity(ctx, "agent_instance", "2")
	require.NoError(t, err)
	require.Equal(t, int64(20), curation.Weight)
	require.False(t, curation.Recommended)
}

func TestAgentResourceCurationStore_Delete(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentResourceCuration)
	ctx := context.TODO()

	store := database.NewAgentResourceCurationStoreWithDB(db)

	recommended := true
	require.NoError(t, store.UpsertFields(ctx, "agent_instance", "1", database.AgentResourceCurationFields{Recommended: &recommended}))
	require.NoError(t, store.UpsertFields(ctx, "agent_instance", "2", database.AgentResourceCurationFields{Recommended: &recommended}))
	require.NoError(t, store.UpsertFields(ctx, "agent_template", "1", database.AgentResourceCurationFields{Recommended: &recommended}))

	// DeleteByEntity removes only the matching row
	require.NoError(t, store.DeleteByEntity(ctx, "agent_instance", "1"))
	curation, err := store.GetByEntity(ctx, "agent_instance", "1")
	require.NoError(t, err)
	require.Nil(t, curation)
	curation, err = store.GetByEntity(ctx, "agent_instance", "2")
	require.NoError(t, err)
	require.NotNil(t, curation)

	// DeleteAll with a type removes only that type
	require.NoError(t, store.DeleteAll(ctx, "agent_instance"))
	curation, err = store.GetByEntity(ctx, "agent_instance", "2")
	require.NoError(t, err)
	require.Nil(t, curation)
	curation, err = store.GetByEntity(ctx, "agent_template", "1")
	require.NoError(t, err)
	require.NotNil(t, curation)

	// DeleteAll with empty type resets everything
	require.NoError(t, store.DeleteAll(ctx, ""))
	curation, err = store.GetByEntity(ctx, "agent_template", "1")
	require.NoError(t, err)
	require.Nil(t, curation)
}

// sqlFixturesAgentResourceCuration shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAgentResourceCuration = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertAgentResourceCurations_bc2e227": `INSERT INTO "agent_resource_curations" AS "agent_resource_curation" ("id", "entity_type", "entity_id", "weight", "recommended", "unlisted", "created_at", "updated_at") VALUES (DEFAULT, 'agent_instance', '1', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET recommended = EXCLUDED.recommended, updated_at = NOW() RETURNING "id", "weight", "unlisted", "created_at", "updated_at"`,
		"selectAgentResourceCurations_4caa93c": `SELECT "agent_resource_curation"."id", "agent_resource_curation"."entity_type", "agent_resource_curation"."entity_id", "agent_resource_curation"."weight", "agent_resource_curation"."recommended", "agent_resource_curation"."unlisted", "agent_resource_curation"."created_at", "agent_resource_curation"."updated_at" FROM "agent_resource_curations" AS "agent_resource_curation" WHERE (entity_type = 'agent_instance') AND (entity_id = '1')`,
		"selectAgentResourceCurations_c70dfeb": `SELECT "agent_resource_curation"."id", "agent_resource_curation"."entity_type", "agent_resource_curation"."entity_id", "agent_resource_curation"."weight", "agent_resource_curation"."recommended", "agent_resource_curation"."unlisted", "agent_resource_curation"."created_at", "agent_resource_curation"."updated_at" FROM "agent_resource_curations" AS "agent_resource_curation" WHERE (entity_type = 'agent_instance') AND (entity_id = '2')`,
		"selectAgentResourceCurations_824a8ed": `SELECT "agent_resource_curation"."id", "agent_resource_curation"."entity_type", "agent_resource_curation"."entity_id", "agent_resource_curation"."weight", "agent_resource_curation"."recommended", "agent_resource_curation"."unlisted", "agent_resource_curation"."created_at", "agent_resource_curation"."updated_at" FROM "agent_resource_curations" AS "agent_resource_curation" WHERE (entity_type = 'agent_template') AND (entity_id = '1')`,
	},
	Columns: map[string][]string{
		"agentResourceCurationsFields_bef6886": {"id", "entity_type", "entity_id", "weight", "recommended", "unlisted", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAgentResourceCurationStore_Delete": {
			"default": `[
{"columns":["id","weight","unlisted","created_at","updated_at"],"rows":[[8,0,false,{"time":"2026-11-04T17:18:40.268188Z"},{"time":"2026-11-04T17:18:40.268188Z"}]],"sql_ref":"insertAgentResourceCurations_bc2e227"},
{"sql":"INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '2', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET recommended = EXCLUDED.recommended, updated_at = NOW() RETURNING \"id\", \"weight\", \"unlisted\", \"created_at\", \"updated_at\"","columns":["id","weight","unlisted","created_at","updated_at"],"rows":[[9,0,false,{"time":"2026-11-04T17:18:40.268188Z"},{"time":"2026-11-04T17:18:40.268188Z"}]]},
{"sql":"INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_template', '1', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET recommended = EXCLUDED.recommended, updated_at = NOW() RETURNING \"id\", \"weight\", \"unlisted\", \"created_at\", \"updated_at\"","columns":["id","weight","unlisted","created_at","updated_at"],"rows":[[10,0,false,{"time":"2026-11-04T17:18:40.268188Z"},{"time":"2026-11-04T17:18:40.268188Z"}]]},
{"sql":"DELETE FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (entity_type = 'agent_instance') AND (entity_id = '1')","affected":1},
{"sql_ref":"selectAgentResourceCurations_4caa93c","columns_ref":"agentResourceCurationsFields_bef6886"},
{"rows":[[9,"agent_instance","2",0,true,false,{"time":"2026-11-04T17:18:40.268188Z"},{"time":"2026-11-04T17:18:40.268188Z"}]],"sql_ref":"selectAgentResourceCurations_c70dfeb","columns_ref":"agentResourceCurationsFields_bef6886"},
{"sql":"DELETE FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (1 = 1) AND (entity_type = 'agent_instance')","affected":1},
{"sql_ref":"selectAgentResourceCurations_c70dfeb","columns_ref":"agentResourceCurationsFields_bef6886"},
{"rows":[[10,"agent_template","1",0,true,false,{"time":"2026-11-04T17:18:40.268188Z"},{"time":"2026-11-04T17:18:40.268188Z"}]],"sql_ref":"selectAgentResourceCurations_824a8ed","columns_ref":"agentResourceCurationsFields_bef6886"},
{"sql":"DELETE FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (1 = 1)","affected":1},
{"sql_ref":"selectAgentResourceCurations_824a8ed","columns_ref":"agentResourceCurationsFields_bef6886"}
]`,
		},
		"TestAgentResourceCurationStore_UpsertFields": {
			"default": `[
{"sql_ref":"selectAgentResourceCurations_4caa93c","columns_ref":"agentResourceCurationsFields_bef6886"},
{"columns":["id","weight","unlisted","created_at","updated_at"],"rows":[[1,0,false,{"time":"2026-11-04T17:18:40.212486Z"},{"time":"2026-11-04T17:18:40.212486Z"}]],"sql_ref":"insertAgentResourceCurations_bc2e227"},
{"rows":[[1,"agent_instance","1",0,true,false,{"time":"2026-11-04T17:18:40.212486Z"},{"time":"2026-11-04T17:18:40.212486Z"}]],"sql_ref":"selectAgentResourceCurations_4caa93c","columns_ref":"agentResourceCurationsFields_bef6886"},
{"sql":"INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '1', DEFAULT, DEFAULT, TRUE, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET unlisted = EXCLUDED.unlisted, updated_at = NOW() RETURNING \"id\", \"weight\", \"recommended\", \"created_at\", \"updated_at\"","columns":["id","weight","recommended","created_at","updated_at"],"rows":[[1,0,true,{"time":"2026-11-04T17:18:40.212486Z"},{"time":"2026-11-04T17:18:40.212486Z"}]]},
{"rows":[[1,"agent_instance","1",0,true,true,{"time":"2026-11-04T17:18:40.212486Z"},{"time":"2026-11-04T17:18:40.212486Z"}]],"sql_ref":"selectAgentResourceCurations_4caa93c","columns_ref":"agentResourceCurationsFields_bef6886"},
{"sql":"INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET updated_at = NOW() RETURNING \"id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\"","columns":["id","weight","recommended","unlisted","created_at","updated_at"],"rows":[[1,0,true,true,{"time":"2026-11-04T17:18:40.212486Z"},{"time":"2026-11-04T17:18:40.212486Z"}]]},
{"rows":[[1,"agent_instance","1",0,true,true,{"time":"2026-11-04T17:18:40.212486Z"},{"time":"2026-11-04T17:18:40.212486Z"}]],"sql_ref":"selectAgentResourceCurations_4caa93c","columns_ref":"agentResourceCurationsFields_bef6886"}
]`,
		},
		"TestAgentResourceCurationStore_BatchUpsertWeights": {
			"default": `[
{"columns":["id","weight","unlisted","created_at","updated_at"],"rows":[[6,0,false,{"time":"2026-11-04T17:38:13.326966Z"},{"time":"2026-11-04T17:38:13.326966Z"}]],"sql_ref":"insertAgentResourceCurations_bc2e227"},
{"sql":"INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '1', 30, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '2', 20, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '3', 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET weight = EXCLUDED.weight, updated_at = NOW() RETURNING \"id\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\"","alternates":["INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '1', 30, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '3', 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '2', 20, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET weight = EXCLUDED.weight, updated_at = NOW() RETURNING \"id\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\"","INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '2', 20, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '1', 30, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '3', 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET weight = EXCLUDED.weight, updated_at = NOW() RETURNING \"id\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\"","INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '2', 20, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '3', 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '1', 30, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET weight = EXCLUDED.weight, updated_at = NOW() RETURNING \"id\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\"","INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '3', 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '1', 30, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '2', 20, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET weight = EXCLUDED.weight, updated_at = NOW() RETURNING \"id\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\"","INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '3', 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '2', 20, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '1', 30, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET weight = EXCLUDED.weight, updated_at = NOW() RETURNING \"id\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\""],"columns":["id","recommended","unlisted","created_at","updated_at"],"rows":[
  [6,true,false,{"time":"2026-11-04T17:38:13.326966Z"},{"time":"2026-11-04T17:38:13.326966Z"}],
  [8,false,false,{"time":"2026-11-04T17:38:13.326966Z"},{"time":"2026-11-04T17:38:13.326966Z"}],
  [9,false,false,{"time":"2026-11-04T17:38:13.326966Z"},{"time":"2026-11-04T17:38:13.326966Z"}]
]},
{"rows":[[6,"agent_instance","1",30,true,false,{"time":"2026-11-04T17:38:13.326966Z"},{"time":"2026-11-04T17:38:13.326966Z"}]],"sql_ref":"selectAgentResourceCurations_4caa93c","columns_ref":"agentResourceCurationsFields_bef6886"},
{"rows":[[8,"agent_instance","2",20,false,false,{"time":"2026-11-04T17:38:13.326966Z"},{"time":"2026-11-04T17:38:13.326966Z"}]],"sql_ref":"selectAgentResourceCurations_c70dfeb","columns_ref":"agentResourceCurationsFields_bef6886"}
]`,
		},
	},
})
