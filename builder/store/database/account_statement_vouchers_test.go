package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestAccountStatementStore_DeductWithTokenVoucher covers one serverless
// statement partially paid by a token voucher: the voucher bill row and the
// cash bill row must each carry their fee share of the usage detail, and both
// rows must add back to the statement's full token counts, duration and
// consumption.
func TestAccountStatementStore_DeductWithTokenVoucher(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementVouchers)

	ctx := context.TODO()

	err := db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		au := database.AccountUser{UserUUID: "voucher-user"}
		_, err := tx.NewInsert().Model(&au).Exec(ctx)
		require.Nil(t, err)

		voucher := database.AccountVoucher{
			VoucherNo:   "VC-TEST-TOKEN-1",
			TargetType:  database.UserNamespace,
			TargetUUID:  "voucher-user",
			TargetName:  "voucher-user",
			Total:       40,
			BeginDate:   time.Now().Add(-24 * time.Hour),
			EndDate:     time.Now().Add(24 * time.Hour),
			Status:      types.VoucherStatusActive,
			IssueUUID:   "admin-uuid",
			IssueName:   "admin",
			VoucherType: types.VoucherTypeToken,
			Rules: types.VoucherRules{
				TokenLimits: types.VoucherTokenRule{
					Models: types.RuleItem{Mode: types.RuleItemTypeAny},
				},
			},
		}
		_, err = tx.NewInsert().Model(&voucher).Exec(ctx)
		require.Nil(t, err)

		seedAPIKeyQuotas(t, ctx, tx, 7, "7")
		return nil
	})
	require.Nil(t, err)

	store := database.NewAccountStatementStoreWithDB(db)
	err = store.Create(ctx, database.AccountStatement{
		EventUUID:       fixtureUUID(),
		UserUUID:        "voucher-user",
		Value:           -100,
		Scene:           types.SceneModelServerless,
		ResourceID:      "csghub://serverless/ns/model",
		CustomerID:      "ns/model",
		EventDate:       time.Now(),
		Consumption:     1000,
		PromptToken:     100,
		CompletionToken: 300,
		Duration:        10,
		APIKey:          "7",
		TokenID:         7,
	}, types.AcctStatementExtra{})
	require.Nil(t, err)

	// the voucher pays 40 of the 100 fee; the overage runs the cash balances
	// negative through the all-in fallback
	var voucherRow database.AccountVoucher
	err = db.Core.NewSelect().Model(&voucherRow).
		Where("voucher_no = ?", "VC-TEST-TOKEN-1").Scan(ctx, &voucherRow)
	require.Nil(t, err)
	require.Equal(t, -40.0, voucherRow.Used)

	var acctUser database.AccountUser
	err = db.Core.NewSelect().Model(&acctUser).
		Where("user_uuid = ?", "voucher-user").Scan(ctx, &acctUser)
	require.Nil(t, err)
	require.Equal(t, -60.0, acctUser.CashBalance)

	var bills []database.AccountBill
	err = db.Core.NewSelect().Model(&bills).
		Where("user_uuid = ?", "voucher-user").Scan(ctx, &bills)
	require.Nil(t, err)
	require.Len(t, bills, 2)

	voucherBill := database.AccountBill{}
	cashBill := database.AccountBill{}
	for _, bill := range bills {
		if bill.VoucherNo == "VC-TEST-TOKEN-1" {
			voucherBill = bill
		} else {
			cashBill = bill
		}
	}
	require.NotZero(t, voucherBill.ID)
	require.NotZero(t, cashBill.ID)

	require.Equal(t, -40.0, voucherBill.Value)
	require.Equal(t, -40.0, voucherBill.VoucherValue)
	require.Equal(t, 0.0, voucherBill.CashValue)
	require.Equal(t, 400.0, voucherBill.Consumption)
	require.Equal(t, 40.0, voucherBill.PromptToken)
	require.Equal(t, 120.0, voucherBill.CompletionToken)
	require.Equal(t, 4.0, voucherBill.Duration)

	require.Equal(t, -60.0, cashBill.Value)
	require.Equal(t, 0.0, cashBill.VoucherValue)
	require.Equal(t, -60.0, cashBill.CashValue)
	require.Equal(t, 600.0, cashBill.Consumption)
	require.Equal(t, 60.0, cashBill.PromptToken)
	require.Equal(t, 180.0, cashBill.CompletionToken)
	require.Equal(t, 6.0, cashBill.Duration)

	// both rows add back to the statement's full usage detail
	require.Equal(t, 100.0, voucherBill.PromptToken+cashBill.PromptToken)
	require.Equal(t, 300.0, voucherBill.CompletionToken+cashBill.CompletionToken)
	require.Equal(t, 10.0, voucherBill.Duration+cashBill.Duration)
	require.Equal(t, 1000.0, voucherBill.Consumption+cashBill.Consumption)

	// the split into a voucher row and a cash row must not count the statement
	// usage twice on the API key quotas
	requireAPIKeyQuotaUsage(t, ctx, db, 7, 1000, -100)
}

