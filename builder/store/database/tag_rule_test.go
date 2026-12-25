package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestTagRuleStore_FindByRepo(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTagRule)
	ctx := context.TODO()

	store := database.NewTagRuleStoreWithDB(db)

	_, err := db.Core.NewInsert().Model(&database.TagRule{
		Category:  "foo",
		Namespace: "test",
		RepoName:  "bar",
		RepoType:  string(types.ModelRepo),
		TagName:   "t1",
	}).Exec(ctx)
	require.Nil(t, err)
	tr, err := store.FindByRepo(ctx, "foo", "test", "bar", string(types.ModelRepo))
	require.Nil(t, err)
	require.Equal(t, "t1", tr.TagName)

	_, err = store.FindByRepo(ctx, "foo", "test", "foo", string(types.ModelRepo))
	require.NotNil(t, err)
}

func TestTagRuleStore_SyncEvaluationDatasets(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTagRule)

	ctx := context.TODO()
	store := database.NewTagRuleStoreWithDB(db)

	amdEvalscopeTagCount, err := db.Core.NewSelect().
		Model((*database.Tag)(nil)).
		Where("name = ? AND category = ? AND scope IN (?)", "amd-evalscope", "runtime_framework", bun.In([]string{"model", "dataset"})).
		Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, amdEvalscopeTagCount)

	_, err = db.Core.NewInsert().Model(&[]database.TagRule{
		{
			Namespace:        "old",
			RepoName:         "dataset",
			RepoType:         "dataset",
			Category:         "evaluation",
			TagName:          "other",
			RuntimeFramework: "evalscope",
			Source:           "ms",
		},
		{
			Namespace:        "evalscope",
			RepoName:         "aime25",
			RepoType:         "dataset",
			Category:         "evaluation",
			TagName:          "other",
			RuntimeFramework: "opencompass",
			Source:           "hf",
		},
		{
			Namespace:        "keep",
			RepoName:         "dataset",
			RepoType:         "dataset",
			Category:         "evaluation",
			TagName:          "other",
			RuntimeFramework: "amd-evalscope",
			Source:           "ms",
		},
	}).Exec(ctx)
	require.NoError(t, err)

	datasets := []types.EvaluationDatasetConfig{{
		Namespace:        "evalscope",
		RepoName:         "aime25",
		Category:         "evaluation",
		TagName:          "examination",
		RepoType:         "dataset",
		RuntimeFramework: "evalscope",
		Source:           "ms",
	}}
	require.NoError(t, store.SyncEvaluationDatasets(ctx, "evalscope", datasets, true))

	rules, err := store.FindAllByRepo(ctx, "evaluation", "evalscope", "aime25", "dataset")
	require.NoError(t, err)
	require.Len(t, rules, 2)
	rulesByFramework := make(map[string]database.TagRule, len(rules))
	for _, rule := range rules {
		rulesByFramework[rule.RuntimeFramework] = rule
	}
	require.Equal(t, "examination", rulesByFramework["evalscope"].TagName)
	require.Equal(t, "other", rulesByFramework["opencompass"].TagName)

	var staleCount int
	staleCount, err = db.Core.NewSelect().
		Model((*database.TagRule)(nil)).
		Where("namespace = ?", "old").
		Count(ctx)
	require.NoError(t, err)
	require.Zero(t, staleCount)

	require.NoError(t, store.SyncEvaluationDatasets(ctx, "amd-evalscope", datasets, false))
	var preservedCount int
	preservedCount, err = db.Core.NewSelect().
		Model((*database.TagRule)(nil)).
		Where("namespace = ? AND runtime_framework = ?", "keep", "amd-evalscope").
		Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, preservedCount)

	require.Error(t, store.SyncEvaluationDatasets(ctx, "evalscope", nil, true))
	var evalscopeCount int
	evalscopeCount, err = db.Core.NewSelect().
		Model((*database.TagRule)(nil)).
		Where("runtime_framework = ?", "evalscope").
		Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, evalscopeCount)
}

