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

func TestPaymentStripe_CURD(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesPaymentStripe)

	ctx := context.TODO()

	store := database.NewPaymentStripeStoreWithDB(db)

	crfid := phase4UUID().String()

	pay := database.PaymentStripe{
		ClientReferenceID: crfid,
		UserUUID:          "test-user-uuid",
		AmountTotal:       1000,
		Currency:          "usd",
		SessionID:         "test-session-id",
		SessionCreatedAt:  time.Now(),
		OpUUID:            "",
	}

	res, err := store.Create(ctx, pay)
	require.Nil(t, err)
	require.Equal(t, res.ClientReferenceID, crfid)

	res1, err := store.Get(ctx, res.ID)
	require.Nil(t, err)
	require.Equal(t, res1.ClientReferenceID, crfid)

	res2, err := store.GetBySessionID(ctx, res1.SessionID)
	require.Nil(t, err)
	require.Equal(t, res2.ClientReferenceID, crfid)

	res2.SessionStatus = "completed"
	res2.PaymentStatus = "paid"
	res2.OpUUID = phase4UUID().String()
	res3, err := store.Update(ctx, *res2)
	require.Nil(t, err)
	require.Equal(t, res3.SessionStatus, "completed")
	require.Equal(t, res3.PaymentStatus, "paid")

	req := &types.StripeSessionListReq{
		Per:             10,
		Page:            1,
		QueryTargetUUID: pay.UserUUID,
		StartDate:       "2000-01-01 00:00:00",
		EndDate:         "2099-12-31 23:59:59",
	}

	res4, err := store.List(ctx, req)
	require.Nil(t, err)
	require.Equal(t, len(res4.Data), 1)
	require.Equal(t, res4.TotalAmount, int64(1000))
}

