package database_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/utils/payment/consts"
)

// createTestInvoice creates a test invoice instance.
func createTestInvoice() *database.AccountInvoice {
	return &database.AccountInvoice{
		UserUUID:       "test-user",
		TitleType:      database.TitleTypeEnterpriseOrdinary,
		InvoiceType:    database.InvoiceTypeOrdinary,
		BillCycle:      "2024-04",
		InvoiceTitle:   "Test Invoice",
		ApplyTime:      time.Now(),
		InvoiceAmount:  100.0,
		Status:         database.InvoiceStatusProcessing,
		Reason:         "",
		InvoiceDate:    time.Now(),
		InvoiceURL:     "https://example.com/invoice.pdf",
		TaxpayerID:     "1234567890",
		BankName:       "Test Bank",
		BankAccount:    "1234567890123456",
		RegisteredAddr: "Test Address",
		ContactPhone:   "1234567890",
		Email:          "test@example.com",
	}
}

// createTestRecharge creates a paid test recharge instance.
func createTestRecharge(uuid string) *database.AccountRecharge {
	return &database.AccountRecharge{
		RechargeUUID:  uuid,
		OrderNo:       "order-" + uuid,
		UserUUID:      "test-user",
		FromUserUUID:  "test-user",
		Amount:        10000,
		Currency:      "CNY",
		Channel:       consts.ChannelAlipay,
		PaymentUUID:   "payment-" + uuid,
		Succeeded:     true,
		TimeSucceeded: time.Date(2024, 5, 10, 12, 0, 0, 0, time.UTC),
	}
}

// persistTestRecharges inserts the given recharges into account_recharges so
// that invoice creation can lock and validate them.
func persistTestRecharges(t *testing.T, db *database.DB, recharges ...*database.AccountRecharge) {
	t.Helper()
	rechargeStore := database.NewAccountRechargeStoreWithDB(db)
	for _, recharge := range recharges {
		require.Nil(t, rechargeStore.CreateRecharge(context.TODO(), recharge))
	}
}

// createTestInvoiceTitle creates a test invoice title instance.
func createTestInvoiceTitle() *database.AccountInvoiceTitle {
	return &database.AccountInvoiceTitle{
		UserUUID:     "test-user",
		Title:        "Test Title",
		TitleType:    database.TitleTypeEnterpriseOrdinary,
		TaxID:        "1234567890",
		Address:      "Test Address",
		BankName:     "Test Bank",
		BankAccount:  "1234567890123456",
		ContactPhone: "1234567890",
		Email:        "test@example.com",
		IsDefault:    true,
	}
}

func TestCreateInvoiceWithRecharges(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)
	invoice := createTestInvoice()
	invoice.BillCycle = "" // recharge-based invoice
	recharges := []*database.AccountRecharge{createTestRecharge("r-1"), createTestRecharge("r-2")}
	persistTestRecharges(t, db, recharges...)

	err := store.CreateInvoiceWithRecharges(ctx, invoice, recharges)
	require.Nil(t, err)
	require.NotZero(t, invoice.ID)

	links, err := store.ListInvoiceRecharges(ctx, int64(invoice.ID))
	require.Nil(t, err)
	require.Len(t, links, 2)
	require.Equal(t, "order-r-1", links[0].OrderNo)
	require.Equal(t, "order-r-2", links[1].OrderNo)
	require.Equal(t, int64(10000), links[0].AmountCents)
	require.Equal(t, "CNY", links[0].Currency)
	require.Equal(t, "test-user", links[0].UserUUID)
	require.Equal(t, string(consts.ChannelAlipay), links[0].PaymentChannel)
	require.Equal(t, recharges[0].TimeSucceeded, links[0].RechargeTime.Time)
}

func TestCreateInvoiceWithRechargesRequiresRecharges(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)
	err := store.CreateInvoiceWithRecharges(ctx, createTestInvoice(), nil)
	require.NotNil(t, err)
}

func TestCreateInvoiceWithRechargesRetryAfterFailed(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)
	recharge := createTestRecharge("r-retry")
	persistTestRecharges(t, db, recharge)

	first := createTestInvoice()
	first.BillCycle = ""
	require.Nil(t, store.CreateInvoiceWithRecharges(ctx, first, []*database.AccountRecharge{recharge}))

	// admin rejects the first invoice, which frees the order for a new
	// application; the same order may be linked again
	first.Status = database.InvoiceStatusFailed
	first.Reason = "wrong title"
	require.Nil(t, store.UpdateInvoice(ctx, first))

	second := createTestInvoice()
	second.BillCycle = ""
	second.InvoiceTitle = "Fixed Title"
	require.Nil(t, store.CreateInvoiceWithRecharges(ctx, second, []*database.AccountRecharge{recharge}))

	links, err := store.ListInvoiceRecharges(ctx, int64(second.ID))
	require.Nil(t, err)
	require.Len(t, links, 1)
	require.Equal(t, "order-r-retry", links[0].OrderNo)
}

func TestCreateInvoiceWithRechargesRejectsAlreadyInvoiced(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)
	recharge := createTestRecharge("r-dup")
	persistTestRecharges(t, db, recharge)

	first := createTestInvoice()
	first.BillCycle = ""
	require.Nil(t, store.CreateInvoiceWithRecharges(ctx, first, []*database.AccountRecharge{recharge}))

	// the order is already attached to the processing invoice above
	second := createTestInvoice()
	second.BillCycle = ""
	err := store.CreateInvoiceWithRecharges(ctx, second, []*database.AccountRecharge{recharge})
	require.ErrorIs(t, err, database.ErrRechargeNotInvoicable)
}

// TestCreateInvoiceWithRechargesRejectsInvoicedOrder checks business outcomes and ordered SQL calls with mocks.
func TestCreateInvoiceWithRechargesRejectsInvoicedOrder(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)
	ctx := context.Background()
	store := database.NewAccountInvoiceStoreWithDB(db)
	recharge := createTestRecharge("recharge-idempotent")
	persistTestRecharges(t, db, recharge)
	first := createTestInvoice()
	first.BillCycle = ""
	require.NoError(t, store.CreateInvoiceWithRecharges(ctx, first, []*database.AccountRecharge{recharge}))
	again := createTestInvoice()
	again.BillCycle = ""
	require.ErrorIs(t, store.CreateInvoiceWithRecharges(ctx, again, []*database.AccountRecharge{recharge}), database.ErrRechargeNotInvoicable)
	require.Positive(t, first.ID)
	require.Zero(t, again.ID)
}

func TestUpdateInvoice(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)
	recharge := createTestRecharge("r-update")
	persistTestRecharges(t, db, recharge)
	invoice := createTestInvoice()
	err := store.CreateInvoiceWithRecharges(ctx, invoice, []*database.AccountRecharge{recharge})
	require.Nil(t, err)

	invoice.InvoiceAmount = 200.0
	err = store.UpdateInvoice(ctx, invoice)
	require.Nil(t, err)

	updated, err := store.GetInvoice(ctx, int64(invoice.ID))
	require.Nil(t, err)
	require.NotNil(t, updated)
	require.Equal(t, 200.0, updated.InvoiceAmount)
}

func TestUpdateInvoiceNotFailed(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)
	recharge := createTestRecharge("r-update-notfailed")
	persistTestRecharges(t, db, recharge)
	invoice := createTestInvoice()
	err := store.CreateInvoiceWithRecharges(ctx, invoice, []*database.AccountRecharge{recharge})
	require.Nil(t, err)

	// while not failed the update goes through, including the transition to
	// the terminal failed state itself
	invoice.InvoiceAmount = 200.0
	invoice.Status = database.InvoiceStatusFailed
	invoice.Reason = "rejected by tax bureau"
	updated, err := store.UpdateInvoiceNotFailed(ctx, invoice)
	require.Nil(t, err)
	require.True(t, updated)

	// a later update trying to revive the failed invoice updates no rows
	invoice.Status = database.InvoiceStatusIssued
	invoice.InvoiceURL = "https://example.com/inv.pdf"
	updated, err = store.UpdateInvoiceNotFailed(ctx, invoice)
	require.Nil(t, err)
	require.False(t, updated)

	stored, err := store.GetInvoice(ctx, int64(invoice.ID))
	require.Nil(t, err)
	require.NotNil(t, stored)
	require.Equal(t, database.InvoiceStatusFailed, stored.Status)
	require.Equal(t, "rejected by tax bureau", stored.Reason)
}

func TestUpdateInvoiceEmailSendStatus(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)
	recharge := createTestRecharge("r-email-send-status")
	persistTestRecharges(t, db, recharge)
	invoice := createTestInvoice()
	invoice.BillCycle = ""
	require.Nil(t, store.CreateInvoiceWithRecharges(ctx, invoice, []*database.AccountRecharge{recharge}))

	sentAt := time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC)

	// A successful send records both the status and the timestamp.
	require.Nil(t, store.UpdateInvoiceEmailSendStatus(ctx, int64(invoice.ID), database.InvoiceEmailSendStatusSent, sentAt))
	stored, err := store.GetInvoice(ctx, int64(invoice.ID))
	require.Nil(t, err)
	require.Equal(t, database.InvoiceEmailSendStatusSent, stored.EmailSendStatus)
	require.False(t, stored.EmailSentAt.IsZero())
	sentAtStored := stored.EmailSentAt.Time

	// A failed send records the status but leaves the previous timestamp
	// untouched, because the caller passes a zero time.
	require.Nil(t, store.UpdateInvoiceEmailSendStatus(ctx, int64(invoice.ID), database.InvoiceEmailSendStatusFailed, time.Time{}))
	stored, err = store.GetInvoice(ctx, int64(invoice.ID))
	require.Nil(t, err)
	require.Equal(t, database.InvoiceEmailSendStatusFailed, stored.EmailSendStatus)
	require.False(t, stored.EmailSentAt.IsZero())
	require.True(t, stored.EmailSentAt.Time.Equal(sentAtStored))
}

