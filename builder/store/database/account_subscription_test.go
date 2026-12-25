package database_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestAccountSubscriptionStore_CreateOrUpdate checks the subscription lifecycle under a fixed clock.
func TestAccountSubscriptionStore_CreateOrUpdate(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// Start the virtual clock at the fixture's subscription creation time.
		time.Sleep(time.Until(time.Date(2026, time.November, 5, 14, 3, 50, 302737000, time.UTC)))
		assertAccountSubscriptionCreateOrUpdate(t)
	})
}

// assertAccountSubscriptionCreateOrUpdate verifies the lifecycle and its exact SQL sequence.
func assertAccountSubscriptionCreateOrUpdate(t *testing.T) {
	t.Helper()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountSubscription)

	ctx := context.TODO()

	reqSkuType := types.SKUStarship
	reqSkuUnitType := types.UnitMonth

	userName := "user1"
	userUUID := "user-uuid"
	resourceID1 := "resource1"
	resourceID2 := "resource2"

	// add price
	priceStore := database.NewAccountPriceStoreWithDB(db)
	price1 := database.AccountPrice{
		SkuType:     reqSkuType,
		SkuPrice:    int64(100),
		SkuUnit:     int64(1),
		ResourceID:  resourceID1,
		SkuUnitType: reqSkuUnitType,
		SkuKind:     types.SKUTimeSpan,
	}
	priceRes1, err := priceStore.Create(ctx, price1)
	require.Nil(t, err)

	price2 := database.AccountPrice{
		SkuType:     reqSkuType,
		SkuPrice:    int64(200),
		SkuUnit:     int64(1),
		ResourceID:  resourceID2,
		SkuUnitType: reqSkuUnitType,
		SkuKind:     types.SKUTimeSpan,
	}
	priceRes2, err := priceStore.Create(ctx, price2)
	require.Nil(t, err)

	// set user balance
	userStore := database.NewAccountUserStoreWithDB(db)
	acctUser := database.AccountUser{
		UserUUID:    userUUID,
		Balance:     float64(200),
		CashBalance: float64(200),
	}
	err = userStore.Create(ctx, acctUser)
	require.Nil(t, err)

	// case 1: Create - new - sub
	subStore := database.NewAccountSubscriptionWithDB(db)
	eventUUID := fixtureUUID()
	createReq := &types.SubscriptionUpdateReq{
		CurrentUser: userName,
		UserUUID:    userUUID,
		SkuType:     reqSkuType,
		ResourceID:  resourceID1,
		SkuUnitType: reqSkuUnitType,
		EventUUID:   eventUUID,
	}
	sub1, issuedBill1, err := subStore.CreateOrUpdate(ctx, createReq)
	require.Nil(t, err)
	require.Equal(t, sub1.PriceID, priceRes1.ID)
	require.Equal(t, sub1.ResourceID, priceRes1.ResourceID)
	require.Equal(t, sub1.NextPriceID, priceRes1.ID)
	require.Equal(t, sub1.NextResourceID, priceRes1.ResourceID)
	require.Equal(t, sub1.UserUUID, userUUID)
	require.Equal(t, sub1.Status, types.SubscriptionStatusActive)
	// A new subscription returns the paid bill it issued.
	require.NotNil(t, issuedBill1)
	require.Equal(t, sub1.LastBillID, issuedBill1.ID)
	require.Equal(t, float64(price1.SkuPrice), issuedBill1.AmountPaid)
	require.Equal(t, types.BillingReasonSubscriptionCreate, issuedBill1.Reason)

	// check user balance after
	resUser, err := userStore.FindUserByID(ctx, userUUID)
	require.Nil(t, err)
	require.Equal(t, float64(200), resUser.Balance)
	require.Equal(t, float64(100), resUser.CashBalance)

	// check bill
	billStore := database.NewAccountSubscriptionBillWithDB(db)
	item, err := billStore.GetByID(ctx, sub1.LastBillID)
	require.Nil(t, err)
	require.Equal(t, float64(price1.SkuPrice), item.AmountPaid)
	require.Equal(t, item.UserUUID, userUUID)

	// check statement
	acctST := database.NewAccountStatementStoreWithDB(db)
	stmt, err := acctST.GetByEventID(ctx, eventUUID)
	require.Nil(t, err)
	require.Equal(t, float64(0-price1.SkuPrice), stmt.Value)

	// case 2: upgrade - exist - sub
	eventUUID = fixtureUUID()
	updateReq := &types.SubscriptionUpdateReq{
		CurrentUser: userName,
		UserUUID:    userUUID,
		SkuType:     reqSkuType,
		ResourceID:  resourceID2,
		SkuUnitType: reqSkuUnitType,
		EventUUID:   eventUUID,
	}
	sub2, issuedBill2, err := subStore.CreateOrUpdate(ctx, updateReq)
	require.Nil(t, err)
	require.Equal(t, sub2.PriceID, priceRes2.ID)
	require.Equal(t, sub2.ResourceID, priceRes2.ResourceID)
	require.Equal(t, sub2.NextPriceID, priceRes2.ID)
	require.Equal(t, sub2.NextResourceID, priceRes2.ResourceID)
	require.Equal(t, sub2.UserUUID, userUUID)
	require.Equal(t, sub2.Status, types.SubscriptionStatusActive)
	// An upgrade that charges the prorated difference returns that paid bill.
	require.NotNil(t, issuedBill2)
	require.Equal(t, sub2.LastBillID, issuedBill2.ID)
	require.Equal(t, float64(price2.SkuPrice-price1.SkuPrice), issuedBill2.AmountPaid)
	require.Equal(t, types.BillingReasionSubscriptionUpgrade, issuedBill2.Reason)

	// case 3: close exist sub
	eventUUID = fixtureUUID()
	closeReq := &types.SubscriptionUpdateReq{
		CurrentUser: userName,
		UserUUID:    userUUID,
		SkuType:     reqSkuType,
		ResourceID:  types.SubscriptionFree,
		SkuUnitType: reqSkuUnitType,
		EventUUID:   eventUUID,
	}
	sub3, issuedBill3, err := subStore.CreateOrUpdate(ctx, closeReq)
	require.Nil(t, err)
	require.Equal(t, sub3.PriceID, priceRes2.ID)
	require.Equal(t, sub3.ResourceID, priceRes2.ResourceID)
	require.Equal(t, sub3.Status, types.SubscriptionStatusClosed)
	require.NotNil(t, sub3.EndAt)
	// Closing a subscription issues no bill, so there is nothing to report.
	require.Nil(t, issuedBill3)

	// case 4: switch status back
	updateReq.EventUUID = fixtureUUID()
	sub2, issuedBill4, err := subStore.CreateOrUpdate(ctx, updateReq)
	require.Nil(t, err)
	require.Equal(t, sub2.PriceID, priceRes2.ID)
	require.Equal(t, sub2.ResourceID, priceRes2.ResourceID)
	require.Equal(t, sub2.NextPriceID, priceRes2.ID)
	require.Equal(t, sub2.NextResourceID, priceRes2.ResourceID)
	require.Equal(t, sub2.UserUUID, userUUID)
	require.Equal(t, sub2.Status, types.SubscriptionStatusActive)
	// A change with no immediate charge still returns its zero-amount bill, and
	// the subscription keeps pointing at the last paid bill.
	require.NotNil(t, issuedBill4)
	require.Zero(t, issuedBill4.AmountPaid)
	require.Equal(t, issuedBill2.ID, sub2.LastBillID)

	// update sub last period end
	sub3.LastPeriodEnd, err = time.Parse("2006-01-02", "2023-01-01")
	require.Nil(t, err)
	sub3, err = subStore.Update(ctx, *sub3)
	require.Nil(t, err)

	// case 5: refresh exist sub
	eventUUID = fixtureUUID()
	refreshReq := &types.SubscriptionUpdateReq{
		CurrentUser: userName,
		UserUUID:    userUUID,
		SkuType:     reqSkuType,
		ResourceID:  resourceID2,
		SkuUnitType: reqSkuUnitType,
		EventUUID:   eventUUID,
	}
	sub4, issuedBill5, err := subStore.CreateOrUpdate(ctx, refreshReq)
	require.Nil(t, err)
	require.Equal(t, sub4.PriceID, priceRes2.ID)
	require.Equal(t, sub4.ResourceID, priceRes2.ResourceID)
	require.Equal(t, sub4.PriceID, sub4.NextPriceID)
	require.Equal(t, sub4.ResourceID, sub4.NextResourceID)
	require.Equal(t, sub4.Status, types.SubscriptionStatusActive)
	require.Equal(t, sub4.StartAt, sub4.LastPeriodStart)
	require.Equal(t, sub4.AmountPaidCount, sub3.AmountPaidCount+1)
	// Re-subscribing after expiry returns the full paid bill for the new period.
	require.NotNil(t, issuedBill5)
	require.Equal(t, sub4.LastBillID, issuedBill5.ID)
	require.Equal(t, float64(price2.SkuPrice), issuedBill5.AmountPaid)

}

