package types

import (
	"time"

	corev1 "k8s.io/api/core/v1"
)

const (
	ClusterCFGKubeSchedulerKey             = "kube_scheduler"
	ClusterCFGVolcanoQueueKey              = "volcano_queue"
	ClusterCFGVGPUNodeResourceNameKey      = "vgpu_node_resource_name"
	ClusterCFGVGPUPodResourceNameKey       = "vgpu_pod_resource_name"
	ClusterCFGVGPUResourceReqKey           = "vgpu_resource_req"
	ClusterCFGVGPUMemoryReqKey             = "vgpu_memory_req"
	ClusterCFGVGPUMemoryScalingFactor      = "vgpu_memory_scaling_factor"
	ClusterCFGAllowCPUResScheduleToGPUNode = "allow_cpu_res_schedule_to_gpu_node"
	// ClusterCFGSubstrateEnabledKey reports whether the cluster's runner
	// serves the Agent Substrate API ("true" or "false"). The runner sends it
	// on every heartbeat, so the stored value follows the runner config.
	ClusterCFGSubstrateEnabledKey = "substrate_enabled"
)

// ClusterSubstrateEnabled reports whether a cluster's heartbeat config map
// (ClusterRes.VXPUConfig / cluster_infos.vxpu_config) advertises Agent
// Substrate. A missing key, as from a runner older than the capability
// report, means not available.
func ClusterSubstrateEnabled(clusterConfig map[string]string) bool {
	return clusterConfig[ClusterCFGSubstrateEnabledKey] == "true"
}

type ClusterRequest struct {
	ClusterID     string `json:"cluster_id"`
	ClusterConfig string `json:"cluster_config"`
	Region        string `json:"region"`
	Zone          string `json:"zone"`     //cn-beijing
	Provider      string `json:"provider"` //ali
	Enable        bool   `json:"enable"`
	StorageClass  string `json:"storage_class"`
	Status        string `json:"status"`
	Endpoint      string `json:"endpoint"`
}

type ClusterScope string

const (
	ClusterScopeALL ClusterScope = "all"
)

type ClusterIndexReq struct {
	Scope ClusterScope `form:"scope" json:"scope"`
}

type ClusterListReq struct {
	Enable *bool `form:"enable" json:"enable"`
}

type ClusterEvent struct {
	ClusterID        string        `json:"cluster_id"`
	ClusterConfig    string        `json:"cluster_config"`
	Region           string        `json:"region"`
	Zone             string        `json:"zone"`     //cn-beijing
	Provider         string        `json:"provider"` //ali
	Enable           bool          `json:"enable"`
	StorageClass     string        `json:"storage_class"`
	Status           ClusterStatus `json:"status"`
	Endpoint         string        `json:"endpoint"`          // address of remote runner
	NetworkInterface string        `json:"network_interface"` //used for multi-host, e.g., eth0
	Mode             ClusterMode   `json:"mode"`              // InCluster | kubeconfig
	AppEndpoint      string        `json:"app_endpoint"`      // address of space/inference application
}
type HardwareInfo struct {
	Region    string `json:"region"`
	GPUVendor string `json:"gpu_vendor"`
	XPUModel  string `json:"xpu_model"`
	XPUMem    int64  `json:"xpu_mem"`
}

type PublicClusterRes struct {
	Regions    []string       `json:"region"`
	GPUVendors []string       `json:"gpu_vendor"`
	Hardware   []HardwareInfo `json:"hardware"`
}

