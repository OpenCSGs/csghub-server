package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(addSandboxImageRef, dropSandboxImageRef)
}

func addSandboxImageRef(ctx context.Context, db *bun.DB) error {
	// Legacy tasks have no evidence of their original image. Leave them unbound.
	_, err := db.ExecContext(ctx, "ALTER TABLE deploy_tasks ADD COLUMN IF NOT EXISTS sandbox_image_ref TEXT")
	return err
}

func dropSandboxImageRef(ctx context.Context, db *bun.DB) error {
	_, err := db.ExecContext(ctx, "ALTER TABLE deploy_tasks DROP COLUMN IF EXISTS sandbox_image_ref")
	return err
}
