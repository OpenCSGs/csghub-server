package types

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/blang/semver/v4"
)

// UpstreamSource identifies the origin of an upstream.
type UpstreamSource string

const (
	UpstreamSourceExternal     UpstreamSource = "external"
	UpstreamSourceCSGHubDeploy UpstreamSource = "csghub"
	UpstreamSourceMixed        UpstreamSource = "mixed"
	// UpstreamSourceLite marks an upstream served by a CSGLite node through
	// the edge tunnel; source_id is the edge_serving_applications.id.
	UpstreamSourceLite UpstreamSource = "lite"
)

// Resource ID format strings for external LLM (model ID) and CSGHub internal (path segment, repo path).
const (
	ExternalLLMResourceFmt = "thirdparty://%s"
	CSGHubResourceFmt      = "csghub://%s/%s"
	// UpstreamCostResourceFmt scopes an upstream procurement-cost SKU
	// (SKUUpstreamCost) to one upstream by its immutable ai_gateway_upstreams.id,
	// so an LLM model rename never orphans cost rows.
	UpstreamCostResourceFmt = "upstream://%d"
)

// Resource ID scheme prefixes, for prefix checks without fmt.
const (
	ExternalLLMResourcePrefix = "thirdparty://"
	CSGHubResourcePrefix      = "csghub://"
)

const upstreamCostResourcePrefix = "upstream://"

// UpstreamCostResourceID builds the account_price resource_id for an upstream
// cost SKU.
func UpstreamCostResourceID(upstreamID int64) string {
	return fmt.Sprintf(UpstreamCostResourceFmt, upstreamID)
}

// ParseUpstreamCostResourceID extracts the upstream id from a resource_id built
// by UpstreamCostResourceID.
func ParseUpstreamCostResourceID(resourceID string) (upstreamID int64, err error) {
	if !strings.HasPrefix(resourceID, upstreamCostResourcePrefix) {
		return 0, fmt.Errorf("invalid upstream cost resource id %q: missing %q prefix", resourceID, upstreamCostResourcePrefix)
	}
	upstreamID, err = strconv.ParseInt(strings.TrimPrefix(resourceID, upstreamCostResourcePrefix), 10, 64)
	if err != nil || upstreamID <= 0 {
		return 0, fmt.Errorf("invalid upstream cost resource id %q: expected 'upstream://{upstream_id}'", resourceID)
	}
	return upstreamID, nil
}

// ModelIDFromResourceID extracts the model identifier carried by a gateway
// billing resource_id:
//   - thirdparty://{model_id} -> {model_id}
//   - csghub://serverless/{repo_path} -> {repo_path}
//   - csghub://inference/{repo_path} -> {repo_path} only when includeInference
//     is true
//
// It returns an empty string for unrecognized, unsupported or incomplete
// resource ids.
func ModelIDFromResourceID(resourceID string, includeInference bool) string {
	switch {
	case strings.HasPrefix(resourceID, ExternalLLMResourcePrefix):
		return strings.TrimPrefix(resourceID, ExternalLLMResourcePrefix)
	case strings.HasPrefix(resourceID, CSGHubResourcePrefix):
		// The type segment and the model segment must both be present:
		// csghub:///ns/model and csghub://serverless/ are incomplete and
		// resolve to no model id. Inference types are only accepted when the
		// caller opts in via includeInference, so billing falls back to
		// CustomerID for everything else instead of matching a quota by a
		// malformed or unsupported key.
		resourceType, modelID, found := strings.Cut(strings.TrimPrefix(resourceID, CSGHubResourcePrefix), "/")
		if !found || modelID == "" {
			return ""
		}
		if resourceType == ProviderTypeServerless ||
			(includeInference && resourceType == ProviderTypeInference) {
			return modelID
		}
		return ""
	default:
		return ""
	}
}

// VoucherModelID resolves the model identity used for token voucher matching.
func VoucherModelID(resourceID, customerID string) string {
	if modelID := ModelIDFromResourceID(resourceID, false); modelID != "" {
		return modelID
	}
	return customerID
}

// Provider type values for Metadata[MetaKeyLLMType].
const (
	ProviderTypeServerless  = "serverless"
	ProviderTypeInference   = "inference"
	ProviderTypeExternalLLM = "external_llm"
)

// InferenceDeploymentAccess is the live routing and visibility state of a deployment.
type InferenceDeploymentAccess struct {
	Enabled bool
	Info    InternalModelInfo
}

// InternalModelInfo carries deploy-derived fields for an internal (csghub) upstream.
// It is stored as part of UpstreamMetadata in the upstream's metadata JSONB column.
type InternalModelInfo struct {
	CSGHubModelID    string   `json:"csghub_model_id"`   // deploy.Repository.Path
	RepoName         string   `json:"repo_name"`         // deploy.Repository.Name
	HFPath           string   `json:"hf_path"`           // deploy.Repository.HFPath
	LegacyModelID    string   `json:"legacy_model_id"`   // BuildModelID result (matches public model ID)
	OwnerUUID        string   `json:"owner_uuid"`        // deploy.User.UUID
	OwnerUsername    string   `json:"owner_username"`    // deploy.User.Username
	OwnerNamespace   string   `json:"owner_namespace"`   // billing/listing namespace (username or org)
	OwnerType        string   `json:"owner_type"`        // "user" or "organization"
	ClusterID        string   `json:"cluster_id"`        // deploy.ClusterID
	SvcName          string   `json:"svc_name"`          // deploy.SvcName
	SvcType          int      `json:"svc_type"`          // deploy.Type
	ImageID          string   `json:"image_id"`          // deploy.ImageID
	RuntimeFramework string   `json:"runtime_framework"` // deploy.RuntimeFramework
	EngineArgs       string   `json:"engine_args"`       // deploy.EngineArgs
	Task             string   `json:"task"`              // deploy.Task (raw single task; exact-match consumers rely on it)
	Tasks            []string `json:"tasks,omitempty"`   // sync-owned capability labels (see InternalModelSyncTasks)
	SourceDeployID   int64    `json:"source_deploy_id"`  // deploy.ID
	CreatedAt        int64    `json:"created_at"`        // deploy.CreatedAt.Unix()
	Host             string   `json:"host,omitempty"`    // k8s Host header override (hostname from deploy endpoint)
	// 1-public, 2-private, 3-extension in future
	SecureLevel int `json:"secure_level"`
}

// ResponsesChatAdapter controls chat-completions adapter behavior for
// upstreams that need reasoning request transformation.
type ResponsesChatAdapter struct {
	ReasoningRequest *ReasoningRequestConfig `json:"reasoning_request,omitempty"`
}

// ReasoningRequestConfig configures reasoning effort field transformation.
type ReasoningRequestConfig struct {
	Enabled      bool           `json:"enabled"`
	EffortField  string         `json:"effort_field"`
	EnableExtra  map[string]any `json:"enable_extra,omitempty"`
	DisableExtra map[string]any `json:"disable_extra,omitempty"`
}

