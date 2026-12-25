package database_test

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestRecomStore_All(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesRecom)
	ctx := context.TODO()

	store := database.NewRecomStoreWithDB(db)

	err := store.UpsertScore(ctx, []*database.RecomRepoScore{
		{RepositoryID: 123, WeightName: database.RecomWeightFreshness, Score: 1},
	})
	require.Nil(t, err)
	repoScore, err := store.FindByRepoIDs(ctx, []int64{123})
	require.Nil(t, err)
	require.Equal(t, float64(1), repoScore[0].Score)

	err = store.UpsertScore(ctx, []*database.RecomRepoScore{
		//change repo 1 weight1 score to 2
		{RepositoryID: 123, WeightName: database.RecomWeightFreshness, Score: 2},
		// new repo 1 weight2 score
		{RepositoryID: 123, WeightName: database.RecomWeightDownloads, Score: 2},
	})
	require.Nil(t, err)
	err = store.UpsertScore(ctx, []*database.RecomRepoScore{
		{RepositoryID: 456, WeightName: database.RecomWeightFreshness, Score: 1},
		{RepositoryID: 789, WeightName: database.RecomWeightOp, Score: 300},
	})
	require.Nil(t, err)

	m, err := store.LoadRepoOpWeights(ctx, []int64{789})
	require.Nil(t, err)
	require.Equal(t, m, map[int64]int{789: 300})

	scores, err := store.FindByRepoIDs(ctx, []int64{123, 456, 789})
	require.Nil(t, err)
	require.Equal(t, 4, len(scores))
	var scoresToCompare []*database.RecomRepoScore
	for _, score := range scores {
		scoresToCompare = append(scoresToCompare, &database.RecomRepoScore{
			RepositoryID: score.RepositoryID,
			WeightName:   score.WeightName,
			Score:        score.Score,
		})
	}
	require.Contains(t, scoresToCompare, &database.RecomRepoScore{RepositoryID: 123, WeightName: database.RecomWeightFreshness, Score: 2})
	require.Contains(t, scoresToCompare, &database.RecomRepoScore{RepositoryID: 123, WeightName: database.RecomWeightDownloads, Score: 2})
	require.Contains(t, scoresToCompare, &database.RecomRepoScore{RepositoryID: 456, WeightName: database.RecomWeightFreshness, Score: 1})
	require.Contains(t, scoresToCompare, &database.RecomRepoScore{RepositoryID: 789, WeightName: database.RecomWeightOp, Score: 300})

	_, err = db.Core.NewInsert().Model(&database.RecomWeight{Name: "w1"}).Exec(ctx)
	require.Nil(t, err)
	ws, err := store.LoadWeights(ctx)
	require.Nil(t, err)
	require.Equal(t, 3, len(ws))
	names := []database.RecomWeightName{}
	for _, w := range ws {
		names = append(names, w.Name)
	}
	require.ElementsMatch(t, []database.RecomWeightName{"freshness", "downloads", "w1"}, names)
}

