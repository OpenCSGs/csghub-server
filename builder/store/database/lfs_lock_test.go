package database_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestLfsLockStore_CRUD(t *testing.T) {
	db := newFixtureStoreDB(t, sqlFixturesLfsLock)
	ctx := context.TODO()

	store := database.NewLfsLockStoreWithDB(db)
	_, err := store.Create(ctx, database.LfsLock{
		RepositoryID: 123,
		Path:         "foo/bar",
	})
	require.Nil(t, err)

	lock := &database.LfsLock{}
	err = db.Core.NewSelect().Model(lock).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "foo/bar", lock.Path)

	lock, err = store.FindByID(ctx, lock.ID)
	require.Nil(t, err)
	require.Equal(t, "foo/bar", lock.Path)

	lock, err = store.FindByPath(ctx, 123, "foo/bar")
	require.Nil(t, err)
	require.Equal(t, "foo/bar", lock.Path)

	ls, err := store.FindByRepoID(ctx, 123, 1, 10)
	require.Nil(t, err)
	require.Equal(t, 1, len(ls))
	require.Equal(t, "foo/bar", ls[0].Path)

	err = store.RemoveByID(ctx, lock.ID)
	require.Nil(t, err)
	_, err = store.FindByID(ctx, lock.ID)
	require.NotNil(t, err)

}

// sqlFixturesLfsLock shares exact SQL and columns and decodes only the selected test.
var sqlFixturesLfsLock = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectLfsLocks_6131f2d": `SELECT "lfs_lock"."id", "lfs_lock"."repository_id", "lfs_lock"."user_id", "lfs_lock"."path", "lfs_lock"."deleted_at", "lfs_lock"."created_at", "lfs_lock"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "lfs_locks" AS "lfs_lock" LEFT JOIN "users" AS "user" ON ("user"."id" = "lfs_lock"."user_id") AND "user"."deleted_at" IS NULL WHERE (lfs_lock.id = 1) AND "lfs_lock"."deleted_at" IS NULL`,
	},
	Columns: map[string][]string{
		"lfsLocksFields_a09a64d": {"id", "repository_id", "user_id", "path", "deleted_at", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestLfsLockStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"lfs_locks\" (\"id\", \"repository_id\", \"user_id\", \"path\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 123, 0, 'foo/bar', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-04T17:18:43.093544Z"},{"time":"2026-11-04T17:18:43.093544Z"}]]},
{"sql":"SELECT \"lfs_lock\".\"id\", \"lfs_lock\".\"repository_id\", \"lfs_lock\".\"user_id\", \"lfs_lock\".\"path\", \"lfs_lock\".\"deleted_at\", \"lfs_lock\".\"created_at\", \"lfs_lock\".\"updated_at\" FROM \"lfs_locks\" AS \"lfs_lock\" WHERE \"lfs_lock\".\"deleted_at\" IS NULL","columns":["id","repository_id","user_id","path","deleted_at","created_at","updated_at"],"rows":[[1,123,0,"foo/bar",null,{"time":"2026-11-04T17:18:43.093544Z"},{"time":"2026-11-04T17:18:43.093544Z"}]]},
{"rows":[[1,123,0,"foo/bar",null,{"time":"2026-11-04T17:18:43.093544Z"},{"time":"2026-11-04T17:18:43.093544Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectLfsLocks_6131f2d","columns_ref":"lfsLocksFields_a09a64d"},
{"sql":"SELECT \"lfs_lock\".\"id\", \"lfs_lock\".\"repository_id\", \"lfs_lock\".\"user_id\", \"lfs_lock\".\"path\", \"lfs_lock\".\"deleted_at\", \"lfs_lock\".\"created_at\", \"lfs_lock\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"lfs_locks\" AS \"lfs_lock\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"lfs_lock\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (path='foo/bar' and repository_id=123) AND \"lfs_lock\".\"deleted_at\" IS NULL","rows":[[1,123,0,"foo/bar",null,{"time":"2026-11-04T17:18:43.093544Z"},{"time":"2026-11-04T17:18:43.093544Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"lfsLocksFields_a09a64d"},
{"sql":"SELECT \"lfs_lock\".\"id\", \"lfs_lock\".\"repository_id\", \"lfs_lock\".\"user_id\", \"lfs_lock\".\"path\", \"lfs_lock\".\"deleted_at\", \"lfs_lock\".\"created_at\", \"lfs_lock\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"lfs_locks\" AS \"lfs_lock\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"lfs_lock\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (repository_id=123) AND \"lfs_lock\".\"deleted_at\" IS NULL ORDER BY \"lfs_lock\".\"id\" ASC LIMIT 10","rows":[[1,123,0,"foo/bar",null,{"time":"2026-11-04T17:18:43.093544Z"},{"time":"2026-11-04T17:18:43.093544Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"lfsLocksFields_a09a64d"},
{"sql":"DELETE FROM \"lfs_locks\" AS \"lfs_lock\" WHERE (id = 1)","affected":1},
{"sql_ref":"selectLfsLocks_6131f2d","columns_ref":"lfsLocksFields_a09a64d"}
]`,
		},
	},
})

// TestLfsLockStore_FindByRepoIDPagesByID checks that lock pages are cut from a total
// order, so following the next cursor cannot repeat or skip locks.
func TestLfsLockStore_FindByRepoIDPagesByID(t *testing.T) {
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(`SELECT "lfs_lock"."id"`, `FROM "lfs_locks" AS "lfs_lock"`, `WHERE (repository_id=1)`, `ORDER BY "lfs_lock"."id" ASC LIMIT 1 OFFSET 1`)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "repository_id", "user_id", "path"}).AddRow(2, 1, 1, "b.bin"))

	locks, err := database.NewLfsLockStoreWithDB(db).FindByRepoID(context.Background(), 1, 2, 1)
	require.NoError(t, err)
	require.Len(t, locks, 1)
	require.Equal(t, int64(2), locks[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}
