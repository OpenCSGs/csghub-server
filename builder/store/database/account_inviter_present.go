package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/types"
)

// SendInviterPresent grants the inviter reward described by the activity
// configuration in account_activities, so the gift follows data instead of
// code constants:
//
//   - one voucher per configured voucher type: token carries
//     voucher_token_value cents and compute carries voucher_compute_value;
//   - voucher validity is valid_duration_month months when configured,
//     otherwise valid_duration seconds;
//   - csglite_month positive months of CSGLite subscription (billed at zero)
//     plus its license; zero skips the subscription and the license;
//   - the present total is the sum of the vouchers actually issued, so the
//     recorded gift value always matches what was handed out.
//
// A zero amount for a type skips that voucher, so callers pass every voucher
// type the activity may grant and let this store drop the unconfigured ones.
// This payout path does not re-check the activity window on purpose: the user
// service creates the reward obligation only while the activity grants, and an
// obligation created earlier must still be paid after the activity closes.
// An activity that grants nothing (no voucher value and no plan month) is
// refused with ErrActivityNotGrantable, as is a configured voucher type the
// caller did not pass. The caller's amounts and dates are ignored.
//
// The grant is idempotent per (inviter, activity, invitee) and runs in one
// transaction: advisory subscription lock, account row lock, activity config
// read, present + subscription + vouchers, so a partial
// failure leaves no trace and the pending award stays retryable.
func (ap *accountPresentStoreImpl) SendInviterPresent(ctx context.Context, gift NewUserPresentGift) (bool, error) {
	awarded := false
	err := ap.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		awarded = false
		if err := lockSubscription(ctx, tx, types.SKUCSGLite, gift.Present.UserUUID); err != nil {
			return err
		}
		if err := ensureAndLockInviterAccount(ctx, tx, gift.Present.UserUUID); err != nil {
			return err
		}
		var existing AccountPresent
		err := tx.NewSelect().Model(&existing).
			Where("user_uuid = ? AND activity_id = ? AND participant_uuid = ?", gift.Present.UserUUID, gift.Present.ActivityID, gift.Present.ParticipantUUID).
			Limit(1).Scan(ctx)
		if err == nil {
			if existing.Status != types.AccountPresentStatusCanceled {
				slog.WarnContext(ctx, "legacy inviter present already exists; skipping gift", "inviter", gift.Present.OpUID, "invitee", gift.Present.ParticipantUUID)
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if gift.Present.OpUID != gift.Present.UserUUID {
			err = tx.NewSelect().Model(&existing).
				Where("user_uuid = ? AND activity_id = ? AND participant_uuid = ?", gift.Present.OpUID, gift.Present.ActivityID, gift.Present.ParticipantUUID).
				Limit(1).Scan(ctx)
			if err == nil {
				slog.WarnContext(ctx, "legacy inviter present already exists under user UUID; skipping gift", "inviter", gift.Present.OpUID, "invitee", gift.Present.ParticipantUUID)
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}

		activity, err := findActivity(ctx, tx, gift.Present.ActivityID)
		if err != nil {
			return err
		}
		if activity == nil {
			return fmt.Errorf("%w: activity %d not found", ErrActivityNotGrantable, gift.Present.ActivityID)
		}
		if err := applyInviterActivityRules(&gift, activity); err != nil {
			return err
		}

		if err := assertAffectedOneRow(tx.NewInsert().Model(&gift.Present).Exec(ctx)); err != nil {
			return err
		}

		if activity.CsgliteMonth > 0 {
			if err := applyInviterSubscription(ctx, tx, gift, int(activity.CsgliteMonth)); err != nil {
				return err
			}
		}
		for i := range gift.Vouchers {
			if gift.Vouchers[i].Total <= 0 {
				continue
			}
			voucherNo, err := genVoucherNo(ctx, tx)
			if err != nil {
				return err
			}
			gift.Vouchers[i].VoucherNo = voucherNo
			if err := assertAffectedOneRow(tx.NewInsert().Model(&gift.Vouchers[i]).Exec(ctx)); err != nil {
				return err
			}
		}
		awarded = true
		return nil
	})
	return awarded, err
}

// applyInviterActivityRules fills the gift from the activity configuration:
// voucher face values, validity window and voucher dates, and the present
// total. It rejects configurations that would issue a partial or empty gift.
func applyInviterActivityRules(gift *NewUserPresentGift, activity *AccountActivity) error {
	if activity.VoucherTokenValue < 0 || activity.VoucherComputeValue < 0 || activity.CsgliteMonth < 0 {
		return fmt.Errorf("%w: activity %d has a negative gift value (token:%d compute:%d csglite:%d)",
			ErrActivityNotGrantable, activity.ActID, activity.VoucherTokenValue, activity.VoucherComputeValue, activity.CsgliteMonth)
	}
	if activity.VoucherTokenValue == 0 && activity.VoucherComputeValue == 0 && activity.CsgliteMonth == 0 {
		return fmt.Errorf("%w: activity %d configures no inviter gift", ErrActivityNotGrantable, activity.ActID)
	}

	now := time.Now()
	gift.Present.Value = 0
	configured := map[types.VoucherType]int64{
		types.VoucherTypeToken:   activity.VoucherTokenValue,
		types.VoucherTypeCompute: activity.VoucherComputeValue,
	}
	for i := range gift.Vouchers {
		gift.Vouchers[i].Total = float64(configured[gift.Vouchers[i].VoucherType])
		if gift.Vouchers[i].Total > 0 {
			gift.Present.Value += gift.Vouchers[i].Total
		}
	}
	for voucherType, value := range configured {
		if value > 0 && !hasVoucherType(gift.Vouchers, voucherType) {
			return fmt.Errorf("%w: activity %d configures a %s voucher the gift does not carry",
				ErrActivityNotGrantable, activity.ActID, voucherType)
		}
	}
	if gift.Present.Value == 0 {
		return nil
	}

	end, err := inviterVoucherEndDate(now, activity)
	if err != nil {
		return err
	}
	for i := range gift.Vouchers {
		if gift.Vouchers[i].Total <= 0 {
			continue
		}
		gift.Vouchers[i].BeginDate = NormalizeBeginDate(now)
		gift.Vouchers[i].EndDate = NormalizeEndDate(end)
		if len(gift.Vouchers[i].VoucherName) < 1 {
			gift.Vouchers[i].VoucherName = fmt.Sprintf("%s - %s voucher", activity.ActName, gift.Vouchers[i].VoucherType)
		}
	}
	return nil
}

func hasVoucherType(vouchers []AccountVoucher, voucherType types.VoucherType) bool {
	for i := range vouchers {
		if vouchers[i].VoucherType == voucherType {
			return true
		}
	}
	return false
}

// inviterVoucherEndDate resolves the voucher validity from the activity: whole
// months when valid_duration_month is set, otherwise valid_duration seconds.
func inviterVoucherEndDate(now time.Time, activity *AccountActivity) (time.Time, error) {
	switch {
	case activity.ValidDurationMonth > 0:
		return now.AddDate(0, int(activity.ValidDurationMonth), 0), nil
	case activity.ValidDuration > 0:
		return now.Add(time.Duration(activity.ValidDuration) * time.Second), nil
	default:
		return time.Time{}, fmt.Errorf("%w: activity %d has no voucher validity configured",
			ErrActivityNotGrantable, activity.ActID)
	}
}

func ensureAndLockInviterAccount(ctx context.Context, tx bun.Tx, userUUID string) error {
	account := AccountUser{UserUUID: userUUID, Balance: 0, CashBalance: 0}
	if _, err := tx.NewInsert().Model(&account).On("CONFLICT (user_uuid) DO NOTHING").Exec(ctx); err != nil {
		return fmt.Errorf("ensure inviter account: %w", err)
	}
	if err := tx.NewSelect().Model(&account).Where("user_uuid = ?", userUUID).For("UPDATE").Scan(ctx); err != nil {
		return fmt.Errorf("lock inviter account: %w", err)
	}
	return nil
}

func applyInviterSubscription(ctx context.Context, tx bun.Tx, gift NewUserPresentGift, months int) error {
	if months <= 0 {
		return nil
	}
	var sub AccountSubscription
	err := tx.NewSelect().Model(&sub).Where("user_uuid = ? AND sku_type = ?", gift.Present.UserUUID, types.SKUCSGLite).Order("id DESC").Limit(1).For("UPDATE").Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return insertNewUserPresentSubscription(ctx, tx, gift, months)
	}
	if err != nil {
		return err
	}
	// A paid subscription is protected for both invite rewards and the
	// registration present: grant the vouchers but leave the subscription, its
	// paid period, its bill and its license untouched. In particular, reactivating
	// a canceled (closed) paid subscription would keep its next price and let the
	// renewal worker charge the user once the new period ends.
	if sub.AmountPaidTotal > 0 {
		slog.WarnContext(ctx, "skip invite reward csglite subscription because the user has a paid subscription",
			slog.String("user_uuid", sub.UserUUID),
			slog.Int64("subscription_id", sub.ID),
			slog.String("subscription_status", string(sub.Status)))
		return nil
	}
	now := time.Now()
	if sub.Status == types.SubscriptionStatusActive && sub.LastPeriodEnd.After(now) {
		return extendSubscription(ctx, tx, &sub, gift, months, false)
	}
	return reactivateInviterSubscription(ctx, tx, &sub, gift, now, months)
}