// sqlFixturesTagRule shares exact SQL and columns and decodes only the selected test.
var sqlFixturesTagRule = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Columns: map[string][]string{
		"tagRulesFields_387e56e": {"id", "namespace", "repo_name", "repo_type", "category", "tag_name", "runtime_framework", "source", "created_at", "tag__id", "tag__name", "tag__category", "tag__group", "tag__scope", "tag__built_in", "tag__show_name", "tag__i18n_key", "tag__created_at", "tag__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestTagRuleStore_FindByRepo": {
			"default": `[
{"sql":"INSERT INTO \"tag_rules\" (\"id\", \"namespace\", \"repo_name\", \"repo_type\", \"category\", \"tag_name\", \"runtime_framework\", \"source\", \"created_at\") VALUES (DEFAULT, 'test', 'bar', 'model', 'foo', 't1', '', '', DEFAULT) RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[438,{"time":"2026-11-04T17:18:47.10561Z"}]]},
{"sql":"SELECT \"tag_rule\".\"id\", \"tag_rule\".\"namespace\", \"tag_rule\".\"repo_name\", \"tag_rule\".\"repo_type\", \"tag_rule\".\"category\", \"tag_rule\".\"tag_name\", \"tag_rule\".\"runtime_framework\", \"tag_rule\".\"source\", \"tag_rule\".\"created_at\", \"tag\".\"id\" AS \"tag__id\", \"tag\".\"name\" AS \"tag__name\", \"tag\".\"category\" AS \"tag__category\", \"tag\".\"group\" AS \"tag__group\", \"tag\".\"scope\" AS \"tag__scope\", \"tag\".\"built_in\" AS \"tag__built_in\", \"tag\".\"show_name\" AS \"tag__show_name\", \"tag\".\"i18n_key\" AS \"tag__i18n_key\", \"tag\".\"created_at\" AS \"tag__created_at\", \"tag\".\"updated_at\" AS \"tag__updated_at\" FROM \"tag_rules\" AS \"tag_rule\" LEFT JOIN \"tags\" AS \"tag\" ON (\"tag\".\"name\" = \"tag_rule\".\"tag_name\" AND \"tag\".\"category\" = \"tag_rule\".\"category\") WHERE (LOWER(tag_rule.repo_name) = LOWER('bar') AND tag_rule.namespace ='test' AND tag_rule.repo_type = 'model' AND tag_rule.category = 'foo') LIMIT 1","rows":[[438,"test","bar","model","foo","t1","","",{"time":"2026-11-04T17:18:47.10561Z"},null,null,null,null,null,null,null,null,null,null]],"columns_ref":"tagRulesFields_387e56e"},
{"sql":"SELECT \"tag_rule\".\"id\", \"tag_rule\".\"namespace\", \"tag_rule\".\"repo_name\", \"tag_rule\".\"repo_type\", \"tag_rule\".\"category\", \"tag_rule\".\"tag_name\", \"tag_rule\".\"runtime_framework\", \"tag_rule\".\"source\", \"tag_rule\".\"created_at\", \"tag\".\"id\" AS \"tag__id\", \"tag\".\"name\" AS \"tag__name\", \"tag\".\"category\" AS \"tag__category\", \"tag\".\"group\" AS \"tag__group\", \"tag\".\"scope\" AS \"tag__scope\", \"tag\".\"built_in\" AS \"tag__built_in\", \"tag\".\"show_name\" AS \"tag__show_name\", \"tag\".\"i18n_key\" AS \"tag__i18n_key\", \"tag\".\"created_at\" AS \"tag__created_at\", \"tag\".\"updated_at\" AS \"tag__updated_at\" FROM \"tag_rules\" AS \"tag_rule\" LEFT JOIN \"tags\" AS \"tag\" ON (\"tag\".\"name\" = \"tag_rule\".\"tag_name\" AND \"tag\".\"category\" = \"tag_rule\".\"category\") WHERE (LOWER(tag_rule.repo_name) = LOWER('foo') AND tag_rule.namespace ='test' AND tag_rule.repo_type = 'model' AND tag_rule.category = 'foo') LIMIT 1","columns_ref":"tagRulesFields_387e56e"}
]`,
		},
		"TestTagRuleStore_SyncEvaluationDatasets": {
			"default": `[
{"sql":"SELECT count(*) FROM \"tags\" AS \"tag\" WHERE (name = 'amd-evalscope' AND category = 'runtime_framework' AND scope IN ('model', 'dataset'))","columns":["count"],"rows":[[2]]},
{"sql":"INSERT INTO \"tag_rules\" (\"id\", \"namespace\", \"repo_name\", \"repo_type\", \"category\", \"tag_name\", \"runtime_framework\", \"source\", \"created_at\") VALUES (DEFAULT, 'old', 'dataset', 'dataset', 'evaluation', 'other', 'evalscope', 'ms', DEFAULT), (DEFAULT, 'evalscope', 'aime25', 'dataset', 'evaluation', 'other', 'opencompass', 'hf', DEFAULT), (DEFAULT, 'keep', 'dataset', 'dataset', 'evaluation', 'other', 'amd-evalscope', 'ms', DEFAULT) RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[
  [438,{"time":"2026-11-04T17:38:19.403625Z"}],
  [439,{"time":"2026-11-04T17:38:19.403625Z"}],
  [440,{"time":"2026-11-04T17:38:19.403625Z"}]
]},
{"tx":"begin"},
{"sql":"INSERT INTO \"tag_rules\" AS \"tag_rule\" (\"id\", \"namespace\", \"repo_name\", \"repo_type\", \"category\", \"tag_name\", \"runtime_framework\", \"source\", \"created_at\") VALUES (DEFAULT, 'evalscope', 'aime25', 'dataset', 'evaluation', 'examination', 'evalscope', 'ms', DEFAULT) ON CONFLICT (namespace, repo_name, category, runtime_framework) DO UPDATE SET repo_type = EXCLUDED.repo_type, tag_name = EXCLUDED.tag_name, source = EXCLUDED.source RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[441,{"time":"2026-11-04T17:38:19.403625Z"}]]},
{"sql":"SELECT \"tag_rule\".\"id\", \"tag_rule\".\"namespace\", \"tag_rule\".\"repo_name\", \"tag_rule\".\"repo_type\", \"tag_rule\".\"category\", \"tag_rule\".\"tag_name\", \"tag_rule\".\"runtime_framework\", \"tag_rule\".\"source\", \"tag_rule\".\"created_at\" FROM \"tag_rules\" AS \"tag_rule\" WHERE (runtime_framework = 'evalscope')","columns":["id","namespace","repo_name","repo_type","category","tag_name","runtime_framework","source","created_at"],"rows":[
  [215,"HuggingFaceH4","aime_2024","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [217,"AI-ModelScope","alpaca_eval","dataset","evaluation","other","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [218,"modelscope","ai2_arc","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [219,"AI-ModelScope","arena-hard-auto-v0.1","dataset","evaluation","reasoning","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [220,"modelscope","bbh","dataset","evaluation","reasoning","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [221,"modelscope","ceval-exam","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [222,"AI-ModelScope","Chinese-SimpleQA","dataset","evaluation","knowledge","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [223,"modelscope","cmmlu","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [224,"modelscope","competition_math","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [225,"yale-nlp","DocMath-Eval","dataset","evaluation","reasoning","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [226,"AI-ModelScope","DROP","dataset","evaluation","reasoning","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [227,"iic","frames","dataset","evaluation","understanding","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [228,"modelscope","gpqa","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [229,"modelscope","gsm8k","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [230,"modelscope","hellaswag","dataset","evaluation","reasoning","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [231,"modelscope","humaneval","dataset","evaluation","code","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [232,"modelscope","ifeval","dataset","evaluation","other","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [233,"modelscope","iquiz","dataset","evaluation","other","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [234,"AI-ModelScope","code_generation_lite","dataset","evaluation","code","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [235,"AI-ModelScope","MATH-500","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [236,"HiDolphin","MaritimeBench","dataset","evaluation","knowledge","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [237,"modelscope","mmlu","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [238,"modelscope","mmlu-pro","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [239,"AI-ModelScope","mmlu-redux-2.0","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [240,"AI-ModelScope","MuSR","dataset","evaluation","reasoning","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [241,"AI-ModelScope","Needle-in-a-Haystack-Corpus","dataset","evaluation","other","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [242,"Qwen","ProcessBench","dataset","evaluation","reasoning","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [243,"modelscope","race","dataset","evaluation","knowledge","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [244,"AI-ModelScope","SimpleQA","dataset","evaluation","knowledge","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [245,"m-a-p","SuperGPQA","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [246,"AI-ModelScope","ToolBench-Statich","dataset","evaluation","other","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [247,"modelscope","trivia_qa","dataset","evaluation","knowledge","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [248,"modelscope","truthful_qa","dataset","evaluation","other","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [249,"AI-ModelScope","winogrande_val","dataset","evaluation","reasoning","evalscope","ms",{"time":"2026-11-04T17:38:06.681159Z"}],
  [438,"old","dataset","dataset","evaluation","other","evalscope","ms",{"time":"2026-11-04T17:38:19.403625Z"}],
  [441,"evalscope","aime25","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:19.403625Z"}]
]},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 215)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 217)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 218)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 219)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 220)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 221)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 222)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 223)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 224)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 225)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 226)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 227)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 228)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 229)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 230)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 231)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 232)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 233)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 234)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 235)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 236)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 237)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 238)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 239)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 240)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 241)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 242)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 243)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 244)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 245)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 246)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 247)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 248)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 249)","affected":1},
{"sql":"DELETE FROM \"tag_rules\" AS \"tag_rule\" WHERE (id = 438)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"tag_rule\".\"id\", \"tag_rule\".\"namespace\", \"tag_rule\".\"repo_name\", \"tag_rule\".\"repo_type\", \"tag_rule\".\"category\", \"tag_rule\".\"tag_name\", \"tag_rule\".\"runtime_framework\", \"tag_rule\".\"source\", \"tag_rule\".\"created_at\", \"tag\".\"id\" AS \"tag__id\", \"tag\".\"name\" AS \"tag__name\", \"tag\".\"category\" AS \"tag__category\", \"tag\".\"group\" AS \"tag__group\", \"tag\".\"scope\" AS \"tag__scope\", \"tag\".\"built_in\" AS \"tag__built_in\", \"tag\".\"show_name\" AS \"tag__show_name\", \"tag\".\"i18n_key\" AS \"tag__i18n_key\", \"tag\".\"created_at\" AS \"tag__created_at\", \"tag\".\"updated_at\" AS \"tag__updated_at\" FROM \"tag_rules\" AS \"tag_rule\" LEFT JOIN \"tags\" AS \"tag\" ON (\"tag\".\"name\" = \"tag_rule\".\"tag_name\" AND \"tag\".\"category\" = \"tag_rule\".\"category\") WHERE (LOWER(tag_rule.repo_name) = LOWER('aime25') AND tag_rule.namespace = 'evalscope' AND tag_rule.repo_type = 'dataset' AND tag_rule.category = 'evaluation')","columns_ref":"tagRulesFields_387e56e","rows":[
  [441,"evalscope","aime25","dataset","evaluation","examination","evalscope","ms",{"time":"2026-11-04T17:38:19.403625Z"},217,"examination","evaluation","","dataset",true,"考试","examination",{"time":"2024-11-11T10:42:12.939Z"},{"time":"2024-11-11T10:42:12.939Z"}],
  [439,"evalscope","aime25","dataset","evaluation","other","opencompass","hf",{"time":"2026-11-04T17:38:19.403625Z"},220,"other","evaluation","","dataset",true,"其他","other",{"time":"2024-11-11T10:42:12.939Z"},{"time":"2024-11-11T10:42:12.939Z"}]
]},
{"sql":"SELECT count(*) FROM \"tag_rules\" AS \"tag_rule\" WHERE (namespace = 'old')","columns":["count"],"rows":[[0]]},
{"tx":"begin"},
{"sql":"INSERT INTO \"tag_rules\" AS \"tag_rule\" (\"id\", \"namespace\", \"repo_name\", \"repo_type\", \"category\", \"tag_name\", \"runtime_framework\", \"source\", \"created_at\") VALUES (DEFAULT, 'evalscope', 'aime25', 'dataset', 'evaluation', 'examination', 'amd-evalscope', 'ms', DEFAULT) ON CONFLICT (namespace, repo_name, category, runtime_framework) DO UPDATE SET repo_type = EXCLUDED.repo_type, tag_name = EXCLUDED.tag_name, source = EXCLUDED.source RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[442,{"time":"2026-11-04T17:38:19.403625Z"}]]},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"tag_rules\" AS \"tag_rule\" WHERE (namespace = 'keep' AND runtime_framework = 'amd-evalscope')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT count(*) FROM \"tag_rules\" AS \"tag_rule\" WHERE (runtime_framework = 'evalscope')","columns":["count"],"rows":[[1]]}
]`,
		},
	},
})
