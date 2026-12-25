package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// The charging path resolves the paid subscription bill whose period covers an
// event time, including for events delivered after the subscription expired.
// Without this index that lookup filters every bill of the user and sorts the
// result, which repeats for each usage event once a subscription is no longer
// active. The index follows the query's equality columns and its period range.
func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		_, err := db.NewCreateIndex().
			Table("account_subscription_bills").
			Index("idx_account_subscription_bill_useruuid_skutype_status_period").
			Column("user_uuid", "sku_type", "status", "period_start", "period_end").
			IfNotExists().
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("create account_subscription_bills period index: %w", err)
		}
		return nil
	}, func(ctx context.Context, db *bun.DB) error {
		_, err := db.NewDropIndex().
			Index("idx_account_subscription_bill_useruuid_skutype_status_period").
			IfExists().
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("drop account_subscription_bills period index: %w", err)
		}
		return nil
	})
}
