package database_test

import (
	"context"
	"github.com/DATA-DOG/go-sqlmock"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestNamespaceStore_All(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesNamespace)
	ctx := context.TODO()

	store := database.NewNamespaceStoreWithDB(db)

	_, err := db.Core.NewInsert().Model(&database.Namespace{
		Path: "foo/bar",
		UUID: "test-uuid-123",
	}).Exec(ctx)
	require.Nil(t, err)

	exist, err := store.Exists(ctx, "foo/bar")
	require.Nil(t, err)
	require.True(t, exist)
	exist, err = store.Exists(ctx, "foo/bar2")
	require.Nil(t, err)
	require.False(t, exist)

	ns, err := store.FindByPath(ctx, "FOO/BAR")
	require.Nil(t, err)
	require.Equal(t, "foo/bar", ns.Path)
	_, err = store.FindByPath(ctx, "foo/bar2")
	require.NotNil(t, err)

	exist, err = store.ExistsByUUID(ctx, "test-uuid-123")
	require.Nil(t, err)
	require.True(t, exist)
	exist, err = store.ExistsByUUID(ctx, "non-existent-uuid")
	require.Nil(t, err)
	require.False(t, exist)

	nsByUUID, err := store.FindByUUID(ctx, "test-uuid-123")
	require.Nil(t, err)
	require.Equal(t, "foo/bar", nsByUUID.Path)
	require.Equal(t, "test-uuid-123", nsByUUID.UUID)
	_, err = store.FindByUUID(ctx, "non-existent-uuid")
	require.NotNil(t, err)
}

func TestNamespaceStore_FindByUUIDsLoadsUser(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesNamespace)

	ctx := context.TODO()

	userStore := database.NewUserStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	namespaceStore := database.NewNamespaceStoreWithDB(db)
	namespaceUUID := "33333333-3333-4333-8333-333333333333"
	err := userStore.Create(ctx, &database.User{
		GitID:    10001,
		NickName: "Batch User",
		Username: "batch-user",
		Password: "password",
		UUID:     "44444444-4444-4444-8444-444444444444",
	}, &database.Namespace{Path: "batch-user", UUID: namespaceUUID})
	require.NoError(t, err)

	namespaces, err := namespaceStore.FindByUUIDs(ctx, []string{namespaceUUID})
	require.NoError(t, err)
	require.Len(t, namespaces, 1)
	require.Equal(t, namespaceUUID, namespaces[0].UUID)
	require.Equal(t, "batch-user", namespaces[0].User.Username)
}

func TestNamespaceStoreFindByPathCaseConflicts(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesNamespace)
	ctx := context.TODO()

	store := database.NewNamespaceStoreWithDB(db)
	namespaces := []database.Namespace{
		{Path: "AIWizards", UUID: "namespace-upper"},
		{Path: "aiwizards", UUID: "namespace-lower"},
	}
	_, err := db.Core.NewInsert().Model(&namespaces).Exec(ctx)
	require.NoError(t, err)

	ns, err := store.FindByPath(ctx, "aiwizards")
	require.NoError(t, err)
	require.Equal(t, "aiwizards", ns.Path)

	ns, err = store.FindByPath(ctx, "AiWizards")
	require.NoError(t, err)
	require.Equal(t, "AIWizards", ns.Path)
}

// TestNamespaceStore_FindByPathWithDeleted verifies soft-deleted namespaces remain available for tuple cleanup.
func TestNamespaceStore_FindByPathWithDeleted(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesNamespace)
	ctx := context.TODO()
	store := database.NewNamespaceStoreWithDB(db)
	namespace := database.Namespace{
		Path: "deleted-user", UUID: "deleted-user-namespace-uuid", NamespaceType: database.UserNamespace,
	}

	_, err := db.Core.NewInsert().Model(&namespace).Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewDelete().Model(&namespace).WherePK().Exec(ctx)
	require.NoError(t, err)

	_, err = store.FindByPath(ctx, namespace.Path)
	require.Error(t, err)
	got, err := store.FindByPathWithDeleted(ctx, namespace.Path)
	require.NoError(t, err)
	require.Equal(t, namespace.UUID, got.UUID)
	require.Equal(t, namespace.Path, got.Path)
}

