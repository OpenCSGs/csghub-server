package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// ErrScanWaiverExpired indicates the proposed waiver has expired at write time.
var ErrScanWaiverExpired = errors.New("scan waiver must expire in the future")

// SecurityScanPage bounds history, finding and audit queries.
type SecurityScanPage struct {
	Limit  int
	Offset int
}

// ScanHistory returns the repository's runs in newest-first order.
func (s *SecurityScanStore) ScanHistory(ctx context.Context, repoID int64, page SecurityScanPage) ([]SecurityScanRun, error) {
	var runs []SecurityScanRun
	err := s.db.Core.NewSelect().Model(&runs).Where("repository_id = ?", repoID).
		Order("created_at DESC", "id DESC").Limit(page.Limit).Offset(page.Offset).Scan(ctx)
	return runs, err
}

// RepoScan returns a run only when it belongs to the requested repository.
func (s *SecurityScanStore) RepoScan(ctx context.Context, repoID int64, runID string) (*SecurityScanRun, error) {
	var run SecurityScanRun
	err := s.db.Core.NewSelect().Model(&run).Where("repository_id = ? AND id = ?", repoID, runID).Scan(ctx)
	return &run, err
}

// SecurityScanFindingState combines the immutable finding and its latest disposition.
type SecurityScanFindingState struct {
	ID        int64
	JobID     string
	Severity  string
	Category  string
	Path      string
	Line      int
	Status    string
	ExpiresAt int64
}

// ScanFindings returns report metadata and the latest disposition of each finding.
func (s *SecurityScanStore) ScanFindings(ctx context.Context, runID string, page SecurityScanPage) ([]SecurityScanFindingState, error) {
	var findings []SecurityScanFindingState
	err := s.db.Core.NewSelect().TableExpr("security_scan_findings AS f").
		ColumnExpr("f.id, f.job_id, f.severity, f.category, f.path, f.line, a.new_status AS status, a.expires_at").
		Join("JOIN security_scan_jobs AS j ON j.id = f.job_id").
		Join("LEFT JOIN security_scan_actions AS a ON a.id = (SELECT MAX(sa.id) FROM security_scan_actions AS sa WHERE sa.finding_id = f.id)").
		Where("j.run_id = ?", runID).OrderExpr("f.id ASC").Limit(page.Limit).Offset(page.Offset).Scan(ctx, &findings)
	return findings, err
}

// ScanJobDiagnostics contains allow-listed metadata for the job log view.
type ScanJobDiagnostics struct {
	ID               string
	Status           string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	ScannedFiles     int
	ReportedFiles    int
	FindingCount     int
	HasAdapterOutput bool
}

// ScanDiagnostics summarizes job activity without reading adapter output into the API.
func (s *SecurityScanStore) ScanDiagnostics(ctx context.Context, runID, jobID string) (ScanJobDiagnostics, error) {
	var job ScanJobDiagnostics
	err := s.db.Core.NewSelect().TableExpr("security_scan_jobs AS j").
		ColumnExpr("j.id, j.status, j.created_at, j.updated_at").
		ColumnExpr("(SELECT COUNT(*) FROM security_scan_coverage AS c WHERE c.job_id = j.id AND c.status = 'scanned') AS scanned_files").
		ColumnExpr("(SELECT COUNT(*) FROM security_scan_coverage AS c WHERE c.job_id = j.id) AS reported_files").
		ColumnExpr("(SELECT COUNT(*) FROM security_scan_findings AS f WHERE f.job_id = j.id) AS finding_count").
		ColumnExpr("(COALESCE(j.log_summary, '') <> '' OR COALESCE(j.error, '') <> '') AS has_adapter_output").
		Where("j.run_id = ? AND j.id = ?", runID, jobID).Scan(ctx, &job)
	return job, err
}

// ScanActions lists the audit trail of a finding belonging to the requested run.
func (s *SecurityScanStore) ScanActions(ctx context.Context, runID string, findingID int64, page SecurityScanPage) ([]SecurityScanAction, error) {
	var id int64
	if err := scanFindingQuery(s.db.Core, runID, findingID).Scan(ctx, &id); err != nil {
		return nil, err
	}
	var actions []SecurityScanAction
	err := s.db.Core.NewSelect().Model(&actions).Where("finding_id = ?", findingID).
		Order("id DESC").Limit(page.Limit).Offset(page.Offset).Scan(ctx)
	return actions, err
}

// RecordScanAction serializes dispositions on the finding row and appends an audit entry.
func (s *SecurityScanStore) RecordScanAction(ctx context.Context, runID string, action *SecurityScanAction) error {
	return s.db.BunDB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var id int64
		if err := scanFindingQuery(tx, runID, action.FindingID).For("UPDATE OF f").Scan(ctx, &id); err != nil {
			return err
		}
		var previous SecurityScanAction
		err := tx.NewSelect().Model(&previous).Where("finding_id = ?", action.FindingID).
			Order("id DESC").Limit(1).Scan(ctx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := time.Now()
		if action.NewStatus == "waived" && action.ExpiresAt <= now.Unix() {
			return ErrScanWaiverExpired
		}
		action.CreatedAt, action.UpdatedAt = now, now
		action.PreviousStatus = EffectiveScanFindingStatus(previous.NewStatus, previous.ExpiresAt, now)
		_, err = tx.NewInsert().Model(action).Returning("*").Exec(ctx)
		return err
	})
}

func scanFindingQuery(db bun.IDB, runID string, findingID int64) *bun.SelectQuery {
	return db.NewSelect().TableExpr("security_scan_findings AS f").ColumnExpr("f.id").
		Join("JOIN security_scan_jobs AS j ON j.id = f.job_id").
		Where("j.run_id = ? AND f.id = ?", runID, findingID)
}

// EffectiveScanFindingStatus treats expired waivers as open while preserving the audit record.
func EffectiveScanFindingStatus(status string, expiresAt int64, now time.Time) string {
	if status == "" || status == "waived" && expiresAt <= now.Unix() {
		return "open"
	}
	return status
}
