package types

import "time"

const (
	LocalModelFilterReasonMissingArchitecture = "missing_architecture"
	LocalModelFilterReasonMissingParams       = "missing_params"
	LocalModelFilterReasonMissingSize         = "missing_size"
	LocalModelFilterReasonMissingMemory       = "missing_memory"
	LocalModelFilterReasonDualFormat          = "dual_format"
	LocalModelFilterReasonGGUFMetadataMissing = "gguf_metadata_missing"
	LocalModelFilterDefaultPer                = 20
	LocalModelFilterMaxPer                    = 50
	LocalModelFilterMaxOffset                 = 2000
	LocalModelFilterMaxTags                   = 8
	LocalModelFilterMaxTaskAliases            = 32
	LocalModelFilterMaxVocabulary             = 64
	LocalModelFilterMaxArchitectures          = 512
	LocalModelFilterMaxExcludePaths           = 250
	LocalModelFilterMaxExcludePathLength      = 512
	LocalModelFilterMaxVocabularyItemLength   = 64
	LocalModelFilterMaxBoostOrgs              = 16
	LocalModelFilterMaxGPUs                   = 16
	LocalModelFilterMaxDiskMultiplier         = 64
	LocalModelFilterMaxDiskBytes              = int64(1) << 50 // 1 PiB
	LocalModelFilterMaxMemoryBytes            = int64(64) << 40
	LocalModelFilterCandidateLimit            = 50
	LocalModelFilterCandidateBranchLimit      = LocalModelFilterCandidateLimit + 1
	LocalModelFilterCandidateDescriptionRunes = 200
	LocalModelFilterDefaultDiskMultiplier     = 2
	LocalModelFilterDefaultSort               = "trending"
	LocalModelFilterGiB                       = int64(1) << 30
	LocalModelFilterParamsBytesPerBillion     = 2e9
	LocalModelFilterSupportedTaskText         = "text-generation"
	LocalModelFilterSupportedTaskImage        = "text-to-image"
	LocalModelFilterSupportedTaskImageToImage = "image-to-image"
	LocalModelFilterSupportedTaskASR          = "automatic-speech-recognition"
	LocalModelFilterSupportedTaskTTS          = "text-to-speech"
	LocalModelFilterSupportedTaskImageToVideo = "image-to-video"
	LocalModelFilterSupportedTaskTextToVideo  = "text-to-video"
	LocalModelFilterSupportedTaskVideoText    = "video-text-to-text"
)

// LocalModelFilterRequest is the POST /models/local_filter body.
type LocalModelFilterRequest struct {
	ClusterSkipHardware bool                         `json:"cluster_skip_hardware"`
	Hardware            LocalModelFilterHardware     `json:"hardware"`
	Capabilities        LocalModelFilterCapabilities `json:"capabilities"`
	Filters             LocalModelFilterOptions      `json:"filters"`
	ExcludePaths        []string                     `json:"exclude_paths"`
	Boost               LocalModelFilterBoost        `json:"boost"`
	Page                int                          `json:"page"`
	Per                 int                          `json:"per"`
}

type LocalModelFilterHardware struct {
	OS            string                `json:"os"`
	Arch          string                `json:"arch"`
	FreeDiskBytes int64                 `json:"free_disk_bytes"`
	RAMBytes      int64                 `json:"ram_bytes"`
	GPUs          []LocalModelFilterGPU `json:"gpus"`
}

type LocalModelFilterGPU struct {
	Vendor       string `json:"vendor"`
	VRAMBytes    int64  `json:"vram_bytes"`
	SharedMemory bool   `json:"shared_memory"`
}

