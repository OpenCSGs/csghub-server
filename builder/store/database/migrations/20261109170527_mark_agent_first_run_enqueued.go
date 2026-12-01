package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		_, err := db.ExecContext(ctx, "ALTER TABLE agent_first_run_successes ADD COLUMN enqueued_at TIMESTAMPTZ")
		return err
	}, func(ctx context.Context, db *bun.DB) error {
		_, err := db.ExecContext(ctx, "ALTER TABLE agent_first_run_successes DROP COLUMN enqueued_at")
		return err
	})
}
