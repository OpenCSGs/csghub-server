package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestFileStore_FindByParentPath(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesFile)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	fs := database.NewFileStoreWithDB(db)

	// Create a repository
	rs := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	repo, err := rs.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		Name: "test-repo",
		Path: "fixtures/test-path",
	}, fixtureOptions))
	require.Nil(t, err)

	// Insert files with the same parent path
	files := []database.File{
		{Name: "file1", Path: "test-path/file1", ParentPath: "test-path", RepositoryID: repo.ID},
		{Name: "file2", Path: "test-path/file2", ParentPath: "test-path", RepositoryID: repo.ID},
	}
	err = fs.BatchCreate(ctx, files)
	require.Nil(t, err)

	// Query files by parent path
	result, err := fs.FindByParentPath(ctx, repo.ID, "test-path", nil)
	require.Nil(t, err)
	require.Equal(t, 2, len(result))

	names := []string{}
	for _, f := range result {
		names = append(names, f.Name)
	}
	require.ElementsMatch(t, []string{"file1", "file2"}, names)

	result, err = fs.FindByParentPath(ctx, repo.ID, "test-path", &types.OffsetPagination{
		Limit:  1,
		Offset: 1,
	})
	require.Nil(t, err)
	require.Equal(t, 1, len(result))

	names = []string{}
	for _, f := range result {
		names = append(names, f.Name)
	}
	require.ElementsMatch(t, []string{"file2"}, names)
}

func TestFileStore_BatchCreate(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesFile)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	fs := database.NewFileStoreWithDB(db)

	// Create a repository
	rs := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	repo, err := rs.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		Name: "test-repo",
		Path: "fixtures/test-path",
	}, fixtureOptions))
	require.Nil(t, err)

	// Insert multiple files
	files := []database.File{
		{Name: "file1", Path: "test-path/file1", ParentPath: "test-path", RepositoryID: repo.ID},
		{Name: "file2", Path: "test-path/file2", ParentPath: "test-path", RepositoryID: repo.ID},
	}
	err = fs.BatchCreate(ctx, files)
	require.Nil(t, err)

	// Validate files are inserted correctly
	result, err := fs.FindByParentPath(ctx, repo.ID, "test-path", nil)
	require.Nil(t, err)
	require.Equal(t, 2, len(result))

	names := []string{}
	for _, f := range result {
		names = append(names, f.Name)
	}
	require.ElementsMatch(t, []string{"file1", "file2"}, names)
}

