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
		return reserveScanRisk(ctx, tx, runID, "completed", "")
	})
}

// FailSpaceScan preserves an incomplete report's failure while reserving an
// alert for validated blocking findings from this exact run, never a prior scan.
func (s *SecurityScanStore) FailSpaceScan(ctx context.Context, runID, reason string) error {
	return s.db.BunDB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		blocking, err := tx.NewSelect().TableExpr("security_scan_findings AS f").
			Join("JOIN security_scan_jobs AS j ON j.id = f.job_id").
			Join("JOIN security_scan_runs AS r ON r.id = j.run_id").
			Where("r.id = ? AND r.asset_type = ?", runID, types.SpaceRepo).
			Where("f.severity IN ('critical', 'high')").Exists(ctx)
		if err != nil {
			return err
		}
		if blocking {
			return reserveScanRisk(ctx, tx, runID, "failed", reason)
		}
		_, err = scanRunUpdate(tx, runID, "failed", "unknown", reason).Exec(ctx)
		return err
	})
}

func reserveScanRisk(ctx context.Context, tx bun.Tx, runID, status, message string) error {
	var run SecurityScanRun
	err := scanRunUpdate(tx, runID, status, "risk", message).Returning("repository_id, commit_sha").Scan(ctx, &run)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	notice := securityScanRiskNotice{RepositoryID: run.RepositoryID, CommitSHA: run.CommitSHA, RunID: runID}
	_, err = tx.NewInsert().Model(&notice).On("CONFLICT (repository_id, commit_sha) DO NOTHING").Exec(ctx)
	return err
}

// PublishScanRisk claims the notice under a write lock. A publish error rolls
// the claim back so retries can enqueue the original report.
func (s *SecurityScanStore) PublishScanRisk(ctx context.Context, runID string, publish func(context.Context, string) error) error {
	return s.db.BunDB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var notice securityScanRiskNotice
		err := tx.NewUpdate().Model(&notice).Set("published = TRUE").
			Where("(repository_id, commit_sha) = (SELECT repository_id, commit_sha FROM security_scan_runs WHERE id = ? AND risk = 'risk' AND (status = 'completed' OR (asset_type = 'space' AND status = 'failed')))", runID).
			Where("NOT published").Returning("run_id").Scan(ctx, &notice)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return publish(ctx, notice.RunID)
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
