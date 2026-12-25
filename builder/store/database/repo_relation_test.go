package database_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestRepoRelationStore_FromTo(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesRepoRelation)
	ctx := context.TODO()

	store := database.NewRepoRelationsStoreWithDB(db)
	relations := []*database.RepoRelation{
		{FromRepoID: 1, ToRepoID: 2},
		{FromRepoID: 1, ToRepoID: 3},
		{FromRepoID: 1, ToRepoID: 4},
		{FromRepoID: 3, ToRepoID: 5},
	}

	for _, rel := range relations {
		err := db.Core.NewInsert().Model(rel).Scan(ctx, rel)
		require.Nil(t, err)
	}

	rs, err := store.From(ctx, 1)
	require.Nil(t, err)
	ids := []int64{}
	for _, r := range rs {
		ids = append(ids, r.ToRepoID)
	}
	require.ElementsMatch(t, []int64{2, 3, 4}, ids)

	rs, err = store.To(ctx, 5)
	require.Nil(t, err)
	ids = []int64{}
	for _, r := range rs {
		ids = append(ids, r.FromRepoID)
	}
	require.ElementsMatch(t, []int64{3}, ids)

	err = store.Delete(ctx, 1, 3)
	require.Nil(t, err)
	rs, err = store.From(ctx, 1)
	require.Nil(t, err)
	ids = []int64{}
	for _, r := range rs {
		ids = append(ids, r.ToRepoID)
	}
	require.ElementsMatch(t, []int64{2, 4}, ids)

}

// TestRepoRelationStore_Override owns setup and SQL expectations for each selected scenario.
func TestRepoRelationStore_Override(t *testing.T) {
	t.Parallel()
	sqlFixturesRepoRelation.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4DB := newFixtureStoreDB(t, sqlFixturesRepoRelation)
		cases := []struct {
			from        int64
			to          []int64
			expected1To []int64
			expected3To []int64
		}{
			{1, nil, []int64{}, []int64{5}},
			{1, []int64{2}, []int64{2}, []int64{5}},
			{1, []int64{5}, []int64{5}, []int64{5}},
			{1, []int64{2, 3}, []int64{2, 3}, []int64{5}},
		}

		for _, c := range cases {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: fmt.Sprintf("%+v", c), Run: func() {
				db := phase4DB

				ctx := context.TODO()

				store := database.NewRepoRelationsStoreWithDB(db)
				relations := []*database.RepoRelation{
					{FromRepoID: 1, ToRepoID: 2},
					{FromRepoID: 1, ToRepoID: 3},
					{FromRepoID: 1, ToRepoID: 4},
					{FromRepoID: 3, ToRepoID: 5},
				}

				for _, rel := range relations {
					err := db.Core.NewInsert().Model(rel).Scan(ctx, rel)
					require.Nil(t, err)
				}

				err := store.Override(ctx, c.from, c.to...)
				require.Nil(t, err)

				rs, err := store.From(ctx, 1)
				require.Nil(t, err)
				ids := []int64{}
				for _, r := range rs {
					ids = append(ids, r.ToRepoID)
				}
				require.ElementsMatch(t, c.expected1To, ids)

				rs, err = store.From(ctx, 3)
				require.Nil(t, err)
				ids = []int64{}
				for _, r := range rs {
					ids = append(ids, r.ToRepoID)
				}
				require.ElementsMatch(t, c.expected3To, ids)
			}})
		}
		return fixtureCases
	})
}

