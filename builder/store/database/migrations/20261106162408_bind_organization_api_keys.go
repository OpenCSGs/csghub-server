package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

// Existing API keys remain unbound; both migration directions tolerate repeated execution.
func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		// Commit each statement separately so the column lock is released before indexing.
		if _, err := db.ExecContext(ctx, "ALTER TABLE access_tokens ADD COLUMN IF NOT EXISTS bound_user_uuid VARCHAR"); err != nil {
			return err
		}
		_, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_access_tokens_bound_user ON access_tokens (bound_user_uuid, ns_uuid)
			WHERE bound_user_uuid IS NOT NULL AND deleted_at IS NULL`)
		return err
	}, func(ctx context.Context, db *bun.DB) error {
		// Rollback removes only the schema additions and leaves all key records unchanged.
		if _, err := db.ExecContext(ctx, "DROP INDEX IF EXISTS idx_access_tokens_bound_user"); err != nil {
			return err
		}
		_, err := db.ExecContext(ctx, "ALTER TABLE access_tokens DROP COLUMN IF EXISTS bound_user_uuid")
		return err
	})
}