func TestCreateInvoiceEmailSentAtIsNull(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)
	recharge := createTestRecharge("r-email-sent-at-null")
	persistTestRecharges(t, db, recharge)
	invoice := createTestInvoice()
	invoice.BillCycle = ""
	require.Nil(t, store.CreateInvoiceWithRecharges(ctx, invoice, []*database.AccountRecharge{recharge}))

	// A newly created invoice has no successful email send, so email_sent_at
	// must remain NULL rather than a zero timestamp.
	stored, err := store.GetInvoice(ctx, int64(invoice.ID))
	require.Nil(t, err)
	require.Equal(t, database.InvoiceEmailSendStatusNone, stored.EmailSendStatus)
	require.True(t, stored.EmailSentAt.IsZero())
}

func TestListInvoices(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)

	// Insert test invoice data
	testInvoices := []*database.AccountInvoice{
		createTestInvoice(),
		createTestInvoice(),
	}
	testInvoices[1].InvoiceTitle = "Test Invoice 2"
	testInvoices[1].BillCycle = "2024-04"

	persistTestRecharges(t, db,
		createTestRecharge("r-list-0"),
		createTestRecharge("r-list-1"),
	)
	for i, invoice := range testInvoices {
		err := store.CreateInvoiceWithRecharges(ctx, invoice, []*database.AccountRecharge{createTestRecharge(fmt.Sprintf("r-list-%d", i))})
		require.Nil(t, err)
	}

	params := database.InvoiceListParams{
		UserUUID: "test-user",
		Page:     1,
		PageSize: 10,
	}

	invoices, count, err := store.ListInvoices(ctx, params)
	require.Nil(t, err)
	require.GreaterOrEqual(t, count, 1) // At least one record
	require.NotNil(t, invoices)
	require.GreaterOrEqual(t, len(invoices), 1) // Return at least one invoice record
}

// TestGetInvoicableRecharges owns setup and SQL expectations for each selected scenario.
func TestGetInvoicableRecharges(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountInvoices.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

		ctx := context.TODO()

		invoiceStore := database.NewAccountInvoiceStoreWithDB(db)
		rechargeStore := database.NewAccountRechargeStoreWithDB(db)

		recharges := map[string]*database.AccountRecharge{
			"paid":     createTestRecharge("r-paid"),     // succeeded, not invoiced
			"unpaid":   createTestRecharge("r-unpaid"),   // succeeded=false
			"closed":   createTestRecharge("r-closed"),   // closed=true
			"invoiced": createTestRecharge("r-invoiced"), // attached to an issued invoice
			"failed":   createTestRecharge("r-failed"),   // attached to a failed invoice, still invoicable
			"other":    createTestRecharge("r-other"),    // another user
		}
		recharges["unpaid"].Succeeded = false
		recharges["closed"].Closed = true
		recharges["other"].UserUUID = "other-user"
		recharges["paid"].TimeSucceeded = time.Date(2024, 5, 10, 12, 0, 0, 0, time.UTC)
		recharges["failed"].TimeSucceeded = time.Date(2024, 4, 20, 12, 0, 0, 0, time.UTC)
		for _, key := range []string{"paid", "unpaid", "closed", "invoiced", "failed", "other"} {
			recharge := recharges[key]
			require.Nil(t, rechargeStore.CreateRecharge(ctx, recharge))
		}

		// attach recharges to invoices so the exclusion subquery kicks in
		issued := createTestInvoice()
		issued.Status = database.InvoiceStatusIssued
		issued.BillCycle = ""
		require.Nil(t, invoiceStore.CreateInvoiceWithRecharges(ctx, issued, []*database.AccountRecharge{recharges["invoiced"]}))
		failed := createTestInvoice()
		failed.Status = database.InvoiceStatusFailed
		failed.BillCycle = ""
		require.Nil(t, invoiceStore.CreateInvoiceWithRecharges(ctx, failed, []*database.AccountRecharge{recharges["failed"]}))

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Only paid, unclosed and not invoiced recharges of the user", Run: func() {
			rows, count, err := invoiceStore.GetInvoicableRecharges(ctx, database.InvoicableRechargeFilter{UserUUID: "test-user"})
			require.Nil(t, err)
			require.Equal(t, 2, count)
			require.Len(t, rows, 2)
			orderNos := []string{rows[0].OrderNo, rows[1].OrderNo}
			require.ElementsMatch(t, []string{"order-r-paid", "order-r-failed"}, orderNos)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Filter by order numbers", Run: func() {
			rows, count, err := invoiceStore.GetInvoicableRecharges(ctx, database.InvoicableRechargeFilter{
				UserUUID: "test-user",
				OrderNos: []string{"order-r-paid"},
			})
			require.Nil(t, err)
			require.Equal(t, 1, count)
			require.Len(t, rows, 1)
			require.Equal(t, "order-r-paid", rows[0].OrderNo)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Paginate", Run: func() {
			rows, count, err := invoiceStore.GetInvoicableRecharges(ctx, database.InvoicableRechargeFilter{
				UserUUID: "test-user",
				Page:     1,
				PageSize: 1,
			})
			require.Nil(t, err)
			require.Equal(t, 2, count)
			require.Len(t, rows, 1)
		}})
		return fixtureCases
	})
}

func TestGetBillingSummary(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

	ctx := context.TODO()

	invoiceStore := database.NewAccountInvoiceStoreWithDB(db)
	rechargeStore := database.NewAccountRechargeStoreWithDB(db)

	// paid recharges without an invoice: 100 + 250 = 350 yuan uninvoiced
	paid1 := createTestRecharge("r-sum-paid1")
	paid2 := createTestRecharge("r-sum-paid2")
	paid2.Amount = 25000
	// excluded from the uninvoiced sum: unpaid, closed, the one attached to the
	// issued invoice, and another user's recharge. The recharge attached to the
	// failed invoice is released and still counts: 100 + 250 + 100 = 450 yuan.
	unpaid := createTestRecharge("r-sum-unpaid")
	unpaid.Succeeded = false
	closed := createTestRecharge("r-sum-closed")
	closed.Closed = true
	onFailedInvoice := createTestRecharge("r-sum-failedinv")
	otherUser := createTestRecharge("r-sum-other")
	otherUser.UserUUID = "other-user"
	recharges := []*database.AccountRecharge{paid1, paid2, unpaid, closed, onFailedInvoice, otherUser}
	for _, recharge := range recharges {
		require.Nil(t, rechargeStore.CreateRecharge(ctx, recharge))
	}

	// issued invoice of 100 yuan keeps its recharge out of the uninvoiced sum
	invoicedRecharge := createTestRecharge("r-sum-invoiced")
	require.Nil(t, rechargeStore.CreateRecharge(ctx, invoicedRecharge))
	issued := createTestInvoice()
	issued.Status = database.InvoiceStatusIssued
	issued.BillCycle = ""
	require.Nil(t, invoiceStore.CreateInvoiceWithRecharges(ctx, issued, []*database.AccountRecharge{invoicedRecharge}))

	// failed invoices are excluded from the invoiced sum
	failed := createTestInvoice()
	failed.Status = database.InvoiceStatusFailed
	failed.InvoiceAmount = 50.0
	failed.BillCycle = ""
	require.Nil(t, invoiceStore.CreateInvoiceWithRecharges(ctx, failed, []*database.AccountRecharge{onFailedInvoice}))

	summary, err := invoiceStore.GetBillingSummary(ctx, database.BillingSummaryParams{UserUUID: "test-user"})
	require.Nil(t, err)
	require.Equal(t, 450.0, summary.UninvoicedAmount)
	require.Equal(t, 100.0, summary.InvoicedAmount)

	otherSummary, err := invoiceStore.GetBillingSummary(ctx, database.BillingSummaryParams{UserUUID: "other-user"})
	require.Nil(t, err)
	require.Equal(t, 100.0, otherSummary.UninvoicedAmount)
	require.Equal(t, 0.0, otherSummary.InvoicedAmount)
}

// TestListInvoiceRechargesByInvoiceIDs owns setup and SQL expectations for each selected scenario.
func TestListInvoiceRechargesByInvoiceIDs(t *testing.T) {
	t.Parallel()
	sqlFixturesAccountInvoices.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)

		ctx := context.TODO()

		store := database.NewAccountInvoiceStoreWithDB(db)
		persistTestRecharges(t, db,
			createTestRecharge("r-batch-1"),
			createTestRecharge("r-batch-2"),
			createTestRecharge("r-batch-3"),
		)

		invoice1 := createTestInvoice()
		invoice1.BillCycle = ""
		require.Nil(t, store.CreateInvoiceWithRecharges(ctx, invoice1, []*database.AccountRecharge{
			createTestRecharge("r-batch-1"),
			createTestRecharge("r-batch-2"),
		}))
		invoice2 := createTestInvoice()
		invoice2.BillCycle = ""
		require.Nil(t, store.CreateInvoiceWithRecharges(ctx, invoice2, []*database.AccountRecharge{
			createTestRecharge("r-batch-3"),
		}))

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "List across invoices ordered by link id", Run: func() {
			links, err := store.ListInvoiceRechargesByInvoiceIDs(ctx, []int64{int64(invoice1.ID), int64(invoice2.ID)})
			require.Nil(t, err)
			require.Len(t, links, 3)
			require.Equal(t, []string{"order-r-batch-1", "order-r-batch-2", "order-r-batch-3"},
				[]string{links[0].OrderNo, links[1].OrderNo, links[2].OrderNo})
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "Empty invoice ids returns no links", Run: func() {
			links, err := store.ListInvoiceRechargesByInvoiceIDs(ctx, nil)
			require.Nil(t, err)
			require.Empty(t, links)
		}})
		return fixtureCases
	})
}

func TestCreateInvoiceTitle(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)
	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)
	title := createTestInvoiceTitle()

	err := store.CreateInvoiceTitle(ctx, title)
	require.Nil(t, err)
}

