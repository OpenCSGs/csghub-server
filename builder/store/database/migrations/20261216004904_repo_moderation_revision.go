package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

func init() {
	Migrations.MustRegister(addModerationRevision, dropModerationRevision)
}

func addModerationRevision(ctx context.Context, db *bun.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE repository_sensitive_check_states (
 repository_id BIGINT PRIMARY KEY REFERENCES repositories(id) ON DELETE CASCADE,
 branch TEXT NOT NULL DEFAULT '',
 last_checked_sha VARCHAR(64) NOT NULL DEFAULT '',
 generation BIGINT NOT NULL DEFAULT 0
)`)
	return err
}

func dropModerationRevision(ctx context.Context, db *bun.DB) error {
	_, err := db.ExecContext(ctx, "DROP TABLE repository_sensitive_check_states")
	return err
}
