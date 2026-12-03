package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

type securityScanRiskNotice struct {
	bun.BaseModel `bun:"table:security_scan_risk_notices"`
	RepositoryID  int64  `bun:",pk"`
	CommitSHA     string `bun:",pk"`
	RunID         string `bun:",notnull"`
	Published     bool   `bun:",notnull,default:false"`
}

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.NewCreateTable().Model((*securityScanRiskNotice)(nil)).Exec(ctx); err != nil {
				return err
			}
			_, err := tx.NewCreateIndex().Table("security_scan_actions").
				Index("idx_security_scan_actions_finding_id").Column("finding_id", "id").Exec(ctx)
			return err
		})
	}, func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.NewDropIndex().Index("idx_security_scan_actions_finding_id").Exec(ctx); err != nil {
				return err
			}
			_, err := tx.NewDropTable().Model((*securityScanRiskNotice)(nil)).Exec(ctx)
			return err
		})
	})
}
