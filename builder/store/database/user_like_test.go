package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
)

// TestUserLikeStore_Add checks user Like Store Add with isolated SQL expectations.
func TestUserLikeStore_Add(t *testing.T) {
	t.Parallel()
	db := tests.InitSQLMockDB(t, sqlFixturesUserLike)
	ctx := context.TODO()

	ulikeStore := database.NewUserLikesStoreWithDB(db)
	repoStore := database.NewRepoStoreWithDBAndJobClients(db, nil, testutil.SQLMockTupleJobs{DB: db.BunDB})

	r, err := repoStore.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		Path: "fixtures/repo",
		ID:   2,
	}, storeFixtureOptions{tupleJobs: testutil.SQLMockTupleJobs{DB: db.BunDB}}))
	require.Nil(t, err)
	require.Equal(t, r.ID, int64(2))

	err = ulikeStore.Add(ctx, 1, 2)
	require.Nil(t, err)

	repo, err := repoStore.FindById(ctx, int64(2))
	require.Nil(t, err)
	require.Equal(t, repo.Likes, int64(1))
	// if duplicate add
	err = ulikeStore.Add(ctx, 1, 2)
	require.Nil(t, err)
	repo, err = repoStore.FindById(ctx, int64(2))
	require.Nil(t, err)
	require.Equal(t, repo.Likes, int64(1))
}

func TestUserLikeStore_LikeCollection(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesUserLike)

	ctx := context.TODO()

	ulikeStore := database.NewUserLikesStoreWithDB(db)
	colStore := database.NewCollectionStoreWithDB(db)

	c, err := colStore.CreateCollection(ctx, database.Collection{
		ID: 3,
	})
	require.Nil(t, err)
	require.Equal(t, c.ID, int64(3))

	err = ulikeStore.LikeCollection(ctx, 1, 3)
	require.Nil(t, err)

	col, err := colStore.FindById(ctx, int64(3))
	require.Nil(t, err)
	require.Equal(t, col.Likes, int64(1))
	// if duplicate add
	err = ulikeStore.LikeCollection(ctx, 1, 3)
	require.Nil(t, err)
	col, err = colStore.FindById(ctx, int64(3))
	require.Nil(t, err)
	require.Equal(t, col.Likes, int64(1))
}

func TestUserLikeStore_UnlikeCollection(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesUserLike)

	ctx := context.TODO()

	ulikeStore := database.NewUserLikesStoreWithDB(db)
	colStore := database.NewCollectionStoreWithDB(db)

	c, err := colStore.CreateCollection(ctx, database.Collection{
		ID:    3,
		Likes: 1,
	})
	require.Nil(t, err)
	require.Equal(t, c.ID, int64(3))

	err = ulikeStore.LikeCollection(ctx, 1, 3)
	require.Nil(t, err)

	err = ulikeStore.UnLikeCollection(ctx, 1, 3)
	require.Nil(t, err)

	col, err := colStore.FindById(ctx, int64(3))
	require.Nil(t, err)
	require.Equal(t, col.Likes, int64(1))
	// if duplicate delete
	err = ulikeStore.UnLikeCollection(ctx, 1, 3)
	require.Nil(t, err)

	col, err = colStore.FindById(ctx, int64(3))
	require.Nil(t, err)
	require.Equal(t, col.Likes, int64(1))
}

func TestUserLikeStore_Delete(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesUserLike)

	ctx := context.TODO()

	ulikeStore := database.NewUserLikesStoreWithDB(db)
	repoStore := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))

	r, err := repoStore.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		Path:  "fixtures/repo",
		ID:    2,
		Likes: 1,
	}, fixtureOptions))
	require.Nil(t, err)
	require.Equal(t, r.ID, int64(2))

	err = ulikeStore.Add(ctx, 1, 2)
	require.Nil(t, err)

	err = ulikeStore.Delete(ctx, 1, 2)
	require.Nil(t, err)

	repo, err := repoStore.FindById(ctx, int64(2))
	require.Nil(t, err)
	require.Equal(t, repo.Likes, int64(1))
	// if duplicate delete
	err = ulikeStore.Delete(ctx, 1, 2)
	require.Nil(t, err)

	repo, err = repoStore.FindById(ctx, int64(2))
	require.Nil(t, err)
	require.Equal(t, repo.Likes, int64(1))
}