// extendSubscription appends months to a subscription that still has time left.
// The caller decides which statuses are eligible; this helper only needs the
// subscription's current last_period_end. A paid bill with a positive amount is
// protected: the gift leaves it untouched and grants no extra time. A zero-amount
// bill (a previous gift) is extended. When createGiftBill is true a new
// zero-amount bill records this gift even when the previous zero-amount bill
// could be extended in place; the new-user present uses that bill as the marker
// that its subscription month was actually granted. Invite rewards keep the
// in-place extension so the status API and usage rows stay consistent.
func extendSubscription(ctx context.Context, tx bun.Tx, sub *AccountSubscription, gift NewUserPresentGift, months int, createGiftBill bool) error {
	var bill AccountSubscriptionBill
	if err := tx.NewSelect().Model(&bill).Where("id = ? AND sub_id = ? AND user_uuid = ? AND sku_type = ?", sub.LastBillID, sub.ID, sub.UserUUID, sub.SkuType).Scan(ctx); err != nil {
		return fmt.Errorf("load unexpired subscription bill: %w", err)
	}
	if bill.Status == types.BillingStatusPaid && bill.AmountPaid > 0 {
		return nil
	}
	giftStart := sub.LastPeriodEnd
	sub.LastPeriodEnd = calculateEndTimeByMonth(giftStart, months)
	if createGiftBill || bill.Status != types.BillingStatusPaid {
		giftBill := AccountSubscriptionBill{SubID: sub.ID, EventUUID: gift.Present.EventUUID.String(), UserUUID: sub.UserUUID, Status: types.BillingStatusPaid, Reason: types.BillingReasonSubscriptionCreate, PeriodStart: giftStart, PeriodEnd: sub.LastPeriodEnd, PriceID: sub.PriceID, ResourceID: sub.ResourceID, SkuType: sub.SkuType, Explain: gift.Present.OpDesc}
		if err := assertAffectedOneRow(tx.NewInsert().Model(&giftBill).Exec(ctx)); err != nil {
			return err
		}
		sub.LastBillID = giftBill.ID
	} else {
		// Zero-amount paid bill: extend it in place so the status API (which reads the
		// period from the last bill) and its usage rows stay consistent with the subscription.
		bill.PeriodEnd = sub.LastPeriodEnd
		if err := assertAffectedOneRow(tx.NewUpdate().Model(&bill).Column("period_end", "updated_at").WherePK().Exec(ctx)); err != nil {
			return fmt.Errorf("extend subscription bill: %w", err)
		}
	}
	if err := assertAffectedOneRow(tx.NewUpdate().Model(sub).Column("last_period_end", "last_bill_id", "updated_at").WherePK().Exec(ctx)); err != nil {
		return err
	}
	return saveSubscriptionLicense(ctx, tx, sub, gift.License)
}

