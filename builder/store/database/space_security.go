package database

import (
	"context"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"opencsg.com/csghub-server/builder/deploy/common"
)

// SecurityScanRunPolicy records the required manifest independently of plugin output.
// ID orders rescans even when their timestamps coincide or completion is delayed.
type SecurityScanRunPolicy struct {
	bun.BaseModel     `bun:"table:security_scan_run_policies"`
	ID                int64    `bun:",pk,autoincrement"`
	RunID             string   `bun:",notnull,unique"`
	RepositoryID      int64    `bun:",notnull"`
	CommitSHA         string   `bun:",notnull"`
	PolicyVersion     string   `bun:",notnull"`
	RequiredEntryFile string   `bun:",notnull"`
	RequiredFiles     []string `bun:"required_files_json,type:jsonb,notnull"`
	times
}

// SpaceDeployRelease is immutable except for the one-time artifact binding.
// RunTaskID orders releases, including restarts which have no new build task.
type SpaceDeployRelease struct {
	bun.BaseModel     `bun:"table:space_deploy_releases"`
	ID                int64  `bun:",pk,autoincrement"`
	DeployID          int64  `bun:",notnull"`
	BuildTaskID       int64  `bun:",nullzero,unique"`
	RunTaskID         int64  `bun:",notnull,unique"`
	SpaceID           int64  `bun:",notnull"`
	RepositoryID      int64  `bun:",notnull"`
	RepoPath          string `bun:",notnull"`
	CommitSHA         string `bun:",notnull"`
	ScanRunID         string `bun:",notnull"`
	PolicyVersion     string `bun:",notnull"`
	SDK               string `bun:",notnull"`
	Operator          string `bun:",notnull"`
	ExpectedImagePath string `bun:",notnull"`
	ImageDigest       string `bun:",notnull"`
	BuiltImageRef     string `bun:",notnull"`
	Dispatched        bool   `bun:",notnull"`
	times
}

type SpaceSecurityAdmissionAudit struct {
	bun.BaseModel `bun:"table:space_security_admission_audits"`
	ID            int64     `bun:",pk,autoincrement"`
	Stage         string    `bun:",notnull"`
	Decision      string    `bun:",notnull"`
	ReasonCode    string    `bun:",notnull"`
	Operator      string    `bun:",notnull"`
	SpaceID       int64     `bun:",notnull"`
	RepositoryID  int64     `bun:",notnull"`
	CommitSHA     string    `bun:",notnull"`
	ScanRunID     string    `bun:",notnull"`
	RiskRunID     string    `bun:",notnull"`
	PolicyVersion string    `bun:",notnull"`
	ImageDigest   string    `bun:",notnull"`
	DeployID      int64     `bun:",notnull"`
	TaskID        int64     `bun:",notnull"`
	CreatedAt     time.Time `bun:",nullzero,notnull,default:current_timestamp"`
}

func saveSpacePolicy(ctx context.Context, tx bun.Tx, run *SecurityScanRun, files []SecurityScanFile) error {
	policy := *run.SpacePolicy
	policy.RunID, policy.RepositoryID, policy.CommitSHA = run.ID, run.RepositoryID, run.CommitSHA
	policy.RequiredFiles = make([]string, 0, len(files))
	for _, file := range files {
		policy.RequiredFiles = append(policy.RequiredFiles, file.Path)
	}
	_, err := tx.NewInsert().Model(&policy).Exec(ctx)
	return err
}

func (s *SecurityScanStore) LatestSpacePolicy(ctx context.Context, repoID int64, sha string) (*SecurityScanRunPolicy, error) {
	var policy SecurityScanRunPolicy
	err := s.db.Core.NewSelect().Model(&policy).Where("repository_id = ? AND commit_sha = ?", repoID, sha).Order("id DESC").Limit(1).Scan(ctx)
	return &policy, err
}

func (s *SecurityScanStore) JobCoverage(ctx context.Context, jobID string) ([]SecurityScanCoverage, error) {
	var items []SecurityScanCoverage
	err := s.db.Core.NewSelect().Model(&items).Where("job_id = ?", jobID).Scan(ctx)
	return items, err
}

// A clean rescan is not a disposition. Include late findings from every run
// for the same repository and exact commit, even across policy upgrades.
func (s *SecurityScanStore) OpenSpaceRisk(ctx context.Context, repoID int64, sha string, now time.Time) (string, error) {
	var ids []string
	err := s.db.Core.NewSelect().TableExpr("security_scan_runs AS r").ColumnExpr("r.id").
		Join("JOIN security_scan_jobs AS j ON j.run_id = r.id").
		Join("JOIN security_scan_findings AS f ON f.job_id = j.id").
		Join("LEFT JOIN security_scan_actions AS a ON a.id = (SELECT MAX(sa.id) FROM security_scan_actions AS sa WHERE sa.finding_id = f.id)").
		Where("r.repository_id = ? AND r.commit_sha = ? AND r.asset_type = 'space'", repoID, sha).
		Where("LOWER(f.severity) IN ('critical', 'high')").
		Where("COALESCE(a.new_status, 'open') <> 'resolved'").
		Where("(COALESCE(a.new_status, 'open') <> 'waived' OR COALESCE(a.expires_at, 0) <= ?)", now.Unix()).
		OrderExpr("f.id DESC").Limit(1).Scan(ctx, &ids)
	if err != nil || len(ids) == 0 {
		return "", err
	}
	return ids[0], nil
}

