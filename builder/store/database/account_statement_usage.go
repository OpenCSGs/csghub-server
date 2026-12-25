package database

import (
	"context"
	"fmt"
	"log/slog"
	"math"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/accounting/utils"
	"opencsg.com/csghub-server/common/types"
)

// updateFeeBill writes the bill row of one real money movement (cash or
// voucher). Money rows always bill on period_id 0, so the default bills view
// (period_id = 0) shows every real spend — including the uncovered share of a
// partially covered token plan call and pure pay-as-you-go charges under a
// resolved period (cases 3/8). The plan-absorbed share is the only bill row
// that carries a token plan period; it is written separately through
// updateFeeBillRow.
//
// It intentionally does not touch the API key quotas: one statement can be
// split into several money rows (one per voucher plus the cash row) that all
// carry the same usage detail, so recording usage here would count it once per
// row. Usage is recorded once per statement by recordAPIKeyUsage instead.
func updateFeeBill(ctx context.Context, tx bun.Tx, input AccountStatement, billValues BillValues) error {
	// input is passed by value: zeroing the period here never leaks to callers
	input.TokenPlanPeriodID = 0
	return updateFeeBillRow(ctx, tx, input, billValues)
}

// recordAPIKeyUsage applies one statement's usage to its API key quotas exactly
// once. The caller passes the statement before its fee is split into money
// rows, so Value stays the charged fee and Consumption stays the full call
// detail; the per-voucher and cash bill rows all carry that same detail and
// must not each count it.
func recordAPIKeyUsage(ctx context.Context, tx bun.Tx, input AccountStatement) {
	if input.TokenID <= 0 {
		return
	}
	if err := UpdateAPIKeyUsage(ctx, tx, input); err != nil {
		// The bill itself must not fail because the quota side effect failed,
		// matching the pre-existing behaviour.
		slog.WarnContext(ctx, "failed to update api key usage", slog.Any("err", err), slog.Int64("token_id", input.TokenID))
	}
}

// updateFeeBillRow upserts one account_bills row for a fee movement without
// the API key usage side effect; a zero TotalValue writes no row (zero-value
// fee semantics). The row bills on input.TokenPlanPeriodID as-is: only the
// token plan split uses this to write a period-attributed plan row.
func updateFeeBillRow(ctx context.Context, tx bun.Tx, input AccountStatement, billValues BillValues) error {
	if !utils.IsNeedCalculateBill(input.Scene) {
		return nil
	}
	billRes, err := GetConsumeResource(ctx, tx, input)
	if err != nil {
		return fmt.Errorf("get consume resource for %s user %s, error:%w", input.EventUUID, input.UserUUID, err)
	}
	if billValues.TotalValue != 0 {
		// calculate bill
		bill := AccountBill{
			BillDate:          input.EventDate,
			UserUUID:          input.UserUUID,
			Scene:             input.Scene,
			CustomerID:        input.CustomerID,
			Value:             billValues.TotalValue,
			Consumption:       billValues.Consumption,
			PromptToken:       input.PromptToken,
			PromptCachedToken: input.PromptCachedToken,
			CompletionToken:   input.CompletionToken,
			ReasoningToken:    input.ReasoningToken,
			Count:             1,
			TokenID:           input.TokenID,
			DataType:          input.DataType,
			Resolution:        input.Resolution,
			Duration:          input.Duration,
			VoucherNo:         input.VoucherNo,
			VoucherValue:      billValues.VoucherValue,
			RegularValue:      input.RegularValue,
			CashValue:         billValues.CashValue,
			ClusterID:         billRes.ClusterID,
			HardwareType:      billRes.HardwareType,
			PeriodID:          input.TokenPlanPeriodID,
		}
		if input.Scene == types.SceneMultiModalServerless {
			bill.UnitType = input.SkuUnitType
		}

		// depend on unique index for update
		_, err := tx.NewInsert().Model(&bill).
			On("CONFLICT (bill_date, user_uuid, scene, customer_id, token_id, data_type, resolution, voucher_no, unit_type, cluster_id, hardware_type, period_id) DO UPDATE").
			Set("value = account_bill.value + ?", billValues.TotalValue).
			Set("regular_value = account_bill.regular_value + ?", input.RegularValue).
			Set("consumption = account_bill.consumption + ?", billValues.Consumption).
			Set("prompt_token = account_bill.prompt_token + ?", input.PromptToken).
			Set("prompt_cached_token = account_bill.prompt_cached_token + ?", input.PromptCachedToken).
			Set("completion_token = account_bill.completion_token + ?", input.CompletionToken).
			Set("reasoning_token = account_bill.reasoning_token + ?", input.ReasoningToken).
			Set("duration = account_bill.duration + ?", input.Duration).
			Set("count = account_bill.count + ?", 1).
			Set("voucher_value = account_bill.voucher_value + ?", billValues.VoucherValue).
			Set("cash_value = account_bill.cash_value + ?", billValues.CashValue).
			Set("updated_at = current_timestamp").
			Exec(ctx)

		if err != nil {
			return fmt.Errorf("update bill for %s user %s, error:%w", input.EventUUID, input.UserUUID, err)
		}
	}
	return nil
}

// updateSubscription records one charge on the usage row of its subscription
// bill. It does not depend on the scene: a charge contributes to the
// subscription statistics only when a subscription actually participated in it
// (the charge carries the subscription bill). Used keeps accumulating the
// consumed amount, while the subscription price discount savings are recorded
// separately so the two are never mixed.
func updateSubscription(ctx context.Context, tx bun.Tx, input AccountStatement) error {
	// Free, pure pay-as-you-go and account-discount-replaced usage carries no
	// subscription bill: the subscription did not participate in the charge.
	if input.SubBillID <= 0 {
		return nil
	}

	// Subscription price discounts belong to the CSGHub subscription; the
	// charge's subscription bill is resolved from that product. A subscription
	// without a price discount still consumed the bill's period, so the charge
	// is recorded with zero savings.
	if err := UpdateSubscriptionUsage(ctx, tx, input, types.SKUCSGHub, subscriptionSavingsOf(input)); err != nil {
		return fmt.Errorf("update subscription usage for %d, error: %w", types.SKUCSGHub, err)
	}

	return nil
}

// subscriptionSavingsOf returns the positive amount the subscription price
// discount granted on this statement. The account-level discount applies to
// the regular price first, so the subscription rate reduces that discounted
// amount; a statement without an account-level rate starts from the regular
// price. Only the subscription rate counts: the account discount savings are
// tracked on account_discounts instead.
func subscriptionSavingsOf(input AccountStatement) float64 {
	if input.Discount <= 0 || input.Discount >= 1 {
		return 0
	}
	base := math.Abs(input.RegularValue)
	if input.NamespaceDiscount > 0 && input.NamespaceDiscount < 1 {
		base *= input.NamespaceDiscount
	}
	return base * (1 - input.Discount)
}

func recordDiscountUsage(ctx context.Context, tx bun.Tx, discountNo string, value float64) error {
	if len(discountNo) < 1 {
		return nil
	}
	return UpdateDiscountUsage(ctx, tx, discountNo, value)
}
