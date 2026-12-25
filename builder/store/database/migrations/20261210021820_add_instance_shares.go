package migrations

import (
	"context"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// InstanceShare represents a private instance share grant row used by the migration.
type InstanceShare struct {
	ID              int64      `bun:",pk,autoincrement"`
	InstanceType    string     `bun:"type:varchar(32),notnull"`
	InstanceID      int64      `bun:",notnull"`
	OwnerUserID     int64      `bun:",notnull"`
	GranteeUserID   int64      `bun:",notnull"`
	GranteeUserUUID string     `bun:"type:varchar(64),notnull"`
	Permission      string     `bun:"type:varchar(32),notnull"`
	Status          string     `bun:"type:varchar(32),notnull"`
	ExpiresAt       *time.Time `bun:"type:timestamptz,nullzero"`
	RevokedAt       *time.Time `bun:"type:timestamptz,nullzero"`
	RevokedReason   string     `bun:"type:varchar(64),notnull,default:''"`
	CreatedBy       int64      `bun:",notnull"`
	times
}

// InstanceShareHistory represents an immutable audit trail entry for instance sharing.
type InstanceShareHistory struct {
	ID               int64      `bun:",pk,autoincrement"`
	ShareID          int64      `bun:",notnull"`
	InstanceType     string     `bun:"type:varchar(32),notnull"`
	InstanceID       int64      `bun:",notnull"`
	GranteeUserID    int64      `bun:",notnull"`
	GranteeUsername  string     `bun:"type:varchar(128),notnull"`
	EventType        string     `bun:"type:varchar(32),notnull"`
	OperatorType     string     `bun:"type:varchar(16),notnull"`
	OperatorUserID   *int64     `bun:",nullzero"`
	OperatorName     string     `bun:"type:varchar(128),notnull,default:''"`
	PrevExpiresAt    *time.Time `bun:"type:timestamptz,nullzero"`
	PrevNeverExpires bool       `bun:",notnull,default:false"`
	NextExpiresAt    *time.Time `bun:"type:timestamptz,nullzero"`
	NextNeverExpires bool       `bun:",notnull,default:false"`
	ResultNote       string     `bun:"type:varchar(128),notnull,default:''"`
	CreatedAt        time.Time  `bun:"type:timestamptz,notnull,default:current_timestamp"`
}

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.NewCreateTable().Model(&InstanceShare{}).IfNotExists().Exec(ctx); err != nil {
				return fmt.Errorf("create instance_shares table: %w", err)
			}

			if _, err := tx.NewCreateTable().Model(&InstanceShareHistory{}).IfNotExists().Exec(ctx); err != nil {
				return fmt.Errorf("create instance_share_histories table: %w", err)
			}

			if _, err := tx.ExecContext(ctx, `
				DO $$
				BEGIN
					IF NOT EXISTS (
						SELECT 1 FROM pg_constraint
						WHERE conname = 'instance_shares_instance_type_check'
						  AND conrelid = 'instance_shares'::regclass
					) THEN
						ALTER TABLE instance_shares
						ADD CONSTRAINT instance_shares_instance_type_check
						CHECK (instance_type IN ('space', 'endpoint', 'finetune', 'notebook'));
					END IF;

					IF NOT EXISTS (
						SELECT 1 FROM pg_constraint
						WHERE conname = 'instance_shares_status_check'
						  AND conrelid = 'instance_shares'::regclass
					) THEN
						ALTER TABLE instance_shares
						ADD CONSTRAINT instance_shares_status_check
						CHECK (status IN ('active', 'revoked', 'expired', 'auto_revoked'));
					END IF;

					IF NOT EXISTS (
						SELECT 1 FROM pg_constraint
						WHERE conname = 'instance_share_histories_event_type_check'
						  AND conrelid = 'instance_share_histories'::regclass
					) THEN
						ALTER TABLE instance_share_histories
						ADD CONSTRAINT instance_share_histories_event_type_check
						CHECK (event_type IN ('grant', 'update_expiry', 'expire', 'revoke', 'auto_revoke'));
					END IF;

					IF NOT EXISTS (
						SELECT 1 FROM pg_constraint
						WHERE conname = 'instance_share_histories_operator_type_check'
						  AND conrelid = 'instance_share_histories'::regclass
					) THEN
						ALTER TABLE instance_share_histories
						ADD CONSTRAINT instance_share_histories_operator_type_check
						CHECK (operator_type IN ('user', 'system'));
					END IF;
				END $$
			`); err != nil {
				return fmt.Errorf("add instance share check constraints: %w", err)
			}

			indexStatements := []string{
				`CREATE UNIQUE INDEX IF NOT EXISTS instance_shares_active_unique_idx
				 ON instance_shares (instance_type, instance_id, grantee_user_id)
				 WHERE status = 'active'`,
				`CREATE INDEX IF NOT EXISTS instance_shares_instance_status_idx
				 ON instance_shares (instance_type, instance_id, status, id DESC)`,
				`CREATE INDEX IF NOT EXISTS instance_shares_grantee_status_idx
				 ON instance_shares (grantee_user_id, status)`,
				`CREATE INDEX IF NOT EXISTS instance_shares_lookup_idx
				 ON instance_shares (instance_type, instance_id, grantee_user_id, id DESC)`,
				`CREATE INDEX IF NOT EXISTS instance_share_histories_instance_idx
				 ON instance_share_histories (instance_type, instance_id, created_at DESC, id DESC)`,
			}
			for _, stmt := range indexStatements {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return fmt.Errorf("create instance share index: %w", err)
				}
			}

			return nil
		})
	}, func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.NewDropTable().Model(&InstanceShareHistory{}).IfExists().Cascade().Exec(ctx); err != nil {
				return fmt.Errorf("drop instance_share_histories table: %w", err)
			}
			if _, err := tx.NewDropTable().Model(&InstanceShare{}).IfExists().Cascade().Exec(ctx); err != nil {
				return fmt.Errorf("drop instance_shares table: %w", err)
			}
			return nil
		})
	})
}