// UpstreamMetadata is the typed JSONB metadata for an upstream.
// External upstreams may set protocol or adapter capabilities in metadata.
// For csghub deploy upstreams, InternalModelInfo (including Host) is written
// by the deploy sync; ResponsesChatAdapter may be set by UI config.
// HostOverride is retained for backward-compatible API output and legacy DB
// row migration — new rows store host inside InternalModelInfo.Host.
type UpstreamMetadata struct {
	InternalModelInfo    *InternalModelInfo    `json:"internal_model_info,omitempty"`
	HostOverride         string                `json:"host_override,omitempty"`
	ResponsesChatAdapter *ResponsesChatAdapter `json:"responses_chat_adapter,omitempty"`
	// Protocol is an explicit upstream protocol declaration (chat/responses/messages/systemone).
	// When set, it overrides URL-based protocol inference.
	Protocol string `json:"protocol,omitempty"`
	// InputMediaBilledSeparately confirms that the serving upstream excludes
	// input media from usage already charged by the configured output or token SKUs.
	InputMediaBilledSeparately bool `json:"input_media_billed_separately,omitempty"`
	// SeedanceReferenceProfile declares the capability of an opaque Ark endpoint ID.
	SeedanceReferenceProfile string `json:"seedance_reference_profile,omitempty"`
}

// upstreamMetadataAlias is used for infinite-loop-safe default unmarshaling.
type upstreamMetadataAlias UpstreamMetadata

// oldNestedMetadata represents the legacy nested JSON format:
//
//	{"responses": {"chat_adapter": {"reasoning_request": {...}}}}
type oldNestedMetadata struct {
	Responses struct {
		ChatAdapter *ResponsesChatAdapter `json:"chat_adapter"`
	} `json:"responses"`
}

// UnmarshalJSON accepts both the flat format
// ({"responses_chat_adapter": {...}}) and the legacy nested format
// ({"responses": {"chat_adapter": {...}}}). This ensures backward
// compatibility with existing API clients and DB rows that still use
// the old nested format. The flat format is the canonical in-memory shape;
// note that rows persisted via MarshalJSON are stored in the nested format
// (see MarshalJSON), which this unmarshaler reads back transparently.
func (m *UpstreamMetadata) UnmarshalJSON(data []byte) error {
	// First, try the standard flat-format unmarshal. A failure here indicates
	// genuinely malformed JSON that should not be silently swallowed.
	var flat upstreamMetadataAlias
	if err := json.Unmarshal(data, &flat); err != nil {
		return fmt.Errorf("unmarshal upstream metadata: %w", err)
	}
	*m = UpstreamMetadata(flat)

	// Migrate legacy top-level HostOverride into InternalModelInfo.Host.
	// New rows store host inside InternalModelInfo; old rows may still have
	// it at the top level. Normalize so downstream readers only need to check
	// InternalModelInfo.Host.
	if m.HostOverride != "" && m.InternalModelInfo != nil && m.InternalModelInfo.Host == "" {
		m.InternalModelInfo.Host = m.HostOverride
	}

	// If ResponsesChatAdapter was populated, the new format was used.
	if flat.ResponsesChatAdapter != nil {
		return nil
	}

	// Fall back to the legacy nested format for responses.chat_adapter,
	// used by older API clients and historical DB rows.
	var old oldNestedMetadata
	if err := json.Unmarshal(data, &old); err != nil {
		return fmt.Errorf("unmarshal upstream metadata (legacy nested): %w", err)
	}
	if old.Responses.ChatAdapter != nil && m.ResponsesChatAdapter == nil {
		m.ResponsesChatAdapter = old.Responses.ChatAdapter
	}
	return nil
}

// nestedMetadata is the legacy nested JSON format used for API output:
//
//	{"responses": {"chat_adapter": {"reasoning_request": {...}}}}
//
// This keeps API responses backward-compatible with UI clients that expect
// the nested shape, even though the struct field is named ResponsesChatAdapter.
type nestedMetadata struct {
	InternalModelInfo          *InternalModelInfo `json:"internal_model_info,omitempty"`
	HostOverride               string             `json:"host_override,omitempty"`
	Protocol                   string             `json:"protocol,omitempty"`
	Responses                  *nestedResponses   `json:"responses,omitempty"`
	InputMediaBilledSeparately bool               `json:"input_media_billed_separately,omitempty"`
	SeedanceReferenceProfile   string             `json:"seedance_reference_profile,omitempty"`
}

type nestedResponses struct {
	ChatAdapter *ResponsesChatAdapter `json:"chat_adapter,omitempty"`
}

// MarshalJSON serializes UpstreamMetadata in the legacy nested format
// so that API responses remain backward-compatible with UI clients.
// HostOverride is populated from InternalModelInfo.Host for backward-
// compatible API output.
func (m UpstreamMetadata) MarshalJSON() ([]byte, error) {
	hostOverride := ""
	if m.InternalModelInfo != nil {
		hostOverride = m.InternalModelInfo.Host
	}
	out := nestedMetadata{
		InternalModelInfo:          m.InternalModelInfo,
		HostOverride:               hostOverride,
		Protocol:                   m.Protocol,
		InputMediaBilledSeparately: m.InputMediaBilledSeparately,
		SeedanceReferenceProfile:   m.SeedanceReferenceProfile,
	}
	if m.ResponsesChatAdapter != nil {
		out.Responses = &nestedResponses{ChatAdapter: m.ResponsesChatAdapter}
	}
	return json.Marshal(out)
}

// UserRateLimitPolicy caps what ONE user may consume — requests (RPM) and
// tokens (TPM) — over a fixed 60-second window. It is configured at the LLM
// config level: a model-level policy overrides the gateway-global one; a
// model without its own policy falls back to the global policy. Both
// dimensions differ in strictness: RPM is a hard limit (atomically checked
// and consumed in one script at plan time, so concurrent bursts cannot
// overshoot), while TPM is a soft limit committed with the actual usage
// after the response — in-flight requests may briefly overshoot the token
// cap. Both windows are fixed 60-second buckets (the same semantics as the
// upstream CapacityPolicy).
type UserRateLimitPolicy struct {
	Enabled bool `json:"enabled"`
	// MaxRPM is the maximum number of requests per user per window. 0 = unlimited.
	MaxRPM int64 `json:"max_rpm,omitempty"`
	// MaxTPM is the maximum number of tokens per user per window. 0 = unlimited.
	MaxTPM int64 `json:"max_tpm,omitempty"`
}

type RepositoryLite struct {
	ID          int64     `json:"id"`
	Path        string    `json:"path"`
	Name        string    `json:"name"`
	Nickname    string    `json:"nickname"`
	Description string    `json:"description"`
	Tags        []RepoTag `json:"tags,omitempty"`
}

// UpstreamReasoningConfig describes the native controls supported by one upstream.
// Levels are ordered from least to most intensive. Requests maps wire protocol
// and effective level to the upstream's native request fields.
type UpstreamReasoningConfig struct {
	Levels        []string                             `json:"levels"`
	Disable       bool                                 `json:"disable"`
	Requests      map[string]map[string]map[string]any `json:"requests"`
	invalidRaw    json.RawMessage
	invalidReason string
	extraFields   map[string]json.RawMessage
}

