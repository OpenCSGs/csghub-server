package database_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestSpaceTemplate_JSONContract(t *testing.T) {
	payload, err := json.Marshal(database.SpaceTemplate{
		ID:       1,
		Type:     "docker",
		Name:     "ChatUI",
		ShowName: "ChatUI",
		Enable:   true,
		Path:     "model_chatui",
		Port:     8080,
		Secrets:  "",
	})
	require.NoError(t, err)
	require.Contains(t, string(payload), `"secrets":""`)
}

func TestSpaceTemplateStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesSpaceTemplate)
	ctx := context.TODO()

	store := database.NewSpaceTemplateStoreWithDB(db)

	_, err := store.Create(ctx, database.SpaceTemplate{
		Type:     "docker",
		Name:     "t1",
		ShowName: "testname",
		Enable:   true,
	})
	require.Nil(t, err)

	st := &database.SpaceTemplate{}
	err = db.Core.NewSelect().Model(st).Where("name=?", "t1").Scan(ctx, st)
	require.Nil(t, err)
	require.Equal(t, "docker", st.Type)

	st, err = store.FindByID(ctx, st.ID)
	require.Nil(t, err)
	require.Equal(t, "docker", st.Type)

	_, err = store.Create(ctx, database.SpaceTemplate{
		Type:     "gradio",
		Name:     "t2",
		ShowName: "testname2",
		Enable:   false,
	})
	require.Nil(t, err)

	sss, err := store.Index(ctx)
	require.Nil(t, err)
	require.Equal(t, 3, len(sss))
	require.Equal(t, "docker", sss[0].Type)

	st.Name = "tt2"
	_, err = store.Update(ctx, *st)
	require.Nil(t, err)
	st, err = store.FindByID(ctx, st.ID)
	require.Nil(t, err)
	require.Equal(t, "tt2", st.Name)

	err = store.Delete(ctx, st.ID)
	require.Nil(t, err)
	_, err = store.FindByID(ctx, st.ID)
	require.NotNil(t, err)

	sss, err = store.FindAllByType(ctx, "docker")
	require.Nil(t, err)
	require.Equal(t, 1, len(sss))

	st, err = store.FindByName(ctx, "docker", "ChatUI")
	require.Nil(t, err)
	require.Equal(t, "ChatUI", st.Name)
}

