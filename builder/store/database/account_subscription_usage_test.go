package database_test

import (
	"context"
	"regexp"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestUpdateSubscriptionUsageCalendarBoundaries requires the processing month to roll over at midnight.
func TestUpdateSubscriptionUsageCalendarBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name               string
		before             time.Time
		oldMonth, newMonth string
	}{
		{"month", time.Date(2026, time.November, 30, 23, 59, 59, 999999999, time.Local), "2026-11", "2026-12"},
		{"year", time.Date(2026, time.December, 31, 23, 59, 59, 999999999, time.Local), "2026-12", "2027-01"},
		{"leap month", time.Date(2028, time.February, 29, 23, 59, 59, 999999999, time.Local), "2028-02", "2028-03"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(time.Until(tc.before))
				db, mock := newMockStoreDB(t)
				assertMonth := func(month string) {
					mock.ExpectBegin()
					// Match the complete lookup, including all billing dimensions and the expected month.
					query := `SELECT "account_subscription_usage"."id", "account_subscription_usage"."user_uuid", "account_subscription_usage"."resource_id", "account_subscription_usage"."resource_name", "account_subscription_usage"."customer_id", "account_subscription_usage"."used", "account_subscription_usage"."quota", "account_subscription_usage"."bill_id", "account_subscription_usage"."bill_month", "account_subscription_usage"."value_type", "account_subscription_usage"."sku_type", "account_subscription_usage"."created_at", "account_subscription_usage"."updated_at" FROM "account_subscription_usages" AS "account_subscription_usage" WHERE (bill_month = '` + month + `') AND (user_uuid = 'calendar-user') AND (resource_id = 'calendar-resource') AND (resource_name = '') AND (customer_id = '') AND (sku_type = 1) AND (value_type = 1)`
					mock.ExpectQuery("^" + regexp.QuoteMeta(query) + "$").WithoutArgs().WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "resource_id", "resource_name", "customer_id", "used", "bill_month", "value_type", "sku_type"}).AddRow(1, "calendar-user", "calendar-resource", "", "", float64(2), month, 1, 1)).RowsWillBeClosed()
					mock.ExpectExec(`^UPDATE "account_subscription_usages" AS "account_subscription_usage" SET .*"used" = 5,.*"bill_month" = '` + regexp.QuoteMeta(month) + `'.*WHERE \("account_subscription_usage"\."id" = 1\)$`).WithoutArgs().WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectCommit()
					err := db.Core.RunInTx(t.Context(), nil, func(ctx context.Context, tx bun.Tx) error {
						return database.UpdateSubscriptionUsage(ctx, tx, database.AccountStatement{UserUUID: "calendar-user", ResourceID: "calendar-resource", Value: 3, ValueType: types.TokenNumberType}, types.SKUCSGHub)
					})
					require.NoError(t, err)
				}
				assertMonth(tc.oldMonth)
				time.Sleep(time.Nanosecond)
				assertMonth(tc.newMonth)
			})
		})
	}
}