func (s *SecurityScanStore) RecordSpaceDecision(ctx context.Context, audit *SpaceSecurityAdmissionAudit) error {
	_, err := s.db.Core.NewInsert().Model(audit).Exec(ctx)
	return err
}

func (s *SecurityScanStore) CreateSpaceRelease(ctx context.Context, release *SpaceDeployRelease) error {
	_, err := s.db.Core.NewInsert().Model(release).Exec(ctx)
	return err
}

func (s *SecurityScanStore) LatestSpaceRelease(ctx context.Context, deployID int64) (*SpaceDeployRelease, error) {
	var release SpaceDeployRelease
	err := s.db.Core.NewSelect().Model(&release).Where("deploy_id = ?", deployID).Order("run_task_id DESC").Limit(1).Scan(ctx)
	return &release, err
}

func (s *SecurityScanStore) BindSpaceImage(ctx context.Context, release *SpaceDeployRelease) error {
	result, err := s.db.Core.NewUpdate().Model(release).Column("image_digest", "built_image_ref", "updated_at").
		WherePK().Where("(image_digest = '' OR (image_digest = ? AND built_image_ref = ?))", release.ImageDigest, release.BuiltImageRef).Exec(ctx)
	if err != nil {
		return err
	}
	return affectedOne(result)
}

func (s *SecurityScanStore) SpacePolicyForRun(ctx context.Context, runID string) (*SecurityScanRunPolicy, error) {
	var policy SecurityScanRunPolicy
	err := s.db.Core.NewSelect().Model(&policy).Where("run_id = ?", runID).Scan(ctx)
	return &policy, err
}

// SecurityScanStoreForDispatch shares the transaction holding the task and
// deployment locks. Never start a second connection while holding those locks.
func SecurityScanStoreForDispatch(store DeployTaskStore) *SecurityScanStore {
	s, ok := store.(*deployTaskStoreImpl)
	if !ok || s.db == nil {
		return nil
	}
	return NewSecurityScanStoreWithDB(s.db)
}

// MarkSpaceDispatched runs in the same transaction as the task transition.
// A queued or rejected release must never authorize waking an older service.
func (s *SecurityScanStore) MarkSpaceDispatched(ctx context.Context, taskID int64) error {
	result, err := s.db.Core.NewUpdate().Model((*SpaceDeployRelease)(nil)).
		Set("dispatched = TRUE").Set("updated_at = CURRENT_TIMESTAMP").Where("run_task_id = ?", taskID).Exec(ctx)
	if err != nil {
		return err
	}
	return affectedOne(result)
}

// ApplySpaceBuild serializes callbacks with dispatch and task creation. Read the
// current task again under the deployment lock. Running is optional, so a
// terminal callback can follow queue admission directly.
func (s *SecurityScanStore) ApplySpaceBuild(ctx context.Context, observed *DeployTask, apply func(*SecurityScanStore, *DeployTask) error) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var d Deploy
		q := tx.NewSelect().Model(&d).Where("id = ?", observed.DeployID)
		if tx.Dialect().Name() == dialect.PG {
			q.For("UPDATE")
		}
		if err := q.Scan(ctx); err != nil {
			return err
		}
		if d.SpaceID <= 0 || (d.Status != common.BuildInQueue && d.Status != common.Building) {
			return nil
		}
		scoped := NewSecurityScanStoreWithDB(&DB{Operator: Operator{Core: tx}})
		current, err := scoped.LatestSpaceRelease(ctx, d.ID)
		if err != nil {
			return err
		}
		if current.BuildTaskID != observed.ID {
			return nil
		}
		var task DeployTask
		q = tx.NewSelect().Model(&task).Where("id = ? AND deploy_id = ? AND task_type = ?", current.BuildTaskID, d.ID, common.TaskTypeBuild)
		if tx.Dialect().Name() == dialect.PG {
			q.For("UPDATE")
		}
		if err := q.Scan(ctx); err != nil {
			return err
		}
		if task.ID != observed.ID || (task.Status != common.TaskStatusBuildInQueue && task.Status != common.TaskStatusBuildInProgress) {
			return nil
		}
		task.Deploy = &d
		previous := task.Status
		if err := apply(scoped, &task); err != nil {
			return err
		}
		if task.Status == previous {
			return nil
		}
		d.StatusUpdateAt = time.Now()
		if _, err := tx.NewUpdate().Model(&d).Column("status", "status_update_at", "image_id", "updated_at").WherePK().Exec(ctx); err != nil {
			return err
		}
		_, err = tx.NewUpdate().Model(&task).Column("status", "message", "updated_at").WherePK().Exec(ctx)
		return err
	})
}