func TestUserLikeStore_IsExist(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesUserLike)

	ctx := context.TODO()

	ulikeStore := database.NewUserLikesStoreWithDB(db)
	userStore := database.NewUserStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	repoStore := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))

	r, err := repoStore.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		Path: "fixtures/repo",
		ID:   2,
	}, fixtureOptions))
	require.Nil(t, err)
	require.Equal(t, r.ID, int64(2))

	err = userStore.Create(ctx, &database.User{
		ID:       1,
		Username: "wanghh2000",
	}, &database.Namespace{
		Path: "wanghh2000",
	})
	require.Nil(t, err)

	err = ulikeStore.Add(ctx, 1, 2)
	require.Nil(t, err)

	isExist, err := ulikeStore.IsExist(ctx, "wanghh2000", 2)
	require.Nil(t, err)
	require.Equal(t, true, isExist)
}

func TestUserLikeStore_IsExistCollection(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesUserLike)

	ctx := context.TODO()

	ulikeStore := database.NewUserLikesStoreWithDB(db)
	userStore := database.NewUserStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	colStore := database.NewCollectionStoreWithDB(db)

	err := userStore.Create(ctx, &database.User{
		ID:       1,
		Username: "wanghh2000",
	}, &database.Namespace{
		Path: "wanghh2000",
	})
	require.Nil(t, err)

	c, err := colStore.CreateCollection(ctx, database.Collection{
		ID:    2,
		Likes: 1,
	})
	require.Nil(t, err)
	require.Equal(t, c.ID, int64(2))

	err = ulikeStore.LikeCollection(ctx, 1, 2)
	require.Nil(t, err)

	isExist, err := ulikeStore.IsExistCollection(ctx, "wanghh2000", 2)
	require.Nil(t, err)
	require.Equal(t, true, isExist)
}

