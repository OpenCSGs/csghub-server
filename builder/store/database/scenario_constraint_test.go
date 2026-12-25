package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestScenarioConstraintStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesScenarioConstraint)
	ctx := context.TODO()

	store := database.NewScenarioConstraintStoreWithDB(db)

	// The migration seeds the scenario catalog (6 deploy + 4 workflow = 10 rows).
	// Verify a seeded row is readable via both name and code.
	got, err := store.FindByScenario(ctx, "finetune")
	require.Nil(t, err)
	require.Equal(t, types.FinetuneType, got.Code)
	require.Equal(t, int64(types.HardwareMaskGraphic), got.RequiredHardware)
	require.Equal(t, int64(0), got.ExcludeHardware)
	require.Equal(t, 1, got.MaxReplica)

	// sandbox expresses "pure CPU" via exclude_hardware (no accelerator), and
	// required_hardware is 0 (exclude alone enforces it).
	sandbox, err := store.FindByScenario(ctx, "sandbox")
	require.Nil(t, err)
	require.Equal(t, int64(0), sandbox.RequiredHardware)
	require.Equal(t, int64(types.HardwareMaskGraphic), sandbox.ExcludeHardware)

	gotByCode, err := store.FindByCode(ctx, types.FinetuneType)
	require.Nil(t, err)
	require.Equal(t, "finetune", gotByCode.Scenario)
	require.Equal(t, "scenario.finetune", gotByCode.I18nKey)
	require.Equal(t, string(types.ScenarioCategoryDeploy), gotByCode.Category)

	llmLogDataflow, err := store.FindByScenario(ctx, types.ScenarioNameWfDataflowLLMLog)
	require.Nil(t, err)
	require.Equal(t, 39, llmLogDataflow.Code)
	require.Equal(t, "scenario.wf_dataflow_llmlog", llmLogDataflow.I18nKey)
	require.Equal(t, string(types.ScenarioCategoryWorkflow), llmLogDataflow.Category)

	// FindByCode on an unknown code returns (nil, nil) — no row, not an error.
	unknown, err := store.FindByCode(ctx, 999)
	require.Nil(t, err)
	require.Nil(t, unknown)

	// Upsert update on a seeded scenario (same unique key => update).
	_, err = store.Upsert(ctx, database.ScenarioConstraint{
		Scenario:         "finetune",
		Code:             types.FinetuneType,
		Category:         string(types.ScenarioCategoryDeploy),
		I18nKey:          "scenario.finetune",
		RequiredHardware: 2, // now only gpu
		ExcludeHardware:  int64(types.HardwareCPU),
		MaxReplica:       4,
	})
	require.Nil(t, err)
	got2, err := store.FindByScenario(ctx, "finetune")
	require.Nil(t, err)
	require.Equal(t, int64(2), got2.RequiredHardware)
	require.Equal(t, int64(types.HardwareCPU), got2.ExcludeHardware)
	require.Equal(t, 4, got2.MaxReplica)

	// Upsert insert on a brand-new scenario with a code not used by the seed
	// (bit 10 is unassigned). The unique key is scenario, so a new name inserts.
	_, err = store.Upsert(ctx, database.ScenarioConstraint{
		Scenario:         "custom_scenario",
		Code:             10,
		Category:         string(types.ScenarioCategoryDeploy),
		I18nKey:          "scenario.custom",
		RequiredHardware: 0,
		MaxReplica:       0,
	})
	require.Nil(t, err)
	got3, err := store.FindByScenario(ctx, "custom_scenario")
	require.Nil(t, err)
	require.Equal(t, "custom_scenario", got3.Scenario)
	require.Equal(t, 10, got3.Code)

	// FindAllOrdered returns every row ordered by code; the 11 seeded rows
	// (6 deploy + 5 workflow, finetune updated in place) plus the 1 inserted = 12.
	all, err := store.FindAllOrdered(ctx)
	require.Nil(t, err)
	require.Equal(t, 12, len(all))
	// ordered by code ascending: space(0), inference(1), finetune(2), ...
	require.Equal(t, 0, all[0].Code)
	require.Equal(t, 1, all[1].Code)
	require.Equal(t, 2, all[2].Code)

	// Delete the inserted row, then confirm it's gone (no row => nil, nil).
	err = store.Delete(ctx, "custom_scenario")
	require.Nil(t, err)
	gone, err := store.FindByScenario(ctx, "custom_scenario")
	require.Nil(t, err)
	require.Nil(t, gone)
}