func TestAccountSubscriptionStore_CURD(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountSubscription)

	ctx := context.TODO()

	reqSkuType := types.SKUCSGHub
	reqSkuUnitType := types.UnitMonth
	userName := "user1"
	resourceID1 := "resource1"
	userUUID := "user-uuid"

	// add price
	priceStore := database.NewAccountPriceStoreWithDB(db)
	price1 := database.AccountPrice{
		SkuType:     reqSkuType,
		SkuPrice:    int64(100),
		SkuUnit:     int64(1),
		ResourceID:  resourceID1,
		SkuUnitType: reqSkuUnitType,
		SkuKind:     types.SKUTimeSpan,
	}
	priceRes1, err := priceStore.Create(ctx, price1)
	require.Nil(t, err)

	// add user balance
	userStore := database.NewAccountUserStoreWithDB(db)
	acctUser := database.AccountUser{
		UserUUID:    userUUID,
		Balance:     float64(200),
		CashBalance: float64(200),
	}
	err = userStore.Create(ctx, acctUser)
	require.Nil(t, err)

	// create subscription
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

	// case - list
	listRes, err := subStore.List(ctx, &types.SubscriptionListReq{
		CurrentUser:   userName,
		UserUUID:      userUUID,
		Status:        types.SubscriptionStatusActive,
		SkuType:       reqSkuType,
		QueryUserUUID: userUUID,
		Per:           10,
		Page:          1,
		StartTime:     time.Now().AddDate(0, 0, -1).Format("2006-01-02T15:04:05Z"),
		EndTime:       time.Now().AddDate(0, 0, 1).Format("2006-01-02T15:04:05Z"),
	})
	require.Nil(t, err)
	require.Equal(t, 1, len(listRes.Data))
	require.Equal(t, 1, listRes.Total)

	// case - get by id
	resSub, err := subStore.GetByID(ctx, sub.ID)
	require.Nil(t, err)
	require.Equal(t, sub.ID, resSub.ID)

	// case - status by user uuid
	_, err = subStore.StatusByUserUUID(ctx, userUUID, reqSkuType)
	require.Nil(t, err)
	require.Equal(t, sub.Status, types.SubscriptionStatusActive)
}

func TestAccountSubscriptionStore_Renew(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountSubscription)

	ctx := context.TODO()

	reqSkuType := types.SKUCSGHub
	reqSkuUnitType := types.UnitMonth
	userName := "user1"
	resourceID1 := "resource1"
	userUUID := "user-uuid"

	// add price
	priceStore := database.NewAccountPriceStoreWithDB(db)
	price1 := database.AccountPrice{
		SkuType:     reqSkuType,
		SkuPrice:    int64(100),
		SkuUnit:     int64(1),
		ResourceID:  resourceID1,
		SkuUnitType: reqSkuUnitType,
		SkuKind:     types.SKUTimeSpan,
	}
	priceRes1, err := priceStore.Create(ctx, price1)
	require.Nil(t, err)

	// add user balance
	userStore := database.NewAccountUserStoreWithDB(db)
	acctUser := database.AccountUser{
		UserUUID:    userUUID,
		Balance:     float64(200),
		CashBalance: float64(200),
	}
	err = userStore.Create(ctx, acctUser)
	require.Nil(t, err)

	// create subscription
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

	// add a expired sub
	useruuid2 := "user-uuid-2"
	expiredSub := &database.AccountSubscription{
		UserUUID:        useruuid2,
		SkuType:         reqSkuType,
		PriceID:         priceRes1.ID,
		ResourceID:      resourceID1,
		NextPriceID:     priceRes1.ID,
		NextResourceID:  resourceID1,
		StartAt:         time.Now().AddDate(0, -1, 0),
		Status:          types.SubscriptionStatusActive,
		AmountPaidCount: 1,
		LastBillID:      2,
		LastPeriodStart: time.Now().AddDate(0, -1, 0),
		LastPeriodEnd:   time.Now().AddDate(0, 0, -1),
	}
	res, err := db.Core.NewInsert().Model(expiredSub).Exec(ctx, expiredSub)
	require.Nil(t, err)
	c, err := res.RowsAffected()
	require.Nil(t, err)
	require.Equal(t, int64(1), c)

	// case - list renews
	listRes, err := subStore.ListRenews(ctx)
	require.Nil(t, err)
	require.Equal(t, 1, len(listRes))

	// add user balance for renew
	acctUser2 := database.AccountUser{
		UserUUID:    useruuid2,
		Balance:     float64(200),
		CashBalance: float64(200),
	}
	err = userStore.Create(ctx, acctUser2)
	require.Nil(t, err)

	// case renew success
	newEventUUID := phase4UUID()
	err = subStore.Renew(ctx, expiredSub, types.SubscriptionRenewReq{EventUUID: newEventUUID})
	require.Nil(t, err)
	require.Equal(t, expiredSub.PriceID, expiredSub.NextPriceID)
	require.Equal(t, expiredSub.Status, types.SubscriptionStatusActive)
	require.Greater(t, expiredSub.LastPeriodEnd.Unix(), time.Now().Unix())
	require.Equal(t, expiredSub.AmountPaidCount, int64(2))

	// update user balance for cancel
	acctUser2.Balance = float64(0)
	acctUser2.CashBalance = float64(0)
	res, err = db.Core.NewUpdate().Model(&acctUser2).Where("user_uuid = ?", useruuid2).Exec(ctx)
	require.Nil(t, err)
	c, err = res.RowsAffected()
	require.Nil(t, err)
	require.Equal(t, int64(1), c)

	// update sub to renew again
	expiredSub.LastPeriodEnd = time.Now().AddDate(0, 0, -1)
	res, err = db.Core.NewUpdate().Model(expiredSub).WherePK().Exec(ctx)
	require.Nil(t, err)
	c, err = res.RowsAffected()
	require.Nil(t, err)
	require.Equal(t, int64(1), c)

	// case cancel sub due to not enough balance
	newEventUUID = phase4UUID()
	err = subStore.Renew(ctx, expiredSub, types.SubscriptionRenewReq{EventUUID: newEventUUID})
	require.Nil(t, err)
	require.Equal(t, expiredSub.PriceID, expiredSub.NextPriceID)
	require.Equal(t, types.SubscriptionStatusCanceled, expiredSub.Status)
}

