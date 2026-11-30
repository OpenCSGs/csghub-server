package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// repairInviterGiftBillPeriodV2SQL realigns the last bill's period_end with the
// subscription for inviter gifts that extended last_period_end without
// extending the bill. Status APIs read the period from the last bill.
//
// It supersedes 20261115120126_repair_inviter_gift_subscription_bill_period,
// whose presents filter excluded every real gift: inviter gift presents are
// stored with the canceled status (value 0) as a marker, and the first gift can
// be written in the same transaction as the bill, so it shares its created_at.
//
// A row is repaired only when all of these hold:
//   - the bill is the active CSGLite subscription's last bill, owned by it;
//   - the bill is a zero-amount paid subscription_create bill (the only kind
//     the inviter gift extends);
//   - the bill ends before the subscription does;
//   - the owner has inviter presents (activity 1004) created at or after the
//     bill, and the gap is at most one month (31 days) per such present, so
//     drift not explained by gifts is left alone.
const repairInviterGiftBillPeriodV2SQL = `
UPDATE account_subscription_bills AS b
SET period_end = s.last_period_end, updated_at = NOW()
FROM account_subscriptions AS s
WHERE s.last_bill_id = b.id
  AND b.sub_id = s.id
  AND b.user_uuid = s.user_uuid
  AND b.sku_type = s.sku_type
  AND s.sku_type = 4
  AND s.status = 'active'
  AND b.status = 'paid'
  AND b.reason = 'subscription_create'
  AND b.amount_paid = 0
  AND b.period_end < s.last_period_end
  AND s.last_period_end <= b.period_end + (
    SELECT COUNT(*) FROM account_presents AS p
    WHERE p.user_uuid = s.user_uuid
      AND p.activity_id = 1004
      AND p.created_at >= b.created_at
  ) * INTERVAL '31 days'
`

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		res, err := db.ExecContext(ctx, repairInviterGiftBillPeriodV2SQL)
		if err != nil {
			return fmt.Errorf("repair inviter gift subscription bill period: %w", err)
		}
		affected, _ := res.RowsAffected()
		fmt.Printf(" [up migration] repaired %d subscription bills ", affected)
		return nil
	}, func(ctx context.Context, db *bun.DB) error {
		// The previous period_end values are not recoverable; nothing to roll back.
		return nil
	})
}
