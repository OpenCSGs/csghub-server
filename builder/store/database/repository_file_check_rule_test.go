package database_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
)

// TestRepositoryFileCheckRuleStore_Create checks lowercasing and generated IDs.
func TestRepositoryFileCheckRuleStore_Create(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryFileCheckRuleStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "repository_file_check_rules"`,
		`VALUES (DEFAULT, 'namespace', 'admin', DEFAULT, DEFAULT) RETURNING`,
		`"updated_at"`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	got, err := store.Create(context.Background(), "namespace", "ADMIN")
	require.NoError(t, err)
	require.Equal(t, int64(7), got.ID)
	require.Equal(t, "admin", got.Pattern)
}

// TestRepositoryFileCheckRuleStore_List checks query scope and returned rule fields.
func TestRepositoryFileCheckRuleStore_List(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryFileCheckRuleStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "repository_file_check_rules" AS "repository_file_check_rule"`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "rule_type", "pattern"}).AddRow(7, "file_ext", ".zip"))
	got, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "file_ext", got[0].RuleType)
	require.Equal(t, ".zip", got[0].Pattern)
}

// TestRepositoryFileCheckRuleStore_ListByRuleType checks query scope and returned rule fields.
func TestRepositoryFileCheckRuleStore_ListByRuleType(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryFileCheckRuleStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "repository_file_check_rules" AS "repository_file_check_rule" WHERE (rule_type = 'file_ext')`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "rule_type", "pattern"}).AddRow(7, "file_ext", ".zip"))
	got, err := store.ListByRuleType(context.Background(), "file_ext")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "file_ext", got[0].RuleType)
	require.Equal(t, ".zip", got[0].Pattern)
}

// TestRepositoryFileCheckRuleStore_Delete checks normalized pattern and rule type in deletion.
func TestRepositoryFileCheckRuleStore_Delete(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryFileCheckRuleStoreWithDB(db)
	mock.ExpectExec(mockSQLPattern(`DELETE FROM "repository_file_check_rules" AS "repository_file_check_rule" WHERE (rule_type = 'namespace') AND (pattern = 'admin')`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.Delete(context.Background(), "namespace", "ADMIN"))
}

// TestRepositoryFileCheckRuleStore_Exists checks both existence outcomes and normalized predicates.
func TestRepositoryFileCheckRuleStore_Exists(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryFileCheckRuleStoreWithDB(db)
	for _, exists := range []bool{true, false} {
		mock.ExpectQuery(mockSQLPattern(
			`SELECT EXISTS (SELECT`,
			`FROM "repository_file_check_rules" AS "repository_file_check_rule" WHERE (rule_type = 'namespace') AND (pattern = 'admin'))`,
		)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(exists))
		got, err := store.Exists(context.Background(), "namespace", "ADMIN")
		require.NoError(t, err)
		require.Equal(t, exists, got)
	}
}

// TestRepositoryFileCheckRuleStore_ListBySensitiveCheckTargets checks normalized target filters and namespace/model alternatives.
func TestRepositoryFileCheckRuleStore_ListBySensitiveCheckTargets(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewRepositoryFileCheckRuleStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "repository_file_check_rules" AS "repository_file_check_rule" WHERE ((rule_type = 'namespace' AND pattern IN ('unitns-a', 'meta')) OR (rule_type = 'model_name' AND pattern = 'unitns-a/model-a'))`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"rule_type", "pattern"}).AddRow("namespace", "unitns-a").AddRow("model_name", "unitns-a/model-a"))
	got, err := store.ListBySensitiveCheckTargets(context.Background(), []string{" UnitNs-A ", "", "Meta"}, " UNITNS-A/MODEL-A ")
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "namespace", got[0].RuleType)
	require.Equal(t, "unitns-a/model-a", got[1].Pattern)
}

// TestRepositoryFileCheckRuleStore_DeleteByID checks repository File Check Rule Store Delete By ID with isolated SQL expectations.
func TestRepositoryFileCheckRuleStore_DeleteByID(t *testing.T) {
	t.Parallel()
	db := tests.InitSQLMockDB(t, sqlFixturesRepositoryFileCheckRule)
	store := database.NewRepositoryFileCheckRuleStoreWithDB(db)
	ctx := context.Background()
	selected, err := store.Create(ctx, database.RuleTypeNamespace, "delete-by-id-org")
	require.NoError(t, err)
	other, err := store.Create(ctx, database.RuleTypeModelName, "delete-by-id-org/model")
	require.NoError(t, err)
	require.NoError(t, store.DeleteByID(ctx, selected.ID))
	exists, err := store.Exists(ctx, selected.RuleType, selected.Pattern)
	require.NoError(t, err)
	require.False(t, exists)
	exists, err = store.Exists(ctx, other.RuleType, other.Pattern)
	require.NoError(t, err)
	require.True(t, exists)

	// A stale deletion must not remove a newly created rule with the same key.
	replacement, err := store.Create(ctx, selected.RuleType, selected.Pattern)
	require.NoError(t, err)
	require.NotEqual(t, selected.ID, replacement.ID)
	require.NoError(t, store.DeleteByID(ctx, selected.ID))
	exists, err = store.Exists(ctx, replacement.RuleType, replacement.Pattern)
	require.NoError(t, err)
	require.True(t, exists)
}

