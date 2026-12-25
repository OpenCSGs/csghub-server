package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

type SecurityScanRun struct {
	bun.BaseModel `bun:"table:security_scan_runs"`
	SpacePolicy   *SecurityScanRunPolicy `bun:"-" json:"-"`
	ID            string                 `bun:",pk" json:"id"`
	RunKey        string                 `bun:",notnull,unique" json:"-"`
	RepositoryID  int64                  `bun:",notnull" json:"repository_id"`
	AssetType     string                 `bun:",notnull" json:"asset_type"`
	CommitSHA     string                 `bun:",notnull" json:"commit_sha"`
	Branch        string                 `bun:",notnull" json:"branch"`
	Trigger       string                 `bun:",notnull" json:"trigger"`
	Status        string                 `bun:",notnull" json:"status"`
	Risk          string                 `bun:",notnull" json:"risk"`
	Error         string                 `bun:",nullzero" json:"error,omitempty"`
	times
}

type SecurityScanFile struct {
	bun.BaseModel `bun:"table:security_scan_files"`
	ID            int64  `bun:",pk,autoincrement"`
	RunID         string `bun:",notnull"`
	Path          string `bun:",notnull"`
	BlobSHA       string `bun:",notnull"`
	LFSOID        string `bun:",nullzero"`
	Size          int64  `bun:",notnull"`
}

type SecurityScanJob struct {
	bun.BaseModel    `bun:"table:security_scan_jobs"`
	ID               string          `bun:",pk"`
	RunID            string          `bun:",notnull"`
	PluginID         int64           `bun:",notnull"`
	ConfigVersion    int64           `bun:",notnull"`
	PluginName       string          `bun:",notnull"`
	PackageVersion   string          `bun:",notnull"`
	PackageDigest    string          `bun:",notnull"`
	ConfigJSON       json.RawMessage `bun:"type:jsonb,notnull"`
	CapabilitiesJSON json.RawMessage `bun:"type:jsonb,notnull"`
	ProviderJobID    string          `bun:",nullzero"`
	Status           string          `bun:",notnull"`
	Error            string          `bun:",nullzero"`
	LogSummary       string          `bun:",nullzero"`
	FetchExpiresAt   int64           `bun:",notnull"`
	times
}

type SecurityScanFinding struct {
	bun.BaseModel `bun:"table:security_scan_findings"`
	ID            int64  `bun:",pk,autoincrement"`
	JobID         string `bun:",notnull"`
	RuleID        string `bun:",notnull"`
	Category      string `bun:",notnull"`
	Severity      string `bun:",notnull"`
	Path          string `bun:",notnull"`
	Line          int    `bun:",nullzero"`
	Description   string `bun:",notnull"`
	Remediation   string `bun:",nullzero"`
	times
}

type SecurityScanAction struct {
	bun.BaseModel  `bun:"table:security_scan_actions"`
	ID             int64  `bun:",pk,autoincrement"`
	FindingID      int64  `bun:",notnull"`
	Action         string `bun:",notnull"`
	PreviousStatus string `bun:",notnull"`
	NewStatus      string `bun:",notnull"`
	ActorID        int64  `bun:",notnull"`
	Reason         string `bun:",notnull"`
	ExpiresAt      int64  `bun:",nullzero"`
	times
}

type SecurityScanCoverage struct {
	bun.BaseModel `bun:"table:security_scan_coverage"`
	ID            int64  `bun:",pk,autoincrement"`
	JobID         string `bun:",notnull"`
	Path          string `bun:",notnull"`
	Status        string `bun:",notnull"`
	Reason        string `bun:",nullzero"`
	SHA256        string `bun:",nullzero"`
}

type SecurityScanStore struct{ db *DB }

type SecurityScanJobResult struct {
	Status     string
	LogSummary string
	Error      string
	Findings   []SecurityScanFinding
	Coverage   []SecurityScanCoverage
}

func NewSecurityScanStore() *SecurityScanStore { return &SecurityScanStore{db: defaultDB} }

func NewSecurityScanStoreWithDB(db *DB) *SecurityScanStore { return &SecurityScanStore{db: db} }

// CreateSnapshot atomically saves a run, its exact file manifest, and the
// adapter configuration selected for it. Replayed push events return the run
// previously created for the same idempotency key.
func (s *SecurityScanStore) CreateSnapshot(ctx context.Context, run *SecurityScanRun, files []SecurityScanFile, jobs []SecurityScanJob) (*SecurityScanRun, bool, error) {
	created := false
	err := s.db.BunDB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		result, err := tx.NewInsert().Model(run).On("CONFLICT (run_key) DO NOTHING").Exec(ctx)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		created = true
		if run.SpacePolicy != nil {
			if err := saveSpacePolicy(ctx, tx, run, files); err != nil {
				return err
			}
		}
		if len(files) > 0 {
			if _, err := tx.NewInsert().Model(&files).Exec(ctx); err != nil {
				return err
			}
		}
		if len(jobs) > 0 {
			if _, err := tx.NewInsert().Model(&jobs).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, false, fmt.Errorf("create security scan snapshot: %w", err)
	}
	if created {
		return run, true, nil
	}
	previous, err := s.GetByKey(ctx, run.RunKey)
	return previous, false, err
}

