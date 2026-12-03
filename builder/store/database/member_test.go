package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestMemberStore_CRUD verifies membership changes and the returned user fields.
func TestMemberStore_CRUD(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesMember)
	seedTupleOrganization(t, db, 123, fixtureOptions)

	ctx := context.TODO()

	userStore := database.NewUserStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	user := &database.User{
		ID:       456,
		Username: "testuser",
		UUID:     fixtureUUID().String(),
		Password: "password",
	}
	err := userStore.Create(ctx, user, &database.Namespace{Path: "testuser"})
	require.Nil(t, err)

	store := database.NewMemberStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	err = store.Add(ctx, 123, 456, string(types.UserRead))
	require.Nil(t, err)
	mem := &database.Member{}
	err = db.Core.NewSelect().Model(mem).Where("user_id=?", 456).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, string(types.UserRead), mem.Role)

	mem, err = store.Find(ctx, 123, 456)
	require.Nil(t, err)
	require.Equal(t, string(types.UserRead), mem.Role)

	ms, err := store.UserMembers(ctx, 456)
	require.Nil(t, err)
	require.Equal(t, 1, len(ms))
	require.Equal(t, string(types.UserRead), ms[0].Role)

	ms, count, err := store.OrganizationMembers(ctx, 123, "", 10, 1)
	require.Nil(t, err)
	require.Equal(t, 1, len(ms))
	require.Equal(t, 1, count)
	require.Equal(t, string(types.UserRead), ms[0].Role)
	// Member queries load the user but do not preload its personal namespace.
	expectedUser := *user
	expectedUser.Namespace = nil
	require.Equal(t, &expectedUser, ms[0].User)

	err = store.Update(ctx, 123, 456, string(types.UserWrite))
	require.Nil(t, err)

	err = store.Delete(ctx, 123, 456)
	require.Nil(t, err)
	_, err = store.Find(ctx, 123, 456)
	require.NotNil(t, err)

}

func TestMemberStore_OrgMembersWithNilUser(t *testing.T) {
	db := newFixtureStoreDB(t, sqlFixturesMember)

	ctx := context.TODO()
	store := database.NewMemberStoreWithDB(db)

	// Simulate an orphaned historical row; normal writes require valid identities.
	_, err := db.Core.NewInsert().Model(&database.Member{OrganizationID: 123, UserID: 456, Role: string(types.UserRead)}).Exec(ctx)
	require.Nil(t, err)
	mem := &database.Member{}
	err = db.Core.NewSelect().Model(mem).Where("user_id=?", 456).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, string(types.UserRead), mem.Role)

	ms, err := store.UserMembers(ctx, 456)
	require.Nil(t, err)
	require.Equal(t, 1, len(ms))
	require.Equal(t, string(types.UserRead), ms[0].Role)

	ms, count, err := store.OrganizationMembers(ctx, 123, "", 10, 1)
	require.Nil(t, err)
	require.Equal(t, 0, len(ms))
	require.Equal(t, 0, count)
}

func TestMemberStore_UserUUIDsByOrganizationID(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesMember)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	userStore := database.NewUserStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	memberStore := database.NewMemberStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	orgID := int64(9999)
	seedTupleOrganization(t, db, orgID, fixtureOptions)
	role := string(types.UserRead)

	testUsers := []struct {
		GitID    int64
		Username string
	}{
		{GitID: 2001, Username: "u-001"},
		{GitID: 2002, Username: "u-002"},
		{GitID: 2003, Username: "u-003"},
	}

	var expectedUUIDs []string

	for _, u := range testUsers {
		userUUID := fixtureUUID().String()

		err := userStore.Create(ctx, &database.User{
			GitID:    u.GitID,
			Username: u.Username,
			UUID:     userUUID,
			Password: "secret",
		}, &database.Namespace{Path: u.Username})
		require.NoError(t, err)

		createdUser, err := userStore.FindByUsername(ctx, u.Username)
		require.NoError(t, err)

		err = memberStore.Add(ctx, orgID, createdUser.ID, role)
		require.NoError(t, err)

		expectedUUIDs = append(expectedUUIDs, userUUID)
	}

	resultUUIDs, err := memberStore.UserUUIDsByOrganizationID(ctx, orgID)
	require.NoError(t, err)
	require.ElementsMatch(t, expectedUUIDs, resultUUIDs)

	emptyUUIDs, err := memberStore.UserUUIDsByOrganizationID(ctx, 8888)
	require.NoError(t, err)
	require.Empty(t, emptyUUIDs)
}

