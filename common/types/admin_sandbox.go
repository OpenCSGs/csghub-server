package types

import "time"

// Admin sandbox panel types. The panel is the platform-operator view of
// substrate-backed sandboxes: it merges CSGHub ownership records with the
// live runtime state read from the runner. These types are transport DTOs
// only; they never expose environment values or credential secrets.

// AdminSandboxInstanceFilter filters the aggregated sandbox list.
type AdminSandboxInstanceFilter struct {
	Search      string
	Phase       string
	Owner       string
	Template    string
	ClusterID   string
	AnomalyOnly bool
}

// AdminSandboxInstance is one row of the admin sandbox list: a recorded
// actor, an unmanaged actor, or a record whose runtime is missing.
type AdminSandboxInstance struct {
	// ID is the stable row identity: "<actor-row-id>" for recorded actors and
	// "unmanaged:<cluster>/<actor-name>" for actors with no CSGHub record.
	ID   string `json:"id"`
	Kind string `json:"kind"` // runtime | logical | unmanaged | record_missing | record_mismatch | pending_cleanup

	Name         string `json:"name"`
	ContentID    string `json:"content_id,omitempty"`
	InstanceType string `json:"instance_type,omitempty"`
	OwnerUUID    string `json:"owner_uuid,omitempty"`
	OwnerName    string `json:"owner_username,omitempty"`
	BuiltIn      bool   `json:"built_in"`

	LogicalName      string `json:"logical_name,omitempty"`
	LogicalContentID string `json:"logical_content_id,omitempty"`

	ActorName string `json:"actor_name"`
	// ActorUID is the recorded uid. RuntimeActorUID is set only when the live
	// actor with this name has a different uid (record_mismatch); the recorded
	// uid is never overwritten by the runtime one.
	ActorUID        string   `json:"actor_uid,omitempty"`
	RuntimeActorUID string   `json:"runtime_actor_uid,omitempty"`
	ClusterID       string   `json:"cluster_id,omitempty"`
	Atespace        string   `json:"atespace,omitempty"`
	Phase           string   `json:"phase"`
	Node            string   `json:"node,omitempty"`
	WorkerIPs       []string `json:"worker_ips,omitempty"`
	// Worker identity is populated from live runtime state; these fields stay
	// empty when the actor is not assigned to a worker (e.g. Suspended/Failed).
	WorkerPod       string `json:"worker_pod,omitempty"`
	Worker          string `json:"worker,omitempty"`
	WorkerPool      string `json:"worker_pool,omitempty"`
	WorkerNamespace string `json:"worker_namespace,omitempty"`
	CrashMessage    string `json:"crash_message,omitempty"`
	CrashTime       string `json:"crash_time,omitempty"`
	Version         int64  `json:"version,omitempty"`

	TemplateRef  string `json:"template_ref,omitempty"`
	BaseTemplate string `json:"base_template,omitempty"`
	ResourceID   int64  `json:"resource_id,omitempty"`
	ResourceName string `json:"resource_name,omitempty"`
	Persistent   bool   `json:"persistent"`

	IdleTimeoutMin int `json:"idle_timeout_min,omitempty"`

	DBState   string `json:"db_state,omitempty"`
	Anomaly   string `json:"anomaly,omitempty"` // record_missing | record_mismatch | unmanaged | pending_cleanup | failed | collect_failed
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`

	// Egress and Mounts are populated only on the single-instance detail read.
	Egress      *AdminSandboxEgressPolicy `json:"egress,omitempty"`
	EgressError string                    `json:"egress_error,omitempty"`
	Mounts      []AdminSandboxMount       `json:"mounts,omitempty"`
	MountError  string                    `json:"mount_error,omitempty"`
}

// AdminSandboxRowRef selects one sandbox row for logs and observability
// endpoints. ID is a numeric recorded actor id or the literal "unmanaged";
// unmanaged rows must also supply ClusterID and ActorName.
type AdminSandboxRowRef struct {
	ID        string
	ClusterID string
	ActorName string
	Atespace  string
	ActorUID  string
}

// AdminSandboxLogsFilter is the live log query selection.
type AdminSandboxLogsFilter struct {
	Tail         int
	Source       string
	Container    string
	SinceSeconds int64
}

// AdminSandboxLogLine is one log line attributed to an actor.
type AdminSandboxLogLine struct {
	Time      string `json:"time,omitempty"`
	Container string `json:"container,omitempty"`
	Source    string `json:"source"`
	Message   string `json:"message,omitempty"`
	Raw       string `json:"raw,omitempty"`
}

// AdminSandboxLogs is the live worker Pod log response. Warnings describe
// bounded-read caveats (truncation, shared worker Pod tail, empty window).
type AdminSandboxLogs struct {
	Lines           []AdminSandboxLogLine `json:"lines"`
	Truncated       bool                  `json:"truncated"`
	TruncatedReason string                `json:"truncated_reason,omitempty"`
	ScannedLines    int                   `json:"scanned_lines"`
	DiscardedLines  int                   `json:"discarded_lines"`
	WorkerPod       string                `json:"worker_pod,omitempty"`
	WorkerNamespace string                `json:"worker_namespace,omitempty"`
	State           string                `json:"state,omitempty"`
	UID             string                `json:"uid,omitempty"`
	Warnings        []string              `json:"warnings,omitempty"`
}

// AdminSandboxWarning is a structured non-fatal observability warning. A
// warning never turns the request into an error.
type AdminSandboxWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// AdminSandboxObservabilityFilter bounds Loki-backed queries.
type AdminSandboxObservabilityFilter struct {
	RangeSeconds int
	Limit        int
}

// AdminSandboxEvent is one lifecycle event of an actor.
type AdminSandboxEvent struct {
	Time      string `json:"time"`
	State     string `json:"state,omitempty"`
	Operation string `json:"operation,omitempty"`
	Message   string `json:"message,omitempty"`
	TraceID   string `json:"trace_id,omitempty"`
}

// AdminSandboxEvents is the lifecycle timeline response. Telemetry may be
// incomplete; Available is false with warnings when Loki is unavailable.
type AdminSandboxEvents struct {
	Configured  bool                  `json:"configured"`
	Available   bool                  `json:"available"`
	Warnings    []AdminSandboxWarning `json:"warnings,omitempty"`
	Truncated   bool                  `json:"truncated"`
	CollectedAt string                `json:"collected_at,omitempty"`
	Events      []AdminSandboxEvent   `json:"events"`
}

// AdminSandboxUsageSample is one observed usage record.
type AdminSandboxUsageSample struct {
	Time                  string  `json:"time"`
	Kind                  string  `json:"kind,omitempty"`
	CPUSeconds            float64 `json:"cpu_seconds"`
	MemoryUsageBytes      int64   `json:"memory_usage_bytes,omitempty"`
	MemoryWorkingSetBytes int64   `json:"memory_working_set_bytes,omitempty"`
	MemoryPeakBytes       int64   `json:"memory_peak_bytes,omitempty"`
}

// AdminSandboxUsageEpoch groups samples from one actor activation. CPU time
// is cumulative within an epoch and resets on a new epoch.
type AdminSandboxUsageEpoch struct {
	Epoch           string                    `json:"epoch,omitempty"`
	Samples         []AdminSandboxUsageSample `json:"samples"`
	CPUDeltaSeconds float64                   `json:"cpu_delta_seconds"`
	LastObserved    string                    `json:"last_observed,omitempty"`
}

// AdminSandboxUsage is the per-actor usage response.
type AdminSandboxUsage struct {
	Configured  bool                     `json:"configured"`
	Available   bool                     `json:"available"`
	Warnings    []AdminSandboxWarning    `json:"warnings,omitempty"`
	CollectedAt string                   `json:"collected_at,omitempty"`
	Latest      *AdminSandboxUsageSample `json:"latest,omitempty"`
	Epochs      []AdminSandboxUsageEpoch `json:"epochs"`
}

// AdminSandboxLogHistory is the Loki-backed container log history response.
// Container stdout only appears here when a node/filelog collector ships
// worker Pod stdout into Loki.
type AdminSandboxLogHistory struct {
	Configured  bool                  `json:"configured"`
	Available   bool                  `json:"available"`
	Warnings    []AdminSandboxWarning `json:"warnings,omitempty"`
	Truncated   bool                  `json:"truncated"`
	CollectedAt string                `json:"collected_at,omitempty"`
	Lines       []AdminSandboxLogLine `json:"lines"`
}

// AdminSandboxMount is one actor volume with its mount paths and live
// external-volume status. StorageClass parameters are never exposed.
type AdminSandboxMount struct {
	Name             string   `json:"name"`
	Kind             string   `json:"kind,omitempty"`
	MountPaths       []string `json:"mount_paths,omitempty"`
	CapacityBytes    int64    `json:"capacity_bytes,omitempty"`
	StorageClassName string   `json:"storage_class_name,omitempty"`
	StorageVolumeID  string   `json:"storage_volume_id,omitempty"`
	VolumeType       string   `json:"volume_type,omitempty"`
	Source           string   `json:"source,omitempty"`
}

// AdminSandboxEgressPolicy is an actor's outbound allow-list. A missing policy
// is represented as configured=false, not as an error.
type AdminSandboxEgressPolicy struct {
	Configured bool                     `json:"configured"`
	Atespace   string                   `json:"atespace,omitempty"`
	Name       string                   `json:"name,omitempty"`
	UID        string                   `json:"uid,omitempty"`
	Version    int64                    `json:"version,omitempty"`
	CreatedAt  string                   `json:"created_at,omitempty"`
	UpdatedAt  string                   `json:"updated_at,omitempty"`
	Rules      []AdminSandboxEgressRule `json:"rules,omitempty"`
}

// AdminSandboxEgressRule is one protocol-specific egress allow rule.
type AdminSandboxEgressRule struct {
	Protocol  string   `json:"protocol"` // http | https | tls_passthrough
	Hostnames []string `json:"hostnames,omitempty"`
	AllPorts  bool     `json:"all_ports,omitempty"`
	Ports     []int32  `json:"ports,omitempty"`
	// ReplaceHeaders contains header names and masked credential references,
	// never credential values.
	ReplaceHeaders []AdminSandboxEgressCredentialHeader `json:"replace_headers,omitempty"`
}

// AdminSandboxEgressCredentialHeader describes one injected request header.
type AdminSandboxEgressCredentialHeader struct {
	Header           string `json:"header"`
	Prefix           string `json:"prefix,omitempty"`
	CredentialSource string `json:"credential_source,omitempty"`
	CredentialName   string `json:"credential_name,omitempty"`
	// CredentialURI is kept server-side for metadata lookup only and is never
	// serialized to the admin API.
	CredentialURI string `json:"-"`

	CredentialProvider    string `json:"credential_provider,omitempty"`
	CredentialAuthType    string `json:"credential_auth_type,omitempty"`
	CredentialStatus      string `json:"credential_status,omitempty"`
	CredentialDescription string `json:"credential_description,omitempty"`
	CredentialExpiresAt   string `json:"credential_expires_at,omitempty"`
	CredentialLastUsedAt  string `json:"credential_last_used_at,omitempty"`

	ActorJWT *AdminSandboxEgressActorJWT `json:"actor_jwt,omitempty"`
}

// AdminSandboxEgressActorJWT describes the gateway-minted actor identity.
type AdminSandboxEgressActorJWT struct {
	Audiences         []string `json:"audiences,omitempty"`
	ExpirationSeconds int64    `json:"expiration_seconds,omitempty"`
}

// AdminSandboxCluster describes one substrate-capable cluster in the panel
// context header.
type AdminSandboxCluster struct {
	ClusterID string `json:"cluster_id"`
	// Name is the cluster's human-readable name (cluster_infos.region). It is
	// empty when the cluster has no name configured; callers fall back to the
	// id for display.
	Name             string `json:"name,omitempty"`
	SubstrateEnabled bool   `json:"substrate_enabled"`
	Reachable        bool   `json:"reachable"`
	// Probed reports that the cluster was discovered by probing enabled
	// clusters because no cluster advertised substrate_enabled.
	Probed bool `json:"probed,omitempty"`
}

// AdminSandboxClusterError reports a cluster whose runtime state could not be
// collected. Absence of an actor in a failed cluster must never be treated as
// a missing record.
type AdminSandboxClusterError struct {
	ClusterID string `json:"cluster_id"`
	Message   string `json:"message"`
}

// AdminSandboxCapacity is one cluster's capacity view. Capacity is never
// summed across clusters: scheduling and draining are cluster-local.
type AdminSandboxCapacity struct {
	ClusterID string `json:"cluster_id"`
	Name      string `json:"name,omitempty"`
	Atespace  string `json:"atespace,omitempty"`
	Reachable bool   `json:"reachable"`
	Error     string `json:"error,omitempty"`
	// ActorError reports that actor state could not be collected while
	// workers/pools were; actor counts must then be read as unknown, not zero.
	ActorError string `json:"actor_error,omitempty"`

	Summary AdminSandboxCapacitySummary `json:"summary"`
	Workers []AdminSandboxWorker        `json:"workers"`
	Pools   []AdminSandboxPool          `json:"pools"`
	Nodes   []AdminSandboxNode          `json:"nodes"`
	// PoolError reports a WorkerPool read failure without hiding worker data.
	PoolError   string    `json:"pool_error,omitempty"`
	CollectedAt time.Time `json:"collected_at"`
}

type AdminSandboxPool struct {
	Name          string `json:"name"`
	Namespace     string `json:"namespace"`
	WorkerImage   string `json:"worker_image,omitempty"`
	SandboxClass  string `json:"sandbox_class,omitempty"`
	Replicas      int32  `json:"replicas"`
	ReadyReplicas int32  `json:"ready_replicas"`

	// Runtime aggregates for this pool only, computed from its workers and
	// actors. They are never mixed with another pool's numbers.
	WorkersTotal           int      `json:"workers_total"`
	WorkersActive          int      `json:"workers_active"`
	WorkersDraining        int      `json:"workers_draining"`
	WorkersUnavailable     int      `json:"workers_unavailable"`
	CPUCapacityMillicores  int64    `json:"cpu_capacity_millicores"`
	CPUAllocatedMillicores int64    `json:"cpu_allocated_millicores"`
	MemoryCapacityBytes    int64    `json:"memory_capacity_bytes"`
	MemoryAllocatedBytes   int64    `json:"memory_allocated_bytes"`
	ActorCapacity          int32    `json:"actor_capacity"`
	ActorAllocated         int32    `json:"actor_allocated"`
	RunningActors          int      `json:"running_actors"`
	SuspendedActors        int      `json:"suspended_actors"`
	WorkerNodes            []string `json:"worker_nodes,omitempty"`

	CreatedAt          string                          `json:"created_at,omitempty"`
	Labels             map[string]string               `json:"labels,omitempty"`
	Annotations        map[string]string               `json:"annotations,omitempty"`
	NodeSelector       map[string]string               `json:"node_selector,omitempty"`
	NodeNames          []string                        `json:"node_names,omitempty"`
	PriorityClassName  string                          `json:"priority_class_name,omitempty"`
	ServiceAccountName string                          `json:"service_account_name,omitempty"`
	CPURequest         string                          `json:"cpu_request,omitempty"`
	MemoryRequest      string                          `json:"memory_request,omitempty"`
	CPULimit           string                          `json:"cpu_limit,omitempty"`
	MemoryLimit        string                          `json:"memory_limit,omitempty"`
	Tolerations        []string                        `json:"tolerations,omitempty"`
	NodeAffinity       string                          `json:"node_affinity,omitempty"`
	SandboxConfigs     []AdminSandboxPoolSandboxConfig `json:"sandbox_configs,omitempty"`
	Selector           string                          `json:"selector,omitempty"`
}

// AdminSandboxPoolSandboxConfig is one resolved status.sandboxClasses entry.
type AdminSandboxPoolSandboxConfig struct {
	Name      string `json:"name"`
	ConfigRef string `json:"config_ref,omitempty"`
}

type AdminSandboxPoolCreateRequest struct {
	Name             string `json:"name" binding:"required"`
	Namespace        string `json:"namespace" binding:"required"`
	BasedOn          string `json:"based_on" binding:"required"`
	BasedOnNamespace string `json:"based_on_namespace,omitempty"`
	Replicas         int32  `json:"replicas"`
}

type AdminSandboxPoolScaleRequest struct {
	Replicas  int32  `json:"replicas"`
	Namespace string `json:"namespace,omitempty"`
}

// AdminSandboxPoolUpdateRequest updates a WorkerPool's node placement and
// worker container resources. Empty NodeNames removes the node restriction.
// Empty resource fields preserve the existing resources, but once any one of
// the four resource fields is set, all four are required.
type AdminSandboxPoolUpdateRequest struct {
	Namespace string `json:"namespace" binding:"required"`
	// NodeNames replaces the hostname pin; an empty list clears it.
	NodeNames     []string `json:"node_names"`
	CPURequest    string   `json:"cpu_request"`
	MemoryRequest string   `json:"memory_request"`
	CPULimit      string   `json:"cpu_limit"`
	MemoryLimit   string   `json:"memory_limit"`
}

type AdminSandboxCapacitySummary struct {
	WorkersTotal       int `json:"workers_total"`
	WorkersActive      int `json:"workers_active"`
	WorkersDraining    int `json:"workers_draining"`
	WorkersUnavailable int `json:"workers_unavailable"`

	CPUCapacityMillicores  int64 `json:"cpu_capacity_millicores"`
	CPUAllocatedMillicores int64 `json:"cpu_allocated_millicores"`
	MemoryCapacityBytes    int64 `json:"memory_capacity_bytes"`
	MemoryAllocatedBytes   int64 `json:"memory_allocated_bytes"`
	ActorCapacity          int32 `json:"actor_capacity"`
	ActorAllocated         int32 `json:"actor_allocated"`
	RunningActors          int   `json:"running_actors"`
	SuspendedActors        int   `json:"suspended_actors"`
}

type AdminSandboxWorker struct {
	Name         string            `json:"name"`
	UID          string            `json:"uid,omitempty"`
	Namespace    string            `json:"namespace,omitempty"`
	Pool         string            `json:"pool,omitempty"`
	Pod          string            `json:"pod,omitempty"`
	Node         string            `json:"node,omitempty"`
	State        string            `json:"state"`
	SandboxClass string            `json:"sandbox_class,omitempty"`
	IPs          []string          `json:"ips,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`

	CPUCapacityMillicores  int64 `json:"cpu_capacity_millicores"`
	CPUAllocatedMillicores int64 `json:"cpu_allocated_millicores"`
	MemoryCapacityBytes    int64 `json:"memory_capacity_bytes"`
	MemoryAllocatedBytes   int64 `json:"memory_allocated_bytes"`
	ActorCapacity          int32 `json:"actor_capacity"`
	ActorAllocated         int32 `json:"actor_allocated"`

	ObservedEpoch   int64 `json:"observed_epoch,omitempty"`
	RegisteredEpoch int64 `json:"registered_epoch,omitempty"`
}