// TestRecomStore_UpsetOpWeights owns setup and SQL expectations for each selected scenario.
func TestRecomStore_UpsetOpWeights(t *testing.T) {
	t.Parallel()
	sqlFixturesRecom.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesRecom)
		ctx := context.TODO()

		store := database.NewRecomStoreWithDB(db)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "op not exists", Run: func() {

			err := store.UpsertScore(ctx, []*database.RecomRepoScore{
				{RepositoryID: 123, WeightName: database.RecomWeightFreshness, Score: 1},
				// {RepositoryID: 123, WeightName: database.RecomWeightOp, Score: 300},
			})
			require.Nil(t, err)

			err = store.UpsetOpWeights(ctx, 123, 300)
			require.Nil(t, err)

			repoScores, err := store.FindByRepoIDs(ctx, []int64{123})
			require.Nil(t, err)
			require.Len(t, repoScores, 3)
			ok := slices.ContainsFunc(repoScores, func(rs *database.RecomRepoScore) bool {
				return rs.WeightName == database.RecomWeightOp && rs.Score == 300
			})
			require.True(t, ok)
			ok = slices.ContainsFunc(repoScores, func(rs *database.RecomRepoScore) bool {
				return rs.WeightName == database.RecomWeightTotal && rs.Score == 301
			})
			require.True(t, ok)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "op exists", Run: func() {
			err := store.UpsertScore(ctx, []*database.RecomRepoScore{
				{RepositoryID: 456, WeightName: database.RecomWeightFreshness, Score: 1},
				{RepositoryID: 456, WeightName: database.RecomWeightOp, Score: 300},
			})
			require.Nil(t, err)

			err = store.UpsetOpWeights(ctx, 456, 400)
			require.Nil(t, err)

			repoScores, err := store.FindByRepoIDs(ctx, []int64{456})
			require.Nil(t, err)
			require.Len(t, repoScores, 3)
			ok := slices.ContainsFunc(repoScores, func(rs *database.RecomRepoScore) bool {
				return rs.WeightName == database.RecomWeightOp && rs.Score == 400
			})
			require.True(t, ok)
			ok = slices.ContainsFunc(repoScores, func(rs *database.RecomRepoScore) bool {
				return rs.WeightName == database.RecomWeightTotal && rs.Score == 401
			})
			require.True(t, ok)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "total exists", Run: func() {
			err := store.UpsertScore(ctx, []*database.RecomRepoScore{
				{RepositoryID: 789, WeightName: database.RecomWeightFreshness, Score: 1},
				{RepositoryID: 789, WeightName: database.RecomWeightOp, Score: 300},
				{RepositoryID: 789, WeightName: database.RecomWeightTotal, Score: 301},
			})
			require.Nil(t, err)

			err = store.UpsetOpWeights(ctx, 789, 400)
			require.Nil(t, err)

			repoScores, err := store.FindByRepoIDs(ctx, []int64{789})
			require.Nil(t, err)
			require.Len(t, repoScores, 3)
			ok := slices.ContainsFunc(repoScores, func(rs *database.RecomRepoScore) bool {
				return rs.WeightName == database.RecomWeightOp && rs.Score == 400
			})
			require.True(t, ok)
			ok = slices.ContainsFunc(repoScores, func(rs *database.RecomRepoScore) bool {
				return rs.WeightName == database.RecomWeightTotal && rs.Score == 401
			})
			require.True(t, ok)
		}})
		return fixtureCases
	})
}