// sqlFixturesScenarioConstraint shares exact SQL and columns and decodes only the selected test.
var sqlFixturesScenarioConstraint = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectSpaceResourceScenarioConstraints_cab9dd3": `SELECT "scenario_constraint"."id", "scenario_constraint"."scenario", "scenario_constraint"."code", "scenario_constraint"."category", "scenario_constraint"."i18n_key", "scenario_constraint"."required_hardware", "scenario_constraint"."exclude_hardware", "scenario_constraint"."max_replica", "scenario_constraint"."created_at", "scenario_constraint"."updated_at" FROM "space_resource_scenario_constraints" AS "scenario_constraint" WHERE (scenario = 'finetune')`,
		"selectSpaceResourceScenarioConstraints_9bc90f1": `SELECT "scenario_constraint"."id", "scenario_constraint"."scenario", "scenario_constraint"."code", "scenario_constraint"."category", "scenario_constraint"."i18n_key", "scenario_constraint"."required_hardware", "scenario_constraint"."exclude_hardware", "scenario_constraint"."max_replica", "scenario_constraint"."created_at", "scenario_constraint"."updated_at" FROM "space_resource_scenario_constraints" AS "scenario_constraint" WHERE (scenario = 'custom_scenario')`,
	},
	Columns: map[string][]string{
		"spaceResourceScenarioConstraintsFields_1dfefb4": {"id", "scenario", "code", "category", "i18n_key", "required_hardware", "exclude_hardware", "max_replica", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestScenarioConstraintStore_CRUD": {
			"default": `[
{"rows":[[3,"finetune",2,"deploy","scenario.finetune",254,0,1,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}]],"sql_ref":"selectSpaceResourceScenarioConstraints_cab9dd3","columns_ref":"spaceResourceScenarioConstraintsFields_1dfefb4"},
{"sql":"SELECT \"scenario_constraint\".\"id\", \"scenario_constraint\".\"scenario\", \"scenario_constraint\".\"code\", \"scenario_constraint\".\"category\", \"scenario_constraint\".\"i18n_key\", \"scenario_constraint\".\"required_hardware\", \"scenario_constraint\".\"exclude_hardware\", \"scenario_constraint\".\"max_replica\", \"scenario_constraint\".\"created_at\", \"scenario_constraint\".\"updated_at\" FROM \"space_resource_scenario_constraints\" AS \"scenario_constraint\" WHERE (scenario = 'sandbox')","rows":[[6,"sandbox",7,"deploy","scenario.sandbox",0,254,1,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}]],"columns_ref":"spaceResourceScenarioConstraintsFields_1dfefb4"},
{"sql":"SELECT \"scenario_constraint\".\"id\", \"scenario_constraint\".\"scenario\", \"scenario_constraint\".\"code\", \"scenario_constraint\".\"category\", \"scenario_constraint\".\"i18n_key\", \"scenario_constraint\".\"required_hardware\", \"scenario_constraint\".\"exclude_hardware\", \"scenario_constraint\".\"max_replica\", \"scenario_constraint\".\"created_at\", \"scenario_constraint\".\"updated_at\" FROM \"space_resource_scenario_constraints\" AS \"scenario_constraint\" WHERE (code = 2)","rows":[[3,"finetune",2,"deploy","scenario.finetune",254,0,1,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}]],"columns_ref":"spaceResourceScenarioConstraintsFields_1dfefb4"},
{"sql":"SELECT \"scenario_constraint\".\"id\", \"scenario_constraint\".\"scenario\", \"scenario_constraint\".\"code\", \"scenario_constraint\".\"category\", \"scenario_constraint\".\"i18n_key\", \"scenario_constraint\".\"required_hardware\", \"scenario_constraint\".\"exclude_hardware\", \"scenario_constraint\".\"max_replica\", \"scenario_constraint\".\"created_at\", \"scenario_constraint\".\"updated_at\" FROM \"space_resource_scenario_constraints\" AS \"scenario_constraint\" WHERE (scenario = 'wf_dataflow_llmlog')","rows":[[11,"wf_dataflow_llmlog",39,"workflow","scenario.wf_dataflow_llmlog",0,0,1,{"time":"2026-11-04T17:18:36.010005Z"},{"time":"2026-11-04T17:18:36.010005Z"}]],"columns_ref":"spaceResourceScenarioConstraintsFields_1dfefb4"},
{"sql":"SELECT \"scenario_constraint\".\"id\", \"scenario_constraint\".\"scenario\", \"scenario_constraint\".\"code\", \"scenario_constraint\".\"category\", \"scenario_constraint\".\"i18n_key\", \"scenario_constraint\".\"required_hardware\", \"scenario_constraint\".\"exclude_hardware\", \"scenario_constraint\".\"max_replica\", \"scenario_constraint\".\"created_at\", \"scenario_constraint\".\"updated_at\" FROM \"space_resource_scenario_constraints\" AS \"scenario_constraint\" WHERE (code = 999)","columns_ref":"spaceResourceScenarioConstraintsFields_1dfefb4"},
{"sql":"INSERT INTO \"space_resource_scenario_constraints\" AS \"scenario_constraint\" (\"id\", \"scenario\", \"code\", \"category\", \"i18n_key\", \"required_hardware\", \"exclude_hardware\", \"max_replica\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'finetune', 2, 'deploy', 'scenario.finetune', 2, 1, 4, DEFAULT, DEFAULT) ON CONFLICT (scenario) DO UPDATE SET code = EXCLUDED.code, category = EXCLUDED.category, i18n_key = EXCLUDED.i18n_key, required_hardware = EXCLUDED.required_hardware, exclude_hardware = EXCLUDED.exclude_hardware, max_replica = EXCLUDED.max_replica, updated_at = CURRENT_TIMESTAMP RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:46.629389Z"}]]},
{"rows":[[3,"finetune",2,"deploy","scenario.finetune",2,1,4,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:46.629389Z"}]],"sql_ref":"selectSpaceResourceScenarioConstraints_cab9dd3","columns_ref":"spaceResourceScenarioConstraintsFields_1dfefb4"},
{"sql":"INSERT INTO \"space_resource_scenario_constraints\" AS \"scenario_constraint\" (\"id\", \"scenario\", \"code\", \"category\", \"i18n_key\", \"required_hardware\", \"exclude_hardware\", \"max_replica\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'custom_scenario', 10, 'deploy', 'scenario.custom', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (scenario) DO UPDATE SET code = EXCLUDED.code, category = EXCLUDED.category, i18n_key = EXCLUDED.i18n_key, required_hardware = EXCLUDED.required_hardware, exclude_hardware = EXCLUDED.exclude_hardware, max_replica = EXCLUDED.max_replica, updated_at = CURRENT_TIMESTAMP RETURNING \"id\", \"required_hardware\", \"exclude_hardware\", \"max_replica\", \"created_at\", \"updated_at\"","columns":["id","required_hardware","exclude_hardware","max_replica","created_at","updated_at"],"rows":[[13,0,0,0,{"time":"2026-11-04T17:18:46.629389Z"},{"time":"2026-11-04T17:18:46.629389Z"}]]},
{"rows":[[13,"custom_scenario",10,"deploy","scenario.custom",0,0,0,{"time":"2026-11-04T17:18:46.629389Z"},{"time":"2026-11-04T17:18:46.629389Z"}]],"sql_ref":"selectSpaceResourceScenarioConstraints_9bc90f1","columns_ref":"spaceResourceScenarioConstraintsFields_1dfefb4"},
{"sql":"SELECT \"scenario_constraint\".\"id\", \"scenario_constraint\".\"scenario\", \"scenario_constraint\".\"code\", \"scenario_constraint\".\"category\", \"scenario_constraint\".\"i18n_key\", \"scenario_constraint\".\"required_hardware\", \"scenario_constraint\".\"exclude_hardware\", \"scenario_constraint\".\"max_replica\", \"scenario_constraint\".\"created_at\", \"scenario_constraint\".\"updated_at\" FROM \"space_resource_scenario_constraints\" AS \"scenario_constraint\" ORDER BY \"code\" ASC","columns_ref":"spaceResourceScenarioConstraintsFields_1dfefb4","rows":[
  [1,"space",0,"deploy","scenario.space",0,0,1,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}],
  [2,"inference",1,"deploy","scenario.inference",254,0,0,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}],
  [3,"finetune",2,"deploy","scenario.finetune",2,1,4,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:46.629389Z"}],
  [4,"serverless",3,"deploy","scenario.serverless",0,0,1,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}],
  [5,"notebook",5,"deploy","scenario.notebook",0,0,1,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}],
  [6,"sandbox",7,"deploy","scenario.sandbox",0,254,1,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}],
  [13,"custom_scenario",10,"deploy","scenario.custom",0,0,0,{"time":"2026-11-04T17:18:46.629389Z"},{"time":"2026-11-04T17:18:46.629389Z"}],
  [7,"wf_evaluation",32,"workflow","scenario.wf_evaluation",0,0,1,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}],
  [8,"wf_claw_eval",33,"workflow","scenario.wf_claw_eval",0,0,1,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}],
  [9,"wf_finetune",37,"workflow","scenario.wf_finetune",0,0,1,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}],
  [10,"wf_dataflow",38,"workflow","scenario.wf_dataflow",0,0,1,{"time":"2026-11-04T17:18:36.006141Z"},{"time":"2026-11-04T17:18:36.006141Z"}],
  [11,"wf_dataflow_llmlog",39,"workflow","scenario.wf_dataflow_llmlog",0,0,1,{"time":"2026-11-04T17:18:36.010005Z"},{"time":"2026-11-04T17:18:36.010005Z"}]
]},
{"sql":"DELETE FROM \"space_resource_scenario_constraints\" AS \"scenario_constraint\" WHERE (scenario = 'custom_scenario')","affected":1},
{"sql_ref":"selectSpaceResourceScenarioConstraints_9bc90f1","columns_ref":"spaceResourceScenarioConstraintsFields_1dfefb4"}
]`,
		},
	},
})