// sqlFixturesSpaceTemplate shares exact SQL and columns and decodes only the selected test.
var sqlFixturesSpaceTemplate = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectSpaceTemplates_4f6878e": `SELECT "space_template"."id", "space_template"."type", "space_template"."name", "space_template"."show_name", "space_template"."enable", "space_template"."path", "space_template"."dev_mode", "space_template"."port", "space_template"."secrets", "space_template"."variables", "space_template"."description", "space_template"."created_at", "space_template"."updated_at" FROM "space_templates" AS "space_template" WHERE ("space_template"."id" = 2)`,
	},
	Columns: map[string][]string{
		"spaceTemplatesFields_623bfc0": {"id", "type", "name", "show_name", "enable", "path", "dev_mode", "port", "secrets", "variables", "description", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestSpaceTemplateStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"space_templates\" (\"id\", \"type\", \"name\", \"show_name\", \"enable\", \"path\", \"dev_mode\", \"port\", \"secrets\", \"variables\", \"description\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'docker', 't1', 'testname', TRUE, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"dev_mode\", \"secrets\", \"variables\", \"description\", \"created_at\", \"updated_at\"","columns":["id","dev_mode","secrets","variables","description","created_at","updated_at"],"rows":[[2,false,null,null,null,{"time":"2026-11-04T17:18:46.793073Z"},{"time":"2026-11-04T17:18:46.793073Z"}]]},
{"sql":"SELECT \"space_template\".\"id\", \"space_template\".\"type\", \"space_template\".\"name\", \"space_template\".\"show_name\", \"space_template\".\"enable\", \"space_template\".\"path\", \"space_template\".\"dev_mode\", \"space_template\".\"port\", \"space_template\".\"secrets\", \"space_template\".\"variables\", \"space_template\".\"description\", \"space_template\".\"created_at\", \"space_template\".\"updated_at\" FROM \"space_templates\" AS \"space_template\" WHERE (name='t1')","rows":[[2,"docker","t1","testname",true,"",false,0,null,null,null,{"time":"2026-11-04T17:18:46.793073Z"},{"time":"2026-11-04T17:18:46.793073Z"}]],"columns_ref":"spaceTemplatesFields_623bfc0"},
{"rows":[[2,"docker","t1","testname",true,"",false,0,null,null,null,{"time":"2026-11-04T17:18:46.793073Z"},{"time":"2026-11-04T17:18:46.793073Z"}]],"sql_ref":"selectSpaceTemplates_4f6878e","columns_ref":"spaceTemplatesFields_623bfc0"},
{"sql":"INSERT INTO \"space_templates\" (\"id\", \"type\", \"name\", \"show_name\", \"enable\", \"path\", \"dev_mode\", \"port\", \"secrets\", \"variables\", \"description\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'gradio', 't2', 'testname2', DEFAULT, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"enable\", \"dev_mode\", \"secrets\", \"variables\", \"description\", \"created_at\", \"updated_at\"","columns":["id","enable","dev_mode","secrets","variables","description","created_at","updated_at"],"rows":[[3,false,false,null,null,null,{"time":"2026-11-04T17:18:46.793073Z"},{"time":"2026-11-04T17:18:46.793073Z"}]]},
{"sql":"SELECT \"space_template\".\"id\", \"space_template\".\"type\", \"space_template\".\"name\", \"space_template\".\"show_name\", \"space_template\".\"enable\", \"space_template\".\"path\", \"space_template\".\"dev_mode\", \"space_template\".\"port\", \"space_template\".\"secrets\", \"space_template\".\"variables\", \"space_template\".\"description\", \"space_template\".\"created_at\", \"space_template\".\"updated_at\" FROM \"space_templates\" AS \"space_template\" ORDER BY \"type\", \"enable\", \"name\"","columns_ref":"spaceTemplatesFields_623bfc0","rows":[
  [1,"docker","ChatUI","ChatUI",true,"model_chatui",false,8080,null,"[{ \"name\": \"MODEL_NAME\", \"value\": \"Qwen/Qwen2-0.5B-Instruct\", \"type\": \"string\" }]","A web-based chat UI that supports model.",{"time":"2026-11-04T17:18:35.653541Z"},{"time":"2026-11-04T17:18:35.653541Z"}],
  [2,"docker","t1","testname",true,"",false,0,null,null,null,{"time":"2026-11-04T17:18:46.793073Z"},{"time":"2026-11-04T17:18:46.793073Z"}],
  [3,"gradio","t2","testname2",false,"",false,0,null,null,null,{"time":"2026-11-04T17:18:46.793073Z"},{"time":"2026-11-04T17:18:46.793073Z"}]
]},
{"sql":"UPDATE \"space_templates\" AS \"space_template\" SET \"type\" = 'docker', \"name\" = 'tt2', \"show_name\" = 'testname', \"enable\" = TRUE, \"path\" = '', \"dev_mode\" = FALSE, \"port\" = 0, \"secrets\" = NULL, \"variables\" = NULL, \"description\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (\"space_template\".\"id\" = 2)","affected":1},
{"rows":[[2,"docker","tt2","testname",true,"",false,0,null,null,null,{"time":"2026-11-04T17:18:46.793073Z"},{"time":"2026-11-04T17:18:46.795866Z"}]],"sql_ref":"selectSpaceTemplates_4f6878e","columns_ref":"spaceTemplatesFields_623bfc0"},
{"sql":"DELETE FROM \"space_templates\" AS \"space_template\" WHERE (\"space_template\".\"id\" = 2)","affected":1},
{"sql_ref":"selectSpaceTemplates_4f6878e","columns_ref":"spaceTemplatesFields_623bfc0"},
{"sql":"SELECT \"space_template\".\"id\", \"space_template\".\"type\", \"space_template\".\"name\", \"space_template\".\"show_name\", \"space_template\".\"enable\", \"space_template\".\"path\", \"space_template\".\"dev_mode\", \"space_template\".\"port\", \"space_template\".\"secrets\", \"space_template\".\"variables\", \"space_template\".\"description\", \"space_template\".\"created_at\", \"space_template\".\"updated_at\" FROM \"space_templates\" AS \"space_template\" WHERE (type = 'docker') AND (enable = TRUE) ORDER BY \"name\"","rows":[[1,"docker","ChatUI","ChatUI",true,"model_chatui",false,8080,null,"[{ \"name\": \"MODEL_NAME\", \"value\": \"Qwen/Qwen2-0.5B-Instruct\", \"type\": \"string\" }]","A web-based chat UI that supports model.",{"time":"2026-11-04T17:18:35.653541Z"},{"time":"2026-11-04T17:18:35.653541Z"}]],"columns_ref":"spaceTemplatesFields_623bfc0"},
{"sql":"SELECT \"space_template\".\"id\", \"space_template\".\"type\", \"space_template\".\"name\", \"space_template\".\"show_name\", \"space_template\".\"enable\", \"space_template\".\"path\", \"space_template\".\"dev_mode\", \"space_template\".\"port\", \"space_template\".\"secrets\", \"space_template\".\"variables\", \"space_template\".\"description\", \"space_template\".\"created_at\", \"space_template\".\"updated_at\" FROM \"space_templates\" AS \"space_template\" WHERE (type = 'docker' and name = 'ChatUI')","rows":[[1,"docker","ChatUI","ChatUI",true,"model_chatui",false,8080,null,"[{ \"name\": \"MODEL_NAME\", \"value\": \"Qwen/Qwen2-0.5B-Instruct\", \"type\": \"string\" }]","A web-based chat UI that supports model.",{"time":"2026-11-04T17:18:35.653541Z"},{"time":"2026-11-04T17:18:35.653541Z"}]],"columns_ref":"spaceTemplatesFields_623bfc0"}
]`,
		},
	},
})
