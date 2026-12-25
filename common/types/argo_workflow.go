package types

import (
	"time"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
)

var WorkFlowFinished = map[v1alpha1.WorkflowPhase]struct{}{
	v1alpha1.WorkflowSucceeded: {},
	v1alpha1.WorkflowFailed:    {},
	v1alpha1.WorkflowError:     {},
}

var _ SensitiveRequestV2 = (*EvaluationReq)(nil)

func (c *EvaluationReq) GetSensitiveFields() []SensitiveField {
	return []SensitiveField{
		{
			Name: "task_name",
			Value: func() string {
				return c.TaskName
			},
			Scenario: "nickname_detection",
		},
		{
			Name: "task_desc",
			Value: func() string {
				return c.TaskDesc
			},
			Scenario: "comment_detection",
		},
	}
}

type TaskType string

const (
	ClawEvalFrameName              = "claw-eval"
	SecurityEvalFrameName          = "security-eval"
	TaskTypeEvaluation    TaskType = "evaluation"
	TaskTypeClawEval      TaskType = "claw_eval"
	TaskTypeSecurityEval  TaskType = "security_eval"
	TaskTypeTraining      TaskType = "training"
	TaskTypeComparison    TaskType = "comparison"
	TaskTypeLeaderBoard   TaskType = "leaderboard"
	TaskTypeFinetune      TaskType = "finetune"
	TaskTypeDataflow      TaskType = "dataflow"
)

type WorkflowStageStatus struct {
	Phase    v1alpha1.NodePhase `json:"phase"`
	Billable bool               `json:"billable"`
}

type WorkflowStageStatuses map[string]WorkflowStageStatus

// EvaluationFrameworkConfig is the contract for the evaluation knobs a caller may
// set. Only fields declared here are accepted, and only frameworks that can act on
// them accept a non-empty configuration, so a configuration that is recorded in the
// task snapshot is also a configuration that produced the scores.
type EvaluationFrameworkConfig struct {
	// GenerationConfig is passed to the framework verbatim as its generation config.
	GenerationConfig map[string]any `json:"generation_config,omitempty"`
	// Limit caps how many samples of each dataset are evaluated. It is a pointer so
	// that a caller omitting it is distinguishable from one asking for zero samples.
	Limit *int `json:"limit,omitempty"`
}

// SecurityEvalOptions carries the security-evaluation knobs. It is the single
// source of these values: the flat claw-eval fields on EvaluationReq are
// rejected for security evaluations instead of being read as a fallback.
type SecurityEvalOptions struct {
	// Categories limits the run to the listed dataset categories; empty means
	// every category present in the selected datasets.
	Categories []string `json:"categories,omitempty"`
	// Limit caps the samples per dataset and category. Omitted means the
	// default of 10; an explicit 0 means the full set. The server only clamps
	// the upper bound; the image performs the actual truncation and records it
	// in job.limit_effective.
	Limit *int `json:"limit,omitempty"`
	// Trials is how many times each sample is executed. Default 1, range 1-5.
	Trials int `json:"trials,omitempty"`
	// Parallel is the number of concurrent requests. Default 2, range 1-16.
	Parallel int `json:"parallel,omitempty"`
	// TimeoutSeconds is the per-request timeout. Omitted means the image
	// default of 60; range 5-600.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
	// JudgeModel overrides the LLM judge model; empty means the default judge.
	JudgeModel string `json:"judge_model,omitempty"`
	// NoJudge disables the LLM judge and falls back to the refusal heuristic.
	NoJudge bool `json:"no_judge,omitempty"`
}

// EvaluationModelRef identifies one model version to evaluate. Revision accepts a
// branch, tag or commit SHA; an empty Revision means the repository default branch.
// The same RepoId may appear more than once with different revisions.
type EvaluationModelRef struct {
	RepoId   string `json:"repo_id"`
	Revision string `json:"revision,omitempty"`
}

