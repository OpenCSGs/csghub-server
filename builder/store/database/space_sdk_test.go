package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestSpaceSDKStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesSpaceSdk)
	ctx := context.TODO()

	store := database.NewSpaceSdkStoreWithDB(db)

	_, err := store.Create(ctx, database.SpaceSdk{
		Name:    "r1",
		Version: "v1",
	})
	require.Nil(t, err)
	ss := &database.SpaceSdk{}
	err = db.Core.NewSelect().Model(ss).Where("name=?", "r1").Scan(ctx, ss)
	require.Nil(t, err)
	require.Equal(t, "v1", ss.Version)

	ss, err = store.FindByID(ctx, ss.ID)
	require.Nil(t, err)
	require.Equal(t, "v1", ss.Version)

	sss, err := store.Index(ctx)
	require.Nil(t, err)
	require.Equal(t, 1, len(sss))
	require.Equal(t, "v1", sss[0].Version)

	ss.Name = "r2"
	_, err = store.Update(ctx, *ss)
	require.Nil(t, err)
	ss, err = store.FindByID(ctx, ss.ID)
	require.Nil(t, err)
	require.Equal(t, "r2", ss.Name)

	err = store.Delete(ctx, *ss)
	require.Nil(t, err)
	_, err = store.FindByID(ctx, ss.ID)
	require.NotNil(t, err)

}

// sqlFixturesSpaceSdk shares exact SQL and columns and decodes only the selected test.
var sqlFixturesSpaceSdk = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectSpaceSdks_ab89f20": `SELECT "space_sdk"."id", "space_sdk"."name", "space_sdk"."version", "space_sdk"."created_at", "space_sdk"."updated_at" FROM "space_sdks" AS "space_sdk" WHERE ("space_sdk"."id" = 1)`,
	},
	Tests: map[string]map[string]string{
		"TestSpaceSDKStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"space_sdks\" (\"id\", \"name\", \"version\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'r1', 'v1', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:46.753686Z"},{"time":"2026-11-04T17:18:46.753686Z"}]]},
{"sql":"SELECT \"space_sdk\".\"id\", \"space_sdk\".\"name\", \"space_sdk\".\"version\", \"space_sdk\".\"created_at\", \"space_sdk\".\"updated_at\" FROM \"space_sdks\" AS \"space_sdk\" WHERE (name='r1')","columns":["id","name","version","created_at","updated_at"],"rows":[[1,"r1","v1",{"time":"2026-11-04T17:18:46.753686Z"},{"time":"2026-11-04T17:18:46.753686Z"}]]},
{"columns":["id","name","version","created_at","updated_at"],"rows":[[1,"r1","v1",{"time":"2026-11-04T17:18:46.753686Z"},{"time":"2026-11-04T17:18:46.753686Z"}]],"sql_ref":"selectSpaceSdks_ab89f20"},
{"sql":"SELECT \"space_sdk\".\"id\", \"space_sdk\".\"name\", \"space_sdk\".\"version\", \"space_sdk\".\"created_at\", \"space_sdk\".\"updated_at\" FROM \"space_sdks\" AS \"space_sdk\"","columns":["id","name","version","created_at","updated_at"],"rows":[[1,"r1","v1",{"time":"2026-11-04T17:18:46.753686Z"},{"time":"2026-11-04T17:18:46.753686Z"}]]},
{"sql":"UPDATE \"space_sdks\" AS \"space_sdk\" SET \"name\" = 'r2', \"version\" = 'v1', \"updated_at\" = '{{timestamp}}' WHERE (\"space_sdk\".\"id\" = 1)","affected":1},
{"columns":["id","name","version","created_at","updated_at"],"rows":[[1,"r2","v1",{"time":"2026-11-04T17:18:46.753686Z"},{"time":"2026-11-04T17:18:46.755954Z"}]],"sql_ref":"selectSpaceSdks_ab89f20"},
{"sql":"DELETE FROM \"space_sdks\" AS \"space_sdk\" WHERE (\"space_sdk\".\"id\" = 1)","affected":1},
{"columns":["id","name","version","created_at","updated_at"],"sql_ref":"selectSpaceSdks_ab89f20"}
]`,
		},
	},
})
