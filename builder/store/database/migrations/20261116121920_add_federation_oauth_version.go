package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		// Existing authorizations start at version 1; every later write advances it.
		_, err := db.ExecContext(ctx, "ALTER TABLE federation_adapter_oauth_tokens ADD COLUMN IF NOT EXISTS version BIGINT NOT NULL DEFAULT 1")
		return err
	}, func(ctx context.Context, db *bun.DB) error {
		// Rollback removes write fencing and must be paired with the previous server binary.
		_, err := db.ExecContext(ctx, "ALTER TABLE federation_adapter_oauth_tokens DROP COLUMN IF EXISTS version")
		return err
	})
}