// UpstreamConfig describes one upstream endpoint for a logical LLM model.
// Weight controls weighted routing and defaults to 1 when omitted.
type UpstreamConfig struct {
	ReasoningConfig       *UpstreamReasoningConfig `json:"reasoning_config,omitempty"`
	ID                    int64                    `json:"id,omitempty"`
	Source                UpstreamSource           `json:"source,omitempty"`
	SourceID              int64                    `json:"source_id,omitempty"`
	URL                   string                   `json:"url"`
	Weight                int                      `json:"weight,omitempty"`
	Enabled               bool                     `json:"enabled"`
	HealthCheckEnabled    bool                     `json:"health_check_enabled"`
	CircuitBreakerEnabled bool                     `json:"circuit_breaker_enabled"`
	// HealthState is populated for admin views from the health state table.
	HealthState string `json:"health_state,omitempty"`
	// CircuitState is populated for admin views from the circuit state table.
	CircuitState string `json:"circuit_state,omitempty"`
	// IsAvailable is the computed overall availability for this upstream.
	IsAvailable bool `json:"is_available"`
	// AvailabilityStatus is a readable aggregate status: available/degraded/unavailable/disabled.
	AvailabilityStatus string `json:"availability_status,omitempty"`
	// LastError is the detail of the latest failed health check (reason/HTTP code/response),
	// populated for admin views from the health state table.
	LastError string `json:"last_error,omitempty"`
	// LastCheckAt is the time of the latest health check, populated for admin views.
	LastCheckAt *time.Time `json:"last_check_at,omitempty"`
	// LatencyMs is the latency of the latest health check in milliseconds.
	LatencyMs int64 `json:"latency_ms,omitempty"`
	// ConsecutiveFailures counts consecutive failed health checks.
	ConsecutiveFailures int `json:"consecutive_failures,omitempty"`
	// ModelName overrides the upstream request model ID when this upstream uses
	ModelName string `json:"model_name"`
	// AuthHeader is endpoint-specific auth header value.
	// It supports either a plain "Bearer xxx" string or JSON object string like {"Authorization":"Bearer xxx"}.
	AuthHeader string `json:"auth_header"`
	// Provider identifies upstream provider for this specific endpoint.
	Provider string `json:"provider"`
	// IsFullURL marks the URL as a complete endpoint URL used as-is (no path
	// appended). When false the URL is a base URL and the client protocol
	// path is appended for natively supported API formats.
	IsFullURL bool `json:"is_full_url"`
	// Priority is the routing channel tier of this upstream (0..100): higher
	// numbers are preferred for non-low-priority callers, zero (the default)
	// is the low-priority channel. Callers whose user priority is lower than
	// an upstream's priority never route to it.
	Priority int `json:"priority"`
	// SupportedEndpoints maps a protocol (chat / responses / messages /
	// systemone / realtime / decisions) to an optional per-protocol endpoint
	// URL. An empty value means the protocol is served by the main URL field
	// (full URL as-is, or base URL with the protocol path appended). A missing
	// key means the protocol is not declared; routing falls back to URL
	// inference and legacy adapters.
	SupportedEndpoints map[ApiFormat]string `json:"supported_endpoints,omitempty"`
	// CapacityPolicy controls per-upstream capacity limits (concurrency, RPM, TPM, queue).
	CapacityPolicy *CapacityPolicy   `json:"capacity_policy,omitempty"`
	Tags           map[string]string `json:"tags,omitempty"`
	Metadata       *UpstreamMetadata `json:"metadata,omitempty"`
}

// MetadataProtocol returns the explicit protocol override from metadata, if set.
func (uc UpstreamConfig) MetadataProtocol() string {
	if uc.Metadata == nil {
		return ""
	}
	return uc.Metadata.Protocol
}

// HasProtocolDeclaration reports whether the upstream carries an explicit or
// inferable API-format declaration (SupportedEndpoints, metadata.protocol, a
// recognizable URL terminal path, or the CSGHub-hosted chat default). When
// false the upstream's protocol is unknown and the legacy routing applies:
// the request is passed through natively with the client's own protocol.
func (uc UpstreamConfig) HasProtocolDeclaration() bool {
	if len(uc.SupportedEndpoints) > 0 || uc.MetadataProtocol() != "" {
		return true
	}
	if _, ok := InferProtocolFromURLPath(uc.URL); ok {
		return true
	}
	return uc.Source == UpstreamSourceCSGHubDeploy
}

// legacyDeclaredEndpoints resolves the declared endpoint map for upstreams
// without an explicit SupportedEndpoints config (legacy rows): the
// metadata.protocol override, the URL terminal path inference, or the
// CSGHub-hosted chat default. Returns nil when nothing is declared.
func (uc UpstreamConfig) legacyDeclaredEndpoints() map[ApiFormat]string {
	if proto := uc.MetadataProtocol(); proto != "" {
		return map[ApiFormat]string{ApiFormat(proto).Normalized(): ""}
	}
	if inferred, ok := InferProtocolFromURLPath(uc.URL); ok {
		return map[ApiFormat]string{ApiFormat(inferred): ""}
	}
	if uc.Source == UpstreamSourceCSGHubDeploy {
		return map[ApiFormat]string{ApiFormatChat: ""}
	}
	return nil
}

// SupportsProtocol reports whether the upstream natively supports the given
// client protocol ("chat" / "responses" / "messages", matching the Protocol
// constants of aigateway/types). The explicit SupportedEndpoints map wins;
// when it is empty the declaration is inferred from the metadata.protocol
// declaration or the URL terminal path (legacy rows), and an undeclared
// CSGHub-hosted upstream defaults to chat.
func (uc UpstreamConfig) SupportsProtocol(p ApiFormat) bool {
	declared := uc.declaredApiFormats()
	if len(declared) == 0 {
		declared = uc.legacyDeclaredEndpoints()
		if declared == nil {
			return false
		}
	}
	_, ok := declared[p.Normalized()]
	return ok
}

// declaredApiFormats returns the EXPLICIT declaration set: the
// SupportedEndpoints keys unioned with the legacy metadata.protocol override
// (an override whose format is already a map key is folded in; its endpoint
// value stays the map's). This mirrors SupportedProtocolsOf in the protocol
// router so candidate selection and routing agree on what an upstream
// explicitly declares. URL inference and the CSGHub chat default are NOT
// part of this set — those are legacy fallbacks applied by the callers.
func (uc UpstreamConfig) declaredApiFormats() map[ApiFormat]string {
	declared := make(map[ApiFormat]string, len(uc.SupportedEndpoints)+1)
	for key, value := range uc.SupportedEndpoints {
		declared[key.Normalized()] = strings.TrimSpace(value)
	}
	if proto := uc.MetadataProtocol(); proto != "" {
		if f := ApiFormat(proto).Normalized(); f != "" {
			if _, exists := declared[f]; !exists {
				declared[f] = ""
			}
		}
	}
	return declared
}

// DeclaredProtocolEndpoint returns the per-protocol endpoint URL for the
// given protocol: the explicit SupportedEndpoints value when declared (may be
// empty, meaning the main URL serves this protocol), or "" when the protocol
// is not declared.
func (uc UpstreamConfig) DeclaredProtocolEndpoint(p ApiFormat) string {
	declared := uc.SupportedEndpoints
	if len(declared) == 0 {
		declared = uc.legacyDeclaredEndpoints()
		if declared == nil {
			return ""
		}
	}
	return strings.TrimSpace(declared[p.Normalized()])
}