type AdminSandboxNode struct {
	Name               string `json:"name"`
	Workers            int    `json:"workers"`
	WorkersActive      int    `json:"workers_active"`
	WorkersDraining    int    `json:"workers_draining"`
	WorkersUnavailable int    `json:"workers_unavailable"`

	CPUCapacityMillicores  int64 `json:"cpu_capacity_millicores"`
	CPUAllocatedMillicores int64 `json:"cpu_allocated_millicores"`
	MemoryCapacityBytes    int64 `json:"memory_capacity_bytes"`
	MemoryAllocatedBytes   int64 `json:"memory_allocated_bytes"`
	ActorCapacity          int32 `json:"actor_capacity"`
	ActorAllocated         int32 `json:"actor_allocated"`
}

// AdminSandboxWorkerAssignment is one actor assigned to a Worker.
type AdminSandboxWorkerAssignment struct {
	ActorName     string `json:"actor_name"`
	ActorUID      string `json:"actor_uid"`
	Atespace      string `json:"atespace,omitempty"`
	CPUMillicores int64  `json:"cpu_millicores"`
	MemoryBytes   int64  `json:"memory_bytes"`
	OwnerUsername string `json:"owner_username,omitempty"`
	InstanceName  string `json:"instance_name,omitempty"`
}

// AdminSandboxOverview is the KPI payload for the panel header.
type AdminSandboxOverview struct {
	Total          int `json:"total"`
	Running        int `json:"running"`
	Suspended      int `json:"suspended"`
	Transitioning  int `json:"transitioning"`
	Failed         int `json:"failed"`
	Anomalies      int `json:"anomalies"`
	RecordMissing  int `json:"record_missing"`
	RecordMismatch int `json:"record_mismatch"`
	Unmanaged      int `json:"unmanaged"`
	PendingCleanup int `json:"pending_cleanup"`
	CollectFailed  int `json:"collect_failed"`

	TemplatesTotal     int `json:"templates_total"`
	TemplatesReady     int `json:"templates_ready"`
	TemplatesError     int `json:"templates_error"`
	TemplatesPublished int `json:"templates_published"`

	Clusters       []AdminSandboxCluster      `json:"clusters"`
	ClusterErrors  []AdminSandboxClusterError `json:"cluster_errors,omitempty"`
	TemplateErrors []AdminSandboxClusterError `json:"template_errors,omitempty"`
	CollectedAt    time.Time                  `json:"collected_at"`
}

