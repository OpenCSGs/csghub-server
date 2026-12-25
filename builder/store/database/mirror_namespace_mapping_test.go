package database_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
)

func TestMirrorNamespaceMappingStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesMirrorNamespaceMapping)

	ctx := context.TODO()

	store := database.NewMirrorNamespaceMappingStoreWithDB(db)
	_, err := store.Create(ctx, &database.MirrorNamespaceMapping{
		SourceNamespace: "Foo",
		TargetNamespace: "TargetTeam",
	})
	require.Nil(t, err)

	mnm := &database.MirrorNamespaceMapping{}
	err = db.Core.NewSelect().Model(mnm).Order("id DESC").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "Foo", mnm.SourceNamespace)
	require.Equal(t, "TargetTeam", mnm.TargetNamespace)
	_, err = store.Create(ctx, &database.MirrorNamespaceMapping{
		SourceNamespace: "fOO",
		TargetNamespace: "AnotherTeam",
	})
	require.ErrorIs(t, err, errorx.ErrSourceNamespaceMappingExists)
	require.False(t, errors.Is(err, errorx.ErrDatabaseDuplicateKey))

	mnm, err = store.Get(ctx, mnm.ID)
	require.Nil(t, err)
	require.Equal(t, "Foo", mnm.SourceNamespace)
	require.Equal(t, "TargetTeam", mnm.TargetNamespace)

	mnm, err = store.FindBySourceNamespace(ctx, "FOO")
	require.Nil(t, err)
	require.Equal(t, "Foo", mnm.SourceNamespace)
	require.Equal(t, "TargetTeam", mnm.TargetNamespace)
	mnm1, err := store.Update(ctx, &database.MirrorNamespaceMapping{
		ID:              mnm.ID,
		SourceNamespace: "foo",
	})
	require.NoError(t, err)
	require.Equal(t, "Foo", mnm1.SourceNamespace)
	require.Equal(t, "TargetTeam", mnm1.TargetNamespace)

	mnm.SourceNamespace = "fOO"
	mnm1, err = store.Update(ctx, mnm)
	require.Nil(t, err)
	require.Equal(t, mnm.ID, mnm1.ID)
	require.Equal(t, "Foo", mnm1.SourceNamespace)

	mnm.SourceNamespace = "Bar"
	_, err = store.Update(ctx, mnm)
	require.ErrorIs(t, err, errorx.ErrSourceNamespaceMappingNotFound)
	mnm, err = store.Get(ctx, mnm.ID)
	require.NoError(t, err)
	require.Equal(t, "Foo", mnm.SourceNamespace)

	_, err = store.Update(ctx, &database.MirrorNamespaceMapping{ID: mnm.ID})
	require.ErrorIs(t, err, errorx.ErrSourceNamespaceMappingNotFound)

	_, err = store.Update(ctx, &database.MirrorNamespaceMapping{
		ID:              -1,
		SourceNamespace: "Foo",
	})
	require.ErrorIs(t, err, errorx.ErrSourceNamespaceMappingNotFound)

	mnm = &database.MirrorNamespaceMapping{}
	err = db.Core.NewSelect().Model(mnm).Order("id DESC").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "Foo", mnm.SourceNamespace)

	mnms, err := store.Index(ctx, "")
	require.Nil(t, err)
	require.Equal(t, 29, len(mnms))

	mnms1, err := store.Index(ctx, "thudm")
	require.Nil(t, err)
	require.Equal(t, 1, len(mnms1))

	err = store.Delete(ctx, mnm)
	require.Nil(t, err)
	_, err = store.Get(ctx, mnm.ID)
	require.NotNil(t, err)

}

