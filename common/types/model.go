package types

import (
	"encoding/json"
	"time"

	corev1 "k8s.io/api/core/v1"
)

const LFSPrefix = "version https://git-lfs.github.com/spec/v1"

type RepoBranchCommit struct {
	ID string `json:"id"`
}

type CreateModelReq struct {
	BaseModel       string `json:"base_model"`
	ReportURL       string `json:"report_url"`
	MediumRiskCount int    `json:"medium_risk_count"`
	HighRiskCount   int    `json:"high_risk_count"`
	CreateRepoReq
}

type UpdateModelReq struct {
	BaseModel       *string `json:"base_model"`
	ReportURL       *string `json:"report_url"`
	MediumRiskCount *int    `json:"medium_risk_count"`
	HighRiskCount   *int    `json:"high_risk_count"`
	UpdateRepoReq
}

type UpdateRepoReq struct {
	Username  string `json:"-"`
	Namespace string `json:"-"`
	Name      string `json:"-"`
	// The type of the repository
	RepoType RepositoryType `json:"-"`
	// The new display name of the repository
	Nickname *string `json:"nickname" example:"model display name"`
	// The new description for the repository
	Description *string `json:"description"`
	// The new visibility of the repository
	Private          *bool             `json:"private" example:"false"`
	Admin            string            `json:"-"`
	XnetEnabled      *bool             `json:"xnet_enabled"`
	DefaultBranch    *string           `json:"default_branch"`
	ComplianceStatus *ComplianceStatus `json:"compliance_status" binding:"omitempty,oneof=compliant pending_review non_compliant"`
}

// make sure UpdateModelReq implements SensitiveRequest interface
var _ SensitiveRequestV2 = (*UpdateRepoReq)(nil)

func (c *UpdateRepoReq) GetSensitiveFields() []SensitiveField {
	var fields []SensitiveField
	if c.Nickname != nil {
		fields = append(fields, SensitiveField{
			Name: "nickname",
			Value: func() string {
				return *c.Nickname
			},
			Scenario: "nickname_detection",
		})
	}
	if c.Description != nil {
		fields = append(fields, SensitiveField{
			Name: "description",
			Value: func() string {
				return *c.Description
			},
			Scenario: "comment_detection",
		})
	}
	return fields
}

type UpdateDownloadsReq struct {
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	ReqDate    string `json:"date"`
	Date       time.Time
	CloneCount int64 `json:"download_count"`
	RepoType   RepositoryType
}

type ModelPredictReq struct {
	Namespace   string `json:"-"`
	Name        string `json:"-"`
	Input       string `json:"input"`
	Version     string `json:"version"`
	CurrentUser string `json:"current_user"`
}

type ModelPredictResp struct {
	Content string `json:"content"`
	// TODO:add metrics like tokens, latency etc
}

type CreateRepoReq struct {
	Username string `json:"-"`
	// The namespace of the repository, which can be a user or an organization
	Namespace string `json:"namespace" example:"user_or_org_name"`
	// The name of the repository
	Name string `json:"name" example:"model_name_1"`
	// The display name of the repository
	Nickname string `json:"nickname" example:"model display name"`
	// A description for the repository
	Description string `json:"description" binding:"lt=1000"`
	// Whether the repository is private
	Private bool `json:"private"`
	// PendingPublish is set only by internal synchronization callers, never by repository creation JSON.
	PendingPublish bool `json:"-"`
	// The license for the repository
	License string `json:"license" example:"MIT" binding:"lt=100"`
	Readme  string `json:"-"`
	// The default branch of the repository
	DefaultBranch string `json:"default_branch" example:"main"`
	// The type of the repository
	RepoType RepositoryType `json:"type"`
	// Admin user
	Admin string `json:"admin"`
	// Tool count
	ToolCount int `json:"tool_count"`
	// Star count
	StarCount int `json:"star_count"`
	// Files to commit
	CommitFiles []CommitFile `json:"commit_files"`
}

// make sure CreateRepoReq implements SensitiveRequest
var _ SensitiveRequestV2 = (*CreateRepoReq)(nil)

