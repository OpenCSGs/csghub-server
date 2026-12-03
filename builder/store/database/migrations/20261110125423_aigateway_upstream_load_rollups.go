package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(migrateAIGatewayUpstreamLoad, rollbackAIGatewayUpstreamLoad)
}

func migrateAIGatewayUpstreamLoad(ctx context.Context, db *bun.DB) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE aigateway_metrics_events ADD COLUMN upstream_attempts jsonb"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `CREATE TABLE aigateway_upstream_load_rollups (
			window_end timestamptz NOT NULL,
			model_id text NOT NULL,
			upstream_id bigint NOT NULL,
			protocol text NOT NULL,
			stream boolean NOT NULL,
			prompt_band smallint NOT NULL,
			attempts bigint NOT NULL,
			failures bigint NOT NULL,
			ttft_samples bigint NOT NULL,
			speed_samples bigint NOT NULL,
			ttft_p90 double precision NOT NULL,
			speed_p50 double precision NOT NULL,
			baseline_ttft double precision NOT NULL,
			baseline_speed double precision NOT NULL,
			penalty double precision NOT NULL,
			load_dimension text NOT NULL,
			load_limit bigint NOT NULL,
			load_samples bigint NOT NULL,
			queue_samples bigint NOT NULL,
			load_p90 double precision NOT NULL,
			healthy_load double precision NOT NULL,
			soft_until timestamptz,
			cache_requests bigint NOT NULL,
			cache_samples bigint NOT NULL,
			cache_prompt_tokens bigint NOT NULL,
			cache_read_tokens bigint NOT NULL,
			cache_creation_tokens bigint NOT NULL,
			PRIMARY KEY (window_end, model_id, upstream_id, protocol, stream, prompt_band)
		)`)
		return err
	})
}

func rollbackAIGatewayUpstreamLoad(ctx context.Context, db *bun.DB) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "DROP TABLE aigateway_upstream_load_rollups"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "ALTER TABLE aigateway_metrics_events DROP COLUMN upstream_attempts")
		return err
	})
}
