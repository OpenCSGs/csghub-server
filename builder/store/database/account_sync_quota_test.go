package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestAccountSyncQuotaStore_CURD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountSyncQuota)
	ctx := context.TODO()

	store := database.NewAccountSyncQuotaStoreWithDB(db)

	err := store.Create(ctx, database.AccountSyncQuota{
		UserID:        123,
		RepoCountUsed: 6,
	})
	require.Nil(t, err)

	d := &database.AccountSyncQuota{}
	err = db.Core.NewSelect().Model(d).Where("user_id=?", 123).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, int64(6), d.RepoCountUsed)

	d, err = store.GetByID(ctx, 123)
	require.Nil(t, err)
	require.Equal(t, int64(6), d.RepoCountUsed)

	_, err = store.Update(ctx, database.AccountSyncQuota{
		UserID:        123,
		RepoCountUsed: 3,
	})
	require.Nil(t, err)
	d = &database.AccountSyncQuota{}
	err = db.Core.NewSelect().Model(d).Where("user_id=?", 123).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, int64(6), d.RepoCountUsed)

	_, err = store.Update(ctx, database.AccountSyncQuota{
		UserID:         123,
		RepoCountLimit: 3,
	})
	require.Nil(t, err)
	d = &database.AccountSyncQuota{}
	err = db.Core.NewSelect().Model(d).Where("user_id=?", 123).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, int64(3), d.RepoCountLimit)

	all, err := store.ListAllByUserID(ctx, 123)
	require.Nil(t, err)
	require.Equal(t, 1, len(all))
	require.Equal(t, int64(3), all[0].RepoCountLimit)

	err = store.Delete(ctx, database.AccountSyncQuota{
		UserID:        123,
		RepoCountUsed: 3,
	})
	require.Nil(t, err)
	d = &database.AccountSyncQuota{}
	err = db.Core.NewSelect().Model(d).Where("user_id=?", 123).Scan(ctx)
	require.NotNil(t, err)
}

func TestAccountSyncQuotaStore_IncreaseRepoLimit(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountSyncQuota)
	ctx := context.TODO()

	store := database.NewAccountSyncQuotaStoreWithDB(db)

	initialQuota := database.AccountSyncQuota{
		UserID:         456,
		RepoCountLimit: 10,
		RepoCountUsed:  0,
		SpeedLimit:     100,
		TrafficLimit:   1000,
		TrafficUsed:    0,
	}
	err := store.Create(ctx, initialQuota)
	require.NoError(t, err)

	increment := int64(5)
	err = store.IncreaseRepoLimit(ctx, initialQuota.UserID, increment)
	require.NoError(t, err)

	updatedQuota, err := store.GetByID(ctx, initialQuota.UserID)
	require.NoError(t, err)
	require.Equal(t, initialQuota.RepoCountLimit+increment, updatedQuota.RepoCountLimit)

	nonExistentUserID := int64(999999)
	err = store.IncreaseRepoLimit(ctx, nonExistentUserID, increment)
	require.NoError(t, err)
}

// sqlFixturesAccountSyncQuota shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountSyncQuota = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountSyncQuota_49f30c5": `SELECT "account_sync_quota"."user_id", "account_sync_quota"."repo_count_limit", "account_sync_quota"."repo_count_used", "account_sync_quota"."speed_limit", "account_sync_quota"."traffic_limit", "account_sync_quota"."traffic_used" FROM "account_sync_quota" WHERE (user_id=123)`,
		"selectAccountSyncQuota_7ac25a3": `SELECT "account_sync_quota"."user_id", "account_sync_quota"."repo_count_limit", "account_sync_quota"."repo_count_used", "account_sync_quota"."speed_limit", "account_sync_quota"."traffic_limit", "account_sync_quota"."traffic_used" FROM "account_sync_quota" WHERE (user_id = 123)`,
	},
	Columns: map[string][]string{
		"accountSyncQuotaFields_797368e": {"user_id", "repo_count_limit", "repo_count_used", "speed_limit", "traffic_limit", "traffic_used"},
	},
	Tests: map[string]map[string]string{
		"TestAccountSyncQuotaStore_CURD": {
			"default": `[
{"sql":"INSERT INTO \"account_sync_quota\" (\"user_id\", \"repo_count_limit\", \"repo_count_used\", \"speed_limit\", \"traffic_limit\", \"traffic_used\") VALUES (123, 0, 6, 0, 0, 0)","affected":1},
{"rows":[[123,0,6,0,0,0]],"sql_ref":"selectAccountSyncQuota_49f30c5","columns_ref":"accountSyncQuotaFields_797368e"},
{"rows":[[123,0,6,0,0,0]],"sql_ref":"selectAccountSyncQuota_7ac25a3","columns_ref":"accountSyncQuotaFields_797368e"},
{"sql":"UPDATE \"account_sync_quota\" AS \"account_sync_quota\" SET \"repo_count_limit\" = 0, \"speed_limit\" = 0, \"traffic_limit\" = 0 WHERE (\"account_sync_quota\".\"user_id\" = 123)","affected":1},
{"rows":[[123,0,6,0,0,0]],"sql_ref":"selectAccountSyncQuota_49f30c5","columns_ref":"accountSyncQuotaFields_797368e"},
{"sql":"UPDATE \"account_sync_quota\" AS \"account_sync_quota\" SET \"repo_count_limit\" = 3, \"speed_limit\" = 0, \"traffic_limit\" = 0 WHERE (\"account_sync_quota\".\"user_id\" = 123)","affected":1},
{"rows":[[123,3,6,0,0,0]],"sql_ref":"selectAccountSyncQuota_49f30c5","columns_ref":"accountSyncQuotaFields_797368e"},
{"rows":[[123,3,6,0,0,0]],"sql_ref":"selectAccountSyncQuota_7ac25a3","columns_ref":"accountSyncQuotaFields_797368e"},
{"sql":"DELETE FROM \"account_sync_quota\" AS \"account_sync_quota\" WHERE (\"account_sync_quota\".\"user_id\" = 123)","affected":1},
{"sql_ref":"selectAccountSyncQuota_49f30c5","columns_ref":"accountSyncQuotaFields_797368e"}
]`,
		},
		"TestAccountSyncQuotaStore_IncreaseRepoLimit": {
			"default": `[
{"sql":"INSERT INTO \"account_sync_quota\" (\"user_id\", \"repo_count_limit\", \"repo_count_used\", \"speed_limit\", \"traffic_limit\", \"traffic_used\") VALUES (456, 10, 0, 100, 1000, 0)","affected":1},
{"sql":"UPDATE \"account_sync_quota\" AS \"account_sync_quota\" SET repo_count_limit = repo_count_limit + 5 WHERE (user_id = 456)","affected":1},
{"sql":"SELECT \"account_sync_quota\".\"user_id\", \"account_sync_quota\".\"repo_count_limit\", \"account_sync_quota\".\"repo_count_used\", \"account_sync_quota\".\"speed_limit\", \"account_sync_quota\".\"traffic_limit\", \"account_sync_quota\".\"traffic_used\" FROM \"account_sync_quota\" WHERE (user_id = 456)","rows":[[456,15,0,100,1000,0]],"columns_ref":"accountSyncQuotaFields_797368e"},
{"sql":"UPDATE \"account_sync_quota\" AS \"account_sync_quota\" SET repo_count_limit = repo_count_limit + 5 WHERE (user_id = 999999)","affected":0}
]`,
		},
	},
})