// sqlFixturesRecom shares exact SQL and columns and decodes only the selected test.
var sqlFixturesRecom = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertRecomRepoScores_1b54166": `INSERT INTO "recom_repo_scores" AS "recom_repo_score" ("id", "repository_id", "weight_name", "score", "created_at", "updated_at") VALUES (DEFAULT, 123, 'freshness', 1, DEFAULT, DEFAULT) ON CONFLICT (repository_id, weight_name) DO UPDATE SET "repository_id" = EXCLUDED."repository_id", "weight_name" = EXCLUDED."weight_name", "score" = EXCLUDED."score", "created_at" = EXCLUDED."created_at", "updated_at" = EXCLUDED."updated_at" RETURNING "id", "created_at", "updated_at"`,
		"selectRecomRepoScores_d044742": `SELECT "recom_repo_score"."id", "recom_repo_score"."repository_id", "recom_repo_score"."weight_name", "recom_repo_score"."score", "recom_repo_score"."created_at", "recom_repo_score"."updated_at" FROM "recom_repo_scores" AS "recom_repo_score" WHERE (repository_id IN (123))`,
	},
	Columns: map[string][]string{
		"recomRepoScoresFields_284f2fa": {"id", "repository_id", "weight_name", "score", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestRecomStore_All": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[5,{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}]],"sql_ref":"insertRecomRepoScores_1b54166"},
{"rows":[[5,123,"freshness",{"float":1},{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}]],"sql_ref":"selectRecomRepoScores_d044742","columns_ref":"recomRepoScoresFields_284f2fa"},
{"sql":"INSERT INTO \"recom_repo_scores\" AS \"recom_repo_score\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 123, 'freshness', 2, DEFAULT, DEFAULT), (DEFAULT, 123, 'downloads', 2, DEFAULT, DEFAULT) ON CONFLICT (repository_id, weight_name) DO UPDATE SET \"repository_id\" = EXCLUDED.\"repository_id\", \"weight_name\" = EXCLUDED.\"weight_name\", \"score\" = EXCLUDED.\"score\", \"created_at\" = EXCLUDED.\"created_at\", \"updated_at\" = EXCLUDED.\"updated_at\" RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[
  [5,{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}],
  [7,{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}]
]},
{"sql":"INSERT INTO \"recom_repo_scores\" AS \"recom_repo_score\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 456, 'freshness', 1, DEFAULT, DEFAULT), (DEFAULT, 789, 'op', 300, DEFAULT, DEFAULT) ON CONFLICT (repository_id, weight_name) DO UPDATE SET \"repository_id\" = EXCLUDED.\"repository_id\", \"weight_name\" = EXCLUDED.\"weight_name\", \"score\" = EXCLUDED.\"score\", \"created_at\" = EXCLUDED.\"created_at\", \"updated_at\" = EXCLUDED.\"updated_at\" RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[
  [8,{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}],
  [9,{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}]
]},
{"sql":"SELECT \"recom_repo_score\".\"repository_id\", \"recom_repo_score\".\"score\" FROM \"recom_repo_scores\" AS \"recom_repo_score\" WHERE (repository_id IN (789)) AND (weight_name = 'op')","columns":["repository_id","score"],"rows":[[789,{"float":300}]]},
{"sql":"SELECT \"recom_repo_score\".\"id\", \"recom_repo_score\".\"repository_id\", \"recom_repo_score\".\"weight_name\", \"recom_repo_score\".\"score\", \"recom_repo_score\".\"created_at\", \"recom_repo_score\".\"updated_at\" FROM \"recom_repo_scores\" AS \"recom_repo_score\" WHERE (repository_id IN (123, 456, 789))","columns_ref":"recomRepoScoresFields_284f2fa","rows":[
  [5,123,"freshness",{"float":2},{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}],
  [7,123,"downloads",{"float":2},{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}],
  [8,456,"freshness",{"float":1},{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}],
  [9,789,"op",{"float":300},{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}]
]},
{"sql":"INSERT INTO \"recom_weights\" (\"name\", \"weight_exp\", \"created_at\", \"updated_at\") VALUES ('w1', '', DEFAULT, DEFAULT) RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}]]},
{"sql":"SELECT \"recom_weight\".\"name\", \"recom_weight\".\"weight_exp\", \"recom_weight\".\"created_at\", \"recom_weight\".\"updated_at\" FROM \"recom_weights\" AS \"recom_weight\"","columns":["name","weight_exp","created_at","updated_at"],"rows":[
  ["freshness","\nif hours <= 48{\n\tscore = 100 - 2.0/48.0 * hours\n} else if hours <= 168{\n\tscore = 98 - 38.0/120.0 * (hours - 48)\n} else{\n\tscore = 60 * (1 / (((hours - 168) / 48.0) + 1))\n}\n",{"time":"2026-11-04T17:18:35.479786Z"},{"time":"2026-11-04T17:18:35.479786Z"}],
  ["downloads","\nif downloads <= 10{\n    score = downloads * (10 / 10)\n}else if downloads <= 100{\n    score = 10 + (downloads - 10) * (40.0 / 90.0)\n}else if downloads <= 1000{\n    score = 50 + (downloads - 100) * (40.0 / 900.0)\n}else{\n    score = 90 + 10 * (1 - (1 / (downloads / 1000.0)))\n}\n",{"time":"2026-11-04T17:18:35.480068Z"},{"time":"2026-11-04T17:18:35.480068Z"}],
  ["w1","",{"time":"2026-11-04T17:18:45.798999Z"},{"time":"2026-11-04T17:18:45.798999Z"}]
]}
]`,
		},
		"TestRecomStore_UpsetOpWeights/op_not_exists": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[10,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}]],"sql_ref":"insertRecomRepoScores_1b54166"},
{"sql":"SELECT \"recom_repo_score\".\"id\", \"recom_repo_score\".\"repository_id\", \"recom_repo_score\".\"weight_name\", \"recom_repo_score\".\"score\", \"recom_repo_score\".\"created_at\", \"recom_repo_score\".\"updated_at\" FROM \"recom_repo_scores\" AS \"recom_repo_score\" WHERE (repository_id = 123)","rows":[[10,123,"freshness",{"float":1},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}]],"columns_ref":"recomRepoScoresFields_284f2fa"},
{"sql":"INSERT INTO \"recom_repo_scores\" AS \"recom_repo_score\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (10, 123, 'freshness', 1, '{{timestamp}}', '{{timestamp}}'), (DEFAULT, 123, 'op', 300, DEFAULT, DEFAULT), (DEFAULT, 123, 'total', 301, DEFAULT, DEFAULT) ON CONFLICT (repository_id, weight_name) DO UPDATE SET \"repository_id\" = EXCLUDED.\"repository_id\", \"weight_name\" = EXCLUDED.\"weight_name\", \"score\" = EXCLUDED.\"score\", \"created_at\" = EXCLUDED.\"created_at\", \"updated_at\" = EXCLUDED.\"updated_at\" RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[10,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[11,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[12,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}]]},
{"sql_ref":"selectRecomRepoScores_d044742","columns_ref":"recomRepoScoresFields_284f2fa","rows":[[10,123,"freshness",{"float":1},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[11,123,"op",{"float":300},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[12,123,"total",{"float":301},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}]]}
]`,
		},
		"TestRecomStore_UpsetOpWeights/op_exists": {
			"default": `[
{"sql":"INSERT INTO \"recom_repo_scores\" AS \"recom_repo_score\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 456, 'freshness', 1, DEFAULT, DEFAULT), (DEFAULT, 456, 'op', 300, DEFAULT, DEFAULT) ON CONFLICT (repository_id, weight_name) DO UPDATE SET \"repository_id\" = EXCLUDED.\"repository_id\", \"weight_name\" = EXCLUDED.\"weight_name\", \"score\" = EXCLUDED.\"score\", \"created_at\" = EXCLUDED.\"created_at\", \"updated_at\" = EXCLUDED.\"updated_at\" RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[13,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[14,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}]]},
{"sql":"SELECT \"recom_repo_score\".\"id\", \"recom_repo_score\".\"repository_id\", \"recom_repo_score\".\"weight_name\", \"recom_repo_score\".\"score\", \"recom_repo_score\".\"created_at\", \"recom_repo_score\".\"updated_at\" FROM \"recom_repo_scores\" AS \"recom_repo_score\" WHERE (repository_id = 456)","columns_ref":"recomRepoScoresFields_284f2fa","rows":[[13,456,"freshness",{"float":1},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[14,456,"op",{"float":300},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}]]},
{"sql":"INSERT INTO \"recom_repo_scores\" AS \"recom_repo_score\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (13, 456, 'freshness', 1, '{{timestamp}}', '{{timestamp}}'), (14, 456, 'op', 400, '{{timestamp}}', '{{timestamp}}'), (DEFAULT, 456, 'total', 401, DEFAULT, DEFAULT) ON CONFLICT (repository_id, weight_name) DO UPDATE SET \"repository_id\" = EXCLUDED.\"repository_id\", \"weight_name\" = EXCLUDED.\"weight_name\", \"score\" = EXCLUDED.\"score\", \"created_at\" = EXCLUDED.\"created_at\", \"updated_at\" = EXCLUDED.\"updated_at\" RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[13,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[14,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[15,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}]]},
{"sql":"SELECT \"recom_repo_score\".\"id\", \"recom_repo_score\".\"repository_id\", \"recom_repo_score\".\"weight_name\", \"recom_repo_score\".\"score\", \"recom_repo_score\".\"created_at\", \"recom_repo_score\".\"updated_at\" FROM \"recom_repo_scores\" AS \"recom_repo_score\" WHERE (repository_id IN (456))","columns_ref":"recomRepoScoresFields_284f2fa","rows":[[13,456,"freshness",{"float":1},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[14,456,"op",{"float":400},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[15,456,"total",{"float":401},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}]]}
]`,
		},
		"TestRecomStore_UpsetOpWeights/total_exists": {
			"default": `[
{"sql":"INSERT INTO \"recom_repo_scores\" AS \"recom_repo_score\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 789, 'freshness', 1, DEFAULT, DEFAULT), (DEFAULT, 789, 'op', 300, DEFAULT, DEFAULT), (DEFAULT, 789, 'total', 301, DEFAULT, DEFAULT) ON CONFLICT (repository_id, weight_name) DO UPDATE SET \"repository_id\" = EXCLUDED.\"repository_id\", \"weight_name\" = EXCLUDED.\"weight_name\", \"score\" = EXCLUDED.\"score\", \"created_at\" = EXCLUDED.\"created_at\", \"updated_at\" = EXCLUDED.\"updated_at\" RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[16,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[17,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[18,{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}]]},
{"sql":"SELECT \"recom_repo_score\".\"id\", \"recom_repo_score\".\"repository_id\", \"recom_repo_score\".\"weight_name\", \"recom_repo_score\".\"score\", \"recom_repo_score\".\"created_at\", \"recom_repo_score\".\"updated_at\" FROM \"recom_repo_scores\" AS \"recom_repo_score\" WHERE (repository_id = 789)","columns_ref":"recomRepoScoresFields_284f2fa","rows":[[16,789,"freshness",{"float":1},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[17,789,"op",{"float":300},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[18,789,"total",{"float":301},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}]]},
{"sql":"INSERT INTO \"recom_repo_scores\" AS \"recom_repo_score\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (16, 789, 'freshness', 1, '{{timestamp}}', '{{timestamp}}'), (17, 789, 'op', 400, '{{timestamp}}', '{{timestamp}}'), (18, 789, 'total', 401, '{{timestamp}}', '{{timestamp}}') ON CONFLICT (repository_id, weight_name) DO UPDATE SET \"repository_id\" = EXCLUDED.\"repository_id\", \"weight_name\" = EXCLUDED.\"weight_name\", \"score\" = EXCLUDED.\"score\", \"created_at\" = EXCLUDED.\"created_at\", \"updated_at\" = EXCLUDED.\"updated_at\"","affected":3},
{"sql":"SELECT \"recom_repo_score\".\"id\", \"recom_repo_score\".\"repository_id\", \"recom_repo_score\".\"weight_name\", \"recom_repo_score\".\"score\", \"recom_repo_score\".\"created_at\", \"recom_repo_score\".\"updated_at\" FROM \"recom_repo_scores\" AS \"recom_repo_score\" WHERE (repository_id IN (789))","columns_ref":"recomRepoScoresFields_284f2fa","rows":[[16,789,"freshness",{"float":1},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[17,789,"op",{"float":400},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}],[18,789,"total",{"float":401},{"time":"2026-11-04T17:18:45.835184Z"},{"time":"2026-11-04T17:18:45.835184Z"}]]}
]`,
		},
	},
})