func (c *CreateRepoReq) GetSensitiveFields() []SensitiveField {
	return []SensitiveField{
		{
			Name: "description",
			Value: func() string {
				return c.Description
			},
			Scenario: "comment_detection",
		},
		{
			Name: "name",
			Value: func() string {
				return c.Name
			},
			Scenario: "nickname_detection",
		},
		{
			Name: "nickname",
			Value: func() string {
				return c.Nickname
			},
			Scenario: "nickname_detection",
		},
	}
}

type DeleteRepoReq struct {
	Username  string         `json:"username" example:"creator_user_name"`
	Namespace string         `json:"namespace" example:"user_or_org_name"`
	Name      string         `json:"name" example:"model_name_1"`
	RepoType  RepositoryType `json:"-"`
}

type Relations struct {
	Models   []*Model     `json:"models,omitempty"`
	Datasets []*Dataset   `json:"datasets,omitempty"`
	Codes    []*Code      `json:"codes,omitempty"`
	Spaces   []*Space     `json:"spaces,omitempty"`
	Prompts  []*PromptRes `json:"prompts,omitempty"`
}

type Model struct {
	ID            int64      `json:"id,omitempty"`
	Name          string     `json:"name"`
	Nickname      string     `json:"nickname"`
	Description   string     `json:"description"`
	Likes         int64      `json:"likes"`
	Downloads     int64      `json:"downloads"`
	Path          string     `json:"path"`
	RepositoryID  int64      `json:"repository_id"`
	Private       bool       `json:"private"`
	User          *User      `json:"user,omitempty"`
	Tags          []RepoTag  `json:"tags,omitempty"`
	Readme        string     `json:"readme"`
	Repository    Repository `json:"repository"`
	DefaultBranch string     `json:"default_branch"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	// widget UI style: generation,chat
	WidgetType ModelWidgetType `json:"widget_type" example:"generation"`
	// url to interact with the model
	Status                  string                  `json:"status" example:"RUNNING"`
	UserLikes               bool                    `json:"user_likes"`
	Source                  RepositorySource        `json:"source"`
	SyncStatus              RepositorySyncStatus    `json:"sync_status"`
	EnableInference         bool                    `json:"enable_inference"`
	EnableFinetune          bool                    `json:"enable_finetune"`
	EnableEvaluation        bool                    `json:"enable_evaluation"`
	DisableInferenceReason  string                  `json:"disable_inference_reason" i18n:"model.disable_inference_reason"`
	DisableFinetuneReason   string                  `json:"disable_finetune_reason" i18n:"model.disable_finetune_reason"`
	DisableEvaluationReason string                  `json:"disable_evaluation_reason" i18n:"model.disable_evaluation_reason"`
	BaseModel               string                  `json:"base_model"`
	License                 string                  `json:"license"`
	ComplianceStatus        ComplianceStatus        `json:"compliance_status"`
	CommercialPermission    CommercialPermission    `json:"commercial_permission"`
	CanWrite                bool                    `json:"can_write"`
	CanRead                 bool                    `json:"can_read"`
	CanAdmin                bool                    `json:"can_admin"`
	IsOrganization          bool                    `json:"is_organization"`
	Namespace               *Namespace              `json:"namespace"`
	RecomOpWeight           int                     `json:"recom_op_weight,omitempty"`
	Scores                  []WeightScore           `json:"scores"`
	SensitiveCheckStatus    string                  `json:"sensitive_check_status"`
	MirrorLastUpdatedAt     time.Time               `json:"mirror_last_updated_at"`
	Metadata                Metadata                `json:"metadata"`
	ReportURL               string                  `json:"report_url"`
	MediumRiskCount         int                     `json:"medium_risk_count"`
	HighRiskCount           int                     `json:"high_risk_count"`
	URL                     string                  `json:"url"`
	MirrorTaskStatus        MirrorTaskStatus        `json:"mirror_task_status"`
	XnetEnabled             bool                    `json:"xnet_enabled"`
	XnetMigrationStatus     XnetMigrationTaskStatus `json:"xnet_migration_status"`
	XnetMigrationProgress   int                     `json:"xnet_migration_progress"`
	ArchAllowed             bool                    `json:"arch_allowed"`
	RepoSize                int64                   `json:"repo_size,omitempty"`
	MultiSource
}

type SDKModelInfo struct {
	ID     string `json:"id"`
	Author string `json:"author,omitempty"`
	// last commit sha
	Sha              string                 `json:"sha,omitempty"`
	CreatedAt        time.Time              `json:"created_at,omitempty"`
	LastModified     time.Time              `json:"last_modified,omitempty"`
	Private          bool                   `json:"private"`
	Disabled         bool                   `json:"disabled,omitempty"`
	Gated            interface{}            `json:"gated,omitempty"` // "auto", "manual", or false
	Downloads        int                    `json:"downloads"`
	Likes            int                    `json:"likes"`
	LibraryName      string                 `json:"library_name,omitempty"`
	Tags             []string               `json:"tags"`
	PipelineTag      string                 `json:"pipeline_tag,omitempty"`
	MaskToken        string                 `json:"mask_token,omitempty"`
	WidgetData       interface{}            `json:"widget_data,omitempty"`       // Type Any
	ModelIndex       map[string]interface{} `json:"model_index,omitempty"`       // Dict
	Config           map[string]interface{} `json:"config,omitempty"`            // Dict
	TransformersInfo interface{}            `json:"transformers_info,omitempty"` // TransformersInfo
	CardData         interface{}            `json:"card_data,omitempty"`         // ModelCardData
	Siblings         []SDKFile              `json:"siblings"`
	Spaces           []string               `json:"spaces,omitempty"`
	SafeTensors      interface{}            `json:"safetensors,omitempty"` // SafeTensorsInfo
}

type ModelWidgetType string

const (
	ModelWidgetTypeGeneration ModelWidgetType = "generation"
	ModelWidgetTypeChat       ModelWidgetType = "chat"
)

type ModelType string

const (
	GGUF         ModelType = "gguf"
	Safetensors  ModelType = "safetensors"
	PaddleStatic ModelType = "paddle_static"
	Unknown      ModelType = "unknown"
)

const (
	GGUFEntryPoint = "GGUF_ENTRY_POINT"
)

type ModelRunReq struct {
	DeployName         string `json:"deploy_name"`
	ClusterID          string `json:"cluster_id"`
	Env                string `json:"env"`
	ResourceID         int64  `json:"resource_id"`
	RuntimeFrameworkID int64  `json:"runtime_framework_id"`
	MinReplica         int    `json:"min_replica"`
	MaxReplica         int    `json:"max_replica"`
	Revision           string `json:"revision"`
	SecureLevel        int    `json:"secure_level" validate:"omitempty,oneof=1 2"`
	OrderDetailID      int64  `json:"order_detail_id"`
	Entrypoint         string `json:"entrypoint"` // model file name for gguf model
	EngineArgs         string `json:"engine_args"`
	Agent              string `json:"agent"`
	// EnablePD enables PD (Prefill-Decode) disaggregation inference architecture.
	// When true, the system checks the model metadata for PD recommendation,
	// validates hardware resources, and splits resources between prefill and decode.
	EnablePD bool `json:"enable_pd"`
	// PD is the client-provided PD (Prefill-Decode) disaggregation configuration.
	// When EnablePD is true, the client sends TP/DP/EP/PodsSize for prefill and decode
	// roles. The server validates the config against available hardware resources
	// instead of deriving it from PDRecommendation.
	PD *PDConfig `json:"pd,omitempty"`
	// OwnerNamespace is optional. If set, the inference is created under this namespace (user or org) for billing and listing; path {namespace} remains the model's owner.
	OwnerNamespace string `json:"owner_namespace,omitempty"`
}

var _ SensitiveRequestV2 = (*ModelRunReq)(nil)

func (c *ModelRunReq) GetSensitiveFields() []SensitiveField {
	return []SensitiveField{
		{
			Name: "deploy_name",
			Value: func() string {
				return c.DeployName
			},
			Scenario: "nickname_detection",
		},
	}
}

type InstanceRunReq struct {
	DeployName         string `json:"deploy_name"`
	ClusterID          string `json:"cluster_id"`
	ResourceID         int64  `json:"resource_id"`
	RuntimeFrameworkID int64  `json:"runtime_framework_id"`
	Revision           string `json:"revision"`
	OrderDetailID      int64  `json:"order_detail_id"`
	EngineArgs         string `json:"engine_args"`
	// EnablePD enables PD (Prefill-Decode) disaggregation inference architecture.
	// When true, the system checks the model metadata for PD recommendation,
	// validates hardware resources, and splits resources between prefill and decode.
	EnablePD bool `json:"enable_pd"`
	// PD is the client-provided PD (Prefill-Decode) disaggregation configuration.
	// When EnablePD is true, the client sends TP/DP/EP/PodsSize for prefill and decode
	// roles. The server validates the config against available hardware resources
	// instead of deriving it from PDRecommendation.
	PD *PDConfig `json:"pd,omitempty"`
	// OwnerNamespace is optional. If set, the finetune is created under this namespace (user or org); path {namespace} remains the model's owner.
	OwnerNamespace string `json:"owner_namespace,omitempty"`
}

var _ SensitiveRequestV2 = (*InstanceRunReq)(nil)

func (c *InstanceRunReq) GetSensitiveFields() []SensitiveField {
	return []SensitiveField{
		{
			Name: "deploy_name",
			Value: func() string {
				return c.DeployName
			},
			Scenario: "nickname_detection",
		},
	}
}

type ModelUpdateRequest struct {
	MinReplica   int                  `json:"min_replica"` // min replica of instance/pod
	MaxReplica   int                  `json:"max_replica"` // max replica of instance/pod
	Hardware     HardWare             `json:"hardware"`    // resource requirements
	ImageID      string               `json:"image_id" binding:"required"`
	Env          map[string]string    `json:"env"` // runtime env variables
	ClusterID    string               `json:"cluster_id"`
	SvcName      string               `json:"svc_name"`
	Nodes        []Node               `json:"nodes"`
	NodeAffinity *corev1.NodeAffinity `json:"node_affinity,omitempty"`
	Tolerations  []Toleration         `json:"tolerations,omitempty"`
}

type ModelUpdateResponse struct {
	DeployID int64  `json:"deploy_id"`
	Code     int    `json:"code"`
	Message  string `json:"message"`
}

type ModelStatusEventData struct {
	Status  string     `json:"status"`
	Details []Instance `json:"details"`
	Message string     `json:"message"`
	Reason  string     `json:"reason"`
}

const (
	SpaceType            = iota // space
	InferenceType        = 1    // inference endpoint
	FinetuneType         = 2    // finetune
	ServerlessType       = 3    // serverless
	EvaluationType       = 4    // evaluation
	NotebookType         = 5    // notebook
	JobType              = 6    // job
	SandboxType          = 7    // sandbox (persistent)
	SandboxEphemeralType = 8    // sandbox (ephemeral)
	UnknownType          = -1   // unknown case
)

// IsSandboxType reports whether the deploy type is a sandbox (persistent or ephemeral).
func IsSandboxType(t int) bool {
	return t == SandboxType || t == SandboxEphemeralType
}

// DeployAccessMode distinguishes view access from operate access
// (start/stop/delete/public switch) on a deploy instance.
type DeployAccessMode string

const (
	// DeployAccessRead allows viewing deploy detail, status and logs.
	DeployAccessRead DeployAccessMode = "read"
	// DeployAccessOperate allows operating the deploy instance.
	DeployAccessOperate DeployAccessMode = "operate"
)

type DeployActReq struct {
	RepoType     RepositoryType `json:"repo_type"`
	Namespace    string         `json:"namespace"`
	Name         string         `json:"name"`
	CurrentUser  string         `json:"current_user"`
	DeployID     int64          `json:"deploy_id"`
	DeployType   int            `json:"deploy_type"`
	InstanceName string         `json:"instance_name"`
	Since        string         `json:"since,omitempty"`
	Limit        int            `json:"limit,omitempty"`
	CommitID     string         `json:"commit_id"`
	IPAddress    string         `json:"-"`
	AuthType     string         `json:"-"`
	Force        bool           `json:"-"`
}

type DeployUpdateReq struct {
	DeployName         *string `json:"deploy_name"`
	ClusterID          *string `json:"cluster_id"`
	Env                *string `json:"env"`
	ResourceID         *int64  `json:"resource_id"`
	RuntimeFrameworkID *int64  `json:"runtime_framework_id"`
	MinReplica         *int    `json:"min_replica" validate:"min=0"`
	MaxReplica         *int    `json:"max_replica" validate:"min=1,gtefield=MinReplica"`
	Revision           *string `json:"revision"`
	SecureLevel        *int    `json:"secure_level" validate:"omitempty,oneof=1 2"`
	Entrypoint         *string `json:"entrypoint"`
	Variables          *string `json:"variables"`
	EngineArgs         *string `json:"engine_args"`
	DeployExtend
}

type RelationModels struct {
	Models      []string `json:"models"`
	Namespace   string   `json:"-"`
	Name        string   `json:"-"`
	CurrentUser string   `json:"-"`
}

type RelationDatasets struct {
	Datasets    []string `json:"datasets"`
	Namespace   string   `json:"-"`
	Name        string   `json:"-"`
	CurrentUser string   `json:"-"`
}

type RelationModel struct {
	Model       string `json:"model"`
	Namespace   string `json:"-"`
	Name        string `json:"-"`
	CurrentUser string `json:"-"`
}

type RelationDataset struct {
	Dataset     string `json:"dataset"`
	Namespace   string `json:"-"`
	Name        string `json:"-"`
	CurrentUser string `json:"-"`
}

type ModelInfo struct {
	TotalParams int64 `json:"total_params"`
	// 1b, 7b, 13b
	ParamsBillions float32 `json:"params_billions"`
	ParamsValid    bool    `json:"-"`
	//fp16, fp32, int8
	TensorType      string  `json:"tensor_type"`
	MiniGPUMemoryGB float32 `json:"mini_gpu_memory_gb"`
	//the gpu memory for finetuning on a mini GPU
	MiniGPUFinetuneGB float32 `json:"mini_gpu_finetune_gb"`
	ModelWeightsGB    float32 `json:"model_weights_gb"`
	//qwen2
	ModelType string `json:"model_type"`
	//the model's self-declared name from its native config, e.g. PP-OCRv6_medium_rec
	ModelName string `json:"model_name"`
	//Qwen2ForCausalLM
	Architecture      string         `json:"architecture"`
	ClassName         string         `json:"class_name"`
	Quantizations     []Quantization `json:"quantizations"`
	ContextSize       int            `json:"-"`
	BatchSize         int            `json:"-"`
	HiddenSize        int            `json:"-"`
	NumHiddenLayers   int            `json:"-"`
	BytesPerParam     int            `json:"-"`
	NumAttentionHeads int            `json:"-"`
	// MoE expert fields parsed from config.json
	TotalExperts  int `json:"total_experts"`
	ActiveExperts int `json:"active_experts"`
	// Multi-token prediction capability detected from config.json plus the
	// safetensors index (see HasMTPWeights). NumNextNPredictLayers mirrors the
	// config declaration (0 when absent, e.g. community "-mtp" checkpoints).
	HasMTPWeights         bool `json:"has_mtp_weights"`
	NumNextNPredictLayers int  `json:"num_nextn_predict_layers"`
}
type Quantization struct {
	VERSION         string  `json:"version"`
	TYPE            string  `json:"type"`
	MiniGPUMemoryGB float32 `json:"mini_gpu_memory_gb"`
}

// Quantizations is the persisted quantizations list of a model. Legacy rows
// may hold a non-array JSON value left by an older importer; decoding such a
// row must not fail the whole query, so malformed values decode to an empty
// list instead.
type Quantizations []Quantization

func (q *Quantizations) UnmarshalJSON(data []byte) error {
	var items []Quantization
	if err := json.Unmarshal(data, &items); err != nil {
		*q = nil
		return nil
	}
	*q = items
	return nil
}

type ModelConfig struct {
	Architectures     []string `json:"architectures"`
	ModelType         string   `json:"model_type"`
	NumHiddenLayers   int      `json:"num_hidden_layers"`
	HiddenSize        int      `json:"hidden_size"`
	NumAttentionHeads int      `json:"num_attention_heads"`
	TorchDtype        string   `json:"torch_dtype"`

	Quantization       json.RawMessage `json:"quantization,omitempty"`
	QuantizationConfig json.RawMessage `json:"quantization_config,omitempty"`
	// MoE expert fields parsed from config.json.
	// Different model families use different field names for the same concept,
	// so we capture all industry-standard variants.
	// NRoutedExperts is used by DeepSeek-style models for total routed experts.
	NRoutedExperts int `json:"n_routed_experts,omitempty"`
	// NumExperts is used by Mixtral/GLM-style models for total experts.
	NumExperts int `json:"num_experts,omitempty"`
	// NumLocalExperts is used by Megatron/NeMo-style models for total local experts.
	NumLocalExperts int `json:"num_local_experts,omitempty"`
	// NumExpertsPerTok is the number of experts activated per token (active experts).
	NumExpertsPerTok int `json:"num_experts_per_tok,omitempty"`
	// NumActivatedExperts is an alternative field name for active experts (used by some models).
	NumActivatedExperts int `json:"num_activated_experts,omitempty"`
	// MTP (multi-token prediction) fields parsed from config.json. DeepSeek/GLM
	// models declare NumNextNPredictLayers at the top level; MiniMax models use
	// the UseMTP/NumMTPModules/MTPTransformerLayers trio, whose presence does
	// NOT guarantee the checkpoint ships MTP weights (see HasMTPWeights).
	NumNextNPredictLayers int  `json:"num_nextn_predict_layers,omitempty"`
	UseMTP                bool `json:"use_mtp,omitempty"`
	NumMTPModules         int  `json:"num_mtp_modules,omitempty"`
	MTPTransformerLayers  int  `json:"mtp_transformer_layers,omitempty"`
	// Qwen3.5 declares MTP layers inside text_config as mtp_num_hidden_layers.
	// The weights use a separate mtp.* namespace (mtp.layers.0.self_attn.* etc.)
	// rather than the DeepSeek model.layers.N.* convention.
	MtpNumHiddenLayers int `json:"mtp_num_hidden_layers,omitempty"`
	// MaxPositionEmbeddings is the model's maximum sequence length. Multimodal
	// models (Qwen-VL/Qwen2.5-VL) often declare it only inside text_config;
	// UnmarshalJSON merges that value to the top level.
	MaxPositionEmbeddings int `json:"max_position_embeddings,omitempty"`
}

type ModelTextConfig struct {
	NumHiddenLayers       int    `json:"num_hidden_layers"`
	HiddenSize            int    `json:"hidden_size"`
	NumAttentionHeads     int    `json:"num_attention_heads"`
	Dtype                 string `json:"dtype"`
	TorchDtype            string `json:"torch_dtype"`
	MtpNumHiddenLayers    int    `json:"mtp_num_hidden_layers,omitempty"`
	MaxPositionEmbeddings int    `json:"max_position_embeddings,omitempty"`
}

func (c *ModelConfig) UnmarshalJSON(data []byte) error {
	type modelConfig ModelConfig
	var cfg struct {
		modelConfig
		TextConfig *ModelTextConfig `json:"text_config"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return err
	}

	*c = ModelConfig(cfg.modelConfig)
	if cfg.TextConfig != nil {
		c.NumHiddenLayers = cfg.TextConfig.NumHiddenLayers
		c.HiddenSize = cfg.TextConfig.HiddenSize
		c.NumAttentionHeads = cfg.TextConfig.NumAttentionHeads
		c.MtpNumHiddenLayers = cfg.TextConfig.MtpNumHiddenLayers
		if c.MaxPositionEmbeddings == 0 {
			c.MaxPositionEmbeddings = cfg.TextConfig.MaxPositionEmbeddings
		}
		if cfg.TextConfig.Dtype != "" {
			c.TorchDtype = cfg.TextConfig.Dtype
		}
		if cfg.TextConfig.TorchDtype != "" {
			c.TorchDtype = cfg.TextConfig.TorchDtype
		}
	}
	return nil
}

