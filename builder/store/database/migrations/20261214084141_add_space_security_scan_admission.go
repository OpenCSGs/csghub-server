package migrations

import (
	"context"
	"time"

	"github.com/uptrace/bun"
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

func init() {
	Migrations.MustRegister(createSpaceSecurityAdmission, dropSpaceSecurityAdmission)
}

func createSpaceSecurityAdmission(ctx context.Context, db *bun.DB) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		for _, table := range []any{(*SecurityScanRunPolicy)(nil), (*SpaceDeployRelease)(nil), (*SpaceSecurityAdmissionAudit)(nil)} {
			if _, err := tx.NewCreateTable().Model(table).Exec(ctx); err != nil {
				return err
			}
		}
		for _, index := range []*bun.CreateIndexQuery{
			tx.NewCreateIndex().Model((*SecurityScanRunPolicy)(nil)).Index("idx_space_policy_version").Column("repository_id", "commit_sha", "id"),
			tx.NewCreateIndex().Model((*SpaceDeployRelease)(nil)).Index("idx_space_release_deploy").Column("deploy_id", "run_task_id"),
			tx.NewCreateIndex().Model((*SpaceSecurityAdmissionAudit)(nil)).Index("idx_space_admission_repo").Column("repository_id", "created_at"),
		} {
			if _, err := index.Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}

func dropSpaceSecurityAdmission(ctx context.Context, db *bun.DB) error {
	return dropTables(ctx, db, SpaceSecurityAdmissionAudit{}, SpaceDeployRelease{}, SecurityScanRunPolicy{})
}
