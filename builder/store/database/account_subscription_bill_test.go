package database_test

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAccountSubscriptionBillStore_CURD(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountSubscriptionBill)

	ctx := context.TODO()

	reqSkuType := types.SKUStarship
	reqSkuUnitType := types.UnitMonth
	userName := "user1"
	resourceID1 := "resource1"
	userUUID := "user-uuid"

	price1 := database.AccountPrice{
		SkuType:     reqSkuType,
		SkuPrice:    int64(100),
		SkuUnit:     int64(1),
		ResourceID:  resourceID1,
		SkuUnitType: reqSkuUnitType,
		SkuKind:     types.SKUTimeSpan,
	}

	priceStore := database.NewAccountPriceStoreWithDB(db)
	priceRes1, err := priceStore.Create(ctx, price1)
	require.Nil(t, err)

	acctUser := database.AccountUser{
		UserUUID:    userUUID,
		Balance:     float64(200),
		CashBalance: float64(200),
	}
	userStore := database.NewAccountUserStoreWithDB(db)
	err = userStore.Create(ctx, acctUser)
	require.Nil(t, err)

	subStore := database.NewAccountSubscriptionWithDB(db)

	eventUUID := phase4UUID()

	createQeq := &types.SubscriptionUpdateReq{
		CurrentUser: userName,
		UserUUID:    userUUID,
		SkuType:     reqSkuType,
		ResourceID:  resourceID1,
		SkuUnitType: reqSkuUnitType,
		EventUUID:   eventUUID,
	}

	sub, _, err := subStore.CreateOrUpdate(ctx, createQeq)
	require.Nil(t, err)
	require.Equal(t, sub.PriceID, priceRes1.ID)
	require.Equal(t, sub.ResourceID, createQeq.ResourceID)
	require.Equal(t, sub.NextPriceID, priceRes1.ID)
	require.Equal(t, sub.NextResourceID, createQeq.ResourceID)
	require.Equal(t, sub.UserUUID, userUUID)
	require.Equal(t, sub.AmountPaidTotal, float64(price1.SkuPrice))
	require.Equal(t, sub.Status, types.SubscriptionStatusActive)

	billStore := database.NewAccountSubscriptionBillWithDB(db)
	bill, err := billStore.GetByID(ctx, sub.LastBillID)
	require.Nil(t, err)
	require.Equal(t, bill.SubID, sub.ID)

	req := &types.SubscriptionBillListReq{
		CurrentUser:   userName,
		UserUUID:      userUUID,
		QueryUserUUID: userUUID,
		Status:        types.BillingStatusPaid,
		Per:           10,
		Page:          1,
		StartTime:     time.Now().AddDate(0, 0, -1).Format("2006-01-02T15:04:05Z"),
		EndTime:       time.Now().AddDate(0, 0, 1).Format("2006-01-02T15:04:05Z"),
	}

	res, err := billStore.List(ctx, req)
	require.Nil(t, err)
	require.Equal(t, len(res.Data), 1)
	require.Equal(t, res.Total, 1)
}