// ResolveSampleEndpoint resolves the concrete endpoint a protocol sample
// (health check / connection test) should probe. A per-protocol endpoint
// override is used as-is when set; otherwise full URLs and URLs that already
// carry a recognizable protocol path are used as-is, and a base URL with a
// declared API format (or a CSGHub-hosted deploy, which defaults to chat)
// gets the declared protocol's standard path appended — chat first when
// several formats are declared.
func ResolveSampleEndpoint(uc UpstreamConfig) string {
	declared := uc.declaredApiFormats()
	// Probe preference is chat > responses > messages regardless of which
	// format carries a per-protocol endpoint override: chat is the canonical,
	// most widely compatible check. A declared format's own override (when
	// set) is resolved with the same rules as the main URL — a URL that
	// already carries the protocol's path is probed as-is, otherwise it is a
	// base URL and the standard path is appended (e.g. an Anthropic Messages
	// Base URL .../apps/anthropic is probed at .../v1/messages).
	for _, order := range RoutableApiFormats {
		if _, isDeclared := declared[order]; !isDeclared {
			continue
		}
		if override := strings.TrimSpace(uc.SupportedEndpoints[order]); override != "" {
			if resolved, ok := probeURLFor(override, order); ok {
				return resolved
			}
			return override
		}
		raw := strings.TrimSpace(uc.URL)
		if raw == "" || uc.IsFullURL {
			return raw
		}
		// ProbeOverrideURL keeps the /anthropic namespace in the base and
		// appends /v1/messages to it (migration-shaped rows), appends the
		// standard path to plain base URLs, and passes complete endpoints
		// through as-is.
		if resolved, ok := order.ProbeOverrideURL(raw); ok {
			return resolved
		}
		return raw
	}
	raw := strings.TrimSpace(uc.URL)
	// Undeclared upstreams: CSGHub LLM deploys (vLLM/SGLang) expose a bare
	// service root and serve chat completions at /v1/chat/completions —
	// probe there. Multimodal deploys (image/audio/video tasks) do not serve
	// chat; keeping the URL raw makes the sample registry skip them (legacy
	// behavior) instead of probing a 404 and marking them unhealthy. Every
	// other undeclared upstream also stays raw (registry skips).
	if len(declared) == 0 && raw != "" && !uc.IsFullURL && uc.Source == UpstreamSourceCSGHubDeploy && csghubDeployServesChat(uc.deployTask()) {
		if resolved, ok := probeURLFor(raw, ApiFormatChat); ok {
			return resolved
		}
	}
	return raw
}

// ProbeOverrideURL resolves a per-protocol endpoint override (or a declared
// main URL) into the probe/serve URL for its format: a URL that already
// carries the format's resource path is used as-is; a base URL gets the
// standard path appended (deduplicating a trailing /v1, preserving the base
// query such as Azure's ?api-version=...). A terminal /anthropic segment is
// a namespace prefix, not the Messages resource path: /v1/messages is
// appended to keep the namespace. Mirrors the native routing URL
// construction so the connection test probes exactly what routing serves.
func (format ApiFormat) ProbeOverrideURL(rawURL string) (string, bool) {
	segments := format.StandardPathSegments()
	if len(segments) == 0 {
		return rawURL, false
	}
	trimmed := rawURL
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return rawURL, false
	}
	if inferred, ok := InferProtocolFromURLPath(rawURL); ok && inferred == format {
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if !strings.EqualFold(parts[len(parts)-1], PathSegAnthropic) {
			return rawURL, true
		}
	}
	baseSegments := strings.Split(strings.TrimRight(parsed.Path, "/"), "/")
	if len(baseSegments) > 0 && strings.EqualFold(baseSegments[len(baseSegments)-1], PathSegV1) && segments[0] == PathSegV1 {
		segments = segments[1:]
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/" + strings.Join(segments, "/")
	parsed.RawPath = ""
	return parsed.String(), true
}

// probeURLFor builds the probe URL for one declared format.
func probeURLFor(rawURL string, format ApiFormat) (string, bool) {
	return format.ProbeOverrideURL(rawURL)
}

// csghubDeployServesChat reports whether a CSGHub deploy with the given
// InternalModelInfo.Task serves chat completions. An unknown task ("") keeps
// the chat probe (LLM deploys are the norm); known multimodal tasks opt out.
// Task always carries the raw single deploy task (the expanded capability
// labels live in InternalModelInfo.Tasks), so the exact-match comparison
// here stays meaningful.
func csghubDeployServesChat(task string) bool {
	t := strings.ToLower(strings.TrimSpace(task))
	return t == "" || t == "text-generation"
}

// textGenerationExpandingTasks lists deploy tasks that produce text output in
// addition to their primary (multimodal) capability. Each is synced with the
// text-generation label appended to InternalModelInfo.Tasks so /models
// filtering by task=text-generation also surfaces these models.
var textGenerationExpandingTasks = map[string]bool{
	string(ImageText2Text): true,
}

// InternalModelSyncTasks maps a deploy's pipeline task to the capability
// labels persisted in InternalModelInfo.Tasks. A multimodal task that also
// generates text (currently image-text-to-text) expands to both labels; any
// other task yields a single-label list carrying the task as-is. Task itself
// keeps the raw single deploy task so exact-match consumers are unaffected.
//
// typed-decisions is deliberately not expanded to text-generation: decision
// models answer typed questions through SystemOne, not chat completions.
func InternalModelSyncTasks(task string) []string {
	t := strings.ToLower(strings.TrimSpace(task))
	switch {
	case t == "":
		return nil
	case textGenerationExpandingTasks[t]:
		return []string{string(ImageText2Text), string(TextGeneration)}
	default:
		return []string{task}
	}
}

// EngineServesSystemOne reports whether an engine family can implement the
// SystemOne (typed decisions) API. Only these engines can serve a deploy whose
// task is typed-decisions; llama.cpp and amd-llama.cpp still need the decision
// model task, which callers check separately. vllm serves it from
// MinVLLMSystemOneVersion on, so a caller that knows the image version must use
// EngineVersionServesSystemOne instead.
//
// The match is exact on purpose: vendor builds register under their own engine
// names (nvidia-vllm, amd-vllm, ascend-vllm) and have not been validated for
// SystemOne. Do not widen this to a substring match — speculative_args.go's
// engineFamily does that for a different capability, where those vendors are
// supported.
func EngineServesSystemOne(runtimeFramework string) bool {
	switch InferenceEngine(strings.ToLower(strings.TrimSpace(runtimeFramework))) {
	case Laya, VLLM, LlamaCpp, AMDLlamaCpp:
		return true
	default:
		return false
	}
}

// MinVLLMSystemOneVersion is the first vllm release that serves the SystemOne
// API. Older vllm images share the engine name but not the endpoint. Vendor
// builds such as metax-vllm also register under the vllm engine name, so their
// version string follows the same rule.
const MinVLLMSystemOneVersion = "0.32.0"

var minVLLMSystemOneVersion = semver.MustParse(MinVLLMSystemOneVersion)

// EngineVersionServesSystemOne refines EngineServesSystemOne with the image
// version, so a frame name alone cannot make an old image look capable. Only
// vllm is version gated today; laya, llama.cpp, and amd-llama.cpp serve
// SystemOne on every published version, so their version strings are not
// parsed.
func EngineVersionServesSystemOne(runtimeFramework, frameVersion string) bool {
	if !EngineServesSystemOne(runtimeFramework) {
		return false
	}
	if InferenceEngine(strings.ToLower(strings.TrimSpace(runtimeFramework))) != VLLM {
		return true
	}
	v, ok := vllmVersion(frameVersion)
	if !ok {
		return false
	}
	return v.GE(minVLLMSystemOneVersion)
}

