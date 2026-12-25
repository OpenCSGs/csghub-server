package types

import (
	"net/url"
	"time"
)

type XnetTokenReq struct {
	Permission string         `json:"permission"`
	Namespace  string         `json:"namespace"`
	Name       string         `json:"name"`
	RepoType   RepositoryType `json:"repoType"`
	Branch     string         `json:"branch"`
	Username   string         `json:"username"`
	RepoID     string         `json:"repoID"`
}

type XnetTokenResp struct {
	AccessToken string `json:"accessToken"`
	CasURL      string `json:"casUrl"`
	ExprireTime int64  `json:"exp"`
}

type XetEnabled struct {
	ID      string `json:"id"`
	Enabled bool   `json:"xetEnabled"`
	HashID  string `json:"_id"`
}

type XnetDownloadURLResp struct {
	URL url.URL `json:"url"`
}

type XetFileExistsReq struct {
	ObjectKey string `json:"objectKey"`
	RepoID    string `json:"repoID"`
}
type XetFileExistsResp struct {
	Exists bool `json:"exists"`
}

type XnetMigrationTaskStatus string

const (
	XnetMigrationTaskStatusPending   XnetMigrationTaskStatus = "pending"
	XnetMigrationTaskStatusRunning   XnetMigrationTaskStatus = "running"
	XnetMigrationTaskStatusCompleted XnetMigrationTaskStatus = "completed"
	XnetMigrationTaskStatusFailed    XnetMigrationTaskStatus = "failed"
	XnetMigrationTaskStatusPaused    XnetMigrationTaskStatus = "paused"
)

// XnetMigrationCompletion binds a readiness result to the observed task.
type XnetMigrationCompletion struct {
	RepositoryID       int64
	ExpectedTaskID     int64
	ExpectedBranch     string
	RequiredOIDs       []string // Deduplicated LFS objects in the checked model commit.
	LastMessage        string
	AllowCompletedTask bool
}

// XnetReadiness describes whether the model repository can be switched to XNet
// at its current default-branch revision.
type XnetReadiness struct {
	Revision            string                  `json:"revision"`
	AllMigrated         bool                    `json:"all_migrated"`
	XnetEnabled         bool                    `json:"xnet_enabled"`
	XnetMigrationStatus XnetMigrationTaskStatus `json:"xnet_migration_status"`
}

type MigrationStatsResp struct {
	TotalOriginalSize      int64   `json:"total_original_size"`
	TotalXnetSize          int64   `json:"total_xnet_size"`
	TotalStatsSource       string  `json:"total_stats_source"`
	StorageEfficiencyRatio float64 `json:"storage_efficiency_ratio"`
	LfsStorageSize         int64   `json:"lfs_storage_size"`
	LfsObjectCount         int64   `json:"lfs_object_count"`
}

type XnetDispatchBatchResult struct {
	Claimed     int  `json:"claimed"`
	Published   int  `json:"published"`
	Failed      int  `json:"failed"`
	Active      int  `json:"active"`
	Retryable   int  `json:"retryable"`
	Exhausted   int  `json:"exhausted"`
	Completed   int  `json:"completed"`
	PollSeconds int  `json:"poll_seconds"`
	Done        bool `json:"done"`
}

// XnetDispatchStateQuery scopes task-state checks to one repository.
type XnetDispatchStateQuery struct {
	RepositoryID  int64
	LeaseDuration time.Duration
	MaxAttempts   int
}

// XnetDispatchState records existence, not counts. Higher-priority work short
// circuits lower-priority checks: active, then retryable, then exhausted.
type XnetDispatchState struct {
	Active    bool
	Retryable bool
	Exhausted bool
}