// TestAccountSubscriptionUsageStore_CURD keeps its processing month fixed without wall-clock waits.
func TestAccountSubscriptionUsageStore_CURD(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2026, time.November, 15, 12, 0, 0, 0, time.Local)))
		phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
		db := newFixtureStoreDB(t, sqlFixturesAccountSubscriptionUsage)

		ctx := context.TODO()

		stStore := database.NewAccountStatementStoreWithDB(db)
		usageStore := database.NewAccountSubscriptionUsageWithDB(db)
		userStore := database.NewAccountUserStoreWithDB(db)

		acctUser := database.AccountUser{
			UserUUID:    "user1",
			Balance:     float64(200),
			CashBalance: float64(200),
		}
		err := userStore.Create(ctx, acctUser)
		require.Nil(t, err)

		// Subscription usage is only tracked for hardware compute scenes (see
		// utils.IsNeedCheckUserSubscription); starship/serverless statements no
		// longer create usage records. Hardware scenes also run bill resource
		// extraction, which requires a numeric ResourceID backed by an existing
		// SpaceResource.
		sr := &database.SpaceResource{
			Name:      "test-resource",
			Resources: `{"gpu": {"num": "1", "type": "A10"}}`,
			ClusterID: "test-cluster",
		}
		_, err = db.Core.NewInsert().Model(sr).Exec(ctx, sr)
		require.Nil(t, err)
		resourceID := strconv.FormatInt(sr.ID, 10)

		eventUUID := phase4UUID()
		statement := database.AccountStatement{
			EventUUID:  eventUUID,
			UserUUID:   "user1",
			Value:      0,
			Scene:      types.SceneSpace,
			ValueType:  types.TokenNumberType,
			Quota:      1000,
			SubBillID:  1,
			ResourceID: resourceID,
		}

		err = stStore.Create(ctx, statement, types.AcctStatementExtra{})
		require.Nil(t, err)

		res, err := usageStore.GetByBillID(ctx, statement.SubBillID, statement.UserUUID, types.SKUCSGHub)
		require.Nil(t, err)
		require.Equal(t, 1, len(res))

		eventUUID = phase4UUID()
		statement = database.AccountStatement{
			EventUUID:    eventUUID,
			UserUUID:     "user1",
			Scene:        types.SceneSpace,
			Value:        0,
			ValueType:    types.TokenNumberType,
			Quota:        1000,
			SubBillID:    -1,
			ResourceID:   resourceID,
			ResourceName: "res1",
			CustomerID:   "cus1",
		}
		err = stStore.Create(ctx, statement, types.AcctStatementExtra{})
		require.Nil(t, err)

		res, err = usageStore.GetByBillMonth(ctx, time.Now().Format("2006-01"), statement.UserUUID, types.SKUCSGHub)
		require.Nil(t, err)
		require.Equal(t, 1, len(res))
		require.Equal(t, statement.ResourceID, res[0].ResourceID)
	})
}

func TestAccountSubscriptionUsageStore_Create(t *testing.T) {
	db := newFixtureStoreDB(t, sqlFixturesAccountSubscriptionUsage)
	ctx := context.TODO()

	usageStore := database.NewAccountSubscriptionUsageWithDB(db)

	input := &database.AccountSubscriptionUsage{
		UserUUID:     "test-user",
		ResourceID:   "rid",
		ResourceName: "rname",
		CustomerID:   "cid",
		Used:         1,
		Quota:        10,
	}

	res, err := usageStore.Create(ctx, input)
	require.Nil(t, err)
	require.NotNil(t, res)
}