// sqlFixturesPaymentStripe shares exact SQL and columns and decodes only the selected test.
var sqlFixturesPaymentStripe = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountStatements_187ef4c": `SELECT "account_statement"."id", "account_statement"."event_uuid", "account_statement"."user_uuid", "account_statement"."value", "account_statement"."scene", "account_statement"."op_uid", "account_statement"."created_at", "account_statement"."customer_id", "account_statement"."event_date", "account_statement"."price", "account_statement"."price_unit", "account_statement"."consumption", "account_statement"."value_type", "account_statement"."resource_id", "account_statement"."resource_name", "account_statement"."sku_id", "account_statement"."recorded_at", "account_statement"."sku_unit", "account_statement"."sku_unit_type", "account_statement"."sku_price_currency", "account_statement"."balance_type", "account_statement"."balance_value", "account_statement"."is_cancel", "account_statement"."event_value", "account_statement"."quota", "account_statement"."sub_bill_id", "account_statement"."discount", "account_statement"."regular_value", "account_statement"."prompt_token", "account_statement"."prompt_cached_token", "account_statement"."completion_token", "account_statement"."reasoning_token", "account_statement"."api_key", "account_statement"."token_id", "account_statement"."purpose", "account_statement"."purpose_desc", "account_statement"."data_type", "account_statement"."resolution", "account_statement"."duration", "account_statement"."voucher_no", "account_statement"."cost_amount", "account_statement"."cost_prompt_sku_id", "account_statement"."cost_completion_sku_id", "account_statement"."provider", "account_statement"."upstream_id", "account_statement"."request_model", "account_statement"."balance_value_prev", "account_statement"."token_plan_period_id", "account_statement"."recorded_at_unix", "account_statement"."discount_no", "account_statement"."namespace_discount" FROM "account_statements" AS "account_statement" WHERE (event_uuid = 'ab45912c-d652-51b5-a7dd-771ff02413de')`,
		"selectAccountUsers_e0584ae":      `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'test-user-uuid')`,
	},
	Columns: map[string][]string{
		"accountStatementsFields_8d5934b": {"id", "event_uuid", "user_uuid", "value", "scene", "op_uid", "created_at", "customer_id", "event_date", "price", "price_unit", "consumption", "value_type", "resource_id", "resource_name", "sku_id", "recorded_at", "sku_unit", "sku_unit_type", "sku_price_currency", "balance_type", "balance_value", "is_cancel", "event_value", "quota", "sub_bill_id", "discount", "regular_value", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
		"paymentStripesFields_4bdb771":    {"id", "client_reference_id", "user_uuid", "amount_total", "currency", "session_id", "session_status", "payment_status", "session_created_at", "session_completed_at", "session_expires_at", "customer_email", "customer_name", "mode", "live_mode", "payment_intent_id", "op_uuid", "created_at", "updated_at"},
		"accountUsersFields_20bcd5c":      {"id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"},
	},
	Tests: map[string]map[string]string{
		"TestPaymentStripe_CURD": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT \"user\".\"login_frozen\" FROM \"users\" AS \"user\" WHERE ((\"user\".id IN (SELECT user_id FROM namespaces WHERE uuid = 'test-user-uuid' AND namespace_type = 'user' AND deleted_at IS NULL) OR (\"user\".uuid = 'test-user-uuid' AND NOT EXISTS (SELECT 1 FROM namespaces WHERE uuid = 'test-user-uuid')))) AND \"user\".\"deleted_at\" IS NULL FOR UPDATE","columns":["login_frozen"]},
{"sql_ref":"selectAccountStatements_187ef4c","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"INSERT INTO \"payment_stripes\" (\"id\", \"client_reference_id\", \"user_uuid\", \"amount_total\", \"currency\", \"session_id\", \"session_status\", \"payment_status\", \"session_created_at\", \"session_completed_at\", \"session_expires_at\", \"customer_email\", \"customer_name\", \"mode\", \"live_mode\", \"payment_intent_id\", \"op_uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ab45912c-d652-51b5-a7dd-771ff02413de', 'test-user-uuid', 1000, 'usd', 'test-session-id', DEFAULT, DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"session_status\", \"payment_status\", \"session_completed_at\", \"session_expires_at\", \"customer_email\", \"customer_name\", \"mode\", \"live_mode\", \"payment_intent_id\", \"op_uuid\", \"created_at\", \"updated_at\"","columns":["id","session_status","payment_status","session_completed_at","session_expires_at","customer_email","customer_name","mode","live_mode","payment_intent_id","op_uuid","created_at","updated_at"],"rows":[[1,null,null,null,null,null,null,null,null,null,"",{"time":"2026-11-04T17:38:18.561775Z"},{"time":"2026-11-04T17:38:18.561775Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"payment_stripe\".\"id\", \"payment_stripe\".\"client_reference_id\", \"payment_stripe\".\"user_uuid\", \"payment_stripe\".\"amount_total\", \"payment_stripe\".\"currency\", \"payment_stripe\".\"session_id\", \"payment_stripe\".\"session_status\", \"payment_stripe\".\"payment_status\", \"payment_stripe\".\"session_created_at\", \"payment_stripe\".\"session_completed_at\", \"payment_stripe\".\"session_expires_at\", \"payment_stripe\".\"customer_email\", \"payment_stripe\".\"customer_name\", \"payment_stripe\".\"mode\", \"payment_stripe\".\"live_mode\", \"payment_stripe\".\"payment_intent_id\", \"payment_stripe\".\"op_uuid\", \"payment_stripe\".\"created_at\", \"payment_stripe\".\"updated_at\" FROM \"payment_stripes\" AS \"payment_stripe\" WHERE (id = 1)","rows":[[1,"ab45912c-d652-51b5-a7dd-771ff02413de","test-user-uuid",1000,"usd","test-session-id",null,null,{"time":"2026-11-04T17:38:18.562565Z"},null,null,null,null,null,null,null,"",{"time":"2026-11-04T17:38:18.561775Z"},{"time":"2026-11-04T17:38:18.561775Z"}]],"columns_ref":"paymentStripesFields_4bdb771"},
{"sql":"SELECT \"payment_stripe\".\"id\", \"payment_stripe\".\"client_reference_id\", \"payment_stripe\".\"user_uuid\", \"payment_stripe\".\"amount_total\", \"payment_stripe\".\"currency\", \"payment_stripe\".\"session_id\", \"payment_stripe\".\"session_status\", \"payment_stripe\".\"payment_status\", \"payment_stripe\".\"session_created_at\", \"payment_stripe\".\"session_completed_at\", \"payment_stripe\".\"session_expires_at\", \"payment_stripe\".\"customer_email\", \"payment_stripe\".\"customer_name\", \"payment_stripe\".\"mode\", \"payment_stripe\".\"live_mode\", \"payment_stripe\".\"payment_intent_id\", \"payment_stripe\".\"op_uuid\", \"payment_stripe\".\"created_at\", \"payment_stripe\".\"updated_at\" FROM \"payment_stripes\" AS \"payment_stripe\" WHERE (session_id = 'test-session-id')","rows":[[1,"ab45912c-d652-51b5-a7dd-771ff02413de","test-user-uuid",1000,"usd","test-session-id",null,null,{"time":"2026-11-04T17:38:18.562565Z"},null,null,null,null,null,null,null,"",{"time":"2026-11-04T17:38:18.561775Z"},{"time":"2026-11-04T17:38:18.561775Z"}]],"columns_ref":"paymentStripesFields_4bdb771"},
{"tx":"begin"},
{"sql_ref":"selectAccountStatements_187ef4c","columns_ref":"accountStatementsFields_8d5934b"},
{"sql_ref":"selectAccountUsers_e0584ae","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'test-user-uuid', 0, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns":["id","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[89,{"float":0},null,null]]},
{"rows":[[89,"test-user-uuid",{"float":0},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_e0584ae","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'test-user-uuid') FOR UPDATE","rows":[[89,"test-user-uuid",{"float":0},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"update account_users set cash_balance=cash_balance + 1000 where user_uuid='test-user-uuid'","affected":1},
{"rows":[[89,"test-user-uuid",{"float":0},{"float":1000},{"float":0},null,null]],"sql_ref":"selectAccountUsers_e0584ae","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'ab45912c-d652-51b5-a7dd-771ff02413de', 'test-user-uuid', 1000, 3, 'e85f9b2d-0373-5631-a987-68041f62adb5', '{{timestamp}}', '', '{{timestamp}}', 0, '', 0, 0, '', '', 0, '{{timestamp}}', 0, '', 'usd', 'cash_balance', 1000, FALSE, 1000, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","columns":["id","quota","sub_bill_id","api_key","token_id","purpose","purpose_desc","data_type","resolution","duration","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","balance_value_prev","token_plan_period_id","recorded_at_unix"],"rows":[[97,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]]},
{"sql":"UPDATE \"payment_stripes\" AS \"payment_stripe\" SET \"client_reference_id\" = 'ab45912c-d652-51b5-a7dd-771ff02413de', \"user_uuid\" = 'test-user-uuid', \"amount_total\" = 1000, \"currency\" = 'usd', \"session_id\" = 'test-session-id', \"session_status\" = 'completed', \"payment_status\" = 'paid', \"session_created_at\" = '{{timestamp}}', \"session_completed_at\" = NULL, \"session_expires_at\" = NULL, \"customer_email\" = NULL, \"customer_name\" = NULL, \"mode\" = NULL, \"live_mode\" = NULL, \"payment_intent_id\" = NULL, \"op_uuid\" = 'e85f9b2d-0373-5631-a987-68041f62adb5', \"updated_at\" = '{{timestamp}}' WHERE (\"payment_stripe\".\"id\" = 1)","affected":1},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"payment_stripes\" AS \"payment_stripe\" WHERE (session_created_at >= '2000-01-01 00:00:00') AND (session_created_at <= '2099-12-31 23:59:59') AND (user_uuid = 'test-user-uuid')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT COALESCE(SUM(amount_total), 0) as total_amount FROM \"payment_stripes\" AS \"payment_stripe\" WHERE (session_created_at >= '2000-01-01 00:00:00') AND (session_created_at <= '2099-12-31 23:59:59') AND (user_uuid = 'test-user-uuid')","columns":["total_amount"],"rows":[[{"text":"1000"}]]},
{"sql":"SELECT \"payment_stripe\".\"id\", \"payment_stripe\".\"client_reference_id\", \"payment_stripe\".\"user_uuid\", \"payment_stripe\".\"amount_total\", \"payment_stripe\".\"currency\", \"payment_stripe\".\"session_id\", \"payment_stripe\".\"session_status\", \"payment_stripe\".\"payment_status\", \"payment_stripe\".\"session_created_at\", \"payment_stripe\".\"session_completed_at\", \"payment_stripe\".\"session_expires_at\", \"payment_stripe\".\"customer_email\", \"payment_stripe\".\"customer_name\", \"payment_stripe\".\"mode\", \"payment_stripe\".\"live_mode\", \"payment_stripe\".\"payment_intent_id\", \"payment_stripe\".\"op_uuid\", \"payment_stripe\".\"created_at\", \"payment_stripe\".\"updated_at\" FROM \"payment_stripes\" AS \"payment_stripe\" WHERE (session_created_at >= '2000-01-01 00:00:00') AND (session_created_at <= '2099-12-31 23:59:59') AND (user_uuid = 'test-user-uuid') ORDER BY \"id\" DESC LIMIT 10","rows":[[1,"ab45912c-d652-51b5-a7dd-771ff02413de","test-user-uuid",1000,"usd","test-session-id","completed","paid",{"time":"2026-11-04T17:38:18.562565Z"},null,null,null,null,null,null,null,"e85f9b2d-0373-5631-a987-68041f62adb5",{"time":"2026-11-04T17:38:18.561775Z"},{"time":"2026-11-04T17:38:18.569753Z"}]],"columns_ref":"paymentStripesFields_4bdb771"}
]`,
		},
	},
})
