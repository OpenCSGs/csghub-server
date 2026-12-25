package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

// TestBillDetailDBStore_CreateBillDetails_OverlappingOrders checks business outcomes and ordered SQL calls with mocks.
func TestBillDetailDBStore_CreateBillDetails_OverlappingOrders(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesPaymentBillDetailTestContracts)
	ctx := context.TODO()

	store := database.NewBillDetailDBStoreWithDB(db)

	// Prepare a base BillSummaryID to associate with details.
	// Only the association identifier is needed for this insert contract.
	billSummaryID := int64(12345)

	// Create a set of details, with some duplicates.
	// We'll simulate duplicates by including the same PayOrderIDs in multiple sets.
	detailsSet1 := []*database.BillDetailDB{
		{
			BillSummaryID:   billSummaryID,
			PayOrderID:      "order-100",
			MerchantOrderID: "merchant-100",
			BusinessType:    "typeA",
			ProductName:     "ProductA",
			CreateTime:      time.Now(),
			CompleteTime:    time.Now(),
			PayUser:         "user1",
			OrderAmount:     100.0,
			MerchantReceive: 90.0,
			ServiceFee:      10.0,
			Currency:        "CNY",
		},
		{
			BillSummaryID:   billSummaryID,
			PayOrderID:      "order-101",
			MerchantOrderID: "merchant-101",
			BusinessType:    "typeB",
			ProductName:     "ProductB",
			CreateTime:      time.Now(),
			CompleteTime:    time.Now(),
			PayUser:         "user2",
			OrderAmount:     200.0,
			MerchantReceive: 180.0,
			ServiceFee:      20.0,
			Currency:        "CNY",
		},
	}

	detailsSet2 := []*database.BillDetailDB{
		// "order-101" is duplicated here
		{
			BillSummaryID:   billSummaryID,
			PayOrderID:      "order-101",
			MerchantOrderID: "merchant-101",
			BusinessType:    "typeB",
			ProductName:     "ProductB",
			CreateTime:      time.Now(),
			CompleteTime:    time.Now(),
			PayUser:         "user2",
			OrderAmount:     200.0,
			MerchantReceive: 180.0,
			ServiceFee:      20.0,
			Currency:        "CNY",
		},
		{
			BillSummaryID:   billSummaryID,
			PayOrderID:      "order-102",
			MerchantOrderID: "merchant-102",
			BusinessType:    "typeC",
			ProductName:     "ProductC",
			CreateTime:      time.Now(),
			CompleteTime:    time.Now(),
			PayUser:         "user3",
			OrderAmount:     300.0,
			MerchantReceive: 270.0,
			ServiceFee:      30.0,
			Currency:        "CNY",
		},
	}

	require.NoError(t, store.CreateBillDetails(ctx, detailsSet1))
	require.NoError(t, store.CreateBillDetails(ctx, detailsSet2))
	require.NoError(t, store.CreateBillDetails(ctx, detailsSet1))

	// Verify that the database contains only the unique records: order-100, order-101, and order-102.
	var finalRecords []database.BillDetailDB
	err := db.Operator.Core.NewSelect().
		Model(&finalRecords).
		Where("bill_summary_id = ?", billSummaryID).
		Order("pay_order_id ASC").
		Scan(ctx)
	require.NoError(t, err, "Select query should succeed")

	require.Len(t, finalRecords, 3, "There should be exactly 3 unique records inserted")

	payOrderIDs := []string{finalRecords[0].PayOrderID, finalRecords[1].PayOrderID, finalRecords[2].PayOrderID}
	require.Contains(t, payOrderIDs, "order-100", "The first record set's unique order should exist")
	require.Contains(t, payOrderIDs, "order-101", "The common order present in both sets should only appear once")
	require.Contains(t, payOrderIDs, "order-102", "The second record set's unique order should exist")
}