// sqlFixturesAccountSubscriptionUsage shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountSubscriptionUsage = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAccountUsers_ea70bd0":   `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'user1') FOR UPDATE`,
		"selectSpaceResources_03588ea": `SELECT "space_resource"."id", "space_resource"."name", "space_resource"."resources", "space_resource"."cluster_id", "space_resource"."scenarios", "space_resource"."created_at", "space_resource"."updated_at" FROM "space_resources" AS "space_resource" WHERE ("space_resource"."id" = 3)`,
	},
	Columns: map[string][]string{
		"accountStatementsFields_8d5934b":         {"id", "event_uuid", "user_uuid", "value", "scene", "op_uid", "created_at", "customer_id", "event_date", "price", "price_unit", "consumption", "value_type", "resource_id", "resource_name", "sku_id", "recorded_at", "sku_unit", "sku_unit_type", "sku_price_currency", "balance_type", "balance_value", "is_cancel", "event_value", "quota", "sub_bill_id", "discount", "regular_value", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
		"accountStatementsFields_42aa69e":         {"id", "op_uid", "created_at", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
		"accountSubscriptionUsagesFields_251357f": {"id", "user_uuid", "resource_id", "resource_name", "customer_id", "used", "quota", "bill_id", "bill_month", "value_type", "sku_type", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAccountSubscriptionUsageStore_CURD": {
			"default": `[
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'user1', 200, 200, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns":["id","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[84,{"float":0},null,null]]},
{"sql":"INSERT INTO \"space_resources\" (\"id\", \"name\", \"resources\", \"cluster_id\", \"scenarios\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-resource', '{\"gpu\": {\"num\": \"1\", \"type\": \"A10\"}}', 'test-cluster', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"scenarios\", \"created_at\", \"updated_at\"","columns":["id","scenarios","created_at","updated_at"],"rows":[[3,0,{"time":"2026-11-04T17:38:11.060562Z"},{"time":"2026-11-04T17:38:11.060562Z"}]]},
{"tx":"begin"},
{"columns":["id","user_uuid","balance","cash_balance","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[84,"user1",{"float":200},{"float":200},{"float":0},null,null]],"sql_ref":"selectAccountUsers_ea70bd0"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = 'bb0ad8a8-b8a6-5312-993e-95a4acb39e27')","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\") VALUES (DEFAULT, 'bb0ad8a8-b8a6-5312-993e-95a4acb39e27', 'user1', 0, 11, DEFAULT, DEFAULT, '', '0001-01-01 00:00:00+00:00', 0, '', 0, 1, '3', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, 1000, 1, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"created_at\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\"","rows":[[91,null,{"time":"2026-11-04T17:38:11.060562Z"},"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_42aa69e"},
{"columns":["id","name","resources","cluster_id","scenarios","created_at","updated_at"],"rows":[[3,"test-resource","{\"gpu\": {\"num\": \"1\", \"type\": \"A10\"}}","test-cluster",0,{"time":"2026-11-04T17:38:11.060562Z"},{"time":"2026-11-04T17:38:11.060562Z"}]],"sql_ref":"selectSpaceResources_03588ea"},
{"sql":"SELECT \"account_subscription_usage\".\"id\", \"account_subscription_usage\".\"user_uuid\", \"account_subscription_usage\".\"resource_id\", \"account_subscription_usage\".\"resource_name\", \"account_subscription_usage\".\"customer_id\", \"account_subscription_usage\".\"used\", \"account_subscription_usage\".\"quota\", \"account_subscription_usage\".\"bill_id\", \"account_subscription_usage\".\"bill_month\", \"account_subscription_usage\".\"value_type\", \"account_subscription_usage\".\"sku_type\", \"account_subscription_usage\".\"created_at\", \"account_subscription_usage\".\"updated_at\" FROM \"account_subscription_usages\" AS \"account_subscription_usage\" WHERE (bill_id = 1) AND (user_uuid = 'user1') AND (resource_id = '3') AND (resource_name = '') AND (customer_id = '') AND (sku_type = 1) AND (value_type = 1)","columns_ref":"accountSubscriptionUsagesFields_251357f"},
{"sql":"INSERT INTO \"account_subscription_usages\" (\"id\", \"user_uuid\", \"resource_id\", \"resource_name\", \"customer_id\", \"used\", \"quota\", \"bill_id\", \"bill_month\", \"value_type\", \"sku_type\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user1', '3', '', '', 0, 1000, 1, DEFAULT, 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"bill_month\", \"created_at\", \"updated_at\"","columns":["id","bill_month","created_at","updated_at"],"rows":[[8,null,{"time":"2026-11-04T17:38:11.060562Z"},{"time":"2026-11-04T17:38:11.060562Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_subscription_usage\".\"id\", \"account_subscription_usage\".\"user_uuid\", \"account_subscription_usage\".\"resource_id\", \"account_subscription_usage\".\"resource_name\", \"account_subscription_usage\".\"customer_id\", \"account_subscription_usage\".\"used\", \"account_subscription_usage\".\"quota\", \"account_subscription_usage\".\"bill_id\", \"account_subscription_usage\".\"bill_month\", \"account_subscription_usage\".\"value_type\", \"account_subscription_usage\".\"sku_type\", \"account_subscription_usage\".\"created_at\", \"account_subscription_usage\".\"updated_at\" FROM \"account_subscription_usages\" AS \"account_subscription_usage\" WHERE (bill_id = 1 AND user_uuid = 'user1' AND sku_type = 1)","rows":[[8,"user1","3","","",{"float":0},{"float":1000},1,null,1,1,{"time":"2026-11-04T17:38:11.060562Z"},{"time":"2026-11-04T17:38:11.060562Z"}]],"columns_ref":"accountSubscriptionUsagesFields_251357f"},
{"tx":"begin"},
{"columns":["id","user_uuid","balance","cash_balance","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[84,"user1",{"float":200},{"float":200},{"float":0},null,null]],"sql_ref":"selectAccountUsers_ea70bd0"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = 'edbd8f20-e9e3-5c58-bdfb-f351c9d2a10e')","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\") VALUES (DEFAULT, 'edbd8f20-e9e3-5c58-bdfb-f351c9d2a10e', 'user1', 0, 11, DEFAULT, DEFAULT, 'cus1', '0001-01-01 00:00:00+00:00', 0, '', 0, 1, '3', 'res1', 0, '0001-01-01 00:00:00+00:00', 0, '', '', '', 0, FALSE, 0, 1000, -1, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"created_at\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\"","rows":[[92,null,{"time":"2026-11-04T17:38:11.060562Z"},"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]],"columns_ref":"accountStatementsFields_42aa69e"},
{"columns":["id","name","resources","cluster_id","scenarios","created_at","updated_at"],"rows":[[3,"test-resource","{\"gpu\": {\"num\": \"1\", \"type\": \"A10\"}}","test-cluster",0,{"time":"2026-11-04T17:38:11.060562Z"},{"time":"2026-11-04T17:38:11.060562Z"}]],"sql_ref":"selectSpaceResources_03588ea"},
{"sql":"SELECT \"account_subscription_usage\".\"id\", \"account_subscription_usage\".\"user_uuid\", \"account_subscription_usage\".\"resource_id\", \"account_subscription_usage\".\"resource_name\", \"account_subscription_usage\".\"customer_id\", \"account_subscription_usage\".\"used\", \"account_subscription_usage\".\"quota\", \"account_subscription_usage\".\"bill_id\", \"account_subscription_usage\".\"bill_month\", \"account_subscription_usage\".\"value_type\", \"account_subscription_usage\".\"sku_type\", \"account_subscription_usage\".\"created_at\", \"account_subscription_usage\".\"updated_at\" FROM \"account_subscription_usages\" AS \"account_subscription_usage\" WHERE (bill_month = '2026-11') AND (user_uuid = 'user1') AND (resource_id = '3') AND (resource_name = 'res1') AND (customer_id = 'cus1') AND (sku_type = 1) AND (value_type = 1)","columns_ref":"accountSubscriptionUsagesFields_251357f"},
{"sql":"INSERT INTO \"account_subscription_usages\" (\"id\", \"user_uuid\", \"resource_id\", \"resource_name\", \"customer_id\", \"used\", \"quota\", \"bill_id\", \"bill_month\", \"value_type\", \"sku_type\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user1', '3', 'res1', 'cus1', 0, 1000, DEFAULT, '2026-11', 1, 1, DEFAULT, DEFAULT) RETURNING \"id\", \"bill_id\", \"created_at\", \"updated_at\"","columns":["id","bill_id","created_at","updated_at"],"rows":[[9,null,{"time":"2026-11-04T17:38:11.060562Z"},{"time":"2026-11-04T17:38:11.060562Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_subscription_usage\".\"id\", \"account_subscription_usage\".\"user_uuid\", \"account_subscription_usage\".\"resource_id\", \"account_subscription_usage\".\"resource_name\", \"account_subscription_usage\".\"customer_id\", \"account_subscription_usage\".\"used\", \"account_subscription_usage\".\"quota\", \"account_subscription_usage\".\"bill_id\", \"account_subscription_usage\".\"bill_month\", \"account_subscription_usage\".\"value_type\", \"account_subscription_usage\".\"sku_type\", \"account_subscription_usage\".\"created_at\", \"account_subscription_usage\".\"updated_at\" FROM \"account_subscription_usages\" AS \"account_subscription_usage\" WHERE (bill_month = '2026-11' AND user_uuid = 'user1' AND sku_type = 1)","rows":[[9,"user1","3","res1","cus1",{"float":0},{"float":1000},null,"2026-11",1,1,{"time":"2026-11-04T17:38:11.060562Z"},{"time":"2026-11-04T17:38:11.060562Z"}]],"columns_ref":"accountSubscriptionUsagesFields_251357f"}
]`,
		},
		"TestAccountSubscriptionUsageStore_Create": {
			"default": `[
{"sql":"INSERT INTO \"account_subscription_usages\" (\"id\", \"user_uuid\", \"resource_id\", \"resource_name\", \"customer_id\", \"used\", \"quota\", \"bill_id\", \"bill_month\", \"value_type\", \"sku_type\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-user', 'rid', 'rname', 'cid', 1, 10, DEFAULT, DEFAULT, 0, 0, DEFAULT, DEFAULT) RETURNING \"id\", \"bill_id\", \"bill_month\", \"created_at\", \"updated_at\"","columns":["id","bill_id","bill_month","created_at","updated_at"],"rows":[[1,null,null,{"time":"2026-11-04T17:18:38.008595Z"},{"time":"2026-11-04T17:18:38.008595Z"}]]}
]`,
		},
	},
})