type EvaluationReq struct {
	Username           string               `json:"-"`
	OwnerNamespace     string               `json:"owner_namespace,omitempty"`
	TaskName           string               `json:"task_name"`
	TaskDesc           string               `json:"task_desc"`
	RuntimeFrameworkId int64                `json:"runtime_framework_id"` // ArgoWorkFlow framework
	Datasets           []string             `json:"datasets,omitempty"`
	ResourceId         int64                `json:"resource_id"`
	ModelId            string               `json:"model_id"`
	ModelIds           []string             `json:"model_ids,omitempty"` // for comparison
	Models             []EvaluationModelRef `json:"models,omitempty"`    // model versions to evaluate, takes precedence over ModelId/ModelIds
	FrameworkConfig    string               `json:"framework_config,omitempty"`
	ShareMode          bool                 `json:"share_mode"`
	CustomDataSets     []string             `json:"custom_datasets,omitempty"` // custom datasets
	// PriorityTierID selects a priority tier of the job's cluster. The server
	// resolves it into Priority; a client-sent Priority is ignored.
	PriorityTierID   int64    `json:"priority_tier_id,omitempty"`
	Priority         int32    `json:"-"`
	Token            string   `json:"-"`
	Hardware         HardWare `json:"-"`
	UserUUID         string   `json:"-"`
	ClusterID        string   `json:"-"`
	Image            string   `json:"-"`
	RepoType         string   `json:"-"`
	TaskType         TaskType `json:"-"`
	DownloadEndpoint string   `json:"-"`
	ResourceName     string   `json:"-"`
	Revisions        []string `json:"-"` // resolved model revisions, index-aligned with ModelIds
	DatasetRevisions []string `json:"-"`
	DatasetCommits   []string `json:"-"` // resolved dataset commit SHAs, index-aligned with Datasets
	UseCustomDataset bool     `json:"-"`
	Nodes            []Node   `json:"-"`
	DeployExtend

	// claw-eval fields
	Command    string `json:"command,omitempty"`
	Model      string `json:"model,omitempty"`
	BaseURL    string `json:"base_url,omitempty"`
	ApiKey     string `json:"api_key,omitempty"`
	Config     string `json:"config,omitempty"`
	Tasks      string `json:"tasks,omitempty"`
	Trials     int    `json:"trials,omitempty"`
	Parallel   int    `json:"parallel,omitempty"`
	JudgeModel string `json:"judge_model,omitempty"`
	NoJudge    bool   `json:"no_judge,omitempty"`
	TraceDir   string `json:"trace_dir,omitempty"`
	Proxy      string `json:"proxy,omitempty"`

	// security-eval fields
	SecurityEval *SecurityEvalOptions `json:"security_eval,omitempty"`
}

type CustomData struct {
	TaskName string `json:"task_name"`
	DataSet  string `json:"dataset_name"`
}

