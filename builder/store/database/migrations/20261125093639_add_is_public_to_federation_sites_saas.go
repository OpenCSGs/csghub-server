package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

// AddIsPublicToFederationSites marks which federation sites the anonymous site
// list may expose. Existing rows stay private until an administrator publishes
// them, so an upgrade never widens what clients can see.
func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		_, err := db.ExecContext(ctx, `ALTER TABLE federation_sites ADD COLUMN IF NOT EXISTS is_public BOOLEAN NOT NULL DEFAULT FALSE`)
		return err
	}, func(ctx context.Context, db *bun.DB) error {
		_, err := db.ExecContext(ctx, `ALTER TABLE federation_sites DROP COLUMN IF EXISTS is_public`)
		return err
	})
}