// sqlFixturesAccountSubscription shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountSubscription = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"updateAccountPrices_9607ad9":             `UPDATE "account_prices" AS "account_price" SET sku_status = 9 WHERE (sku_type = 1) AND (sku_kind = 2) AND (resource_id = 'resource1') AND (time_rule_id = 0) AND (sku_status = 1)`,
		"insertAccountPrices_d67858f":             `INSERT INTO "account_prices" ("id", "sku_type", "sku_price", "sku_unit", "sku_desc", "resource_id", "sku_unit_type", "sku_price_currency", "sku_kind", "quota", "sku_price_id", "discount", "use_limit_price", "resolution", "sku_status", "sku_cached_price", "time_rule_id", "created_at", "updated_at") VALUES (DEFAULT, 1, 100, 1, '', 'resource1', 'month', '', 2, '', 0, 0, 0, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "sku_status", "time_rule_id", "created_at", "updated_at"`,
		"insertAccountUsers_900b183":              `INSERT INTO "account_users" ("id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at") VALUES (DEFAULT, 'user-uuid', 200, 200, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"`,
		"selectAccountPrices_5494a4d":             `SELECT "account_price"."id", "account_price"."sku_type", "account_price"."sku_price", "account_price"."sku_unit", "account_price"."sku_desc", "account_price"."resource_id", "account_price"."sku_unit_type", "account_price"."sku_price_currency", "account_price"."sku_kind", "account_price"."quota", "account_price"."sku_price_id", "account_price"."discount", "account_price"."use_limit_price", "account_price"."resolution", "account_price"."sku_status", "account_price"."sku_cached_price", "account_price"."time_rule_id", "account_price"."created_at", "account_price"."updated_at" FROM "account_prices" AS "account_price" WHERE (sku_type = 1) AND (sku_kind = 2) AND (resource_id = 'resource1') AND (sku_unit_type = 'month') ORDER BY "created_at" desc LIMIT 1`,
		"selectAccountSubscriptions_7aeb68e":      `SELECT "account_subscription"."id", "account_subscription"."user_uuid", "account_subscription"."sku_type", "account_subscription"."price_id", "account_subscription"."resource_id", "account_subscription"."status", "account_subscription"."action_user", "account_subscription"."start_at", "account_subscription"."end_at", "account_subscription"."last_bill_id", "account_subscription"."last_period_start", "account_subscription"."last_period_end", "account_subscription"."amount_paid_total", "account_subscription"."amount_paid_count", "account_subscription"."next_price_id", "account_subscription"."next_resource_id", "account_subscription"."created_at", "account_subscription"."updated_at" FROM "account_subscriptions" AS "account_subscription" WHERE (user_uuid = 'user-uuid') AND (sku_type = 1)`,
		"selectAccountUsers_715ade9":              `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'user-uuid')`,
		"selectAccountUsers_3722ef3":              `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'user-uuid') FOR UPDATE`,
		"updateStatement_b9b6590":                 `update account_users set cash_balance=cash_balance + -100 where user_uuid='user-uuid'`,
		"selectAccountPrices_7a68d0c":             `SELECT "account_price"."id", "account_price"."sku_type", "account_price"."sku_price", "account_price"."sku_unit", "account_price"."sku_desc", "account_price"."resource_id", "account_price"."sku_unit_type", "account_price"."sku_price_currency", "account_price"."sku_kind", "account_price"."quota", "account_price"."sku_price_id", "account_price"."discount", "account_price"."use_limit_price", "account_price"."resolution", "account_price"."sku_status", "account_price"."sku_cached_price", "account_price"."time_rule_id", "account_price"."created_at", "account_price"."updated_at" FROM "account_prices" AS "account_price" WHERE (id = 65)`,
		"selectAccountUsers_49efb75":              `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'user-uuid-2')`,
		"updateAccountSubscriptions_d94ca4d":      `UPDATE "account_subscriptions" AS "account_subscription" SET "user_uuid" = 'user-uuid-2', "sku_type" = 1, "price_id" = 65, "resource_id" = 'resource1', "status" = 'active', "action_user" = '', "start_at" = '{{timestamp}}', "end_at" = NULL, "last_bill_id" = 38, "last_period_start" = '{{timestamp}}', "last_period_end" = '{{timestamp}}', "amount_paid_total" = 100, "amount_paid_count" = 2, "next_price_id" = 65, "next_resource_id" = 'resource1', "updated_at" = '{{timestamp}}' WHERE ("account_subscription"."id" = 28)`,
		"selectAccountSubscriptions_4689783":      `SELECT "account_subscription"."id", "account_subscription"."user_uuid", "account_subscription"."sku_type", "account_subscription"."price_id", "account_subscription"."resource_id", "account_subscription"."status", "account_subscription"."action_user", "account_subscription"."start_at", "account_subscription"."end_at", "account_subscription"."last_bill_id", "account_subscription"."last_period_start", "account_subscription"."last_period_end", "account_subscription"."amount_paid_total", "account_subscription"."amount_paid_count", "account_subscription"."next_price_id", "account_subscription"."next_resource_id", "account_subscription"."created_at", "account_subscription"."updated_at" FROM "account_subscriptions" AS "account_subscription" WHERE (user_uuid = 'user-uuid') AND (sku_type = 2)`,
		"selectAccountStatements_6bc8664":         `SELECT "account_statement"."id", "account_statement"."event_uuid", "account_statement"."user_uuid", "account_statement"."value", "account_statement"."scene", "account_statement"."op_uid", "account_statement"."created_at", "account_statement"."customer_id", "account_statement"."event_date", "account_statement"."price", "account_statement"."price_unit", "account_statement"."consumption", "account_statement"."value_type", "account_statement"."resource_id", "account_statement"."resource_name", "account_statement"."sku_id", "account_statement"."recorded_at", "account_statement"."sku_unit", "account_statement"."sku_unit_type", "account_statement"."sku_price_currency", "account_statement"."balance_type", "account_statement"."balance_value", "account_statement"."is_cancel", "account_statement"."event_value", "account_statement"."quota", "account_statement"."sub_bill_id", "account_statement"."discount", "account_statement"."regular_value", "account_statement"."prompt_token", "account_statement"."prompt_cached_token", "account_statement"."completion_token", "account_statement"."reasoning_token", "account_statement"."api_key", "account_statement"."token_id", "account_statement"."purpose", "account_statement"."purpose_desc", "account_statement"."data_type", "account_statement"."resolution", "account_statement"."duration", "account_statement"."voucher_no", "account_statement"."cost_amount", "account_statement"."cost_prompt_sku_id", "account_statement"."cost_completion_sku_id", "account_statement"."provider", "account_statement"."upstream_id", "account_statement"."request_model", "account_statement"."balance_value_prev", "account_statement"."token_plan_period_id", "account_statement"."recorded_at_unix", "account_statement"."discount_no", "account_statement"."namespace_discount" FROM "account_statements" AS "account_statement" WHERE (event_uuid = 'b07a18dd-1466-585a-a953-e5c2274066c2')`,
		"selectAccountSubscriptionUsages_d5a37b4": `SELECT "account_subscription_usage"."id", "account_subscription_usage"."user_uuid", "account_subscription_usage"."resource_id", "account_subscription_usage"."resource_name", "account_subscription_usage"."customer_id", "account_subscription_usage"."used", "account_subscription_usage"."quota", "account_subscription_usage"."savings", "account_subscription_usage"."bill_id", "account_subscription_usage"."bill_month", "account_subscription_usage"."value_type", "account_subscription_usage"."sku_type", "account_subscription_usage"."created_at", "account_subscription_usage"."updated_at" FROM "account_subscription_usages" AS "account_subscription_usage" WHERE (bill_id = 0) AND (user_uuid = 'user-uuid') AND (sku_type = 2) AND (value_type = 1)`,
		"selectAccountPrices_b45cb42":             `SELECT "account_price"."id", "account_price"."sku_type", "account_price"."sku_price", "account_price"."sku_unit", "account_price"."sku_desc", "account_price"."resource_id", "account_price"."sku_unit_type", "account_price"."sku_price_currency", "account_price"."sku_kind", "account_price"."quota", "account_price"."sku_price_id", "account_price"."discount", "account_price"."use_limit_price", "account_price"."resolution", "account_price"."sku_status", "account_price"."sku_cached_price", "account_price"."time_rule_id", "account_price"."created_at", "account_price"."updated_at" FROM "account_prices" AS "account_price" WHERE (sku_type = 2) AND (sku_kind = 2) AND (resource_id = 'resource2') AND (sku_unit_type = 'month') ORDER BY "created_at" desc LIMIT 1`,
	},
	Columns: map[string][]string{
		"accountUsersFields_15bec48":              {"id", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"},
		"accountPricesFields_a3a9d9b":             {"id", "sku_type", "sku_price", "sku_unit", "sku_desc", "resource_id", "sku_unit_type", "sku_price_currency", "sku_kind", "quota", "sku_price_id", "discount", "use_limit_price", "resolution", "sku_status", "sku_cached_price", "created_at", "updated_at"},
		"accountSubscriptionsFields_7dcb678":      {"id", "user_uuid", "sku_type", "price_id", "resource_id", "status", "action_user", "start_at", "end_at", "last_bill_id", "last_period_start", "last_period_end", "amount_paid_total", "amount_paid_count", "next_price_id", "next_resource_id", "created_at", "updated_at"},
		"accountUsersFields_20bcd5c":              {"id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"},
		"accountStatementsFields_8d5934b":         {"id", "event_uuid", "user_uuid", "value", "scene", "op_uid", "created_at", "customer_id", "event_date", "price", "price_unit", "consumption", "value_type", "resource_id", "resource_name", "sku_id", "recorded_at", "sku_unit", "sku_unit_type", "sku_price_currency", "balance_type", "balance_value", "is_cancel", "event_value", "quota", "sub_bill_id", "discount", "regular_value", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
		"accountStatementsFields_aa57ca2":         {"id", "op_uid", "quota", "sub_bill_id", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "token_plan_period_id", "recorded_at_unix"},
		"accountStatementsFields_b78013d":         {"id", "quota", "sub_bill_id", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "token_plan_period_id", "recorded_at_unix"},
		"accountSubscriptionUsagesFields_251357f": {"id", "user_uuid", "resource_id", "resource_name", "customer_id", "used", "quota", "bill_id", "bill_month", "value_type", "sku_type", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAccountSubscriptionStore_CURD": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_9607ad9"},
{"columns":["id","sku_status","created_at","updated_at"],"rows":[[64,1,{"time":"2026-11-04T17:38:10.992845Z"},{"time":"2026-11-04T17:38:10.992845Z"}]],"sql_ref":"insertAccountPrices_d67858f"},
{"tx":"commit"},
{"rows":[[81,{"float":0},null,null]],"sql_ref":"insertAccountUsers_900b183","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"rows":[[64,1,100,1,"","resource1","month","",2,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:10.992845Z"},{"time":"2026-11-04T17:38:10.992845Z"}]],"sql_ref":"selectAccountPrices_5494a4d","columns_ref":"accountPricesFields_a3a9d9b"},
{"sql_ref":"selectAccountSubscriptions_7aeb68e","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[81,"user-uuid",{"float":200},{"float":200},{"float":0},null,null]],"sql_ref":"selectAccountUsers_715ade9","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[81,"user-uuid",{"float":200},{"float":200},{"float":0},null,null]],"sql_ref":"selectAccountUsers_3722ef3","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = '1e86ce78-aca8-5f0f-9c7a-b57293d7763f')","columns_ref":"accountStatementsFields_8d5934b"},
{"affected":1,"sql_ref":"updateStatement_b9b6590"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '1e86ce78-aca8-5f0f-9c7a-b57293d7763f', 'user-uuid', -100, 4, DEFAULT, '{{timestamp}}', 'resource1', '{{timestamp}}', 100, '', 0, 0, 'resource1', '', 64, '{{timestamp}}', 1, 'month', '', 'cash_balance', 100, FALSE, -100, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 200, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[88,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null]],"columns_ref":"accountStatementsFields_aa57ca2"},
{"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-uuid', 1, 64, 'resource1', 'active', '', '{{timestamp}}', DEFAULT, 0, '{{timestamp}}', '{{timestamp}}', 100, 1, 64, 'resource1', DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"created_at\", \"updated_at\"","columns":["id","end_at","created_at","updated_at"],"rows":[[26,null,{"time":"2026-11-04T17:38:10.992845Z"},{"time":"2026-11-04T17:38:10.992845Z"}]]},
{"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 26, '1e86ce78-aca8-5f0f-9c7a-b57293d7763f', 'user-uuid', 100, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 64, 'resource1', DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"explain\", \"discount\", \"created_at\", \"updated_at\"","columns":["id","explain","discount","created_at","updated_at"],"rows":[[36,null,null,{"time":"2026-11-04T17:38:10.992845Z"},{"time":"2026-11-04T17:38:10.992845Z"}]]},
{"sql":"UPDATE \"account_subscriptions\" AS \"account_subscription\" SET \"user_uuid\" = 'user-uuid', \"sku_type\" = 1, \"price_id\" = 64, \"resource_id\" = 'resource1', \"status\" = 'active', \"action_user\" = '', \"start_at\" = '{{timestamp}}', \"end_at\" = NULL, \"last_bill_id\" = 36, \"last_period_start\" = '{{timestamp}}', \"last_period_end\" = '{{timestamp}}', \"amount_paid_total\" = 100, \"amount_paid_count\" = 1, \"next_price_id\" = 64, \"next_resource_id\" = 'resource1', \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription\".\"id\" = 26)","affected":1},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (start_at >= '{{timestamp}}') AND (start_at <= '{{timestamp}}') AND (status = 'active') AND (sku_type = 1) AND (user_uuid = 'user-uuid')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT COALESCE(SUM(amount_paid_total), 0) as paid_total_amount, COALESCE(SUM(amount_paid_count), 0) as paid_total_count FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (start_at >= '{{timestamp}}') AND (start_at <= '{{timestamp}}') AND (status = 'active') AND (sku_type = 1) AND (user_uuid = 'user-uuid')","columns":["paid_total_amount","paid_total_count"],"rows":[[{"float":100},{"text":"1"}]]},
{"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (start_at >= '{{timestamp}}') AND (start_at <= '{{timestamp}}') AND (status = 'active') AND (sku_type = 1) AND (user_uuid = 'user-uuid') ORDER BY \"id\" DESC LIMIT 10","rows":[[26,"user-uuid",1,64,"resource1","active","",{"time":"2026-11-04T17:38:10.996443Z"},null,36,{"time":"2026-11-04T17:38:10.996443Z"},{"time":"2026-12-04T17:38:10Z"},{"float":100},1,64,"resource1",{"time":"2026-11-04T17:38:10.992845Z"},{"time":"2026-11-04T17:38:10.998054Z"}]],"columns_ref":"accountSubscriptionsFields_7dcb678"},
{"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (id = 26)","rows":[[26,"user-uuid",1,64,"resource1","active","",{"time":"2026-11-04T17:38:10.996443Z"},null,36,{"time":"2026-11-04T17:38:10.996443Z"},{"time":"2026-12-04T17:38:10Z"},{"float":100},1,64,"resource1",{"time":"2026-11-04T17:38:10.992845Z"},{"time":"2026-11-04T17:38:10.998054Z"}]],"columns_ref":"accountSubscriptionsFields_7dcb678"},
{"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (user_uuid = 'user-uuid') AND (sku_type = 1) ORDER BY \"id\" desc LIMIT 1","rows":[[26,"user-uuid",1,64,"resource1","active","",{"time":"2026-11-04T17:38:10.996443Z"},null,36,{"time":"2026-11-04T17:38:10.996443Z"},{"time":"2026-12-04T17:38:10Z"},{"float":100},1,64,"resource1",{"time":"2026-11-04T17:38:10.992845Z"},{"time":"2026-11-04T17:38:10.998054Z"}]],"columns_ref":"accountSubscriptionsFields_7dcb678"}
]`,
		},
		"TestAccountSubscriptionStore_Renew": {
			"default": `[
{"tx":"begin"},
{"affected":0,"sql_ref":"updateAccountPrices_9607ad9"},
{"columns":["id","sku_status","created_at","updated_at"],"rows":[[65,1,{"time":"2026-11-04T17:38:11.025028Z"},{"time":"2026-11-04T17:38:11.025028Z"}]],"sql_ref":"insertAccountPrices_d67858f"},
{"tx":"commit"},
{"rows":[[82,{"float":0},null,null]],"sql_ref":"insertAccountUsers_900b183","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"rows":[[65,1,100,1,"","resource1","month","",2,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:11.025028Z"},{"time":"2026-11-04T17:38:11.025028Z"}]],"sql_ref":"selectAccountPrices_5494a4d","columns_ref":"accountPricesFields_a3a9d9b"},
{"sql_ref":"selectAccountSubscriptions_7aeb68e","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[82,"user-uuid",{"float":200},{"float":200},{"float":0},null,null]],"sql_ref":"selectAccountUsers_715ade9","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[82,"user-uuid",{"float":200},{"float":200},{"float":0},null,null]],"sql_ref":"selectAccountUsers_3722ef3","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = 'ae16aa7d-cbae-5f25-b731-e2b9dc3cb0e4')","columns_ref":"accountStatementsFields_8d5934b"},
{"affected":1,"sql_ref":"updateStatement_b9b6590"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'ae16aa7d-cbae-5f25-b731-e2b9dc3cb0e4', 'user-uuid', -100, 4, DEFAULT, '{{timestamp}}', 'resource1', '{{timestamp}}', 100, '', 0, 0, 'resource1', '', 65, '{{timestamp}}', 1, 'month', '', 'cash_balance', 100, FALSE, -100, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 200, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[89,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null]],"columns_ref":"accountStatementsFields_aa57ca2"},
{"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-uuid', 1, 65, 'resource1', 'active', '', '{{timestamp}}', DEFAULT, 0, '{{timestamp}}', '{{timestamp}}', 100, 1, 65, 'resource1', DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"created_at\", \"updated_at\"","columns":["id","end_at","created_at","updated_at"],"rows":[[27,null,{"time":"2026-11-04T17:38:11.025028Z"},{"time":"2026-11-04T17:38:11.025028Z"}]]},
{"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 27, 'ae16aa7d-cbae-5f25-b731-e2b9dc3cb0e4', 'user-uuid', 100, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 65, 'resource1', DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"explain\", \"discount\", \"created_at\", \"updated_at\"","columns":["id","explain","discount","created_at","updated_at"],"rows":[[37,null,null,{"time":"2026-11-04T17:38:11.025028Z"},{"time":"2026-11-04T17:38:11.025028Z"}]]},
{"sql":"UPDATE \"account_subscriptions\" AS \"account_subscription\" SET \"user_uuid\" = 'user-uuid', \"sku_type\" = 1, \"price_id\" = 65, \"resource_id\" = 'resource1', \"status\" = 'active', \"action_user\" = '', \"start_at\" = '{{timestamp}}', \"end_at\" = NULL, \"last_bill_id\" = 37, \"last_period_start\" = '{{timestamp}}', \"last_period_end\" = '{{timestamp}}', \"amount_paid_total\" = 100, \"amount_paid_count\" = 1, \"next_price_id\" = 65, \"next_resource_id\" = 'resource1', \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription\".\"id\" = 27)","affected":1},
{"tx":"commit"},
{"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-uuid-2', 1, 65, 'resource1', 'active', '', '{{timestamp}}', DEFAULT, 2, '{{timestamp}}', '{{timestamp}}', 0, 1, 65, 'resource1', DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"created_at\", \"updated_at\"","columns":["id","end_at","created_at","updated_at"],"rows":[[28,null,{"time":"2026-11-04T17:38:11.025028Z"},{"time":"2026-11-04T17:38:11.025028Z"}]]},
{"sql":"SELECT \"account_subscription\".\"id\", \"account_subscription\".\"user_uuid\", \"account_subscription\".\"sku_type\", \"account_subscription\".\"price_id\", \"account_subscription\".\"resource_id\", \"account_subscription\".\"status\", \"account_subscription\".\"action_user\", \"account_subscription\".\"start_at\", \"account_subscription\".\"end_at\", \"account_subscription\".\"last_bill_id\", \"account_subscription\".\"last_period_start\", \"account_subscription\".\"last_period_end\", \"account_subscription\".\"amount_paid_total\", \"account_subscription\".\"amount_paid_count\", \"account_subscription\".\"next_price_id\", \"account_subscription\".\"next_resource_id\", \"account_subscription\".\"created_at\", \"account_subscription\".\"updated_at\" FROM \"account_subscriptions\" AS \"account_subscription\" WHERE (status = 'active') AND (last_period_end <= now()) ORDER BY \"id\"","rows":[[28,"user-uuid-2",1,65,"resource1","active","",{"time":"2026-10-04T17:38:11.030613Z"},null,2,{"time":"2026-10-04T17:38:11.030613Z"},{"time":"2026-11-03T17:38:11.030613Z"},{"float":0},1,65,"resource1",{"time":"2026-11-04T17:38:11.025028Z"},{"time":"2026-11-04T17:38:11.025028Z"}]],"columns_ref":"accountSubscriptionsFields_7dcb678"},
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'user-uuid-2', 200, 200, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","rows":[[83,{"float":0},null,null]],"columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"rows":[[65,1,100,1,"","resource1","month","",2,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:11.025028Z"},{"time":"2026-11-04T17:38:11.025028Z"}]],"sql_ref":"selectAccountPrices_7a68d0c","columns_ref":"accountPricesFields_a3a9d9b"},
{"rows":[[83,"user-uuid-2",{"float":200},{"float":200},{"float":0},null,null]],"sql_ref":"selectAccountUsers_49efb75","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'user-uuid-2') FOR UPDATE","rows":[[83,"user-uuid-2",{"float":200},{"float":200},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = '76e4df78-2b2d-55a6-8550-fe90f61cc034')","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"update account_users set cash_balance=cash_balance + -100 where user_uuid='user-uuid-2'","affected":1},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '76e4df78-2b2d-55a6-8550-fe90f61cc034', 'user-uuid-2', -100, 4, 'subscription_cycle', '{{timestamp}}', 'resource1', '{{timestamp}}', 100, '', 0, 0, 'resource1', '', 65, '{{timestamp}}', 1, 'month', '', 'cash_balance', 100, FALSE, -100, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 200, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","rows":[[90,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null]],"columns_ref":"accountStatementsFields_b78013d"},
{"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 28, '76e4df78-2b2d-55a6-8550-fe90f61cc034', 'user-uuid-2', 100, 'paid', 'subscription_cycle', '{{timestamp}}', '{{timestamp}}', 65, 'resource1', DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"explain\", \"discount\", \"created_at\", \"updated_at\"","columns":["id","explain","discount","created_at","updated_at"],"rows":[[38,null,null,{"time":"2026-11-04T17:38:11.025028Z"},{"time":"2026-11-04T17:38:11.025028Z"}]]},
{"affected":1,"sql_ref":"updateAccountSubscriptions_d94ca4d"},
{"tx":"commit"},
{"sql":"UPDATE \"account_users\" AS \"account_user\" SET \"user_uuid\" = 'user-uuid-2', \"balance\" = 0, \"cash_balance\" = 0, \"low_balance_warn\" = 0, \"low_balance_warn_at\" = NULL, \"negative_balance_warn_at\" = NULL WHERE (user_uuid = 'user-uuid-2')","affected":1},
{"affected":1,"sql_ref":"updateAccountSubscriptions_d94ca4d"},
{"tx":"begin"},
{"rows":[[65,1,100,1,"","resource1","month","",2,"",0,{"float":0},0,"",1,0,{"time":"2026-11-04T17:38:11.025028Z"},{"time":"2026-11-04T17:38:11.025028Z"}]],"sql_ref":"selectAccountPrices_7a68d0c","columns_ref":"accountPricesFields_a3a9d9b"},
{"rows":[[83,"user-uuid-2",{"float":0},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_49efb75","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 28, '39143493-9e5f-5700-af27-7a037fb61be5', 'user-uuid-2', 100, 'unpaid', 'balance_insufficient', '{{timestamp}}', '{{timestamp}}', 65, 'resource1', DEFAULT, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"explain\", \"discount\", \"created_at\", \"updated_at\"","columns":["id","explain","discount","created_at","updated_at"],"rows":[[39,null,null,{"time":"2026-11-04T17:38:11.025028Z"},{"time":"2026-11-04T17:38:11.025028Z"}]]},
{"sql":"UPDATE \"account_subscriptions\" AS \"account_subscription\" SET \"user_uuid\" = 'user-uuid-2', \"sku_type\" = 1, \"price_id\" = 65, \"resource_id\" = 'resource1', \"status\" = 'canceled', \"action_user\" = '', \"start_at\" = '{{timestamp}}', \"end_at\" = '{{timestamp}}', \"last_bill_id\" = 39, \"last_period_start\" = '{{timestamp}}', \"last_period_end\" = '{{timestamp}}', \"amount_paid_total\" = 100, \"amount_paid_count\" = 2, \"next_price_id\" = 65, \"next_resource_id\" = 'resource1', \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription\".\"id\" = 28)","affected":1},
{"tx":"commit"}
]`,
		},
		"TestAccountSubscriptionStore_CreateOrUpdate": {
			"default": `[
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 2) AND (sku_kind = 2) AND (resource_id = 'resource1') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 100, 1, '', 'resource1', 'month', '', 2, '', 0, 0, 0, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"sku_status\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","sku_status","created_at","updated_at"],"rows":[[4,1,{"time":"2026-11-05T14:03:50.297082Z"},{"time":"2026-11-05T14:03:50.297082Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"UPDATE \"account_prices\" AS \"account_price\" SET sku_status = 9 WHERE (sku_type = 2) AND (sku_kind = 2) AND (resource_id = 'resource2') AND (time_rule_id = 0) AND (sku_status = 1)","affected":0},
{"sql":"INSERT INTO \"account_prices\" (\"id\", \"sku_type\", \"sku_price\", \"sku_unit\", \"sku_desc\", \"resource_id\", \"sku_unit_type\", \"sku_price_currency\", \"sku_kind\", \"quota\", \"sku_price_id\", \"discount\", \"use_limit_price\", \"resolution\", \"sku_status\", \"sku_cached_price\", \"time_rule_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 200, 1, '', 'resource2', 'month', '', 2, '', 0, 0, 0, '', DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"sku_status\", \"time_rule_id\", \"created_at\", \"updated_at\"","columns":["id","sku_status","created_at","updated_at"],"rows":[[5,1,{"time":"2026-11-05T14:03:50.299524Z"},{"time":"2026-11-05T14:03:50.299524Z"}]]},
{"tx":"commit"},
{"rows":[[1,{"float":0},null,null]],"sql_ref":"insertAccountUsers_900b183","columns_ref":"accountUsersFields_15bec48"},
{"tx":"begin"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (sku_type = 2) AND (sku_kind = 2) AND (resource_id = 'resource1') AND (sku_unit_type = 'month') ORDER BY \"created_at\" desc LIMIT 1","rows":[[4,2,100,1,"","resource1","month","",2,"",0,{"float":0},0,"",1,0,{"time":"2026-11-05T14:03:50.297082Z"},{"time":"2026-11-05T14:03:50.297082Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"},
{"sql_ref":"selectAccountSubscriptions_4689783","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,"user-uuid",{"float":200},{"float":200},{"float":0},null,null]],"sql_ref":"selectAccountUsers_715ade9","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[1,"user-uuid",{"float":200},{"float":200},{"float":0},null,null]],"sql_ref":"selectAccountUsers_3722ef3","columns_ref":"accountUsersFields_20bcd5c"},
{"sql_ref":"selectAccountStatements_6bc8664","columns_ref":"accountStatementsFields_8d5934b"},
{"affected":1,"sql_ref":"updateStatement_b9b6590"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, 'b07a18dd-1466-585a-a953-e5c2274066c2', 'user-uuid', -100, 4, DEFAULT, '{{timestamp}}', 'resource1', '{{timestamp}}', 100, '', 0, 0, 'resource1', '', 4, '{{timestamp}}', 1, 'month', '', 'cash_balance', 100, FALSE, -100, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 200, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"}],"rows":[[1,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null]],"columns_ref":"accountStatementsFields_aa57ca2"},
{"sql":"INSERT INTO \"account_subscriptions\" (\"id\", \"user_uuid\", \"sku_type\", \"price_id\", \"resource_id\", \"status\", \"action_user\", \"start_at\", \"end_at\", \"last_bill_id\", \"last_period_start\", \"last_period_end\", \"amount_paid_total\", \"amount_paid_count\", \"next_price_id\", \"next_resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-uuid', 2, 4, 'resource1', 'active', '', '{{timestamp}}', DEFAULT, 0, '{{timestamp}}', '{{timestamp}}', 100, 1, 4, 'resource1', DEFAULT, DEFAULT) RETURNING \"id\", \"end_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-12-05 14:03:50+00:00"}],"columns":["id","end_at","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-05T14:03:50.301118Z"},{"time":"2026-11-05T14:03:50.301118Z"}]]},
{"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'b07a18dd-1466-585a-a953-e5c2274066c2', 'user-uuid', 100, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 4, 'resource1', DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"explain\", \"discount\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-12-05 14:03:50+00:00"}],"columns":["id","explain","discount","created_at","updated_at"],"rows":[[1,null,null,{"time":"2026-11-05T14:03:50.301118Z"},{"time":"2026-11-05T14:03:50.301118Z"}]]},
{"sql":"UPDATE \"account_subscriptions\" AS \"account_subscription\" SET \"user_uuid\" = 'user-uuid', \"sku_type\" = 2, \"price_id\" = 4, \"resource_id\" = 'resource1', \"status\" = 'active', \"action_user\" = '', \"start_at\" = '{{timestamp}}', \"end_at\" = NULL, \"last_bill_id\" = 1, \"last_period_start\" = '{{timestamp}}', \"last_period_end\" = '{{timestamp}}', \"amount_paid_total\" = 100, \"amount_paid_count\" = 1, \"next_price_id\" = 4, \"next_resource_id\" = 'resource1', \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-12-05 14:03:50+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.305185+00:00"}],"affected":1},
{"sql_ref":"selectAccountSubscriptionUsages_d5a37b4","columns_ref":"accountSubscriptionUsagesFields_251357f"},
{"sql":"INSERT INTO \"account_subscription_usages\" (\"id\", \"user_uuid\", \"resource_id\", \"resource_name\", \"customer_id\", \"used\", \"quota\", \"savings\", \"bill_id\", \"bill_month\", \"value_type\", \"sku_type\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-uuid', '', '', '', 0, 0, 0, 1, DEFAULT, 1, 2, DEFAULT, DEFAULT) RETURNING \"id\", \"bill_month\", \"created_at\", \"updated_at\"","columns":["id","bill_month","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-05T14:03:50.301118Z"},{"time":"2026-11-05T14:03:50.301118Z"}]]},
{"tx":"commit"},
{"rows":[[1,"user-uuid",{"float":200},{"float":100},{"float":0},null,null]],"sql_ref":"selectAccountUsers_715ade9","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_subscription_bill\".\"id\", \"account_subscription_bill\".\"sub_id\", \"account_subscription_bill\".\"event_uuid\", \"account_subscription_bill\".\"user_uuid\", \"account_subscription_bill\".\"amount_paid\", \"account_subscription_bill\".\"status\", \"account_subscription_bill\".\"reason\", \"account_subscription_bill\".\"period_start\", \"account_subscription_bill\".\"period_end\", \"account_subscription_bill\".\"price_id\", \"account_subscription_bill\".\"resource_id\", \"account_subscription_bill\".\"explain\", \"account_subscription_bill\".\"sku_type\", \"account_subscription_bill\".\"discount\", \"account_subscription_bill\".\"created_at\", \"account_subscription_bill\".\"updated_at\" FROM \"account_subscription_bills\" AS \"account_subscription_bill\" WHERE (id = 1)","columns":["id","sub_id","event_uuid","user_uuid","amount_paid","status","reason","period_start","period_end","price_id","resource_id","explain","sku_type","discount","created_at","updated_at"],"rows":[[1,1,"b07a18dd-1466-585a-a953-e5c2274066c2","user-uuid",{"float":100},"paid","subscription_create",{"time":"2026-11-05T14:03:50.302737Z"},{"time":"2026-12-05T14:03:50Z"},4,"resource1",null,2,null,{"time":"2026-11-05T14:03:50.301118Z"},{"time":"2026-11-05T14:03:50.301118Z"}]]},
{"rows":[[1,{"text":"b07a18dd-1466-585a-a953-e5c2274066c2"},"user-uuid",{"float":-100},4,null,{"time":"2026-11-05T14:03:50.302737Z"},"resource1","2026-11-05",{"float":100},"",{"float":0},0,"resource1","",4,{"time":"2026-11-05T14:03:50.302737Z"},1,"month","","cash_balance",{"float":100},false,{"float":-100},null,null,{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},{"float":0},"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,{"float":200},null,null]],"sql_ref":"selectAccountStatements_6bc8664","columns_ref":"accountStatementsFields_8d5934b"},
{"tx":"begin"},
{"rows":[[5,2,200,1,"","resource2","month","",2,"",0,{"float":0},0,"",1,0,{"time":"2026-11-05T14:03:50.299524Z"},{"time":"2026-11-05T14:03:50.299524Z"}]],"sql_ref":"selectAccountPrices_b45cb42","columns_ref":"accountPricesFields_a3a9d9b"},
{"rows":[[1,"user-uuid",2,4,"resource1","active","",{"time":"2026-11-05T14:03:50.302737Z"},null,1,{"time":"2026-11-05T14:03:50.302737Z"},{"time":"2026-12-05T14:03:50Z"},{"float":100},1,4,"resource1",{"time":"2026-11-05T14:03:50.301118Z"},{"time":"2026-11-05T14:03:50.305185Z"}]],"sql_ref":"selectAccountSubscriptions_4689783","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id = 4)","rows":[[4,2,100,1,"","resource1","month","",2,"",0,{"float":0},0,"",1,0,{"time":"2026-11-05T14:03:50.297082Z"},{"time":"2026-11-05T14:03:50.297082Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"},
{"rows":[[1,"user-uuid",{"float":200},{"float":100},{"float":0},null,null]],"sql_ref":"selectAccountUsers_715ade9","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[1,"user-uuid",{"float":200},{"float":100},{"float":0},null,null]],"sql_ref":"selectAccountUsers_3722ef3","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = '93c202f5-49db-51d4-a3e2-e0e038a5dba4')","columns_ref":"accountStatementsFields_8d5934b"},
{"affected":1,"sql_ref":"updateStatement_b9b6590"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '93c202f5-49db-51d4-a3e2-e0e038a5dba4', 'user-uuid', -100, 4, 'user-uuid', '{{timestamp}}', 'resource2', '{{timestamp}}', 200, '', 0, 0, 'resource2', '', 5, '{{timestamp}}', 1, 'month', '', 'cash_balance', 0, FALSE, -100, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 100, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.307862+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.307862+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.307862+00:00"}],"rows":[[2,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null]],"columns_ref":"accountStatementsFields_b78013d"},
{"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, '93c202f5-49db-51d4-a3e2-e0e038a5dba4', 'user-uuid', 100, 'paid', 'subscription_upgrade', '{{timestamp}}', '{{timestamp}}', 5, 'resource2', DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"explain\", \"discount\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-12-05 14:03:50+00:00"}],"columns":["id","explain","discount","created_at","updated_at"],"rows":[[2,null,null,{"time":"2026-11-05T14:03:50.306908Z"},{"time":"2026-11-05T14:03:50.306908Z"}]]},
{"sql":"UPDATE \"account_subscriptions\" AS \"account_subscription\" SET \"user_uuid\" = 'user-uuid', \"sku_type\" = 2, \"price_id\" = 5, \"resource_id\" = 'resource2', \"status\" = 'active', \"action_user\" = '', \"start_at\" = '{{timestamp}}', \"end_at\" = NULL, \"last_bill_id\" = 2, \"last_period_start\" = '{{timestamp}}', \"last_period_end\" = '{{timestamp}}', \"amount_paid_total\" = 200, \"amount_paid_count\" = 2, \"next_price_id\" = 5, \"next_resource_id\" = 'resource2', \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-12-05 14:03:50+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.308883+00:00"}],"affected":1},
{"sql":"SELECT \"account_subscription_usage\".\"id\", \"account_subscription_usage\".\"user_uuid\", \"account_subscription_usage\".\"resource_id\", \"account_subscription_usage\".\"resource_name\", \"account_subscription_usage\".\"customer_id\", \"account_subscription_usage\".\"used\", \"account_subscription_usage\".\"quota\", \"account_subscription_usage\".\"savings\", \"account_subscription_usage\".\"bill_id\", \"account_subscription_usage\".\"bill_month\", \"account_subscription_usage\".\"value_type\", \"account_subscription_usage\".\"sku_type\", \"account_subscription_usage\".\"created_at\", \"account_subscription_usage\".\"updated_at\" FROM \"account_subscription_usages\" AS \"account_subscription_usage\" WHERE (bill_id = 1) AND (user_uuid = 'user-uuid') AND (sku_type = 2) AND (value_type = 1)","rows":[[1,"user-uuid","","","",{"float":0},{"float":0},1,null,1,2,{"time":"2026-11-05T14:03:50.301118Z"},{"time":"2026-11-05T14:03:50.301118Z"}]],"columns_ref":"accountSubscriptionUsagesFields_251357f"},
{"sql":"INSERT INTO \"account_subscription_usages\" (\"id\", \"user_uuid\", \"resource_id\", \"resource_name\", \"customer_id\", \"used\", \"quota\", \"savings\", \"bill_id\", \"bill_month\", \"value_type\", \"sku_type\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-uuid', '', '', '', 0, 0, 0, 2, DEFAULT, 1, 2, DEFAULT, DEFAULT) RETURNING \"id\", \"bill_month\", \"created_at\", \"updated_at\"","columns":["id","bill_month","created_at","updated_at"],"rows":[[2,null,{"time":"2026-11-05T14:03:50.306908Z"},{"time":"2026-11-05T14:03:50.306908Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[1,"user-uuid",2,5,"resource2","active","",{"time":"2026-11-05T14:03:50.302737Z"},null,2,{"time":"2026-11-05T14:03:50.302737Z"},{"time":"2026-12-05T14:03:50Z"},{"float":200},2,5,"resource2",{"time":"2026-11-05T14:03:50.301118Z"},{"time":"2026-11-05T14:03:50.308883Z"}]],"sql_ref":"selectAccountSubscriptions_4689783","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"sql":"UPDATE \"account_subscriptions\" AS \"account_subscription\" SET \"user_uuid\" = 'user-uuid', \"sku_type\" = 2, \"price_id\" = 5, \"resource_id\" = 'resource2', \"status\" = 'closed', \"action_user\" = '', \"start_at\" = '{{timestamp}}', \"end_at\" = '{{timestamp}}', \"last_bill_id\" = 2, \"last_period_start\" = '{{timestamp}}', \"last_period_end\" = '{{timestamp}}', \"amount_paid_total\" = 200, \"amount_paid_count\" = 2, \"next_price_id\" = 5, \"next_resource_id\" = 'resource2', \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.309866+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-12-05 14:03:50+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.309867+00:00"}],"affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[5,2,200,1,"","resource2","month","",2,"",0,{"float":0},0,"",1,0,{"time":"2026-11-05T14:03:50.299524Z"},{"time":"2026-11-05T14:03:50.299524Z"}]],"sql_ref":"selectAccountPrices_b45cb42","columns_ref":"accountPricesFields_a3a9d9b"},
{"rows":[[1,"user-uuid",2,5,"resource2","closed","",{"time":"2026-11-05T14:03:50.302737Z"},{"time":"2026-11-05T14:03:50.309866Z"},2,{"time":"2026-11-05T14:03:50.302737Z"},{"time":"2026-12-05T14:03:50Z"},{"float":200},2,5,"resource2",{"time":"2026-11-05T14:03:50.301118Z"},{"time":"2026-11-05T14:03:50.309867Z"}]],"sql_ref":"selectAccountSubscriptions_4689783","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"sql":"SELECT \"account_price\".\"id\", \"account_price\".\"sku_type\", \"account_price\".\"sku_price\", \"account_price\".\"sku_unit\", \"account_price\".\"sku_desc\", \"account_price\".\"resource_id\", \"account_price\".\"sku_unit_type\", \"account_price\".\"sku_price_currency\", \"account_price\".\"sku_kind\", \"account_price\".\"quota\", \"account_price\".\"sku_price_id\", \"account_price\".\"discount\", \"account_price\".\"use_limit_price\", \"account_price\".\"resolution\", \"account_price\".\"sku_status\", \"account_price\".\"sku_cached_price\", \"account_price\".\"time_rule_id\", \"account_price\".\"created_at\", \"account_price\".\"updated_at\" FROM \"account_prices\" AS \"account_price\" WHERE (id = 5)","rows":[[5,2,200,1,"","resource2","month","",2,"",0,{"float":0},0,"",1,0,{"time":"2026-11-05T14:03:50.299524Z"},{"time":"2026-11-05T14:03:50.299524Z"}]],"columns_ref":"accountPricesFields_a3a9d9b"},
{"rows":[[1,"user-uuid",{"float":200},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_715ade9","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[1,"user-uuid",{"float":200},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_3722ef3","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = '84a3be61-de7e-5e9d-8001-a9e484af8854')","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '84a3be61-de7e-5e9d-8001-a9e484af8854', 'user-uuid', 0, 4, 'user-uuid', '{{timestamp}}', 'resource2', '{{timestamp}}', 200, '', 0, 0, 'resource2', '', 5, '{{timestamp}}', 1, 'month', '', '', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.311009+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.311009+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.311009+00:00"}],"columns":["id","quota","sub_bill_id","api_key","token_id","purpose","purpose_desc","data_type","resolution","duration","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","balance_value_prev","token_plan_period_id","recorded_at_unix"],"rows":[[3,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null,null]]},
{"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, '84a3be61-de7e-5e9d-8001-a9e484af8854', 'user-uuid', 0, 'paid', 'subscription_upgrade', '{{timestamp}}', '{{timestamp}}', 5, 'resource2', DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"explain\", \"discount\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-12-05 14:03:50+00:00"}],"columns":["id","explain","discount","created_at","updated_at"],"rows":[[3,null,null,{"time":"2026-11-05T14:03:50.31008Z"},{"time":"2026-11-05T14:03:50.31008Z"}]]},
{"sql":"UPDATE \"account_subscriptions\" AS \"account_subscription\" SET \"user_uuid\" = 'user-uuid', \"sku_type\" = 2, \"price_id\" = 5, \"resource_id\" = 'resource2', \"status\" = 'active', \"action_user\" = '', \"start_at\" = '{{timestamp}}', \"end_at\" = '{{timestamp}}', \"last_bill_id\" = 2, \"last_period_start\" = '{{timestamp}}', \"last_period_end\" = '{{timestamp}}', \"amount_paid_total\" = 200, \"amount_paid_count\" = 3, \"next_price_id\" = 5, \"next_resource_id\" = 'resource2', \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.309866+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-12-05 14:03:50+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.312+00:00"}],"affected":1},
{"sql_ref":"selectAccountSubscriptionUsages_d5a37b4","columns_ref":"accountSubscriptionUsagesFields_251357f"},
{"sql":"INSERT INTO \"account_subscription_usages\" (\"id\", \"user_uuid\", \"resource_id\", \"resource_name\", \"customer_id\", \"used\", \"quota\", \"savings\", \"bill_id\", \"bill_month\", \"value_type\", \"sku_type\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-uuid', '', '', '', 0, 0, 0, DEFAULT, DEFAULT, 1, 2, DEFAULT, DEFAULT) RETURNING \"id\", \"bill_id\", \"bill_month\", \"created_at\", \"updated_at\"","columns":["id","bill_id","bill_month","created_at","updated_at"],"rows":[[3,null,null,{"time":"2026-11-05T14:03:50.31008Z"},{"time":"2026-11-05T14:03:50.31008Z"}]]},
{"tx":"commit"},
{"sql":"UPDATE \"account_subscriptions\" AS \"account_subscription\" SET \"user_uuid\" = 'user-uuid', \"sku_type\" = 2, \"price_id\" = 5, \"resource_id\" = 'resource2', \"status\" = 'closed', \"action_user\" = '', \"start_at\" = '{{timestamp}}', \"end_at\" = '{{timestamp}}', \"last_bill_id\" = 2, \"last_period_start\" = '{{timestamp}}', \"last_period_end\" = '2023-01-01 00:00:00+00:00', \"amount_paid_total\" = 200, \"amount_paid_count\" = 2, \"next_price_id\" = 5, \"next_resource_id\" = 'resource2', \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.309866+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.302737+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.313002+00:00"}],"affected":1},
{"tx":"begin"},
{"rows":[[5,2,200,1,"","resource2","month","",2,"",0,{"float":0},0,"",1,0,{"time":"2026-11-05T14:03:50.299524Z"},{"time":"2026-11-05T14:03:50.299524Z"}]],"sql_ref":"selectAccountPrices_b45cb42","columns_ref":"accountPricesFields_a3a9d9b"},
{"rows":[[1,"user-uuid",2,5,"resource2","closed","",{"time":"2026-11-05T14:03:50.302737Z"},{"time":"2026-11-05T14:03:50.309866Z"},2,{"time":"2026-11-05T14:03:50.302737Z"},{"time":"2023-01-01T00:00:00Z"},{"float":200},2,5,"resource2",{"time":"2026-11-05T14:03:50.301118Z"},{"time":"2026-11-05T14:03:50.313002Z"}]],"sql_ref":"selectAccountSubscriptions_4689783","columns_ref":"accountSubscriptionsFields_7dcb678"},
{"rows":[[1,"user-uuid",{"float":200},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_715ade9","columns_ref":"accountUsersFields_20bcd5c"},
{"rows":[[1,"user-uuid",{"float":200},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_3722ef3","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = '4d48ec45-40a4-5f7f-b262-1e088d7680d4')","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"update account_users set balance=balance + -200 where user_uuid='user-uuid'","affected":1},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '4d48ec45-40a4-5f7f-b262-1e088d7680d4', 'user-uuid', -200, 4, DEFAULT, '{{timestamp}}', 'resource2', '{{timestamp}}', 200, '', 0, 0, 'resource2', '', 5, '{{timestamp}}', 1, 'month', '', 'balance', 0, FALSE, -200, DEFAULT, DEFAULT, 0, 0, 0, 0, 0, 0, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 200, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"quota\", \"sub_bill_id\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.314075+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.314075+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.314075+00:00"}],"rows":[[4,null,null,null,"",0,null,null,"","",{"float":0},null,{"float":0},null,null,"",0,null,null]],"columns_ref":"accountStatementsFields_aa57ca2"},
{"sql":"UPDATE \"account_subscriptions\" AS \"account_subscription\" SET \"user_uuid\" = 'user-uuid', \"sku_type\" = 2, \"price_id\" = 5, \"resource_id\" = 'resource2', \"status\" = 'active', \"action_user\" = '', \"start_at\" = '{{timestamp}}', \"end_at\" = '{{timestamp}}', \"last_bill_id\" = 0, \"last_period_start\" = '{{timestamp}}', \"last_period_end\" = '{{timestamp}}', \"amount_paid_total\" = 400, \"amount_paid_count\" = 3, \"next_price_id\" = 5, \"next_resource_id\" = 'resource2', \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.314075+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.309866+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.314075+00:00"},{"kind":"timestamp","value":"2026-12-05 14:03:50+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.314933+00:00"}],"affected":1},
{"sql":"INSERT INTO \"account_subscription_bills\" (\"id\", \"sub_id\", \"event_uuid\", \"user_uuid\", \"amount_paid\", \"status\", \"reason\", \"period_start\", \"period_end\", \"price_id\", \"resource_id\", \"explain\", \"sku_type\", \"discount\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, '4d48ec45-40a4-5f7f-b262-1e088d7680d4', 'user-uuid', 200, 'paid', 'subscription_create', '{{timestamp}}', '{{timestamp}}', 5, 'resource2', DEFAULT, 2, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"explain\", \"discount\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.314075+00:00"},{"kind":"timestamp","value":"2026-12-05 14:03:50+00:00"}],"columns":["id","explain","discount","created_at","updated_at"],"rows":[[4,null,null,{"time":"2026-11-05T14:03:50.313185Z"},{"time":"2026-11-05T14:03:50.313185Z"}]]},
{"sql":"UPDATE \"account_subscriptions\" AS \"account_subscription\" SET \"user_uuid\" = 'user-uuid', \"sku_type\" = 2, \"price_id\" = 5, \"resource_id\" = 'resource2', \"status\" = 'active', \"action_user\" = '', \"start_at\" = '{{timestamp}}', \"end_at\" = '{{timestamp}}', \"last_bill_id\" = 4, \"last_period_start\" = '{{timestamp}}', \"last_period_end\" = '{{timestamp}}', \"amount_paid_total\" = 400, \"amount_paid_count\" = 3, \"next_price_id\" = 5, \"next_resource_id\" = 'resource2', \"updated_at\" = '{{timestamp}}' WHERE (\"account_subscription\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 14:03:50.314075+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.309866+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.314075+00:00"},{"kind":"timestamp","value":"2026-12-05 14:03:50+00:00"},{"kind":"timestamp","value":"2026-11-05 14:03:50.315331+00:00"}],"affected":1},
{"sql_ref":"selectAccountSubscriptionUsages_d5a37b4","columns_ref":"accountSubscriptionUsagesFields_251357f"},
{"sql":"INSERT INTO \"account_subscription_usages\" (\"id\", \"user_uuid\", \"resource_id\", \"resource_name\", \"customer_id\", \"used\", \"quota\", \"savings\", \"bill_id\", \"bill_month\", \"value_type\", \"sku_type\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-uuid', '', '', '', 0, 0, 0, 4, DEFAULT, 1, 2, DEFAULT, DEFAULT) RETURNING \"id\", \"bill_month\", \"created_at\", \"updated_at\"","columns":["id","bill_month","created_at","updated_at"],"rows":[[4,null,{"time":"2026-11-05T14:03:50.313185Z"},{"time":"2026-11-05T14:03:50.313185Z"}]]},
{"tx":"commit"}
]`,
		},
	},
})
