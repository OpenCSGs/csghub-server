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

func TestAccountOrderStore_Create(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountOrder)

	ctx := context.TODO()

	aos := database.NewAccountOrderStoreWithDB(db)

	au := database.NewAccountUserStoreWithDB(db)

	err := au.Create(ctx, database.AccountUser{
		UserUUID:    "bd05a582-a185-42d7-bf19-ad8108c4523b",
		Balance:     200,
		CashBalance: 100,
	})
	require.Nil(t, err)

	uid := phase4UUID()
	err = aos.Create(ctx, database.AccountOrder{
		OrderUUID:   uid.String(),
		UserUUID:    "bd05a582-a185-42d7-bf19-ad8108c4523b",
		OrderStatus: types.OrderCreated,
		Amount:      float64(100),
		CreatedAt:   time.Now(),
		EventUUID:   uid.String(),
		RecordedAt:  time.Now(),
		Details: []database.AccountOrderDetail{
			{
				OrderUUID:   uid.String(),
				ResourceID:  "abc",
				SkuType:     types.SKUCSGHub,
				SkuKind:     types.SKUTimeSpan,
				SkuUnitType: string(types.UnitMinute),
				OrderCount:  1,
				SkuPriceID:  1,
				Amount:      -float64(100),
				BeginTime:   time.Now(),
				EndTime:     time.Now().Add(time.Hour * 1),
				CreatedAt:   time.Now(),
				PresentUUID: "",
			},
		},
	}, database.AccountStatement{
		EventUUID:        uid,
		UserUUID:         "bd05a582-a185-42d7-bf19-ad8108c4523b",
		Value:            -float64(100),
		Scene:            types.ScenePayOrder,
		OpUID:            "1003",
		CustomerID:       "u-opencsg-test-streamlit-6",
		EventDate:        time.Now(),
		Price:            60,
		PriceUnit:        string(types.UnitMinute),
		Consumption:      10,
		ValueType:        0,
		ResourceID:       "629395367163770880",
		ResourceName:     "Streamlit",
		SkuID:            11,
		RecordedAt:       time.Now(),
		SkuUnit:          60,
		SkuUnitType:      types.UnitMinute,
		SkuPriceCurrency: "",
		EventValue:       100,
		IsCancel:         false,
	})

	require.Nil(t, err)

	user, err := au.FindUserByID(ctx, "bd05a582-a185-42d7-bf19-ad8108c4523b")
	require.Nil(t, err)
	require.Equal(t, float64(0), user.CashBalance)
}

func TestAccountOrderStore_CreateAndGetSimple(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountOrder)

	ctx := context.TODO()

	store := database.NewAccountOrderStoreWithDB(db)
	_, err := db.Core.NewInsert().Model(&database.AccountUser{
		UserUUID: "u1",
	}).Exec(ctx)
	require.Nil(t, err)

	err = store.Create(ctx, database.AccountOrder{
		OrderUUID: "o1",
		UserUUID:  "u1",
		Details: []database.AccountOrderDetail{
			{OrderUUID: "o1", Amount: 1},
			{OrderUUID: "o1", Amount: 2},
			{OrderUUID: "o2", Amount: 3},
		},
	}, database.AccountStatement{
		UserUUID: "u1",
		Value:    0,
		Scene:    types.ScenePayOrder,
	})
	require.Nil(t, err)

	order := &database.AccountOrder{}
	err = db.Core.NewSelect().Model(order).Relation("Details").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "o1", order.OrderUUID)
	require.Equal(t, 2, len(order.Details))
	amounts := []float64{}
	for _, d := range order.Details {
		amounts = append(amounts, d.Amount)
	}
	require.ElementsMatch(t, []float64{1, 2}, amounts)

	st := &database.AccountStatement{}
	err = db.Core.NewSelect().Model(st).Where("user_uuid = ?", "u1").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, st.UserUUID, "u1")
	require.Equal(t, st.Value, float64(0))

	order, err = store.GetByID(ctx, "o1")
	require.Nil(t, err)
	require.Equal(t, "o1", order.OrderUUID)
	require.Equal(t, 2, len(order.Details))
	amounts = []float64{}
	for _, d := range order.Details {
		amounts = append(amounts, d.Amount)
	}
	require.ElementsMatch(t, []float64{1, 2}, amounts)

}

