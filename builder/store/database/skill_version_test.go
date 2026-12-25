package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestSkillVersionStore_LatestBySkillIDs(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesSkillVersion)
	ctx := context.TODO()

	store := database.NewSkillVersionStoreWithDB(db)

	_, err := store.Create(ctx, database.SkillVersion{SkillID: 1, Version: "v1.0.0"})
	require.NoError(t, err)
	latestSkillOne, err := store.Create(ctx, database.SkillVersion{SkillID: 1, Version: "v1.1.0"})
	require.NoError(t, err)
	latestSkillTwo, err := store.Create(ctx, database.SkillVersion{SkillID: 2, Version: "v2.0.0"})
	require.NoError(t, err)

	versions, err := store.LatestBySkillIDs(ctx, []int64{1, 2, 3})

	require.NoError(t, err)
	require.Len(t, versions, 2)
	require.Equal(t, latestSkillOne.ID, versions[1].ID)
	require.Equal(t, latestSkillOne.Version, versions[1].Version)
	require.Equal(t, latestSkillTwo.ID, versions[2].ID)
	require.Equal(t, latestSkillTwo.Version, versions[2].Version)
}

// sqlFixturesSkillVersion shares exact SQL and columns and decodes only the selected test.
var sqlFixturesSkillVersion = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Tests: map[string]map[string]string{
		"TestSkillVersionStore_LatestBySkillIDs": {
			"default": `[
{"sql":"INSERT INTO \"skill_versions\" (\"id\", \"skill_id\", \"version\", \"hash\", \"changelog\", \"license\", \"storage_path\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'v1.0.0', '', '', '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:46.715125Z"},{"time":"2026-11-04T17:18:46.715125Z"}]]},
{"sql":"INSERT INTO \"skill_versions\" (\"id\", \"skill_id\", \"version\", \"hash\", \"changelog\", \"license\", \"storage_path\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'v1.1.0', '', '', '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:18:46.715125Z"},{"time":"2026-11-04T17:18:46.715125Z"}]]},
{"sql":"INSERT INTO \"skill_versions\" (\"id\", \"skill_id\", \"version\", \"hash\", \"changelog\", \"license\", \"storage_path\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'v2.0.0', '', '', '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:18:46.715125Z"},{"time":"2026-11-04T17:18:46.715125Z"}]]},
{"sql":"SELECT DISTINCT ON (skill_id) * FROM \"skill_versions\" AS \"skill_version\" WHERE (skill_id IN (1, 2, 3)) ORDER BY \"skill_id\", \"created_at\" DESC, \"id\" DESC","columns":["id","skill_id","version","hash","changelog","license","storage_path","created_at","updated_at"],"rows":[
  [2,1,"v1.1.0","","","","",{"time":"2026-11-04T17:18:46.715125Z"},{"time":"2026-11-04T17:18:46.715125Z"}],
  [3,2,"v2.0.0","","","","",{"time":"2026-11-04T17:18:46.715125Z"},{"time":"2026-11-04T17:18:46.715125Z"}]
]}
]`,
		},
	},
})
