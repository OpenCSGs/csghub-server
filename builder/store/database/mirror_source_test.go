package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestMirrorSourceStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesMirrorSource)
	ctx := context.TODO()

	store := database.NewMirrorSourceStoreWithDB(db)
	_, err := store.Create(ctx, &database.MirrorSource{
		SourceName: "foo",
	})
	require.Nil(t, err)

	mi := &database.MirrorSource{}
	err = db.Core.NewSelect().Model(mi).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "foo", mi.SourceName)

	mi, err = store.Get(ctx, mi.ID)
	require.Nil(t, err)
	require.Equal(t, "foo", mi.SourceName)

	mi, err = store.FindByName(ctx, "foo")
	require.Nil(t, err)
	require.Equal(t, "foo", mi.SourceName)

	mi.SourceName = "bar"
	err = store.Update(ctx, mi)
	require.Nil(t, err)
	mi = &database.MirrorSource{}
	err = db.Core.NewSelect().Model(mi).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "bar", mi.SourceName)

	mis, err := store.Index(ctx)
	require.Nil(t, err)
	require.Equal(t, 1, len(mis))
	require.Equal(t, "bar", mis[0].SourceName)

	err = store.Delete(ctx, mi)
	require.Nil(t, err)
	_, err = store.Get(ctx, mi.ID)
	require.NotNil(t, err)

}

// sqlFixturesMirrorSource shares exact SQL and columns and decodes only the selected test.
var sqlFixturesMirrorSource = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectMirrorSources_033c779": `SELECT "mirror_source"."id", "mirror_source"."source_name", "mirror_source"."info_api_url", "mirror_source"."created_at", "mirror_source"."updated_at" FROM "mirror_sources" AS "mirror_source"`,
		"selectMirrorSources_505373a": `SELECT "mirror_source"."id", "mirror_source"."source_name", "mirror_source"."info_api_url", "mirror_source"."created_at", "mirror_source"."updated_at" FROM "mirror_sources" AS "mirror_source" WHERE (id=1)`,
	},
	Tests: map[string]map[string]string{
		"TestMirrorSourceStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"mirror_sources\" (\"id\", \"source_name\", \"info_api_url\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'foo', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"info_api_url\", \"created_at\", \"updated_at\"","columns":["id","info_api_url","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-04T17:18:44.414392Z"},{"time":"2026-11-04T17:18:44.414392Z"}]]},
{"columns":["id","source_name","info_api_url","created_at","updated_at"],"rows":[[1,"foo",null,{"time":"2026-11-04T17:18:44.414392Z"},{"time":"2026-11-04T17:18:44.414392Z"}]],"sql_ref":"selectMirrorSources_033c779"},
{"columns":["id","source_name","info_api_url","created_at","updated_at"],"rows":[[1,"foo",null,{"time":"2026-11-04T17:18:44.414392Z"},{"time":"2026-11-04T17:18:44.414392Z"}]],"sql_ref":"selectMirrorSources_505373a"},
{"sql":"SELECT \"mirror_source\".\"id\", \"mirror_source\".\"source_name\", \"mirror_source\".\"info_api_url\", \"mirror_source\".\"created_at\", \"mirror_source\".\"updated_at\" FROM \"mirror_sources\" AS \"mirror_source\" WHERE (source_name='foo')","columns":["id","source_name","info_api_url","created_at","updated_at"],"rows":[[1,"foo",null,{"time":"2026-11-04T17:18:44.414392Z"},{"time":"2026-11-04T17:18:44.414392Z"}]]},
{"sql":"UPDATE \"mirror_sources\" AS \"mirror_source\" SET \"source_name\" = 'bar', \"info_api_url\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (\"mirror_source\".\"id\" = 1)","affected":1},
{"columns":["id","source_name","info_api_url","created_at","updated_at"],"rows":[[1,"bar",null,{"time":"2026-11-04T17:18:44.414392Z"},{"time":"2026-11-04T17:18:44.4168Z"}]],"sql_ref":"selectMirrorSources_033c779"},
{"columns":["id","source_name","info_api_url","created_at","updated_at"],"rows":[[1,"bar",null,{"time":"2026-11-04T17:18:44.414392Z"},{"time":"2026-11-04T17:18:44.4168Z"}]],"sql_ref":"selectMirrorSources_033c779"},
{"sql":"DELETE FROM \"mirror_sources\" AS \"mirror_source\" WHERE (\"mirror_source\".\"id\" = 1)","affected":1},
{"columns":["id","source_name","info_api_url","created_at","updated_at"],"sql_ref":"selectMirrorSources_505373a"}
]`,
		},
	},
})