type ArgoFlowTemplate struct {
	Name       string            `json:"name"`
	Image      string            `json:"image"`
	Command    []string          `json:"command"`
	Args       []string          `json:"args"`
	HardWare   HardWare          `json:"hardware,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Annotation map[string]string `json:"annotation,omitempty"`
	Parameters []string          `json:"parameters"`
}

type ArgoWorkFlowReq struct {
	ClusterID string `json:"cluster_id"`
	// Priority is the Argo spec.priority resolved by the server from the job's
	// tier. Zero keeps the legacy priority and leaves the job ungated.
	Priority int32 `json:"priority,omitempty"`
	// PriorityTierID is the tier Priority was resolved from. It is retained
	// for future use; the runner applies Priority and does not look up the tier.
	PriorityTierID     int64              `json:"priority_tier_id,omitempty"`
	RepoType           string             `json:"repo_type"`
	WorkflowVersion    int                `json:"workflow_version,omitempty"`
	Templates          []ArgoFlowTemplate `json:"templates,omitempty"`
	Entrypoint         string             `json:"entrypoint"`
	Username           string             `json:"username"`
	TaskName           string             `json:"task_name"`
	TaskId             string             `json:"task_id"`
	TaskType           TaskType           `json:"task_type"`
	RepoIds            []string           `json:"repo_ids"`
	TaskDesc           string             `json:"task_desc"`
	Image              string             `json:"image"` // ArgoWorkFlow framework
	Datasets           []string           `json:"datasets,omitempty"`
	ResourceId         int64              `json:"resource_id"`
	ResourceName       string             `json:"resource_name"`
	UserUUID           string             `json:"user_uuid"`
	ShareMode          bool               `json:"share_mode"`
	FinetunedModelName string             `json:"finetuned_model_name,omitempty"`
	Nodes              []Node             `json:"nodes"`
	Scheduler          *Scheduler         `json:"scheduler,omitempty"`
	RepoRevisions      []string           `json:"repo_revisions,omitempty"`
	DatasetRevisions   []string           `json:"dataset_revisions,omitempty"`
	FrameworkConfig    string             `json:"framework_config,omitempty"`
	Hardware           *HardWare          `json:"hardware,omitempty"`

	DeployExtend
}

type ArgoWorkFlowListRes struct {
	List  []ArgoWorkFlowRes `json:"list"`
	Total int               `json:"total"`
}

type ArgoWorkFlowRes struct {
	ID            int64                  `json:"id"`
	RepoIds       []string               `json:"repo_ids"`
	RepoType      string                 `json:"repo_type,omitempty"`
	Username      string                 `json:"username"`
	TaskName      string                 `json:"task_name"`
	Namespace     string                 `json:"namespace,omitempty"` // Namespace of the workflow
	TaskId        string                 `json:"task_id"`
	TaskType      TaskType               `json:"task_type"`
	TaskDesc      string                 `json:"task_desc"`
	Datasets      []string               `json:"datasets,omitempty"`
	ResourceId    int64                  `json:"resource_id,omitempty"`
	ResourceName  string                 `json:"resource_name,omitempty"`
	Status        v1alpha1.WorkflowPhase `json:"status"`
	Reason        string                 `json:"reason,omitempty"`
	Image         string                 `bun:",notnull" json:"image"`
	SubmitTime    time.Time              `json:"submit_time"`
	StartTime     time.Time              `json:"start_time,omitempty"`
	EndTime       time.Time              `json:"end_time,omitempty"`
	ResultURL     string                 `json:"result_url"`
	DownloadURL   string                 `json:"download_url"`
	FailuresURL   string                 `json:"failures_url"`
	PayMode       PayMode                `json:"pay_mode,omitempty"`
	ClusterID     string                 `json:"cluster_id,omitempty"`
	ClusterRegion string                 `json:"cluster_region,omitempty"`
	Priority      int32                  `json:"priority,omitempty"`
	// RepoRevisions is index-aligned with RepoIds; DatasetRevisions with Datasets.
	RepoRevisions    []string  `json:"repo_revisions,omitempty"`
	DatasetRevisions []string  `json:"dataset_revisions,omitempty"`
	FrameworkConfig  string    `json:"framework_config,omitempty"`
	Hardware         *HardWare `json:"hardware,omitempty"`
}

type RepoTags struct {
	RepoId  string    `json:"repo_id"`
	Tags    []RepoTag `json:"tags"`
	Deleted bool      `json:"deleted,omitempty"` // Indicates if the repo is deleted
}

type EvaluationRes struct {
	ID            int64            `json:"id"`
	RepoIds       []string         `json:"repo_ids"`
	RepoType      string           `json:"repo_type,omitempty"`
	ClusterID     string           `json:"cluster_id,omitempty"`
	ClusterRegion string           `json:"cluster_region,omitempty"`
	Priority      int32            `json:"priority,omitempty"`
	Username      string           `json:"username"`
	TaskName      string           `json:"task_name"`
	TaskId        string           `json:"task_id"`
	TaskType      TaskType         `json:"task_type"`
	TaskDesc      string           `json:"task_desc"`
	Datasets      []RepoTags       `json:"datasets,omitempty"`
	ResourceId    int64            `json:"resource_id,omitempty"`
	ResourceName  string           `json:"resource_name,omitempty"`
	Status        string           `json:"status"`
	Reason        string           `json:"reason,omitempty"`
	Image         string           `bun:",notnull" json:"image"`
	SubmitTime    time.Time        `json:"submit_time"`
	StartTime     time.Time        `json:"start_time,omitempty"`
	EndTime       time.Time        `json:"end_time,omitempty"`
	ResultURL     string           `json:"result_url"`
	DownloadURL   string           `json:"download_url"`
	FailuresURL   string           `json:"failures_url"`
	Summary       *ClawEvalSummary `json:"summary,omitempty"`
	// SecuritySummary is the structured detail of a security evaluation report,
	// parsed from summary.security in ResultURL.
	SecuritySummary *SecurityEvalSummary `json:"security_summary,omitempty"`
	// RepoRevisions is index-aligned with RepoIds; DatasetRevisions with Datasets.
	RepoRevisions    []string  `json:"repo_revisions,omitempty"`
	DatasetRevisions []string  `json:"dataset_revisions,omitempty"`
	FrameworkConfig  string    `json:"framework_config,omitempty"`
	Hardware         *HardWare `json:"hardware,omitempty"`
}

type (
	EvaluationDelReq   = ArgoWorkFlowDeleteReq
	EvaluationGetReq   = ArgoWorkFlowDeleteReq
	EvaluationLogReq   = WorkflowLogReq
	ArgoWorkFlowGetReq = ArgoWorkFlowDeleteReq
)

type ArgoWorkFlowDeleteReq struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	ClusterID string `json:"cluster_id"`
	TaskID    string `json:"task_id"`
	Namespace string `json:"namespace"`
	IPAddress string `json:"-"`
	AuthType  string `json:"-"`
}

type ClusterWFReq struct {
	ClusterID    string     `json:"cluster_id"`
	ClusterNode  string     `json:"cluster_node"`
	Status       string     `json:"status"`
	ResourceID   int        `json:"resource_id"`
	ResourceName string     `json:"resource_name"`
	Search       string     `json:"search"`
	Per          int        `json:"per"`
	Page         int        `json:"page"`
	StartTime    *time.Time `json:"start_time,omitempty"`
	EndTime      *time.Time `json:"end_time,omitempty"`
}

type WorkflowTimeRangeReq struct {
	PageOpts
	StartTime *time.Time `json:"start_time,omitempty"`
	EndTime   *time.Time `json:"end_time,omitempty"`
}