// LocalModelFilterCapabilities describes what the caller can run. Vocabulary
// values (formats, tasks, substrings, aliases) are supplied per request; the
// csghub-lite repository is the source of truth and the server does not pin a
// version, so unknown values are rejected with 400 and the client falls back.
type LocalModelFilterCapabilities struct {
	Formats                         []string                `json:"formats"`
	NativeFormats                   []string                `json:"native_formats"`
	Tasks                           []string                `json:"tasks"`
	Convert                         LocalModelFilterConvert `json:"convert"`
	TaskAliases                     map[string]string       `json:"task_aliases"`
	ImagePipelineSubstrings         []string                `json:"image_pipeline_substrings"`
	ImageClassFallbackSubstrings    []string                `json:"image_class_fallback_substrings"`
	ImageUnsupportedClassSubstrings []string                `json:"image_unsupported_class_substrings"`
	ASRNameFamilies                 []string                `json:"asr_name_families"`
	ASRArchSubstrings               []string                `json:"asr_arch_substrings"`
	TTSNameFamilies                 []string                `json:"tts_name_families"`
	TTSNameTokens                   []string                `json:"tts_name_tokens"`
	TTSTaskArchSubstrings           []string                `json:"tts_task_arch_substrings"`
	TTSBackendArchSubstrings        []string                `json:"tts_backend_arch_substrings"`
	TTSBackendNameSubstrings        []string                `json:"tts_backend_name_substrings"`
	DiffusionGGUFArchitectures      []string                `json:"diffusion_gguf_architectures"`
	AllowEmptyImageClass            *bool                   `json:"allow_empty_image_class"`
	UnsupportedFormatTags           []string                `json:"unsupported_format_tags"`
	UnsupportedRuntimeTags          []string                `json:"unsupported_runtime_tags"`
	QuantSubstrings                 []string                `json:"quant_substrings"`
	QuantTokens                     []string                `json:"quant_tokens"`
	GGUFNonTextKeywords             []string                `json:"gguf_non_text_keywords"`
}

type LocalModelFilterConvert struct {
	Enabled        *bool    `json:"enabled"`
	Architectures  []string `json:"architectures"`
	DiskMultiplier int      `json:"disk_multiplier"`
}

type LocalModelFilterOptions struct {
	Search         string   `json:"search"`
	Sort           string   `json:"sort"`
	Tags           []TagReq `json:"tags"`
	ModelParamsMin *float64 `json:"model_params_min"`
	ModelParamsMax *float64 `json:"model_params_max"`
}

type LocalModelFilterBoost struct {
	Orgs []string `json:"orgs"`
}

// LocalModelFilterCriteria is the normalized, immutable input used by the store.
// Tag ids are resolved by the store; request strings stay here only as values.
type LocalModelFilterCriteria struct {
	ClusterSkipHardware bool
	HardwareApplied     bool

	DiskFreeBytes    int64
	MaxMemoryBytes   int64
	MaxDownloadBytes int64
	ParamsCap        float64
	DiskMultiplier   int

	Formats                         []string
	NativeFormats                   []string
	Tasks                           []string
	ConvertEnabled                  bool
	ConvertArchitectures            []string
	TaskAliases                     map[string]string
	ImagePipelineSubstrings         []string
	ImageClassFallbackSubstrings    []string
	ImageUnsupportedClassSubstrings []string
	ASRNameFamilies                 []string
	ASRArchSubstrings               []string
	TTSNameFamilies                 []string
	TTSNameTokens                   []string
	TTSTaskArchSubstrings           []string
	TTSBackendArchSubstrings        []string
	TTSBackendNameSubstrings        []string
	DiffusionGGUFArchitectures      []string
	AllowEmptyImageClass            bool
	UnsupportedFormatTags           []string
	UnsupportedRuntimeTags          []string
	QuantSubstrings                 []string
	QuantTokens                     []string
	GGUFNonTextKeywords             []string
	ModelParamsMin                  *float64
	ModelParamsMax                  *float64
	// BoostOrgs lists repository namespaces that sort first. It only affects
	// ordering, never filtering or the count. The component fills it from
	// boost.orgs.
	BoostOrgs []string

	// TagIDs is resolved once by the store before building SQL. It is not part
	// of the request contract.
	TagIDs *LocalModelFilterTagIDs
}

// LocalModelFilterTagIDs is the resolved tag-id set used by the SQL builder.
type LocalModelFilterTagIDs struct {
	GGUF                 []int64
	Safetensors          []int64
	PyTorch              []int64
	AnyGGUF              []int64
	Native               []int64
	UnsupportedFramework []int64
	UnsupportedRuntime   []int64
	RouteTags            map[string][]int64
}