// AdminSandboxTemplate is one substrate base template.
type AdminSandboxTemplate struct {
	Name              string `json:"name"`
	ClusterID         string `json:"cluster_id"`
	Atespace          string `json:"atespace,omitempty"`
	UID               string `json:"uid,omitempty"`
	Version           int64  `json:"version,omitempty"`
	CreatedAt         string `json:"created_at,omitempty"`
	UpdatedAt         string `json:"updated_at,omitempty"`
	Phase             string `json:"phase"`
	GoldenTag         string `json:"golden_tag,omitempty"`
	GoldenTagAtespace string `json:"golden_tag_atespace,omitempty"`
	GoldenTakenAt     string `json:"golden_taken_at,omitempty"`
	Published         bool   `json:"published"`
	Error             string `json:"error,omitempty"`
	RefCount          int    `json:"ref_count"`

	Image                 string                       `json:"image,omitempty"`
	ContainerName         string                       `json:"container_name,omitempty"`
	Command               []string                     `json:"command,omitempty"`
	Args                  []string                     `json:"args,omitempty"`
	EnvKeys               []string                     `json:"env_keys,omitempty"`
	WakeupProbe           *AdminSandboxProbe           `json:"wakeup_probe,omitempty"`
	Resources             *AdminSandboxResources       `json:"resources,omitempty"`
	Volumes               []AdminSandboxTemplateVolume `json:"volumes,omitempty"`
	DisableGoldenSnapshot bool                         `json:"disable_golden_snapshot,omitempty"`
}

