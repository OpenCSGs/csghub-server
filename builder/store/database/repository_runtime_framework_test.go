package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestRepoRuntimeFrameworkStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesRepositoryRuntimeFramework)

	ctx := context.TODO()

	store := database.NewRepositoriesRuntimeFrameworkWithDB(db)
	err := store.Add(ctx, 123, 456, 1)
	require.Nil(t, err)

	rf := &database.RepositoriesRuntimeFramework{}
	err = db.Core.NewSelect().Model(rf).Where("repo_id=?", 456).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, 456, int(rf.RepoID))

	rfs, err := store.GetByIDsAndType(ctx, 123, 456, 1)
	require.Nil(t, err)
	require.Equal(t, 1, len(rfs))
	require.Equal(t, 456, int(rfs[0].RepoID))

	rfs, err = store.ListRepoIDsByType(ctx, 1)
	require.Nil(t, err)
	require.Equal(t, 1, len(rfs))
	require.Equal(t, 456, int(rfs[0].RepoID))
	rfs, err = store.ListRepoIDsByType(ctx, 2)
	require.Nil(t, err)
	require.Equal(t, 0, len(rfs))

	rfs, err = store.GetByRepoIDsAndType(ctx, 456, 1)
	require.Nil(t, err)
	require.Equal(t, 1, len(rfs))
	require.Equal(t, 456, int(rfs[0].RepoID))
	rfs, err = store.GetByRepoIDsAndType(ctx, 456, 2)
	require.Nil(t, err)
	require.Equal(t, 0, len(rfs))

	rfs, err = store.GetByRepoIDs(ctx, 456)
	require.Nil(t, err)
	require.Equal(t, 1, len(rfs))
	require.Equal(t, 456, int(rfs[0].RepoID))

	err = store.Delete(ctx, 123, 456, 1)
	require.Nil(t, err)
	rfs, err = store.GetByIDsAndType(ctx, 123, 456, 1)
	require.Nil(t, err)
	require.Equal(t, 0, len(rfs))

	err = store.Add(ctx, 123, 456, 1)
	require.Nil(t, err)
	err = store.DeleteByRepoID(ctx, 456)
	require.Nil(t, err)
	rfs, err = store.GetByIDsAndType(ctx, 123, 456, 1)
	require.Nil(t, err)
	require.Equal(t, 0, len(rfs))
}

// sqlFixturesRepositoryRuntimeFramework shares exact SQL and columns and decodes only the selected test.
var sqlFixturesRepositoryRuntimeFramework = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectRepositoriesRuntimeFrameworks_e0e4e04": `SELECT "repositories_runtime_framework"."id", "repositories_runtime_framework"."runtime_framework_id", "repositories_runtime_framework"."repo_id", "repositories_runtime_framework"."type" FROM "repositories_runtime_frameworks" AS "repositories_runtime_framework" WHERE (repo_id=456)`,
		"selectRepositoriesRuntimeFrameworks_2646ea3": `SELECT "repositories_runtime_framework"."id", "repositories_runtime_framework"."runtime_framework_id", "repositories_runtime_framework"."repo_id", "repositories_runtime_framework"."type" FROM "repositories_runtime_frameworks" AS "repositories_runtime_framework" WHERE (type = 1 and repo_id=456 and runtime_framework_id = 123)`,
	},
	Tests: map[string]map[string]string{
		"TestRepoRuntimeFrameworkStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"repositories_runtime_frameworks\" (\"id\", \"runtime_framework_id\", \"repo_id\", \"type\") VALUES (DEFAULT, 123, 456, 1) RETURNING \"id\"","columns":["id"],"rows":[[1]]},
{"columns":["id","runtime_framework_id","repo_id","type"],"rows":[[1,123,456,1]],"sql_ref":"selectRepositoriesRuntimeFrameworks_e0e4e04"},
{"columns":["id","runtime_framework_id","repo_id","type"],"rows":[[1,123,456,1]],"sql_ref":"selectRepositoriesRuntimeFrameworks_2646ea3"},
{"sql":"SELECT \"repositories_runtime_framework\".\"id\", \"repositories_runtime_framework\".\"runtime_framework_id\", \"repositories_runtime_framework\".\"repo_id\", \"repositories_runtime_framework\".\"type\" FROM \"repositories_runtime_frameworks\" AS \"repositories_runtime_framework\" WHERE (type = 1)","columns":["id","runtime_framework_id","repo_id","type"],"rows":[[1,123,456,1]]},
{"sql":"SELECT \"repositories_runtime_framework\".\"id\", \"repositories_runtime_framework\".\"runtime_framework_id\", \"repositories_runtime_framework\".\"repo_id\", \"repositories_runtime_framework\".\"type\" FROM \"repositories_runtime_frameworks\" AS \"repositories_runtime_framework\" WHERE (type = 2)","columns":["id","runtime_framework_id","repo_id","type"]},
{"sql":"SELECT \"repositories_runtime_framework\".\"id\", \"repositories_runtime_framework\".\"runtime_framework_id\", \"repositories_runtime_framework\".\"repo_id\", \"repositories_runtime_framework\".\"type\" FROM \"repositories_runtime_frameworks\" AS \"repositories_runtime_framework\" WHERE (type = 1 and repo_id=456)","columns":["id","runtime_framework_id","repo_id","type"],"rows":[[1,123,456,1]]},
{"sql":"SELECT \"repositories_runtime_framework\".\"id\", \"repositories_runtime_framework\".\"runtime_framework_id\", \"repositories_runtime_framework\".\"repo_id\", \"repositories_runtime_framework\".\"type\" FROM \"repositories_runtime_frameworks\" AS \"repositories_runtime_framework\" WHERE (type = 2 and repo_id=456)","columns":["id","runtime_framework_id","repo_id","type"]},
{"columns":["id","runtime_framework_id","repo_id","type"],"rows":[[1,123,456,1]],"sql_ref":"selectRepositoriesRuntimeFrameworks_e0e4e04"},
{"sql":"delete from repositories_runtime_frameworks where type = 1 and repo_id = 456 and runtime_framework_id = 123","affected":1},
{"columns":["id","runtime_framework_id","repo_id","type"],"sql_ref":"selectRepositoriesRuntimeFrameworks_2646ea3"},
{"sql":"INSERT INTO \"repositories_runtime_frameworks\" (\"id\", \"runtime_framework_id\", \"repo_id\", \"type\") VALUES (DEFAULT, 123, 456, 1) RETURNING \"id\"","columns":["id"],"rows":[[2]]},
{"sql":"DELETE FROM \"repositories_runtime_frameworks\" AS \"repositories_runtime_framework\" WHERE (repo_id = 456)","affected":1},
{"columns":["id","runtime_framework_id","repo_id","type"],"sql_ref":"selectRepositoriesRuntimeFrameworks_2646ea3"}
]`,
		},
	},
})