// EngineVersionComparable reports whether frameVersion can be ordered against
// the engine's minimum SystemOne release. Engines that are not version gated
// return true: their version never changes the answer. Callers that must tell
// "too old" apart from "unparsable" check this first — the gateway protocol
// lock keeps an image it cannot date locked, while EngineVersionServesSystemOne
// alone would report both as unsupported.
func EngineVersionComparable(runtimeFramework, frameVersion string) bool {
	if !EngineServesSystemOne(runtimeFramework) {
		return false
	}
	if InferenceEngine(strings.ToLower(strings.TrimSpace(runtimeFramework))) != VLLM {
		return true
	}
	_, ok := vllmVersion(frameVersion)
	return ok
}

// vllmVersion parses an image version for the vllm engine, dropping the
// optional "v" prefix. It reports false for tags that are not versions, such as
// "latest".
func vllmVersion(frameVersion string) (semver.Version, bool) {
	v, err := semver.Make(strings.TrimPrefix(strings.TrimSpace(frameVersion), "v"))
	if err != nil {
		return semver.Version{}, false
	}
	return v, true
}

// TaskLabels returns the capability labels of an internal model: the
// sync-owned Tasks list when present, otherwise the raw single Task (rows
// synced before Tasks existed). The returned slice aliases the receiver's
// Tasks field — callers must not modify it.
func (i *InternalModelInfo) TaskLabels() []string {
	if i == nil {
		return nil
	}
	if len(i.Tasks) > 0 {
		return i.Tasks
	}
	if i.Task == "" {
		return nil
	}
	return []string{i.Task}
}

// EffectiveSampleEndpoint resolves the health-check / connection-test probe
// endpoint for this upstream (see ResolveSampleEndpoint).
func (uc UpstreamConfig) EffectiveSampleEndpoint() string {
	return ResolveSampleEndpoint(uc)
}

// deployTask extracts the CSGHub deploy task from metadata, if any.
func (uc UpstreamConfig) deployTask() string {
	if uc.Metadata != nil && uc.Metadata.InternalModelInfo != nil {
		return uc.Metadata.InternalModelInfo.Task
	}
	return ""
}

// InferProtocolFromURLPath guesses the API format from a URL's terminal path
// segments: .../chat/completions → ApiFormatChat, .../responses →
// ApiFormatResponses, .../messages → ApiFormatMessages, .../systemone →
// ApiFormatSystemOne. A URL ending in .../anthropic also infers Messages —
// but that terminal segment is usually an /anthropic NAMESPACE prefix
// (DeepSeek, DashScope apps) whose real endpoint is .../anthropic/v1/messages,
// so probe/append callers (probeURLFor, nativeBackendURL) must keep the
// namespace in the base URL instead of treating the URL as a complete
// endpoint.
func InferProtocolFromURLPath(rawURL string) (ApiFormat, bool) {
	if strings.TrimSpace(rawURL) == "" {
		return "", false
	}
	// url.Parse interprets a bare host:port/path as scheme=host, so prepend a
	// scheme when absent to ensure the path is parsed correctly.
	if !strings.Contains(rawURL, "://") {
		rawURL = "http://" + rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return "", false
	}
	switch last := strings.ToLower(parts[len(parts)-1]); last {
	case PathSegCompletions:
		if len(parts) >= 2 && strings.EqualFold(parts[len(parts)-2], PathSegChat) {
			return ApiFormatChat, true
		}
	case PathSegResponses:
		return ApiFormatResponses, true
	case PathSegMessages, PathSegAnthropic:
		return ApiFormatMessages, true
	case PathSegSystemOne:
		return ApiFormatSystemOne, true
	case PathSegRealtime:
		return ApiFormatRealtime, true
	case PathSegDecisions:
		return ApiFormatDecisions, true
	}
	return "", false
}

// InferResourcePathFromURL infers the API format only from URL tails that
// are actual RESOURCE paths (chat/completions, responses, messages). A
// terminal /anthropic segment is a namespace prefix and deliberately returns
// false here: such a URL is a base URL whose endpoint is
// .../anthropic/v1/messages, so base-URL validation must accept it and
// probe/append resolution must append the standard path to it.
func InferResourcePathFromURL(rawURL string) (ApiFormat, bool) {
	if strings.TrimSpace(rawURL) == "" {
		return "", false
	}
	trimmed := rawURL
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", false
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return "", false
	}
	last := strings.ToLower(parts[len(parts)-1])
	switch {
	case last == PathSegResponses:
		return ApiFormatResponses, true
	case last == PathSegMessages:
		return ApiFormatMessages, true
	case last == PathSegDecisions:
		return ApiFormatDecisions, true
	case last == PathSegRealtime:
		return ApiFormatRealtime, true
	case last == PathSegCompletions && len(parts) >= 2 && strings.EqualFold(parts[len(parts)-2], PathSegChat):
		return ApiFormatChat, true
	}
	return "", false
}

// RoutingPolicy controls how a request selects one upstream from Upstreams.
type RoutingPolicy struct {
	Strategy           string                    `json:"strategy"`
	SessionHeader      string                    `json:"session_header,omitempty"`
	HashReplicas       int                       `json:"hash_replicas,omitempty"`
	WeightedRendezvous *WeightedRendezvousPolicy `json:"weighted_rendezvous,omitempty"`
}

// WeightedRendezvousPolicy holds optional controls for the WRH strategy.
// An empty or "off" load mode keeps static WRH selection.
type WeightedRendezvousPolicy struct {
	LoadMode string `json:"load_mode,omitempty"`
}

// CapacityPolicy defines per-upstream capacity limits for admission control
// and capacity-aware routing. When Enabled, the AIGateway will track and
// enforce these limits before forwarding requests to the upstream.
//
// An enabled policy is in exactly one of two mutually exclusive modes:
//
//   - Rate mode: QueueEnabled() is false. Requests beyond MaxConcurrency are
//     rejected immediately. MaxTPM/MaxRPM are enforced.
//   - Queue mode: QueueEnabled() is true (MaxQueueDepth > 0 AND
//     QueueWaitSeconds > 0). Requests beyond MaxConcurrency enter a bounded
//     queue and wait up to QueueWaitSeconds. MaxTPM/MaxRPM are NOT enforced
//     in queue mode, so a queue-mode policy must have them unset (0).
//
// A policy with every limit unset (AllLimitsUnset) is fully populated from
// the configured defaults as a queue-mode policy every time the gateway reads
// it (see ApplyDefaults). Disabling a policy never clears the stored limits:
// admins can re-enable later and keep the previous configuration.
type CapacityPolicy struct {
	// Enabled turns on capacity tracking and enforcement for this upstream.
	Enabled bool `json:"enabled"`
	// MaxConcurrency is the maximum number of in-flight requests.
	MaxConcurrency int `json:"max_concurrency,omitempty"`
	// MaxQueueDepth is the maximum number of requests waiting for a slot.
	MaxQueueDepth int `json:"max_queue_depth,omitempty"`
	// MaxTPM is the maximum number of tokens per minute. 0 = unlimited.
	// Ignored (and required to be 0) in queue mode.
	MaxTPM int64 `json:"max_tpm,omitempty"`
	// MaxRPM is the maximum number of requests per minute. 0 = unlimited.
	// Ignored (and required to be 0) in queue mode.
	MaxRPM int `json:"max_rpm,omitempty"`
	// QueueWaitSeconds is how long a request may wait in the upstream queue
	// before being rejected.
	QueueWaitSeconds int `json:"queue_wait_seconds,omitempty"`
}

// AllLimitsUnset reports whether every limit field of the policy is zero.
func (p *CapacityPolicy) AllLimitsUnset() bool {
	return p.MaxConcurrency == 0 &&
		p.MaxQueueDepth == 0 &&
		p.MaxTPM == 0 &&
		p.MaxRPM == 0 &&
		p.QueueWaitSeconds == 0
}