// sqlFixturesFile shares exact SQL and columns and decodes only the selected test.
var sqlFixturesFile = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectNamespaces_c871091":   `SELECT EXISTS (SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (path = 'fixtures') AND "namespace"."deleted_at" IS NULL)`,
		"selectUsers_f8bcc46":        `SELECT "user"."id", "user"."git_id", "user"."name", "user"."username", "user"."email", "user"."password", "user"."namespace_id", "user"."uuid", "user"."account_status", "user"."status_id", "user"."reg_provider", "user"."gender", "user"."role_mask", "user"."phone", "user"."phone_area", "user"."phone_verified", "user"."email_verified", "user"."last_login_at", "user"."avatar", "user"."company_verified", "user"."password_hash", "user"."homepage", "user"."bio", "user"."can_change_user_name", "user"."verify_status", "user"."labels", "user"."deleted_at", "user"."login_frozen", "user"."retain_data", "user"."created_at", "user"."updated_at" FROM "users" AS "user" WHERE (username = 'fixtures') AND "user"."deleted_at" IS NULL`,
		"selectNamespaces_08a1cba":   `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (LOWER(path) = LOWER('fixtures')) ORDER BY deleted_at IS NULL DESC, (path = 'fixtures') DESC, id ASC LIMIT 1 FOR KEY SHARE`,
		"insertRepositories_abbf98d": `INSERT INTO "repositories" ("id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at") VALUES (DEFAULT, 0, 'fixtures/test-path', '', 'test-repo', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"`,
		"selectNamespaces_b4186de":   `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "namespaces" AS "namespace" LEFT JOIN "users" AS "user" ON ("user"."id" = "namespace"."user_id") AND "user"."deleted_at" IS NULL WHERE (LOWER(namespace.path) = LOWER('fixtures')) AND "namespace"."deleted_at" IS NULL ORDER BY (namespace.path = 'fixtures') DESC, namespace.id ASC LIMIT 1`,
	},
	Columns: map[string][]string{
		"usersFields_c304ed0":        {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"usersFields_4dde1b0":        {"id", "email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"repositoriesFields_18939ad": {"id", "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
		"namespacesFields_5ba20a5":   {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"filesFields_6cc56b3":        {"id", "name", "path", "parent_path", "size", "last_commit_message", "last_commit_date", "repository_id", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestFileStore_BatchCreate": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_c871091"},
{"sql_ref":"selectUsers_f8bcc46","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'fixtures', DEFAULT, '', DEFAULT, 'b1fe2f56-1f4d-5d19-8f2d-071be03a4548', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[17,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:20.75876Z"},{"time":"2026-11-05T13:58:20.75876Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'fixtures', 17, 'user', FALSE, DEFAULT, '0955cf67-3ccb-5667-9a81-fe896ac53386', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[16,null,{"time":"2026-11-05T13:58:20.75876Z"},{"time":"2026-11-05T13:58:20.75876Z"}]]},
{"tx":"begin"},
{"columns":["id","path","user_id","namespace_type","mirrored","deleted_at","uuid","created_at","updated_at"],"rows":[[16,"fixtures",17,"user",false,null,"0955cf67-3ccb-5667-9a81-fe896ac53386",{"time":"2026-11-05T13:58:20.75876Z"},{"time":"2026-11-05T13:58:20.75876Z"}]],"sql_ref":"selectNamespaces_08a1cba"},
{"rows":[[14,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:20.75876Z"},{"time":"2026-11-05T13:58:20.75876Z"}]],"sql_ref":"insertRepositories_abbf98d","columns_ref":"repositoriesFields_18939ad"},
{"rows":[[16,"fixtures",17,"user",false,null,"0955cf67-3ccb-5667-9a81-fe896ac53386",{"time":"2026-11-05T13:58:20.75876Z"},{"time":"2026-11-05T13:58:20.75876Z"},17,0,"","fixtures",null,"",0,"b1fe2f56-1f4d-5d19-8f2d-071be03a4548","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:20.75876Z"},{"time":"2026-11-05T13:58:20.75876Z"}]],"sql_ref":"selectNamespaces_b4186de","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"sql":"INSERT INTO \"files\" (\"id\", \"name\", \"path\", \"parent_path\", \"size\", \"last_commit_message\", \"last_commit_date\", \"repository_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'file1', 'test-path/file1', 'test-path', 0, '', '', 14, DEFAULT, DEFAULT), (DEFAULT, 'file2', 'test-path/file2', 'test-path', 0, '', '', 14, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[
  [3,{"time":"2026-11-05T13:58:20.75876Z"},{"time":"2026-11-05T13:58:20.75876Z"}],
  [4,{"time":"2026-11-05T13:58:20.75876Z"},{"time":"2026-11-05T13:58:20.75876Z"}]
]},
{"sql":"SELECT \"file\".\"id\", \"file\".\"name\", \"file\".\"path\", \"file\".\"parent_path\", \"file\".\"size\", \"file\".\"last_commit_message\", \"file\".\"last_commit_date\", \"file\".\"repository_id\", \"file\".\"created_at\", \"file\".\"updated_at\" FROM \"files\" AS \"file\" WHERE (parent_path = 'test-path' and repository_id = 14)","columns_ref":"filesFields_6cc56b3","rows":[
  [3,"file1","test-path/file1","test-path",0,"","",14,{"time":"2026-11-05T13:58:20.75876Z"},{"time":"2026-11-05T13:58:20.75876Z"}],
  [4,"file2","test-path/file2","test-path",0,"","",14,{"time":"2026-11-05T13:58:20.75876Z"},{"time":"2026-11-05T13:58:20.75876Z"}]
]}
]`,
		},
		"TestFileStore_FindByParentPath": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_c871091"},
{"sql_ref":"selectUsers_f8bcc46","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'fixtures', DEFAULT, '', DEFAULT, '99c95751-e94c-532b-a7a2-cf51aaf033e9', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[16,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:20.71635Z"},{"time":"2026-11-05T13:58:20.71635Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'fixtures', 16, 'user', FALSE, DEFAULT, 'd28e6661-8bda-5578-8081-9d75ea444867', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[15,null,{"time":"2026-11-05T13:58:20.71635Z"},{"time":"2026-11-05T13:58:20.71635Z"}]]},
{"tx":"begin"},
{"columns":["id","path","user_id","namespace_type","mirrored","deleted_at","uuid","created_at","updated_at"],"rows":[[15,"fixtures",16,"user",false,null,"d28e6661-8bda-5578-8081-9d75ea444867",{"time":"2026-11-05T13:58:20.71635Z"},{"time":"2026-11-05T13:58:20.71635Z"}]],"sql_ref":"selectNamespaces_08a1cba"},
{"rows":[[13,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:20.71635Z"},{"time":"2026-11-05T13:58:20.71635Z"}]],"sql_ref":"insertRepositories_abbf98d","columns_ref":"repositoriesFields_18939ad"},
{"rows":[[15,"fixtures",16,"user",false,null,"d28e6661-8bda-5578-8081-9d75ea444867",{"time":"2026-11-05T13:58:20.71635Z"},{"time":"2026-11-05T13:58:20.71635Z"},16,0,"","fixtures",null,"",0,"99c95751-e94c-532b-a7a2-cf51aaf033e9","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:20.71635Z"},{"time":"2026-11-05T13:58:20.71635Z"}]],"sql_ref":"selectNamespaces_b4186de","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"sql":"INSERT INTO \"files\" (\"id\", \"name\", \"path\", \"parent_path\", \"size\", \"last_commit_message\", \"last_commit_date\", \"repository_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'file1', 'test-path/file1', 'test-path', 0, '', '', 13, DEFAULT, DEFAULT), (DEFAULT, 'file2', 'test-path/file2', 'test-path', 0, '', '', 13, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[
  [1,{"time":"2026-11-05T13:58:20.71635Z"},{"time":"2026-11-05T13:58:20.71635Z"}],
  [2,{"time":"2026-11-05T13:58:20.71635Z"},{"time":"2026-11-05T13:58:20.71635Z"}]
]},
{"sql":"SELECT \"file\".\"id\", \"file\".\"name\", \"file\".\"path\", \"file\".\"parent_path\", \"file\".\"size\", \"file\".\"last_commit_message\", \"file\".\"last_commit_date\", \"file\".\"repository_id\", \"file\".\"created_at\", \"file\".\"updated_at\" FROM \"files\" AS \"file\" WHERE (parent_path = 'test-path' and repository_id = 13)","columns_ref":"filesFields_6cc56b3","rows":[
  [1,"file1","test-path/file1","test-path",0,"","",13,{"time":"2026-11-05T13:58:20.71635Z"},{"time":"2026-11-05T13:58:20.71635Z"}],
  [2,"file2","test-path/file2","test-path",0,"","",13,{"time":"2026-11-05T13:58:20.71635Z"},{"time":"2026-11-05T13:58:20.71635Z"}]
]},
{"sql":"SELECT \"file\".\"id\", \"file\".\"name\", \"file\".\"path\", \"file\".\"parent_path\", \"file\".\"size\", \"file\".\"last_commit_message\", \"file\".\"last_commit_date\", \"file\".\"repository_id\", \"file\".\"created_at\", \"file\".\"updated_at\" FROM \"files\" AS \"file\" WHERE (parent_path = 'test-path' and repository_id = 13) LIMIT 1 OFFSET 1","rows":[[2,"file2","test-path/file2","test-path",0,"","",13,{"time":"2026-11-05T13:58:20.71635Z"},{"time":"2026-11-05T13:58:20.71635Z"}]],"columns_ref":"filesFields_6cc56b3"}
]`,
		},
	},
})