// sqlFixturesRepositoryFileCheckRule shares exact SQL and columns and decodes only the selected test.
var sqlFixturesRepositoryFileCheckRule = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertRepositoryFileCheckRules_2f16d1e": `INSERT INTO "repository_file_check_rules" ("id", "rule_type", "pattern", "created_at", "updated_at") VALUES (DEFAULT, 'namespace', 'delete-by-id-org', DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"insertRepositoryFileCheckRules_0620cb6": `INSERT INTO "repository_file_check_rules" ("id", "rule_type", "pattern", "created_at", "updated_at") VALUES (DEFAULT, 'model_name', 'delete-by-id-org/model', DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"deleteRepositoryFileCheckRules_8723d7a": `DELETE FROM "repository_file_check_rules" AS "repository_file_check_rule" WHERE (id = 9)`,
		"selectRepositoryFileCheckRules_6728150": `SELECT EXISTS (SELECT "repository_file_check_rule"."id", "repository_file_check_rule"."rule_type", "repository_file_check_rule"."pattern", "repository_file_check_rule"."created_at", "repository_file_check_rule"."updated_at" FROM "repository_file_check_rules" AS "repository_file_check_rule" WHERE (rule_type = 'namespace') AND (pattern = 'delete-by-id-org'))`,
		"selectRepositoryFileCheckRules_8dcc595": `SELECT EXISTS (SELECT "repository_file_check_rule"."id", "repository_file_check_rule"."rule_type", "repository_file_check_rule"."pattern", "repository_file_check_rule"."created_at", "repository_file_check_rule"."updated_at" FROM "repository_file_check_rules" AS "repository_file_check_rule" WHERE (rule_type = 'model_name') AND (pattern = 'delete-by-id-org/model'))`,
	},
	Tests: map[string]map[string]string{
		"TestRepositoryFileCheckRuleStore_DeleteByID": {
			"saas": `[
{"columns":["id","created_at","updated_at"],"rows":[[9,{"clock_offset_us":-4895},{"clock_offset_us":-4895}]],"sql_ref":"insertRepositoryFileCheckRules_2f16d1e"},
{"columns":["id","created_at","updated_at"],"rows":[[10,{"clock_offset_us":-4895},{"clock_offset_us":-4895}]],"sql_ref":"insertRepositoryFileCheckRules_0620cb6"},
{"affected":1,"sql_ref":"deleteRepositoryFileCheckRules_8723d7a"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRepositoryFileCheckRules_6728150"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRepositoryFileCheckRules_8dcc595"},
{"columns":["id","created_at","updated_at"],"rows":[[11,{"clock_offset_us":-4895},{"clock_offset_us":-4895}]],"sql_ref":"insertRepositoryFileCheckRules_2f16d1e"},
{"affected":0,"sql_ref":"deleteRepositoryFileCheckRules_8723d7a"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRepositoryFileCheckRules_6728150"}
]`,
			"ee": `[
{"columns":["id","created_at","updated_at"],"rows":[[9,{"clock_offset_us":-5679},{"clock_offset_us":-5679}]],"sql_ref":"insertRepositoryFileCheckRules_2f16d1e"},
{"columns":["id","created_at","updated_at"],"rows":[[10,{"clock_offset_us":-5679},{"clock_offset_us":-5679}]],"sql_ref":"insertRepositoryFileCheckRules_0620cb6"},
{"affected":1,"sql_ref":"deleteRepositoryFileCheckRules_8723d7a"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRepositoryFileCheckRules_6728150"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRepositoryFileCheckRules_8dcc595"},
{"columns":["id","created_at","updated_at"],"rows":[[11,{"clock_offset_us":-5679},{"clock_offset_us":-5679}]],"sql_ref":"insertRepositoryFileCheckRules_2f16d1e"},
{"affected":0,"sql_ref":"deleteRepositoryFileCheckRules_8723d7a"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRepositoryFileCheckRules_6728150"}
]`,
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[6,{"clock_offset_us":-5370},{"clock_offset_us":-5370}]],"sql_ref":"insertRepositoryFileCheckRules_2f16d1e"},
{"columns":["id","created_at","updated_at"],"rows":[[7,{"clock_offset_us":-5370},{"clock_offset_us":-5370}]],"sql_ref":"insertRepositoryFileCheckRules_0620cb6"},
{"affected":1,"sql":"DELETE FROM \"repository_file_check_rules\" AS \"repository_file_check_rule\" WHERE (id = 6)"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRepositoryFileCheckRules_6728150"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRepositoryFileCheckRules_8dcc595"},
{"columns":["id","created_at","updated_at"],"rows":[[8,{"clock_offset_us":-5370},{"clock_offset_us":-5370}]],"sql_ref":"insertRepositoryFileCheckRules_2f16d1e"},
{"affected":0,"sql":"DELETE FROM \"repository_file_check_rules\" AS \"repository_file_check_rule\" WHERE (id = 6)"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectRepositoryFileCheckRules_6728150"}
]`,
		},
	},
})
