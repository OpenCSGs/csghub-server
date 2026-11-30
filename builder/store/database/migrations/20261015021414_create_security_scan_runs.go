package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

type SecurityScanRun struct {
	bun.BaseModel `bun:"table:security_scan_runs"`
	ID            string `bun:",pk"`
	RunKey        string `bun:",notnull,unique"`
	RepositoryID  int64  `bun:",notnull"`
	AssetType     string `bun:",notnull"`
	CommitSHA     string `bun:",notnull"`
	Branch        string `bun:",notnull"`
	Trigger       string `bun:",notnull"`
	Status        string `bun:",notnull"`
	Risk          string `bun:",notnull"`
	Error         string `bun:",nullzero"`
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
	ID               string `bun:",pk"`
	RunID            string `bun:",notnull"`
	PluginID         int64  `bun:",notnull"`
	ConfigVersion    int64  `bun:",notnull"`
	PluginName       string `bun:",notnull"`
	PackageVersion   string `bun:",notnull"`
	PackageDigest    string `bun:",notnull"`
	ConfigJSON       string `bun:"type:jsonb,notnull"`
	CapabilitiesJSON string `bun:"type:jsonb,notnull"`
	ProviderJobID    string `bun:",nullzero"`
	Status           string `bun:",notnull"`
	Error            string `bun:",nullzero"`
	LogSummary       string `bun:",nullzero"`
	FetchExpiresAt   int64  `bun:",notnull"`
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

type SecurityScanCoverage struct {
	bun.BaseModel `bun:"table:security_scan_coverage"`
	ID            int64  `bun:",pk,autoincrement"`
	JobID         string `bun:",notnull"`
	Path          string `bun:",notnull"`
	Status        string `bun:",notnull"`
	Reason        string `bun:",nullzero"`
	SHA256        string `bun:",nullzero"`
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

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		if err := createTables(ctx, db, SecurityScanRun{}, SecurityScanFile{}, SecurityScanJob{}, SecurityScanFinding{}, SecurityScanCoverage{}, SecurityScanAction{}); err != nil {
			return err
		}
		_, err := db.NewCreateIndex().Model((*SecurityScanRun)(nil)).Index("idx_security_scan_runs_repo_version").Column("repository_id", "commit_sha").Exec(ctx)
		if err != nil {
			return err
		}
		_, err = db.NewCreateIndex().Model((*SecurityScanFile)(nil)).Index("idx_security_scan_files_run_path").Column("run_id", "path").Unique().Exec(ctx)
		if err != nil {
			return err
		}
		_, err = db.NewCreateIndex().Model((*SecurityScanJob)(nil)).Index("idx_security_scan_jobs_run_plugin").Column("run_id", "plugin_id").Unique().Exec(ctx)
		if err != nil {
			return err
		}
		_, err = db.NewCreateIndex().Model((*SecurityScanFinding)(nil)).Index("idx_security_scan_findings_job").Column("job_id").Exec(ctx)
		if err != nil {
			return err
		}
		_, err = db.NewCreateIndex().Model((*SecurityScanCoverage)(nil)).Index("idx_security_scan_coverage_job_path").Column("job_id", "path").Unique().Exec(ctx)
		return err
	}, func(ctx context.Context, db *bun.DB) error {
		return dropTables(ctx, db, SecurityScanAction{}, SecurityScanCoverage{}, SecurityScanFinding{}, SecurityScanJob{}, SecurityScanFile{}, SecurityScanRun{})
	})
}