func (s *SecurityScanStore) GetByKey(ctx context.Context, key string) (*SecurityScanRun, error) {
	var run SecurityScanRun
	if err := s.db.Core.NewSelect().Model(&run).Where("run_key = ?", key).Scan(ctx); err != nil {
		return nil, err
	}
	return &run, nil
}

func (s *SecurityScanStore) GetRun(ctx context.Context, id string) (*SecurityScanRun, error) {
	var run SecurityScanRun
	if err := s.db.Core.NewSelect().Model(&run).Where("id = ?", id).Scan(ctx); err != nil {
		return nil, err
	}
	return &run, nil
}

func (s *SecurityScanStore) ListFiles(ctx context.Context, runID string) ([]SecurityScanFile, error) {
	var files []SecurityScanFile
	err := s.db.Core.NewSelect().Model(&files).Where("run_id = ?", runID).Order("path ASC").Scan(ctx)
	return files, err
}

func (s *SecurityScanStore) GetFile(ctx context.Context, runID, path string) (*SecurityScanFile, error) {
	var file SecurityScanFile
	if err := s.db.Core.NewSelect().Model(&file).Where("run_id = ? AND path = ?", runID, path).Scan(ctx); err != nil {
		return nil, err
	}
	return &file, nil
}

func (s *SecurityScanStore) ListJobs(ctx context.Context, runID string) ([]SecurityScanJob, error) {
	var jobs []SecurityScanJob
	err := s.db.Core.NewSelect().Model(&jobs).Where("run_id = ?", runID).Order("plugin_id ASC").Scan(ctx)
	return jobs, err
}

func (s *SecurityScanStore) GetJob(ctx context.Context, id string) (*SecurityScanJob, error) {
	var job SecurityScanJob
	if err := s.db.Core.NewSelect().Model(&job).Where("id = ?", id).Scan(ctx); err != nil {
		return nil, err
	}
	return &job, nil
}

func (s *SecurityScanStore) Submitted(ctx context.Context, id, providerJobID string) error {
	result, err := s.db.Operator.Core.NewUpdate().Model((*SecurityScanJob)(nil)).
		Set("provider_job_id = ?", providerJobID).Set("status = ?", "running").Set("updated_at = ?", time.Now()).
		Where("id = ? AND status = ?", id, "pending").Exec(ctx)
	if err != nil {
		return err
	}
	return affectedOne(result)
}

func (s *SecurityScanStore) FinishJob(ctx context.Context, id string, result SecurityScanJobResult) error {
	return s.db.BunDB.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		updated, err := tx.NewUpdate().Model((*SecurityScanJob)(nil)).Set("status = ?", result.Status).
			Set("log_summary = ?", result.LogSummary).Set("error = ?", result.Error).Set("updated_at = ?", time.Now()).
			Where("id = ? AND status IN (?, ?)", id, "pending", "running").Exec(ctx)
		if err != nil {
			return err
		}
		n, err := updated.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		if len(result.Findings) > 0 {
			if _, err := tx.NewInsert().Model(&result.Findings).Exec(ctx); err != nil {
				return err
			}
		}
		if len(result.Coverage) > 0 {
			if _, err := tx.NewInsert().Model(&result.Coverage).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *SecurityScanStore) SetRunResult(ctx context.Context, id, status, risk, message string) error {
	_, err := scanRunUpdate(s.db.Operator.Core, id, status, risk, message).Exec(ctx)
	return err
}

func scanRunUpdate(db bun.IDB, id, status, risk, message string) *bun.UpdateQuery {
	return db.NewUpdate().Model((*SecurityScanRun)(nil)).
		Set("status = ?", status).Set("risk = ?", risk).Set("error = ?", message).
		Set("updated_at = ?", time.Now()).Where("id = ? AND status NOT IN ('completed', 'failed')", id)
}

func (s *SecurityScanStore) CountFindings(ctx context.Context, runID string) (int, error) {
	return s.db.Core.NewSelect().TableExpr("security_scan_findings AS finding").
		Join("JOIN security_scan_jobs AS job ON job.id = finding.job_id").
		Where("job.run_id = ?", runID).Count(ctx)
}

func (s *SecurityScanStore) LatestForCommit(ctx context.Context, repoID int64, commitSHA string) (*SecurityScanRun, error) {
	var run SecurityScanRun
	err := s.db.Core.NewSelect().Model(&run).Where("repository_id = ? AND commit_sha = ?", repoID, commitSHA).
		Order("created_at DESC", "id DESC").Limit(1).Scan(ctx)
	return &run, err
}

func affectedOne(result sql.Result) error {
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("security scan job state changed")
	}
	return nil
}