// OptimizeEngineArgsReq is the request body for the engine args optimization API.
type OptimizeEngineArgsReq struct {
	RuntimeFrameworkID int64  `json:"runtime_framework_id" binding:"required"`
	ResourceID         int64  `json:"resource_id" binding:"required"`
	EngineArgs         string `json:"engine_args"`
	EnablePD           bool   `json:"enable_pd"`
}

// OptimizeEngineArgs reason values returned when no engine args change.
const (
	OptimizeReasonNoChange       = "no_change"
	OptimizeReasonUnsupportedGPU = "unsupported_gpu"
	OptimizeReasonPDMode         = "pd_mode"
)

// OptimizeEngineArgsResp returns only the parameters whose optimized value
// differs from the user's current input.
type OptimizeEngineArgsResp struct {
	EngineArgs map[string]string `json:"engine_args"`
	// Reason is set only when EngineArgs is empty.
	Reason string `json:"reason,omitempty"`
}

type EngineConfig struct {
	EngineName      string            `json:"engine_name"`
	ContainerPort   int               `json:"container_port"`
	MinVersion      string            `json:"min_version"`
	ModelFormat     string            `json:"model_format"`
	EngineImages    []Image           `json:"engine_images"`
	SupportedArchs  []string          `json:"supported_archs"`
	SupportedModels []string          `json:"supported_models"`
	EngineArgs      []EngineArg       `json:"engine_args"`
	Enabled         int64             `json:"enabled"`
	UpdatedAt       time.Time         `json:"updated_at"`
	Description     string            `json:"description"`
	ToolCallParsers map[string]string `json:"tool_call_parsers,omitempty"`
}