// QueueEnabled reports whether the bounded queue is active: it requires both
// MaxQueueDepth and QueueWaitSeconds to be positive. With either at zero the
// upstream is in rate mode and excess requests are rejected immediately.
func (p *CapacityPolicy) QueueEnabled() bool {
	return p != nil && p.MaxQueueDepth > 0 && p.QueueWaitSeconds > 0
}

// UpstreamQueueStatus is the live admission-queue snapshot of one
// queue-enabled upstream, read from Redis by the admin LLM config UI. It is
// observational only: a snapshot taken at read time (T0) says nothing about
// the state a moment later.
type UpstreamQueueStatus struct {
	UpstreamID int64 `json:"upstream_id"`
	// QueueDepth is the total number of tickets waiting in the upstream's
	// admission reservation queue (the high + low buckets below).
	QueueDepth int64 `json:"queue_depth"`
	// HighPriorityWaiting is the number of waiting tickets whose score is
	// below the high-class boundary: the scope-high class PLUS every caller
	// promotion band (user-tag tiers, negative classes) — all of them are
	// served before any low-priority ticket.
	HighPriorityWaiting int64 `json:"high_priority_waiting"`
	// LowPriorityWaiting is the number of waiting tickets in the low
	// bucket: the scope-low class and the low_priority-tag bottom band.
	LowPriorityWaiting int64 `json:"low_priority_waiting"`
	// CurrentConcurrency is the number of in-flight leases (executing
	// requests) on the upstream at read time.
	CurrentConcurrency int64 `json:"current_concurrency"`
}

// ApplyDefaults populates an enabled policy only when every limit is unset:
// an all-zero enabled policy is replaced by the configured defaults as a
// queue-mode policy (concurrency + queue depth + queue wait; TPM/RPM stay
// unset because they are not enforceable in queue mode), while a policy with
// any limit set is left untouched so explicit values (including MaxTPM=0
// meaning "unlimited") are never overridden by defaults. Default fields that
// are <= 0 are ignored so operators can keep "no limit" for a dimension.
// It is a no-op when p is nil or disabled.
func (p *CapacityPolicy) ApplyDefaults(defaults CapacityPolicy) {
	if p == nil || !p.Enabled || !p.AllLimitsUnset() {
		return
	}
	if defaults.MaxConcurrency > 0 {
		p.MaxConcurrency = defaults.MaxConcurrency
	}
	if defaults.MaxQueueDepth > 0 {
		p.MaxQueueDepth = defaults.MaxQueueDepth
	}
	if defaults.QueueWaitSeconds > 0 {
		p.QueueWaitSeconds = defaults.QueueWaitSeconds
	}
}

type LLMConfig struct {
	ID                 int64            `json:"id"`
	ModelName          string           `json:"model_name"`
	Source             UpstreamSource   `json:"source,omitempty"`
	OfficialName       string           `json:"-"`     // deprecated: derived from upstream
	ApiEndpoint        string           `json:"-"`     // deprecated: derived from upstream
	AuthHeader         string           `json:"-"`     // deprecated: moved to upstream
	Type               int              `json:"-"`     // internal bitmask, use Types for the API
	Types              []int            `json:"types"` // individual type flags derived from Type
	Enabled            bool             `json:"enabled"`
	Provider           string           `json:"-"` // deprecated: moved to upstream
	Upstreams          []UpstreamConfig `json:"upstreams"`
	RoutingPolicy      RoutingPolicy    `json:"routing_policy"`
	Metadata           map[string]any   `json:"metadata"` // tasks stored as: {"tasks": ["text-generation", "text-to-image"]}
	RepoID             int64            `json:"repo_id"`
	Repo               *RepositoryLite  `json:"repo"`
	NeedSensitiveCheck bool             `json:"need_sensitive_check"`
	ModelSizeB         float64          `json:"model_size_b,omitempty"`
	// AccessPolicy controls who can view and call the model:
	// LLMAccessPolicyPublic (default) or LLMAccessPolicyWhitelist.
	AccessPolicy string `json:"access_policy"`
	// RateLimit caps per-user RPM/TPM for this model; nil or disabled means
	// the gateway-global policy applies.
	RateLimit          *UserRateLimitPolicy `json:"rate_limit,omitempty"`
	IsAvailable        bool                 `json:"is_available"`
	AvailabilityReason string               `json:"availability_reason,omitempty"`
	CreatedAt          time.Time            `json:"created_at"`
	UpdatedAt          time.Time            `json:"updated_at"`
}

type PromptPrefix struct {
	ID   int64  `json:"id"`
	ZH   string `json:"zh"`
	EN   string `json:"en"`
	Kind string `json:"kind"`
}

type SearchLLMConfig struct {
	// RoutableOnly excludes control records from non-management consumers.
	RoutableOnly bool   `json:"-"`
	Keyword      string `json:"keyword"` // Search keyword
	Types        []int  `json:"types"`   // Type flags to match (configs that include any of these flags are returned)
	Enabled      *bool  `json:"enabled"` // Enabled filter
	// Source filters by the origin of the config's upstreams: "csghub" keeps
	// configs whose upstreams are all CSGHub deploys, "external" keeps
	// configs with no csghub-sourced upstream (including configs without
	// upstreams). Mirrors the portal's source column, so what the list
	// displays is what the filter matches; mixed-source configs match
	// neither value.
	Source    string `json:"source"`     // Optional source filter: csghub | external
	SortBy    string `json:"sort_by"`    // Sortable field: model_size_b | updated_at
	SortOrder string `json:"sort_order"` // ASC | DESC
	// AvailableFirst prepends an availability-first ordering before the
	// configured sort. Only the admin LLM config listing sets it; public
	// (external LLMs) and gateway model listings keep their historical
	// ordering.
	AvailableFirst bool `json:"available_first"`
	// IsAvailable filters by the same SQL availability predicate used for
	// available-first ordering and the admin list's is_available field.
	// Nil leaves availability unfiltered.
	IsAvailable *bool `json:"is_available"`
}

// GatewayModelListQuery carries the aigateway /v1/models list filters that
// LLMConfigStore.ListGatewayModels pushes down to SQL. Field semantics mirror
// the in-memory model list filters of the aigateway component.
type GatewayModelListQuery struct {
	// Keyword is a fuzzy, case-insensitive match on the public model ID
	// (legacy_model_id for internal models, model_name for external ones).
	Keyword string `json:"keyword"`
	// LLMTypes filters by provider type: external_llm | serverless | inference.
	LLMTypes []string `json:"llm_types"`
	// Task filters by pipeline task (exact element match, case-insensitive).
	Task string `json:"task"`
	// HasAssociatedModel filters by whether the model is linked to a CSGHub
	// model repository (internal models, or externals with a linked repo).
	HasAssociatedModel *bool `json:"has_associated_model"`
	// CallerUUID drives visibility: private internal models are only visible
	// to their deploy owner. Empty means anonymous (private models hidden).
	CallerUUID string `json:"caller_uuid"`
	// PinnedUserUUID enables pinned-first ordering for the given user.
	// Empty disables it (CE edition or anonymous callers).
	PinnedUserUUID string `json:"pinned_user_uuid"`
	// RequireConfiguredPrice restricts serverless and external_llm models to
	// those whose metering resource id has a configured enabled price in
	// account_prices (the SaaS price-configured filter, evaluated against the
	// inlined gatewayModelPricesQuery); inference models are unaffected.
	// Disabled on CE/EE, which carry no prices.
	RequireConfiguredPrice bool `json:"require_configured_price"`
	// WhitelistCaller identifies who is listing; whitelist-mode models are
	// only visible to callers with a matching grant. Nil means anonymous
	// (whitelist models hidden).
	WhitelistCaller *GatewayWhitelistCaller `json:"-"`
}

