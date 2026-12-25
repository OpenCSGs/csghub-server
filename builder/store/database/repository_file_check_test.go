package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestRepositoryFileCheckStore_CreateUpsert(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesRepositoryFileCheck)
	ctx := context.TODO()

	store := database.NewRepoFileCheckStoreWithDB(db)

	err := store.Create(ctx, database.RepositoryFileCheck{
		RepoFileID: 123,
		Message:    "foo",
		Status:     types.SensitiveCheckPass,
	})
	require.Nil(t, err)
	rf := &database.RepositoryFileCheck{}
	err = db.Core.NewSelect().Model(rf).Where("repo_file_id=?", 123).Scan(ctx, rf)
	require.Nil(t, err)
	require.Equal(t, "foo", rf.Message)

	rf.Message = "bar"
	err = store.Upsert(ctx, *rf)
	require.Nil(t, err)
	rf = &database.RepositoryFileCheck{}
	err = db.Core.NewSelect().Model(rf).Where("repo_file_id=?", 123).Scan(ctx, rf)
	require.Nil(t, err)
	require.Equal(t, "bar", rf.Message)

}

// sqlFixturesRepositoryFileCheck shares exact SQL and columns and decodes only the selected test.
var sqlFixturesRepositoryFileCheck = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectRepositoryFileChecks_337308d": `SELECT "repository_file_check"."id", "repository_file_check"."repo_file_id", "repository_file_check"."status", "repository_file_check"."message", "repository_file_check"."created_at", "repository_file_check"."task_id" FROM "repository_file_checks" AS "repository_file_check" WHERE (repo_file_id=123)`,
	},
	Tests: map[string]map[string]string{
		"TestRepositoryFileCheckStore_CreateUpsert": {
			"default": `[
{"sql":"INSERT INTO \"repository_file_checks\" (\"id\", \"repo_file_id\", \"status\", \"message\", \"created_at\", \"task_id\") VALUES (DEFAULT, 123, 1, 'foo', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"task_id\"","columns":["id","created_at","task_id"],"rows":[[1,{"time":"2026-11-04T17:18:45.892087Z"},null]]},
{"columns":["id","repo_file_id","status","message","created_at","task_id"],"rows":[[1,123,1,"foo",{"time":"2026-11-04T17:18:45.892087Z"},null]],"sql_ref":"selectRepositoryFileChecks_337308d"},
{"sql":"INSERT INTO \"repository_file_checks\" AS \"repository_file_check\" (\"id\", \"repo_file_id\", \"status\", \"message\", \"created_at\", \"task_id\") VALUES (1, 123, 1, 'bar', '{{timestamp}}', DEFAULT) ON CONFLICT (repo_file_id) DO UPDATE SET \"repo_file_id\" = EXCLUDED.\"repo_file_id\", \"status\" = EXCLUDED.\"status\", \"message\" = EXCLUDED.\"message\", \"created_at\" = EXCLUDED.\"created_at\", \"task_id\" = EXCLUDED.\"task_id\" RETURNING \"task_id\"","columns":["task_id"],"rows":[[null]]},
{"columns":["id","repo_file_id","status","message","created_at","task_id"],"rows":[[1,123,1,"bar",{"time":"2026-11-04T17:18:45.892087Z"},null]],"sql_ref":"selectRepositoryFileChecks_337308d"}
]`,
		},
	},
})