func TestUpdateInvoiceTitle(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)
	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)
	title := createTestInvoiceTitle()

	// First create the invoice title
	err := store.CreateInvoiceTitle(ctx, title)
	require.Nil(t, err)

	// Update the invoice title information
	title.Title = "Updated Test Title"
	err = store.UpdateInvoiceTitle(ctx, title)
	require.Nil(t, err)
}

func TestListInvoiceTitles(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAccountInvoices)
	ctx := context.TODO()

	store := database.NewAccountInvoiceStoreWithDB(db)

	// Insert test invoice title data
	testTitles := []*database.AccountInvoiceTitle{
		{
			UserUUID:     "test-user",
			Title:        "Test Title 1",
			TitleType:    database.TitleTypeEnterpriseOrdinary,
			TaxID:        "1234567890",
			Address:      "Test Address 1",
			BankName:     "Test Bank",
			BankAccount:  "1234567890123456",
			ContactPhone: "1234567890",
			Email:        "test@example.com",
			IsDefault:    true,
		},
		{
			UserUUID:     "test-user",
			Title:        "Test Title 2",
			TitleType:    database.TitleTypeEnterpriseOrdinary,
			TaxID:        "0987654321",
			Address:      "Test Address 2",
			BankName:     "Test Bank",
			BankAccount:  "6543210987654321",
			ContactPhone: "0987654321",
			Email:        "test2@example.com",
			IsDefault:    false,
		},
	}

	for _, title := range testTitles {
		err := store.CreateInvoiceTitle(ctx, title)
		require.Nil(t, err)
	}

	params := database.InvoiceListParams{
		UserUUID: "test-user",
		Page:     1,
		PageSize: 10,
	}

	titles, count, err := store.ListInvoiceTitles(ctx, params)
	require.Nil(t, err)
	require.GreaterOrEqual(t, count, 1) // At least one record
	require.NotNil(t, titles)
	require.GreaterOrEqual(t, len(titles), 1) // Return at least one invoice title record
}