// GatewayWhitelistCaller identifies the authenticated caller of the
// aigateway model query functions (catalogue listing, single-model fetch,
// target resolution). It is the single identity carrier for those functions:
// adding an identity dimension (e.g. whitelist enforcement) means adding a
// field here, not changing every function signature.
//
// NsUUID doubles as the general identity: private-model owner visibility and
// pinned-preference matching use it directly.
type GatewayWhitelistCaller struct {
	// NsUUID is the caller's namespace uuid: personal namespaces carry the
	// user's uuid, organization namespaces the organization's uuid. Drives
	// private-model owner visibility and pinned preferences. Empty for the
	// platform SystemApiKey and anonymous callers.
	NsUUID string
	// NamespaceUUID is the whitelist matching uuid for API-key identities
	// (the namespace uuid the api key resolves to — direct equality against
	// grants). Empty for non-api-key identities.
	NamespaceUUID string
	// UserUUID is the whitelist matching uuid for personal JWT/token
	// identities (grants match the user's own namespace uuid). Empty for
	// non-personal identities.
	UserUUID string
	// SelectedNamespaceType is the namespace kind a personal JWT/token caller
	// explicitly picked ("user" or "organization") — e.g. the portal
	// model-services namespace switcher. Together with SelectedNamespaceUUID
	// it is validated once by the component: an organization selection is
	// resolved against the caller's memberships and becomes a direct
	// NamespaceUUID equality match, while a user selection keeps the
	// own-namespace matching. Ignored for API-key and platform identities,
	// which already carry a fixed namespace.
	SelectedNamespaceType string
	// SelectedNamespaceUUID is the organization namespace uuid the caller
	// picked. Only honored for SelectedNamespaceType "organization": the
	// component verifies the caller belongs to an organization whose
	// namespace uuid matches, and fails closed to public-only visibility
	// otherwise.
	SelectedNamespaceUUID string
	// UserPriority carries the caller's resolved upstream channel priority,
	// derived once by the gateway user-tags middleware from the user's
	// routing tags (low_priority / priority:<n>). nil means unrestricted:
	// the caller may route to every upstream and prefers the highest tier.
	UserPriority *int
	// Bypass disables whitelist filtering (platform SystemApiKey).
	Bypass bool
}

// AIGatewayMetricEventQuery is the filter/pagination parameters for listing
// raw AI Gateway metric events (model request logs). StartTime/EndTime are
// mandatory and filter on the minute-truncated bucket_time hypertable
// dimension so queries stay chunk-pruned.
type AIGatewayMetricEventQuery struct {
	StartTime    time.Time `json:"start_time"`     // required, bucket_time >= StartTime
	EndTime      time.Time `json:"end_time"`       // required, bucket_time <= EndTime
	Model        string    `json:"model"`          // optional exact match (upstream model)
	Provider     string    `json:"provider"`       // optional exact match (upstream provider)
	RequestModel string    `json:"request_model"`  // optional exact match (requested model)
	StatusCode   int       `json:"status_code"`    // optional exact match, 0 means all
	Username     string    `json:"username"`       // optional exact match
	APIKeyMasked string    `json:"api_key_masked"` // optional exact match
	RequestID    string    `json:"request_id"`     // optional exact match
	// LlmConfigID optionally restricts events to upstreams belonging to this
	// llm config (resolved via upstream_id).
	LlmConfigID int64 `json:"llm_config_id"`
	// UpstreamIDs is filled by the component layer when LlmConfigID is set.
	UpstreamIDs []int64 `json:"-"`
	Per         int     `json:"-"`
	Page        int     `json:"-"`
}

// AIGatewayMetricEventLog is the API representation of one AI Gateway model
// request log row. LlmConfigID is resolved from UpstreamID so the frontend
// can link to the llm config detail page.
type AIGatewayMetricEventLog struct {
	RequestID string `json:"request_id"`
	// StartTime is the full-precision request start time, pre-formatted in
	// the global product timezone ("2006-01-02 15:04:05"); empty for rows
	// written before the diagnostics columns existed, so the frontend can
	// fall back to CreatedAt.
	StartTime string `json:"start_time,omitempty"`
	CreatedAt string `json:"created_at"`
	// RequestModel is the model ID the client asked for; Model is the
	// upstream model that served the request.
	RequestModel        string `json:"request_model"`
	Model               string `json:"model"`
	Provider            string `json:"provider"`
	APIKeyMasked        string `json:"api_key_masked"`
	Username            string `json:"username"`
	StatusCode          int    `json:"status_code"`
	IsStream            bool   `json:"is_stream"`
	ErrorType           string `json:"error_type"`
	ErrorMessage        string `json:"error_message"`
	LatencyMs           int64  `json:"latency_ms"`
	TTFTMs              int64  `json:"ttft_ms"`
	QueueWaitMs         int64  `json:"queue_wait_ms"`
	QueueDepth          int64  `json:"queue_depth"`
	PromptTokens        int64  `json:"prompt_tokens"`
	CompletionTokens    int64  `json:"completion_tokens"`
	TotalTokens         int64  `json:"total_tokens"`
	CachedTokens        int64  `json:"cached_tokens"`
	CacheCreationTokens int64  `json:"cache_creation_tokens"`
	UpstreamID          int64  `json:"upstream_id"`
	LlmConfigID         int64  `json:"llm_config_id"`
}

type SearchPromptPrefix struct {
	Keyword string `json:"keyword"` // Search keyword
	Kind    string `json:"kind"`    // Kind of prompt prefix
}

type UpdateLLMConfigReq struct {
	ID                 int64             `json:"id"`
	ModelName          *string           `json:"model_name"`
	Upstreams          *[]UpstreamConfig `json:"upstreams"`
	Types              *[]int            `json:"types"` // individual type flags, combined into a bitmask on update
	Enabled            *bool             `json:"enabled"`
	RoutingPolicy      *RoutingPolicy    `json:"routing_policy"`
	Metadata           *map[string]any   `json:"metadata"` // tasks stored as: {"tasks": ["text-generation", "text-to-image"]}
	NeedSensitiveCheck *bool             `json:"need_sensitive_check"`
	RepoID             *int64            `json:"repo_id"`
	ModelSizeB         *float64          `json:"model_size_b"`
	AccessPolicy       *string           `json:"access_policy"`
	// RateLimit replaces the model-level per-user rate limit policy when
	// present; omit the field to keep the stored value. Disabling the policy
	// (enabled=false) is equivalent to no model-level policy: the
	// gateway-global one applies.
	RateLimit *UserRateLimitPolicy `json:"rate_limit,omitempty"`
}

type UpdatePromptPrefixReq struct {
	ID   int64   `json:"id"`
	ZH   *string `json:"zh"`
	EN   *string `json:"en"`
	Kind *string `json:"kind"`
}

