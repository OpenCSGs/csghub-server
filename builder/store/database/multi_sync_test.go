package database_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestMultiSyncStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesMultiSync)
	ctx := context.TODO()

	store := database.NewMultiSyncStoreWithDB(db)

	_, err := store.Create(ctx, database.SyncVersion{
		Version:  123,
		SourceID: 1,
		RepoPath: "a",
		RepoType: types.ModelRepo,
	})
	require.Nil(t, err)

	sv := &database.SyncVersion{}
	err = db.Core.NewSelect().Model(sv).Where("version=?", 123).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, 123, int(sv.Version))

	_, err = store.Create(ctx, database.SyncVersion{
		Version:  103,
		SourceID: 1,
		RepoPath: "a",
		RepoType: types.ModelRepo,
	})
	require.Nil(t, err)
	_, err = store.Create(ctx, database.SyncVersion{
		Version:  143,
		SourceID: 1,
		RepoPath: "a",
		RepoType: types.ModelRepo,
	})
	require.Nil(t, err)
	svs, err := store.GetAfter(ctx, 123, 1)
	require.Nil(t, err)
	require.Equal(t, len(svs), 1)
	require.Equal(t, 143, int(svs[0].Version))

	svv, err := store.GetLatest(ctx)
	require.Nil(t, err)
	require.Equal(t, 143, int(svv.Version))

	svs, err = store.GetAfterDistinct(ctx, 100)
	require.Nil(t, err)
	require.Equal(t, len(svs), 1)
	require.True(t, int(svs[0].Version) > 100)

}

func TestMultiSyncStore_GetNotCompletedDistinct(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesMultiSync)
	ctx := context.TODO()

	store := database.NewMultiSyncStoreWithDB(db)

	// Create test data with different combinations of (source_id, repo_path, repo_type)
	// and different completion status

	// Group 1: source_id=1, repo_path="repo1", repo_type=ModelRepo
	// Create multiple versions, some completed, some not
	_, err := store.Create(ctx, database.SyncVersion{
		Version:   100,
		SourceID:  1,
		RepoPath:  "repo1",
		RepoType:  types.ModelRepo,
		Completed: true, // completed, should not be returned
	})
	require.Nil(t, err)

	_, err = store.Create(ctx, database.SyncVersion{
		Version:   110,
		SourceID:  1,
		RepoPath:  "repo1",
		RepoType:  types.ModelRepo,
		Completed: false, // not completed, lower version
	})
	require.Nil(t, err)

	_, err = store.Create(ctx, database.SyncVersion{
		Version:   120,
		SourceID:  1,
		RepoPath:  "repo1",
		RepoType:  types.ModelRepo,
		Completed: false, // not completed, highest version for this group
	})
	require.Nil(t, err)

	// Group 2: source_id=1, repo_path="repo2", repo_type=ModelRepo
	_, err = store.Create(ctx, database.SyncVersion{
		Version:   200,
		SourceID:  1,
		RepoPath:  "repo2",
		RepoType:  types.ModelRepo,
		Completed: false, // not completed, should be returned
	})
	require.Nil(t, err)

	// Group 3: source_id=2, repo_path="repo1", repo_type=ModelRepo (different source_id)
	_, err = store.Create(ctx, database.SyncVersion{
		Version:   150,
		SourceID:  2,
		RepoPath:  "repo1",
		RepoType:  types.ModelRepo,
		Completed: false, // not completed, should be returned
	})
	require.Nil(t, err)

	// Group 4: source_id=1, repo_path="repo1", repo_type=DatasetRepo (different repo_type)
	_, err = store.Create(ctx, database.SyncVersion{
		Version:   130,
		SourceID:  1,
		RepoPath:  "repo1",
		RepoType:  types.DatasetRepo,
		Completed: false, // not completed, should be returned
	})
	require.Nil(t, err)

	// Group 5: All completed, should not be returned
	_, err = store.Create(ctx, database.SyncVersion{
		Version:   300,
		SourceID:  3,
		RepoPath:  "repo3",
		RepoType:  types.ModelRepo,
		Completed: true, // completed, should not be returned
	})
	require.Nil(t, err)

	// Call GetNotCompletedDistinct
	results, err := store.GetNotCompletedDistinct(ctx)
	require.Nil(t, err)

	// Should return 4 records (one for each distinct group that has uncompleted versions)
	require.Equal(t, 4, len(results))

	// Create a map to verify the results
	resultMap := make(map[string]int64)
	for _, result := range results {
		key := fmt.Sprintf("%d-%s-%s", result.SourceID, result.RepoPath, result.RepoType)
		resultMap[key] = result.Version
		// All results should have Completed = false
		require.False(t, result.Completed)
	}

	// Verify that we get the maximum version for each group
	require.Equal(t, int64(120), resultMap["1-repo1-model"])   // highest version for group 1
	require.Equal(t, int64(200), resultMap["1-repo2-model"])   // only version for group 2
	require.Equal(t, int64(150), resultMap["2-repo1-model"])   // only version for group 3
	require.Equal(t, int64(130), resultMap["1-repo1-dataset"]) // only version for group 4
}