// sqlFixturesAccountInvoices shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountInvoices = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectUsers_ac6dfbc":                `SELECT "user"."login_frozen" FROM "users" AS "user" WHERE (("user".id IN (SELECT user_id FROM namespaces WHERE uuid = 'test-user' AND namespace_type = 'user' AND deleted_at IS NULL) OR ("user".uuid = 'test-user' AND NOT EXISTS (SELECT 1 FROM namespaces WHERE uuid = 'test-user')))) AND "user"."deleted_at" IS NULL FOR UPDATE`,
		"selectStatement_fe3f433":            `SELECT pg_advisory_xact_lock(hashtextextended('test-user', 0))`,
		"insertAccountInvoices_36e7ae6":      `INSERT INTO "account_invoices" ("id", "user_uuid", "user_name", "title_type", "invoice_type", "bill_cycle", "invoice_title", "apply_time", "invoice_amount", "status", "reason", "invoice_date", "invoice_url", "taxpayer_id", "bank_name", "bank_account", "registered_addr", "contact_phone", "email", "email_send_status", "email_sent_at", "created_at", "updated_at") VALUES (DEFAULT, 'test-user', '', 'enterprise_ordinary', 'ordinary', '', 'Test Invoice', '{{timestamp}}', 100, 'processing', '', '{{timestamp}}', 'https://example.com/invoice.pdf', '1234567890', 'Test Bank', '1234567890123456', 'Test Address', '1234567890', 'test@example.com', DEFAULT, NULL, DEFAULT, DEFAULT) RETURNING "id", "email_send_status", "created_at", "updated_at"`,
		"selectAccountRecharges_87fbbd5":     `SELECT "account_recharge"."recharge_uuid", "account_recharge"."order_no", "account_recharge"."user_uuid", "account_recharge"."from_user_uuid", "account_recharge"."amount", "account_recharge"."currency", "account_recharge"."channel", "account_recharge"."payment_uuid", "account_recharge"."succeeded", "account_recharge"."closed", "account_recharge"."time_succeeded", "account_recharge"."created_at", "account_recharge"."updated_at", "account_recharge"."description" FROM "account_recharges" AS "account_recharge" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-dup')) FOR UPDATE`,
		"selectAccountRecharges_e82b3ff":     `SELECT "account_recharge"."recharge_uuid", "account_recharge"."order_no", "account_recharge"."user_uuid", "account_recharge"."from_user_uuid", "account_recharge"."amount", "account_recharge"."currency", "account_recharge"."channel", "account_recharge"."payment_uuid", "account_recharge"."succeeded", "account_recharge"."closed", "account_recharge"."time_succeeded", "account_recharge"."created_at", "account_recharge"."updated_at", "account_recharge"."description" FROM "account_recharges" AS "account_recharge" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-retry')) FOR UPDATE`,
		"selectUsers_21ab14f":                `SELECT "user"."login_frozen" FROM "users" AS "user" WHERE (("user".id IN (SELECT user_id FROM namespaces WHERE uuid = 'other-user' AND namespace_type = 'user' AND deleted_at IS NULL) OR ("user".uuid = 'other-user' AND NOT EXISTS (SELECT 1 FROM namespaces WHERE uuid = 'other-user')))) AND "user"."deleted_at" IS NULL FOR UPDATE`,
		"insertAccountInvoices_0c12d13":      `INSERT INTO "account_invoices" ("id", "user_uuid", "user_name", "title_type", "invoice_type", "bill_cycle", "invoice_title", "apply_time", "invoice_amount", "status", "reason", "invoice_date", "invoice_url", "taxpayer_id", "bank_name", "bank_account", "registered_addr", "contact_phone", "email", "email_send_status", "email_sent_at", "created_at", "updated_at") VALUES (DEFAULT, 'test-user', '', 'enterprise_ordinary', 'ordinary', '', 'Test Invoice', '{{timestamp}}', 100, 'issued', '', '{{timestamp}}', 'https://example.com/invoice.pdf', '1234567890', 'Test Bank', '1234567890123456', 'Test Address', '1234567890', 'test@example.com', DEFAULT, NULL, DEFAULT, DEFAULT) RETURNING "id", "email_send_status", "created_at", "updated_at"`,
		"selectAccountRecharges_3631603":     `SELECT count(*) FROM "account_recharges" AS "account_recharge" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed'))`,
		"insertAccountInvoices_e634cfe":      `INSERT INTO "account_invoices" ("id", "user_uuid", "user_name", "title_type", "invoice_type", "bill_cycle", "invoice_title", "apply_time", "invoice_amount", "status", "reason", "invoice_date", "invoice_url", "taxpayer_id", "bank_name", "bank_account", "registered_addr", "contact_phone", "email", "email_send_status", "email_sent_at", "created_at", "updated_at") VALUES (DEFAULT, 'test-user', '', 'enterprise_ordinary', 'ordinary', '2024-04', 'Test Invoice', '{{timestamp}}', 100, 'processing', '', '{{timestamp}}', 'https://example.com/invoice.pdf', '1234567890', 'Test Bank', '1234567890123456', 'Test Address', '1234567890', 'test@example.com', DEFAULT, NULL, DEFAULT, DEFAULT) RETURNING "id", "email_send_status", "created_at", "updated_at"`,
		"selectAccountInvoices_4c311e1":      `SELECT "account_invoice"."id", "account_invoice"."user_uuid", "account_invoice"."user_name", "account_invoice"."title_type", "account_invoice"."invoice_type", "account_invoice"."bill_cycle", "account_invoice"."invoice_title", "account_invoice"."apply_time", "account_invoice"."invoice_amount", "account_invoice"."status", "account_invoice"."reason", "account_invoice"."invoice_date", "account_invoice"."invoice_url", "account_invoice"."taxpayer_id", "account_invoice"."bank_name", "account_invoice"."bank_account", "account_invoice"."registered_addr", "account_invoice"."contact_phone", "account_invoice"."email", "account_invoice"."email_send_status", "account_invoice"."email_sent_at", "account_invoice"."created_at", "account_invoice"."updated_at" FROM "account_invoices" AS "account_invoice" WHERE (id =7)`,
		"insertAccountInvoiceTitles_234f35e": `INSERT INTO "account_invoice_titles" ("id", "user_uuid", "user_name", "title", "title_type", "invoice_type", "tax_id", "address", "bank_name", "bank_account", "contact_phone", "email", "is_default", "created_at", "updated_at") VALUES (DEFAULT, 'test-user', '', 'Test Title', 'enterprise_ordinary', '', '1234567890', 'Test Address', 'Test Bank', '1234567890123456', '1234567890', 'test@example.com', TRUE, DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"selectAccountRecharges_5864ee1":     `SELECT "account_recharge"."recharge_uuid", "account_recharge"."order_no", "account_recharge"."user_uuid", "account_recharge"."from_user_uuid", "account_recharge"."amount", "account_recharge"."currency", "account_recharge"."channel", "account_recharge"."payment_uuid", "account_recharge"."succeeded", "account_recharge"."closed", "account_recharge"."time_succeeded", "account_recharge"."created_at", "account_recharge"."updated_at", "account_recharge"."description" FROM "account_recharges" AS "account_recharge" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-recharge-idempotent')) FOR UPDATE`,
	},
	Columns: map[string][]string{
		"accountRechargesFields_ab5f20c":        {"recharge_uuid", "order_no", "user_uuid", "from_user_uuid", "amount", "currency", "channel", "payment_uuid", "succeeded", "closed", "time_succeeded", "created_at", "updated_at", "description"},
		"accountInvoicesFields_c1ae893":         {"id", "user_uuid", "user_name", "title_type", "invoice_type", "bill_cycle", "invoice_title", "apply_time", "invoice_amount", "status", "reason", "invoice_date", "invoice_url", "taxpayer_id", "bank_name", "bank_account", "registered_addr", "contact_phone", "email", "email_send_status", "email_sent_at", "created_at", "updated_at"},
		"accountInvoiceRechargesFields_9f95bb5": {"id", "invoice_id", "recharge_uuid", "user_uuid", "amount_cents", "currency", "order_no", "recharge_time", "payment_channel", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestCreateInvoiceEmailSentAtIsNull": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-email-sent-at-null', 'order-r-email-sent-at-null', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-email-sent-at-null', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.669704Z"},{"time":"2026-11-04T17:38:08.669704Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-email-sent-at-null')) FOR UPDATE","rows":[["r-email-sent-at-null","order-r-email-sent-at-null","test-user","test-user",10000,"CNY","alipay","payment-r-email-sent-at-null",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.669704Z"},{"time":"2026-11-04T17:38:08.669704Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[8,"none",{"time":"2026-11-04T17:38:08.669704Z"},{"time":"2026-11-04T17:38:08.669704Z"}]],"sql_ref":"insertAccountInvoices_36e7ae6"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 8, 'r-email-sent-at-null', 'test-user', 10000, 'CNY', 'order-r-email-sent-at-null', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[9,{"time":"2026-11-04T17:38:08.669704Z"},{"time":"2026-11-04T17:38:08.669704Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_invoice\".\"id\", \"account_invoice\".\"user_uuid\", \"account_invoice\".\"user_name\", \"account_invoice\".\"title_type\", \"account_invoice\".\"invoice_type\", \"account_invoice\".\"bill_cycle\", \"account_invoice\".\"invoice_title\", \"account_invoice\".\"apply_time\", \"account_invoice\".\"invoice_amount\", \"account_invoice\".\"status\", \"account_invoice\".\"reason\", \"account_invoice\".\"invoice_date\", \"account_invoice\".\"invoice_url\", \"account_invoice\".\"taxpayer_id\", \"account_invoice\".\"bank_name\", \"account_invoice\".\"bank_account\", \"account_invoice\".\"registered_addr\", \"account_invoice\".\"contact_phone\", \"account_invoice\".\"email\", \"account_invoice\".\"email_send_status\", \"account_invoice\".\"email_sent_at\", \"account_invoice\".\"created_at\", \"account_invoice\".\"updated_at\" FROM \"account_invoices\" AS \"account_invoice\" WHERE (id =8)","rows":[[8,"test-user","","enterprise_ordinary","ordinary","","Test Invoice",{"time":"2026-11-04T17:38:08.673243Z"},{"float":100},"processing","",{"time":"2026-11-04T17:38:08.673243Z"},"https://example.com/invoice.pdf","1234567890","Test Bank","1234567890123456","Test Address","1234567890","test@example.com","none",null,{"time":"2026-11-04T17:38:08.669704Z"},{"time":"2026-11-04T17:38:08.669704Z"}]],"columns_ref":"accountInvoicesFields_c1ae893"}
]`,
		},
		"TestCreateInvoiceWithRecharges": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-1', 'order-r-1', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-1', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.304989Z"},{"time":"2026-11-04T17:38:08.304989Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-2', 'order-r-2', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-2', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.304989Z"},{"time":"2026-11-04T17:38:08.304989Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-1', 'order-r-2')) FOR UPDATE","columns_ref":"accountRechargesFields_ab5f20c","rows":[
  ["r-1","order-r-1","test-user","test-user",10000,"CNY","alipay","payment-r-1",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.304989Z"},{"time":"2026-11-04T17:38:08.304989Z"},""],
  ["r-2","order-r-2","test-user","test-user",10000,"CNY","alipay","payment-r-2",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.304989Z"},{"time":"2026-11-04T17:38:08.304989Z"},""]
]},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[1,"none",{"time":"2026-11-04T17:38:08.304989Z"},{"time":"2026-11-04T17:38:08.304989Z"}]],"sql_ref":"insertAccountInvoices_36e7ae6"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'r-1', 'test-user', 10000, 'CNY', 'order-r-1', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT), (DEFAULT, 1, 'r-2', 'test-user', 10000, 'CNY', 'order-r-2', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[
  [1,{"time":"2026-11-04T17:38:08.304989Z"},{"time":"2026-11-04T17:38:08.304989Z"}],
  [2,{"time":"2026-11-04T17:38:08.304989Z"},{"time":"2026-11-04T17:38:08.304989Z"}]
]},
{"tx":"commit"},
{"sql":"SELECT \"account_invoice_recharge\".\"id\", \"account_invoice_recharge\".\"invoice_id\", \"account_invoice_recharge\".\"recharge_uuid\", \"account_invoice_recharge\".\"user_uuid\", \"account_invoice_recharge\".\"amount_cents\", \"account_invoice_recharge\".\"currency\", \"account_invoice_recharge\".\"order_no\", \"account_invoice_recharge\".\"recharge_time\", \"account_invoice_recharge\".\"payment_channel\", \"account_invoice_recharge\".\"created_at\", \"account_invoice_recharge\".\"updated_at\" FROM \"account_invoice_recharges\" AS \"account_invoice_recharge\" WHERE (invoice_id = 1) ORDER BY \"id\" ASC","columns_ref":"accountInvoiceRechargesFields_9f95bb5","rows":[
  [1,1,"r-1","test-user",10000,"CNY","order-r-1",{"time":"2024-05-10T12:00:00Z"},"alipay",{"time":"2026-11-04T17:38:08.304989Z"},{"time":"2026-11-04T17:38:08.304989Z"}],
  [2,1,"r-2","test-user",10000,"CNY","order-r-2",{"time":"2024-05-10T12:00:00Z"},"alipay",{"time":"2026-11-04T17:38:08.304989Z"},{"time":"2026-11-04T17:38:08.304989Z"}]
]}
]`,
		},
		"TestCreateInvoiceWithRechargesRejectsAlreadyInvoiced": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-dup', 'order-r-dup', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-dup', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.473828Z"},{"time":"2026-11-04T17:38:08.473828Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"rows":[["r-dup","order-r-dup","test-user","test-user",10000,"CNY","alipay","payment-r-dup",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.473828Z"},{"time":"2026-11-04T17:38:08.473828Z"},""]],"sql_ref":"selectAccountRecharges_87fbbd5","columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[4,"none",{"time":"2026-11-04T17:38:08.473828Z"},{"time":"2026-11-04T17:38:08.473828Z"}]],"sql_ref":"insertAccountInvoices_36e7ae6"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 4, 'r-dup', 'test-user', 10000, 'CNY', 'order-r-dup', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[5,{"time":"2026-11-04T17:38:08.473828Z"},{"time":"2026-11-04T17:38:08.473828Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql_ref":"selectAccountRecharges_87fbbd5","columns_ref":"accountRechargesFields_ab5f20c"},
{"tx":"rollback"}
]`,
		},
		"TestCreateInvoiceWithRechargesRequiresRecharges": {
			"default": `[
]`,
		},
		"TestCreateInvoiceWithRechargesRetryAfterFailed": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-retry', 'order-r-retry', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-retry', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.405394Z"},{"time":"2026-11-04T17:38:08.405394Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"rows":[["r-retry","order-r-retry","test-user","test-user",10000,"CNY","alipay","payment-r-retry",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.405394Z"},{"time":"2026-11-04T17:38:08.405394Z"},""]],"sql_ref":"selectAccountRecharges_e82b3ff","columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[2,"none",{"time":"2026-11-04T17:38:08.405394Z"},{"time":"2026-11-04T17:38:08.405394Z"}]],"sql_ref":"insertAccountInvoices_36e7ae6"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'r-retry', 'test-user', 10000, 'CNY', 'order-r-retry', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:38:08.405394Z"},{"time":"2026-11-04T17:38:08.405394Z"}]]},
{"tx":"commit"},
{"sql":"UPDATE \"account_invoices\" AS \"account_invoice\" SET \"user_uuid\" = 'test-user', \"user_name\" = '', \"title_type\" = 'enterprise_ordinary', \"invoice_type\" = 'ordinary', \"bill_cycle\" = '', \"invoice_title\" = 'Test Invoice', \"apply_time\" = '{{timestamp}}', \"invoice_amount\" = 100, \"status\" = 'failed', \"reason\" = 'wrong title', \"invoice_date\" = '{{timestamp}}', \"invoice_url\" = 'https://example.com/invoice.pdf', \"taxpayer_id\" = '1234567890', \"bank_name\" = 'Test Bank', \"bank_account\" = '1234567890123456', \"registered_addr\" = 'Test Address', \"contact_phone\" = '1234567890', \"email\" = 'test@example.com', \"email_send_status\" = 'none', \"email_sent_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 2)","affected":1},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"rows":[["r-retry","order-r-retry","test-user","test-user",10000,"CNY","alipay","payment-r-retry",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.405394Z"},{"time":"2026-11-04T17:38:08.405394Z"},""]],"sql_ref":"selectAccountRecharges_e82b3ff","columns_ref":"accountRechargesFields_ab5f20c"},
{"sql":"INSERT INTO \"account_invoices\" (\"id\", \"user_uuid\", \"user_name\", \"title_type\", \"invoice_type\", \"bill_cycle\", \"invoice_title\", \"apply_time\", \"invoice_amount\", \"status\", \"reason\", \"invoice_date\", \"invoice_url\", \"taxpayer_id\", \"bank_name\", \"bank_account\", \"registered_addr\", \"contact_phone\", \"email\", \"email_send_status\", \"email_sent_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-user', '', 'enterprise_ordinary', 'ordinary', '', 'Fixed Title', '{{timestamp}}', 100, 'processing', '', '{{timestamp}}', 'https://example.com/invoice.pdf', '1234567890', 'Test Bank', '1234567890123456', 'Test Address', '1234567890', 'test@example.com', DEFAULT, NULL, DEFAULT, DEFAULT) RETURNING \"id\", \"email_send_status\", \"created_at\", \"updated_at\"","columns":["id","email_send_status","created_at","updated_at"],"rows":[[3,"none",{"time":"2026-11-04T17:38:08.405394Z"},{"time":"2026-11-04T17:38:08.405394Z"}]]},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 'r-retry', 'test-user', 10000, 'CNY', 'order-r-retry', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[4,{"time":"2026-11-04T17:38:08.405394Z"},{"time":"2026-11-04T17:38:08.405394Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_invoice_recharge\".\"id\", \"account_invoice_recharge\".\"invoice_id\", \"account_invoice_recharge\".\"recharge_uuid\", \"account_invoice_recharge\".\"user_uuid\", \"account_invoice_recharge\".\"amount_cents\", \"account_invoice_recharge\".\"currency\", \"account_invoice_recharge\".\"order_no\", \"account_invoice_recharge\".\"recharge_time\", \"account_invoice_recharge\".\"payment_channel\", \"account_invoice_recharge\".\"created_at\", \"account_invoice_recharge\".\"updated_at\" FROM \"account_invoice_recharges\" AS \"account_invoice_recharge\" WHERE (invoice_id = 3) ORDER BY \"id\" ASC","rows":[[4,3,"r-retry","test-user",10000,"CNY","order-r-retry",{"time":"2024-05-10T12:00:00Z"},"alipay",{"time":"2026-11-04T17:38:08.405394Z"},{"time":"2026-11-04T17:38:08.405394Z"}]],"columns_ref":"accountInvoiceRechargesFields_9f95bb5"}
]`,
		},
		"TestGetBillingSummary": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-sum-paid1', 'order-r-sum-paid1', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-sum-paid1', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-sum-paid2', 'order-r-sum-paid2', 'test-user', 'test-user', 25000, 'CNY', 'alipay', 'payment-r-sum-paid2', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-sum-unpaid', 'order-r-sum-unpaid', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-sum-unpaid', FALSE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-sum-closed', 'order-r-sum-closed', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-sum-closed', TRUE, TRUE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-sum-failedinv', 'order-r-sum-failedinv', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-sum-failedinv', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_21ab14f"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-sum-other', 'order-r-sum-other', 'other-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-sum-other', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-sum-invoiced', 'order-r-sum-invoiced', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-sum-invoiced', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-sum-invoiced')) FOR UPDATE","rows":[["r-sum-invoiced","order-r-sum-invoiced","test-user","test-user",10000,"CNY","alipay","payment-r-sum-invoiced",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[13,"none",{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"}]],"sql_ref":"insertAccountInvoices_0c12d13"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 13, 'r-sum-invoiced', 'test-user', 10000, 'CNY', 'order-r-sum-invoiced', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[14,{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-sum-failedinv')) FOR UPDATE","rows":[["r-sum-failedinv","order-r-sum-failedinv","test-user","test-user",10000,"CNY","alipay","payment-r-sum-failedinv",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"sql":"INSERT INTO \"account_invoices\" (\"id\", \"user_uuid\", \"user_name\", \"title_type\", \"invoice_type\", \"bill_cycle\", \"invoice_title\", \"apply_time\", \"invoice_amount\", \"status\", \"reason\", \"invoice_date\", \"invoice_url\", \"taxpayer_id\", \"bank_name\", \"bank_account\", \"registered_addr\", \"contact_phone\", \"email\", \"email_send_status\", \"email_sent_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-user', '', 'enterprise_ordinary', 'ordinary', '', 'Test Invoice', '{{timestamp}}', 50, 'failed', '', '{{timestamp}}', 'https://example.com/invoice.pdf', '1234567890', 'Test Bank', '1234567890123456', 'Test Address', '1234567890', 'test@example.com', DEFAULT, NULL, DEFAULT, DEFAULT) RETURNING \"id\", \"email_send_status\", \"created_at\", \"updated_at\"","columns":["id","email_send_status","created_at","updated_at"],"rows":[[14,"none",{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"}]]},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 14, 'r-sum-failedinv', 'test-user', 10000, 'CNY', 'order-r-sum-failedinv', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[15,{"time":"2026-11-04T17:38:08.799705Z"},{"time":"2026-11-04T17:38:08.799705Z"}]]},
{"tx":"commit"},
{"sql":"SELECT COALESCE(SUM(amount), 0) FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed'))","columns":["coalesce"],"rows":[[{"text":"45000"}]]},
{"sql":"SELECT COALESCE(SUM(invoice_amount), 0) FROM \"account_invoices\" AS \"account_invoice\" WHERE (user_uuid = 'test-user') AND (status != 'failed')","columns":["coalesce"],"rows":[[{"float":100}]]},
{"sql":"SELECT COALESCE(SUM(amount), 0) FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'other-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed'))","columns":["coalesce"],"rows":[[{"text":"10000"}]]},
{"sql":"SELECT COALESCE(SUM(invoice_amount), 0) FROM \"account_invoices\" AS \"account_invoice\" WHERE (user_uuid = 'other-user') AND (status != 'failed')","columns":["coalesce"],"rows":[[{"float":0}]]}
]`,
		},
		"TestGetInvoicableRecharges/Only_paid,_unclosed_and_not_invoiced_recharges_of_the_user": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-paid', 'order-r-paid', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-paid', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-unpaid', 'order-r-unpaid', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-unpaid', FALSE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-closed', 'order-r-closed', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-closed', TRUE, TRUE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-invoiced', 'order-r-invoiced', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-invoiced', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-failed', 'order-r-failed', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-failed', TRUE, FALSE, '2024-04-20 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_21ab14f"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-other', 'order-r-other', 'other-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-other', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-invoiced')) FOR UPDATE","rows":[["r-invoiced","order-r-invoiced","test-user","test-user",10000,"CNY","alipay","payment-r-invoiced",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[11,"none",{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]],"sql_ref":"insertAccountInvoices_0c12d13"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 11, 'r-invoiced', 'test-user', 10000, 'CNY', 'order-r-invoiced', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[12,{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-failed')) FOR UPDATE","rows":[["r-failed","order-r-failed","test-user","test-user",10000,"CNY","alipay","payment-r-failed",true,false,{"time":"2024-04-20T12:00:00Z"},{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"sql":"INSERT INTO \"account_invoices\" (\"id\", \"user_uuid\", \"user_name\", \"title_type\", \"invoice_type\", \"bill_cycle\", \"invoice_title\", \"apply_time\", \"invoice_amount\", \"status\", \"reason\", \"invoice_date\", \"invoice_url\", \"taxpayer_id\", \"bank_name\", \"bank_account\", \"registered_addr\", \"contact_phone\", \"email\", \"email_send_status\", \"email_sent_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-user', '', 'enterprise_ordinary', 'ordinary', '', 'Test Invoice', '{{timestamp}}', 100, 'failed', '', '{{timestamp}}', 'https://example.com/invoice.pdf', '1234567890', 'Test Bank', '1234567890123456', 'Test Address', '1234567890', 'test@example.com', DEFAULT, NULL, DEFAULT, DEFAULT) RETURNING \"id\", \"email_send_status\", \"created_at\", \"updated_at\"","columns":["id","email_send_status","created_at","updated_at"],"rows":[[12,"none",{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 12, 'r-failed', 'test-user', 10000, 'CNY', 'order-r-failed', '2024-04-20 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[13,{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountRecharges_3631603"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) ORDER BY \"time_succeeded\" DESC","columns_ref":"accountRechargesFields_ab5f20c","rows":[["r-paid","order-r-paid","test-user","test-user",10000,"CNY","alipay","payment-r-paid",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"},""],["r-failed","order-r-failed","test-user","test-user",10000,"CNY","alipay","payment-r-failed",true,false,{"time":"2024-04-20T12:00:00Z"},{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"},""]]}
]`,
		},
		"TestGetInvoicableRecharges/Filter_by_order_numbers": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-paid', 'order-r-paid', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-paid', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-unpaid', 'order-r-unpaid', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-unpaid', FALSE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-closed', 'order-r-closed', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-closed', TRUE, TRUE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-invoiced', 'order-r-invoiced', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-invoiced', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-failed', 'order-r-failed', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-failed', TRUE, FALSE, '2024-04-20 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_21ab14f"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-other', 'order-r-other', 'other-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-other', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-invoiced')) FOR UPDATE","rows":[["r-invoiced","order-r-invoiced","test-user","test-user",10000,"CNY","alipay","payment-r-invoiced",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[11,"none",{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]],"sql_ref":"insertAccountInvoices_0c12d13"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 11, 'r-invoiced', 'test-user', 10000, 'CNY', 'order-r-invoiced', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[12,{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-failed')) FOR UPDATE","rows":[["r-failed","order-r-failed","test-user","test-user",10000,"CNY","alipay","payment-r-failed",true,false,{"time":"2024-04-20T12:00:00Z"},{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"sql":"INSERT INTO \"account_invoices\" (\"id\", \"user_uuid\", \"user_name\", \"title_type\", \"invoice_type\", \"bill_cycle\", \"invoice_title\", \"apply_time\", \"invoice_amount\", \"status\", \"reason\", \"invoice_date\", \"invoice_url\", \"taxpayer_id\", \"bank_name\", \"bank_account\", \"registered_addr\", \"contact_phone\", \"email\", \"email_send_status\", \"email_sent_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-user', '', 'enterprise_ordinary', 'ordinary', '', 'Test Invoice', '{{timestamp}}', 100, 'failed', '', '{{timestamp}}', 'https://example.com/invoice.pdf', '1234567890', 'Test Bank', '1234567890123456', 'Test Address', '1234567890', 'test@example.com', DEFAULT, NULL, DEFAULT, DEFAULT) RETURNING \"id\", \"email_send_status\", \"created_at\", \"updated_at\"","columns":["id","email_send_status","created_at","updated_at"],"rows":[[12,"none",{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 12, 'r-failed', 'test-user', 10000, 'CNY', 'order-r-failed', '2024-04-20 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[13,{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-paid'))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-paid')) ORDER BY \"time_succeeded\" DESC","rows":[["r-paid","order-r-paid","test-user","test-user",10000,"CNY","alipay","payment-r-paid",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"}
]`,
		},
		"TestGetInvoicableRecharges/Paginate": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-paid', 'order-r-paid', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-paid', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-unpaid', 'order-r-unpaid', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-unpaid', FALSE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-closed', 'order-r-closed', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-closed', TRUE, TRUE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-invoiced', 'order-r-invoiced', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-invoiced', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-failed', 'order-r-failed', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-failed', TRUE, FALSE, '2024-04-20 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_21ab14f"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-other', 'order-r-other', 'other-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-other', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-invoiced')) FOR UPDATE","rows":[["r-invoiced","order-r-invoiced","test-user","test-user",10000,"CNY","alipay","payment-r-invoiced",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[11,"none",{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]],"sql_ref":"insertAccountInvoices_0c12d13"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 11, 'r-invoiced', 'test-user', 10000, 'CNY', 'order-r-invoiced', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[12,{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-failed')) FOR UPDATE","rows":[["r-failed","order-r-failed","test-user","test-user",10000,"CNY","alipay","payment-r-failed",true,false,{"time":"2024-04-20T12:00:00Z"},{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"sql":"INSERT INTO \"account_invoices\" (\"id\", \"user_uuid\", \"user_name\", \"title_type\", \"invoice_type\", \"bill_cycle\", \"invoice_title\", \"apply_time\", \"invoice_amount\", \"status\", \"reason\", \"invoice_date\", \"invoice_url\", \"taxpayer_id\", \"bank_name\", \"bank_account\", \"registered_addr\", \"contact_phone\", \"email\", \"email_send_status\", \"email_sent_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-user', '', 'enterprise_ordinary', 'ordinary', '', 'Test Invoice', '{{timestamp}}', 100, 'failed', '', '{{timestamp}}', 'https://example.com/invoice.pdf', '1234567890', 'Test Bank', '1234567890123456', 'Test Address', '1234567890', 'test@example.com', DEFAULT, NULL, DEFAULT, DEFAULT) RETURNING \"id\", \"email_send_status\", \"created_at\", \"updated_at\"","columns":["id","email_send_status","created_at","updated_at"],"rows":[[12,"none",{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 12, 'r-failed', 'test-user', 10000, 'CNY', 'order-r-failed', '2024-04-20 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[13,{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"}]]},
{"tx":"commit"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAccountRecharges_3631603"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) ORDER BY \"time_succeeded\" DESC LIMIT 1","rows":[["r-paid","order-r-paid","test-user","test-user",10000,"CNY","alipay","payment-r-paid",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.756566Z"},{"time":"2026-11-04T17:38:08.756566Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"}
]`,
		},
		"TestListInvoiceRechargesByInvoiceIDs/List_across_invoices_ordered_by_link_id": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-batch-1', 'order-r-batch-1', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-batch-1', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-batch-2', 'order-r-batch-2', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-batch-2', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-batch-3', 'order-r-batch-3', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-batch-3', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-batch-1', 'order-r-batch-2')) FOR UPDATE","columns_ref":"accountRechargesFields_ab5f20c","rows":[["r-batch-1","order-r-batch-1","test-user","test-user",10000,"CNY","alipay","payment-r-batch-1",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"},""],["r-batch-2","order-r-batch-2","test-user","test-user",10000,"CNY","alipay","payment-r-batch-2",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"},""]]},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[15,"none",{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]],"sql_ref":"insertAccountInvoices_36e7ae6"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 15, 'r-batch-1', 'test-user', 10000, 'CNY', 'order-r-batch-1', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT), (DEFAULT, 15, 'r-batch-2', 'test-user', 10000, 'CNY', 'order-r-batch-2', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[16,{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}],[17,{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-batch-3')) FOR UPDATE","rows":[["r-batch-3","order-r-batch-3","test-user","test-user",10000,"CNY","alipay","payment-r-batch-3",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[16,"none",{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]],"sql_ref":"insertAccountInvoices_36e7ae6"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 16, 'r-batch-3', 'test-user', 10000, 'CNY', 'order-r-batch-3', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[18,{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"account_invoice_recharge\".\"id\", \"account_invoice_recharge\".\"invoice_id\", \"account_invoice_recharge\".\"recharge_uuid\", \"account_invoice_recharge\".\"user_uuid\", \"account_invoice_recharge\".\"amount_cents\", \"account_invoice_recharge\".\"currency\", \"account_invoice_recharge\".\"order_no\", \"account_invoice_recharge\".\"recharge_time\", \"account_invoice_recharge\".\"payment_channel\", \"account_invoice_recharge\".\"created_at\", \"account_invoice_recharge\".\"updated_at\" FROM \"account_invoice_recharges\" AS \"account_invoice_recharge\" WHERE (invoice_id IN (15, 16)) ORDER BY \"id\" ASC","columns_ref":"accountInvoiceRechargesFields_9f95bb5","rows":[[16,15,"r-batch-1","test-user",10000,"CNY","order-r-batch-1",{"time":"2024-05-10T12:00:00Z"},"alipay",{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}],[17,15,"r-batch-2","test-user",10000,"CNY","order-r-batch-2",{"time":"2024-05-10T12:00:00Z"},"alipay",{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}],[18,16,"r-batch-3","test-user",10000,"CNY","order-r-batch-3",{"time":"2024-05-10T12:00:00Z"},"alipay",{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]]}
]`,
		},
		"TestListInvoiceRechargesByInvoiceIDs/Empty_invoice_ids_returns_no_links": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-batch-1', 'order-r-batch-1', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-batch-1', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-batch-2', 'order-r-batch-2', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-batch-2', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-batch-3', 'order-r-batch-3', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-batch-3', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-batch-1', 'order-r-batch-2')) FOR UPDATE","columns_ref":"accountRechargesFields_ab5f20c","rows":[["r-batch-1","order-r-batch-1","test-user","test-user",10000,"CNY","alipay","payment-r-batch-1",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"},""],["r-batch-2","order-r-batch-2","test-user","test-user",10000,"CNY","alipay","payment-r-batch-2",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"},""]]},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[15,"none",{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]],"sql_ref":"insertAccountInvoices_36e7ae6"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 15, 'r-batch-1', 'test-user', 10000, 'CNY', 'order-r-batch-1', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT), (DEFAULT, 15, 'r-batch-2', 'test-user', 10000, 'CNY', 'order-r-batch-2', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[16,{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}],[17,{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-batch-3')) FOR UPDATE","rows":[["r-batch-3","order-r-batch-3","test-user","test-user",10000,"CNY","alipay","payment-r-batch-3",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[16,"none",{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]],"sql_ref":"insertAccountInvoices_36e7ae6"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 16, 'r-batch-3', 'test-user', 10000, 'CNY', 'order-r-batch-3', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[18,{"time":"2026-11-04T17:38:08.839939Z"},{"time":"2026-11-04T17:38:08.839939Z"}]]},
{"tx":"commit"}
]`,
		},
		"TestListInvoices": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-list-0', 'order-r-list-0', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-list-0', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.7137Z"},{"time":"2026-11-04T17:38:08.7137Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-list-1', 'order-r-list-1', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-list-1', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.7137Z"},{"time":"2026-11-04T17:38:08.7137Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-list-0')) FOR UPDATE","rows":[["r-list-0","order-r-list-0","test-user","test-user",10000,"CNY","alipay","payment-r-list-0",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.7137Z"},{"time":"2026-11-04T17:38:08.7137Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[9,"none",{"time":"2026-11-04T17:38:08.7137Z"},{"time":"2026-11-04T17:38:08.7137Z"}]],"sql_ref":"insertAccountInvoices_e634cfe"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 9, 'r-list-0', 'test-user', 10000, 'CNY', 'order-r-list-0', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[10,{"time":"2026-11-04T17:38:08.7137Z"},{"time":"2026-11-04T17:38:08.7137Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-list-1')) FOR UPDATE","rows":[["r-list-1","order-r-list-1","test-user","test-user",10000,"CNY","alipay","payment-r-list-1",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.7137Z"},{"time":"2026-11-04T17:38:08.7137Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"sql":"INSERT INTO \"account_invoices\" (\"id\", \"user_uuid\", \"user_name\", \"title_type\", \"invoice_type\", \"bill_cycle\", \"invoice_title\", \"apply_time\", \"invoice_amount\", \"status\", \"reason\", \"invoice_date\", \"invoice_url\", \"taxpayer_id\", \"bank_name\", \"bank_account\", \"registered_addr\", \"contact_phone\", \"email\", \"email_send_status\", \"email_sent_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-user', '', 'enterprise_ordinary', 'ordinary', '2024-04', 'Test Invoice 2', '{{timestamp}}', 100, 'processing', '', '{{timestamp}}', 'https://example.com/invoice.pdf', '1234567890', 'Test Bank', '1234567890123456', 'Test Address', '1234567890', 'test@example.com', DEFAULT, NULL, DEFAULT, DEFAULT) RETURNING \"id\", \"email_send_status\", \"created_at\", \"updated_at\"","columns":["id","email_send_status","created_at","updated_at"],"rows":[[10,"none",{"time":"2026-11-04T17:38:08.7137Z"},{"time":"2026-11-04T17:38:08.7137Z"}]]},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 10, 'r-list-1', 'test-user', 10000, 'CNY', 'order-r-list-1', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[11,{"time":"2026-11-04T17:38:08.7137Z"},{"time":"2026-11-04T17:38:08.7137Z"}]]},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"account_invoices\" AS \"account_invoice\" WHERE (user_uuid ='test-user')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"account_invoice\".\"id\", \"account_invoice\".\"user_uuid\", \"account_invoice\".\"user_name\", \"account_invoice\".\"title_type\", \"account_invoice\".\"invoice_type\", \"account_invoice\".\"bill_cycle\", \"account_invoice\".\"invoice_title\", \"account_invoice\".\"apply_time\", \"account_invoice\".\"invoice_amount\", \"account_invoice\".\"status\", \"account_invoice\".\"reason\", \"account_invoice\".\"invoice_date\", \"account_invoice\".\"invoice_url\", \"account_invoice\".\"taxpayer_id\", \"account_invoice\".\"bank_name\", \"account_invoice\".\"bank_account\", \"account_invoice\".\"registered_addr\", \"account_invoice\".\"contact_phone\", \"account_invoice\".\"email\", \"account_invoice\".\"email_send_status\", \"account_invoice\".\"email_sent_at\", \"account_invoice\".\"created_at\", \"account_invoice\".\"updated_at\" FROM \"account_invoices\" AS \"account_invoice\" WHERE (user_uuid ='test-user') LIMIT 10","columns_ref":"accountInvoicesFields_c1ae893","rows":[
  [9,"test-user","","enterprise_ordinary","ordinary","2024-04","Test Invoice",{"time":"2026-11-04T17:38:08.714557Z"},{"float":100},"processing","",{"time":"2026-11-04T17:38:08.714557Z"},"https://example.com/invoice.pdf","1234567890","Test Bank","1234567890123456","Test Address","1234567890","test@example.com","none",null,{"time":"2026-11-04T17:38:08.7137Z"},{"time":"2026-11-04T17:38:08.7137Z"}],
  [10,"test-user","","enterprise_ordinary","ordinary","2024-04","Test Invoice 2",{"time":"2026-11-04T17:38:08.714557Z"},{"float":100},"processing","",{"time":"2026-11-04T17:38:08.714557Z"},"https://example.com/invoice.pdf","1234567890","Test Bank","1234567890123456","Test Address","1234567890","test@example.com","none",null,{"time":"2026-11-04T17:38:08.7137Z"},{"time":"2026-11-04T17:38:08.7137Z"}]
]}
]`,
		},
		"TestUpdateInvoice": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-update', 'order-r-update', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-update', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.514525Z"},{"time":"2026-11-04T17:38:08.514525Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-update')) FOR UPDATE","rows":[["r-update","order-r-update","test-user","test-user",10000,"CNY","alipay","payment-r-update",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.514525Z"},{"time":"2026-11-04T17:38:08.514525Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[5,"none",{"time":"2026-11-04T17:38:08.514525Z"},{"time":"2026-11-04T17:38:08.514525Z"}]],"sql_ref":"insertAccountInvoices_e634cfe"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 5, 'r-update', 'test-user', 10000, 'CNY', 'order-r-update', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[6,{"time":"2026-11-04T17:38:08.514525Z"},{"time":"2026-11-04T17:38:08.514525Z"}]]},
{"tx":"commit"},
{"sql":"UPDATE \"account_invoices\" AS \"account_invoice\" SET \"user_uuid\" = 'test-user', \"user_name\" = '', \"title_type\" = 'enterprise_ordinary', \"invoice_type\" = 'ordinary', \"bill_cycle\" = '2024-04', \"invoice_title\" = 'Test Invoice', \"apply_time\" = '{{timestamp}}', \"invoice_amount\" = 200, \"status\" = 'processing', \"reason\" = '', \"invoice_date\" = '{{timestamp}}', \"invoice_url\" = 'https://example.com/invoice.pdf', \"taxpayer_id\" = '1234567890', \"bank_name\" = 'Test Bank', \"bank_account\" = '1234567890123456', \"registered_addr\" = 'Test Address', \"contact_phone\" = '1234567890', \"email\" = 'test@example.com', \"email_send_status\" = 'none', \"email_sent_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 5)","affected":1},
{"sql":"SELECT \"account_invoice\".\"id\", \"account_invoice\".\"user_uuid\", \"account_invoice\".\"user_name\", \"account_invoice\".\"title_type\", \"account_invoice\".\"invoice_type\", \"account_invoice\".\"bill_cycle\", \"account_invoice\".\"invoice_title\", \"account_invoice\".\"apply_time\", \"account_invoice\".\"invoice_amount\", \"account_invoice\".\"status\", \"account_invoice\".\"reason\", \"account_invoice\".\"invoice_date\", \"account_invoice\".\"invoice_url\", \"account_invoice\".\"taxpayer_id\", \"account_invoice\".\"bank_name\", \"account_invoice\".\"bank_account\", \"account_invoice\".\"registered_addr\", \"account_invoice\".\"contact_phone\", \"account_invoice\".\"email\", \"account_invoice\".\"email_send_status\", \"account_invoice\".\"email_sent_at\", \"account_invoice\".\"created_at\", \"account_invoice\".\"updated_at\" FROM \"account_invoices\" AS \"account_invoice\" WHERE (id =5)","rows":[[5,"test-user","","enterprise_ordinary","ordinary","2024-04","Test Invoice",{"time":"2026-11-04T17:38:08.519224Z"},{"float":200},"processing","",{"time":"2026-11-04T17:38:08.519224Z"},"https://example.com/invoice.pdf","1234567890","Test Bank","1234567890123456","Test Address","1234567890","test@example.com","none",null,{"time":"2026-11-04T17:38:08.514525Z"},{"time":"2026-11-04T17:38:08.522203Z"}]],"columns_ref":"accountInvoicesFields_c1ae893"}
]`,
		},
		"TestUpdateInvoiceEmailSendStatus": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-email-send-status', 'order-r-email-send-status', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-email-send-status', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.620096Z"},{"time":"2026-11-04T17:38:08.620096Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-email-send-status')) FOR UPDATE","rows":[["r-email-send-status","order-r-email-send-status","test-user","test-user",10000,"CNY","alipay","payment-r-email-send-status",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.620096Z"},{"time":"2026-11-04T17:38:08.620096Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[7,"none",{"time":"2026-11-04T17:38:08.620096Z"},{"time":"2026-11-04T17:38:08.620096Z"}]],"sql_ref":"insertAccountInvoices_36e7ae6"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 7, 'r-email-send-status', 'test-user', 10000, 'CNY', 'order-r-email-send-status', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[8,{"time":"2026-11-04T17:38:08.620096Z"},{"time":"2026-11-04T17:38:08.620096Z"}]]},
{"tx":"commit"},
{"sql":"UPDATE \"account_invoices\" AS \"account_invoice\" SET email_send_status = 'sent', email_sent_at = '{{timestamp}}' WHERE (id = 7)","affected":1},
{"rows":[[7,"test-user","","enterprise_ordinary","ordinary","","Test Invoice",{"time":"2026-11-04T17:38:08.623765Z"},{"float":100},"processing","",{"time":"2026-11-04T17:38:08.623765Z"},"https://example.com/invoice.pdf","1234567890","Test Bank","1234567890123456","Test Address","1234567890","test@example.com","sent",{"time":"2026-09-28T10:00:00Z"},{"time":"2026-11-04T17:38:08.620096Z"},{"time":"2026-11-04T17:38:08.620096Z"}]],"sql_ref":"selectAccountInvoices_4c311e1","columns_ref":"accountInvoicesFields_c1ae893"},
{"sql":"UPDATE \"account_invoices\" AS \"account_invoice\" SET email_send_status = 'failed' WHERE (id = 7)","affected":1},
{"rows":[[7,"test-user","","enterprise_ordinary","ordinary","","Test Invoice",{"time":"2026-11-04T17:38:08.623765Z"},{"float":100},"processing","",{"time":"2026-11-04T17:38:08.623765Z"},"https://example.com/invoice.pdf","1234567890","Test Bank","1234567890123456","Test Address","1234567890","test@example.com","failed",{"time":"2026-09-28T10:00:00Z"},{"time":"2026-11-04T17:38:08.620096Z"},{"time":"2026-11-04T17:38:08.620096Z"}]],"sql_ref":"selectAccountInvoices_4c311e1","columns_ref":"accountInvoicesFields_c1ae893"}
]`,
		},
		"TestUpdateInvoiceNotFailed": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"sql_ref":"selectUsers_ac6dfbc"},
{"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('r-update-notfailed', 'order-r-update-notfailed', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-r-update-notfailed', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:38:08.572571Z"},{"time":"2026-11-04T17:38:08.572571Z"}]]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"sql":"SELECT \"account_recharge\".\"recharge_uuid\", \"account_recharge\".\"order_no\", \"account_recharge\".\"user_uuid\", \"account_recharge\".\"from_user_uuid\", \"account_recharge\".\"amount\", \"account_recharge\".\"currency\", \"account_recharge\".\"channel\", \"account_recharge\".\"payment_uuid\", \"account_recharge\".\"succeeded\", \"account_recharge\".\"closed\", \"account_recharge\".\"time_succeeded\", \"account_recharge\".\"created_at\", \"account_recharge\".\"updated_at\", \"account_recharge\".\"description\" FROM \"account_recharges\" AS \"account_recharge\" WHERE (account_recharge.user_uuid = 'test-user') AND (succeeded = TRUE) AND (closed = FALSE) AND (NOT EXISTS (SELECT 1 FROM account_invoice_recharges AS air JOIN account_invoices AS ai ON ai.id = air.invoice_id WHERE air.recharge_uuid = account_recharge.recharge_uuid AND ai.status != 'failed')) AND (order_no IN ('order-r-update-notfailed')) FOR UPDATE","rows":[["r-update-notfailed","order-r-update-notfailed","test-user","test-user",10000,"CNY","alipay","payment-r-update-notfailed",true,false,{"time":"2024-05-10T12:00:00Z"},{"time":"2026-11-04T17:38:08.572571Z"},{"time":"2026-11-04T17:38:08.572571Z"},""]],"columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[6,"none",{"time":"2026-11-04T17:38:08.572571Z"},{"time":"2026-11-04T17:38:08.572571Z"}]],"sql_ref":"insertAccountInvoices_e634cfe"},
{"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 6, 'r-update-notfailed', 'test-user', 10000, 'CNY', 'order-r-update-notfailed', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[7,{"time":"2026-11-04T17:38:08.572571Z"},{"time":"2026-11-04T17:38:08.572571Z"}]]},
{"tx":"commit"},
{"sql":"UPDATE \"account_invoices\" AS \"account_invoice\" SET \"user_uuid\" = 'test-user', \"user_name\" = '', \"title_type\" = 'enterprise_ordinary', \"invoice_type\" = 'ordinary', \"bill_cycle\" = '2024-04', \"invoice_title\" = 'Test Invoice', \"apply_time\" = '{{timestamp}}', \"invoice_amount\" = 200, \"status\" = 'failed', \"reason\" = 'rejected by tax bureau', \"invoice_date\" = '{{timestamp}}', \"invoice_url\" = 'https://example.com/invoice.pdf', \"taxpayer_id\" = '1234567890', \"bank_name\" = 'Test Bank', \"bank_account\" = '1234567890123456', \"registered_addr\" = 'Test Address', \"contact_phone\" = '1234567890', \"email\" = 'test@example.com', \"updated_at\" = '{{timestamp}}' WHERE (id = 6) AND (status != 'failed')","affected":1},
{"sql":"UPDATE \"account_invoices\" AS \"account_invoice\" SET \"user_uuid\" = 'test-user', \"user_name\" = '', \"title_type\" = 'enterprise_ordinary', \"invoice_type\" = 'ordinary', \"bill_cycle\" = '2024-04', \"invoice_title\" = 'Test Invoice', \"apply_time\" = '{{timestamp}}', \"invoice_amount\" = 200, \"status\" = 'issued', \"reason\" = 'rejected by tax bureau', \"invoice_date\" = '{{timestamp}}', \"invoice_url\" = 'https://example.com/inv.pdf', \"taxpayer_id\" = '1234567890', \"bank_name\" = 'Test Bank', \"bank_account\" = '1234567890123456', \"registered_addr\" = 'Test Address', \"contact_phone\" = '1234567890', \"email\" = 'test@example.com', \"updated_at\" = '{{timestamp}}' WHERE (id = 6) AND (status != 'failed')","affected":0},
{"sql":"SELECT \"account_invoice\".\"id\", \"account_invoice\".\"user_uuid\", \"account_invoice\".\"user_name\", \"account_invoice\".\"title_type\", \"account_invoice\".\"invoice_type\", \"account_invoice\".\"bill_cycle\", \"account_invoice\".\"invoice_title\", \"account_invoice\".\"apply_time\", \"account_invoice\".\"invoice_amount\", \"account_invoice\".\"status\", \"account_invoice\".\"reason\", \"account_invoice\".\"invoice_date\", \"account_invoice\".\"invoice_url\", \"account_invoice\".\"taxpayer_id\", \"account_invoice\".\"bank_name\", \"account_invoice\".\"bank_account\", \"account_invoice\".\"registered_addr\", \"account_invoice\".\"contact_phone\", \"account_invoice\".\"email\", \"account_invoice\".\"email_send_status\", \"account_invoice\".\"email_sent_at\", \"account_invoice\".\"created_at\", \"account_invoice\".\"updated_at\" FROM \"account_invoices\" AS \"account_invoice\" WHERE (id =6)","rows":[[6,"test-user","","enterprise_ordinary","ordinary","2024-04","Test Invoice",{"time":"2026-11-04T17:38:08.575921Z"},{"float":200},"failed","rejected by tax bureau",{"time":"2026-11-04T17:38:08.575921Z"},"https://example.com/invoice.pdf","1234567890","Test Bank","1234567890123456","Test Address","1234567890","test@example.com","none",null,{"time":"2026-11-04T17:38:08.572571Z"},{"time":"2026-11-04T17:38:08.578352Z"}]],"columns_ref":"accountInvoicesFields_c1ae893"}
]`,
		},
		"TestCreateInvoiceTitle": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:36.803126Z"},{"time":"2026-11-04T17:18:36.803126Z"}]],"sql_ref":"insertAccountInvoiceTitles_234f35e"}
]`,
		},
		"TestListInvoiceTitles": {
			"default": `[
{"sql":"INSERT INTO \"account_invoice_titles\" (\"id\", \"user_uuid\", \"user_name\", \"title\", \"title_type\", \"invoice_type\", \"tax_id\", \"address\", \"bank_name\", \"bank_account\", \"contact_phone\", \"email\", \"is_default\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-user', '', 'Test Title 1', 'enterprise_ordinary', '', '1234567890', 'Test Address 1', 'Test Bank', '1234567890123456', '1234567890', 'test@example.com', TRUE, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:18:36.872912Z"},{"time":"2026-11-04T17:18:36.872912Z"}]]},
{"sql":"INSERT INTO \"account_invoice_titles\" (\"id\", \"user_uuid\", \"user_name\", \"title\", \"title_type\", \"invoice_type\", \"tax_id\", \"address\", \"bank_name\", \"bank_account\", \"contact_phone\", \"email\", \"is_default\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-user', '', 'Test Title 2', 'enterprise_ordinary', '', '0987654321', 'Test Address 2', 'Test Bank', '6543210987654321', '0987654321', 'test2@example.com', FALSE, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[4,{"time":"2026-11-04T17:18:36.872912Z"},{"time":"2026-11-04T17:18:36.872912Z"}]]},
{"sql":"SELECT count(*) FROM \"account_invoice_titles\" AS \"account_invoice_title\" WHERE (user_uuid ='test-user')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"account_invoice_title\".\"id\", \"account_invoice_title\".\"user_uuid\", \"account_invoice_title\".\"user_name\", \"account_invoice_title\".\"title\", \"account_invoice_title\".\"title_type\", \"account_invoice_title\".\"invoice_type\", \"account_invoice_title\".\"tax_id\", \"account_invoice_title\".\"address\", \"account_invoice_title\".\"bank_name\", \"account_invoice_title\".\"bank_account\", \"account_invoice_title\".\"contact_phone\", \"account_invoice_title\".\"email\", \"account_invoice_title\".\"is_default\", \"account_invoice_title\".\"created_at\", \"account_invoice_title\".\"updated_at\" FROM \"account_invoice_titles\" AS \"account_invoice_title\" WHERE (user_uuid ='test-user') ORDER BY is_default DESC LIMIT 10","columns":["id","user_uuid","user_name","title","title_type","invoice_type","tax_id","address","bank_name","bank_account","contact_phone","email","is_default","created_at","updated_at"],"rows":[
  [3,"test-user","","Test Title 1","enterprise_ordinary","","1234567890","Test Address 1","Test Bank","1234567890123456","1234567890","test@example.com",true,{"time":"2026-11-04T17:18:36.872912Z"},{"time":"2026-11-04T17:18:36.872912Z"}],
  [4,"test-user","","Test Title 2","enterprise_ordinary","","0987654321","Test Address 2","Test Bank","6543210987654321","0987654321","test2@example.com",false,{"time":"2026-11-04T17:18:36.872912Z"},{"time":"2026-11-04T17:18:36.872912Z"}]
]}
]`,
		},
		"TestUpdateInvoiceTitle": {
			"default": `[
{"columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:18:36.839094Z"},{"time":"2026-11-04T17:18:36.839094Z"}]],"sql_ref":"insertAccountInvoiceTitles_234f35e"},
{"sql":"UPDATE \"account_invoice_titles\" AS \"account_invoice_title\" SET \"user_uuid\" = 'test-user', \"user_name\" = '', \"title\" = 'Updated Test Title', \"title_type\" = 'enterprise_ordinary', \"invoice_type\" = '', \"tax_id\" = '1234567890', \"address\" = 'Test Address', \"bank_name\" = 'Test Bank', \"bank_account\" = '1234567890123456', \"contact_phone\" = '1234567890', \"email\" = 'test@example.com', \"is_default\" = TRUE, \"updated_at\" = '{{timestamp}}' WHERE (id = 2)","affected":1}
]`,
		},
		"TestCreateInvoiceWithRechargesRejectsInvoicedOrder": {
			"default": `[
{"tx":"begin"},
{"columns":["login_frozen"],"rows":[],"sql_ref":"selectUsers_ac6dfbc"},
{"columns":["created_at","updated_at"],"rows":[[{"clock_offset_us":3181},{"clock_offset_us":3181}]],"sql":"INSERT INTO \"account_recharges\" (\"recharge_uuid\", \"order_no\", \"user_uuid\", \"from_user_uuid\", \"amount\", \"currency\", \"channel\", \"payment_uuid\", \"succeeded\", \"closed\", \"time_succeeded\", \"created_at\", \"updated_at\", \"description\") VALUES ('recharge-idempotent', 'order-recharge-idempotent', 'test-user', 'test-user', 10000, 'CNY', 'alipay', 'payment-recharge-idempotent', TRUE, FALSE, '2024-05-10 12:00:00+00:00', DEFAULT, DEFAULT, '') RETURNING \"created_at\", \"updated_at\""},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"rows":[["recharge-idempotent","order-recharge-idempotent","test-user","test-user",10000,"CNY","alipay","payment-recharge-idempotent",true,false,{"time":"2024-05-10T12:00:00Z"},{"clock_offset_us":3181},{"clock_offset_us":3181},""]],"sql_ref":"selectAccountRecharges_5864ee1","columns_ref":"accountRechargesFields_ab5f20c"},
{"columns":["id","email_send_status","created_at","updated_at"],"rows":[[1,"none",{"clock_offset_us":3181},{"clock_offset_us":3181}]],"bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.006131+00:00"},{"kind":"timestamp","value":"2026-11-14 06:00:00.006131+00:00"}],"sql_ref":"insertAccountInvoices_36e7ae6"},
{"columns":["id","created_at","updated_at"],"rows":[[1,{"clock_offset_us":3181},{"clock_offset_us":3181}]],"sql":"INSERT INTO \"account_invoice_recharges\" (\"id\", \"invoice_id\", \"recharge_uuid\", \"user_uuid\", \"amount_cents\", \"currency\", \"order_no\", \"recharge_time\", \"payment_channel\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'recharge-idempotent', 'test-user', 10000, 'CNY', 'order-recharge-idempotent', '2024-05-10 12:00:00+00:00', 'alipay', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"commit"},
{"tx":"begin"},
{"affected":1,"sql_ref":"selectStatement_fe3f433"},
{"rows":[],"sql_ref":"selectAccountRecharges_5864ee1","columns_ref":"accountRechargesFields_ab5f20c"},
{"tx":"rollback"}
]`,
		},
	},
})