type ClusterRes struct {
	SubstrateEnabled bool               `json:"substrate_enabled,omitempty"`
	ClusterID        string             `json:"cluster_id"`
	Status           ClusterStatus      `json:"status" i18n:"cluster.status"` //active, inactive
	TotalCPU         float64            `json:"total_cpu"`
	AvailableCPU     float64            `json:"available_cpu"`
	CPUUsage         float64            `json:"cpu_usage"`
	TotalGPU         int64              `json:"total_gpu"`
	AvailableGPU     int64              `json:"available_gpu"`
	GPUUsage         float64            `json:"gpu_usage"`
	TotalMem         float64            `json:"total_mem"`     //in GB
	AvailableMem     float64            `json:"available_mem"` //in GB
	MemUsage         float64            `json:"mem_usage"`
	TotalVXPU        int64              `json:"total_vxpu"`         // total vxpu number
	UsedVXPUNum      int64              `json:"used_vxpu_num"`      // use vxpu num
	TotalVXPUMem     int64              `json:"total_vxpu_mem"`     //in MB
	AvailableVXPUMem int64              `json:"available_vxpu_mem"` //in MB
	VXPUUsage        float64            `json:"vxpu_usage"`         // vxpu num usage
	VXPUMemUsage     float64            `json:"vxpu_mem_usage"`     // vxpu mem usage
	NodeNumber       int                `json:"node_number"`
	NodeOfflines     int                `json:"node_offlines"` // offline node number
	NodeDisabled     int                `json:"node_disabled"` // nodes disabled for scheduling by admin
	Region           string             `json:"region"`
	Zone             string             `json:"zone"`     //cn-beijing
	Provider         string             `json:"provider"` //ali
	Resources        []NodeResourceInfo `json:"resources,omitempty"`
	StorageClass     string             `json:"storage_class"`
	Endpoint         string             `json:"endpoint"`

	ResourceStatus ResourceStatus `json:"resource_status"`

	LastUpdateTime int64  `json:"last_update_time"`
	XPUVendors     string `json:"xpu_vendors"` // NVIDIA, AMD
	XPUModels      string `json:"xpu_models"`  // A10(32 GB),H100(80 GB)

	Enable             bool              `json:"enable"`
	VXPUConfig         map[string]string `json:"vxpu_config"`
	SpaceResourceCount int               `json:"space_resource_count"`
}

type DeployRes struct {
	ClusterID       string    `json:"cluster_id"`
	ClusterRegion   string    `json:"cluster_region"`
	DeployName      string    `json:"deploy_name"`
	User            User      `json:"user"`
	Resource        string    `json:"resource"`
	CreateTime      time.Time `json:"create_time"`
	Status          string    `json:"status"`
	TotalTimeInMin  int       `json:"total_time_in_min"`
	TotalFeeInCents int       `json:"total_fee_in_cents"`
	SvcName         string    `json:"svc_name"` // service name of the deployment, used for inference endpoint
}

type VXPU struct {
	ID           string `json:"id"`
	Index        int    `json:"index"`
	Mem          int64  `json:"mem"` // total mem in MB
	Parallel     int64  `json:"parallel"`
	Core         int64  `json:"core"`
	Type         string `json:"type"`          // e.g., NVIDIA
	AllocatedMem int64  `json:"allocated_mem"` // allocated mem in MB
}

type ProcessInfo struct {
	PodName      string `json:"pod_name"`
	DeployID     string `json:"deploy_id"`
	SvcName      string `json:"svc_name"`
	VXPUs        []VXPU `json:"vxpus"`
	WorkflowName string `json:"workflow_name"`
	ClusterNode  string `json:"cluster_node"`
}

type MIGResource struct {
	Capacity    int64 `json:"capacity"`
	Allocatable int64 `json:"allocatable"`
	Requests    int64 `json:"requests"`
	Limits      int64 `json:"limits"`
}

type NodeHardware struct {
	TotalCPU         float64 `json:"total_cpu"`
	AvailableCPU     float64 `json:"available_cpu"`
	TotalMem         float32 `json:"total_mem"`     //in GB
	AvailableMem     float32 `json:"available_mem"` //in GB
	XPUModel         string  `json:"xpu_model"`
	TotalXPU         int64   `json:"total_xpu"`
	AvailableXPU     int64   `json:"available_xpu"`
	GPUVendor        string  `json:"gpu_vendor"`
	XPUCapacityLabel string  `json:"xpu_capacity_label"`
	ReservedXPU      int64   `json:"reserved_xpu"`
	XPUMem           string  `json:"xpu_mem"`

	VXPUs            []VXPU `json:"vxpus"`              // virtual XPU, e.g., vGPU, vTPU, etc.
	TotalVXPU        int64  `json:"total_vxpu"`         // total vxpu num
	UsedVXPUNum      int64  `json:"used_vxpu_num"`      // used vxpu num
	TotalVXPUMem     int64  `json:"total_vxpu_mem"`     // total mem in MB
	AvailableVXPUMem int64  `json:"available_vxpu_mem"` // available mem in MB
	XPUType          string `json:"xpu_type"`

	MIGs map[string]*MIGResource `json:"migs"` // mig resources
}

func (h NodeHardware) HasXPU() bool {
	return h.XPUCapacityLabel != "" || len(h.MIGs) > 0
}

