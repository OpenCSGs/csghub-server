package database_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestRepositoryAuthorizationStore_CRUD verifies direct repository grants and their idempotent mutations.
func TestRepositoryAuthorizationStore_CRUD(t *testing.T) {
	db := tests.InitSQLMockDB(t, sqlFixturesRepositoryAuthorization)
	setOrgStoreTestDB(t, db)

	ctx := context.Background()
	store := database.NewRepositoryAuthorizationStoreWithRebacTupleJobClient(db, testutil.SQLMockTupleJobs{DB: db.BunDB})
	const repositoryID int64 = 900001
	// Grant mutations serialize on their repository row.
	_, err := db.Core.NewInsert().Model(&database.Repository{ID: repositoryID, Path: "repo-auth-user/repo", RepositoryType: types.ModelRepo}).Exec(ctx)
	require.NoError(t, err)

	user := &database.User{Username: "repo-auth-user", UUID: "repo-auth-user"}
	require.NoError(t, database.NewUserStoreWithDBAndJobClients(db, nil, testutil.SQLMockTupleJobs{DB: db.BunDB}).Create(ctx, user, &database.Namespace{Path: "repo-auth-user"}))
	organization := &database.Organization{Nickname: "repo-auth-org", Name: "repo-auth-org", UUID: uuid.New()}
	require.NoError(t, database.NewOrgStore(false, nil).Create(ctx, organization, &database.Namespace{Path: "repo-auth-org"}))

	organizationGrant := &database.RepositoryAuthorization{
		RepositoryID: repositoryID,
		SubjectType:  types.RepoAuthSubjectOrganization,
		SubjectID:    organization.ID,
		SubjectUUID:  "org-original-uuid",
		Role:         types.UserWrite,
		CreateUserID: 400001,
	}
	require.NoError(t, store.Create(ctx, organizationGrant))
	require.NotZero(t, organizationGrant.ID)

	found, err := store.Find(ctx, repositoryID, organization.ID, types.RepoAuthSubjectOrganization)
	require.NoError(t, err)
	require.Equal(t, "org-original-uuid", found.SubjectUUID)
	require.Equal(t, types.UserWrite, found.Role)

	// Creating the same repository-subject pair updates the existing grant instead of inserting a duplicate.
	updatedOrganizationGrant := &database.RepositoryAuthorization{
		RepositoryID: repositoryID,
		SubjectType:  types.RepoAuthSubjectOrganization,
		SubjectID:    organization.ID,
		SubjectUUID:  "org-updated-uuid",
		Role:         types.UserRead,
		CreateUserID: 400002,
	}
	require.NoError(t, store.Create(ctx, updatedOrganizationGrant))

	found, err = store.Find(ctx, repositoryID, organization.ID, types.RepoAuthSubjectOrganization)
	require.NoError(t, err)
	require.Equal(t, organizationGrant.ID, found.ID)
	require.Equal(t, "org-updated-uuid", found.SubjectUUID)
	require.Equal(t, types.UserRead, found.Role)
	require.Equal(t, int64(400001), found.CreateUserID)

	userGrant := &database.RepositoryAuthorization{
		RepositoryID: repositoryID,
		SubjectType:  types.RepoAuthSubjectUser,
		SubjectID:    user.ID,
		SubjectUUID:  "user-uuid",
		Role:         types.UserRead,
		CreateUserID: 400002,
	}
	require.NoError(t, store.Create(ctx, userGrant))

	items, count, err := store.List(ctx, repositoryID, 1, 1)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.Len(t, items, 1)
	require.Equal(t, user.ID, items[0].SubjectID)

	items, count, err = store.List(ctx, repositoryID, 0, 0)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.Len(t, items, 2)

	allItems, err := store.ListByRepository(ctx, repositoryID)
	require.NoError(t, err)
	require.Len(t, allItems, 2)

	require.NoError(t, store.UpdateRole(ctx, repositoryID, user.ID, types.RepoAuthSubjectUser, types.UserWrite))
	found, err = store.Find(ctx, repositoryID, user.ID, types.RepoAuthSubjectUser)
	require.NoError(t, err)
	require.Equal(t, types.UserWrite, found.Role)

	userItems, err := store.ListBySubject(ctx, types.RepoAuthSubjectUser, user.ID)
	require.NoError(t, err)
	require.Len(t, userItems, 1)
	require.Equal(t, repositoryID, userItems[0].RepositoryID)

	require.NoError(t, store.Delete(ctx, repositoryID, user.ID, types.RepoAuthSubjectUser))
	require.NoError(t, store.Delete(ctx, repositoryID, user.ID, types.RepoAuthSubjectUser))
	_, err = store.Find(ctx, repositoryID, user.ID, types.RepoAuthSubjectUser)
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	require.ErrorIs(t, store.UpdateRole(ctx, repositoryID, user.ID, types.RepoAuthSubjectUser, types.UserRead), errorx.ErrRepoAuthorizationNotFound)

	require.NoError(t, store.DeleteBySubject(ctx, types.RepoAuthSubjectOrganization, organization.ID))
	require.NoError(t, store.DeleteBySubject(ctx, types.RepoAuthSubjectOrganization, organization.ID))
	organizationItems, err := store.ListBySubject(ctx, types.RepoAuthSubjectOrganization, organization.ID)
	require.NoError(t, err)
	require.Empty(t, organizationItems)

	require.NoError(t, store.DeleteByRepository(ctx, repositoryID))
	require.NoError(t, store.DeleteByRepository(ctx, repositoryID))
	items, count, err = store.List(ctx, repositoryID, 50, 1)
	require.NoError(t, err)
	require.Zero(t, count)
	require.Empty(t, items)
}