type ComputeType string

const (
	GPU_TYPE     ComputeType = "gpu"
	CPU_TYPE     ComputeType = "cpu"
	Enflame_Type ComputeType = "enflame"
	MLU_TYPE     ComputeType = "mlu"
)

// Image represents an engine image with a specific computing power type
type Image struct {
	ComputeType     ComputeType `json:"compute_type"`
	Image           string      `json:"image"`
	DriverVersion   string      `json:"driver_version"`
	EngineVersion   string      `json:"engine_version"`
	ExtraArchs      []string    `json:"extra_archs"`
	ExtraModels     []string    `json:"extra_models"`
	ExtraEngineArgs []EngineArg `json:"extra_engine_args"`
}

type CreateInferenceVersionReq struct {
	CurrentUser string `json:"-"`
	DeployId    int64  `json:"-"`
	CommitID    string `json:"commit_id"`

	TrafficPercent int `json:"traffic_percent"`
}

type ListInferenceVersionsResp struct {
	Commit         string    `json:"commit"`
	CreateTime     time.Time `json:"create_time"`
	IsReady        bool      `json:"is_ready"`
	TrafficPercent int64     `json:"traffic_percent"`
	RevisionName   string    `json:"revision_name"`
	Message        string    `json:"message"`
	Reason         string    `json:"reason"`
}

