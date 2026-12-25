package types

// SpaceAdmission exposes only release metadata and the authorized recovery endpoints.
type SpaceAdmission struct {
	Allowed       bool   `json:"allowed"`
	Reason        string `json:"reason"`
	CommitSHA     string `json:"commit_sha"`
	ScanRunID     string `json:"scan_run_id,omitempty"`
	RiskRunID     string `json:"risk_run_id,omitempty"`
	PolicyVersion string `json:"policy_version"`
	RequiredFiles int    `json:"required_files"`
	ScannedFiles  int    `json:"scanned_files"`
	RescanURL     string `json:"rescan_url"`
	StatusURL     string `json:"status_url"`
}

// ServingSpaceRelease identifies the ready revision receiving all traffic.
type ServingSpaceRelease struct {
	DeployID    int64  `json:"deploy_id"`
	TaskID      int64  `json:"task_id"`
	RepoPath    string `json:"repo_path"`
	CommitSHA   string `json:"commit_sha"`
	ImageDigest string `json:"image_digest"`
}