// TestRepositoryAuthorizationStore_RejectsUnsupportedRole verifies the store role allowlist.
func TestRepositoryAuthorizationStore_RejectsUnsupportedRole(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesRepositoryAuthorization)

	store := database.NewRepositoryAuthorizationStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))
	authorization := &database.RepositoryAuthorization{
		RepositoryID: 900002,
		SubjectType:  types.RepoAuthSubjectUser,
		SubjectID:    300002,
		SubjectUUID:  "user-uuid",
		Role:         types.UserAdmin,
		CreateUserID: 400001,
	}

	require.ErrorIs(t, store.Create(context.Background(), authorization), errorx.ErrReqParamInvalid)
	require.ErrorIs(t, store.UpdateRole(context.Background(), authorization.RepositoryID, authorization.SubjectID, authorization.SubjectType, types.UserAdmin), errorx.ErrReqParamInvalid)
}

// TestRepositoryAuthorizationStore_InvalidSubjectSkipsSQL verifies business decisions and ordered SQL calls without PostgreSQL.
func TestRepositoryAuthorizationStore_InvalidSubjectSkipsSQL(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesRepositoryAuthorization)

	ctx := context.Background()
	store := database.NewRepositoryAuthorizationStoreWithRebacTupleJobClient(db, &sqlFixtureTupleJobs{DB: db.BunDB})
	invalidSubjectType := types.RepoAuthSubjectType("invalid")
	authorization := &database.RepositoryAuthorization{
		RepositoryID: 900003,
		SubjectType:  invalidSubjectType,
		SubjectID:    300003,
		SubjectUUID:  "invalid-subject-uuid",
		Role:         types.UserRead,
		CreateUserID: 400001,
	}

	require.ErrorIs(t, store.Create(ctx, authorization), errorx.ErrReqParamInvalid)
	_, err := store.Find(ctx, authorization.RepositoryID, authorization.SubjectID, invalidSubjectType)
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
	require.ErrorIs(t, store.UpdateRole(ctx, authorization.RepositoryID, authorization.SubjectID, invalidSubjectType, types.UserWrite), errorx.ErrReqParamInvalid)
	require.ErrorIs(t, store.Delete(ctx, authorization.RepositoryID, authorization.SubjectID, invalidSubjectType), errorx.ErrReqParamInvalid)
	require.ErrorIs(t, store.DeleteBySubject(ctx, invalidSubjectType, authorization.SubjectID), errorx.ErrReqParamInvalid)
	_, err = store.ListBySubject(ctx, invalidSubjectType, authorization.SubjectID)
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)

}

