package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAccountSyncQuotaStatementStore_CreateGet(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountSyncQuotaStatement)

	ctx := context.TODO()

	_, err := db.Core.NewInsert().Model(&database.AccountSyncQuota{
		UserID:         123,
		RepoCountLimit: 1,
		RepoCountUsed:  4,
	}).Exec(ctx)
	require.Nil(t, err)
	store := database.NewAccountSyncQuotaStatementStoreWithDB(db)

	err = store.Create(ctx, database.AccountSyncQuotaStatement{
		UserID:   123,
		RepoPath: "foo/bar",
	})
	// download reach limit
	require.NotNil(t, err)

	_, err = db.Core.NewUpdate().Model(&database.AccountSyncQuota{
		RepoCountLimit: 4,
		RepoCountUsed:  1,
	}).Where("user_id=?", 123).Exec(ctx)
	require.Nil(t, err)
	err = store.Create(ctx, database.AccountSyncQuotaStatement{
		UserID:   123,
		RepoPath: "foo/bar",
	})
	require.Nil(t, err)

	d := &database.AccountSyncQuotaStatement{}
	err = db.Core.NewSelect().Model(d).Where("user_id=?", 123).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "foo/bar", d.RepoPath)

	s, err := store.Get(ctx, 123, types.AcctQuotaStatementReq{
		RepoPath: "foo/bar",
	})
	require.Nil(t, err)
	require.Equal(t, "foo/bar", s.RepoPath)
}

func TestAccountSyncQuotaStatementStore_CountByRepoPath(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountSyncQuotaStatement)

	ctx := context.TODO()

	// Setup: allow repo creation for multiple users
	_, err := db.Core.NewInsert().Model(&database.AccountSyncQuota{
		UserID:         100,
		RepoCountLimit: 10,
		RepoCountUsed:  0,
	}).Exec(ctx)
	require.Nil(t, err)
	_, err = db.Core.NewInsert().Model(&database.AccountSyncQuota{
		UserID:         101,
		RepoCountLimit: 10,
		RepoCountUsed:  0,
	}).Exec(ctx)
	require.Nil(t, err)

	store := database.NewAccountSyncQuotaStatementStoreWithDB(db)

	err = store.Create(ctx, database.AccountSyncQuotaStatement{
		UserID:   100,
		RepoPath: "ns1/repo-a",
	})
	require.Nil(t, err)

	err = store.Create(ctx, database.AccountSyncQuotaStatement{
		UserID:   101,
		RepoPath: "ns1/repo-a",
	})
	require.Nil(t, err)

	// repo-a appears in 2 records
	count, err := store.CountByRepoPath(ctx, "ns1/repo-a")
	require.Nil(t, err)
	require.Equal(t, 2, count)

	// non-existent path
	count, err = store.CountByRepoPath(ctx, "ns1/nonexistent")
	require.Nil(t, err)
	require.Equal(t, 0, count)
}

