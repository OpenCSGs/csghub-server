package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// namespace_discount records the account-level (namespace) discount rate of a
// statement, while discount keeps the subscription price discount rate. The
// namespace rate is applied to the regular price first and the subscription
// rate to that discounted amount, so the two savings can be reported apart and
// only the namespace share accumulates on account_discounts.used_amount.
//
// The SaaS history archive has three table topologies and every existing one
// must be updated in one transaction, because the archive sync triggers copy
// rows positionally (`INSERT ... SELECT NEW.*`):
//   - pre-cutover: account_statements (ordinary) plus the archive twin
//     account_statements_partitioned;
//   - post-cutover: account_statements is the partitioned table and the old
//     ordinary table lives on as account_statements_back;
//   - post-rollback: account_statements is restored as the ordinary table from
//     _back, while the partitioned copy is retained as
//     account_statements_failed_partitioned. The restored table keeps a sync
//     trigger into that copy, so the copy must carry the column too or the
//     trigger inserts one value more than the destination has columns.
//
// The column is appended last everywhere so the positional copies stay
// aligned. Rows written before this migration stored the namespace discount
// rate in discount (they carry a discount_no); that value is copied to the new
// column so historical statements keep their meaning. discount is deliberately
// left untouched on those rows: it is read-only history, and preserving it
// keeps reports and exports that still read the legacy column from showing a
// discounted statement as undiscounted.
func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			tables := []string{
				"account_statements",
				"account_statements_partitioned",
				"account_statements_back",
				"account_statements_failed_partitioned",
			}

			// Add the column to every topology before touching rows: a sync
			// trigger may copy an updated row positionally into a twin that
			// must already have the new column.
			for _, table := range tables {
				exists, err := accountStatementsTableExists(ctx, tx, table)
				if err != nil {
					return err
				}
				if !exists {
					continue
				}
				if _, err := tx.ExecContext(ctx,
					fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS namespace_discount DOUBLE PRECISION NOT NULL DEFAULT 0`, table)); err != nil {
					return fmt.Errorf("add namespace_discount to %s: %w", table, err)
				}
			}

			for _, table := range tables {
				exists, err := accountStatementsTableExists(ctx, tx, table)
				if err != nil {
					return err
				}
				if !exists {
					continue
				}
				// A discount_no marks an account-level discount; such a row
				// recorded that rate in discount before this migration. Copy,
				// never move: discount stays the legacy value for readers that
				// have not switched to namespace_discount yet. The
				// namespace_discount = 0 guard makes the copy idempotent and
				// keeps a replayed row from overwriting a stacked statement,
				// where discount holds the subscription rate and the namespace
				// rate lives in namespace_discount.
				if _, err := tx.ExecContext(ctx,
					fmt.Sprintf(`UPDATE %s SET namespace_discount = discount WHERE discount_no <> '' AND discount > 0 AND namespace_discount = 0`, table)); err != nil {
					return fmt.Errorf("backfill namespace_discount on %s: %w", table, err)
				}
			}

			return nil
		})
	}, func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			tables := []string{
				"account_statements",
				"account_statements_partitioned",
				"account_statements_back",
				"account_statements_failed_partitioned",
			}

			// Up never rewrote discount, so rolling back only drops the
			// derived column; the legacy discount values are already intact.
			for _, table := range tables {
				exists, err := accountStatementsTableExists(ctx, tx, table)
				if err != nil {
					return err
				}
				if !exists {
					continue
				}
				if _, err := tx.ExecContext(ctx,
					fmt.Sprintf(`ALTER TABLE %s DROP COLUMN IF EXISTS namespace_discount`, table)); err != nil {
					return fmt.Errorf("drop namespace_discount from %s: %w", table, err)
				}
			}

			return nil
		})
	})
}

func accountStatementsTableExists(ctx context.Context, tx bun.Tx, name string) (bool, error) {
	var exists bool
	if err := tx.NewRaw(`SELECT to_regclass(?) IS NOT NULL`, name).Scan(ctx, &exists); err != nil {
		return false, fmt.Errorf("inspect table %s: %w", name, err)
	}
	return exists, nil
}
