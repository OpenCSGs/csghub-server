package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAccountRechargeStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountRecharge)

	ctx := context.TODO()

	store := database.NewAccountRechargeStoreWithDB(db)
	err := store.CreateRecharge(ctx, &database.AccountRecharge{
		OrderNo:      "o1",
		UserUUID:     "u1",
		Amount:       100,
		RechargeUUID: "uuid",
	})
	require.Nil(t, err)

	rc := &database.AccountRecharge{}
	err = db.Core.NewSelect().Model(rc).Where("order_no=?", "o1").Scan(ctx, rc)
	require.Nil(t, err)
	require.Equal(t, 100, int(rc.Amount))

	rc, err = store.GetRecharge(ctx, "uuid")
	require.Nil(t, err)
	require.Equal(t, 100, int(rc.Amount))
	rc, err = store.GetRecharge(ctx, "uuid")
	require.Nil(t, err)
	require.Equal(t, 100, int(rc.Amount))

	rc, err = store.GetRechargeByOrderNo(ctx, "o1")
	require.Nil(t, err)
	require.Equal(t, 100, int(rc.Amount))

	rc.Description = "ddd"
	err = store.UpdateRecharge(ctx, rc)
	require.Nil(t, err)
	rc, err = store.GetRechargeByOrderNo(ctx, "o1")
	require.Nil(t, err)
	require.Equal(t, "ddd", rc.Description)

	rcs, err := store.ListRechargeByUserUUID(ctx, "u1", 10, 0)
	require.Nil(t, err)
	require.Equal(t, 1, len(rcs))
	require.Equal(t, 100, int(rcs[0].Amount))

	rcs, err = store.ListRecharges(ctx, "u1", database.RechargeFilter{})
	require.Nil(t, err)
	require.Equal(t, 1, len(rcs))
	require.Equal(t, 100, int(rcs[0].Amount))

	stats, err := store.CountRecharges(ctx, "u1", database.RechargeFilter{})
	require.Nil(t, err)
	require.Equal(t, &types.RechargeStats{
		Count: 1,
		Sum:   100,
	}, stats)

	rcs, err = store.ListRecharges(ctx, "", database.RechargeFilter{})
	require.Nil(t, err)
	require.Equal(t, 1, len(rcs))
	require.Equal(t, 100, int(rcs[0].Amount))

	stats, err = store.CountRecharges(ctx, "", database.RechargeFilter{})
	require.Nil(t, err)
	require.Equal(t, &types.RechargeStats{
		Count: 1,
		Sum:   100,
	}, stats)
}

