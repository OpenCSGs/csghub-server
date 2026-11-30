package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/types"
)

// AccountDiscount mirrors the discount model of builder/store/database at the
// time of this migration: one unified discount per user or organization
// namespace (target uuid) that multiplies every in-scope fee entry, with an
// optional cap on the total discounted savings.
type AccountDiscount struct {
	ID          int64                     `bun:",pk,autoincrement" json:"id"`
	No          string                    `bun:",notnull,unique" json:"no"`   // discount code, e.g. DS-2026-000001
	Name        string                    `bun:",notnull,unique" json:"name"` // administrator-defined discount name
	TargetType  string                    `bun:",notnull" json:"target_type"` // user or org
	TargetUUID  string                    `bun:",notnull" json:"target_uuid"` // namespace uuid
	TargetName  string                    `bun:",notnull" json:"target_name"`
	Discount    float64                   `bun:",notnull" json:"discount"` // discount rate, e.g. 0.7 charges 70% of the regular price
	CapAmount   float64                   `bun:",notnull,default:0" json:"cap_amount"`
	UsedAmount  float64                   `bun:",notnull,default:0" json:"used_amount"`
	StartAt     int64                     `bun:",notnull" json:"start_at"` // validity window start, unit(second)
	EndAt       int64                     `bun:",notnull" json:"end_at"`   // validity window end, unit(second)
	Status      types.DiscountStatus      `bun:",notnull" json:"status"`
	EffectScope types.DiscountEffectScope `bun:",type:jsonb,nullzero" json:"effect_scope"`
	Notes       string                    `bun:",nullzero" json:"notes"`
	IssueUUID   string                    `bun:",notnull" json:"issue_uuid"`
	IssueName   string                    `bun:",notnull" json:"issue_name"`
	times
}

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		fmt.Print(" [up migration] create_table_account_discount")
		if err := createTables(ctx, db, AccountDiscount{}); err != nil {
			return fmt.Errorf("failed to create table account_discount, error: %w", err)
		}

		// A namespace may have at most one active unified discount; pending,
		// expired and revoked rows stay outside the constraint. The store
		// additionally keeps the windows of all pending and active discounts of
		// one namespace non-overlapping on create and update, so at any instant
		// at most one discount is effective. This partial unique index is the
		// authoritative guard for the active count only: its predicate is
		// status = 'active', which the lookup queries below do not imply
		// (they filter status IN ('pending','active') or none at all), so it
		// cannot serve them and a separate access index is required.
		_, err := db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS uq_account_discount_target_active
			ON account_discounts (target_uuid) WHERE status = 'active'`)
		if err != nil {
			return fmt.Errorf("failed to create unique index for account_discounts on target_uuid, error: %w", err)
		}

		// Serve every target-scoped read: the effective discount lookup
		// (target_uuid, status, start_at range), the namespace list
		// (target_uuid prefix) and the window overlap check
		// (target_uuid, status, start_at range), the last of which runs while
		// holding the per-target advisory lock and therefore must not scan the
		// whole table. Mirrors the voucher index on
		// (target_uuid, status, begin_date).
		_, err = db.NewCreateIndex().
			Model(&AccountDiscount{}).
			Index("idx_account_discount_target_status_start_at").
			Column("target_uuid", "status", "start_at").
			IfNotExists().
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to create index for account_discounts on target_uuid/status/start_at, error: %w", err)
		}

		// serve the lazy status refresh: pending rows entering their window and
		// active rows leaving it
		_, err = db.NewCreateIndex().
			Model(&AccountDiscount{}).
			Index("idx_account_discount_status_start_at").
			Column("status", "start_at").
			IfNotExists().
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to create index for account_discounts on status/start_at, error: %w", err)
		}

		_, err = db.NewCreateIndex().
			Model(&AccountDiscount{}).
			Index("idx_account_discount_status_end_at").
			Column("status", "end_at").
			IfNotExists().
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to create index for account_discounts on status/end_at, error: %w", err)
		}

		return nil
	}, func(ctx context.Context, db *bun.DB) error {
		fmt.Print(" [down migration] create_table_account_discount")
		return dropTables(ctx, db, AccountDiscount{})
	})
}