func TestMemberStore_Update(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesMember)
	seedTupleOrganization(t, db, 123, fixtureOptions)
	_, createErr := db.Core.NewInsert().Model(&database.User{ID: 456, Username: "member-update", UUID: fixtureUUID().String()}).Exec(context.Background())
	require.NoError(t, createErr)

	ctx := context.TODO()

	store := database.NewMemberStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	err := store.Add(ctx, 123, 456, string(types.UserRead))
	require.Nil(t, err)

	err = store.Update(ctx, 123, 456, string(types.UserWrite))
	require.Nil(t, err)

	err = store.Update(ctx, 123, 1, string(types.UserAdmin))
	require.NotNil(t, err)

	mem, err := store.Find(ctx, 123, 456)
	require.Nil(t, err)
	require.Equal(t, string(types.UserWrite), mem.Role)
}

// sqlFixturesMember shares exact SQL and columns and decodes only the selected test.
var sqlFixturesMember = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertMembers_979abcf":       `INSERT INTO "members" ("id", "organization_id", "user_id", "role", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 123, 456, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "deleted_at", "created_at", "updated_at"`,
		"selectMembers_5510464":       `SELECT "member"."id", "member"."organization_id", "member"."user_id", "member"."role", "member"."deleted_at", "member"."created_at", "member"."updated_at" FROM "members" AS "member" WHERE (user_id=456) AND "member"."deleted_at" IS NULL`,
		"selectMembers_225a3bf":       `SELECT count(*) FROM "members" AS "member" LEFT JOIN "users" AS "user" ON ("user"."id" = "member"."user_id") AND "user"."deleted_at" IS NULL JOIN users AS u ON u.id = member.user_id WHERE (organization_id=123) AND "member"."deleted_at" IS NULL`,
		"selectMembers_c5b682e":       `SELECT "member"."id", "member"."organization_id", "member"."user_id", "member"."role", "member"."deleted_at", "member"."created_at", "member"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "members" AS "member" LEFT JOIN "users" AS "user" ON ("user"."id" = "member"."user_id") AND "user"."deleted_at" IS NULL JOIN users AS u ON u.id = member.user_id WHERE (organization_id=123) AND "member"."deleted_at" IS NULL ORDER BY "member"."id" ASC LIMIT 10`,
		"selectStatement_8ba019d":     `SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:456', 0))`,
		"selectOrganizations_b8c1bfc": `SELECT "organization"."id" FROM "organizations" AS "organization" WHERE (id = 123) AND "organization"."deleted_at" IS NULL FOR UPDATE`,
		"selectOrganizations_5b61637": `SELECT "organization"."uuid" FROM "organizations" AS "organization" WHERE (id = 123) AND "organization"."deleted_at" IS NULL`,
		"selectUsers_35250e5":         `SELECT "user"."uuid" FROM "users" AS "user" WHERE (id = 456) AND "user"."deleted_at" IS NULL`,
		"selectMembers_02c7111":       `SELECT "member"."id", "member"."organization_id", "member"."user_id", "member"."role", "member"."deleted_at", "member"."created_at", "member"."updated_at" FROM "members" AS "member" WHERE (organization_id = 123 AND user_id = 456) AND "member"."deleted_at" IS NULL`,
		"selectMembers_3990081":       `SELECT EXISTS (SELECT "member"."id", "member"."organization_id", "member"."user_id", "member"."role", "member"."deleted_at", "member"."created_at", "member"."updated_at" FROM "members" AS "member" JOIN users AS target_user ON target_user.id = member.user_id AND target_user.deleted_at IS NULL AND NOT target_user.login_frozen JOIN organizations AS organization ON organization.id = member.organization_id AND organization.deleted_at IS NULL WHERE (member.deleted_at IS NULL) AND (member.role IN ('admin', 'owner')) AND (NOT EXISTS ( SELECT 1 FROM members AS other_member JOIN users AS other_user ON other_user.id = other_member.user_id AND other_user.deleted_at IS NULL AND NOT other_user.login_frozen WHERE other_member.organization_id = member.organization_id AND other_member.user_id <> member.user_id AND other_member.deleted_at IS NULL AND other_member.role IN ('admin', 'owner') )) AND (member.organization_id = 123 AND member.user_id = 456) AND "member"."deleted_at" IS NULL)`,
		"updateMembers_e94e902":       `UPDATE "members" AS "member" SET role='write' WHERE (organization_id=123 and user_id=456) AND "member"."deleted_at" IS NULL`,
		"selectOrganizations_7e93068": `SELECT "organization"."id" FROM "organizations" AS "organization" WHERE (id = 9999) AND "organization"."deleted_at" IS NULL FOR UPDATE`,
		"selectOrganizations_50489e4": `SELECT "organization"."uuid" FROM "organizations" AS "organization" WHERE (id = 9999) AND "organization"."deleted_at" IS NULL`,
	},
	Columns: map[string][]string{
		"membersFields_3dd14b0":                 {"id", "organization_id", "user_id", "role", "deleted_at", "created_at", "updated_at"},
		"membersFields_9db636a":                 {"id", "organization_id", "user_id", "role", "deleted_at", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"usersFields_b9b196b":                   {"email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"usersFields_4dde1b0":                   {"id", "email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"usersFields_c304ed0":                   {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"namespacesFields_8857af1":              {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at"},
		"usersFields_c304ed0_personalNamespace": {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at", "namespace__id", "namespace__path", "namespace__user_id", "namespace__namespace_type", "namespace__mirrored", "namespace__deleted_at", "namespace__uuid", "namespace__created_at", "namespace__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestMemberStore_OrgMembersWithNilUser": {
			"default": `[
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-04T17:18:44.381829Z"},{"time":"2026-11-04T17:18:44.381829Z"}]],"sql_ref":"insertMembers_979abcf"},
{"rows":[[1,123,456,"read",null,{"time":"2026-11-04T17:18:44.381829Z"},{"time":"2026-11-04T17:18:44.381829Z"}]],"sql_ref":"selectMembers_5510464","columns_ref":"membersFields_3dd14b0"},
{"rows":[[1,123,456,"read",null,{"time":"2026-11-04T17:18:44.381829Z"},{"time":"2026-11-04T17:18:44.381829Z"}]],"sql_ref":"selectMembers_5510464","columns_ref":"membersFields_3dd14b0"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectMembers_225a3bf"},
{"sql_ref":"selectMembers_c5b682e","columns_ref":"membersFields_9db636a"}
]`,
		},
		"TestMemberStore_CRUD": {
			"default": `[
{"columns":["verify_status","deleted_at","created_at","updated_at"],"rows":[["none",null,{"clock_offset_us":-15061},{"clock_offset_us":-15061}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (123, '', 'fb1a5559-a7cb-5def-b7bd-8324d1e764ac', '', '', 0, '', '', FALSE, '', FALSE, FALSE, 0, DEFAULT, '6af7da9c-94fb-5d53-99fb-843d17558e36', DEFAULT, DEFAULT, DEFAULT) RETURNING \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"tx":"begin"},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-15061},{"clock_offset_us":-15061}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (456, 0, '', 'testuser', DEFAULT, 'password', DEFAULT, '91780232-509b-52b2-ac62-c209efc7ca0d', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_b9b196b"},
{"columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[69,null,null,{"clock_offset_us":-15061},{"clock_offset_us":-15061}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'testuser', 456, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\""},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 69 WHERE (id = 456 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_8ba019d"},
{"columns":["id"],"rows":[[123]],"sql_ref":"selectOrganizations_b8c1bfc"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[24,null,{"clock_offset_us":-15061},{"clock_offset_us":-15061}]],"sql_ref":"insertMembers_979abcf"},
{"columns":["uuid"],"rows":[[{"bytes":"NmFmN2RhOWMtOTRmYi01ZDUzLTk5ZmItODQzZDE3NTU4ZTM2"}]],"sql_ref":"selectOrganizations_5b61637"},
{"columns":["uuid"],"rows":[["91780232-509b-52b2-ac62-c209efc7ca0d"]],"sql_ref":"selectUsers_35250e5"},
{"tx":"commit"},
{"rows":[[24,123,456,"read",null,{"clock_offset_us":-15061},{"clock_offset_us":-15061}]],"sql_ref":"selectMembers_5510464","columns_ref":"membersFields_3dd14b0"},
{"rows":[[24,123,456,"read",null,{"clock_offset_us":-15061},{"clock_offset_us":-15061}]],"sql_ref":"selectMembers_02c7111","columns_ref":"membersFields_3dd14b0"},
{"rows":[[24,123,456,"read",null,{"clock_offset_us":-15061},{"clock_offset_us":-15061}]],"sql_ref":"selectMembers_5510464","columns_ref":"membersFields_3dd14b0"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectMembers_225a3bf"},
{"rows":[[24,123,456,"read",null,{"clock_offset_us":-15061},{"clock_offset_us":-15061},456,0,"","testuser",null,"password",69,"91780232-509b-52b2-ac62-c209efc7ca0d","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-15061},{"clock_offset_us":-15061}]],"sql_ref":"selectMembers_c5b682e","columns_ref":"membersFields_9db636a"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_8ba019d"},
{"columns":["id"],"rows":[[123]],"sql_ref":"selectOrganizations_b8c1bfc"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectMembers_3990081"},
{"affected":1,"sql_ref":"updateMembers_e94e902"},
{"columns":["uuid"],"rows":[[{"bytes":"NmFmN2RhOWMtOTRmYi01ZDUzLTk5ZmItODQzZDE3NTU4ZTM2"}]],"sql_ref":"selectOrganizations_5b61637"},
{"columns":["uuid"],"rows":[["91780232-509b-52b2-ac62-c209efc7ca0d"]],"sql_ref":"selectUsers_35250e5"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_8ba019d"},
{"columns":["id"],"rows":[[123]],"sql_ref":"selectOrganizations_b8c1bfc"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectMembers_3990081"},
{"affected":1,"sql":"DELETE FROM \"members\" AS \"member\" WHERE (organization_id=123 and user_id=456)"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (bound_user_uuid IN (SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 456))) AND (ns_uuid IN (SELECT n.uuid FROM organizations AS o JOIN namespaces AS n ON n.id = o.namespace_id AND n.namespace_type = 'organization' WHERE (o.id = 123))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"columns":["uuid"],"rows":[[{"bytes":"NmFmN2RhOWMtOTRmYi01ZDUzLTk5ZmItODQzZDE3NTU4ZTM2"}]],"sql_ref":"selectOrganizations_5b61637"},
{"columns":["uuid"],"rows":[["91780232-509b-52b2-ac62-c209efc7ca0d"]],"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 456)"},
{"tx":"commit"},
{"rows":[],"sql_ref":"selectMembers_02c7111","columns_ref":"membersFields_3dd14b0"}
]`,
		},
		"TestMemberStore_Update": {
			"default": `[
{"columns":["verify_status","deleted_at","created_at","updated_at"],"rows":[["none",null,{"clock_offset_us":-15722},{"clock_offset_us":-15722}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (123, '', '674d35d6-3cfe-5a14-b0a4-1081ac8b1af2', '', '', 0, '', '', FALSE, '', FALSE, FALSE, 0, DEFAULT, '66c10210-c6ed-52f9-8957-4ecce17e8f6b', DEFAULT, DEFAULT, DEFAULT) RETURNING \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"rows":[[null,"active",null,"none",null,false,null,{"clock_offset_us":-15722},{"clock_offset_us":-15722}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (456, 0, '', 'member-update', DEFAULT, '', DEFAULT, '0597068a-baa8-55b2-bf64-e437c14a9713', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_b9b196b"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_8ba019d"},
{"columns":["id"],"rows":[[123]],"sql_ref":"selectOrganizations_b8c1bfc"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[25,null,{"clock_offset_us":-15722},{"clock_offset_us":-15722}]],"sql_ref":"insertMembers_979abcf"},
{"columns":["uuid"],"rows":[[{"bytes":"NjZjMTAyMTAtYzZlZC01MmY5LTg5NTctNGVjY2UxN2U4ZjZi"}]],"sql_ref":"selectOrganizations_5b61637"},
{"columns":["uuid"],"rows":[["0597068a-baa8-55b2-bf64-e437c14a9713"]],"sql_ref":"selectUsers_35250e5"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_8ba019d"},
{"columns":["id"],"rows":[[123]],"sql_ref":"selectOrganizations_b8c1bfc"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectMembers_3990081"},
{"affected":1,"sql_ref":"updateMembers_e94e902"},
{"columns":["uuid"],"rows":[[{"bytes":"NjZjMTAyMTAtYzZlZC01MmY5LTg5NTctNGVjY2UxN2U4ZjZi"}]],"sql_ref":"selectOrganizations_5b61637"},
{"columns":["uuid"],"rows":[["0597068a-baa8-55b2-bf64-e437c14a9713"]],"sql_ref":"selectUsers_35250e5"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:1', 0))"},
{"columns":["id"],"rows":[[123]],"sql_ref":"selectOrganizations_b8c1bfc"},
{"affected":0,"sql":"UPDATE \"members\" AS \"member\" SET role='admin' WHERE (organization_id=123 and user_id=1) AND \"member\".\"deleted_at\" IS NULL"},
{"tx":"rollback"},
{"rows":[[25,123,456,"write",null,{"clock_offset_us":-15722},{"clock_offset_us":-15722}]],"sql_ref":"selectMembers_02c7111","columns_ref":"membersFields_3dd14b0"}
]`,
		},
		"TestMemberStore_UserUUIDsByOrganizationID": {
			"default": `[
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (9999, '', '5bba1f39-9581-5427-bc5c-273561ab6c2f', '', '', 0, '', '', FALSE, '', FALSE, FALSE, 0, DEFAULT, '731e0200-f979-5f31-8bec-f88b6bdbb769', DEFAULT, DEFAULT, DEFAULT) RETURNING \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["verify_status","deleted_at","created_at","updated_at"],"rows":[["none",null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]]},
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2001, '', 'u-001', DEFAULT, 'secret', DEFAULT, '5a7b4a04-1a2c-5ff8-99fd-44a2c9a47bce', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[24,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'u-001', 24, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[25,null,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]]},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 25 WHERE (id = 24 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"users\" AS \"user\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"user\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (username = 'u-001') AND \"user\".\"deleted_at\" IS NULL","rows":[[24,2001,"","u-001",null,"secret",25,"5a7b4a04-1a2c-5ff8-99fd-44a2c9a47bce","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"},25,"u-001",24,"user",false,null,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]],"columns_ref":"usersFields_c304ed0_personalNamespace"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (24)) AND \"namespace\".\"deleted_at\" IS NULL","rows":[[25,"u-001",24,"user",false,null,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (24)) AND \"ur\".\"deleted_at\" IS NULL","columns":["id","user_id","role_code","operator_user_id","created_at","deleted_at"]},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:24', 0))","affected":1},
{"columns":["id"],"rows":[[9999]],"sql_ref":"selectOrganizations_7e93068"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 9999, 24, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[2,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]]},
{"columns":["uuid"],"rows":[[{"text":"731e0200-f979-5f31-8bec-f88b6bdbb769"}]],"sql_ref":"selectOrganizations_50489e4"},
{"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 24) AND \"user\".\"deleted_at\" IS NULL","columns":["uuid"],"rows":[["5a7b4a04-1a2c-5ff8-99fd-44a2c9a47bce"]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2002, '', 'u-002', DEFAULT, 'secret', DEFAULT, '4c3d18a3-64a8-5707-954c-0b558738f61c', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[25,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'u-002', 25, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[26,null,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]]},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 26 WHERE (id = 25 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"users\" AS \"user\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"user\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (username = 'u-002') AND \"user\".\"deleted_at\" IS NULL","rows":[[25,2002,"","u-002",null,"secret",26,"4c3d18a3-64a8-5707-954c-0b558738f61c","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"},26,"u-002",25,"user",false,null,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]],"columns_ref":"usersFields_c304ed0_personalNamespace"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (25)) AND \"namespace\".\"deleted_at\" IS NULL","rows":[[26,"u-002",25,"user",false,null,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (25)) AND \"ur\".\"deleted_at\" IS NULL","columns":["id","user_id","role_code","operator_user_id","created_at","deleted_at"]},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:25', 0))","affected":1},
{"columns":["id"],"rows":[[9999]],"sql_ref":"selectOrganizations_7e93068"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 9999, 25, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[3,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]]},
{"columns":["uuid"],"rows":[[{"text":"731e0200-f979-5f31-8bec-f88b6bdbb769"}]],"sql_ref":"selectOrganizations_50489e4"},
{"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 25) AND \"user\".\"deleted_at\" IS NULL","columns":["uuid"],"rows":[["4c3d18a3-64a8-5707-954c-0b558738f61c"]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2003, '', 'u-003', DEFAULT, 'secret', DEFAULT, 'c0a8aaef-9571-5f87-bde6-d6b23f8b65b2', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[26,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'u-003', 26, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","uuid","created_at","updated_at"],"rows":[[27,null,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]]},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 27 WHERE (id = 26 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"users\" AS \"user\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"user\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (username = 'u-003') AND \"user\".\"deleted_at\" IS NULL","rows":[[26,2003,"","u-003",null,"secret",27,"c0a8aaef-9571-5f87-bde6-d6b23f8b65b2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"},27,"u-003",26,"user",false,null,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]],"columns_ref":"usersFields_c304ed0_personalNamespace"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (26)) AND \"namespace\".\"deleted_at\" IS NULL","rows":[[27,"u-003",26,"user",false,null,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (26)) AND \"ur\".\"deleted_at\" IS NULL","columns":["id","user_id","role_code","operator_user_id","created_at","deleted_at"]},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:26', 0))","affected":1},
{"columns":["id"],"rows":[[9999]],"sql_ref":"selectOrganizations_7e93068"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 9999, 26, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[4,null,{"time":"2026-11-05T13:58:21.345904Z"},{"time":"2026-11-05T13:58:21.345904Z"}]]},
{"columns":["uuid"],"rows":[[{"text":"731e0200-f979-5f31-8bec-f88b6bdbb769"}]],"sql_ref":"selectOrganizations_50489e4"},
{"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 26) AND \"user\".\"deleted_at\" IS NULL","columns":["uuid"],"rows":[["c0a8aaef-9571-5f87-bde6-d6b23f8b65b2"]]},
{"tx":"commit"},
{"sql":"SELECT \"u\".\"uuid\" FROM \"members\" AS \"member\" JOIN users AS u ON u.id = member.user_id WHERE (member.organization_id = 9999) AND \"member\".\"deleted_at\" IS NULL","columns":["uuid"],"rows":[
  ["5a7b4a04-1a2c-5ff8-99fd-44a2c9a47bce"],
  ["4c3d18a3-64a8-5707-954c-0b558738f61c"],
  ["c0a8aaef-9571-5f87-bde6-d6b23f8b65b2"]
]},
{"sql":"SELECT \"u\".\"uuid\" FROM \"members\" AS \"member\" JOIN users AS u ON u.id = member.user_id WHERE (member.organization_id = 8888) AND \"member\".\"deleted_at\" IS NULL","columns":["uuid"]}
]`,
		},
	},
})

// TestMemberStore_OrganizationMembersPagesByID checks that member pages are cut from a
// total order, so separately read LIMIT/OFFSET pages cannot overlap or skip members.
func TestMemberStore_OrganizationMembersPagesByID(t *testing.T) {
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(`SELECT count(*) FROM "members" AS "member"`, `WHERE (organization_id=123)`, `"member"."deleted_at" IS NULL`)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	mock.ExpectQuery(mockSQLPattern(`SELECT "member"."id"`, `FROM "members" AS "member"`, `WHERE (organization_id=123)`, `ORDER BY "member"."id" ASC LIMIT 1 OFFSET 1`)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "organization_id", "user_id", "role"}).AddRow(2, 123, 457, string(types.UserRead)))

	ms, total, err := database.NewMemberStoreWithDB(db).OrganizationMembers(context.Background(), 123, "", 1, 2)
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, ms, 1)
	require.Equal(t, int64(2), ms[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}
