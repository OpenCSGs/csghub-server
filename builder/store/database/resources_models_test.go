package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestResourceModelStore_All(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesResourcesModels)
	ctx := context.TODO()

	store := database.NewResourceModelStoreWithDB(db)
	_, err := db.Core.NewInsert().Model(&database.ResourceModel{
		ModelName: "foo",
	}).Exec(ctx)
	require.Nil(t, err)
	_, err = db.Core.NewInsert().Model(&database.ResourceModel{
		ModelName: "bar",
	}).Exec(ctx)
	require.Nil(t, err)

	ms, err := store.FindByModelName(ctx, "foo")
	require.Nil(t, err)
	require.Equal(t, 1, len(ms))
	require.Equal(t, "foo", ms[0].ModelName)

	_, err = db.Core.NewInsert().Model(&database.RepositoriesRuntimeFramework{
		RepoID: 123,
	}).Exec(ctx)
	require.Nil(t, err)

	m, err := store.CheckModelNameNotInRFRepo(ctx, "foo", 456)
	require.Nil(t, err)
	require.Equal(t, "foo", m.ModelName)

	m, err = store.CheckModelNameNotInRFRepo(ctx, "foo", 123)
	require.Nil(t, err)
	require.Nil(t, m)

}

// sqlFixturesResourcesModels shares exact SQL and columns and decodes only the selected test.
var sqlFixturesResourcesModels = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectResourceModels_7624760": `SELECT "resource_model"."id", "resource_model"."resource_name", "resource_model"."engine_name", "resource_model"."model_name", "resource_model"."type", "resource_model"."created_at", "resource_model"."updated_at" FROM "resource_models" AS "resource_model" WHERE (LOWER(model_name) LIKE '%foo%')`,
	},
	Tests: map[string]map[string]string{
		"TestResourceModelStore_All": {
			"default": `[
{"sql":"INSERT INTO \"resource_models\" (\"id\", \"resource_name\", \"engine_name\", \"model_name\", \"type\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '', 'foo', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[772,{"time":"2026-11-04T17:18:46.588803Z"},{"time":"2026-11-04T17:18:46.588803Z"}]]},
{"sql":"INSERT INTO \"resource_models\" (\"id\", \"resource_name\", \"engine_name\", \"model_name\", \"type\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '', 'bar', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[773,{"time":"2026-11-04T17:18:46.588803Z"},{"time":"2026-11-04T17:18:46.588803Z"}]]},
{"sql":"SELECT \"resource_model\".\"id\", \"resource_model\".\"resource_name\", \"resource_model\".\"engine_name\", \"resource_model\".\"model_name\", \"resource_model\".\"type\", \"resource_model\".\"created_at\", \"resource_model\".\"updated_at\" FROM \"resource_models\" AS \"resource_model\" WHERE (model_name LIKE '%foo%')","columns":["id","resource_name","engine_name","model_name","type","created_at","updated_at"],"rows":[[772,"","","foo","",{"time":"2026-11-04T17:18:46.588803Z"},{"time":"2026-11-04T17:18:46.588803Z"}]]},
{"sql":"INSERT INTO \"repositories_runtime_frameworks\" (\"id\", \"runtime_framework_id\", \"repo_id\", \"type\") VALUES (DEFAULT, 0, 123, 0) RETURNING \"id\"","columns":["id"],"rows":[[3]]},
{"columns":["id","resource_name","engine_name","model_name","type","created_at","updated_at"],"rows":[[772,"","","foo","",{"time":"2026-11-04T17:18:46.588803Z"},{"time":"2026-11-04T17:18:46.588803Z"}]],"sql_ref":"selectResourceModels_7624760"},
{"sql":"SELECT \"repositories_runtime_framework\".\"id\", \"repositories_runtime_framework\".\"runtime_framework_id\", \"repositories_runtime_framework\".\"repo_id\", \"repositories_runtime_framework\".\"type\" FROM \"repositories_runtime_frameworks\" AS \"repositories_runtime_framework\" WHERE (repo_id = 456)","columns":["id","runtime_framework_id","repo_id","type"]},
{"columns":["id","resource_name","engine_name","model_name","type","created_at","updated_at"],"rows":[[772,"","","foo","",{"time":"2026-11-04T17:18:46.588803Z"},{"time":"2026-11-04T17:18:46.588803Z"}]],"sql_ref":"selectResourceModels_7624760"},
{"sql":"SELECT \"repositories_runtime_framework\".\"id\", \"repositories_runtime_framework\".\"runtime_framework_id\", \"repositories_runtime_framework\".\"repo_id\", \"repositories_runtime_framework\".\"type\" FROM \"repositories_runtime_frameworks\" AS \"repositories_runtime_framework\" WHERE (repo_id = 123)","columns":["id","runtime_framework_id","repo_id","type"],"rows":[[3,0,123,0]]}
]`,
		},
	},
})