// sqlFixturesAccountSyncQuotaStatement shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountSyncQuotaStatement = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertAccountSyncQuotaStatements_0d72f9c": `INSERT INTO "account_sync_quota_statements" ("id", "user_id", "repo_path", "repo_type", "created_at") VALUES (DEFAULT, 123, 'foo/bar', '', DEFAULT) RETURNING "id", "created_at"`,
		"updateStatement_ba111a7":                  `update account_sync_quota set repo_count_used=repo_count_used+1 where user_id = 123 and repo_count_limit>repo_count_used`,
	},
	Tests: map[string]map[string]string{
		"TestAccountSyncQuotaStatementStore_CountByRepoPath": {
			"default": `[
{"sql":"INSERT INTO \"account_sync_quota\" (\"user_id\", \"repo_count_limit\", \"repo_count_used\", \"speed_limit\", \"traffic_limit\", \"traffic_used\") VALUES (100, 10, 0, 0, 0, 0)","affected":1},
{"sql":"INSERT INTO \"account_sync_quota\" (\"user_id\", \"repo_count_limit\", \"repo_count_used\", \"speed_limit\", \"traffic_limit\", \"traffic_used\") VALUES (101, 10, 0, 0, 0, 0)","affected":1},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_sync_quota_statements\" (\"id\", \"user_id\", \"repo_path\", \"repo_type\", \"created_at\") VALUES (DEFAULT, 100, 'ns1/repo-a', '', DEFAULT) RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[3,{"time":"2026-11-04T17:38:11.12458Z"}]]},
{"sql":"update account_sync_quota set repo_count_used=repo_count_used+1 where user_id = 100 and repo_count_limit>repo_count_used","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_sync_quota_statements\" (\"id\", \"user_id\", \"repo_path\", \"repo_type\", \"created_at\") VALUES (DEFAULT, 101, 'ns1/repo-a', '', DEFAULT) RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[4,{"time":"2026-11-04T17:38:11.12458Z"}]]},
{"sql":"update account_sync_quota set repo_count_used=repo_count_used+1 where user_id = 101 and repo_count_limit>repo_count_used","affected":1},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"account_sync_quota_statements\" AS \"account_sync_quota_statement\" WHERE (repo_path = 'ns1/repo-a')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT count(*) FROM \"account_sync_quota_statements\" AS \"account_sync_quota_statement\" WHERE (repo_path = 'ns1/nonexistent')","columns":["count"],"rows":[[0]]}
]`,
		},
		"TestAccountSyncQuotaStatementStore_CreateGet": {
			"default": `[
{"sql":"INSERT INTO \"account_sync_quota\" (\"user_id\", \"repo_count_limit\", \"repo_count_used\", \"speed_limit\", \"traffic_limit\", \"traffic_used\") VALUES (123, 1, 4, 0, 0, 0)","affected":1},
{"tx":"begin"},
{"columns":["id","created_at"],"rows":[[1,{"time":"2026-11-04T17:38:11.091784Z"}]],"sql_ref":"insertAccountSyncQuotaStatements_0d72f9c"},
{"affected":0,"sql_ref":"updateStatement_ba111a7"},
{"tx":"rollback"},
{"sql":"UPDATE \"account_sync_quota\" AS \"account_sync_quota\" SET \"repo_count_limit\" = 4, \"repo_count_used\" = 1, \"speed_limit\" = 0, \"traffic_limit\" = 0, \"traffic_used\" = 0 WHERE (user_id=123)","affected":1},
{"tx":"begin"},
{"columns":["id","created_at"],"rows":[[2,{"time":"2026-11-04T17:38:11.091784Z"}]],"sql_ref":"insertAccountSyncQuotaStatements_0d72f9c"},
{"affected":1,"sql_ref":"updateStatement_ba111a7"},
{"tx":"commit"},
{"sql":"SELECT \"account_sync_quota_statement\".\"id\", \"account_sync_quota_statement\".\"user_id\", \"account_sync_quota_statement\".\"repo_path\", \"account_sync_quota_statement\".\"repo_type\", \"account_sync_quota_statement\".\"created_at\" FROM \"account_sync_quota_statements\" AS \"account_sync_quota_statement\" WHERE (user_id=123)","columns":["id","user_id","repo_path","repo_type","created_at"],"rows":[[2,123,"foo/bar","",{"time":"2026-11-04T17:38:11.091784Z"}]]},
{"sql":"SELECT \"account_sync_quota_statement\".\"id\", \"account_sync_quota_statement\".\"user_id\", \"account_sync_quota_statement\".\"repo_path\", \"account_sync_quota_statement\".\"repo_type\", \"account_sync_quota_statement\".\"created_at\" FROM \"account_sync_quota_statements\" AS \"account_sync_quota_statement\" WHERE (user_id = 123 and repo_path = 'foo/bar' and repo_type = '')","columns":["id","user_id","repo_path","repo_type","created_at"],"rows":[[2,123,"foo/bar","",{"time":"2026-11-04T17:38:11.091784Z"}]]}
]`,
		},
	},
})
