package database

import (
	"context"
	"database/sql"
	"errors"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/types"
)

type securityScanRiskNotice struct {
	bun.BaseModel `bun:"table:security_scan_risk_notices"`
	RepositoryID  int64  `bun:",pk"`
	CommitSHA     string `bun:",pk"`
	RunID         string `bun:",notnull"`
	Published     bool   `bun:",notnull,default:false"`
}

// CompleteRiskyScan atomically completes the scan and reserves the first alert for the asset version.
func (s *SecurityScanStore) CompleteRiskyScan(ctx context.Context, runID string) error {
	return s.db.BunDB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var run SecurityScanRun
		err := scanRunUpdate(tx, runID, "completed", "risk", "").Returning("repository_id, commit_sha").Scan(ctx, &run)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		notice := securityScanRiskNotice{RepositoryID: run.RepositoryID, CommitSHA: run.CommitSHA, RunID: runID}
		_, err = tx.NewInsert().Model(&notice).On("CONFLICT (repository_id, commit_sha) DO NOTHING").Exec(ctx)
		return err
	})
}

// PublishScanRisk serializes publication for the asset version and persists a successful enqueue.
func (s *SecurityScanStore) PublishScanRisk(ctx context.Context, runID string, publish func(context.Context, string) error) error {
	return s.db.BunDB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var notice securityScanRiskNotice
		err := tx.NewSelect().Model(&notice).
			Where("(repository_id, commit_sha) = (SELECT repository_id, commit_sha FROM security_scan_runs WHERE id = ? AND status = 'completed' AND risk = 'risk')", runID).
			Where("NOT published").For("UPDATE").Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := publish(ctx, notice.RunID); err != nil {
			return err
		}
		_, err = tx.NewUpdate().Model(&notice).Set("published = TRUE").WherePK().Exec(ctx)
		return err
	})
}

// ScanAdminEmails lists distinct, active administrator addresses with the asset's permission.
func (s *SecurityScanStore) ScanAdminEmails(ctx context.Context, permission types.AdminPermission) ([]string, error) {
	candidates, err := adminPermissionCandidates(permission)
	if err != nil {
		return nil, err
	}
	var emails []string
	err = activeAdminAssignmentsQuery(s.db.Operator.Core, candidates).
		ColumnExpr("DISTINCT TRIM(u.email) AS email").Where("TRIM(u.email) <> ''").
		Where("u.account_status = ?", types.AccountStatusActive).
		OrderExpr("email ASC").Scan(ctx, &emails)
	return emails, err
}
