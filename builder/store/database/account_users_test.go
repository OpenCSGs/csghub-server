package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestAccountUsersStore_AllMethods(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountUsers)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	au := database.NewAccountUserStoreWithDB(db)

	uid := fixtureUUID().String()
	err := au.Create(ctx, database.AccountUser{
		UserUUID:    uid,
		Balance:     100,
		CashBalance: 200,
	})
	require.Nil(t, err)

	dbu := &database.AccountUser{}
	err = db.Core.NewSelect().Model(dbu).Where("user_uuid=?", uid).Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, float64(100), dbu.Balance)

	user, err := au.FindUserByID(ctx, uid)
	require.Nil(t, err)
	require.Equal(t, float64(100), user.Balance)
	require.Equal(t, float64(200), user.CashBalance)

	users, total, err := au.List(ctx, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, float64(100), users[0].Balance)
	require.Equal(t, float64(200), users[0].CashBalance)

	users, err = au.ListAllByUserUUID(ctx, uid)
	require.Nil(t, err)
	require.Equal(t, float64(100), users[0].Balance)
	require.Equal(t, float64(200), users[0].CashBalance)

	//SetLowBalanceWarn test
	err = au.SetLowBalanceWarn(ctx, uid, 500.0)
	require.Nil(t, err)

	// Verify low balance warn update
	updatedUser, err := au.FindUserByID(ctx, uid)
	require.Nil(t, err)
	require.Equal(t, float64(500.0), updatedUser.LowBalanceWarn)

	// SetLowBalanceWarnAtNow test
	err = au.SetLowBalanceWarnAtNow(ctx, uid)
	require.Nil(t, err)

	// Verify low_balance_warn_at is populated from the returned row.
	updatedUser, err = au.FindUserByID(ctx, uid)
	require.Nil(t, err)

	require.WithinDuration(t, time.Date(2026, time.November, 4, 17, 18, 38, 528080000, time.UTC), updatedUser.LowBalanceWarnAt, time.Microsecond)
}

func TestAccountUsersStore_UpdateNegativeBalanceWarnAt(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountUsers)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	au := database.NewAccountUserStoreWithDB(db)

	uid := fixtureUUID().String()
	err := au.Create(ctx, database.AccountUser{
		UserUUID:    uid,
		Balance:     100,
		CashBalance: 200,
	})
	require.Nil(t, err)

	err = au.UpdateNegativeBalanceWarnAt(ctx, uid, time.Now())
	require.Nil(t, err)

	user, err := au.FindUserByID(ctx, uid)
	require.Nil(t, err)
	require.Equal(t, false, user.NegativeBalanceWarnAt.IsZero())

	err = au.UpdateNegativeBalanceWarnAt(ctx, uid, time.Time{})
	require.Nil(t, err)

	user, err = au.FindUserByID(ctx, uid)
	require.Nil(t, err)
	require.Equal(t, true, user.NegativeBalanceWarnAt.IsZero())
}

// TestAccountUsersStore_CheckUserAccount owns setup and SQL expectations for each selected scenario.
func TestAccountUsersStore_CheckUserAccount(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountUsers.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountUsers)

		ctx := context.TODO()

		useruuid := "user-uuid"

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "exist-acct-user", Run: func() {
			au := database.NewAccountUserStoreWithDB(db)
			err := au.Create(ctx, database.AccountUser{
				UserUUID: useruuid,
				Balance:  10,
			})
			require.Nil(t, err)

			err = db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
				au, err := database.CheckUserAccount(ctx, tx, useruuid)
				require.Equal(t, useruuid, au.UserUUID)
				require.Equal(t, float64(10), au.Balance)
				return err
			})
			require.Nil(t, err)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "create-new-acct-user", Run: func() {
			err := db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
				au, err := database.CheckUserAccount(ctx, tx, useruuid)
				require.Equal(t, useruuid, au.UserUUID)
				require.Equal(t, float64(10), au.Balance)
				return err
			})
			require.Nil(t, err)
		}})
		return fixtureCases
	})
}

