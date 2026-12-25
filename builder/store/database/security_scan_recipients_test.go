package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestSecurityScanRecipientsRequireActiveAssetGrant checks security Scan Recipients Require Active Asset Grant with isolated SQL expectations.
func TestSecurityScanRecipientsRequireActiveAssetGrant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := tests.InitSQLMockDB(t, sqlFixturesSecurityScanRecipients)
	roles := []database.Role{
		{RoleCode: "scan_code", DisplayName: "Code administrator", IsAdmin: true},
		{RoleCode: "scan_asset", DisplayName: "Asset administrator", IsAdmin: true},
		{RoleCode: "scan_model", DisplayName: "Model administrator", IsAdmin: true},
	}
	_, err := db.Core.NewInsert().Model(&roles).Exec(ctx)
	require.NoError(t, err)
	grants := []database.AdminRolePermission{
		{RoleCode: "scan_code", PermissionCode: types.AdminAssetCode},
		{RoleCode: "scan_asset", PermissionCode: "asset/*"},
		{RoleCode: "scan_model", PermissionCode: types.AdminAssetModel},
	}
	_, err = db.Core.NewInsert().Model(&grants).Exec(ctx)
	require.NoError(t, err)
	users := []database.User{
		{Username: "scan-admin", UUID: "scan-admin-uuid", Email: "code-admin@example.com"},
		{Username: "scan-model-admin", UUID: "scan-model-admin-uuid", Email: "model-admin@example.com"},
		{Username: "scan-banned-admin", UUID: "scan-banned-admin-uuid", Email: "banned@example.com"},
		{Username: "scan-revoked-admin", UUID: "scan-revoked-admin-uuid", Email: "revoked@example.com"},
	}
	_, err = db.Core.NewInsert().Model(&users).Returning("id").Exec(ctx)
	require.NoError(t, err)
	_, err = database.NewUserStoreWithDB(db).ChangeAccountStatus(ctx, types.ChangeUserAccountStatusReq{
		UserUUID: users[2].UUID, OperatorUUID: users[0].UUID,
		AccountStatus: types.AccountStatusBanned, Reason: "test ban",
	})
	require.NoError(t, err)
	assignments := []database.UserRole{
		{UserID: users[0].ID, RoleCode: "scan_code"},
		{UserID: users[0].ID, RoleCode: "scan_asset"},
		{UserID: users[1].ID, RoleCode: "scan_model"},
		{UserID: users[2].ID, RoleCode: "scan_code"},
		{UserID: users[3].ID, RoleCode: "scan_code", DeletedAt: time.Now()},
	}
	_, err = db.Core.NewInsert().Model(&assignments).Exec(ctx)
	require.NoError(t, err)
	emails, err := database.NewSecurityScanStoreWithDB(db).ScanAdminEmails(ctx, types.AdminAssetCode)
	require.NoError(t, err)
	require.Equal(t, []string{"code-admin@example.com"}, emails)
}

