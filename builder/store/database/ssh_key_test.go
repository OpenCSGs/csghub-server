package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestSSHKeyStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesSshKey)
	ctx := context.TODO()

	store := database.NewSSHKeyStoreWithDB(db)
	user := &database.User{
		Username: "user",
	}
	err := db.Core.NewInsert().Model(user).Scan(ctx, user)
	require.Nil(t, err)
	_, err = store.Create(ctx, &database.SSHKey{
		GitID:             123,
		FingerprintSHA256: "foo",
		UserID:            user.ID,
		Name:              "key",
		Content:           "content",
	})
	require.Nil(t, err)

	sh := &database.SSHKey{}
	err = db.Core.NewSelect().Model(sh).Where("git_id=?", 123).Scan(ctx)
	require.Nil(t, err)

	sh, err = store.FindByID(ctx, sh.ID)
	require.Nil(t, err)
	require.Equal(t, int64(123), sh.GitID)

	sh, err = store.FindByFingerpringSHA256(ctx, "foo")
	require.Nil(t, err)
	require.Equal(t, int64(123), sh.GitID)

	exist, err := store.IsExist(ctx, "user", "key")
	require.Nil(t, err)
	require.True(t, exist)

	shv, err := store.FindByUsernameAndName(ctx, "user", "key")
	require.Nil(t, err)
	require.Equal(t, int64(123), shv.GitID)

	sh, err = store.FindByKeyContent(ctx, "content")
	require.Nil(t, err)
	require.Equal(t, int64(123), sh.GitID)

	sh, err = store.FindByNameAndUserID(ctx, "key", user.ID)
	require.Nil(t, err)
	require.Equal(t, int64(123), sh.GitID)

	err = store.Delete(ctx, sh.ID)
	require.Nil(t, err)
	_, err = store.FindByID(ctx, sh.ID)
	require.NotNil(t, err)

}