type NodeResourceInfo struct {
	NodeName   string `json:"node_name"`
	NodeStatus string `json:"node_status"`
	NodeHardware
	Processes  []ProcessInfo     `json:"processes"` // pods running on the node
	Labels     map[string]string `json:"labels"`    // labels of the node
	EnableVXPU bool              `json:"enable_vxpu"`
	UpdateAt   int64             `json:"update_at"`
	// Unschedulable reports that an admin disabled scheduling to this node
	// (cluster_nodes.schedulable = false). It is populated server-side from
	// the DB; runners never set it, so the zero value in heartbeat payloads
	// keeps nodes schedulable.
	Unschedulable bool `json:"unschedulable,omitempty"`
}

func (n NodeResourceInfo) HasXPU() bool {
	return n.NodeHardware.HasXPU() || n.EnableVXPU
}

type UpdateClusterResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type GPUModel struct {
	TypeLabel     string `json:"type_label"`
	CapacityLabel string `json:"capacity_label"`
	MemLabel      string `json:"mem_label"`
	XPUType       string `json:"xpu_type"`
}

type ClusterStatus string

const (
	ClusterStatusRunning     ClusterStatus = "Running"
	ClusterStatusUnavailable ClusterStatus = "Unavailable"
)

// NodeStatus represents the status of a cluster node
type NodeStatus string

const (
	NodeStatusOffline NodeStatus = "Offline"
)

type ClusterMode string

const (
	DefaultClusterCongfig             = "config"
	ConnectModeInCluster  ClusterMode = "incluster"  // InCluster RBAC Connect Mode
	ConnectModeKubeConfig ClusterMode = "kubeconfig" // KubeConfig Connect Mode
)

// ResourceStatus indicates how the resource availability result was calculated.
type ResourceStatus string

const (
	// StatusClusterWide signifies that the result was calculated by scanning the entire cluster (requires ClusterRole).
	StatusClusterWide ResourceStatus = "ClusterWide"
	// StatusNamespaceQuota signifies that the result was determined from a namespace-specific ResourceQuota.
	StatusNamespaceQuota ResourceStatus = "NamespaceQuota"
	// StatusUncertain signifies that resource availability could not be determined
	//
	// (e.g., insufficient permissions and no fallback Quota).
	StatusUncertain ResourceStatus = "Uncertain"
)

// ResourceAvailable
type ResourceAvailable struct {
	Status          ResourceStatus   `json:"status"`
	AvailableCPU    float64          `json:"available_cpu"`
	AvailableMemory float32          `json:"available_memory"`
	AvailableXPU    map[string]int64 `json:"available_xpu"`
}

type EndpointReq struct {
	ClusterID string
	Target    string
	Host      string
	Endpoint  string
	SvcName   string
}

type HAMIGPU struct {
	ID      string `json:"id"`
	Index   *int   `json:"index"`
	Count   int    `json:"count"`
	DevMem  int    `json:"devmem"`
	DevCore int    `json:"devcore"`
	Type    string `json:"type"`
	Numa    *int   `json:"numa"`
	Mode    string `json:"mode"`
	Health  bool   `json:"health"`
}

type UpdateClusterNodeReq struct {
	ID         int64 `json:"id"`
	EnableVXPU bool  `json:"enable_vxpu"`
}

type UpdateNodeLabelReq struct {
	ReservedBy string `json:"reserved_by"`
	Exclusive  bool   `json:"exclusive"`
}

type NodeLabel struct {
	ClusterID  string `json:"cluster_id"`
	NodeName   string `json:"node_name"`
	ReservedBy string `json:"reserved_by"`
	Exclusive  bool   `json:"exclusive"`
}

type SetNodeAccessModeReq struct {
	NodeID    int64  `json:"-"`
	Namespace string `json:"-"`
	Exclusive bool   `json:"exclusive"`
}

type CheckExclusiveReq struct {
	ClusterID string
	Namespace string
	Hardware  HardWare
}

type CheckExclusiveResp struct {
	NodeAffinity  *corev1.NodeAffinity
	Tolerations   []Toleration
	UsedExclusive bool
}

type ExclusiveOwner struct {
	Namespace string `json:"namespace"`
	Type      string `json:"type"`
	UserID    int64  `json:"user_id"`
	UserName  string `json:"user_name"`
	UpdatedAt int64  `json:"updated_at"`
}

type XPULabelResult struct {
	CapacityLabel string   `json:"capacity_label"`
	TypeLabel     string   `json:"type_label"`
	MemLabels     []string `json:"mem_labels"`
	XPUType       string   `json:"xpu_type"`
}