// AdminSandboxTemplateVolume summarizes one template volume.
type AdminSandboxTemplateVolume struct {
	Name             string   `json:"name"`
	Kind             string   `json:"kind,omitempty"`
	MountPaths       []string `json:"mount_paths,omitempty"`
	CapacityBytes    int64    `json:"capacity_bytes,omitempty"`
	StorageClassName string   `json:"storage_class_name,omitempty"`
}

// AdminSandboxTemplateList is the template tab payload.
type AdminSandboxTemplateList struct {
	Items          []AdminSandboxTemplate     `json:"items"`
	ClusterErrors  []AdminSandboxClusterError `json:"cluster_errors,omitempty"`
	TemplateErrors []AdminSandboxClusterError `json:"template_errors,omitempty"`
}

// AdminSandboxResources requests a compute size for a template or instance.
type AdminSandboxResources struct {
	CPUMillicores int64 `json:"cpu_millicores"`
	MemoryBytes   int64 `json:"memory_bytes"`
}

// AdminSandboxProbe is the wakeup probe of a template.
type AdminSandboxProbe struct {
	Path           string `json:"path"`
	Port           int32  `json:"port"`
	TimeoutSeconds int32  `json:"timeout_seconds,omitempty"`
}

// AdminSandboxTemplateCreateRequest registers a new base template.
type AdminSandboxTemplateCreateRequest struct {
	Name                  string                 `json:"name" binding:"required"`
	ClusterID             string                 `json:"cluster_id,omitempty"`
	Image                 string                 `json:"image" binding:"required"`
	ContainerName         string                 `json:"container_name,omitempty"`
	Command               []string               `json:"command,omitempty"`
	Args                  []string               `json:"args,omitempty"`
	Env                   map[string]string      `json:"env,omitempty"`
	WakeupProbe           *AdminSandboxProbe     `json:"wakeup_probe,omitempty"`
	Resources             *AdminSandboxResources `json:"resources,omitempty"`
	DisableGoldenSnapshot bool                   `json:"disable_golden_snapshot,omitempty"`
}

// AdminSandboxActionRequest carries the actor uid a write action is fenced on.
type AdminSandboxActionRequest struct {
	UID string `json:"uid,omitempty"`
}

// ActorPoolOption exposes only placement choices to compute specification administrators.
type ActorPoolOption struct {
	CPULimit       string `json:"cpu_limit,omitempty"`
	MemoryLimit    string `json:"memory_limit,omitempty"`
	ActorCapacity  *int64 `json:"actor_capacity,omitempty"`
	ActorAllocated *int64 `json:"actor_allocated,omitempty"`
	Namespace      string `json:"namespace"`
	Name           string `json:"name"`
	Class          string `json:"sandbox_class"`
	Ready          int32  `json:"ready_replicas"`
	Replicas       int32  `json:"replicas"`
	Selectable     bool   `json:"selectable"`
}