// sqlFixturesAccountRecharge shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountRecharge = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountRecharges_1b0dec1": `SELECT "account_recharge"."recharge_uuid", "account_recharge"."order_no", "account_recharge"."user_uuid", "account_recharge"."from_user_uuid", "account_recharge"."amount", "account_recharge"."currency", "account_recharge"."channel", "account_recharge"."payment_uuid", "account_recharge"."succeeded", "account_recharge"."closed", "account_recharge"."time_succeeded", "account_recharge"."created_at", "account_recharge"."updated_at", "account_recharge"."description" FROM "account_recharges" AS "account_recharge" WHERE (recharge_uuid = 'uuid')`,
		"selectAccountRecharges_71c58ee": `SELECT "account_recharge"."recharge_uuid", "account_recharge"."order_no", "account_recharge"."user_uuid", "account_recharge"."from_user_uuid", "account_recharge"."amount", "account_recharge"."currency", "account_recharge"."channel", "account_recharge"."payment_uuid", "account_recharge"."succeeded", "account_recharge"."closed", "account_recharge"."time_succeeded", "account_recharge"."created_at", "account_recharge"."updated_at", "account_recharge"."description" FROM "account_recharges" AS "account_recharge" WHERE (account_recharge.order_no = 'o1')`,
	},
	Columns: map[string][]string{
		"accountRechargesFields_ab5f20c": {"recharge_uuid", "order_no", "user_uuid", "from_user_uuid", "amount", "currency", "channel", "payment_uuid", "succeeded", "closed", "time_succeeded", "created_at", "updated_at", "description"},
	},
	Tests: map[string]map[string]string{
		"TestAccountRechargeStore_CRUD": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT \"user\".\"login_frozen\" FROM \"users\" AS \"user\" WHERE ((\"user\".id IN (SELECT user_id FROM namespaces WHERE uuid = 'u1' AND namespace_type = 'user' AND deleted_at IS NULL) OR (\"user\".uuid = 'u1' AND NOT EXISTS (SELECT 1 FROM namespaces WHERE uuid = 'u1')))) AND \"user\".\"deleted_at\" IS NULL FOR UPDATE","columns":["login_frozen"]},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('uuid', 'o1', 'u1', '', 100, DEFAULT, '', '', FALSE, FALSE, DEFAULT, DEFAULT, DEFAULT, '') RETURNING \"currency\", \"time_succeeded\", \"created_at\", \"updated_at\"","columns":["currency","time_succeeded","created_at","updated_at"],"rows":[["CNY",null,{"time":"2026-11-04T17:38:09.872124Z"},{"time":"2026-11-04T17:38:09.872124Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (order_no='o1')","rows":[["uuid","o1","u1","",100,"CNY","","",false,false,null,{"time":"2026-11-04T17:38:09.872124Z"},{"time":"2026-11-04T17:38:09.872124Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"rows":[["uuid","o1","u1","",100,"CNY","","",false,false,null,{"time":"2026-11-04T17:38:09.872124Z"},{"time":"2026-11-04T17:38:09.872124Z"},""]],"sql_ref":"selectAccountRecharges_1b0dec1","columns_ref":"accountRechargesFields_ab5f20c"},
{"rows":[["uuid","o1","u1","",100,"CNY","","",false,false,null,{"time":"2026-11-04T17:38:09.872124Z"},{"time":"2026-11-04T17:38:09.872124Z"},""]],"sql_ref":"selectAccountRecharges_1b0dec1","columns_ref":"accountRechargesFields_ab5f20c"},
{"rows":[["uuid","o1","u1","",100,"CNY","","",false,false,null,{"time":"2026-11-04T17:38:09.872124Z"},{"time":"2026-11-04T17:38:09.872124Z"},""]],"sql_ref":"selectAccountRecharges_71c58ee","columns_ref":"accountRechargesFields_ab5f20c"},
{"sql":"UPDATE \"account_recharges\" AS \"account_recharge\" SET \"order_no\" = 'o1', \"succeeded\" = FALSE, \"closed\" = FALSE, \"time_succeeded\" = NULL, \"updated_at\" = '{{timestamp}}', \"description\" = 'ddd' WHERE (recharge_uuid = 'uuid')","affected":1},
{"rows":[["uuid","o1","u1","",100,"CNY","","",false,false,null,{"time":"2026-11-04T17:38:09.872124Z"},{"time":"2026-11-04T17:38:09.875627Z"},"ddd"]],"sql_ref":"selectAccountRecharges_71c58ee","columns_ref":"accountRechargesFields_ab5f20c"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (user_uuid = 'u1') ORDER BY \"created_at\" DESC LIMIT 10","rows":[["uuid","o1","u1","",100,"CNY","","",false,false,null,{"time":"2026-11-04T17:38:09.872124Z"},{"time":"2026-11-04T17:38:09.875627Z"},"ddd"]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (user_uuid = 'u1') ORDER BY \"created_at\" DESC","rows":[["uuid","o1","u1","",100,"CNY","","",false,false,null,{"time":"2026-11-04T17:38:09.872124Z"},{"time":"2026-11-04T17:38:09.875627Z"},"ddd"]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"sql":"SELECT COUNT(*) AS count, COALESCE(SUM(amount), 0) AS sum FROM \"account_recharges\" AS \"account_recharge\" WHERE (user_uuid = 'u1')","columns":["count","sum"],"rows":[[1,{"text":"100"}]]},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" ORDER BY \"created_at\" DESC","rows":[["uuid","o1","u1","",100,"CNY","","",false,false,null,{"time":"2026-11-04T17:38:09.872124Z"},{"time":"2026-11-04T17:38:09.875627Z"},"ddd"]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"sql":"SELECT COUNT(*) AS count, COALESCE(SUM(amount), 0) AS sum FROM \"account_recharges\" AS \"account_recharge\"","columns":["count","sum"],"rows":[[1,{"text":"100"}]]}
]`,
		},
	},
})