// sqlFixturesRepositoryAuthorization shares exact SQL and columns and decodes only the selected test.
var sqlFixturesRepositoryAuthorization = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertRepositories_35fe40a":             `INSERT INTO "repositories" ("id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at") VALUES (900001, 0, 'repo-auth-user/repo', '', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"`,
		"insertUsers_6913720":                    `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (DEFAULT, 0, '', 'repo-auth-user', DEFAULT, '', DEFAULT, 'repo-auth-user', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "email", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
		"insertOrganizations_e016cd3":            `INSERT INTO "organizations" ("id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "is_root", "is_hierarchical", "namespace_id", "verify_status", "uuid", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'repo-auth-org', 'repo-auth-org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "verify_status", "deleted_at", "created_at", "updated_at"`,
		"insertNamespaces_9974c34":               `INSERT INTO "namespaces" AS "namespace" ("id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at") VALUES (DEFAULT, 'repo-auth-org', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING "id", "deleted_at", "uuid", "created_at", "updated_at"`,
		"selectOrganizations_eb8c1c6":            `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (id = 44)`,
		"selectOrganizations_b4ed2e9":            `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (id = 44) FOR UPDATE`,
		"selectRepositories_bc8bb63":             `SELECT "repository"."id" FROM "repositories" AS "repository" WHERE (id = 900001) AND "repository"."deleted_at" IS NULL FOR UPDATE`,
		"selectRepositoryAuthorizations_6537a72": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_type = 'organization' AND subject_id = 44)`,
		"selectRepositoryAuthorizations_d2fea96": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_id = 44 AND subject_type = 'organization') LIMIT 1`,
		"selectStatement_a918c5e":                `SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:107', 0))`,
		"selectRepositoryAuthorizations_b691613": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_type = 'user' AND subject_id = 107)`,
		"selectUsers_d37d2ae":                    `SELECT "user"."id" FROM "users" AS "user" WHERE (id = 107) AND "user"."deleted_at" IS NULL`,
		"selectRepositoryAuthorizations_0fb5bad": `SELECT count(*) FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND ( (subject_type = 'user' AND EXISTS ( SELECT 1 FROM users WHERE users.id = subject_id AND users.deleted_at IS NULL )) OR (subject_type = 'organization' AND EXISTS ( SELECT 1 FROM organizations WHERE organizations.id = subject_id AND organizations.deleted_at IS NULL )) ))`,
		"selectRepositoryAuthorizations_4828756": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND ( (subject_type = 'user' AND EXISTS ( SELECT 1 FROM users WHERE users.id = subject_id AND users.deleted_at IS NULL )) OR (subject_type = 'organization' AND EXISTS ( SELECT 1 FROM organizations WHERE organizations.id = subject_id AND organizations.deleted_at IS NULL )) )) ORDER BY "id" DESC LIMIT 1`,
		"selectRepositoryAuthorizations_7333f58": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND ( (subject_type = 'user' AND EXISTS ( SELECT 1 FROM users WHERE users.id = subject_id AND users.deleted_at IS NULL )) OR (subject_type = 'organization' AND EXISTS ( SELECT 1 FROM organizations WHERE organizations.id = subject_id AND organizations.deleted_at IS NULL )) )) ORDER BY "id" DESC LIMIT 50`,
		"selectRepositoryAuthorizations_9b6408a": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001) ORDER BY "id" DESC`,
		"updateRepositoryAuthorizations_2b321f6": `UPDATE "repository_authorizations" AS "repository_authorization" SET role = 'write', updated_at = CURRENT_TIMESTAMP WHERE ("repository_authorization"."id" = 6)`,
		"selectRepositoryAuthorizations_8a03e91": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_id = 107 AND subject_type = 'user') LIMIT 1`,
		"deleteRepositoryAuthorizations_9d9d59b": `DELETE FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001)`,
		"selectOrganizations_e646eab":            `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (id = 30)`,
		"selectOrganizations_9465daf":            `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (id = 30) FOR UPDATE`,
		"selectRepositoryAuthorizations_a1619eb": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_type = 'organization' AND subject_id = 30)`,
		"selectRepositoryAuthorizations_05aaf41": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_id = 30 AND subject_type = 'organization') LIMIT 1`,
		"selectStatement_837e3f2":                `SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:67', 0))`,
		"selectRepositoryAuthorizations_5c66037": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_type = 'user' AND subject_id = 67)`,
		"selectUsers_d92f151":                    `SELECT "user"."id" FROM "users" AS "user" WHERE (id = 67) AND "user"."deleted_at" IS NULL`,
		"selectRepositoryAuthorizations_1d9c7d1": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_id = 67 AND subject_type = 'user') LIMIT 1`,
		"selectOrganizations_87e70c9":            `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (id = 9)`,
		"selectOrganizations_47cf362":            `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (id = 9) FOR UPDATE`,
		"selectRepositoryAuthorizations_2960d83": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_type = 'organization' AND subject_id = 9)`,
		"selectRepositoryAuthorizations_1f3dca4": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_id = 9 AND subject_type = 'organization') LIMIT 1`,
		"selectStatement_b6c500f":                `SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:5', 0))`,
		"selectRepositoryAuthorizations_73bd1d4": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_type = 'user' AND subject_id = 5)`,
		"selectUsers_ea60616":                    `SELECT "user"."id" FROM "users" AS "user" WHERE (id = 5) AND "user"."deleted_at" IS NULL`,
		"selectRepositoryAuthorizations_611ba5e": `SELECT "repository_authorization"."id", "repository_authorization"."repository_id", "repository_authorization"."subject_type", "repository_authorization"."subject_id", "repository_authorization"."subject_uuid", "repository_authorization"."role", "repository_authorization"."create_user_id", "repository_authorization"."created_at", "repository_authorization"."updated_at" FROM "repository_authorizations" AS "repository_authorization" WHERE (repository_id = 900001 AND subject_id = 5 AND subject_type = 'user') LIMIT 1`,
	},
	Columns: map[string][]string{
		"repositoriesFields_0a1aee6":             {"description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
		"usersFields_4dde1b0":                    {"id", "email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"organizationsFields_816a592":            {"id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "is_root", "is_hierarchical", "namespace_id", "verify_status", "uuid", "deleted_at", "created_at", "updated_at"},
		"repositoryAuthorizationsFields_e94da0a": {"id", "repository_id", "subject_type", "subject_id", "subject_uuid", "role", "create_user_id", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestRepositoryAuthorizationStore_RejectsUnsupportedRole": {
			"default": `[
]`,
		},
		"TestRepositoryAuthorizationStore_CRUD": {
			"ee": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql_ref":"insertRepositories_35fe40a","columns_ref":"repositoriesFields_0a1aee6"},
{"tx":"begin"},
{"rows":[[107,null,"active",null,"none",null,false,null,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql_ref":"insertUsers_6913720","columns_ref":"usersFields_4dde1b0"},
{"columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[117,null,null,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'repo-auth-user', 107, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\""},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 117 WHERE (id = 107 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","verify_status","deleted_at","created_at","updated_at"],"rows":[[44,"none",null,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"bindings":[{"kind":"uuid4","value":"6dc7754d-2978-4751-8f8b-e8ca2389174d"}],"sql_ref":"insertOrganizations_e016cd3"},
{"columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[118,null,null,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql_ref":"insertNamespaces_9974c34"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'repo-auth-org', \"path\" = 'repo-auth-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 118, \"verify_status\" = 'none', \"uuid\" = '{{uuid4}}', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 44)","bindings":[{"kind":"uuid4","value":"6dc7754d-2978-4751-8f8b-e8ca2389174d"},{"kind":"timestamp","value":"2026-11-13 16:49:34.440842+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[44,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,118,"none",{"bytes":"NmRjNzc1NGQtMjk3OC00NzUxLThmOGItZThjYTIzODkxNzRk"},null,{"clock_offset_us":-18552},{"time":"2026-11-13T16:49:34.440842Z"}]],"sql_ref":"selectOrganizations_eb8c1c6","columns_ref":"organizationsFields_816a592"},
{"rows":[[44,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,118,"none",{"bytes":"NmRjNzc1NGQtMjk3OC00NzUxLThmOGItZThjYTIzODkxNzRk"},null,{"clock_offset_us":-18552},{"time":"2026-11-13T16:49:34.440842Z"}]],"sql_ref":"selectOrganizations_b4ed2e9","columns_ref":"organizationsFields_816a592"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_6537a72","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["id","created_at","updated_at"],"rows":[[4,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql":"INSERT INTO \"repository_authorizations\" AS \"repository_authorization\" (\"id\", \"repository_id\", \"subject_type\", \"subject_id\", \"subject_uuid\", \"role\", \"create_user_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 900001, 'organization', 44, 'org-original-uuid', 'write', 400001, DEFAULT, DEFAULT) ON CONFLICT (repository_id, subject_type, subject_id) DO UPDATE SET subject_uuid = EXCLUDED.subject_uuid, role = EXCLUDED.role, updated_at = CURRENT_TIMESTAMP RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"commit"},
{"rows":[[4,900001,"organization",44,"org-original-uuid","write",400001,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql_ref":"selectRepositoryAuthorizations_d2fea96","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"rows":[[44,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,118,"none",{"bytes":"NmRjNzc1NGQtMjk3OC00NzUxLThmOGItZThjYTIzODkxNzRk"},null,{"clock_offset_us":-18552},{"time":"2026-11-13T16:49:34.440842Z"}]],"sql_ref":"selectOrganizations_eb8c1c6","columns_ref":"organizationsFields_816a592"},
{"rows":[[44,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,118,"none",{"bytes":"NmRjNzc1NGQtMjk3OC00NzUxLThmOGItZThjYTIzODkxNzRk"},null,{"clock_offset_us":-18552},{"time":"2026-11-13T16:49:34.440842Z"}]],"sql_ref":"selectOrganizations_b4ed2e9","columns_ref":"organizationsFields_816a592"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[[4,900001,"organization",44,"org-original-uuid","write",400001,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql_ref":"selectRepositoryAuthorizations_6537a72","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["id","created_at","updated_at"],"rows":[[4,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql":"INSERT INTO \"repository_authorizations\" AS \"repository_authorization\" (\"id\", \"repository_id\", \"subject_type\", \"subject_id\", \"subject_uuid\", \"role\", \"create_user_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 900001, 'organization', 44, 'org-updated-uuid', 'read', 400002, DEFAULT, DEFAULT) ON CONFLICT (repository_id, subject_type, subject_id) DO UPDATE SET subject_uuid = EXCLUDED.subject_uuid, role = EXCLUDED.role, updated_at = CURRENT_TIMESTAMP RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"commit"},
{"rows":[[4,900001,"organization",44,"org-updated-uuid","read",400001,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql_ref":"selectRepositoryAuthorizations_d2fea96","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_a918c5e"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_b691613","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["id","created_at","updated_at"],"rows":[[6,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql":"INSERT INTO \"repository_authorizations\" AS \"repository_authorization\" (\"id\", \"repository_id\", \"subject_type\", \"subject_id\", \"subject_uuid\", \"role\", \"create_user_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 900001, 'user', 107, 'user-uuid', 'read', 400002, DEFAULT, DEFAULT) ON CONFLICT (repository_id, subject_type, subject_id) DO UPDATE SET subject_uuid = EXCLUDED.subject_uuid, role = EXCLUDED.role, updated_at = CURRENT_TIMESTAMP RETURNING \"id\", \"created_at\", \"updated_at\""},
{"columns":["id"],"rows":[[107]],"sql_ref":"selectUsers_d37d2ae"},
{"tx":"commit"},
{"columns":["count"],"rows":[[2]],"group":"list_count_33","sql_ref":"selectRepositoryAuthorizations_0fb5bad"},
{"rows":[[6,900001,"user",107,"user-uuid","read",400002,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"group":"list_count_33","sql_ref":"selectRepositoryAuthorizations_4828756","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["count"],"rows":[[2]],"group":"list_count_35","sql_ref":"selectRepositoryAuthorizations_0fb5bad"},
{"group":"list_count_35","sql_ref":"selectRepositoryAuthorizations_7333f58","columns_ref":"repositoryAuthorizationsFields_e94da0a","rows":[
  [6,900001,"user",107,"user-uuid","read",400002,{"clock_offset_us":-18552},{"clock_offset_us":-18552}],
  [4,900001,"organization",44,"org-updated-uuid","read",400001,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]
]},
{"sql_ref":"selectRepositoryAuthorizations_9b6408a","columns_ref":"repositoryAuthorizationsFields_e94da0a","rows":[
  [6,900001,"user",107,"user-uuid","read",400002,{"clock_offset_us":-18552},{"clock_offset_us":-18552}],
  [4,900001,"organization",44,"org-updated-uuid","read",400001,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]
]},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_a918c5e"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[[6,900001,"user",107,"user-uuid","read",400002,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql_ref":"selectRepositoryAuthorizations_b691613","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":1,"sql_ref":"updateRepositoryAuthorizations_2b321f6"},
{"columns":["id"],"rows":[[107]],"sql_ref":"selectUsers_d37d2ae"},
{"tx":"commit"},
{"rows":[[6,900001,"user",107,"user-uuid","write",400002,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql_ref":"selectRepositoryAuthorizations_8a03e91","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"rows":[[6,900001,"user",107,"user-uuid","write",400002,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'user' AND subject_id = 107) ORDER BY \"repository_id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_a918c5e"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[[6,900001,"user",107,"user-uuid","write",400002,{"clock_offset_us":-18552},{"clock_offset_us":-18552}]],"sql_ref":"selectRepositoryAuthorizations_b691613","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":1,"sql":"DELETE FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (\"repository_authorization\".\"id\" = 6)"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_a918c5e"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_b691613","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_8a03e91","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_a918c5e"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_b691613","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"rollback"},
{"affected":1,"sql":"DELETE FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id = 44)"},
{"affected":0,"sql":"DELETE FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id = 44)"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id = 44) ORDER BY \"repository_id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":0,"sql_ref":"deleteRepositoryAuthorizations_9d9d59b"},
{"affected":0,"sql_ref":"deleteRepositoryAuthorizations_9d9d59b"},
{"columns":["count"],"rows":[[0]],"group":"list_count_69","sql_ref":"selectRepositoryAuthorizations_0fb5bad"},
{"rows":[],"group":"list_count_69","sql_ref":"selectRepositoryAuthorizations_7333f58","columns_ref":"repositoryAuthorizationsFields_e94da0a"}
]`,
			"saas": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql_ref":"insertRepositories_35fe40a","columns_ref":"repositoriesFields_0a1aee6"},
{"tx":"begin"},
{"rows":[[67,null,"active",null,"none",null,false,null,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql_ref":"insertUsers_6913720","columns_ref":"usersFields_4dde1b0"},
{"columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[73,null,null,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'repo-auth-user', 67, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\""},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 73 WHERE (id = 67 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","verify_status","deleted_at","created_at","updated_at"],"rows":[[30,"none",null,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"bindings":[{"kind":"uuid4","value":"e66c3892-973d-40e6-9cd8-dbc425b1b0fa"}],"sql_ref":"insertOrganizations_e016cd3"},
{"columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[74,null,null,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql_ref":"insertNamespaces_9974c34"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'repo-auth-org', \"path\" = 'repo-auth-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 74, \"verify_status\" = 'none', \"uuid\" = '{{uuid4}}', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 30)","bindings":[{"kind":"uuid4","value":"e66c3892-973d-40e6-9cd8-dbc425b1b0fa"},{"kind":"timestamp","value":"2026-11-13 16:56:19.554343+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[30,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,74,"none",{"bytes":"ZTY2YzM4OTItOTczZC00MGU2LTljZDgtZGJjNDI1YjFiMGZh"},null,{"clock_offset_us":-17824},{"time":"2026-11-13T16:56:19.554343Z"}]],"sql_ref":"selectOrganizations_e646eab","columns_ref":"organizationsFields_816a592"},
{"rows":[[30,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,74,"none",{"bytes":"ZTY2YzM4OTItOTczZC00MGU2LTljZDgtZGJjNDI1YjFiMGZh"},null,{"clock_offset_us":-17824},{"time":"2026-11-13T16:56:19.554343Z"}]],"sql_ref":"selectOrganizations_9465daf","columns_ref":"organizationsFields_816a592"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_a1619eb","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["id","created_at","updated_at"],"rows":[[4,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql":"INSERT INTO \"repository_authorizations\" AS \"repository_authorization\" (\"id\", \"repository_id\", \"subject_type\", \"subject_id\", \"subject_uuid\", \"role\", \"create_user_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 900001, 'organization', 30, 'org-original-uuid', 'write', 400001, DEFAULT, DEFAULT) ON CONFLICT (repository_id, subject_type, subject_id) DO UPDATE SET subject_uuid = EXCLUDED.subject_uuid, role = EXCLUDED.role, updated_at = CURRENT_TIMESTAMP RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"commit"},
{"rows":[[4,900001,"organization",30,"org-original-uuid","write",400001,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql_ref":"selectRepositoryAuthorizations_05aaf41","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"rows":[[30,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,74,"none",{"bytes":"ZTY2YzM4OTItOTczZC00MGU2LTljZDgtZGJjNDI1YjFiMGZh"},null,{"clock_offset_us":-17824},{"time":"2026-11-13T16:56:19.554343Z"}]],"sql_ref":"selectOrganizations_e646eab","columns_ref":"organizationsFields_816a592"},
{"rows":[[30,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,74,"none",{"bytes":"ZTY2YzM4OTItOTczZC00MGU2LTljZDgtZGJjNDI1YjFiMGZh"},null,{"clock_offset_us":-17824},{"time":"2026-11-13T16:56:19.554343Z"}]],"sql_ref":"selectOrganizations_9465daf","columns_ref":"organizationsFields_816a592"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[[4,900001,"organization",30,"org-original-uuid","write",400001,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql_ref":"selectRepositoryAuthorizations_a1619eb","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["id","created_at","updated_at"],"rows":[[4,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql":"INSERT INTO \"repository_authorizations\" AS \"repository_authorization\" (\"id\", \"repository_id\", \"subject_type\", \"subject_id\", \"subject_uuid\", \"role\", \"create_user_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 900001, 'organization', 30, 'org-updated-uuid', 'read', 400002, DEFAULT, DEFAULT) ON CONFLICT (repository_id, subject_type, subject_id) DO UPDATE SET subject_uuid = EXCLUDED.subject_uuid, role = EXCLUDED.role, updated_at = CURRENT_TIMESTAMP RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"commit"},
{"rows":[[4,900001,"organization",30,"org-updated-uuid","read",400001,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql_ref":"selectRepositoryAuthorizations_05aaf41","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_837e3f2"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_5c66037","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["id","created_at","updated_at"],"rows":[[6,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql":"INSERT INTO \"repository_authorizations\" AS \"repository_authorization\" (\"id\", \"repository_id\", \"subject_type\", \"subject_id\", \"subject_uuid\", \"role\", \"create_user_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 900001, 'user', 67, 'user-uuid', 'read', 400002, DEFAULT, DEFAULT) ON CONFLICT (repository_id, subject_type, subject_id) DO UPDATE SET subject_uuid = EXCLUDED.subject_uuid, role = EXCLUDED.role, updated_at = CURRENT_TIMESTAMP RETURNING \"id\", \"created_at\", \"updated_at\""},
{"columns":["id"],"rows":[[67]],"sql_ref":"selectUsers_d92f151"},
{"tx":"commit"},
{"columns":["count"],"rows":[[2]],"group":"list_count_33","sql_ref":"selectRepositoryAuthorizations_0fb5bad"},
{"rows":[[6,900001,"user",67,"user-uuid","read",400002,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"group":"list_count_33","sql_ref":"selectRepositoryAuthorizations_4828756","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["count"],"rows":[[2]],"group":"list_count_35","sql_ref":"selectRepositoryAuthorizations_0fb5bad"},
{"group":"list_count_35","sql_ref":"selectRepositoryAuthorizations_7333f58","columns_ref":"repositoryAuthorizationsFields_e94da0a","rows":[
  [6,900001,"user",67,"user-uuid","read",400002,{"clock_offset_us":-17824},{"clock_offset_us":-17824}],
  [4,900001,"organization",30,"org-updated-uuid","read",400001,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]
]},
{"sql_ref":"selectRepositoryAuthorizations_9b6408a","columns_ref":"repositoryAuthorizationsFields_e94da0a","rows":[
  [6,900001,"user",67,"user-uuid","read",400002,{"clock_offset_us":-17824},{"clock_offset_us":-17824}],
  [4,900001,"organization",30,"org-updated-uuid","read",400001,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]
]},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_837e3f2"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[[6,900001,"user",67,"user-uuid","read",400002,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql_ref":"selectRepositoryAuthorizations_5c66037","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":1,"sql_ref":"updateRepositoryAuthorizations_2b321f6"},
{"columns":["id"],"rows":[[67]],"sql_ref":"selectUsers_d92f151"},
{"tx":"commit"},
{"rows":[[6,900001,"user",67,"user-uuid","write",400002,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql_ref":"selectRepositoryAuthorizations_1d9c7d1","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"rows":[[6,900001,"user",67,"user-uuid","write",400002,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'user' AND subject_id = 67) ORDER BY \"repository_id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_837e3f2"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[[6,900001,"user",67,"user-uuid","write",400002,{"clock_offset_us":-17824},{"clock_offset_us":-17824}]],"sql_ref":"selectRepositoryAuthorizations_5c66037","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":1,"sql":"DELETE FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (\"repository_authorization\".\"id\" = 6)"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_837e3f2"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_5c66037","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_1d9c7d1","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_837e3f2"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_5c66037","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"rollback"},
{"affected":1,"sql":"DELETE FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id = 30)"},
{"affected":0,"sql":"DELETE FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id = 30)"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id = 30) ORDER BY \"repository_id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":0,"sql_ref":"deleteRepositoryAuthorizations_9d9d59b"},
{"affected":0,"sql_ref":"deleteRepositoryAuthorizations_9d9d59b"},
{"columns":["count"],"rows":[[0]],"group":"list_count_69","sql_ref":"selectRepositoryAuthorizations_0fb5bad"},
{"rows":[],"group":"list_count_69","sql_ref":"selectRepositoryAuthorizations_7333f58","columns_ref":"repositoryAuthorizationsFields_e94da0a"}
]`,
			"default": `[
{"rows":[[null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql_ref":"insertRepositories_35fe40a","columns_ref":"repositoriesFields_0a1aee6"},
{"tx":"begin"},
{"rows":[[5,null,"active",null,"none",null,false,null,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql_ref":"insertUsers_6913720","columns_ref":"usersFields_4dde1b0"},
{"columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[11,null,null,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'repo-auth-user', 5, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\""},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 11 WHERE (id = 5 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","verify_status","deleted_at","created_at","updated_at"],"rows":[[9,"none",null,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"bindings":[{"kind":"uuid4","value":"ee7b918b-715e-4be4-9a67-d4fa2af3bd55"}],"sql_ref":"insertOrganizations_e016cd3"},
{"columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[12,null,null,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql_ref":"insertNamespaces_9974c34"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'repo-auth-org', \"path\" = 'repo-auth-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 12, \"verify_status\" = 'none', \"uuid\" = '{{uuid4}}', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 9)","bindings":[{"kind":"uuid4","value":"ee7b918b-715e-4be4-9a67-d4fa2af3bd55"},{"kind":"timestamp","value":"2026-11-13 16:54:04.139506+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[9,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,12,"none",{"bytes":"ZWU3YjkxOGItNzE1ZS00YmU0LTlhNjctZDRmYTJhZjNiZDU1"},null,{"clock_offset_us":-19063},{"time":"2026-11-13T16:54:04.139506Z"}]],"sql_ref":"selectOrganizations_87e70c9","columns_ref":"organizationsFields_816a592"},
{"rows":[[9,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,12,"none",{"bytes":"ZWU3YjkxOGItNzE1ZS00YmU0LTlhNjctZDRmYTJhZjNiZDU1"},null,{"clock_offset_us":-19063},{"time":"2026-11-13T16:54:04.139506Z"}]],"sql_ref":"selectOrganizations_47cf362","columns_ref":"organizationsFields_816a592"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_2960d83","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql":"INSERT INTO \"repository_authorizations\" AS \"repository_authorization\" (\"id\", \"repository_id\", \"subject_type\", \"subject_id\", \"subject_uuid\", \"role\", \"create_user_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 900001, 'organization', 9, 'org-original-uuid', 'write', 400001, DEFAULT, DEFAULT) ON CONFLICT (repository_id, subject_type, subject_id) DO UPDATE SET subject_uuid = EXCLUDED.subject_uuid, role = EXCLUDED.role, updated_at = CURRENT_TIMESTAMP RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"commit"},
{"rows":[[1,900001,"organization",9,"org-original-uuid","write",400001,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql_ref":"selectRepositoryAuthorizations_1f3dca4","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"rows":[[9,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,12,"none",{"bytes":"ZWU3YjkxOGItNzE1ZS00YmU0LTlhNjctZDRmYTJhZjNiZDU1"},null,{"clock_offset_us":-19063},{"time":"2026-11-13T16:54:04.139506Z"}]],"sql_ref":"selectOrganizations_87e70c9","columns_ref":"organizationsFields_816a592"},
{"rows":[[9,"repo-auth-org","repo-auth-org","","",0,"","",false,"",true,false,12,"none",{"bytes":"ZWU3YjkxOGItNzE1ZS00YmU0LTlhNjctZDRmYTJhZjNiZDU1"},null,{"clock_offset_us":-19063},{"time":"2026-11-13T16:54:04.139506Z"}]],"sql_ref":"selectOrganizations_47cf362","columns_ref":"organizationsFields_816a592"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[[1,900001,"organization",9,"org-original-uuid","write",400001,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql_ref":"selectRepositoryAuthorizations_2960d83","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql":"INSERT INTO \"repository_authorizations\" AS \"repository_authorization\" (\"id\", \"repository_id\", \"subject_type\", \"subject_id\", \"subject_uuid\", \"role\", \"create_user_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 900001, 'organization', 9, 'org-updated-uuid', 'read', 400002, DEFAULT, DEFAULT) ON CONFLICT (repository_id, subject_type, subject_id) DO UPDATE SET subject_uuid = EXCLUDED.subject_uuid, role = EXCLUDED.role, updated_at = CURRENT_TIMESTAMP RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"commit"},
{"rows":[[1,900001,"organization",9,"org-updated-uuid","read",400001,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql_ref":"selectRepositoryAuthorizations_1f3dca4","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_b6c500f"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_73bd1d4","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["id","created_at","updated_at"],"rows":[[3,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql":"INSERT INTO \"repository_authorizations\" AS \"repository_authorization\" (\"id\", \"repository_id\", \"subject_type\", \"subject_id\", \"subject_uuid\", \"role\", \"create_user_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 900001, 'user', 5, 'user-uuid', 'read', 400002, DEFAULT, DEFAULT) ON CONFLICT (repository_id, subject_type, subject_id) DO UPDATE SET subject_uuid = EXCLUDED.subject_uuid, role = EXCLUDED.role, updated_at = CURRENT_TIMESTAMP RETURNING \"id\", \"created_at\", \"updated_at\""},
{"columns":["id"],"rows":[[5]],"sql_ref":"selectUsers_ea60616"},
{"tx":"commit"},
{"columns":["count"],"rows":[[2]],"group":"list_count_33","sql_ref":"selectRepositoryAuthorizations_0fb5bad"},
{"rows":[[3,900001,"user",5,"user-uuid","read",400002,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"group":"list_count_33","sql_ref":"selectRepositoryAuthorizations_4828756","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"columns":["count"],"rows":[[2]],"group":"list_count_35","sql_ref":"selectRepositoryAuthorizations_0fb5bad"},
{"group":"list_count_35","sql_ref":"selectRepositoryAuthorizations_7333f58","columns_ref":"repositoryAuthorizationsFields_e94da0a","rows":[
  [3,900001,"user",5,"user-uuid","read",400002,{"clock_offset_us":-19063},{"clock_offset_us":-19063}],
  [1,900001,"organization",9,"org-updated-uuid","read",400001,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]
]},
{"sql_ref":"selectRepositoryAuthorizations_9b6408a","columns_ref":"repositoryAuthorizationsFields_e94da0a","rows":[
  [3,900001,"user",5,"user-uuid","read",400002,{"clock_offset_us":-19063},{"clock_offset_us":-19063}],
  [1,900001,"organization",9,"org-updated-uuid","read",400001,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]
]},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_b6c500f"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[[3,900001,"user",5,"user-uuid","read",400002,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql_ref":"selectRepositoryAuthorizations_73bd1d4","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":1,"sql":"UPDATE \"repository_authorizations\" AS \"repository_authorization\" SET role = 'write', updated_at = CURRENT_TIMESTAMP WHERE (\"repository_authorization\".\"id\" = 3)"},
{"columns":["id"],"rows":[[5]],"sql_ref":"selectUsers_ea60616"},
{"tx":"commit"},
{"rows":[[3,900001,"user",5,"user-uuid","write",400002,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql_ref":"selectRepositoryAuthorizations_611ba5e","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"rows":[[3,900001,"user",5,"user-uuid","write",400002,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'user' AND subject_id = 5) ORDER BY \"repository_id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_b6c500f"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[[3,900001,"user",5,"user-uuid","write",400002,{"clock_offset_us":-19063},{"clock_offset_us":-19063}]],"sql_ref":"selectRepositoryAuthorizations_73bd1d4","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":1,"sql":"DELETE FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (\"repository_authorization\".\"id\" = 3)"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_b6c500f"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_73bd1d4","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_611ba5e","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_b6c500f"},
{"columns":["id"],"rows":[[900001]],"sql_ref":"selectRepositories_bc8bb63"},
{"rows":[],"sql_ref":"selectRepositoryAuthorizations_73bd1d4","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"rollback"},
{"affected":1,"sql":"DELETE FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id = 9)"},
{"affected":0,"sql":"DELETE FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id = 9)"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id = 9) ORDER BY \"repository_id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":0,"sql_ref":"deleteRepositoryAuthorizations_9d9d59b"},
{"affected":0,"sql_ref":"deleteRepositoryAuthorizations_9d9d59b"},
{"columns":["count"],"rows":[[0]],"group":"list_count_69","sql_ref":"selectRepositoryAuthorizations_0fb5bad"},
{"rows":[],"group":"list_count_69","sql_ref":"selectRepositoryAuthorizations_7333f58","columns_ref":"repositoryAuthorizationsFields_e94da0a"}
]`,
		},
		"TestRepositoryAuthorizationStore_InvalidSubjectSkipsSQL": {
			"default": `[
]`,
		},
	},
})