// sqlFixturesMultiSync shares exact SQL and columns and decodes only the selected test.
var sqlFixturesMultiSync = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Columns: map[string][]string{
		"syncVersionsFields_c83c293": {"version", "source_id", "repo_path", "repo_type", "last_modified_at", "change_log", "completed"},
	},
	Tests: map[string]map[string]string{
		"TestMultiSyncStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"sync_versions\" (\"version\", \"source_id\", \"repo_path\", \"repo_type\", \"last_modified_at\", \"change_log\", \"completed\") VALUES (123, 1, 'a', 'model', '0001-01-01 00:00:00+00:00', '', FALSE)","affected":1},
{"sql":"SELECT \"sync_version\".\"version\", \"sync_version\".\"source_id\", \"sync_version\".\"repo_path\", \"sync_version\".\"repo_type\", \"sync_version\".\"last_modified_at\", \"sync_version\".\"change_log\", \"sync_version\".\"completed\" FROM \"sync_versions\" AS \"sync_version\" WHERE (version=123)","rows":[[123,1,"a","model",{"time":"0001-01-01T00:00:00Z"},"",false]],"columns_ref":"syncVersionsFields_c83c293"},
{"sql":"INSERT INTO \"sync_versions\" (\"version\", \"source_id\", \"repo_path\", \"repo_type\", \"last_modified_at\", \"change_log\", \"completed\") VALUES (103, 1, 'a', 'model', '0001-01-01 00:00:00+00:00', '', FALSE)","affected":1},
{"sql":"INSERT INTO \"sync_versions\" (\"version\", \"source_id\", \"repo_path\", \"repo_type\", \"last_modified_at\", \"change_log\", \"completed\") VALUES (143, 1, 'a', 'model', '0001-01-01 00:00:00+00:00', '', FALSE)","affected":1},
{"sql":"SELECT \"sync_version\".\"version\", \"sync_version\".\"source_id\", \"sync_version\".\"repo_path\", \"sync_version\".\"repo_type\", \"sync_version\".\"last_modified_at\", \"sync_version\".\"change_log\", \"sync_version\".\"completed\" FROM \"sync_versions\" AS \"sync_version\" WHERE (version > 123) ORDER BY \"version\" asc LIMIT 1","rows":[[143,1,"a","model",{"time":"0001-01-01T00:00:00Z"},"",false]],"columns_ref":"syncVersionsFields_c83c293"},
{"sql":"SELECT \"sync_version\".\"version\", \"sync_version\".\"source_id\", \"sync_version\".\"repo_path\", \"sync_version\".\"repo_type\", \"sync_version\".\"last_modified_at\", \"sync_version\".\"change_log\", \"sync_version\".\"completed\" FROM \"sync_versions\" AS \"sync_version\" ORDER BY \"version\" desc LIMIT 1","rows":[[143,1,"a","model",{"time":"0001-01-01T00:00:00Z"},"",false]],"columns_ref":"syncVersionsFields_c83c293"},
{"sql":"SELECT DISTINCT ON (source_id, repo_path, repo_type) version, source_id, repo_path, repo_type, last_modified_at, change_log FROM \"sync_versions\" AS \"sync_version\" WHERE (version > 100) ORDER BY \"source_id\", \"repo_path\", \"repo_type\", \"version\" DESC","columns":["version","source_id","repo_path","repo_type","last_modified_at","change_log"],"rows":[[143,1,"a","model",{"time":"0001-01-01T00:00:00Z"},""]]}
]`,
		},
		"TestMultiSyncStore_GetNotCompletedDistinct": {
			"default": `[
{"sql":"INSERT INTO \"sync_versions\" (\"version\", \"source_id\", \"repo_path\", \"repo_type\", \"last_modified_at\", \"change_log\", \"completed\") VALUES (100, 1, 'repo1', 'model', '0001-01-01 00:00:00+00:00', '', TRUE)","affected":1},
{"sql":"INSERT INTO \"sync_versions\" (\"version\", \"source_id\", \"repo_path\", \"repo_type\", \"last_modified_at\", \"change_log\", \"completed\") VALUES (110, 1, 'repo1', 'model', '0001-01-01 00:00:00+00:00', '', FALSE)","affected":1},
{"sql":"INSERT INTO \"sync_versions\" (\"version\", \"source_id\", \"repo_path\", \"repo_type\", \"last_modified_at\", \"change_log\", \"completed\") VALUES (120, 1, 'repo1', 'model', '0001-01-01 00:00:00+00:00', '', FALSE)","affected":1},
{"sql":"INSERT INTO \"sync_versions\" (\"version\", \"source_id\", \"repo_path\", \"repo_type\", \"last_modified_at\", \"change_log\", \"completed\") VALUES (200, 1, 'repo2', 'model', '0001-01-01 00:00:00+00:00', '', FALSE)","affected":1},
{"sql":"INSERT INTO \"sync_versions\" (\"version\", \"source_id\", \"repo_path\", \"repo_type\", \"last_modified_at\", \"change_log\", \"completed\") VALUES (150, 2, 'repo1', 'model', '0001-01-01 00:00:00+00:00', '', FALSE)","affected":1},
{"sql":"INSERT INTO \"sync_versions\" (\"version\", \"source_id\", \"repo_path\", \"repo_type\", \"last_modified_at\", \"change_log\", \"completed\") VALUES (130, 1, 'repo1', 'dataset', '0001-01-01 00:00:00+00:00', '', FALSE)","affected":1},
{"sql":"INSERT INTO \"sync_versions\" (\"version\", \"source_id\", \"repo_path\", \"repo_type\", \"last_modified_at\", \"change_log\", \"completed\") VALUES (300, 3, 'repo3', 'model', '0001-01-01 00:00:00+00:00', '', TRUE)","affected":1},
{"sql":"SELECT DISTINCT ON (source_id, repo_path, repo_type) version, source_id, repo_path, repo_type, last_modified_at, change_log FROM \"sync_versions\" AS \"sync_version\" WHERE (completed = FALSE) ORDER BY \"source_id\", \"repo_path\", \"repo_type\", \"version\" DESC","columns":["version","source_id","repo_path","repo_type","last_modified_at","change_log"],"rows":[
  [130,1,"repo1","dataset",{"time":"0001-01-01T00:00:00Z"},""],
  [120,1,"repo1","model",{"time":"0001-01-01T00:00:00Z"},""],
  [200,1,"repo2","model",{"time":"0001-01-01T00:00:00Z"},""],
  [150,2,"repo1","model",{"time":"0001-01-01T00:00:00Z"},""]
]}
]`,
		},
	},
})
