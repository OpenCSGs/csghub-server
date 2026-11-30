package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// init registers the shared account state and restriction history schema.
func init() {
	Migrations.MustRegister(addUserAccountStatus, dropUserAccountStatus)
}

// addUserAccountStatus preserves existing accounts as active and links current restrictions.
// UUID audit metadata remains independent of user-row deletion so historical identities are retained.
func addUserAccountStatus(ctx context.Context, db *bun.DB) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		statements := []string{
			`CREATE TABLE user_status (
				id BIGSERIAL PRIMARY KEY,
				user_uuid VARCHAR NOT NULL,
				type VARCHAR NOT NULL CHECK (type IN ('ban')),
				status BOOLEAN NOT NULL,
				reason VARCHAR NOT NULL,
				operator_uuid VARCHAR NOT NULL,
				created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
				revoked_at TIMESTAMPTZ,
				revoke_reason VARCHAR,
				revoked_by_uuid VARCHAR
			)`,
			`ALTER TABLE users
				ADD COLUMN account_status VARCHAR NOT NULL DEFAULT 'active'
					CHECK (account_status IN ('active', 'banned')),
				ADD COLUMN status_id BIGINT REFERENCES user_status(id),
				ADD CONSTRAINT users_account_status_record_check CHECK (
					(account_status = 'active' AND status_id IS NULL) OR
					(account_status = 'banned' AND status_id IS NOT NULL)
				)`,
			`CREATE INDEX idx_user_status_user_created_at ON user_status (user_uuid, created_at DESC)`,
			`CREATE UNIQUE INDEX uq_user_status_effective_type ON user_status (user_uuid, type) WHERE status IS TRUE`,
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("add account status schema: %w", err)
			}
		}
		return nil
	})
}

// dropUserAccountStatus removes dependent user columns before dropping restriction history.
func dropUserAccountStatus(ctx context.Context, db *bun.DB) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE users DROP COLUMN status_id, DROP COLUMN account_status`); err != nil {
			return fmt.Errorf("drop account status columns: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE user_status`); err != nil {
			return fmt.Errorf("drop user status history: %w", err)
		}
		return nil
	})
}