// sqlFixturesAccountUsers shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountUsers = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountUsers_b367648": `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = '983d735a-8c1e-54fb-a157-0e822e86af51')`,
		"selectAccountUsers_2310c54": `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = '12ad0341-934b-5331-9cd4-e344205041e9')`,
		"selectAccountUsers_715ade9": `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'user-uuid')`,
	},
	Columns: map[string][]string{
		"accountUsersFields_20bcd5c": {"id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"},
	},
	Tests: map[string]map[string]string{
		"TestAccountUsersStore_AllMethods": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, '983d735a-8c1e-54fb-a157-0e822e86af51', 100, 200, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns":["id","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[5,{"float":0},null,null]]},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid='983d735a-8c1e-54fb-a157-0e822e86af51')","rows":[[5,"983d735a-8c1e-54fb-a157-0e822e86af51",{"float":100},{"float":200},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[5,"983d735a-8c1e-54fb-a157-0e822e86af51",{"float":100},{"float":200},{"float":0},null,null]],"sql_ref":"selectAccountUsers_b367648","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT count(*) FROM \"account_users\" AS \"account_user\"","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" ORDER BY \"user_uuid\" LIMIT 10","rows":[[5,"983d735a-8c1e-54fb-a157-0e822e86af51",{"float":100},{"float":200},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[5,"983d735a-8c1e-54fb-a157-0e822e86af51",{"float":100},{"float":200},{"float":0},null,null]],"sql_ref":"selectAccountUsers_b367648","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"INSERT INTO \"account_users\" AS \"account_user\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, '983d735a-8c1e-54fb-a157-0e822e86af51', 0, 0, 500, DEFAULT, DEFAULT) ON CONFLICT (user_uuid) DO UPDATE SET low_balance_warn = EXCLUDED.low_balance_warn RETURNING \"id\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns":["id","low_balance_warn_at","negative_balance_warn_at"],"rows":[[5,null,null]]},
{"rows":[[5,"983d735a-8c1e-54fb-a157-0e822e86af51",{"float":100},{"float":200},{"float":500},null,null]],"sql_ref":"selectAccountUsers_b367648","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"UPDATE \"account_users\" AS \"account_user\" SET low_balance_warn_at = '{{timestamp}}' WHERE (user_uuid = '983d735a-8c1e-54fb-a157-0e822e86af51')","affected":1},
{"rows":[[5,"983d735a-8c1e-54fb-a157-0e822e86af51",{"float":100},{"float":200},{"float":500},{"time":"2026-11-04T17:18:38.52808Z"},null]],"sql_ref":"selectAccountUsers_b367648","columns_ref":"accountUsersFields_20bcd5c"}
]`,
		},
		"TestAccountUsersStore_UpdateNegativeBalanceWarnAt": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, '12ad0341-934b-5331-9cd4-e344205041e9', 100, 200, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns":["id","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[7,{"float":0},null,null]]},
{"sql":"UPDATE \"account_users\" AS \"account_user\" SET negative_balance_warn_at = '{{timestamp}}' WHERE (user_uuid = '12ad0341-934b-5331-9cd4-e344205041e9')","affected":1},
{"rows":[[7,"12ad0341-934b-5331-9cd4-e344205041e9",{"float":100},{"float":200},{"float":0},null,{"time":"2026-11-04T17:18:38.562265Z"}]],"sql_ref":"selectAccountUsers_2310c54","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"UPDATE \"account_users\" AS \"account_user\" SET negative_balance_warn_at = '0001-01-01 00:00:00+00:00' WHERE (user_uuid = '12ad0341-934b-5331-9cd4-e344205041e9')","affected":1},
{"rows":[[7,"12ad0341-934b-5331-9cd4-e344205041e9",{"float":100},{"float":200},{"float":0},null,{"time":"0001-01-01T00:00:00Z"}]],"sql_ref":"selectAccountUsers_2310c54","columns_ref":"accountUsersFields_20bcd5c"}
]`,
		},
		"TestAccountUsersStore_CheckUserAccount/exist-acct-user": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'user-uuid', 10, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns":["id","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[1,{"float":0},null,null]]},
{"tx":"begin"},
{"rows":[[1,"user-uuid",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_715ade9","columns_ref":"accountUsersFields_20bcd5c"},
{"tx":"commit"}
]`,
		},
		"TestAccountUsersStore_CheckUserAccount/create-new-acct-user": {
			"default": `[
{"tx":"begin"},
{"rows":[[1,"user-uuid",{"float":10},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_715ade9","columns_ref":"accountUsersFields_20bcd5c"},
{"tx":"commit"}
]`,
		},
	},
})
