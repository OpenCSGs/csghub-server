package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		_, err := db.ExecContext(ctx, `
			ALTER TABLE edge_serving_applications
				ADD COLUMN inference_protocols jsonb,
				ADD COLUMN media_price bigint NOT NULL DEFAULT 0
		`)
		return err
	}, func(ctx context.Context, db *bun.DB) error {
		_, err := db.ExecContext(ctx, `
			ALTER TABLE edge_serving_applications
				DROP COLUMN media_price,
				DROP COLUMN inference_protocols
		`)
		return err
	})
}
