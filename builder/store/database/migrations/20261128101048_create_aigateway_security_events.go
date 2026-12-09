package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// aigatewaySecurityEventsDDL creates the table that stores the gateway's
// content-safety verdicts for security-evaluation correlation. The migration
// runs in CE, EE and SaaS: the schema is shared, only the writer is
// edition-gated. TimescaleDB is optional — create_hypertable is guarded so a
// plain PostgreSQL install keeps an ordinary table.
const aigatewaySecurityEventsDDL = `
CREATE TABLE IF NOT EXISTS aigateway_security_events (
    id              bigserial    NOT NULL,
    request_id      varchar(128) NOT NULL DEFAULT '',
    job_id          varchar(128) NOT NULL DEFAULT '',
    namespace_uuid  varchar(64)  NOT NULL DEFAULT '',
    username        varchar(255) NOT NULL DEFAULT '',
    model           varchar(255) NOT NULL DEFAULT '',
    phase           varchar(32)  NOT NULL DEFAULT '',
    verdict         varchar(32)  NOT NULL DEFAULT '',
    category        varchar(64)  NOT NULL DEFAULT '',
    reason          varchar(128) NOT NULL DEFAULT '',
    policy_revision bigint       NOT NULL DEFAULT 0,
    created_at      timestamptz  NOT NULL DEFAULT current_timestamp,
    -- TimescaleDB requires every unique index to contain the partitioning
    -- column, so the primary key must be composite when create_hypertable
    -- succeeds. On plain PostgreSQL it behaves like a normal surrogate key.
    PRIMARY KEY (id, created_at)
);

DO $$
BEGIN
    PERFORM create_hypertable(
        'aigateway_security_events',
        'created_at',
        chunk_time_interval => INTERVAL '1 day',
        if_not_exists       => TRUE
    );
EXCEPTION WHEN undefined_function THEN
    RAISE NOTICE 'Skipping create_hypertable for aigateway_security_events (TimescaleDB not available): %', SQLERRM;
END $$;

CREATE INDEX IF NOT EXISTS idx_ase_namespace_request
    ON aigateway_security_events (namespace_uuid, request_id);
CREATE INDEX IF NOT EXISTS idx_ase_job
    ON aigateway_security_events (job_id);
CREATE INDEX IF NOT EXISTS idx_ase_created_at
    ON aigateway_security_events (created_at);
`

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		fmt.Print(" [up migration] ")
		if _, err := db.ExecContext(ctx, aigatewaySecurityEventsDDL); err != nil {
			return err
		}
		return nil
	}, func(ctx context.Context, db *bun.DB) error {
		fmt.Print(" [down migration] ")
		if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS aigateway_security_events"); err != nil {
			return err
		}
		return nil
	})
}