// TestAccountSubscriptionBillStore_GetPaidByUserAt pins that the effective
// paid bill covering an event time is selected by user and sku type. Scheduled
// changes must not take effect early, while immediate upgrades split the
// current period at their creation time.
func TestAccountSubscriptionBillStore_GetPaidByUserAt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	at := time.Date(2026, 2, 15, 12, 0, 0, 0, time.UTC)
	eventTimeSQL := regexp.QuoteMeta(at.Format("2006-01-02 15:04:05-07:00"))
	query := `^SELECT .* FROM "account_subscription_bills" AS "account_subscription_bill" ` +
		`WHERE \(user_uuid = 'user-uuid'\) AND \(sku_type = 1\) AND \(status = 'paid'\) ` +
		`AND \(reason != 'subscription_downgrade'\) ` +
		`AND \(\(reason != 'subscription_upgrade' OR \(amount_paid > 0 AND created_at <= '` + eventTimeSQL + `'\)\)\) ` +
		`AND \(period_start <= .*?\) AND \(period_end > .*?\) ` +
		`ORDER BY "id" desc LIMIT 1$`

	t.Run("returns the covering bill", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(query).
			WithoutArgs().
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "sub_id", "user_uuid", "sku_type", "status",
				"period_start", "period_end", "price_id", "discount",
			}).AddRow(
				111, 9, "user-uuid", types.SKUCSGHub, types.BillingStatusPaid,
				at.Add(-24*time.Hour), at.Add(24*time.Hour), 50, .9,
			))

		bill, err := database.NewAccountSubscriptionBillWithDB(db).
			GetPaidByUserAt(ctx, "user-uuid", types.SKUCSGHub, at)
		require.NoError(t, err)
		require.Equal(t, int64(111), bill.ID)
		require.Equal(t, int64(9), bill.SubID)
		require.Equal(t, int64(50), bill.PriceID)
		require.Equal(t, .9, bill.Discount)
	})

	t.Run("no period covers the event time", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(query).
			WithoutArgs().
			WillReturnRows(sqlmock.NewRows([]string{"id"}))

		bill, err := database.NewAccountSubscriptionBillWithDB(db).
			GetPaidByUserAt(ctx, "user-uuid", types.SKUCSGHub, at)
		require.Nil(t, bill)
		require.True(t, errors.Is(err, sql.ErrNoRows))
	})

	t.Run("scheduled downgrade does not replace the current bill", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		// The higher-ID downgrade bill has the same stored period but is only
		// effective from the next renewal. The query excludes it and returns
		// the original bill and price for an event in the current period.
		mock.ExpectQuery(query).
			WithoutArgs().
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "sub_id", "user_uuid", "sku_type", "status", "reason",
				"period_start", "period_end", "price_id", "discount",
			}).AddRow(
				111, 9, "user-uuid", types.SKUCSGHub, types.BillingStatusPaid,
				types.BillingReasonSubscriptionCycle,
				at.Add(-24*time.Hour), at.Add(24*time.Hour), 50, .9,
			))

		bill, err := database.NewAccountSubscriptionBillWithDB(db).
			GetPaidByUserAt(ctx, "user-uuid", types.SKUCSGHub, at)
		require.NoError(t, err)
		require.Equal(t, int64(111), bill.ID)
		require.Equal(t, types.BillingReasonSubscriptionCycle, bill.Reason)
		require.Equal(t, int64(50), bill.PriceID)
	})

	t.Run("delayed usage before immediate upgrade keeps the old bill", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(query).
			WithoutArgs().
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "sub_id", "user_uuid", "sku_type", "status", "reason",
				"amount_paid", "period_start", "period_end", "price_id", "discount",
			}).AddRow(
				111, 9, "user-uuid", types.SKUCSGHub, types.BillingStatusPaid,
				types.BillingReasonSubscriptionCycle,
				100.0, at.Add(-24*time.Hour), at.Add(24*time.Hour), 50, .9,
			))

		// The newer upgrade bill was created after the event time, so it is
		// ineligible even though its billing period overlaps this event.
		bill, err := database.NewAccountSubscriptionBillWithDB(db).
			GetPaidByUserAt(ctx, "user-uuid", types.SKUCSGHub, at)
		require.NoError(t, err)
		require.Equal(t, int64(111), bill.ID)
		require.Equal(t, int64(50), bill.PriceID)
		require.Equal(t, .9, bill.Discount)
	})

	t.Run("delayed usage after immediate upgrade uses the upgraded bill", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(query).
			WithoutArgs().
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "sub_id", "user_uuid", "sku_type", "status", "reason",
				"amount_paid", "created_at", "period_start", "period_end", "price_id", "discount",
			}).AddRow(
				222, 9, "user-uuid", types.SKUCSGHub, types.BillingStatusPaid,
				types.BillingReasionSubscriptionUpgrade,
				20.0, at.Add(-time.Hour), at.Add(-24*time.Hour), at.Add(24*time.Hour), 60, .7,
			))

		bill, err := database.NewAccountSubscriptionBillWithDB(db).
			GetPaidByUserAt(ctx, "user-uuid", types.SKUCSGHub, at)
		require.NoError(t, err)
		require.Equal(t, int64(222), bill.ID)
		require.Equal(t, int64(60), bill.PriceID)
		require.Equal(t, .7, bill.Discount)
	})

	t.Run("zero-fee same-price switch waits for renewal", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(query).
			WithoutArgs().
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "sub_id", "user_uuid", "sku_type", "status", "reason",
				"amount_paid", "period_start", "period_end", "price_id", "discount",
			}).AddRow(
				111, 9, "user-uuid", types.SKUCSGHub, types.BillingStatusPaid,
				types.BillingReasonSubscriptionCycle,
				100.0, at.Add(-24*time.Hour), at.Add(24*time.Hour), 50, .9,
			))

		// A newer Upgrade row with amount_paid=0 is deliberately absent from
		// the result because updateInUseSubscription did not switch LastBillID.
		bill, err := database.NewAccountSubscriptionBillWithDB(db).
			GetPaidByUserAt(ctx, "user-uuid", types.SKUCSGHub, at)
		require.NoError(t, err)
		require.Equal(t, int64(111), bill.ID)
		require.Equal(t, int64(50), bill.PriceID)
		require.Equal(t, .9, bill.Discount)
	})
}