// sqlFixturesSshKey shares exact SQL and columns and decodes only the selected test.
var sqlFixturesSshKey = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectSshKeys_45b2114": `SELECT "ssh_key"."id", "ssh_key"."git_id", "ssh_key"."name", "ssh_key"."content", "ssh_key"."user_id", "ssh_key"."fingerprint_sha256", "ssh_key"."deleted_at", "ssh_key"."created_at", "ssh_key"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "ssh_keys" AS "ssh_key" LEFT JOIN "users" AS "user" ON ("user"."id" = "ssh_key"."user_id") AND "user"."deleted_at" IS NULL WHERE (NOT "user".login_frozen) AND (ssh_key.id = 1) AND "ssh_key"."deleted_at" IS NULL`,
	},
	Columns: map[string][]string{
		"sshKeysFields_b4196ca": {"id", "git_id", "name", "content", "user_id", "fingerprint_sha256", "deleted_at", "created_at", "updated_at"},
		"sshKeysFields_522f402": {"id", "git_id", "name", "content", "user_id", "fingerprint_sha256", "deleted_at", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestSSHKeyStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user', DEFAULT, '', DEFAULT, '', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns":["id","email","account_status","status_id","verify_status","deleted_at","login_frozen","retain_data","created_at","updated_at"],"rows":[[7,null,"active",null,"none",null,false,null,{"time":"2026-11-04T17:18:46.959544Z"},{"time":"2026-11-04T17:18:46.959544Z"}]]},
{"sql":"INSERT INTO \"ssh_keys\" (\"id\", \"git_id\", \"name\", \"content\", \"user_id\", \"fingerprint_sha256\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 123, 'key', 'content', 7, 'foo', DEFAULT, DEFAULT, DEFAULT) RETURNING *","columns":["id","git_id","name","content","user_id","fingerprint_sha256","created_at","updated_at","deleted_at"],"rows":[[1,123,"key","content",7,"foo",{"time":"2026-11-04T17:18:46.959544Z"},{"time":"2026-11-04T17:18:46.959544Z"},null]]},
{"sql":"SELECT \"ssh_key\".\"id\", \"ssh_key\".\"git_id\", \"ssh_key\".\"name\", \"ssh_key\".\"content\", \"ssh_key\".\"user_id\", \"ssh_key\".\"fingerprint_sha256\", \"ssh_key\".\"deleted_at\", \"ssh_key\".\"created_at\", \"ssh_key\".\"updated_at\" FROM \"ssh_keys\" AS \"ssh_key\" WHERE (git_id=123) AND \"ssh_key\".\"deleted_at\" IS NULL","rows":[[1,123,"key","content",7,"foo",null,{"time":"2026-11-04T17:18:46.959544Z"},{"time":"2026-11-04T17:18:46.959544Z"}]],"columns_ref":"sshKeysFields_b4196ca"},
{"rows":[[1,123,"key","content",7,"foo",null,{"time":"2026-11-04T17:18:46.959544Z"},{"time":"2026-11-04T17:18:46.959544Z"},7,0,"","user",null,"",0,"","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:46.959544Z"},{"time":"2026-11-04T17:18:46.959544Z"}]],"sql_ref":"selectSshKeys_45b2114","columns_ref":"sshKeysFields_522f402"},
{"sql":"SELECT \"ssh_key\".\"id\", \"ssh_key\".\"git_id\", \"ssh_key\".\"name\", \"ssh_key\".\"content\", \"ssh_key\".\"user_id\", \"ssh_key\".\"fingerprint_sha256\", \"ssh_key\".\"deleted_at\", \"ssh_key\".\"created_at\", \"ssh_key\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"ssh_keys\" AS \"ssh_key\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"ssh_key\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (NOT \"user\".login_frozen) AND (ssh_key.fingerprint_sha256 = 'foo') AND \"ssh_key\".\"deleted_at\" IS NULL","rows":[[1,123,"key","content",7,"foo",null,{"time":"2026-11-04T17:18:46.959544Z"},{"time":"2026-11-04T17:18:46.959544Z"},7,0,"","user",null,"",0,"","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-04T17:18:46.959544Z"},{"time":"2026-11-04T17:18:46.959544Z"}]],"columns_ref":"sshKeysFields_522f402"},
{"sql":"SELECT EXISTS (SELECT \"ssh_key\".\"id\", \"ssh_key\".\"git_id\", \"ssh_key\".\"name\", \"ssh_key\".\"content\", \"ssh_key\".\"user_id\", \"ssh_key\".\"fingerprint_sha256\", \"ssh_key\".\"deleted_at\", \"ssh_key\".\"created_at\", \"ssh_key\".\"updated_at\" FROM \"ssh_keys\" AS \"ssh_key\" JOIN users AS u ON u.id = ssh_key.user_id WHERE (u.username = 'user') AND (ssh_key.name = 'key') AND \"ssh_key\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT \"ssh_key\".\"id\", \"ssh_key\".\"git_id\", \"ssh_key\".\"name\", \"ssh_key\".\"content\", \"ssh_key\".\"user_id\", \"ssh_key\".\"fingerprint_sha256\", \"ssh_key\".\"deleted_at\", \"ssh_key\".\"created_at\", \"ssh_key\".\"updated_at\" FROM \"ssh_keys\" AS \"ssh_key\" JOIN users AS u ON u.id = ssh_key.user_id WHERE (u.username = 'user') AND (ssh_key.name = 'key') AND \"ssh_key\".\"deleted_at\" IS NULL","rows":[[1,123,"key","content",7,"foo",null,{"time":"2026-11-04T17:18:46.959544Z"},{"time":"2026-11-04T17:18:46.959544Z"}]],"columns_ref":"sshKeysFields_b4196ca"},
{"sql":"SELECT \"ssh_key\".\"id\", \"ssh_key\".\"git_id\", \"ssh_key\".\"name\", \"ssh_key\".\"content\", \"ssh_key\".\"user_id\", \"ssh_key\".\"fingerprint_sha256\", \"ssh_key\".\"deleted_at\", \"ssh_key\".\"created_at\", \"ssh_key\".\"updated_at\" FROM \"ssh_keys\" AS \"ssh_key\" WHERE (content = 'content') AND \"ssh_key\".\"deleted_at\" IS NULL","rows":[[1,123,"key","content",7,"foo",null,{"time":"2026-11-04T17:18:46.959544Z"},{"time":"2026-11-04T17:18:46.959544Z"}]],"columns_ref":"sshKeysFields_b4196ca"},
{"sql":"SELECT \"ssh_key\".\"id\", \"ssh_key\".\"git_id\", \"ssh_key\".\"name\", \"ssh_key\".\"content\", \"ssh_key\".\"user_id\", \"ssh_key\".\"fingerprint_sha256\", \"ssh_key\".\"deleted_at\", \"ssh_key\".\"created_at\", \"ssh_key\".\"updated_at\" FROM \"ssh_keys\" AS \"ssh_key\" WHERE (name = 'key' and user_id = 7) AND \"ssh_key\".\"deleted_at\" IS NULL","rows":[[1,123,"key","content",7,"foo",null,{"time":"2026-11-04T17:18:46.959544Z"},{"time":"2026-11-04T17:18:46.959544Z"}]],"columns_ref":"sshKeysFields_b4196ca"},
{"sql":"DELETE FROM \"ssh_keys\" AS \"ssh_key\" WHERE (id = 1)","affected":1},
{"sql_ref":"selectSshKeys_45b2114","columns_ref":"sshKeysFields_522f402"}
]`,
		},
	},
})
