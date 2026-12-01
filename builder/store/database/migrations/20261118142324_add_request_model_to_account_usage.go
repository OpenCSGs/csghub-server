package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

const accountStatementsRequestModelIndex = "idx_account_statements_user_request_model_date"

// request_model records the model the client asked for before automatic
// routing replaced it with the serving model (the "auto" virtual model is the
// first consumer). The planner sets it for every request; events from paths
// that bypass the planner keep the default empty value.
//
// The SaaS history archive has two table topologies and both must be updated
// in one transaction, because the archive sync triggers copy rows positionally
// (`INSERT ... SELECT NEW.*`):
//   - pre-cutover: account_statements (ordinary) plus the archive twin
//     account_statements_partitioned;
//   - post-cutover: account_statements is the partitioned table and the old
//     ordinary table lives on as account_statements_back, which is still
//     written by the reverse sync trigger.
//
// The composite index supports the per-user / per-requested-model date range
// scan of the Auto usage statistics. It is built CONCURRENTLY on the ordinary
// table so the charge hot table keeps accepting writes; on a partitioned
// account_statements (post-cutover) the index is created by the regular DDL
// path and should be applied during a low-traffic release window, matching the
// history-archive cutover plan.
func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE account_statements ADD COLUMN IF NOT EXISTS request_model VARCHAR(255) NOT NULL DEFAULT ''"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "ALTER TABLE IF EXISTS account_statements_partitioned ADD COLUMN IF NOT EXISTS request_model VARCHAR(255) DEFAULT ''"); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "ALTER TABLE IF EXISTS account_statements_back ADD COLUMN IF NOT EXISTS request_model VARCHAR(255) NOT NULL DEFAULT ''")
			return err
		})
		if err != nil {
			return err
		}
		return ensureAccountStatementsRequestModelIndex(ctx, db)
	}, func(ctx context.Context, db *bun.DB) error {
		if err := dropAccountStatementsRequestModelIndex(ctx, db); err != nil {
			return err
		}
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE IF EXISTS account_statements_partitioned DROP COLUMN IF EXISTS request_model"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "ALTER TABLE IF EXISTS account_statements_back DROP COLUMN IF EXISTS request_model"); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "ALTER TABLE account_statements DROP COLUMN IF EXISTS request_model")
			return err
		})
	})
}

// ensureAccountStatementsRequestModelIndex detects the history-archive
// topology and picks the least invasive way to build the index.
func ensureAccountStatementsRequestModelIndex(ctx context.Context, db *bun.DB) error {
	kind, err := accountStatementsRelKind(ctx, db)
	if err != nil {
		return err
	}
	if kind == "p" {
		return ensurePartitionedAccountStatementsRequestModelIndex(ctx, db)
	}
	return ensureConcurrentAccountStatementsRequestModelIndex(ctx, db)
}

func accountStatementsRelKind(ctx context.Context, db *bun.DB) (string, error) {
	var kind string
	if err := db.NewRaw(`SELECT COALESCE((
			SELECT relkind::text FROM pg_class WHERE oid = to_regclass('account_statements')
		), '')`).Scan(ctx, &kind); err != nil {
		return "", fmt.Errorf("inspect account_statements relation kind: %w", err)
	}
	if kind == "" {
		return "", fmt.Errorf("account_statements does not exist")
	}
	return kind, nil
}

// ensureConcurrentAccountStatementsRequestModelIndex builds the index without
// blocking writes. A failed CONCURRENTLY build leaves an invalid index behind,
// so an existing but invalid index is dropped and rebuilt.
func ensureConcurrentAccountStatementsRequestModelIndex(ctx context.Context, db *bun.DB) error {
	valid, err := accountStatementsRequestModelIndexValid(ctx, db)
	if err != nil {
		return err
	}
	if !valid {
		if exists, err := relationExists(ctx, db, accountStatementsRequestModelIndex); err != nil {
			return err
		} else if exists {
			if _, err := db.NewRaw(`DROP INDEX CONCURRENTLY IF EXISTS ?`, bun.Ident(accountStatementsRequestModelIndex)).Exec(ctx); err != nil {
				return fmt.Errorf("drop invalid %s: %w", accountStatementsRequestModelIndex, err)
			}
		}
		if _, err := db.NewRaw(`CREATE INDEX CONCURRENTLY IF NOT EXISTS ? ON account_statements (user_uuid, request_model, event_date)`,
			bun.Ident(accountStatementsRequestModelIndex)).Exec(ctx); err != nil {
			return fmt.Errorf("create %s concurrently: %w", accountStatementsRequestModelIndex, err)
		}
	}
	return nil
}

// ensurePartitionedAccountStatementsRequestModelIndex keeps the regular DDL
// path for the post-cutover partitioned table, where PostgreSQL does not
// support CREATE INDEX CONCURRENTLY on the parent.
func ensurePartitionedAccountStatementsRequestModelIndex(ctx context.Context, db *bun.DB) error {
	valid, err := accountStatementsRequestModelIndexValid(ctx, db)
	if err != nil {
		return err
	}
	if !valid {
		if exists, err := relationExists(ctx, db, accountStatementsRequestModelIndex); err != nil {
			return err
		} else if exists {
			if _, err := db.NewRaw(`DROP INDEX IF EXISTS ?`, bun.Ident(accountStatementsRequestModelIndex)).Exec(ctx); err != nil {
				return fmt.Errorf("drop invalid %s: %w", accountStatementsRequestModelIndex, err)
			}
		}
		if _, err := db.NewRaw(`CREATE INDEX IF NOT EXISTS ? ON account_statements (user_uuid, request_model, event_date)`,
			bun.Ident(accountStatementsRequestModelIndex)).Exec(ctx); err != nil {
			return fmt.Errorf("create %s: %w", accountStatementsRequestModelIndex, err)
		}
	}
	return nil
}

func accountStatementsRequestModelIndexValid(ctx context.Context, db *bun.DB) (bool, error) {
	var valid bool
	if err := db.NewRaw(`SELECT COALESCE((
			SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass(?)
		), false)`, accountStatementsRequestModelIndex).Scan(ctx, &valid); err != nil {
		return false, fmt.Errorf("inspect %s validity: %w", accountStatementsRequestModelIndex, err)
	}
	return valid, nil
}

func relationExists(ctx context.Context, db *bun.DB, name string) (bool, error) {
	var exists bool
	if err := db.NewRaw(`SELECT to_regclass(?) IS NOT NULL`, name).Scan(ctx, &exists); err != nil {
		return false, fmt.Errorf("inspect relation %s: %w", name, err)
	}
	return exists, nil
}

func dropAccountStatementsRequestModelIndex(ctx context.Context, db *bun.DB) error {
	kind, err := accountStatementsRelKind(ctx, db)
	if err != nil {
		return err
	}
	exists, err := relationExists(ctx, db, accountStatementsRequestModelIndex)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if kind == "p" {
		_, err = db.NewRaw(`DROP INDEX IF EXISTS ?`, bun.Ident(accountStatementsRequestModelIndex)).Exec(ctx)
		return err
	}
	_, err = db.NewRaw(`DROP INDEX CONCURRENTLY IF EXISTS ?`, bun.Ident(accountStatementsRequestModelIndex)).Exec(ctx)
	return err
}