// reactivateInviterSubscription grants a fresh gifted period starting now to a
// subscription that is no longer running: expired, closed by the user, or
// canceled by the renewal worker. A canceled subscription may still carry the
// next price the user chose before canceling, because a zero-difference plan
// update writes next_price_id without charging (fee_gap == 0), so
// amount_paid_total stays 0 and the paid guard does not skip it. Reusing that
// row as-is would resume the canceled auto-renewal: when the gifted months end,
// the renewal worker charges the stale next price against the user's
// cancellation. Only an auto-renewal that is still on keeps its next price;
// otherwise it is cleared so the gift expires like a fresh present (the
// renewal worker finds no price and cancels without charging).
func reactivateInviterSubscription(ctx context.Context, tx bun.Tx, sub *AccountSubscription, gift NewUserPresentGift, now time.Time, months int) error {
	autoRenewing := sub.Status == types.SubscriptionStatusActive
	var price AccountPrice
	query := tx.NewSelect().Model(&price).Where("sku_type = ? AND sku_kind = ? AND resource_id = ? AND sku_unit_type = ?", types.SKUCSGLite, types.SKUTimeSpan, gift.PlanResourceID, types.UnitMonth)
	if err := filterSubscriptionPurchasePrice(query, types.SKUCSGLite).Order("created_at DESC").Limit(1).Scan(ctx); err != nil {
		return err
	}
	end := calculateEndTimeByMonth(now, months)
	bill := AccountSubscriptionBill{SubID: sub.ID, EventUUID: gift.Present.EventUUID.String(), UserUUID: sub.UserUUID, Status: types.BillingStatusPaid, Reason: types.BillingReasonSubscriptionCreate, PeriodStart: now, PeriodEnd: end, PriceID: price.ID, ResourceID: price.ResourceID, SkuType: price.SkuType, Discount: price.Discount, Explain: gift.Present.OpDesc}
	if err := assertAffectedOneRow(tx.NewInsert().Model(&bill).Exec(ctx)); err != nil {
		return err
	}
	sub.Status = types.SubscriptionStatusActive
	sub.PriceID, sub.ResourceID, sub.LastBillID = price.ID, price.ResourceID, bill.ID
	sub.StartAt, sub.LastPeriodStart, sub.LastPeriodEnd = now, now, end
	sub.EndAt = time.Time{}
	if !autoRenewing {
		sub.NextPriceID = 0
		sub.NextResourceID = ""
	}
	if err := assertAffectedOneRow(tx.NewUpdate().Model(sub).WherePK().Exec(ctx)); err != nil {
		return err
	}
	return saveSubscriptionLicense(ctx, tx, sub, gift.License)
}
