package types

// JobPrioritySemaphoreKey is the key of the cluster semaphore ConfigMap that
// holds the maximum number of prioritized workflows running at once.
const JobPrioritySemaphoreKey = "workflow-priority"

// JobPriorityTierReq creates or updates a priority tier of a cluster.
type JobPriorityTierReq struct {
	LevelName     string `json:"level_name" binding:"required,max=64"`
	PriorityValue int32  `json:"priority_value" binding:"required,min=1,max=1000000"`
	SortOrder     int    `json:"sort_order"`
}

type JobPriorityTierRes struct {
	ID            int64  `json:"id"`
	ClusterID     string `json:"cluster_id"`
	LevelName     string `json:"level_name"`
	PriorityValue int32  `json:"priority_value"`
	SortOrder     int    `json:"sort_order"`
}

// ClusterSemaphoreReq sets how many prioritized workflows of a cluster may run
// at once. The limit must be at least 1: the pinned Argo v3.7.15 fails the
// first workflow of a semaphore that initializes with limit 0
// (newInternalSemaphore -> markWorkflowFailed), so a cap of 0 cannot pause jobs
// safely and is rejected. Omitting the field fails validation the same way.
type ClusterSemaphoreReq struct {
	Limit int `json:"limit" binding:"required,min=1,max=10000"`
}

// ClusterSemaphoreRes is the concurrency cap of a cluster. Exists is false when
// the cluster's semaphore ConfigMap has not been created yet. Invalid is true
// when the ConfigMap exists but does not hold a usable cap: the key is missing,
// the value is not a number, or it is below 1. An admin update replaces such a
// value, so the cap can be repaired through the API.
type ClusterSemaphoreRes struct {
	Limit   int  `json:"limit"`
	Exists  bool `json:"exists"`
	Invalid bool `json:"invalid,omitempty"`
}

// ClusterJobPriorityRes is the priority settings and queue summary of a cluster.
type ClusterJobPriorityRes struct {
	Tiers     []JobPriorityTierRes `json:"tiers"`
	Semaphore ClusterSemaphoreRes  `json:"semaphore"`
	Pending   int                  `json:"pending"`
	Running   int                  `json:"running"`
}

// WorkflowPriorityReq moves an unfinished workflow to another tier of its cluster.
type WorkflowPriorityReq struct {
	PriorityTierID int64 `json:"priority_tier_id" binding:"required,min=1"`
}

// RunnerWorkflowPriority is the Argo priority of one unfinished workflow.
type RunnerWorkflowPriority struct {
	TaskID   string `json:"task_id"`
	Priority int32  `json:"priority"`
}

// RunnerWorkflowPrioritiesRes lists the unfinished workflows of a cluster with
// the priority Argo currently holds for them. The server uses it as the source
// of truth for whether a tier is still in use.
type RunnerWorkflowPrioritiesRes struct {
	Workflows []RunnerWorkflowPriority `json:"workflows"`
}

// RunnerWorkflowPriorityReq is the runner request that patches the Argo priority
// of a workflow.
type RunnerWorkflowPriorityReq struct {
	Namespace string `json:"namespace"`
	TaskID    string `json:"task_id"`
	Priority  int32  `json:"priority"`
}

// ClusterSemaphoreUpdate is an admin change of a cluster's concurrency cap.
type ClusterSemaphoreUpdate struct {
	ClusterID string
	Limit     int
	Username  string
	IPAddress string
	AuthType  string
}

// WorkflowPriorityChangeReq is an admin change of a pending job's priority tier.
type WorkflowPriorityChangeReq struct {
	ID             int64
	PriorityTierID int64
	Username       string
	IPAddress      string
	AuthType       string
}