// sqlFixturesAccountSubscriptionBill shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountSubscriptionBill = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Columns: map[string][]string{
		"accountSubscriptionBillsFields_d2d8e72": {"id", "sub_id", "event_uuid", "user_uuid", "amount_paid", "status", "reason", "period_start", "period_end", "price_id", "resource_id", "explain", "sku_type", "discount", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAccountSubscriptionBillStore_CURD": {
			"default": `[
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 2) AND (sku_kind = 2) AND (resource_id = 'resource1') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 100, 1, '', 'resource1', 'month', '', 2, '', 0, 0, 0, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"sku_status\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","sku_status","created_at","updated_at"],"rows":[[37,1,{"time":"2026-11-04T17:38:10.517759Z"},{"time":"2026-11-04T17:38:10.517759Z"}]]},
{"tx":"commit"},
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'user-uuid', 200, 200, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns":["id","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[62,{"float":0},null,null]]},
{"tx":"begin"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 2) AND (sku_kind = 2) AND (resource_id = 'resource1') AND (sku_unit_type = 'month') ORDER BY \"created_at\" desc LIMIT 1","columns":["id","sku_type","sku_price","sku_unit","sku_desc","resource_id","sku_unit_type","sku_price_currency","sku_kind","quota","sku_price_id","discount","use_limit_price","resolution","sku_status","sku_cached_price","created_at","updated_at"],"rows":[[37,2,100,1,"","resource1","month","",2,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:10.517759Z"},{"time":"2026-11-04T17:38:10.517759Z"}]]},
{"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = 'user-uuid') AND (sku_type = 2)","columns":["id","user_uuid","sku_type","price_id","resource_id","status","action_user","start_at","end_at","last_bill_id","last_period_start","last_period_end","amount_paid_total","amount_paid_count","next_price_id","next_resource_id","created_at","updated_at"]},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'user-uuid')","columns":["id","user_uuid","balance","cash_balance","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[62,"user-uuid",{"float":200},{"float":200},{"float":0},null,null]]},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'user-uuid') FOR UPDATE","columns":["id","user_uuid","balance","cash_balance","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[62,"user-uuid",{"float":200},{"float":200},{"float":0},null,null]]},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = 'f422a905-4c78-5902-a346-338aa5414263')","columns":["id","event_uuid","user_uuid","value","scene","op_uid","created_at","customer_id","event_date","price","price_unit","consumption","value_type","resource_id","resource_name","sku_id","recorded_at","sku_unit","sku_unit_type","sku_price_currency","balance_type","balance_value","is_cancel","event_value","quota","sub_bill_id","discount","regular_value","prompt_token","prompt_cached_token","completion_token","reasoning_token","api_key","token_id","purpose","purpose_desc","data_type","resolution","duration","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","balance_value_prev","token_plan_period_id","recorded_at_unix"]},
{"sql":"update account_users set cash_balance=cash_balance + -100 where user_uuid='user-uuid'","affected":1},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'f422a905-4c78-5902-a346-338aa5414263', 'user-uuid', -100, 4, DEFAULT, '{{timestamp}}', 'resource1', '{{timestamp}}', 100, '', 0, 0, 'resource1', '', 37, '{{timestamp}}', 1, 'month', '', 'cash_balance', 100, FALSE, -100, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 200, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","columns":["id","op_uid","quota","sub_bill_id","api_key","token_id","purpose","purpose_desc","data_type","resolution","duration","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","token_plan_period_id","recorded_at_unix"],"rows":[[62,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null]]},
{"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-uuid', 2, 37, 'resource1', 'active', '', '{{timestamp}}', DEFAULT, 0, '{{timestamp}}', '{{timestamp}}', 100, 1, 37, 'resource1', DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"created_at\", \"updated_at\"","columns":["id","end_at","created_at","updated_at"],"rows":[[8,null,{"time":"2026-11-04T17:38:10.517759Z"},{"time":"2026-11-04T17:38:10.517759Z"}]]},
{"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 8, 'f422a905-4c78-5902-a346-338aa5414263', 'user-uuid', 100, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 37, 'resource1', DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"explain\", \"discount\", \"created_at\", \"updated_at\"","columns":["id","explain","discount","created_at","updated_at"],"rows":[[8,null,null,{"time":"2026-11-04T17:38:10.517759Z"},{"time":"2026-11-04T17:38:10.517759Z"}]]},
{"sql":"UPDATE \"account_subscriptions\" AS \"account_subscription\" SET \"user_uuid\" = 'user-uuid', \"sku_type\" = 2, \"price_id\" = 37, \"resource_id\" = 'resource1', \"status\" = 'active', \"action_user\" = '', \"start_at\" = '{{timestamp}}', \"end_at\" = NULL, \"last_bill_id\" = 8, \"last_period_start\" = '{{timestamp}}', \"last_period_end\" = '{{timestamp}}', \"amount_paid_total\" = 100, \"amount_paid_count\" = 1, \"next_price_id\" = 37, \"next_resource_id\" = 'resource1', \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription\".\"id\" = 8)","affected":1},
{"sql":"SELECT \"account_subscription_usage\".\"id\", \"account_subscription_usage\".\"user_uuid\", \"account_subscription_usage\".\"resource_id\", \"account_subscription_usage\".\"resource_name\", \"account_subscription_usage\".\"customer_id\", \"account_subscription_usage\".\"used\", \"account_subscription_usage\".\"quota\", \"account_subscription_usage\".\"savings\", \"account_subscription_usage\".\"bill_id\", \"account_subscription_usage\".\"bill_month\", \"account_subscription_usage\".\"value_type\", \"account_subscription_usage\".\"sku_type\", \"account_subscription_usage\".\"created_at\", \"account_subscription_usage\".\"updated_at\" FROM \"account_subscription_usages\" AS \"account_subscription_usage\" WHERE (bill_id = 0) AND (user_uuid = 'user-uuid') AND (sku_type = 2) AND (value_type = 1)","columns":["id","user_uuid","resource_id","resource_name","customer_id","used","quota","bill_id","bill_month","value_type","sku_type","created_at","updated_at"]},
{"sql":"INSERT INTO \"account_subscription_usages\" (\"id\", \"user_uuid\", \"resource_id\", \"resource_name\", \"customer_id\", \"used\", \"quota\", \"savings\", \"bill_id\", \"bill_month\", \"value_type\", \"sku_type\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-uuid', '', '', '', 0, 0, 0, 8, DEFAULT, 1, 2, DEFAULT, DEFAULT) RETURNING \"id\", \"bill_month\", \"created_at\", \"updated_at\"","columns":["id","bill_month","created_at","updated_at"],"rows":[[3,null,{"time":"2026-11-04T17:38:10.517759Z"},{"time":"2026-11-04T17:38:10.517759Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_subscription_bill\".\"id\", \"account_subscription_bill\".\"sub_id\", \"account_subscription_bill\".\"event_uuid\", \"account_subscription_bill\".\"user_uuid\", \"account_subscription_bill\".\"amount_paid\", \"account_subscription_bill\".\"status\", \"account_subscription_bill\".\"reason\", \"account_subscription_bill\".\"period_start\", \"account_subscription_bill\".\"period_end\", \"account_subscription_bill\".\"price_id\", \"account_subscription_bill\".\"resource_id\", \"account_subscription_bill\".\"explain\", \"account_subscription_bill\".\"sku_type\", \"account_subscription_bill\".\"discount\", \"account_subscription_bill\".\"created_at\", \"account_subscription_bill\".\"updated_at\" FROM \"account_subscription_bills\" AS \"account_subscription_bill\" WHERE (id = 8)","rows":[[8,8,"f422a905-4c78-5902-a346-338aa5414263","user-uuid",{"float":100},"paid","subscription_create",{"time":"2026-11-04T17:38:10.521217Z"},{"time":"2026-12-04T17:38:10Z"},37,"resource1",null,2,null,{"time":"2026-11-04T17:38:10.517759Z"},{"time":"2026-11-04T17:38:10.517759Z"}]],"columns_ref":"accountSubscriptionBillsFields_d2d8e72"},
{"sql":"SELECT count(*) FROM \"account_subscription_bills\" AS \"account_subscription_bill\" WHERE (created_at >= '{{timestamp}}') AND (created_at <= '{{timestamp}}') AND (user_uuid = 'user-uuid') AND (status = 'paid')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT COALESCE(SUM(amount_paid), 0) as paid_total_amount FROM \"account_subscription_bills\" AS \"account_subscription_bill\" WHERE (created_at >= '{{timestamp}}') AND (created_at <= '{{timestamp}}') AND (user_uuid = 'user-uuid') AND (status = 'paid')","columns":["paid_total_amount"],"rows":[[{"float":100}]]},
{"sql":"SELECT \"account_subscription_bill\".\"id\", \"account_subscription_bill\".\"sub_id\", \"account_subscription_bill\".\"event_uuid\", \"account_subscription_bill\".\"user_uuid\", \"account_subscription_bill\".\"amount_paid\", \"account_subscription_bill\".\"status\", \"account_subscription_bill\".\"reason\", \"account_subscription_bill\".\"period_start\", \"account_subscription_bill\".\"period_end\", \"account_subscription_bill\".\"price_id\", \"account_subscription_bill\".\"resource_id\", \"account_subscription_bill\".\"explain\", \"account_subscription_bill\".\"sku_type\", \"account_subscription_bill\".\"discount\", \"account_subscription_bill\".\"created_at\", \"account_subscription_bill\".\"updated_at\" FROM \"account_subscription_bills\" AS \"account_subscription_bill\" WHERE (created_at >= '{{timestamp}}') AND (created_at <= '{{timestamp}}') AND (user_uuid = 'user-uuid') AND (status = 'paid') ORDER BY \"id\" DESC LIMIT 10","rows":[[8,8,"f422a905-4c78-5902-a346-338aa5414263","user-uuid",{"float":100},"paid","subscription_create",{"time":"2026-11-04T17:38:10.521217Z"},{"time":"2026-12-04T17:38:10Z"},37,"resource1",null,2,null,{"time":"2026-11-04T17:38:10.517759Z"},{"time":"2026-11-04T17:38:10.517759Z"}]],"columns_ref":"accountSubscriptionBillsFields_d2d8e72"}
]`,
		},
	},
})
