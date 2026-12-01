package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// addSvcNameToMCPResources marks platform MCPs that run as a Space deployment.
// Background inspection resolves the latest deployment through svc_name while
// the stored url keeps serving clients, so both may be populated.
//
// svc_name is NOT NULL DEFAULT ” instead of nullable: mcp_resources rows are
// scanned into a plain string field, and a NULL column would break those
// scans. An empty value means "not Space-backed", which keeps existing rows on
// the current inspection path.
func init() {
	Migrations.MustRegister(addSvcNameToMCPResources, dropSvcNameFromMCPResources)
}

func addSvcNameToMCPResources(ctx context.Context, db *bun.DB) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		statements := []string{
			`ALTER TABLE mcp_resources
				ADD COLUMN IF NOT EXISTS svc_name VARCHAR NOT NULL DEFAULT ''`,
			`DROP VIEW IF EXISTS agent_mcp_server_all_views`,
			`CREATE VIEW agent_mcp_server_all_views AS
			-- built-in, no need_install (global)
			SELECT
				'builtin:' || mr.id::text AS id,
				mr.name,
				mr.description,
				'' AS user_uuid,
				mr.protocol,
				mr.url,
				mr.svc_name,
				mr.headers,
				true AS built_in,
				mr.need_install AS need_install,
				true AS installed,
				mr.created_at,
				mr.updated_at
			FROM mcp_resources mr
			WHERE mr.need_install = FALSE
			UNION ALL
			-- built-in, need_install (installed per user config)
			SELECT
				'builtin:' || mr.id::text AS id,
				mr.name,
				mr.description,
				amsc.user_uuid AS user_uuid,
				mr.protocol,
				mr.url,
				mr.svc_name,
				COALESCE(amsc.headers, mr.headers) AS headers,
				true AS built_in,
				mr.need_install AS need_install,
				true AS installed,
				mr.created_at,
				mr.updated_at
			FROM agent_mcp_server_configs amsc
			JOIN mcp_resources mr
				ON mr.id = amsc.resource_id
			WHERE mr.need_install = TRUE
			UNION ALL
			-- user-added (always installed, never Space-backed)
			SELECT
				'user:' || ams.id::text AS id,
				ams.name,
				ams.description,
				ams.user_uuid,
				ams.protocol,
				ams.url,
				'' AS svc_name,
				ams.headers,
				false AS built_in,
				false AS need_install,
				true AS installed,
				ams.created_at,
				ams.updated_at
			FROM agent_mcp_servers ams`,
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("add svc_name to mcp_resources: %w", err)
			}
		}
		return nil
	})
}

func dropSvcNameFromMCPResources(ctx context.Context, db *bun.DB) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		statements := []string{
			`DROP VIEW IF EXISTS agent_mcp_server_all_views`,
			`CREATE VIEW agent_mcp_server_all_views AS
			-- built-in, no need_install (global)
			SELECT
				'builtin:' || mr.id::text AS id,
				mr.name,
				mr.description,
				'' AS user_uuid,
				mr.protocol,
				mr.url,
				mr.headers,
				true AS built_in,
				mr.need_install AS need_install,
				true AS installed,
				mr.created_at,
				mr.updated_at
			FROM mcp_resources mr
			WHERE mr.need_install = FALSE
			UNION ALL
			-- built-in, need_install (installed per user config)
			SELECT
				'builtin:' || mr.id::text AS id,
				mr.name,
				mr.description,
				amsc.user_uuid AS user_uuid,
				mr.protocol,
				mr.url,
				COALESCE(amsc.headers, mr.headers) AS headers,
				true AS built_in,
				mr.need_install AS need_install,
				true AS installed,
				mr.created_at,
				mr.updated_at
			FROM agent_mcp_server_configs amsc
			JOIN mcp_resources mr
				ON mr.id = amsc.resource_id
			WHERE mr.need_install = TRUE
			UNION ALL
			-- user-added (always installed)
			SELECT
				'user:' || ams.id::text AS id,
				ams.name,
				ams.description,
				ams.user_uuid,
				ams.protocol,
				ams.url,
				ams.headers,
				false AS built_in,
				false AS need_install,
				true AS installed,
				ams.created_at,
				ams.updated_at
			FROM agent_mcp_servers ams`,
			`ALTER TABLE mcp_resources DROP COLUMN IF EXISTS svc_name`,
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("drop svc_name from mcp_resources: %w", err)
			}
		}
		return nil
	})
}