// sqlFixturesUserLike shares exact SQL and columns and decodes only the selected test.
var sqlFixturesUserLike = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertUserLikes_65af07d":    `INSERT INTO "user_likes" AS "user_like" ("id", "user_id", "repo_id", "collection_id", "deleted_at") VALUES (DEFAULT, 1, 0, 3, DEFAULT) ON CONFLICT (user_id, repo_id, collection_id) DO UPDATE SET deleted_at = NULL WHERE (user_like.deleted_at IS NOT NULL) RETURNING "id", "deleted_at"`,
		"selectCollections_4f95fae":  `SELECT "collection"."id", "collection"."namespace", "collection"."username", "collection"."user_id", "collection"."name", "collection"."theme", "collection"."nickname", "collection"."description", "collection"."private", "collection"."likes", "collection"."deleted_at", "collection"."created_at", "collection"."updated_at" FROM "collections" AS "collection" WHERE (id =3) AND "collection"."deleted_at" IS NULL`,
		"selectNamespaces_c871091":   `SELECT EXISTS (SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (path = 'fixtures') AND "namespace"."deleted_at" IS NULL)`,
		"selectUsers_f8bcc46":        `SELECT "user"."id", "user"."git_id", "user"."name", "user"."username", "user"."email", "user"."password", "user"."namespace_id", "user"."uuid", "user"."account_status", "user"."status_id", "user"."reg_provider", "user"."gender", "user"."role_mask", "user"."phone", "user"."phone_area", "user"."phone_verified", "user"."email_verified", "user"."last_login_at", "user"."avatar", "user"."company_verified", "user"."password_hash", "user"."homepage", "user"."bio", "user"."can_change_user_name", "user"."verify_status", "user"."labels", "user"."deleted_at", "user"."login_frozen", "user"."retain_data", "user"."created_at", "user"."updated_at" FROM "users" AS "user" WHERE (username = 'fixtures') AND "user"."deleted_at" IS NULL`,
		"selectNamespaces_08a1cba":   `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (LOWER(path) = LOWER('fixtures')) ORDER BY deleted_at IS NULL DESC, (path = 'fixtures') DESC, id ASC LIMIT 1 FOR KEY SHARE`,
		"selectNamespaces_b4186de":   `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "namespaces" AS "namespace" LEFT JOIN "users" AS "user" ON ("user"."id" = "namespace"."user_id") AND "user"."deleted_at" IS NULL WHERE (LOWER(namespace.path) = LOWER('fixtures')) AND "namespace"."deleted_at" IS NULL ORDER BY (namespace.path = 'fixtures') DESC, namespace.id ASC LIMIT 1`,
		"insertUserLikes_8e71160":    `INSERT INTO "user_likes" AS "user_like" ("id", "user_id", "repo_id", "collection_id", "deleted_at") VALUES (DEFAULT, 1, 2, 0, DEFAULT) ON CONFLICT (user_id, repo_id, collection_id) DO UPDATE SET deleted_at = NULL WHERE (user_like.deleted_at IS NOT NULL) RETURNING "id", "deleted_at"`,
		"updateStatement_59ddf76":    `update repositories set likes=COALESCE(likes, 0)+1 where id=2`,
		"selectRepositories_de84e30": `SELECT "repository"."id", "repository"."user_id", "repository"."path", "repository"."git_path", "repository"."name", "repository"."nickname", "repository"."description", "repository"."private", "repository"."pending_publish", "repository"."labels", "repository"."license", "repository"."compliance_status", "repository"."commercial_permission", "repository"."readme", "repository"."default_branch", "repository"."likes", "repository"."download_count", "repository"."repository_type", "repository"."http_clone_url", "repository"."ssh_clone_url", "repository"."source", "repository"."sync_status", "repository"."sensitive_check_status", "repository"."ms_path", "repository"."csg_path", "repository"."hf_path", "repository"."github_path", "repository"."lfs_objects_size", "repository"."star_count", "repository"."deleted_at", "repository"."migrated", "repository"."hashed", "repository"."org_inherit_blocked", "repository"."xnet_enabled", "repository"."current_xnet_migration_task_id", "repository"."xnet_migration_intent", "repository"."created_at", "repository"."updated_at" FROM "repositories" AS "repository" WHERE (id =2) AND "repository"."deleted_at" IS NULL`,
		"insertRepositories_e004143": `INSERT INTO "repositories" ("id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at") VALUES (2, 0, 'fixtures/repo', '', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"`,
		"insertUsers_174a47f":        `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (1, 0, '', 'wanghh2000', DEFAULT, '', DEFAULT, '', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "email", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
		"insertNamespaces_7cd4bdd":   `INSERT INTO "namespaces" ("id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at") VALUES (DEFAULT, 'wanghh2000', 1, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "deleted_at", "uuid", "created_at", "updated_at"`,
		"insertUsers_7bc3eba":        `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (DEFAULT, 0, '', 'fixtures', DEFAULT, '', DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "email", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
	},
	Columns: map[string][]string{
		"collectionsFields_1287b91":  {"id", "namespace", "username", "user_id", "name", "theme", "nickname", "description", "private", "likes", "deleted_at", "created_at", "updated_at"},
		"usersFields_c304ed0":        {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"usersFields_4dde1b0":        {"id", "email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"namespacesFields_8857af1":   {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at"},
		"namespacesFields_5ba20a5":   {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"repositoriesFields_acc79fa": {"id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at"},
		"repositoriesFields_0a1aee6": {"description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
		"usersFields_b9b196b":        {"email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestUserLikeStore_LikeCollection": {
			"default": `[
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (3, '', '', 0, '', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["description","likes","deleted_at","created_at","updated_at"],"rows":[[null,null,null,{"time":"2026-11-04T17:38:19.582401Z"},{"time":"2026-11-04T17:38:19.582401Z"}]]},
{"tx":"begin"},
{"columns":["id","deleted_at"],"rows":[[1,null]],"sql_ref":"insertUserLikes_65af07d"},
{"sql":"update collections set likes=COALESCE(likes, 0)+1 where id=3","affected":1},
{"tx":"commit"},
{"rows":[[3,"","",0,"","","",null,false,1,null,{"time":"2026-11-04T17:38:19.582401Z"},{"time":"2026-11-04T17:38:19.582401Z"}]],"sql_ref":"selectCollections_4f95fae","columns_ref":"collectionsFields_1287b91"},
{"tx":"begin"},
{"columns":["id","deleted_at"],"sql_ref":"insertUserLikes_65af07d"},
{"tx":"commit"},
{"rows":[[3,"","",0,"","","",null,false,1,null,{"time":"2026-11-04T17:38:19.582401Z"},{"time":"2026-11-04T17:38:19.582401Z"}]],"sql_ref":"selectCollections_4f95fae","columns_ref":"collectionsFields_1287b91"}
]`,
		},
		"TestUserLikeStore_UnlikeCollection": {
			"default": `[
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (3, '', '', 0, '', '', '', DEFAULT, FALSE, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["description","deleted_at","created_at","updated_at"],"rows":[[null,null,{"time":"2026-11-04T17:38:19.620996Z"},{"time":"2026-11-04T17:38:19.620996Z"}]]},
{"tx":"begin"},
{"columns":["id","deleted_at"],"rows":[[3,null]],"sql_ref":"insertUserLikes_65af07d"},
{"sql":"update collections set likes=COALESCE(likes, 0)+1 where id=3","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"DELETE FROM \"user_likes\" AS \"user_like\" WHERE (user_id = 1 and collection_id = 3)","affected":1},
{"sql":"update collections set likes=COALESCE(likes, 1)-1 where id=3","affected":1},
{"tx":"commit"},
{"rows":[[3,"","",0,"","","",null,false,1,null,{"time":"2026-11-04T17:38:19.620996Z"},{"time":"2026-11-04T17:38:19.620996Z"}]],"sql_ref":"selectCollections_4f95fae","columns_ref":"collectionsFields_1287b91"},
{"tx":"begin"},
{"sql":"DELETE FROM \"user_likes\" AS \"user_like\" WHERE (user_id = 1 and collection_id = 3)","affected":0},
{"tx":"commit"},
{"rows":[[3,"","",0,"","","",null,false,1,null,{"time":"2026-11-04T17:38:19.620996Z"},{"time":"2026-11-04T17:38:19.620996Z"}]],"sql_ref":"selectCollections_4f95fae","columns_ref":"collectionsFields_1287b91"}
]`,
		},
		"TestUserLikeStore_Delete": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_c871091"},
{"sql_ref":"selectUsers_f8bcc46","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'fixtures', DEFAULT, '', DEFAULT, '0a51b0cf-dab0-5545-be37-8e5fabc9d3a6', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[220,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:28.053386Z"},{"time":"2026-11-05T13:58:28.053386Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'fixtures', 220, 'user', FALSE, DEFAULT, 'a09101f6-d0fd-5a7e-8096-d1e9333aee8c', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[290,null,{"time":"2026-11-05T13:58:28.053386Z"},{"time":"2026-11-05T13:58:28.053386Z"}]]},
{"tx":"begin"},
{"rows":[[290,"fixtures",220,"user",false,null,"a09101f6-d0fd-5a7e-8096-d1e9333aee8c",{"time":"2026-11-05T13:58:28.053386Z"},{"time":"2026-11-05T13:58:28.053386Z"}]],"sql_ref":"selectNamespaces_08a1cba","columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (2, 0, 'fixtures/repo', '', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', 1, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","columns":["description","pending_publish","labels","license","compliance_status","commercial_permission","readme","download_count","http_clone_url","ssh_clone_url","source","sync_status","sensitive_check_status","ms_path","csg_path","hf_path","github_path","lfs_objects_size","star_count","deleted_at","org_inherit_blocked","xnet_migration_intent","created_at","updated_at"],"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:28.053386Z"},{"time":"2026-11-05T13:58:28.053386Z"}]]},
{"rows":[[290,"fixtures",220,"user",false,null,"a09101f6-d0fd-5a7e-8096-d1e9333aee8c",{"time":"2026-11-05T13:58:28.053386Z"},{"time":"2026-11-05T13:58:28.053386Z"},220,0,"","fixtures",null,"",0,"0a51b0cf-dab0-5545-be37-8e5fabc9d3a6","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:28.053386Z"},{"time":"2026-11-05T13:58:28.053386Z"}]],"sql_ref":"selectNamespaces_b4186de","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","deleted_at"],"rows":[[6,null]],"sql_ref":"insertUserLikes_8e71160"},
{"affected":1,"sql_ref":"updateStatement_59ddf76"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"DELETE FROM \"user_likes\" AS \"user_like\" WHERE (user_id = 1 and repo_id = 2)","affected":1},
{"sql":"update repositories set likes=COALESCE(likes, 1)-1 where id=2","affected":1},
{"tx":"commit"},
{"rows":[[2,0,"fixtures/repo","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",1,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:28.053386Z"},{"time":"2026-11-05T13:58:28.053386Z"}]],"sql_ref":"selectRepositories_de84e30","columns_ref":"repositoriesFields_acc79fa"},
{"tx":"begin"},
{"sql":"DELETE FROM \"user_likes\" AS \"user_like\" WHERE (user_id = 1 and repo_id = 2)","affected":0},
{"tx":"commit"},
{"rows":[[2,0,"fixtures/repo","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",1,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"time":"2026-11-05T13:58:28.053386Z"},{"time":"2026-11-05T13:58:28.053386Z"}]],"sql_ref":"selectRepositories_de84e30","columns_ref":"repositoriesFields_acc79fa"}
]`,
		},
		"TestUserLikeStore_IsExist": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_c871091"},
{"rows":[],"sql_ref":"selectUsers_f8bcc46","columns_ref":"usersFields_c304ed0"},
{"rows":[[85,null,"active",null,"none",null,false,null,{"clock_offset_us":-12369},{"clock_offset_us":-12369}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'fixtures', DEFAULT, '', DEFAULT, 'c8823e42-7c05-5b81-b82a-2211bdc79773', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[124,null,{"clock_offset_us":-12369},{"clock_offset_us":-12369}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'fixtures', 85, 'user', FALSE, DEFAULT, '46044528-a2ff-5bb6-813c-748df1b87d34', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"tx":"begin"},
{"rows":[[124,"fixtures",85,"user",false,null,"46044528-a2ff-5bb6-813c-748df1b87d34",{"clock_offset_us":-12369},{"clock_offset_us":-12369}]],"sql_ref":"selectNamespaces_08a1cba","columns_ref":"namespacesFields_8857af1"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":-12369},{"clock_offset_us":-12369}]],"sql_ref":"insertRepositories_e004143","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[124,"fixtures",85,"user",false,null,"46044528-a2ff-5bb6-813c-748df1b87d34",{"clock_offset_us":-12369},{"clock_offset_us":-12369},85,0,"","fixtures",null,"",0,"c8823e42-7c05-5b81-b82a-2211bdc79773","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-12369},{"clock_offset_us":-12369}]],"sql_ref":"selectNamespaces_b4186de","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-12369},{"clock_offset_us":-12369}]],"sql_ref":"insertUsers_174a47f","columns_ref":"usersFields_b9b196b"},
{"columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[125,null,null,{"clock_offset_us":-12369},{"clock_offset_us":-12369}]],"sql_ref":"insertNamespaces_7cd4bdd"},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 125 WHERE (id = 1 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","deleted_at"],"rows":[[3,null]],"sql_ref":"insertUserLikes_8e71160"},
{"affected":1,"sql_ref":"updateStatement_59ddf76"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT \"user_like\".\"id\", \"user_like\".\"user_id\", \"user_like\".\"repo_id\", \"user_like\".\"collection_id\", \"user_like\".\"deleted_at\" FROM \"user_likes\" AS \"user_like\" JOIN users ON users.id = user_like.user_id WHERE (user_like.repo_id = 2 and users.username = 'wanghh2000') AND \"user_like\".\"deleted_at\" IS NULL)"}
]`,
		},
		"TestUserLikeStore_IsExistCollection": {
			"default": `[
{"tx":"begin"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-9296},{"clock_offset_us":-9296}]],"sql_ref":"insertUsers_174a47f","columns_ref":"usersFields_b9b196b"},
{"columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[126,null,null,{"clock_offset_us":-9296},{"clock_offset_us":-9296}]],"sql_ref":"insertNamespaces_7cd4bdd"},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 126 WHERE (id = 1 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"columns":["description","deleted_at","created_at","updated_at"],"rows":[[null,null,{"clock_offset_us":-9296},{"clock_offset_us":-9296}]],"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (2, '', '', 0, '', '', '', DEFAULT, FALSE, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"description\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"tx":"begin"},
{"columns":["id","deleted_at"],"rows":[[4,null]],"sql":"INSERT INTO \"user_likes\" AS \"user_like\" (\"id\", \"user_id\", \"repo_id\", \"collection_id\", \"deleted_at\") VALUES (DEFAULT, 1, 0, 2, DEFAULT) ON CONFLICT (user_id, repo_id, collection_id) DO UPDATE SET deleted_at = NULL WHERE (user_like.deleted_at IS NOT NULL) RETURNING \"id\", \"deleted_at\""},
{"affected":1,"sql":"update collections set likes=COALESCE(likes, 0)+1 where id=2"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT \"user_like\".\"id\", \"user_like\".\"user_id\", \"user_like\".\"repo_id\", \"user_like\".\"collection_id\", \"user_like\".\"deleted_at\" FROM \"user_likes\" AS \"user_like\" JOIN users ON users.id = user_like.user_id WHERE (user_like.collection_id = 2 and users.username = 'wanghh2000') AND \"user_like\".\"deleted_at\" IS NULL)"}
]`,
		},
		"TestUserLikeStore_Add": {
			"ee": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_c871091"},
{"rows":[],"sql_ref":"selectUsers_f8bcc46","columns_ref":"usersFields_c304ed0"},
{"rows":[[113,null,"active",null,"none",null,false,null,{"clock_offset_us":-12405},{"clock_offset_us":-12405}]],"bindings":[{"kind":"uuid4","value":"85e2b944-994f-4540-8535-d642dfe5ad2a"}],"sql_ref":"insertUsers_7bc3eba","columns_ref":"usersFields_4dde1b0"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[120,null,{"clock_offset_us":-12405},{"clock_offset_us":-12405}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'fixtures', 113, 'user', FALSE, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"3c0fbca5-8a73-4cae-afbb-ff5f7a555b1c"}]},
{"tx":"begin"},
{"rows":[[120,"fixtures",113,"user",false,null,"3c0fbca5-8a73-4cae-afbb-ff5f7a555b1c",{"clock_offset_us":-12405},{"clock_offset_us":-12405}]],"sql_ref":"selectNamespaces_08a1cba","columns_ref":"namespacesFields_8857af1"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":-12405},{"clock_offset_us":-12405}]],"sql_ref":"insertRepositories_e004143","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[120,"fixtures",113,"user",false,null,"3c0fbca5-8a73-4cae-afbb-ff5f7a555b1c",{"clock_offset_us":-12405},{"clock_offset_us":-12405},113,0,"","fixtures",null,"",0,"85e2b944-994f-4540-8535-d642dfe5ad2a","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-12405},{"clock_offset_us":-12405}]],"sql_ref":"selectNamespaces_b4186de","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","deleted_at"],"rows":[[3,null]],"sql_ref":"insertUserLikes_8e71160"},
{"affected":1,"sql_ref":"updateStatement_59ddf76"},
{"tx":"commit"},
{"rows":[[2,0,"fixtures/repo","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",1,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"clock_offset_us":-12405},{"clock_offset_us":-12405}]],"sql_ref":"selectRepositories_de84e30","columns_ref":"repositoriesFields_acc79fa"},
{"tx":"begin"},
{"columns":["id","deleted_at"],"rows":[],"sql_ref":"insertUserLikes_8e71160"},
{"tx":"commit"},
{"rows":[[2,0,"fixtures/repo","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",1,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"clock_offset_us":-12405},{"clock_offset_us":-12405}]],"sql_ref":"selectRepositories_de84e30","columns_ref":"repositoriesFields_acc79fa"}
]`,
			"saas": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_c871091"},
{"rows":[],"sql_ref":"selectUsers_f8bcc46","columns_ref":"usersFields_c304ed0"},
{"rows":[[80,null,"active",null,"none",null,false,null,{"clock_offset_us":-8816},{"clock_offset_us":-8816}]],"bindings":[{"kind":"uuid4","value":"c876f0d1-bdee-4cba-b3c6-c2e8ce197d12"}],"sql_ref":"insertUsers_7bc3eba","columns_ref":"usersFields_4dde1b0"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[76,null,{"clock_offset_us":-8816},{"clock_offset_us":-8816}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'fixtures', 80, 'user', FALSE, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"68ce6aa9-e2c0-42e0-b689-4f9955c402fa"}]},
{"tx":"begin"},
{"rows":[[76,"fixtures",80,"user",false,null,"68ce6aa9-e2c0-42e0-b689-4f9955c402fa",{"clock_offset_us":-8816},{"clock_offset_us":-8816}]],"sql_ref":"selectNamespaces_08a1cba","columns_ref":"namespacesFields_8857af1"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":-8816},{"clock_offset_us":-8816}]],"sql_ref":"insertRepositories_e004143","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[76,"fixtures",80,"user",false,null,"68ce6aa9-e2c0-42e0-b689-4f9955c402fa",{"clock_offset_us":-8816},{"clock_offset_us":-8816},80,0,"","fixtures",null,"",0,"c876f0d1-bdee-4cba-b3c6-c2e8ce197d12","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-8816},{"clock_offset_us":-8816}]],"sql_ref":"selectNamespaces_b4186de","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","deleted_at"],"rows":[[3,null]],"sql_ref":"insertUserLikes_8e71160"},
{"affected":1,"sql_ref":"updateStatement_59ddf76"},
{"tx":"commit"},
{"rows":[[2,0,"fixtures/repo","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",1,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"clock_offset_us":-8816},{"clock_offset_us":-8816}]],"sql_ref":"selectRepositories_de84e30","columns_ref":"repositoriesFields_acc79fa"},
{"tx":"begin"},
{"columns":["id","deleted_at"],"rows":[],"sql_ref":"insertUserLikes_8e71160"},
{"tx":"commit"},
{"rows":[[2,0,"fixtures/repo","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",1,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"clock_offset_us":-8816},{"clock_offset_us":-8816}]],"sql_ref":"selectRepositories_de84e30","columns_ref":"repositoriesFields_acc79fa"}
]`,
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectNamespaces_c871091"},
{"rows":[],"sql_ref":"selectUsers_f8bcc46","columns_ref":"usersFields_c304ed0"},
{"rows":[[11,null,"active",null,"none",null,false,null,{"clock_offset_us":-9126},{"clock_offset_us":-9126}]],"bindings":[{"kind":"uuid4","value":"568f848a-fe47-4d77-aa18-de1d888ecbff"}],"sql_ref":"insertUsers_7bc3eba","columns_ref":"usersFields_4dde1b0"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[14,null,{"clock_offset_us":-9126},{"clock_offset_us":-9126}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'fixtures', 11, 'user', FALSE, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"36be8d08-7abb-4f64-bb74-3c086cf6136f"}]},
{"tx":"begin"},
{"rows":[[14,"fixtures",11,"user",false,null,"36be8d08-7abb-4f64-bb74-3c086cf6136f",{"clock_offset_us":-9126},{"clock_offset_us":-9126}]],"sql_ref":"selectNamespaces_08a1cba","columns_ref":"namespacesFields_8857af1"},
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":-9126},{"clock_offset_us":-9126}]],"sql_ref":"insertRepositories_e004143","columns_ref":"repositoriesFields_0a1aee6"},
{"rows":[[14,"fixtures",11,"user",false,null,"36be8d08-7abb-4f64-bb74-3c086cf6136f",{"clock_offset_us":-9126},{"clock_offset_us":-9126},11,0,"","fixtures",null,"",0,"568f848a-fe47-4d77-aa18-de1d888ecbff","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-9126},{"clock_offset_us":-9126}]],"sql_ref":"selectNamespaces_b4186de","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","deleted_at"],"rows":[[1,null]],"sql_ref":"insertUserLikes_8e71160"},
{"affected":1,"sql_ref":"updateStatement_59ddf76"},
{"tx":"commit"},
{"rows":[[2,0,"fixtures/repo","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",1,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"clock_offset_us":-9126},{"clock_offset_us":-9126}]],"sql_ref":"selectRepositories_de84e30","columns_ref":"repositoriesFields_acc79fa"},
{"tx":"begin"},
{"columns":["id","deleted_at"],"rows":[],"sql_ref":"insertUserLikes_8e71160"},
{"tx":"commit"},
{"rows":[[2,0,"fixtures/repo","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",1,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"clock_offset_us":-9126},{"clock_offset_us":-9126}]],"sql_ref":"selectRepositories_de84e30","columns_ref":"repositoriesFields_acc79fa"}
]`,
		},
	},
})
