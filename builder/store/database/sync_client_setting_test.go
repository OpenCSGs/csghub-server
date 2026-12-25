package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestSyncClientSettingStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesSyncClientSetting)
	ctx := context.TODO()

	store := database.NewSyncClientSettingStoreWithDB(db)
	err := store.DeleteAll(ctx)
	require.Nil(t, err)

	_, err = store.Create(ctx, &database.SyncClientSetting{
		Token:           "tk",
		ConcurrentCount: 5,
	})
	require.Nil(t, err)

	sc := &database.SyncClientSetting{}
	err = db.Core.NewSelect().Model(sc).Where("token=?", "tk").Scan(ctx, sc)
	require.Nil(t, err)
	require.Equal(t, 5, sc.ConcurrentCount)

	sc, err = store.First(ctx)
	require.Nil(t, err)
	require.Equal(t, 5, sc.ConcurrentCount)

	exist, err := store.SyncClientSettingExists(ctx)
	require.Nil(t, err)
	require.True(t, exist)

	err = store.DeleteAll(ctx)
	require.Nil(t, err)
	exist, err = store.SyncClientSettingExists(ctx)
	require.Nil(t, err)
	require.False(t, exist)

}

// sqlFixturesSyncClientSetting shares exact SQL and columns and decodes only the selected test.
var sqlFixturesSyncClientSetting = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectSyncClientSettings_dc258dc": `SELECT EXISTS (SELECT "sync_client_setting"."id", "sync_client_setting"."token", "sync_client_setting"."concurrent_count", "sync_client_setting"."max_bandwidth", "sync_client_setting"."is_default", "sync_client_setting"."created_at", "sync_client_setting"."updated_at" FROM "sync_client_settings" AS "sync_client_setting")`,
	},
	Tests: map[string]map[string]string{
		"TestSyncClientSettingStore_CRUD": {
			"default": `[
{"sql":"DELETE FROM \"sync_client_settings\" AS \"sync_client_setting\" WHERE (1=1)","affected":1},
{"sql":"INSERT INTO \"sync_client_settings\" (\"id\", \"token\", \"concurrent_count\", \"max_bandwidth\", \"is_default\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tk', 5, DEFAULT, FALSE, DEFAULT, DEFAULT) RETURNING \"id\", \"max_bandwidth\", \"created_at\", \"updated_at\"","columns":["id","max_bandwidth","created_at","updated_at"],"rows":[[2,null,{"time":"2026-11-04T17:18:47.067683Z"},{"time":"2026-11-04T17:18:47.067683Z"}]]},
{"sql":"SELECT \"sync_client_setting\".\"id\", \"sync_client_setting\".\"token\", \"sync_client_setting\".\"concurrent_count\", \"sync_client_setting\".\"max_bandwidth\", \"sync_client_setting\".\"is_default\", \"sync_client_setting\".\"created_at\", \"sync_client_setting\".\"updated_at\" FROM \"sync_client_settings\" AS \"sync_client_setting\" WHERE (token='tk')","columns":["id","token","concurrent_count","max_bandwidth","is_default","created_at","updated_at"],"rows":[[2,"tk",5,null,false,{"time":"2026-11-04T17:18:47.067683Z"},{"time":"2026-11-04T17:18:47.067683Z"}]]},
{"sql":"SELECT \"sync_client_setting\".\"id\", \"sync_client_setting\".\"token\", \"sync_client_setting\".\"concurrent_count\", \"sync_client_setting\".\"max_bandwidth\", \"sync_client_setting\".\"is_default\", \"sync_client_setting\".\"created_at\", \"sync_client_setting\".\"updated_at\" FROM \"sync_client_settings\" AS \"sync_client_setting\" LIMIT 1","columns":["id","token","concurrent_count","max_bandwidth","is_default","created_at","updated_at"],"rows":[[2,"tk",5,null,false,{"time":"2026-11-04T17:18:47.067683Z"},{"time":"2026-11-04T17:18:47.067683Z"}]]},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectSyncClientSettings_dc258dc"},
{"sql":"DELETE FROM \"sync_client_settings\" AS \"sync_client_setting\" WHERE (1=1)","affected":1},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectSyncClientSettings_dc258dc"}
]`,
		},
	},
})