// sqlFixturesNamespace shares exact SQL and columns and decodes only the selected test.
var sqlFixturesNamespace = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Columns: map[string][]string{
		"namespacesFields_5ba20a5": {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestNamespaceStoreFindByPathCaseConflicts": {
			"default": `[
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'AIWizards', 0, '', FALSE, DEFAULT, 'namespace-upper', DEFAULT, DEFAULT), (DEFAULT, 'aiwizards', 0, '', FALSE, DEFAULT, 'namespace-lower', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[
  [3,null,{"time":"2026-11-04T17:18:45.454588Z"},{"time":"2026-11-04T17:18:45.454588Z"}],
  [4,null,{"time":"2026-11-04T17:18:45.454588Z"},{"time":"2026-11-04T17:18:45.454588Z"}]
]},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('aiwizards')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'aiwizards') DESC, namespace.id ASC LIMIT 1","rows":[[4,"aiwizards",0,"",false,null,"namespace-lower",{"time":"2026-11-04T17:18:45.454588Z"},{"time":"2026-11-04T17:18:45.454588Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"namespacesFields_5ba20a5"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('AiWizards')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'AiWizards') DESC, namespace.id ASC LIMIT 1","rows":[[3,"AIWizards",0,"",false,null,"namespace-upper",{"time":"2026-11-04T17:18:45.454588Z"},{"time":"2026-11-04T17:18:45.454588Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"namespacesFields_5ba20a5"}
]`,
		},
		"TestNamespaceStore_All": {
			"default": `[
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'foo/bar', 0, '', FALSE, DEFAULT, 'test-uuid-123', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[2,null,{"time":"2026-11-04T17:18:45.427127Z"},{"time":"2026-11-04T17:18:45.427127Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('foo/bar')) AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('foo/bar2')) AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('FOO/BAR')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'FOO/BAR') DESC, namespace.id ASC LIMIT 1","rows":[[2,"foo/bar",0,"",false,null,"test-uuid-123",{"time":"2026-11-04T17:18:45.427127Z"},{"time":"2026-11-04T17:18:45.427127Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"namespacesFields_5ba20a5"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('foo/bar2')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'foo/bar2') DESC, namespace.id ASC LIMIT 1","columns_ref":"namespacesFields_5ba20a5"},
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid ='test-uuid-123') AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (uuid ='non-existent-uuid') AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (namespace.uuid ='test-uuid-123') AND \"namespace\".\"deleted_at\" IS NULL","rows":[[2,"foo/bar",0,"",false,null,"test-uuid-123",{"time":"2026-11-04T17:18:45.427127Z"},{"time":"2026-11-04T17:18:45.427127Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"namespacesFields_5ba20a5"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (namespace.uuid ='non-existent-uuid') AND \"namespace\".\"deleted_at\" IS NULL","columns_ref":"namespacesFields_5ba20a5"}
]`,
		},
		"TestNamespaceStore_FindByPathWithDeleted": {
			"default": `[
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'deleted-user', 0, 'user', FALSE, DEFAULT, 'deleted-user-namespace-uuid', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[5,null,{"time":"2026-11-04T17:18:45.485613Z"},{"time":"2026-11-04T17:18:45.485613Z"}]]},
{"sql":"UPDATE \"namespaces\" AS \"namespace\" SET \"deleted_at\" = '{{timestamp}}' WHERE \"namespace\".\"deleted_at\" IS NULL AND (\"namespace\".\"id\" = 5)","affected":1},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('deleted-user')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'deleted-user') DESC, namespace.id ASC LIMIT 1","columns_ref":"namespacesFields_5ba20a5"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('deleted-user'))","columns":["id","path","user_id","namespace_type","mirrored","deleted_at","uuid","created_at","updated_at"],"rows":[[5,"deleted-user",0,"user",false,{"time":"2026-11-04T17:18:45.487245Z"},"deleted-user-namespace-uuid",{"time":"2026-11-04T17:18:45.485613Z"},{"time":"2026-11-04T17:18:45.485613Z"}]]}
]`,
		},
		"TestNamespaceStore_FindByUUIDsLoadsUser": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 10001, 'Batch User', 'batch-user', DEFAULT, 'password', DEFAULT, '44444444-4444-4444-8444-444444444444', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns":["id","email","account_status","status_id","verify_status","deleted_at","login_frozen","retain_data","created_at","updated_at"],"rows":[[55,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:22.71809Z"},{"time":"2026-11-05T13:58:22.71809Z"}]]},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'batch-user', 55, 'user', FALSE, DEFAULT, '33333333-3333-4333-8333-333333333333', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[56,null,{"time":"2026-11-05T13:58:22.71809Z"},{"time":"2026-11-05T13:58:22.71809Z"}]]},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 56 WHERE (id = 55 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (namespace.uuid IN ('33333333-3333-4333-8333-333333333333')) AND \"namespace\".\"deleted_at\" IS NULL","rows":[[56,"batch-user",55,"user",false,null,"33333333-3333-4333-8333-333333333333",{"time":"2026-11-05T13:58:22.71809Z"},{"time":"2026-11-05T13:58:22.71809Z"},55,10001,"Batch User","batch-user",null,"password",56,"44444444-4444-4444-8444-444444444444","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:22.71809Z"},{"time":"2026-11-05T13:58:22.71809Z"}]],"columns_ref":"namespacesFields_5ba20a5"}
]`,
		},
	},
})

// namespaceAssociationMock isolates association tests from PostgreSQL and freezes update timestamps.
type namespaceAssociationMock struct {
	db   *database.DB
	mock sqlmock.Sqlmock
}

// runNamespaceAssociationTest owns the mock connection and virtual clock for one scenario.
func runNamespaceAssociationTest(t *testing.T, check func(*testing.T, namespaceAssociationMock)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC)))
		core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
		core.RegisterModel((*database.RepositoryTag)(nil), (*database.CollectionRepository)(nil))
		check(t, namespaceAssociationMock{db: &database.DB{Operator: database.Operator{Core: core}, BunDB: core}, mock: mock})
	})
}