// sqlFixturesSecurityScanRecipients shares exact SQL and columns and decodes only the selected test.
var sqlFixturesSecurityScanRecipients = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"lockAdminRoleForBan":   `SELECT pg_advisory_xact_lock(4851299569252518222)`,
		"banTargetIsManager9":   expectedBanManagerQuery(9),
		"banTargetIsManager76":  expectedBanManagerQuery(76),
		"banTargetIsManager111": expectedBanManagerQuery(111),

		"insertRoles_9cf9f5d":                `INSERT INTO "roles" ("role_code", "display_name", "description", "is_admin", "is_builtin", "can_delete", "created_at", "user_id") VALUES ('scan_code', 'Code administrator', DEFAULT, TRUE, FALSE, FALSE, DEFAULT, 0), ('scan_asset', 'Asset administrator', DEFAULT, TRUE, FALSE, FALSE, DEFAULT, 0), ('scan_model', 'Model administrator', DEFAULT, TRUE, FALSE, FALSE, DEFAULT, 0) RETURNING "description", "created_at"`,
		"insertAdminRolePermissions_a621867": `INSERT INTO "admin_role_permissions" ("role_code", "permission_code", "created_at") VALUES ('scan_code', 'asset/code', DEFAULT), ('scan_asset', 'asset/*', DEFAULT), ('scan_model', 'asset/model', DEFAULT) RETURNING "created_at"`,
		"insertUsers_71acf86":                `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (DEFAULT, 0, '', 'scan-admin', 'code-admin@example.com', '', DEFAULT, 'scan-admin-uuid', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 0, '', 'scan-model-admin', 'model-admin@example.com', '', DEFAULT, 'scan-model-admin-uuid', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 0, '', 'scan-banned-admin', 'banned@example.com', '', DEFAULT, 'scan-banned-admin-uuid', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 0, '', 'scan-revoked-admin', 'revoked@example.com', '', DEFAULT, 'scan-revoked-admin-uuid', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING id`,
		"selectUsers_bfd4ca9":                `SELECT "user"."id", "user"."uuid", "user"."account_status", "user"."status_id" FROM "users" AS "user" WHERE (uuid = 'scan-banned-admin-uuid') AND "user"."deleted_at" IS NULL FOR UPDATE`,
		"selectUserStatus_5034b43":           `SELECT EXISTS (SELECT "user_status"."id", "user_status"."user_uuid", "user_status"."type", "user_status"."status", "user_status"."reason", "user_status"."operator_uuid", "user_status"."created_at", "user_status"."revoked_at", "user_status"."revoke_reason", "user_status"."revoked_by_uuid" FROM "user_status" WHERE (user_uuid = 'scan-banned-admin-uuid' AND type = 'ban' AND status = true))`,
		"insertUserStatus_723117f":           `INSERT INTO "user_status" ("id", "user_uuid", "type", "status", "reason", "operator_uuid", "created_at", "revoked_at", "revoke_reason", "revoked_by_uuid") VALUES (DEFAULT, 'scan-banned-admin-uuid', 'ban', TRUE, 'test ban', 'scan-admin-uuid', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING id`,
		"selectUserRoles_5a34a77":            `SELECT DISTINCT TRIM(u.email) AS email FROM "user_roles" AS "ur" JOIN users AS u ON u.id = ur.user_id JOIN roles AS ar ON ar.role_code = ur.role_code JOIN admin_role_permissions AS arp ON arp.role_code = ar.role_code WHERE (u.deleted_at IS NULL AND NOT u.login_frozen) AND (ur.deleted_at IS NULL) AND (ar.is_admin = TRUE) AND (arp.permission_code IN ('asset/code', 'asset/*', '*')) AND (TRIM(u.email) <> '') AND (u.account_status = 'active') AND "ur"."deleted_at" IS NULL ORDER BY email ASC`,
	},
	Tests: map[string]map[string]string{
		"TestSecurityScanRecipientsRequireActiveAssetGrant": {
			"saas": `[
{"columns":["description","created_at"],"sql_ref":"insertRoles_9cf9f5d","rows":[
  ["",{"clock_offset_us":-6792}],
  ["",{"clock_offset_us":-6792}],
  ["",{"clock_offset_us":-6792}]
]},
{"columns":["created_at"],"sql_ref":"insertAdminRolePermissions_a621867","rows":[
  [{"clock_offset_us":-6792}],
  [{"clock_offset_us":-6792}],
  [{"clock_offset_us":-6792}]
]},
{"columns":["id"],"sql_ref":"insertUsers_71acf86","rows":[
  [74],
  [75],
  [76],
  [77]
]},
{"tx":"begin"},
{"affected":1,"sql_ref":"lockAdminRoleForBan"},
{"columns":["id","uuid","account_status","status_id"],"rows":[[76,"scan-banned-admin-uuid","active",null]],"sql_ref":"selectUsers_bfd4ca9"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserStatus_5034b43"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"banTargetIsManager76"},
{"columns":["id"],"rows":[[9]],"sql_ref":"insertUserStatus_723117f"},
` + testutil.CredentialRevocationSQL(76, "scan-banned-admin-uuid", "scan-admin-uuid", "ban") + `
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (bound_user_uuid IN (SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 76))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"users\" AS \"user\" SET account_status = 'banned', status_id = 9 WHERE (id = 76) AND \"user\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"columns":["id","operator_user_id","created_at","deleted_at"],"sql":"INSERT INTO \"user_roles\" (\"id\", \"user_id\", \"role_code\", \"operator_user_id\", \"created_at\", \"deleted_at\") VALUES (DEFAULT, 74, 'scan_code', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 74, 'scan_asset', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 75, 'scan_model', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 76, 'scan_code', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 77, 'scan_code', DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"id\", \"operator_user_id\", \"created_at\", \"deleted_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.616906+00:00"}],"rows":[
  [30,null,{"clock_offset_us":-6792},null],
  [31,null,{"clock_offset_us":-6792},null],
  [32,null,{"clock_offset_us":-6792},null],
  [33,null,{"clock_offset_us":-6792},null],
  [34,null,{"clock_offset_us":-6792},{"time":"2026-11-13T16:56:19.616906Z"}]
]},
{"columns":["email"],"rows":[["code-admin@example.com"]],"sql_ref":"selectUserRoles_5a34a77"}
]`,
			"ee": `[
{"columns":["description","created_at"],"sql_ref":"insertRoles_9cf9f5d","rows":[
  ["",{"clock_offset_us":-25761}],
  ["",{"clock_offset_us":-25761}],
  ["",{"clock_offset_us":-25761}]
]},
{"columns":["created_at"],"sql_ref":"insertAdminRolePermissions_a621867","rows":[
  [{"clock_offset_us":-25761}],
  [{"clock_offset_us":-25761}],
  [{"clock_offset_us":-25761}]
]},
{"columns":["id"],"sql_ref":"insertUsers_71acf86","rows":[
  [109],
  [110],
  [111],
  [112]
]},
{"tx":"begin"},
{"affected":1,"sql_ref":"lockAdminRoleForBan"},
{"columns":["id","uuid","account_status","status_id"],"rows":[[111,"scan-banned-admin-uuid","active",null]],"sql_ref":"selectUsers_bfd4ca9"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserStatus_5034b43"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"banTargetIsManager111"},
{"columns":["id"],"rows":[[9]],"sql_ref":"insertUserStatus_723117f"},
` + testutil.CredentialRevocationSQL(111, "scan-banned-admin-uuid", "scan-admin-uuid", "ban") + `
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (bound_user_uuid IN (SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 111))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"users\" AS \"user\" SET account_status = 'banned', status_id = 9 WHERE (id = 111) AND \"user\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"columns":["id","operator_user_id","created_at","deleted_at"],"sql":"INSERT INTO \"user_roles\" (\"id\", \"user_id\", \"role_code\", \"operator_user_id\", \"created_at\", \"deleted_at\") VALUES (DEFAULT, 109, 'scan_code', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 109, 'scan_asset', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 110, 'scan_model', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 111, 'scan_code', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 112, 'scan_code', DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"id\", \"operator_user_id\", \"created_at\", \"deleted_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:39.041243+00:00"}],"rows":[
  [387,null,{"clock_offset_us":-25761},null],
  [388,null,{"clock_offset_us":-25761},null],
  [389,null,{"clock_offset_us":-25761},null],
  [390,null,{"clock_offset_us":-25761},null],
  [391,null,{"clock_offset_us":-25761},{"time":"2026-11-13T16:49:39.041243Z"}]
]},
{"columns":["email"],"rows":[["code-admin@example.com"]],"sql_ref":"selectUserRoles_5a34a77"}
]`,
			"default": `[
{"columns":["description","created_at"],"sql_ref":"insertRoles_9cf9f5d","rows":[
  ["",{"clock_offset_us":-8261}],
  ["",{"clock_offset_us":-8261}],
  ["",{"clock_offset_us":-8261}]
]},
{"columns":["created_at"],"sql_ref":"insertAdminRolePermissions_a621867","rows":[
  [{"clock_offset_us":-8261}],
  [{"clock_offset_us":-8261}],
  [{"clock_offset_us":-8261}]
]},
{"columns":["id"],"sql_ref":"insertUsers_71acf86","rows":[
  [7],
  [8],
  [9],
  [10]
]},
{"tx":"begin"},
{"affected":1,"sql_ref":"lockAdminRoleForBan"},
{"columns":["id","uuid","account_status","status_id"],"rows":[[9,"scan-banned-admin-uuid","active",null]],"sql_ref":"selectUsers_bfd4ca9"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectUserStatus_5034b43"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"banTargetIsManager9"},
{"columns":["id"],"rows":[[1]],"sql_ref":"insertUserStatus_723117f"},
` + testutil.CredentialRevocationSQL(9, "scan-banned-admin-uuid", "scan-admin-uuid", "ban") + `
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (bound_user_uuid IN (SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 9))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"users\" AS \"user\" SET account_status = 'banned', status_id = 1 WHERE (id = 9) AND \"user\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"columns":["id","operator_user_id","created_at","deleted_at"],"sql":"INSERT INTO \"user_roles\" (\"id\", \"user_id\", \"role_code\", \"operator_user_id\", \"created_at\", \"deleted_at\") VALUES (DEFAULT, 7, 'scan_code', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 7, 'scan_asset', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 8, 'scan_model', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 9, 'scan_code', DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 10, 'scan_code', DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"id\", \"operator_user_id\", \"created_at\", \"deleted_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.281664+00:00"}],"rows":[
  [1,null,{"clock_offset_us":-8261},null],
  [2,null,{"clock_offset_us":-8261},null],
  [3,null,{"clock_offset_us":-8261},null],
  [4,null,{"clock_offset_us":-8261},null],
  [5,null,{"clock_offset_us":-8261},{"time":"2026-11-13T16:54:04.281664Z"}]
]},
{"columns":["email"],"rows":[["code-admin@example.com"]],"sql_ref":"selectUserRoles_5a34a77"}
]`,
		},
	},
})