func TestAccountOrderStore_GetDetail(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountOrder)
	ctx := context.TODO()

	store := database.NewAccountOrderStoreWithDB(db)
	detail := &database.AccountOrderDetail{OrderUUID: "uuid"}
	_, err := db.Core.NewInsert().Model(detail).Exec(ctx)
	require.Nil(t, err)

	dt, err := store.GetDetailByID(ctx, detail.ID)
	require.Nil(t, err)
	require.Equal(t, "uuid", dt.OrderUUID)
}

// sqlFixturesAccountOrder shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountOrder = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountOrderDetails_beafb6d": `SELECT "account_order_detail"."id", "account_order_detail"."order_uuid", "account_order_detail"."resource_id", "account_order_detail"."sku_type", "account_order_detail"."sku_kind", "account_order_detail"."sku_unit_type", "account_order_detail"."order_count", "account_order_detail"."sku_price_id", "account_order_detail"."amount", "account_order_detail"."begin_time", "account_order_detail"."end_time", "account_order_detail"."created_at", "account_order_detail"."present_uuid" FROM "account_order_details" AS "account_order_detail" WHERE ("account_order_detail"."order_uuid" IN ('o1'))`,
	},
	Columns: map[string][]string{
		"accountUsersFields_20bcd5c":        {"id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"},
		"accountStatementsFields_8d5934b":   {"id", "event_uuid", "user_uuid", "value", "scene", "op_uid", "created_at", "customer_id", "event_date", "price", "price_unit", "consumption", "value_type", "resource_id", "resource_name", "sku_id", "recorded_at", "sku_unit", "sku_unit_type", "sku_price_currency", "balance_type", "balance_value", "is_cancel", "event_value", "quota", "sub_bill_id", "discount", "regular_value", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
		"accountOrderDetailsFields_5ba3167": {"id", "order_uuid", "resource_id", "sku_type", "sku_kind", "sku_unit_type", "order_count", "sku_price_id", "amount", "begin_time", "end_time", "created_at", "present_uuid"},
	},
	Tests: map[string]map[string]string{
		"TestAccountOrderStore_Create": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'bd05a582-a185-42d7-bf19-ad8108c4523b', 200, 100, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns":["id","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[5,{"float":0},null,null]]},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_orders\" (\"order_uuid\", \"user_uuid\", \"order_status\", \"amount\", \"created_at\", \"event_uuid\", \"recorded_at\") VALUES ('d09a0c03-7fe8-543b-b3ae-9aeae757917a', 'bd05a582-a185-42d7-bf19-ad8108c4523b', 1, 100, '{{timestamp}}', 'd09a0c03-7fe8-543b-b3ae-9aeae757917a', '{{timestamp}}')","affected":1},
{"sql":"INSERT INTO \"account_order_details\" (\"id\", \"order_uuid\", \"resource_id\", \"sku_type\", \"sku_kind\", \"sku_unit_type\", \"order_count\", \"sku_price_id\", \"amount\", \"begin_time\", \"end_time\", \"created_at\", \"present_uuid\") VALUES (DEFAULT, 'd09a0c03-7fe8-543b-b3ae-9aeae757917a', 'abc', 1, 2, 'minute', 1, 1, -100, '{{timestamp}}', '{{timestamp}}', '{{timestamp}}', '') RETURNING \"id\"","columns":["id"],"rows":[[1]]},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'bd05a582-a185-42d7-bf19-ad8108c4523b') FOR UPDATE","rows":[[5,"bd05a582-a185-42d7-bf19-ad8108c4523b",{"float":200},{"float":100},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = 'd09a0c03-7fe8-543b-b3ae-9aeae757917a')","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"update account_users set cash_balance=cash_balance + -100 where user_uuid='bd05a582-a185-42d7-bf19-ad8108c4523b'","affected":1},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'd09a0c03-7fe8-543b-b3ae-9aeae757917a', 'bd05a582-a185-42d7-bf19-ad8108c4523b', -100, 2, '1003', DEFAULT, 'u-opencsg-test-streamlit-6', '{{timestamp}}', 60, 'minute', 10, 0, '629395367163770880', 'Streamlit', 11, '{{timestamp}}', 60, 'minute', '', 'cash_balance', 0, FALSE, 100, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 100, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","columns":["id","created_at","quota","sub_bill_id","api_key","token_id","purpose","purpose_desc","data_type","resolution","duration","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","token_plan_period_id","recorded_at_unix"],"rows":[[5,{"time":"2026-11-04T17:38:09.115505Z"},null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null]]},
{"tx":"commit"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'bd05a582-a185-42d7-bf19-ad8108c4523b')","rows":[[5,"bd05a582-a185-42d7-bf19-ad8108c4523b",{"float":200},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"}
]`,
		},
		"TestAccountOrderStore_CreateAndGetSimple": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'u1', 0, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns":["id","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[6,{"float":0},null,null]]},
{"tx":"begin"},
{"sql":"INSERT INTO \"account_orders\" (\"order_uuid\", \"user_uuid\", \"order_status\", \"amount\", \"created_at\", \"event_uuid\", \"recorded_at\") VALUES ('o1', 'u1', 0, 0, DEFAULT, '', '0001-01-01 00:00:00+00:00') RETURNING \"created_at\"","columns":["created_at"],"rows":[[{"time":"2026-11-04T17:38:09.145275Z"}]]},
{"sql":"INSERT INTO \"account_order_details\" (\"id\", \"order_uuid\", \"resource_id\", \"sku_type\", \"sku_kind\", \"sku_unit_type\", \"order_count\", \"sku_price_id\", \"amount\", \"begin_time\", \"end_time\", \"created_at\", \"present_uuid\") VALUES (DEFAULT, 'o1', '', 0, 0, '', 0, 0, 1, '0001-01-01 00:00:00+00:00', '0001-01-01 00:00:00+00:00', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[2,{"time":"2026-11-04T17:38:09.145275Z"}]]},
{"sql":"INSERT INTO \"account_order_details\" (\"id\", \"order_uuid\", \"resource_id\", \"sku_type\", \"sku_kind\", \"sku_unit_type\", \"order_count\", \"sku_price_id\", \"amount\", \"begin_time\", \"end_time\", \"created_at\", \"present_uuid\") VALUES (DEFAULT, 'o1', '', 0, 0, '', 0, 0, 2, '0001-01-01 00:00:00+00:00', '0001-01-01 00:00:00+00:00', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[3,{"time":"2026-11-04T17:38:09.145275Z"}]]},
{"sql":"INSERT INTO \"account_order_details\" (\"id\", \"order_uuid\", \"resource_id\", \"sku_type\", \"sku_kind\", \"sku_unit_type\", \"order_count\", \"sku_price_id\", \"amount\", \"begin_time\", \"end_time\", \"created_at\", \"present_uuid\") VALUES (DEFAULT, 'o2', '', 0, 0, '', 0, 0, 3, '0001-01-01 00:00:00+00:00', '0001-01-01 00:00:00+00:00', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[4,{"time":"2026-11-04T17:38:09.145275Z"}]]},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'u1') FOR UPDATE","rows":[[6,"u1",{"float":0},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = '00000000-0000-0000-0000-000000000000')","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '00000000-0000-0000-0000-000000000000', 'u1', 0, 2, DEFAULT, DEFAULT, '', '0001-01-01 00:00:00+00:00', 0, '', 0, 0, '', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"created_at\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","columns":["id","op_uid","created_at","quota","sub_bill_id","api_key","token_id","purpose","purpose_desc","data_type","resolution","duration","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","balance_value_prev","token_plan_period_id","recorded_at_unix"],"rows":[[6,null,{"time":"2026-11-04T17:38:09.145275Z"},null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]]},
{"tx":"commit"},
{"sql":"SELECT \"account_order\".\"order_uuid\", \"account_order\".\"user_uuid\", \"account_order\".\"order_status\", \"account_order\".\"amount\", \"account_order\".\"created_at\", \"account_order\".\"event_uuid\", \"account_order\".\"recorded_at\" FROM \"account_orders\" AS \"account_order\"","columns":["order_uuid","user_uuid","order_status","amount","created_at","event_uuid","recorded_at"],"rows":[["o1","u1",0,{"float":0},{"time":"2026-11-04T17:38:09.145275Z"},"",{"time":"0001-01-01T00:00:00Z"}]]},
{"sql_ref":"selectAccountOrderDetails_beafb6d","columns_ref":"accountOrderDetailsFields_5ba3167","rows":[
  [2,"o1","",0,0,"",0,0,{"float":1},{"time":"0001-01-01T00:00:00Z"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:09.145275Z"},""],
  [3,"o1","",0,0,"",0,0,{"float":2},{"time":"0001-01-01T00:00:00Z"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:09.145275Z"},""]
]},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (user_uuid = 'u1')","rows":[[6,{"text":"00000000-0000-0000-0000-000000000000"},"u1",{"float":0},2,null,{"time":"2026-11-04T17:38:09.145275Z"},"","0001-01-01",{"float":0},"",{"float":0},0,"","",0,{"time":"0001-01-01T00:00:00Z"},0,"","","",{"float":0},false,{"float":0},null,null,{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"SELECT \"account_order\".\"order_uuid\", \"account_order\".\"user_uuid\", \"account_order\".\"order_status\", \"account_order\".\"amount\", \"account_order\".\"created_at\", \"account_order\".\"event_uuid\", \"account_order\".\"recorded_at\" FROM \"account_orders\" AS \"account_order\" WHERE (order_uuid = 'o1')","columns":["order_uuid","user_uuid","order_status","amount","created_at","event_uuid","recorded_at"],"rows":[["o1","u1",0,{"float":0},{"time":"2026-11-04T17:38:09.145275Z"},"",{"time":"0001-01-01T00:00:00Z"}]]},
{"sql_ref":"selectAccountOrderDetails_beafb6d","columns_ref":"accountOrderDetailsFields_5ba3167","rows":[
  [2,"o1","",0,0,"",0,0,{"float":1},{"time":"0001-01-01T00:00:00Z"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:09.145275Z"},""],
  [3,"o1","",0,0,"",0,0,{"float":2},{"time":"0001-01-01T00:00:00Z"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:38:09.145275Z"},""]
]}
]`,
		},
		"TestAccountOrderStore_GetDetail": {
			"default": `[
{"sql":"INSERT INTO \"account_order_details\" (\"id\", \"order_uuid\", \"resource_id\", \"sku_type\", \"sku_kind\", \"sku_unit_type\", \"order_count\", \"sku_price_id\", \"amount\", \"begin_time\", \"end_time\", \"created_at\", \"present_uuid\") VALUES (DEFAULT, 'uuid', '', 0, 0, '', 0, 0, 0, '0001-01-01 00:00:00+00:00', '0001-01-01 00:00:00+00:00', DEFAULT, '') RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[1,{"time":"2026-11-04T17:18:36.925277Z"}]]},
{"sql":"SELECT \"account_order_detail\".\"id\", \"account_order_detail\".\"order_uuid\", \"account_order_detail\".\"resource_id\", \"account_order_detail\".\"sku_type\", \"account_order_detail\".\"sku_kind\", \"account_order_detail\".\"sku_unit_type\", \"account_order_detail\".\"order_count\", \"account_order_detail\".\"sku_price_id\", \"account_order_detail\".\"amount\", \"account_order_detail\".\"begin_time\", \"account_order_detail\".\"end_time\", \"account_order_detail\".\"created_at\", \"account_order_detail\".\"present_uuid\" FROM \"account_order_details\" AS \"account_order_detail\" WHERE (id = 1)","rows":[[1,"uuid","",0,0,"",0,0,{"float":0},{"time":"0001-01-01T00:00:00Z"},{"time":"0001-01-01T00:00:00Z"},{"time":"2026-11-04T17:18:36.925277Z"},""]],"columns_ref":"accountOrderDetailsFields_5ba3167"}
]`,
		},
	},
})