type UpdateInferenceVersionTrafficReq struct {
	CommitID       string `json:"commit_id" binding:"required"`
	TrafficPercent int64  `json:"traffic_percent"`
}

// TotalExpertCount returns the total number of routed experts from the config.
// It checks the industry-standard field names: n_routed_experts, num_experts,
// num_local_experts. Returns 0 if none are set (dense model).
func (c *ModelConfig) TotalExpertCount() int {
	if c == nil {
		return 0
	}
	if c.NRoutedExperts > 0 {
		return c.NRoutedExperts
	}
	if c.NumExperts > 0 {
		return c.NumExperts
	}
	if c.NumLocalExperts > 0 {
		return c.NumLocalExperts
	}
	return 0
}

// ActiveExpertCount returns the number of experts activated per token.
// It checks num_experts_per_tok and num_activated_experts. Returns 0 if none are set.
func (c *ModelConfig) ActiveExpertCount() int {
	if c == nil {
		return 0
	}
	if c.NumExpertsPerTok > 0 {
		return c.NumExpertsPerTok
	}
	if c.NumActivatedExperts > 0 {
		return c.NumActivatedExperts
	}
	return 0
}

// IsMoE returns true if the model has routed experts (MoE architecture).
func (c *ModelConfig) IsMoE() bool {
	return c.TotalExpertCount() > 0
}