// sqlFixturesRepoRelation shares exact SQL and columns and decodes only the selected test.
var sqlFixturesRepoRelation = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertRepoRelations_8c687bb": `INSERT INTO "repo_relations" ("id", "from_repo_id", "to_repo_id") VALUES (DEFAULT, 1, 2) RETURNING "id"`,
		"insertRepoRelations_1a7f22b": `INSERT INTO "repo_relations" ("id", "from_repo_id", "to_repo_id") VALUES (DEFAULT, 1, 3) RETURNING "id"`,
		"insertRepoRelations_e511391": `INSERT INTO "repo_relations" ("id", "from_repo_id", "to_repo_id") VALUES (DEFAULT, 1, 4) RETURNING "id"`,
		"insertRepoRelations_7b35996": `INSERT INTO "repo_relations" ("id", "from_repo_id", "to_repo_id") VALUES (DEFAULT, 3, 5) RETURNING "id"`,
		"selectRepoRelations_d114fd1": `SELECT "repo_relation"."id", "repo_relation"."from_repo_id", "repo_relation"."to_repo_id" FROM "repo_relations" AS "repo_relation" WHERE (from_repo_id = 1)`,
		"deleteRepoRelations_1073bd0": `DELETE FROM "repo_relations" AS "repo_relation" WHERE (from_repo_id = 1)`,
		"selectRepoRelations_9f99e19": `SELECT "repo_relation"."id", "repo_relation"."from_repo_id", "repo_relation"."to_repo_id" FROM "repo_relations" AS "repo_relation" WHERE (from_repo_id = 3)`,
	},
	Tests: map[string]map[string]string{
		"TestRepoRelationStore_FromTo": {
			"default": `[
{"columns":["id"],"rows":[[1]],"sql_ref":"insertRepoRelations_8c687bb"},
{"columns":["id"],"rows":[[2]],"sql_ref":"insertRepoRelations_1a7f22b"},
{"columns":["id"],"rows":[[3]],"sql_ref":"insertRepoRelations_e511391"},
{"columns":["id"],"rows":[[4]],"sql_ref":"insertRepoRelations_7b35996"},
{"columns":["id","from_repo_id","to_repo_id"],"sql_ref":"selectRepoRelations_d114fd1","rows":[
  [1,1,2],
  [2,1,3],
  [3,1,4]
]},
{"sql":"SELECT \"repo_relation\".\"id\", \"repo_relation\".\"from_repo_id\", \"repo_relation\".\"to_repo_id\" FROM \"repo_relations\" AS \"repo_relation\" WHERE (to_repo_id = 5)","columns":["id","from_repo_id","to_repo_id"],"rows":[[4,3,5]]},
{"sql":"DELETE FROM \"repo_relations\" AS \"repo_relation\" WHERE (from_repo_id = 1 and to_repo_id = 3)","affected":1},
{"columns":["id","from_repo_id","to_repo_id"],"sql_ref":"selectRepoRelations_d114fd1","rows":[
  [1,1,2],
  [3,1,4]
]}
]`,
		},
		"TestRepoRelationStore_Override/{from:1_to:[]_expected1To:[]_expected3To:[5]}": {
			"default": `[
{"columns":["id"],"rows":[[1]],"sql_ref":"insertRepoRelations_8c687bb"},
{"columns":["id"],"rows":[[2]],"sql_ref":"insertRepoRelations_1a7f22b"},
{"columns":["id"],"rows":[[3]],"sql_ref":"insertRepoRelations_e511391"},
{"columns":["id"],"rows":[[4]],"sql_ref":"insertRepoRelations_7b35996"},
{"tx":"begin"},
{"affected":3,"sql_ref":"deleteRepoRelations_1073bd0"},
{"tx":"commit"},
{"columns":["id","from_repo_id","to_repo_id"],"sql_ref":"selectRepoRelations_d114fd1"},
{"columns":["id","from_repo_id","to_repo_id"],"rows":[[4,3,5]],"sql_ref":"selectRepoRelations_9f99e19"}
]`,
		},
		"TestRepoRelationStore_Override/{from:1_to:[2]_expected1To:[2]_expected3To:[5]}": {
			"default": `[
{"columns":["id"],"rows":[[5]],"sql_ref":"insertRepoRelations_8c687bb"},
{"columns":["id"],"rows":[[6]],"sql_ref":"insertRepoRelations_1a7f22b"},
{"columns":["id"],"rows":[[7]],"sql_ref":"insertRepoRelations_e511391"},
{"columns":["id"],"rows":[[8]],"sql_ref":"insertRepoRelations_7b35996"},
{"tx":"begin"},
{"affected":3,"sql_ref":"deleteRepoRelations_1073bd0"},
{"columns":["id"],"rows":[[9]],"sql_ref":"insertRepoRelations_8c687bb"},
{"tx":"commit"},
{"columns":["id","from_repo_id","to_repo_id"],"rows":[[9,1,2]],"sql_ref":"selectRepoRelations_d114fd1"},
{"columns":["id","from_repo_id","to_repo_id"],"rows":[[8,3,5]],"sql_ref":"selectRepoRelations_9f99e19"}
]`,
		},
		"TestRepoRelationStore_Override/{from:1_to:[5]_expected1To:[5]_expected3To:[5]}": {
			"default": `[
{"columns":["id"],"rows":[[10]],"sql_ref":"insertRepoRelations_8c687bb"},
{"columns":["id"],"rows":[[11]],"sql_ref":"insertRepoRelations_1a7f22b"},
{"columns":["id"],"rows":[[12]],"sql_ref":"insertRepoRelations_e511391"},
{"columns":["id"],"rows":[[13]],"sql_ref":"insertRepoRelations_7b35996"},
{"tx":"begin"},
{"affected":3,"sql_ref":"deleteRepoRelations_1073bd0"},
{"sql":"INSERT INTO \"repo_relations\" (\"id\", \"from_repo_id\", \"to_repo_id\") VALUES (DEFAULT, 1, 5) RETURNING \"id\"","columns":["id"],"rows":[[14]]},
{"tx":"commit"},
{"columns":["id","from_repo_id","to_repo_id"],"rows":[[14,1,5]],"sql_ref":"selectRepoRelations_d114fd1"},
{"columns":["id","from_repo_id","to_repo_id"],"rows":[[13,3,5]],"sql_ref":"selectRepoRelations_9f99e19"}
]`,
		},
		"TestRepoRelationStore_Override/{from:1_to:[2_3]_expected1To:[2_3]_expected3To:[5]}": {
			"default": `[
{"columns":["id"],"rows":[[15]],"sql_ref":"insertRepoRelations_8c687bb"},
{"columns":["id"],"rows":[[16]],"sql_ref":"insertRepoRelations_1a7f22b"},
{"columns":["id"],"rows":[[17]],"sql_ref":"insertRepoRelations_e511391"},
{"columns":["id"],"rows":[[18]],"sql_ref":"insertRepoRelations_7b35996"},
{"tx":"begin"},
{"affected":3,"sql_ref":"deleteRepoRelations_1073bd0"},
{"sql":"INSERT INTO \"repo_relations\" (\"id\", \"from_repo_id\", \"to_repo_id\") VALUES (DEFAULT, 1, 2), (DEFAULT, 1, 3) RETURNING \"id\"","columns":["id"],"rows":[[19],[20]]},
{"tx":"commit"},
{"columns":["id","from_repo_id","to_repo_id"],"sql_ref":"selectRepoRelations_d114fd1","rows":[[19,1,2],[20,1,3]]},
{"columns":["id","from_repo_id","to_repo_id"],"rows":[[18,3,5]],"sql_ref":"selectRepoRelations_9f99e19"}
]`,
		},
	},
})