// TestAccountStatementStore_DeductWithTokenPlanAndVoucher covers one serverless
// statement that a token plan partially covers and a token voucher partially
// pays: the plan, voucher and cash bill rows must each carry their fee share of
// the usage detail, and all three rows must add back to the statement's full
// token counts, duration and consumption. The voucher share is computed against
// the post-plan fee, so it has to be mapped back onto the full detail by the
// plan's non-plan usage fraction.
func TestAccountStatementStore_DeductWithTokenPlanAndVoucher(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAccountStatementVouchers)

	ctx := context.TODO()

	err := db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		au := database.AccountUser{UserUUID: "plan-voucher-user", CashBalance: 100}
		_, err := tx.NewInsert().Model(&au).Exec(ctx)
		require.Nil(t, err)

		voucher := database.AccountVoucher{
			VoucherNo:   "VC-TEST-PLAN-TOKEN-1",
			TargetType:  database.UserNamespace,
			TargetUUID:  "plan-voucher-user",
			TargetName:  "plan-voucher-user",
			Total:       40,
			BeginDate:   time.Now().Add(-24 * time.Hour),
			EndDate:     time.Now().Add(24 * time.Hour),
			Status:      types.VoucherStatusActive,
			IssueUUID:   "admin-uuid",
			IssueName:   "admin",
			VoucherType: types.VoucherTypeToken,
			Rules: types.VoucherRules{
				TokenLimits: types.VoucherTokenRule{
					Models: types.RuleItem{Mode: types.RuleItemTypeAny},
				},
			},
		}
		_, err = tx.NewInsert().Model(&voucher).Exec(ctx)
		require.Nil(t, err)

		// the period's model quota has half of its 1000 tokens left, so the plan
		// absorbs 500 of the statement's 1000 tokens: the fee drops from -100 to
		// -50 and the non-plan usage fraction is 0.5
		_, err = tx.NewInsert().Model(&database.AccountTokenPlanPeriodModelQuota{
			PeriodID: 601, ModelID: "ns/model", TaskType: string(types.TextGeneration),
			QuotaTokens: 1000, UsedTokens: 500,
		}).Exec(ctx)
		require.Nil(t, err)

		seedAPIKeyQuotas(t, ctx, tx, 7, "7")
		return nil
	})
	require.Nil(t, err)

	store := database.NewAccountStatementStoreWithDB(db)
	err = store.Create(ctx, database.AccountStatement{
		EventUUID:         fixtureUUID(),
		UserUUID:          "plan-voucher-user",
		Value:             -100,
		Scene:             types.SceneModelServerless,
		ResourceID:        "csghub://serverless/ns/model",
		CustomerID:        "ns/model",
		EventDate:         time.Now(),
		Consumption:       1000,
		PromptToken:       100,
		CompletionToken:   300,
		Duration:          10,
		ValueType:         types.TokenNumberType,
		TokenPlanPeriodID: 601,
		TokenID:           7,
		APIKey:            "7",
		RecordedAt:        time.Now(),
	}, types.AcctStatementExtra{})
	require.Nil(t, err)

	var voucherRow database.AccountVoucher
	err = db.Core.NewSelect().Model(&voucherRow).
		Where("voucher_no = ?", "VC-TEST-PLAN-TOKEN-1").Scan(ctx, &voucherRow)
	require.Nil(t, err)
	require.Equal(t, -40.0, voucherRow.Used)

	var acctUser database.AccountUser
	err = db.Core.NewSelect().Model(&acctUser).
		Where("user_uuid = ?", "plan-voucher-user").Scan(ctx, &acctUser)
	require.Nil(t, err)
	require.Equal(t, 90.0, acctUser.CashBalance)

	var bills []database.AccountBill
	err = db.Core.NewSelect().Model(&bills).
		Where("user_uuid = ?", "plan-voucher-user").Scan(ctx, &bills)
	require.Nil(t, err)
	require.Len(t, bills, 3)

	var voucherBill, cashBill, planBill database.AccountBill
	for _, bill := range bills {
		switch {
		case bill.VoucherNo == "VC-TEST-PLAN-TOKEN-1":
			voucherBill = bill
		case bill.PeriodID == 601:
			planBill = bill
		default:
			cashBill = bill
		}
	}
	require.NotZero(t, voucherBill.ID)
	require.NotZero(t, cashBill.ID)
	require.NotZero(t, planBill.ID)

	// the voucher pays 40 of the post-plan 50 fee, i.e. 40% of the full fee
	require.Equal(t, -40.0, voucherBill.Value)
	require.Equal(t, -40.0, voucherBill.VoucherValue)
	require.Equal(t, 0.0, voucherBill.CashValue)
	require.Equal(t, 400.0, voucherBill.Consumption)
	require.Equal(t, 40.0, voucherBill.PromptToken)
	require.Equal(t, 120.0, voucherBill.CompletionToken)
	require.Equal(t, 4.0, voucherBill.Duration)

	// the cash row carries the remaining 10% of the full fee
	require.Equal(t, -10.0, cashBill.Value)
	require.Equal(t, 0.0, cashBill.VoucherValue)
	require.Equal(t, -10.0, cashBill.CashValue)
	require.Equal(t, 100.0, cashBill.Consumption)
	require.Equal(t, 10.0, cashBill.PromptToken)
	require.Equal(t, 30.0, cashBill.CompletionToken)
	require.Equal(t, 1.0, cashBill.Duration)

	// the plan row carries the covered 50%
	require.Equal(t, -50.0, planBill.Value)
	require.Equal(t, 500.0, planBill.Consumption)
	require.Equal(t, 50.0, planBill.PromptToken)
	require.Equal(t, 150.0, planBill.CompletionToken)
	require.Equal(t, 5.0, planBill.Duration)

	// the plan, voucher and cash rows add back to the statement's full detail
	require.Equal(t, 100.0, planBill.PromptToken+voucherBill.PromptToken+cashBill.PromptToken)
	require.Equal(t, 300.0, planBill.CompletionToken+voucherBill.CompletionToken+cashBill.CompletionToken)
	require.Equal(t, 10.0, planBill.Duration+voucherBill.Duration+cashBill.Duration)
	require.Equal(t, 1000.0, planBill.Consumption+voucherBill.Consumption+cashBill.Consumption)

	// the plan, voucher and cash rows must not each count the statement usage
	// on the API key quotas: the token quota counts the full call once, while
	// the fee quota only accumulates the charged (post-plan) fee
	requireAPIKeyQuotaUsage(t, ctx, db, 7, 1000, -50)
}

// seedAPIKeyQuotas creates the default unlimited token and fee quota rows of an
// access token so that deducting a statement with APIKey/TokenID accumulates the
// usage on both dimensions.
func seedAPIKeyQuotas(t *testing.T, ctx context.Context, tx bun.Tx, tokenID int64, apiKey string) {
	t.Helper()
	for _, valueType := range []types.AccountingQuotaValueType{
		types.AccountingQuotaValueTypeToken,
		types.AccountingQuotaValueTypeFee,
	} {
		quota := database.AccountAccessTokenQuota{
			APIKey:    apiKey,
			TokenID:   tokenID,
			QuotaType: types.AccountingQuotaTypeUnlimited,
			ValueType: valueType,
		}
		_, err := tx.NewInsert().Model(&quota).Exec(ctx)
		require.NoError(t, err)
	}
}

// requireAPIKeyQuotaUsage asserts the accumulated usage of an API key's token
// and fee quota rows.
func requireAPIKeyQuotaUsage(t *testing.T, ctx context.Context, db *database.DB, tokenID int64, wantToken, wantFee float64) {
	t.Helper()
	var quotas []database.AccountAccessTokenQuota
	err := db.Core.NewSelect().Model(&quotas).Where("token_id = ?", tokenID).Scan(ctx)
	require.NoError(t, err)
	require.Len(t, quotas, 2)

	for _, quota := range quotas {
		switch quota.ValueType {
		case types.AccountingQuotaValueTypeToken:
			require.Equal(t, wantToken, quota.Usage, "token quota usage")
		case types.AccountingQuotaValueTypeFee:
			require.Equal(t, wantFee, quota.Usage, "fee quota usage")
		}
	}
}

