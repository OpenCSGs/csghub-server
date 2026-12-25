package types

// SandboxV2 lifecycle (create/get/delete/suspend/resume) goes through deployer.Deploy.
// The storage type is carried by the deploy table Type column (SandboxType=7 persistent,
// SandboxEphemeralType=8 ephemeral); mounts use the generic DeployExtend.VolumeMounts
// (volume_mounts jsonb column). WorkingDir is not stored and defaults to the first
// mount_path on the runner side.

// SandboxV2RuntimeFramework is the runtime_framework value set on deploy records
// created through the deployer for sandbox V2. The aigateway reads this field to
// route proxy requests to the V2 runner endpoint instead of the V1 one.
const SandboxV2RuntimeFramework = "sandbox-v2"

const AgentOrchestratedRuntimeResourcePrefix = "aor-"

// Agent runtime annotations carry immutable orchestrator ownership and policy
// through the deploy workflow and onto the Sandbox workload.
const (
	AgentAllocationIDAnnotation      = "agent_allocation_id"
	AgentRuntimeGenerationAnnotation = "agent_runtime_generation"
	AgentOperationKeyAnnotation      = "agent_operation_key"
	AgentBlueprintSHAAnnotation      = "agent_blueprint_sha256"
	AgentStoragePolicyAnnotation     = "agent_storage_policy"
)

// SandboxV2CreateRequest is the component-layer create request for a sandbox-v2
// sandbox. It deliberately does NOT carry resource-derived fields (Hardware,
// ClusterID, SKU): those are resolved inside SandboxV2Component.Create from
// ResourceID, or auto-allocated from a free sandbox resource when ResourceID is 0.
type SandboxV2CreateRequest struct {
	DeployName    string `json:"deploy_name,omitempty"`
	SvcName       string `json:"svc_name,omitempty"`
	ImageID       string `json:"image_id,omitempty"`
	Env           string `json:"env,omitempty"` // JSON-encoded map[string]string
	ContainerPort int    `json:"container_port,omitempty"`
	UserUUID      string `json:"user_uuid,omitempty"`
	SecureLevel   int    `json:"secure_level,omitempty"`
	// CheckDeployName enables the global active deploy name check for callers
	// that expose SvcName as a public hostname, such as CSGClaw agents.
	CheckDeployName bool                   `json:"-"`
	ResourceID      int64                  `json:"resource_id,omitempty"`     // 0 = auto-allocate a free sandbox resource
	MinCPU          string                 `json:"min_cpu,omitempty"`         // lower bound for auto-allocation, e.g. "500m"
	MinMemory       string                 `json:"min_memory,omitempty"`      // lower bound for auto-allocation, e.g. "512Mi"
	ReadinessProbe  *SandboxReadinessProbe `json:"readiness_probe,omitempty"` // app-level readiness (persistent only)
	Timeout         int                    `json:"timeout,omitempty"`         // resolved idle-reclaim timeout in minutes; 0 = permanent
	VolumeMounts    []VolumeMount          `json:"volume_mounts,omitempty"`
	MinReplica      int                    `json:"min_replica,omitempty"`
	MaxReplica      int                    `json:"max_replica,omitempty"`
	// StoragePolicy is empty for legacy callers (no storage-policy annotation);
	// orchestrated callers set it via SandboxV2EnsurePersistentRequest instead.
	StoragePolicy AgentStoragePolicy `json:"storage_policy,omitempty"`
}

// SandboxV2RestartSuspendedRequest asks to restart a suspended persistent sandbox
// with EnvOverrides merged into its stored env. A non-zero DeployID fences the
// restart to that deploy record. IncludeUnready also restarts a sandbox that is
// running but has not become ready, such as one that fails at startup with the
// credentials being replaced; only a caller that already holds exclusive
// ownership of the sandbox's lifecycle may set it.
type SandboxV2RestartSuspendedRequest struct {
	UserUUID       string
	SandboxName    string
	DeployID       int64
	EnvOverrides   map[string]string
	IncludeUnready bool
}

// SandboxV2EnsurePersistentRequest identifies an orchestrated sandbox by an
// immutable allocation identity. DeployName and SvcName are derived from
// ResourceKey; callers cannot choose an unrelated sandbox to adopt.
type SandboxV2EnsurePersistentRequest struct {
	ResourceKey       string                 `json:"resource_key"`
	AllocationID      int64                  `json:"allocation_id"`
	RuntimeGeneration int64                  `json:"runtime_generation"`
	OperationKey      string                 `json:"operation_key"`
	BlueprintSHA256   string                 `json:"blueprint_sha256"`
	StoragePolicy     AgentStoragePolicy     `json:"storage_policy"`
	Create            SandboxV2CreateRequest `json:"create"`
}

// SandboxV2EnsurePersistentResult is deliberately a prepared lifecycle result:
// no deployment workflow is launched by EnsurePersistent. The allocation
// workflow owns execution of the returned build/run tasks.
type SandboxV2EnsurePersistentResult struct {
	DeployID    int64 `json:"deploy_id"`
	BuildTaskID int64 `json:"build_task_id"`
	RunTaskID   int64 `json:"run_task_id"`
	Adopted     bool  `json:"adopted"`
	// RuntimeRef names the runtime of a provider that keeps no deploy row
	// (for Agent Substrate, the actor uid); DeployID is 0 then.
	RuntimeRef string `json:"runtime_ref,omitempty"`
}

type SandboxV2InspectPersistentRequest struct {
	ResourceKey       string             `json:"resource_key"`
	DeployID          int64              `json:"deploy_id"`
	AllocationID      int64              `json:"allocation_id"`
	RuntimeGeneration int64              `json:"runtime_generation"`
	OperationKey      string             `json:"operation_key"`
	BlueprintSHA256   string             `json:"blueprint_sha256"`
	StoragePolicy     AgentStoragePolicy `json:"storage_policy"`
	UserUUID          string             `json:"user_uuid"`
}

// SandboxV2DeletePersistentRequest identifies an allocation-owned sandbox for
// deletion. RuntimeGeneration and operation identity are deliberately omitted:
// deletion owns every generation created for the allocation.
type SandboxV2DeletePersistentRequest struct {
	ResourceKey     string `json:"resource_key"`
	AllocationID    int64  `json:"allocation_id"`
	UserUUID        string `json:"user_uuid"`
	PreserveStorage bool   `json:"preserve_storage,omitempty"`
}

type SandboxV2Type string

const (
	SandboxV2TypePersistent SandboxV2Type = "persistent" // long-running, suspend/resume
	SandboxV2TypeEphemeral  SandboxV2Type = "ephemeral"  // short-lived, auto-deleted when idle
)

// SandboxV2RunnerType maps the deploy table Type column to the runner's storage type string.
func SandboxV2RunnerType(deployType int) SandboxV2Type {
	if deployType == SandboxEphemeralType {
		return SandboxV2TypeEphemeral
	}
	return SandboxV2TypePersistent
}