// sqlFixturesPaymentBillDetailTestContracts keeps the mock SQL contracts in the owning test file.
var sqlFixturesPaymentBillDetailTestContracts = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectPaymentBillDetail_789641e": `SELECT "pbd"."id", "pbd"."bill_summary_id", "pbd"."pay_order_id", "pbd"."merchant_order_id", "pbd"."business_type", "pbd"."product_name", "pbd"."create_time", "pbd"."complete_time", "pbd"."pay_user", "pbd"."order_amount", "pbd"."merchant_receive", "pbd"."service_fee", "pbd"."currency", "pbd"."remark", "pbd"."created_at", "pbd"."updated_at" FROM "payment_bill_detail" AS "pbd" WHERE (bill_summary_id = 12345) AND (pay_order_id IN ('order-100', 'order-101'))`,
	},
	Columns: map[string][]string{
		"paymentBillDetailFields_b34381d": {"id", "bill_summary_id", "pay_order_id", "merchant_order_id", "business_type", "product_name", "create_time", "complete_time", "pay_user", "order_amount", "merchant_receive", "service_fee", "currency", "remark", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestBillDetailDBStore_CreateBillDetails_OverlappingOrders": {
			"default": `[
{"rows":[],"sql_ref":"selectPaymentBillDetail_789641e","columns_ref":"paymentBillDetailFields_b34381d"},
{"columns":["id","created_at","updated_at"],"sql":"INSERT INTO \"payment_bill_detail\" AS \"pbd\" (\"id\", \"bill_summary_id\", \"pay_order_id\", \"merchant_order_id\", \"business_type\", \"product_name\", \"create_time\", \"complete_time\", \"pay_user\", \"order_amount\", \"merchant_receive\", \"service_fee\", \"currency\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 12345, 'order-100', 'merchant-100', 'typeA', 'ProductA', '{{timestamp}}', '{{timestamp}}', 'user1', 100, 90, 10, 'CNY', '', DEFAULT, DEFAULT), (DEFAULT, 12345, 'order-101', 'merchant-101', 'typeB', 'ProductB', '{{timestamp}}', '{{timestamp}}', 'user2', 200, 180, 20, 'CNY', '', DEFAULT, DEFAULT) ON CONFLICT (bill_summary_id, pay_order_id) DO NOTHING RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.502866+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.502866+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.502866+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.502866+00:00"}],"rows":[
  [1,{"clock_offset_us":2853},{"clock_offset_us":2853}],
  [2,{"clock_offset_us":2853},{"clock_offset_us":2853}]
]},
{"rows":[[2,12345,"order-101","merchant-101","typeB","ProductB",{"time":"2026-11-14T06:00:00.502866Z"},{"time":"2026-11-14T06:00:00.502866Z"},"user2",{"float":200},{"float":180},{"float":20},"CNY","",{"clock_offset_us":2853},{"clock_offset_us":2853}]],"sql":"SELECT \"pbd\".\"id\", \"pbd\".\"bill_summary_id\", \"pbd\".\"pay_order_id\", \"pbd\".\"merchant_order_id\", \"pbd\".\"business_type\", \"pbd\".\"product_name\", \"pbd\".\"create_time\", \"pbd\".\"complete_time\", \"pbd\".\"pay_user\", \"pbd\".\"order_amount\", \"pbd\".\"merchant_receive\", \"pbd\".\"service_fee\", \"pbd\".\"currency\", \"pbd\".\"remark\", \"pbd\".\"created_at\", \"pbd\".\"updated_at\" FROM \"payment_bill_detail\" AS \"pbd\" WHERE (bill_summary_id = 12345) AND (pay_order_id IN ('order-101', 'order-102'))","columns_ref":"paymentBillDetailFields_b34381d"},
{"columns":["id","created_at","updated_at"],"rows":[[3,{"clock_offset_us":2853},{"clock_offset_us":2853}]],"sql":"INSERT INTO \"payment_bill_detail\" AS \"pbd\" (\"id\", \"bill_summary_id\", \"pay_order_id\", \"merchant_order_id\", \"business_type\", \"product_name\", \"create_time\", \"complete_time\", \"pay_user\", \"order_amount\", \"merchant_receive\", \"service_fee\", \"currency\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 12345, 'order-102', 'merchant-102', 'typeC', 'ProductC', '{{timestamp}}', '{{timestamp}}', 'user3', 300, 270, 30, 'CNY', '', DEFAULT, DEFAULT) ON CONFLICT (bill_summary_id, pay_order_id) DO NOTHING RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.502866+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.502866+00:00"}]},
{"sql_ref":"selectPaymentBillDetail_789641e","columns_ref":"paymentBillDetailFields_b34381d","rows":[
  [1,12345,"order-100","merchant-100","typeA","ProductA",{"time":"2026-11-14T06:00:00.502866Z"},{"time":"2026-11-14T06:00:00.502866Z"},"user1",{"float":100},{"float":90},{"float":10},"CNY","",{"clock_offset_us":2853},{"clock_offset_us":2853}],
  [2,12345,"order-101","merchant-101","typeB","ProductB",{"time":"2026-11-14T06:00:00.502866Z"},{"time":"2026-11-14T06:00:00.502866Z"},"user2",{"float":200},{"float":180},{"float":20},"CNY","",{"clock_offset_us":2853},{"clock_offset_us":2853}]
]},
{"sql":"SELECT \"pbd\".\"id\", \"pbd\".\"bill_summary_id\", \"pbd\".\"pay_order_id\", \"pbd\".\"merchant_order_id\", \"pbd\".\"business_type\", \"pbd\".\"product_name\", \"pbd\".\"create_time\", \"pbd\".\"complete_time\", \"pbd\".\"pay_user\", \"pbd\".\"order_amount\", \"pbd\".\"merchant_receive\", \"pbd\".\"service_fee\", \"pbd\".\"currency\", \"pbd\".\"remark\", \"pbd\".\"created_at\", \"pbd\".\"updated_at\" FROM \"payment_bill_detail\" AS \"pbd\" WHERE (bill_summary_id = 12345) ORDER BY \"pay_order_id\" ASC","columns_ref":"paymentBillDetailFields_b34381d","rows":[
  [1,12345,"order-100","merchant-100","typeA","ProductA",{"time":"2026-11-14T06:00:00.502866Z"},{"time":"2026-11-14T06:00:00.502866Z"},"user1",{"float":100},{"float":90},{"float":10},"CNY","",{"clock_offset_us":2853},{"clock_offset_us":2853}],
  [2,12345,"order-101","merchant-101","typeB","ProductB",{"time":"2026-11-14T06:00:00.502866Z"},{"time":"2026-11-14T06:00:00.502866Z"},"user2",{"float":200},{"float":180},{"float":20},"CNY","",{"clock_offset_us":2853},{"clock_offset_us":2853}],
  [3,12345,"order-102","merchant-102","typeC","ProductC",{"time":"2026-11-14T06:00:00.502866Z"},{"time":"2026-11-14T06:00:00.502866Z"},"user3",{"float":300},{"float":270},{"float":30},"CNY","",{"clock_offset_us":2853},{"clock_offset_us":2853}]
]}
]`,
		},
	},
})