// sqlFixturesAccountStatementVouchers shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAccountStatementVouchers = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertAccountAccessTokenQuota_7c7ca2a": `INSERT INTO "account_access_token_quota" ("id", "api_key", "credential_version", "quota_type", "value_type", "period_start", "period_end", "usage", "quota", "last_used_at", "allocation", "token_id", "created_at", "updated_at") VALUES (DEFAULT, '', DEFAULT, 'unlimited', 'token', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 7, DEFAULT, DEFAULT) RETURNING "id", "credential_version", "period_start", "period_end", "usage", "quota", "last_used_at", "allocation", "created_at", "updated_at"`,
		"insertAccountAccessTokenQuota_08151c7": `INSERT INTO "account_access_token_quota" ("id", "api_key", "credential_version", "quota_type", "value_type", "period_start", "period_end", "usage", "quota", "last_used_at", "allocation", "token_id", "created_at", "updated_at") VALUES (DEFAULT, '', DEFAULT, 'unlimited', 'fee', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 7, DEFAULT, DEFAULT) RETURNING "id", "credential_version", "period_start", "period_end", "usage", "quota", "last_used_at", "allocation", "created_at", "updated_at"`,
		"selectAccountStatements_0b5967b":       `SELECT "account_statement"."id", "account_statement"."event_uuid", "account_statement"."user_uuid", "account_statement"."value", "account_statement"."scene", "account_statement"."op_uid", "account_statement"."created_at", "account_statement"."customer_id", "account_statement"."event_date", "account_statement"."price", "account_statement"."price_unit", "account_statement"."consumption", "account_statement"."value_type", "account_statement"."resource_id", "account_statement"."resource_name", "account_statement"."sku_id", "account_statement"."recorded_at", "account_statement"."sku_unit", "account_statement"."sku_unit_type", "account_statement"."sku_price_currency", "account_statement"."balance_type", "account_statement"."balance_value", "account_statement"."is_cancel", "account_statement"."event_value", "account_statement"."quota", "account_statement"."sub_bill_id", "account_statement"."discount", "account_statement"."regular_value", "account_statement"."prompt_token", "account_statement"."prompt_cached_token", "account_statement"."completion_token", "account_statement"."reasoning_token", "account_statement"."api_key", "account_statement"."token_id", "account_statement"."purpose", "account_statement"."purpose_desc", "account_statement"."data_type", "account_statement"."resolution", "account_statement"."duration", "account_statement"."voucher_no", "account_statement"."cost_amount", "account_statement"."cost_prompt_sku_id", "account_statement"."cost_completion_sku_id", "account_statement"."provider", "account_statement"."upstream_id", "account_statement"."request_model", "account_statement"."balance_value_prev", "account_statement"."token_plan_period_id", "account_statement"."recorded_at_unix", "account_statement"."discount_no", "account_statement"."namespace_discount" FROM "account_statements" AS "account_statement" WHERE (event_uuid = '30297aed-9255-59fa-b762-32b3fac63d80')`,
		"updateAccountVouchers_fffcfa6":         `UPDATE "account_vouchers" AS "account_voucher" SET status = 'active', updated_at = '{{timestamp}}' WHERE (status = 'pending') AND (begin_date <= '{{timestamp}}')`,
		"updateAccountVouchers_7b11408":         `UPDATE "account_vouchers" AS "account_voucher" SET status = 'expired', updated_at = '{{timestamp}}' WHERE (status = 'active') AND (end_date <= '{{timestamp}}')`,
		"selectAccountAccessTokenQuota_413bea6": `SELECT "account_access_token_quota"."id", "account_access_token_quota"."api_key", "account_access_token_quota"."credential_version", "account_access_token_quota"."quota_type", "account_access_token_quota"."value_type", "account_access_token_quota"."period_start", "account_access_token_quota"."period_end", "account_access_token_quota"."usage", "account_access_token_quota"."quota", "account_access_token_quota"."last_used_at", "account_access_token_quota"."allocation", "account_access_token_quota"."token_id", "account_access_token_quota"."created_at", "account_access_token_quota"."updated_at" FROM "account_access_token_quota" WHERE (token_id = 7)`,
		"selectAccountUsers_1ace72c":            `SELECT "account_user"."id", "account_user"."user_uuid", "account_user"."balance", "account_user"."cash_balance", "account_user"."low_balance_warn", "account_user"."low_balance_warn_at", "account_user"."negative_balance_warn_at" FROM "account_users" AS "account_user" WHERE (user_uuid = 'voucher-user')`,
	},
	Columns: map[string][]string{
		"accountAccessTokenQuotaFields_5a42d6e": {"id", "credential_version", "period_start", "period_end", "usage", "quota", "last_used_at", "allocation", "created_at", "updated_at"},
		"accountStatementsFields_8d5934b":       {"id", "event_uuid", "user_uuid", "value", "scene", "op_uid", "created_at", "customer_id", "event_date", "price", "price_unit", "consumption", "value_type", "resource_id", "resource_name", "sku_id", "recorded_at", "sku_unit", "sku_unit_type", "sku_price_currency", "balance_type", "balance_value", "is_cancel", "event_value", "quota", "sub_bill_id", "discount", "regular_value", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "api_key", "token_id", "purpose", "purpose_desc", "data_type", "resolution", "duration", "voucher_no", "cost_amount", "cost_prompt_sku_id", "cost_completion_sku_id", "provider", "upstream_id", "balance_value_prev", "token_plan_period_id", "recorded_at_unix"},
		"accountUsersFields_20bcd5c":            {"id", "user_uuid", "balance", "cash_balance", "low_balance_warn", "low_balance_warn_at", "negative_balance_warn_at"},
		"accountVouchersFields_694defa":         {"id", "voucher_no", "target_type", "target_uuid", "target_name", "total", "used", "begin_date", "end_date", "status", "rules", "notes", "issue_uuid", "issue_name", "created_at", "updated_at", "voucher_type", "voucher_name", "batch_no"},
		"accountBillsFields_51481ac":            {"id", "api_key", "data_type", "resolution", "cash_value", "unit_type", "cluster_id", "hardware_type", "period_id", "created_at", "updated_at"},
		"accountBillsFields_ef915ad":            {"id", "api_key", "data_type", "resolution", "voucher_no", "voucher_value", "unit_type", "cluster_id", "hardware_type", "period_id", "created_at", "updated_at"},
		"accountAccessTokenQuotaFields_3c228d7": {"id", "api_key", "credential_version", "quota_type", "value_type", "period_start", "period_end", "usage", "quota", "last_used_at", "allocation", "token_id", "created_at", "updated_at"},
		"accountBillsFields_dfb9e33":            {"id", "bill_date", "user_uuid", "scene", "customer_id", "value", "consumption", "prompt_token", "prompt_cached_token", "completion_token", "reasoning_token", "api_key", "count", "token_id", "data_type", "resolution", "duration", "voucher_no", "voucher_value", "cash_value", "unit_type", "cluster_id", "hardware_type", "period_id", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAccountStatementStore_DeductWithTokenPlanAndVoucher": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'plan-voucher-user', 0, 100, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns":["id","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[17,{"float":0},null,null]]},
{"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-TEST-PLAN-TOKEN-1', 'user', 'plan-voucher-user', 'plan-voucher-user', 40, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"any\",\"values\":null}}}', DEFAULT, 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING \"id\", \"used\", \"notes\", \"created_at\", \"updated_at\", \"voucher_name\", \"batch_no\"","bindings":[{"kind":"timestamp","value":"2026-11-04 13:57:46.529913+00:00"},{"kind":"timestamp","value":"2026-11-06 13:57:46.529913+00:00"}],"columns":["id","used","notes","created_at","updated_at","voucher_name","batch_no"],"rows":[[14,{"float":0},null,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"},"",""]]},
{"sql":"INSERT INTO \"account_token_plan_period_model_quota\" (\"id\", \"period_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 601, 'ns/model', 'text-generation', 1000, 500, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"quota_request_count\", \"used_request_count\", \"latest_used_at\", \"created_at\", \"updated_at\"","columns":["id","quota_request_count","used_request_count","latest_used_at","created_at","updated_at"],"rows":[[1,0,0,0,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}]]},
{"rows":[[10,0,0,0,{"float":0},{"float":0},null,"",{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}]],"sql_ref":"insertAccountAccessTokenQuota_7c7ca2a","columns_ref":"accountAccessTokenQuotaFields_5a42d6e"},
{"rows":[[11,0,0,0,{"float":0},{"float":0},null,"",{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}]],"sql_ref":"insertAccountAccessTokenQuota_08151c7","columns_ref":"accountAccessTokenQuotaFields_5a42d6e"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"account_token_plan_period_model_quota\".\"id\", \"account_token_plan_period_model_quota\".\"period_id\", \"account_token_plan_period_model_quota\".\"model_id\", \"account_token_plan_period_model_quota\".\"task_type\", \"account_token_plan_period_model_quota\".\"quota_tokens\", \"account_token_plan_period_model_quota\".\"used_tokens\", \"account_token_plan_period_model_quota\".\"quota_request_count\", \"account_token_plan_period_model_quota\".\"used_request_count\", \"account_token_plan_period_model_quota\".\"latest_used_at\", \"account_token_plan_period_model_quota\".\"created_at\", \"account_token_plan_period_model_quota\".\"updated_at\" FROM \"account_token_plan_period_model_quota\" WHERE (period_id = 601) AND (model_id = 'ns/model') ORDER BY id LIMIT 1 FOR UPDATE","columns":["id","period_id","model_id","task_type","quota_tokens","used_tokens","quota_request_count","used_request_count","latest_used_at","created_at","updated_at"],"rows":[[1,601,"ns/model","text-generation",1000,500,0,0,0,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}]]},
{"sql_ref":"selectAccountStatements_0b5967b","columns_ref":"accountStatementsFields_8d5934b"},
{"sql":"UPDATE \"account_token_plan_period_model_quota\" AS \"account_token_plan_period_model_quota\" SET \"period_id\" = 601, \"model_id\" = 'ns/model', \"task_type\" = 'text-generation', \"quota_tokens\" = 1000, \"used_tokens\" = 1000, \"quota_request_count\" = 0, \"used_request_count\" = 1, \"latest_used_at\" = {{unix}}, \"updated_at\" = '{{timestamp}}' WHERE (\"account_token_plan_period_model_quota\".\"id\" = 1) RETURNING *","bindings":[{"kind":"unix","value":"1793887066"},{"kind":"timestamp","value":"2026-11-05 13:57:46.532711+00:00"}],"columns":["id","period_id","model_id","task_type","quota_tokens","used_tokens","quota_request_count","used_request_count","latest_used_at","created_at","updated_at"],"rows":[[1,601,"ns/model","text-generation",1000,1000,0,1,1793887066,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.532711Z"}]]},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'plan-voucher-user') FOR UPDATE","rows":[[17,"plan-voucher-user",{"float":0},{"float":100},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql_ref":"selectAccountStatements_0b5967b","columns_ref":"accountStatementsFields_8d5934b"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.533346+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.533346+00:00"}],"affected":0,"sql_ref":"updateAccountVouchers_fffcfa6"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.533346+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.533346+00:00"}],"affected":0,"sql_ref":"updateAccountVouchers_7b11408"},
{"sql":"SELECT \"account_voucher\".\"id\", \"account_voucher\".\"voucher_no\", \"account_voucher\".\"target_type\", \"account_voucher\".\"target_uuid\", \"account_voucher\".\"target_name\", \"account_voucher\".\"total\", \"account_voucher\".\"used\", \"account_voucher\".\"begin_date\", \"account_voucher\".\"end_date\", \"account_voucher\".\"status\", \"account_voucher\".\"rules\", \"account_voucher\".\"notes\", \"account_voucher\".\"issue_uuid\", \"account_voucher\".\"issue_name\", \"account_voucher\".\"created_at\", \"account_voucher\".\"updated_at\", \"account_voucher\".\"voucher_type\", \"account_voucher\".\"voucher_name\", \"account_voucher\".\"batch_no\" FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = 'plan-voucher-user') AND (status = 'active') AND (begin_date <= '{{timestamp}}') AND (end_date > '{{timestamp}}') AND ((total - ABS(used)) > 0) ORDER BY \"end_date\" ASC, \"created_at\" ASC FOR UPDATE","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.533735+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.533736+00:00"}],"rows":[[14,"VC-TEST-PLAN-TOKEN-1","user","plan-voucher-user","plan-voucher-user",{"float":40},{"float":0},{"time":"2026-11-04T13:57:46.529913Z"},{"time":"2026-11-06T13:57:46.529913Z"},"active",{"text":"{\"token_limits\": {\"models\": {\"mode\": \"any\", \"values\": null}}, \"compute_limits\": null}"},null,"admin-uuid","admin",{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"},"token","",""]],"columns_ref":"accountVouchersFields_694defa"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '30297aed-9255-59fa-b762-32b3fac63d80', 'plan-voucher-user', -40, 15, DEFAULT, DEFAULT, 'ns/model', '{{timestamp}}', 0, '', 1000, 1, 'csghub://serverless/ns/model', '', 0, '{{timestamp}}', 0, '', '', 'voucher', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 100, 0, 300, 0, '7', 7, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10, 'VC-TEST-PLAN-TOKEN-1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 40, 601, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"created_at\", \"quota\", \"sub_bill_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.531553+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.531553+00:00"}],"columns":["id","op_uid","created_at","quota","sub_bill_id","purpose","purpose_desc","data_type","resolution","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","recorded_at_unix"],"rows":[[17,null,{"time":"2026-11-05T13:57:46.528631Z"},null,null,null,null,"","",{"float":0},null,null,"",0,null]]},
{"sql":"UPDATE \"account_vouchers\" AS \"account_voucher\" SET used = used + -40, updated_at = '{{timestamp}}' WHERE (id = 14)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.534355+00:00"}],"affected":1},
{"sql":"INSERT INTO \"account_bills\" AS \"account_bill\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{timestamp}}', 'plan-voucher-user', 15, 'ns/model', -40, 400, 40, 0, 120, 0, DEFAULT, 1, 7, DEFAULT, DEFAULT, 4, 'VC-TEST-PLAN-TOKEN-1', -40, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (bill_date, user_uuid, scene, customer_id, token_id, data_type, resolution, voucher_no, unit_type, cluster_id, hardware_type, period_id) DO UPDATE SET value = account_bill.value + -40, regular_value = account_bill.regular_value + 0, consumption = account_bill.consumption + 400, prompt_token = account_bill.prompt_token + 40, prompt_cached_token = account_bill.prompt_cached_token + 0, completion_token = account_bill.completion_token + 120, reasoning_token = account_bill.reasoning_token + 0, duration = account_bill.duration + 4, count = account_bill.count + 1, voucher_value = account_bill.voucher_value + -40, cash_value = account_bill.cash_value + 0, updated_at = current_timestamp RETURNING \"id\", \"api_key\", \"data_type\", \"resolution\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.531553+00:00"}],"rows":[[3,"","","",{"float":0},"","","",0,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}]],"columns_ref":"accountBillsFields_51481ac"},
{"sql":"update account_users set cash_balance=cash_balance + -10 where user_uuid='plan-voucher-user'","affected":1},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '30297aed-9255-59fa-b762-32b3fac63d80', 'plan-voucher-user', -10, 15, DEFAULT, DEFAULT, 'ns/model', '{{timestamp}}', 0, '', 1000, 1, 'csghub://serverless/ns/model', '', 0, '{{timestamp}}', 0, '', '', 'cash_balance', 90, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 100, 0, 300, 0, '7', 7, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 100, 601, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"created_at\", \"quota\", \"sub_bill_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.531553+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.531553+00:00"}],"columns":["id","op_uid","created_at","quota","sub_bill_id","purpose","purpose_desc","data_type","resolution","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","recorded_at_unix"],"rows":[[18,null,{"time":"2026-11-05T13:57:46.528631Z"},null,null,null,null,"","",null,{"float":0},null,null,"",0,null]]},
{"sql":"INSERT INTO \"account_token_plan_period_key_quota\" AS \"account_token_plan_period_key_quota\" (\"id\", \"period_id\", \"token_id\", \"model_id\", \"task_type\", \"quota_tokens\", \"used_tokens\", \"quota_request_count\", \"used_request_count\", \"remark\", \"latest_used_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 601, 7, 'ns/model', 'text-generation', 1000, 500, DEFAULT, 1, DEFAULT, {{unix}}, DEFAULT, DEFAULT) ON CONFLICT (period_id, token_id, model_id) DO UPDATE SET used_tokens = account_token_plan_period_key_quota.used_tokens + 500, used_request_count = account_token_plan_period_key_quota.used_request_count + 1, latest_used_at = {{unix}}, updated_at = current_timestamp RETURNING \"id\", \"quota_request_count\", \"remark\", \"created_at\", \"updated_at\"","bindings":[{"kind":"unix","value":"1793887066"},{"kind":"unix","value":"1793887066"}],"columns":["id","quota_request_count","remark","created_at","updated_at"],"rows":[[1,0,null,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}]]},
{"sql":"INSERT INTO \"account_bills\" AS \"account_bill\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{timestamp}}', 'plan-voucher-user', 15, 'ns/model', -10, 100, 10, 0, 30, 0, DEFAULT, 1, 7, DEFAULT, DEFAULT, 1, DEFAULT, DEFAULT, -10, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (bill_date, user_uuid, scene, customer_id, token_id, data_type, resolution, voucher_no, unit_type, cluster_id, hardware_type, period_id) DO UPDATE SET value = account_bill.value + -10, regular_value = account_bill.regular_value + 0, consumption = account_bill.consumption + 100, prompt_token = account_bill.prompt_token + 10, prompt_cached_token = account_bill.prompt_cached_token + 0, completion_token = account_bill.completion_token + 30, reasoning_token = account_bill.reasoning_token + 0, duration = account_bill.duration + 1, count = account_bill.count + 1, voucher_value = account_bill.voucher_value + 0, cash_value = account_bill.cash_value + -10, updated_at = current_timestamp RETURNING \"id\", \"api_key\", \"data_type\", \"resolution\", \"voucher_no\", \"voucher_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.531553+00:00"}],"rows":[[4,"","","","",{"float":0},"","","",0,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}]],"columns_ref":"accountBillsFields_ef915ad"},
{"sql":"INSERT INTO \"account_bills\" AS \"account_bill\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{timestamp}}', 'plan-voucher-user', 15, 'ns/model', -50, 500, 50, 0, 150, 0, DEFAULT, 1, 7, DEFAULT, DEFAULT, 5, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 601, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (bill_date, user_uuid, scene, customer_id, token_id, data_type, resolution, voucher_no, unit_type, cluster_id, hardware_type, period_id) DO UPDATE SET value = account_bill.value + -50, regular_value = account_bill.regular_value + 0, consumption = account_bill.consumption + 500, prompt_token = account_bill.prompt_token + 50, prompt_cached_token = account_bill.prompt_cached_token + 0, completion_token = account_bill.completion_token + 150, reasoning_token = account_bill.reasoning_token + 0, duration = account_bill.duration + 5, count = account_bill.count + 1, voucher_value = account_bill.voucher_value + 0, cash_value = account_bill.cash_value + 0, updated_at = current_timestamp RETURNING \"id\", \"api_key\", \"data_type\", \"resolution\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"regular_value\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.531553+00:00"}],"columns":["id","api_key","data_type","resolution","voucher_no","voucher_value","cash_value","unit_type","cluster_id","hardware_type","created_at","updated_at"],"rows":[[5,"","","","",{"float":0},{"float":0},"","","",{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}]]},
{"sql_ref":"selectAccountAccessTokenQuota_413bea6","columns_ref":"accountAccessTokenQuotaFields_3c228d7","rows":[
  [10,"",0,"unlimited","token",0,0,{"float":0},{"float":0},null,"",7,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}],
  [11,"",0,"unlimited","fee",0,0,{"float":0},{"float":0},null,"",7,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}]
]},
{"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"usage\" = 1000, \"period_start\" = 0, \"period_end\" = 0, \"last_used_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"account_access_token_quota\".\"id\" = 10)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.536359+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.536362+00:00"}],"affected":1},
{"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"usage\" = -50, \"period_start\" = 0, \"period_end\" = 0, \"last_used_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"account_access_token_quota\".\"id\" = 11)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.536359+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.536521+00:00"}],"affected":1},
{"tx":"commit"},
{"sql":"SELECT \"account_voucher\".\"id\", \"account_voucher\".\"voucher_no\", \"account_voucher\".\"target_type\", \"account_voucher\".\"target_uuid\", \"account_voucher\".\"target_name\", \"account_voucher\".\"total\", \"account_voucher\".\"used\", \"account_voucher\".\"begin_date\", \"account_voucher\".\"end_date\", \"account_voucher\".\"status\", \"account_voucher\".\"rules\", \"account_voucher\".\"notes\", \"account_voucher\".\"issue_uuid\", \"account_voucher\".\"issue_name\", \"account_voucher\".\"created_at\", \"account_voucher\".\"updated_at\", \"account_voucher\".\"voucher_type\", \"account_voucher\".\"voucher_name\", \"account_voucher\".\"batch_no\" FROM \"account_vouchers\" AS \"account_voucher\" WHERE (voucher_no = 'VC-TEST-PLAN-TOKEN-1')","rows":[[14,"VC-TEST-PLAN-TOKEN-1","user","plan-voucher-user","plan-voucher-user",{"float":40},{"float":-40},{"time":"2026-11-04T13:57:46.529913Z"},{"time":"2026-11-06T13:57:46.529913Z"},"active",{"text":"{\"token_limits\": {\"models\": {\"mode\": \"any\", \"values\": null}}, \"compute_limits\": null}"},null,"admin-uuid","admin",{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.534355Z"},"token","",""]],"columns_ref":"accountVouchersFields_694defa"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'plan-voucher-user')","rows":[[17,"plan-voucher-user",{"float":0},{"float":90},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_bill\".\"id\", \"account_bill\".\"bill_date\", \"account_bill\".\"user_uuid\", \"account_bill\".\"scene\", \"account_bill\".\"customer_id\", \"account_bill\".\"value\", \"account_bill\".\"consumption\", \"account_bill\".\"prompt_token\", \"account_bill\".\"prompt_cached_token\", \"account_bill\".\"completion_token\", \"account_bill\".\"reasoning_token\", \"account_bill\".\"api_key\", \"account_bill\".\"count\", \"account_bill\".\"token_id\", \"account_bill\".\"data_type\", \"account_bill\".\"resolution\", \"account_bill\".\"duration\", \"account_bill\".\"voucher_no\", \"account_bill\".\"voucher_value\", \"account_bill\".\"cash_value\", \"account_bill\".\"unit_type\", \"account_bill\".\"cluster_id\", \"account_bill\".\"hardware_type\", \"account_bill\".\"period_id\", \"account_bill\".\"regular_value\", \"account_bill\".\"created_at\", \"account_bill\".\"updated_at\" FROM \"account_bills\" AS \"account_bill\" WHERE (user_uuid = 'plan-voucher-user')","columns_ref":"accountBillsFields_dfb9e33","rows":[
  [3,"2026-11-05","plan-voucher-user",15,"ns/model",{"float":-40},{"float":400},{"float":40},{"float":0},{"float":120},{"float":0},"",{"float":1},7,"","",{"float":4},"VC-TEST-PLAN-TOKEN-1",{"float":-40},{"float":0},"","","",0,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}],
  [4,"2026-11-05","plan-voucher-user",15,"ns/model",{"float":-10},{"float":100},{"float":10},{"float":0},{"float":30},{"float":0},"",{"float":1},7,"","",{"float":1},"",{"float":0},{"float":-10},"","","",0,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}],
  [5,"2026-11-05","plan-voucher-user",15,"ns/model",{"float":-50},{"float":500},{"float":50},{"float":0},{"float":150},{"float":0},"",{"float":1},7,"","",{"float":5},"",{"float":0},{"float":0},"","","",601,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.528631Z"}]
]},
{"sql_ref":"selectAccountAccessTokenQuota_413bea6","columns_ref":"accountAccessTokenQuotaFields_3c228d7","rows":[
  [10,"",0,"unlimited","token",0,0,{"float":1000},{"float":0},{"time":"2026-11-05T13:57:46.536359Z"},"",7,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.536362Z"}],
  [11,"",0,"unlimited","fee",0,0,{"float":-50},{"float":0},{"time":"2026-11-05T13:57:46.536359Z"},"",7,{"time":"2026-11-05T13:57:46.528631Z"},{"time":"2026-11-05T13:57:46.536521Z"}]
]}
]`,
		},
		"TestAccountStatementStore_DeductWithTokenVoucher": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"account_users\" (\"id\", \"user_uuid\", \"balance\", \"cash_balance\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\") VALUES (DEFAULT, 'voucher-user', 0, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"low_balance_warn\", \"low_balance_warn_at\", \"negative_balance_warn_at\"","columns":["id","low_balance_warn","low_balance_warn_at","negative_balance_warn_at"],"rows":[[16,{"float":0},null,null]]},
{"sql":"INSERT INTO \"account_vouchers\" (\"id\", \"voucher_no\", \"target_type\", \"target_uuid\", \"target_name\", \"total\", \"used\", \"begin_date\", \"end_date\", \"status\", \"rules\", \"notes\", \"issue_uuid\", \"issue_name\", \"created_at\", \"updated_at\", \"voucher_type\", \"voucher_name\", \"batch_no\") VALUES (DEFAULT, 'VC-TEST-TOKEN-1', 'user', 'voucher-user', 'voucher-user', 40, DEFAULT, '{{timestamp}}', '{{timestamp}}', 'active', '{\"compute_limits\":null,\"token_limits\":{\"models\":{\"mode\":\"any\",\"values\":null}}}', DEFAULT, 'admin-uuid', 'admin', DEFAULT, DEFAULT, 'token', DEFAULT, DEFAULT) RETURNING \"id\", \"used\", \"notes\", \"created_at\", \"updated_at\", \"voucher_name\", \"batch_no\"","bindings":[{"kind":"timestamp","value":"2026-11-04 13:57:46.492838+00:00"},{"kind":"timestamp","value":"2026-11-06 13:57:46.492838+00:00"}],"columns":["id","used","notes","created_at","updated_at","voucher_name","batch_no"],"rows":[[13,{"float":0},null,{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.491449Z"},"",""]]},
{"rows":[[8,0,0,0,{"float":0},{"float":0},null,"",{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.491449Z"}]],"sql_ref":"insertAccountAccessTokenQuota_7c7ca2a","columns_ref":"accountAccessTokenQuotaFields_5a42d6e"},
{"rows":[[9,0,0,0,{"float":0},{"float":0},null,"",{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.491449Z"}]],"sql_ref":"insertAccountAccessTokenQuota_08151c7","columns_ref":"accountAccessTokenQuotaFields_5a42d6e"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"account_user\".\"id\", \"account_user\".\"user_uuid\", \"account_user\".\"balance\", \"account_user\".\"cash_balance\", \"account_user\".\"low_balance_warn\", \"account_user\".\"low_balance_warn_at\", \"account_user\".\"negative_balance_warn_at\" FROM \"account_users\" AS \"account_user\" WHERE (user_uuid = 'voucher-user') FOR UPDATE","rows":[[16,"voucher-user",{"float":0},{"float":0},{"float":0},null,null]],"columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_statement\".\"id\", \"account_statement\".\"event_uuid\", \"account_statement\".\"user_uuid\", \"account_statement\".\"value\", \"account_statement\".\"scene\", \"account_statement\".\"op_uid\", \"account_statement\".\"created_at\", \"account_statement\".\"customer_id\", \"account_statement\".\"event_date\", \"account_statement\".\"price\", \"account_statement\".\"price_unit\", \"account_statement\".\"consumption\", \"account_statement\".\"value_type\", \"account_statement\".\"resource_id\", \"account_statement\".\"resource_name\", \"account_statement\".\"sku_id\", \"account_statement\".\"recorded_at\", \"account_statement\".\"sku_unit\", \"account_statement\".\"sku_unit_type\", \"account_statement\".\"sku_price_currency\", \"account_statement\".\"balance_type\", \"account_statement\".\"balance_value\", \"account_statement\".\"is_cancel\", \"account_statement\".\"event_value\", \"account_statement\".\"quota\", \"account_statement\".\"sub_bill_id\", \"account_statement\".\"discount\", \"account_statement\".\"regular_value\", \"account_statement\".\"prompt_token\", \"account_statement\".\"prompt_cached_token\", \"account_statement\".\"completion_token\", \"account_statement\".\"reasoning_token\", \"account_statement\".\"api_key\", \"account_statement\".\"token_id\", \"account_statement\".\"purpose\", \"account_statement\".\"purpose_desc\", \"account_statement\".\"data_type\", \"account_statement\".\"resolution\", \"account_statement\".\"duration\", \"account_statement\".\"voucher_no\", \"account_statement\".\"cost_amount\", \"account_statement\".\"cost_prompt_sku_id\", \"account_statement\".\"cost_completion_sku_id\", \"account_statement\".\"provider\", \"account_statement\".\"upstream_id\", \"account_statement\".\"request_model\", \"account_statement\".\"balance_value_prev\", \"account_statement\".\"token_plan_period_id\", \"account_statement\".\"recorded_at_unix\", \"account_statement\".\"discount_no\", \"account_statement\".\"namespace_discount\" FROM \"account_statements\" AS \"account_statement\" WHERE (event_uuid = '684ba137-73dd-5bea-a637-57146d94badd')","columns_ref":"accountStatementsFields_8d5934b"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.495308+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.495308+00:00"}],"affected":0,"sql_ref":"updateAccountVouchers_fffcfa6"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.495308+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.495308+00:00"}],"affected":0,"sql_ref":"updateAccountVouchers_7b11408"},
{"sql":"SELECT \"account_voucher\".\"id\", \"account_voucher\".\"voucher_no\", \"account_voucher\".\"target_type\", \"account_voucher\".\"target_uuid\", \"account_voucher\".\"target_name\", \"account_voucher\".\"total\", \"account_voucher\".\"used\", \"account_voucher\".\"begin_date\", \"account_voucher\".\"end_date\", \"account_voucher\".\"status\", \"account_voucher\".\"rules\", \"account_voucher\".\"notes\", \"account_voucher\".\"issue_uuid\", \"account_voucher\".\"issue_name\", \"account_voucher\".\"created_at\", \"account_voucher\".\"updated_at\", \"account_voucher\".\"voucher_type\", \"account_voucher\".\"voucher_name\", \"account_voucher\".\"batch_no\" FROM \"account_vouchers\" AS \"account_voucher\" WHERE (target_uuid = 'voucher-user') AND (status = 'active') AND (begin_date <= '{{timestamp}}') AND (end_date > '{{timestamp}}') AND ((total - ABS(used)) > 0) ORDER BY \"end_date\" ASC, \"created_at\" ASC FOR UPDATE","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.495738+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.495738+00:00"}],"rows":[[13,"VC-TEST-TOKEN-1","user","voucher-user","voucher-user",{"float":40},{"float":0},{"time":"2026-11-04T13:57:46.492838Z"},{"time":"2026-11-06T13:57:46.492838Z"},"active",{"text":"{\"token_limits\": {\"models\": {\"mode\": \"any\", \"values\": null}}, \"compute_limits\": null}"},null,"admin-uuid","admin",{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.491449Z"},"token","",""]],"columns_ref":"accountVouchersFields_694defa"},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '684ba137-73dd-5bea-a637-57146d94badd', 'voucher-user', -40, 15, DEFAULT, DEFAULT, 'ns/model', '{{timestamp}}', 0, '', 1000, 0, 'csghub://serverless/ns/model', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', 'voucher', 0, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 100, 0, 300, 0, '7', 7, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10, 'VC-TEST-TOKEN-1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 40, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"created_at\", \"quota\", \"sub_bill_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.494125+00:00"}],"columns":["id","op_uid","created_at","quota","sub_bill_id","purpose","purpose_desc","data_type","resolution","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","token_plan_period_id","recorded_at_unix"],"rows":[[15,null,{"time":"2026-11-05T13:57:46.491449Z"},null,null,null,null,"","",{"float":0},null,null,"",0,null,null]]},
{"sql":"UPDATE \"account_vouchers\" AS \"account_voucher\" SET used = used + -40, updated_at = '{{timestamp}}' WHERE (id = 13)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.4964+00:00"}],"affected":1},
{"sql":"INSERT INTO \"account_bills\" AS \"account_bill\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{timestamp}}', 'voucher-user', 15, 'ns/model', -40, 400, 40, 0, 120, 0, DEFAULT, 1, 7, DEFAULT, DEFAULT, 4, 'VC-TEST-TOKEN-1', -40, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (bill_date, user_uuid, scene, customer_id, token_id, data_type, resolution, voucher_no, unit_type, cluster_id, hardware_type, period_id) DO UPDATE SET value = account_bill.value + -40, regular_value = account_bill.regular_value + 0, consumption = account_bill.consumption + 400, prompt_token = account_bill.prompt_token + 40, prompt_cached_token = account_bill.prompt_cached_token + 0, completion_token = account_bill.completion_token + 120, reasoning_token = account_bill.reasoning_token + 0, duration = account_bill.duration + 4, count = account_bill.count + 1, voucher_value = account_bill.voucher_value + -40, cash_value = account_bill.cash_value + 0, updated_at = current_timestamp RETURNING \"id\", \"api_key\", \"data_type\", \"resolution\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.494125+00:00"}],"rows":[[1,"","","",{"float":0},"","","",0,{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.491449Z"}]],"columns_ref":"accountBillsFields_51481ac"},
{"rows":[[16,"voucher-user",{"float":0},{"float":0},{"float":0},null,null]],"sql_ref":"selectAccountUsers_1ace72c","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"update account_users set cash_balance=cash_balance + -60 where user_uuid='voucher-user'","affected":1},
{"sql":"INSERT INTO \"account_statements\" (\"id\", \"event_uuid\", \"user_uuid\", \"value\", \"scene\", \"op_uid\", \"created_at\", \"customer_id\", \"event_date\", \"price\", \"price_unit\", \"consumption\", \"value_type\", \"resource_id\", \"resource_name\", \"sku_id\", \"recorded_at\", \"sku_unit\", \"sku_unit_type\", \"sku_price_currency\", \"balance_type\", \"balance_value\", \"is_cancel\", \"event_value\", \"quota\", \"sub_bill_id\", \"discount\", \"regular_value\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"token_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\") VALUES (DEFAULT, '684ba137-73dd-5bea-a637-57146d94badd', 'voucher-user', -60, 15, DEFAULT, DEFAULT, 'ns/model', '{{timestamp}}', 0, '', 1000, 0, 'csghub://serverless/ns/model', '', 0, '0001-01-01 00:00:00+00:00', 0, '', '', 'cash_balance', -60, FALSE, 0, DEFAULT, DEFAULT, 0, 0, 100, 0, 300, 0, '7', 7, DEFAULT, DEFAULT, DEFAULT, DEFAULT, 10, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"op_uid\", \"created_at\", \"quota\", \"sub_bill_id\", \"purpose\", \"purpose_desc\", \"data_type\", \"resolution\", \"voucher_no\", \"cost_amount\", \"cost_prompt_sku_id\", \"cost_completion_sku_id\", \"provider\", \"upstream_id\", \"request_model\", \"balance_value_prev\", \"token_plan_period_id\", \"recorded_at_unix\", \"discount_no\", \"namespace_discount\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.494125+00:00"}],"columns":["id","op_uid","created_at","quota","sub_bill_id","purpose","purpose_desc","data_type","resolution","voucher_no","cost_amount","cost_prompt_sku_id","cost_completion_sku_id","provider","upstream_id","balance_value_prev","token_plan_period_id","recorded_at_unix"],"rows":[[16,null,{"time":"2026-11-05T13:57:46.491449Z"},null,null,null,null,"","",null,{"float":0},null,null,"",0,null,null,null]]},
{"sql":"INSERT INTO \"account_bills\" AS \"account_bill\" (\"id\", \"bill_date\", \"user_uuid\", \"scene\", \"customer_id\", \"value\", \"consumption\", \"prompt_token\", \"prompt_cached_token\", \"completion_token\", \"reasoning_token\", \"api_key\", \"count\", \"token_id\", \"data_type\", \"resolution\", \"duration\", \"voucher_no\", \"voucher_value\", \"cash_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '{{timestamp}}', 'voucher-user', 15, 'ns/model', -60, 600, 60, 0, 180, 0, DEFAULT, 1, 7, DEFAULT, DEFAULT, 6, DEFAULT, DEFAULT, -60, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (bill_date, user_uuid, scene, customer_id, token_id, data_type, resolution, voucher_no, unit_type, cluster_id, hardware_type, period_id) DO UPDATE SET value = account_bill.value + -60, regular_value = account_bill.regular_value + 0, consumption = account_bill.consumption + 600, prompt_token = account_bill.prompt_token + 60, prompt_cached_token = account_bill.prompt_cached_token + 0, completion_token = account_bill.completion_token + 180, reasoning_token = account_bill.reasoning_token + 0, duration = account_bill.duration + 6, count = account_bill.count + 1, voucher_value = account_bill.voucher_value + 0, cash_value = account_bill.cash_value + -60, updated_at = current_timestamp RETURNING \"id\", \"api_key\", \"data_type\", \"resolution\", \"voucher_no\", \"voucher_value\", \"unit_type\", \"cluster_id\", \"hardware_type\", \"period_id\", \"regular_value\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.494125+00:00"}],"rows":[[2,"","","","",{"float":0},"","","",0,{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.491449Z"}]],"columns_ref":"accountBillsFields_ef915ad"},
{"sql_ref":"selectAccountAccessTokenQuota_413bea6","columns_ref":"accountAccessTokenQuotaFields_3c228d7","rows":[
  [8,"",0,"unlimited","token",0,0,{"float":0},{"float":0},null,"",7,{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.491449Z"}],
  [9,"",0,"unlimited","fee",0,0,{"float":0},{"float":0},null,"",7,{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.491449Z"}]
]},
{"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"usage\" = 1000, \"period_start\" = 0, \"period_end\" = 0, \"last_used_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"account_access_token_quota\".\"id\" = 8)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.498277+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.49828+00:00"}],"affected":1},
{"sql":"UPDATE \"account_access_token_quota\" AS \"account_access_token_quota\" SET \"usage\" = -100, \"period_start\" = 0, \"period_end\" = 0, \"last_used_at\" = '{{timestamp}}', \"updated_at\" = '{{timestamp}}' WHERE (\"account_access_token_quota\".\"id\" = 9)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:57:46.498277+00:00"},{"kind":"timestamp","value":"2026-11-05 13:57:46.498453+00:00"}],"affected":1},
{"tx":"commit"},
{"sql":"SELECT \"account_voucher\".\"id\", \"account_voucher\".\"voucher_no\", \"account_voucher\".\"target_type\", \"account_voucher\".\"target_uuid\", \"account_voucher\".\"target_name\", \"account_voucher\".\"total\", \"account_voucher\".\"used\", \"account_voucher\".\"begin_date\", \"account_voucher\".\"end_date\", \"account_voucher\".\"status\", \"account_voucher\".\"rules\", \"account_voucher\".\"notes\", \"account_voucher\".\"issue_uuid\", \"account_voucher\".\"issue_name\", \"account_voucher\".\"created_at\", \"account_voucher\".\"updated_at\", \"account_voucher\".\"voucher_type\", \"account_voucher\".\"voucher_name\", \"account_voucher\".\"batch_no\" FROM \"account_vouchers\" AS \"account_voucher\" WHERE (voucher_no = 'VC-TEST-TOKEN-1')","rows":[[13,"VC-TEST-TOKEN-1","user","voucher-user","voucher-user",{"float":40},{"float":-40},{"time":"2026-11-04T13:57:46.492838Z"},{"time":"2026-11-06T13:57:46.492838Z"},"active",{"text":"{\"token_limits\": {\"models\": {\"mode\": \"any\", \"values\": null}}, \"compute_limits\": null}"},null,"admin-uuid","admin",{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.4964Z"},"token","",""]],"columns_ref":"accountVouchersFields_694defa"},
{"rows":[[16,"voucher-user",{"float":0},{"float":-60},{"float":0},null,null]],"sql_ref":"selectAccountUsers_1ace72c","columns_ref":"accountUsersFields_20bcd5c"},
{"sql":"SELECT \"account_bill\".\"id\", \"account_bill\".\"bill_date\", \"account_bill\".\"user_uuid\", \"account_bill\".\"scene\", \"account_bill\".\"customer_id\", \"account_bill\".\"value\", \"account_bill\".\"consumption\", \"account_bill\".\"prompt_token\", \"account_bill\".\"prompt_cached_token\", \"account_bill\".\"completion_token\", \"account_bill\".\"reasoning_token\", \"account_bill\".\"api_key\", \"account_bill\".\"count\", \"account_bill\".\"token_id\", \"account_bill\".\"data_type\", \"account_bill\".\"resolution\", \"account_bill\".\"duration\", \"account_bill\".\"voucher_no\", \"account_bill\".\"voucher_value\", \"account_bill\".\"cash_value\", \"account_bill\".\"unit_type\", \"account_bill\".\"cluster_id\", \"account_bill\".\"hardware_type\", \"account_bill\".\"period_id\", \"account_bill\".\"regular_value\", \"account_bill\".\"created_at\", \"account_bill\".\"updated_at\" FROM \"account_bills\" AS \"account_bill\" WHERE (user_uuid = 'voucher-user')","columns_ref":"accountBillsFields_dfb9e33","rows":[
  [1,"2026-11-05","voucher-user",15,"ns/model",{"float":-40},{"float":400},{"float":40},{"float":0},{"float":120},{"float":0},"",{"float":1},7,"","",{"float":4},"VC-TEST-TOKEN-1",{"float":-40},{"float":0},"","","",0,{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.491449Z"}],
  [2,"2026-11-05","voucher-user",15,"ns/model",{"float":-60},{"float":600},{"float":60},{"float":0},{"float":180},{"float":0},"",{"float":1},7,"","",{"float":6},"",{"float":0},{"float":-60},"","","",0,{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.491449Z"}]
]},
{"sql_ref":"selectAccountAccessTokenQuota_413bea6","columns_ref":"accountAccessTokenQuotaFields_3c228d7","rows":[
  [8,"",0,"unlimited","token",0,0,{"float":1000},{"float":0},{"time":"2026-11-05T13:57:46.498277Z"},"",7,{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.49828Z"}],
  [9,"",0,"unlimited","fee",0,0,{"float":-100},{"float":0},{"time":"2026-11-05T13:57:46.498277Z"},"",7,{"time":"2026-11-05T13:57:46.491449Z"},{"time":"2026-11-05T13:57:46.498453Z"}]
]}
]`,
		},
	},
})