// TestMirrorNamespaceMappingStore_CreateRejectsCaseVariant checks business outcomes and ordered SQL calls with mocks.
func TestMirrorNamespaceMappingStore_CreateRejectsCaseVariant(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesMirrorNamespaceMapping)
	ctx := context.Background()
	store := database.NewMirrorNamespaceMappingStoreWithDB(db)

	created, err := store.Create(ctx, &database.MirrorNamespaceMapping{SourceNamespace: "ConcurrentSource", TargetNamespace: "TargetTeam"})
	require.NoError(t, err)
	require.NotNil(t, created)
	_, err = store.Create(ctx, &database.MirrorNamespaceMapping{SourceNamespace: "concurrentsource", TargetNamespace: "TargetTeam"})
	require.ErrorIs(t, err, errorx.ErrSourceNamespaceMappingExists)

	count, err := db.Core.NewSelect().
		Model((*database.MirrorNamespaceMapping)(nil)).
		Where("LOWER(source_namespace) = LOWER(?)", "ConcurrentSource").
		Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

// sqlFixturesMirrorNamespaceMapping shares exact SQL and columns and decodes only the selected test.
var sqlFixturesMirrorNamespaceMapping = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectMirrorNamespaceMappings_b4991c4": `SELECT "mirror_namespace_mapping"."id", "mirror_namespace_mapping"."target_namespace", "mirror_namespace_mapping"."source_namespace", "mirror_namespace_mapping"."enabled", "mirror_namespace_mapping"."created_at", "mirror_namespace_mapping"."updated_at" FROM "mirror_namespace_mappings" AS "mirror_namespace_mapping" ORDER BY "id" DESC`,
		"selectMirrorNamespaceMappings_09ef826": `SELECT "mirror_namespace_mapping"."id", "mirror_namespace_mapping"."target_namespace", "mirror_namespace_mapping"."source_namespace", "mirror_namespace_mapping"."enabled", "mirror_namespace_mapping"."created_at", "mirror_namespace_mapping"."updated_at" FROM "mirror_namespace_mappings" AS "mirror_namespace_mapping" WHERE (id=29)`,
		"selectMirrorNamespaceMappings_89833af": `SELECT "mirror_namespace_mapping"."id", "mirror_namespace_mapping"."target_namespace", "mirror_namespace_mapping"."source_namespace", "mirror_namespace_mapping"."enabled", "mirror_namespace_mapping"."created_at", "mirror_namespace_mapping"."updated_at" FROM "mirror_namespace_mappings" AS "mirror_namespace_mapping" WHERE (id = 29) FOR UPDATE`,
	},
	Columns: map[string][]string{
		"mirrorNamespaceMappingsFields_3ebfa97": {"id", "target_namespace", "source_namespace", "enabled", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestMirrorNamespaceMappingStore_CRUD": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('mirror_namespace_mapping:' || LOWER('Foo'), 0))","affected":1},
{"sql":"SELECT EXISTS (SELECT \"mirror_namespace_mapping\".\"id\", \"mirror_namespace_mapping\".\"target_namespace\", \"mirror_namespace_mapping\".\"source_namespace\", \"mirror_namespace_mapping\".\"enabled\", \"mirror_namespace_mapping\".\"created_at\", \"mirror_namespace_mapping\".\"updated_at\" FROM \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" WHERE (LOWER(source_namespace) = LOWER('Foo')))","columns":["exists"],"rows":[[false]]},
{"sql":"INSERT INTO \"mirror_namespace_mappings\" (\"id\", \"target_namespace\", \"source_namespace\", \"enabled\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TargetTeam', 'Foo', TRUE, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[29,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}]]},
{"tx":"commit"},
{"sql_ref":"selectMirrorNamespaceMappings_b4991c4","columns_ref":"mirrorNamespaceMappingsFields_3ebfa97","rows":[
  [29,"TargetTeam","Foo",true,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}],
  [28,"deepseek-ai","deepseek-ai",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [27,"BAAI","BAAI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [26,"WisdomShell","WisdomShell",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [25,"FengShenBang","IDEA-CCNL",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [24,"ByteDance-Seed","ByteDance-Seed",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [23,"Wan-AI","Wan-AI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [22,"opencompass","opencompass",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [21,"Netease-youdao","netease-youdao",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [20,"OrionStarAI","OrionStarAI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [19,"Pleisto","pleisto",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [18,"ShangHaiAILab","internlm",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [17,"THUDM","THUDM",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [16,"XiaomiMiMo","XiaomiMiMo",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [15,"Tencent-Hunyuan","Tencent-Hunyuan",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [14,"ByteDance","ByteDance",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [13,"Qwen","Qwen",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [12,"IEITYuan","IEITYuan",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [11,"WizardLM","WizardLMTeam",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [10,"microsoft","microsoft",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [9,"BaiChuanAI","baichuan-inc",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [8,"OpenGVLab","OpenGVLab",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [7,"xai-org","xai-org",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [6,"OpenBMB","openbmb",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [5,"TencentARC","TencentARC",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [4,"Skywork","Skywork",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [3,"codefuse-ai","codefuse-ai",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [2,"01AI","01-ai",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [1,"ZhipuAI","ZhipuAI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}]
]},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('mirror_namespace_mapping:' || LOWER('fOO'), 0))","affected":1},
{"sql":"SELECT EXISTS (SELECT \"mirror_namespace_mapping\".\"id\", \"mirror_namespace_mapping\".\"target_namespace\", \"mirror_namespace_mapping\".\"source_namespace\", \"mirror_namespace_mapping\".\"enabled\", \"mirror_namespace_mapping\".\"created_at\", \"mirror_namespace_mapping\".\"updated_at\" FROM \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" WHERE (LOWER(source_namespace) = LOWER('fOO')))","columns":["exists"],"rows":[[true]]},
{"tx":"rollback"},
{"rows":[[29,"TargetTeam","Foo",true,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}]],"sql_ref":"selectMirrorNamespaceMappings_09ef826","columns_ref":"mirrorNamespaceMappingsFields_3ebfa97"},
{"sql":"SELECT \"mirror_namespace_mapping\".\"id\", \"mirror_namespace_mapping\".\"target_namespace\", \"mirror_namespace_mapping\".\"source_namespace\", \"mirror_namespace_mapping\".\"enabled\", \"mirror_namespace_mapping\".\"created_at\", \"mirror_namespace_mapping\".\"updated_at\" FROM \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" WHERE (LOWER(source_namespace) = LOWER('FOO') and enabled = TRUE)","rows":[[29,"TargetTeam","Foo",true,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}]],"columns_ref":"mirrorNamespaceMappingsFields_3ebfa97"},
{"tx":"begin"},
{"rows":[[29,"TargetTeam","Foo",true,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}]],"sql_ref":"selectMirrorNamespaceMappings_89833af","columns_ref":"mirrorNamespaceMappingsFields_3ebfa97"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[29,"TargetTeam","Foo",true,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}]],"sql_ref":"selectMirrorNamespaceMappings_89833af","columns_ref":"mirrorNamespaceMappingsFields_3ebfa97"},
{"sql":"UPDATE \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" SET enabled = TRUE, target_namespace = 'TargetTeam' WHERE (\"mirror_namespace_mapping\".\"id\" = 29)","affected":1},
{"sql":"SELECT \"mirror_namespace_mapping\".\"id\", \"mirror_namespace_mapping\".\"target_namespace\", \"mirror_namespace_mapping\".\"source_namespace\", \"mirror_namespace_mapping\".\"enabled\", \"mirror_namespace_mapping\".\"created_at\", \"mirror_namespace_mapping\".\"updated_at\" FROM \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" WHERE (\"mirror_namespace_mapping\".\"id\" = 29)","rows":[[29,"TargetTeam","Foo",true,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}]],"columns_ref":"mirrorNamespaceMappingsFields_3ebfa97"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[29,"TargetTeam","Foo",true,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}]],"sql_ref":"selectMirrorNamespaceMappings_89833af","columns_ref":"mirrorNamespaceMappingsFields_3ebfa97"},
{"tx":"rollback"},
{"rows":[[29,"TargetTeam","Foo",true,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}]],"sql_ref":"selectMirrorNamespaceMappings_09ef826","columns_ref":"mirrorNamespaceMappingsFields_3ebfa97"},
{"tx":"begin"},
{"rows":[[29,"TargetTeam","Foo",true,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}]],"sql_ref":"selectMirrorNamespaceMappings_89833af","columns_ref":"mirrorNamespaceMappingsFields_3ebfa97"},
{"tx":"rollback"},
{"tx":"begin"},
{"sql":"SELECT \"mirror_namespace_mapping\".\"id\", \"mirror_namespace_mapping\".\"target_namespace\", \"mirror_namespace_mapping\".\"source_namespace\", \"mirror_namespace_mapping\".\"enabled\", \"mirror_namespace_mapping\".\"created_at\", \"mirror_namespace_mapping\".\"updated_at\" FROM \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" WHERE (id = -1) FOR UPDATE","columns_ref":"mirrorNamespaceMappingsFields_3ebfa97"},
{"tx":"rollback"},
{"sql_ref":"selectMirrorNamespaceMappings_b4991c4","columns_ref":"mirrorNamespaceMappingsFields_3ebfa97","rows":[
  [29,"TargetTeam","Foo",true,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}],
  [28,"deepseek-ai","deepseek-ai",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [27,"BAAI","BAAI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [26,"WisdomShell","WisdomShell",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [25,"FengShenBang","IDEA-CCNL",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [24,"ByteDance-Seed","ByteDance-Seed",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [23,"Wan-AI","Wan-AI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [22,"opencompass","opencompass",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [21,"Netease-youdao","netease-youdao",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [20,"OrionStarAI","OrionStarAI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [19,"Pleisto","pleisto",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [18,"ShangHaiAILab","internlm",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [17,"THUDM","THUDM",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [16,"XiaomiMiMo","XiaomiMiMo",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [15,"Tencent-Hunyuan","Tencent-Hunyuan",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [14,"ByteDance","ByteDance",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [13,"Qwen","Qwen",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [12,"IEITYuan","IEITYuan",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [11,"WizardLM","WizardLMTeam",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [10,"microsoft","microsoft",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [9,"BaiChuanAI","baichuan-inc",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [8,"OpenGVLab","OpenGVLab",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [7,"xai-org","xai-org",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [6,"OpenBMB","openbmb",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [5,"TencentARC","TencentARC",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [4,"Skywork","Skywork",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [3,"codefuse-ai","codefuse-ai",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [2,"01AI","01-ai",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [1,"ZhipuAI","ZhipuAI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}]
]},
{"sql":"SELECT \"mirror_namespace_mapping\".\"id\", \"mirror_namespace_mapping\".\"target_namespace\", \"mirror_namespace_mapping\".\"source_namespace\", \"mirror_namespace_mapping\".\"enabled\", \"mirror_namespace_mapping\".\"created_at\", \"mirror_namespace_mapping\".\"updated_at\" FROM \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" ORDER BY \"id\" desc","columns_ref":"mirrorNamespaceMappingsFields_3ebfa97","rows":[
  [29,"TargetTeam","Foo",true,{"time":"2026-11-04T17:38:17.683769Z"},{"time":"2026-11-04T17:38:17.683769Z"}],
  [28,"deepseek-ai","deepseek-ai",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [27,"BAAI","BAAI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [26,"WisdomShell","WisdomShell",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [25,"FengShenBang","IDEA-CCNL",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [24,"ByteDance-Seed","ByteDance-Seed",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [23,"Wan-AI","Wan-AI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [22,"opencompass","opencompass",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [21,"Netease-youdao","netease-youdao",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [20,"OrionStarAI","OrionStarAI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [19,"Pleisto","pleisto",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [18,"ShangHaiAILab","internlm",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [17,"THUDM","THUDM",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [16,"XiaomiMiMo","XiaomiMiMo",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [15,"Tencent-Hunyuan","Tencent-Hunyuan",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [14,"ByteDance","ByteDance",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [13,"Qwen","Qwen",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [12,"IEITYuan","IEITYuan",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [11,"WizardLM","WizardLMTeam",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [10,"microsoft","microsoft",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [9,"BaiChuanAI","baichuan-inc",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [8,"OpenGVLab","OpenGVLab",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [7,"xai-org","xai-org",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [6,"OpenBMB","openbmb",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [5,"TencentARC","TencentARC",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [4,"Skywork","Skywork",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [3,"codefuse-ai","codefuse-ai",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [2,"01AI","01-ai",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}],
  [1,"ZhipuAI","ZhipuAI",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}]
]},
{"sql":"SELECT \"mirror_namespace_mapping\".\"id\", \"mirror_namespace_mapping\".\"target_namespace\", \"mirror_namespace_mapping\".\"source_namespace\", \"mirror_namespace_mapping\".\"enabled\", \"mirror_namespace_mapping\".\"created_at\", \"mirror_namespace_mapping\".\"updated_at\" FROM \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" WHERE (LOWER(source_namespace) LIKE '%thudm%' OR LOWER(target_namespace) LIKE '%thudm%') ORDER BY \"id\" desc","rows":[[17,"THUDM","THUDM",true,{"time":"2026-11-04T17:38:06.709683Z"},{"time":"2026-11-04T17:38:06.709683Z"}]],"columns_ref":"mirrorNamespaceMappingsFields_3ebfa97"},
{"sql":"DELETE FROM \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" WHERE (\"mirror_namespace_mapping\".\"id\" = 29)","affected":1},
{"sql_ref":"selectMirrorNamespaceMappings_09ef826","columns_ref":"mirrorNamespaceMappingsFields_3ebfa97"}
]`,
		},
		"TestMirrorNamespaceMappingStore_CreateRejectsCaseVariant": {
			"default": `[
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('mirror_namespace_mapping:' || LOWER('ConcurrentSource'), 0))"},
{"columns":["exists"],"rows":[[false]],"sql":"SELECT EXISTS (SELECT \"mirror_namespace_mapping\".\"id\", \"mirror_namespace_mapping\".\"target_namespace\", \"mirror_namespace_mapping\".\"source_namespace\", \"mirror_namespace_mapping\".\"enabled\", \"mirror_namespace_mapping\".\"created_at\", \"mirror_namespace_mapping\".\"updated_at\" FROM \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" WHERE (LOWER(source_namespace) = LOWER('ConcurrentSource')))"},
{"columns":["id","created_at","updated_at"],"rows":[[29,{"clock_offset_us":3130},{"clock_offset_us":3130}]],"sql":"INSERT INTO \"mirror_namespace_mappings\" (\"id\", \"target_namespace\", \"source_namespace\", \"enabled\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'TargetTeam', 'ConcurrentSource', TRUE, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('mirror_namespace_mapping:' || LOWER('concurrentsource'), 0))"},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT \"mirror_namespace_mapping\".\"id\", \"mirror_namespace_mapping\".\"target_namespace\", \"mirror_namespace_mapping\".\"source_namespace\", \"mirror_namespace_mapping\".\"enabled\", \"mirror_namespace_mapping\".\"created_at\", \"mirror_namespace_mapping\".\"updated_at\" FROM \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" WHERE (LOWER(source_namespace) = LOWER('concurrentsource')))"},
{"tx":"rollback"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"mirror_namespace_mappings\" AS \"mirror_namespace_mapping\" WHERE (LOWER(source_namespace) = LOWER('ConcurrentSource'))"}
]`,
		},
	},
})