type LocalModelFilterResponse struct {
	Data []*Model `json:"data"`
	// TotalConfirmed is exact only when TotalExact is true; otherwise it is a
	// lower bound for the confirmed page.
	TotalConfirmed      int                         `json:"total_confirmed"`
	TotalExact          bool                        `json:"total_exact"`
	HasMore             bool                        `json:"has_more"`
	LocalCheck          []LocalModelFilterCandidate `json:"local_check"`
	LocalCheckTruncated bool                        `json:"local_check_truncated"`
	LocalCheckTimeout   bool                        `json:"local_check_timeout"`
	LocalCheckExhausted bool                        `json:"local_check_exhausted"`
	CandidatesQueried   bool                        `json:"candidates_queried"`
	PageLimitExceeded   bool                        `json:"page_limit_exceeded"`
	QueryTimeout        bool                        `json:"query_timeout"`
	Applied             LocalModelFilterApplied     `json:"applied"`
}

type LocalModelFilterApplied struct {
	DiskFreeBytes      int64   `json:"disk_free_bytes"`
	MaxDownloadBytes   int64   `json:"max_download_bytes"`
	DiskMultiplier     int     `json:"disk_multiplier"`
	MaxMemoryBytes     int64   `json:"max_memory_bytes"`
	ParamsCap          float64 `json:"params_cap"`
	ParamsMaxEffective float64 `json:"params_max_effective"`
	HardwareApplied    bool    `json:"hardware_applied"`
}

type LocalModelFilterCandidate struct {
	Model  *LocalModelFilterCandidateModel `json:"model"`
	Reason string                          `json:"reason"`
}

// LocalModelFilterCandidateModel is the trimmed model object returned in
// local_check. It intentionally omits clone URLs and quantizations.
type LocalModelFilterCandidateModel struct {
	ID            int64                               `json:"id"`
	Name          string                              `json:"name"`
	Nickname      string                              `json:"nickname"`
	Description   string                              `json:"description"`
	Path          string                              `json:"path"`
	RepositoryID  int64                               `json:"repository_id"`
	Repository    LocalModelFilterCandidateRepository `json:"repository"`
	DefaultBranch string                              `json:"default_branch"`
	Source        RepositorySource                    `json:"source"`
	Tags          []RepoTag                           `json:"tags,omitempty"`
	License       string                              `json:"license"`
	Private       bool                                `json:"private"`
	RepoSize      int64                               `json:"repo_size,omitempty"`
	Downloads     int64                               `json:"downloads"`
	Likes         int64                               `json:"likes"`
	UpdatedAt     time.Time                           `json:"updated_at"`
	CreatedAt     time.Time                           `json:"created_at"`
	LibraryName   string                              `json:"library_name,omitempty"`
	Metadata      *LocalModelFilterCandidateMetadata  `json:"metadata,omitempty"`
}

// LocalModelFilterCandidateRepository keeps the repository fields a card needs and
// deliberately drops http_clone_url / ssh_clone_url.
type LocalModelFilterCandidateRepository struct {
	ID            int64            `json:"id"`
	Path          string           `json:"path"`
	Name          string           `json:"name"`
	Nickname      string           `json:"nickname"`
	DefaultBranch string           `json:"default_branch"`
	Source        RepositorySource `json:"source"`
	Private       bool             `json:"private"`
	License       string           `json:"license"`
	Downloads     int64            `json:"downloads"`
	Likes         int64            `json:"likes"`
	UpdatedAt     time.Time        `json:"updated_at"`
	CreatedAt     time.Time        `json:"created_at"`
}

// LocalModelFilterCandidateMetadata carries only the fields the client needs to
// re-run its local support decision. A nil object means "no metadata row".
type LocalModelFilterCandidateMetadata struct {
	Architecture     string  `json:"architecture"`
	ClassName        string  `json:"class_name"`
	ModelParams      float32 `json:"model_params"`
	ModelParamsValid *bool   `json:"model_params_valid,omitempty"`
}

// LocalModelFilterCandidateRepo is the candidate query projection. It keeps the
// reason next to the repository so callers do not have to join two collections
// by repository ID, and it avoids exposing the database entity to the component
// contract.
type LocalModelFilterCandidateRepo struct {
	ID            int64
	Path          string
	Name          string
	Nickname      string
	Description   string
	DefaultBranch string
	Source        RepositorySource
	Private       bool
	License       string
	Downloads     int64
	Likes         int64
	UpdatedAt     time.Time
	CreatedAt     time.Time
	Reason        string
}

// LocalModelFilterCandidateResult is the candidate set plus the query state.
// Truncated reports a capped or partially completed query; TimedOut reports
// that the deadline hit before any branch completed.
type LocalModelFilterCandidateResult struct {
	Candidates []LocalModelFilterCandidateRepo
	Truncated  bool
	TimedOut   bool
}