type CreateLLMConfigReq struct {
	ModelName          string               `json:"model_name" binding:"required"`
	Upstreams          []UpstreamConfig     `json:"upstreams,omitempty"`
	Types              []int                `json:"types" binding:"required,min=1,dive,oneof=1 2 4 8 16"` // individual type flags, combined into a bitmask on create
	Enabled            bool                 `json:"enabled"`
	RoutingPolicy      RoutingPolicy        `json:"routing_policy"`
	Metadata           map[string]any       `json:"metadata"` // tasks stored as: {"tasks": ["text-generation", "text-to-image"]}
	RepoID             *int64               `json:"repo_id"`
	NeedSensitiveCheck bool                 `json:"need_sensitive_check"`
	ModelSizeB         float64              `json:"model_size_b,omitempty"`
	AccessPolicy       string               `json:"access_policy,omitempty"` // defaults to LLMAccessPolicyPublic when empty
	RateLimit          *UserRateLimitPolicy `json:"rate_limit,omitempty"`
}

// Access policy modes for LLM configs (AI Gateway model access whitelist).
const (
	// LLMAccessPolicyPublic allows every registered user and valid API key.
	LLMAccessPolicyPublic = "public"
	// LLMAccessPolicyWhitelist restricts access to the explicit grants of the config.
	LLMAccessPolicyWhitelist = "whitelist"
)

// Subject types of an LLM config access grant.
const (
	// LLMAuthorizationSubjectUser grants a single individual user.
	LLMAuthorizationSubjectUser = "user"
	// LLMAuthorizationSubjectOrganization grants every member of an organization.
	LLMAuthorizationSubjectOrganization = "organization"
)

// LLMConfigModelGrant is the API representation of one access grant on an
// LLM config. Namespace is the granted namespace path (a username or an
// organization path), which is also the identity the gateway authenticates.
type LLMConfigModelGrant struct {
	ID            int64  `json:"id"`
	LLMConfigID   int64  `json:"llm_config_id"`
	NamespaceType string `json:"namespace_type"` // user | organization
	Namespace     string `json:"namespace"`
	// NamespaceUUID is the uuid of the granted namespace (gateway enforcement key).
	NamespaceUUID string    `json:"namespace_uuid"`
	Note          string    `json:"note,omitempty"`
	CreatedBy     string    `json:"created_by,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// CreateLLMConfigModelGrantReq adds a namespace to an LLM config's access
// whitelist. NamespaceType must be user|organization and Namespace the
// corresponding namespace path (username or organization path).
type CreateLLMConfigModelGrantReq struct {
	NamespaceType string `json:"namespace_type" binding:"required,oneof=user organization"`
	Namespace     string `json:"namespace" binding:"required"`
	Note          string `json:"note" binding:"max=200"`
}

type CreatePromptPrefixReq struct {
	ZH   string `json:"zh"`
	EN   string `json:"en"`
	Kind string `json:"kind"`
}

// CreateUpstreamReq is the request to add a new upstream to an existing LLM config.
type CreateUpstreamReq struct {
	ReasoningConfig       *UpstreamReasoningConfig `json:"reasoning_config,omitempty"`
	LLMConfigID           int64                    `json:"llm_config_id" binding:"required"`
	URL                   string                   `json:"url" binding:"required"`
	Weight                int                      `json:"weight,omitempty"`
	Enabled               bool                     `json:"enabled"`
	ModelName             string                   `json:"model_name,omitempty"`
	AuthHeader            string                   `json:"auth_header,omitempty"`
	Provider              string                   `json:"provider,omitempty"`
	HealthCheckEnabled    *bool                    `json:"health_check_enabled"`
	CircuitBreakerEnabled *bool                    `json:"circuit_breaker_enabled"`
	// IsFullURL marks the URL as a complete endpoint URL used as-is; when false
	// the URL is a base URL and the client protocol path is appended for the
	// supported API formats.
	IsFullURL bool `json:"is_full_url"`
	// SupportedEndpoints maps a declared protocol to an optional per-protocol
	// endpoint URL (empty value = the main URL serves that protocol).
	SupportedEndpoints map[ApiFormat]string `json:"supported_endpoints,omitempty"`
	// Priority is the routing channel tier (0 = low-priority channel, the
	// default; higher numbers are preferred by non-low-priority callers).
	Priority       int               `json:"priority,omitempty"`
	CapacityPolicy *CapacityPolicy   `json:"capacity_policy,omitempty"`
	Tags           map[string]string `json:"tags,omitempty"`
	Metadata       *UpstreamMetadata `json:"metadata,omitempty"`
}

// UpdateUpstreamReq is the request to update an existing upstream.
// Only non-nil fields will be updated.
//
// Double-pointer policy fields (CapacityPolicy) follow a
// three-state component contract: nil outer pointer = field omitted (keep the
// stored value), non-nil outer pointer wrapping nil inner pointer = clear the
// policy, non-nil inner pointer = replace the policy. Note that encoding/json
// binds an explicit JSON null to the OMITTED state, so over HTTP the stored
// policy can only be replaced or disabled (Enabled=false), never nulled.
type UpdateUpstreamReq struct {
	ReasoningConfig       *UpstreamReasoningConfig `json:"reasoning_config"`
	ID                    int64                    `json:"id"`
	URL                   *string                  `json:"url"`
	Weight                *int                     `json:"weight"`
	Enabled               *bool                    `json:"enabled"`
	ModelName             *string                  `json:"model_name"`
	AuthHeader            *string                  `json:"auth_header"`
	Provider              *string                  `json:"provider"`
	HealthCheckEnabled    *bool                    `json:"health_check_enabled"`
	CircuitBreakerEnabled *bool                    `json:"circuit_breaker_enabled"`
	// IsFullURL/SupportedEndpoints follow the pointer contract above: nil =
	// omitted (keep stored value), non-nil = replace.
	IsFullURL          *bool                 `json:"is_full_url"`
	SupportedEndpoints *map[ApiFormat]string `json:"supported_endpoints"`
	// Priority follows the same pointer contract: nil = keep the stored
	// value, non-nil = replace (negative values are clamped to 0).
	Priority       *int               `json:"priority"`
	CapacityPolicy **CapacityPolicy   `json:"capacity_policy"`
	Tags           *map[string]string `json:"tags"`
	Metadata       *UpstreamMetadata  `json:"metadata"`
}

// CheckUpstreamReq is the request to test connectivity to an upstream endpoint.
// The upstream is identified by its database ID; the backend fetches the
// upstream's URL, model name and auth header from the database so that the
// frontend never needs to send credentials or perform cross-origin requests.
type CheckUpstreamReq struct {
	ID int64 `json:"id" binding:"required"`
}

// CheckUpstreamResult is the result of an upstream connectivity test.
// The request summary is masked so that sensitive header values (such as
// API keys) are never leaked to the frontend.
type CheckUpstreamResult struct {
	// Request is the masked request summary (url, method, headers, body).
	Request string `json:"request"`
	// OK indicates whether the upstream returned a success status: 2xx, or
	// 101 for a WebSocket handshake (realtime upstreams).
	OK bool `json:"ok"`
	// Status is the HTTP status code returned by the upstream.
	Status int `json:"status"`
	// StatusText is the HTTP status text returned by the upstream.
	StatusText string `json:"status_text"`
	// Content is the extracted text content from the upstream response.
	Content string `json:"content"`
	// ResponseBody is the raw response body from the upstream.
	ResponseBody string `json:"response_body"`
	// Error is the error message when the test fails (e.g. timeout, network error).
	Error string `json:"error,omitempty"`
}
