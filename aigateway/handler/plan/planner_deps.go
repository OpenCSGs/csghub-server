package plan

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

// ModelResolver resolves a model ID to a concrete upstream target.
// The handler package provides an adapter that wraps its private
// resolveModelTarget and converts to *types.ModelTarget.
//
// ResolveOptions carries optional parameters that some protocols need
// during model resolution (e.g. Responses passes RequiredUpstreamID so
// that previous_response_id routing pins the request to the original
// upstream).  Most protocols leave it zero-valued.
type ModelResolver interface {
	ResolveModelTarget(ctx context.Context, nsUUID, modelID string, headers http.Header, opts ResolveOptions) (*types.ModelTarget, error)
}

// ResolveOptions passes protocol-specific model resolution hints from
// the Extract phase through the Planner to the ModelResolver adapter.
type ResolveOptions struct {
	// RequiredUpstreamID forces the resolver to select the upstream with
	// this ID.  Used by the Responses protocol when the client supplies a
	// previous_response_id whose original upstream must be reused.
	RequiredUpstreamID int64
	// ClientProtocol is the inference API format the client is calling with.
	// The resolver uses it to prefer upstreams that natively support the
	// format. Empty when the caller does not do protocol-aware resolution
	// (e.g. multimodal tasks).
	ClientProtocol  commontypes.ApiFormat
	EdgeFormat      commontypes.ApiFormat
	CandidateFilter types.UpstreamCandidateFilter
	// Caller identifies who is calling, for model access whitelist
	// enforcement during model resolution.
	Caller *commontypes.GatewayWhitelistCaller
}

// CandidateFailure identifies a model-local eligibility failure that ranked
// routing can skip. Infrastructure and request failures must escape directly.
type CandidateFailure struct {
	Err error
}

func (e *CandidateFailure) Error() string { return e.Err.Error() }
func (e *CandidateFailure) Unwrap() error { return e.Err }

// AutoModelSelector backs the virtual model that stands for automatic
// model selection.  AutoModelID returns "" when the feature is not
// configured, in which case the Planner never consults the selector and
// the virtual model ID is just an unknown model like any other.
type AutoModelSelector interface {
	AutoModelID() string
	ResolveAutoModel(ctx context.Context, req types.AutoRouteRequest) (*types.AutoRouteDecision, error)
}

// BalanceChecker verifies that the tenant has sufficient balance.
type BalanceChecker interface {
	CheckBalance(ctx context.Context, nsUUID string, model *types.Model) error
}

// TokenPlanQuotaChecker verifies that the tenant's active token plan
// subscription still has allowance for one concrete model. The Planner runs
// it after the model has been resolved — so automatic routing has already
// replaced the virtual model with the one that will serve the turn — and
// next to the balance check.
//
// An implementation must return *types.TokenPlanQuotaExceededError when the
// plan's per-model quota is exhausted, and any other error for an
// infrastructure failure (for example the accounting service being
// unavailable). The Planner maps the former to PlanErrQuotaExceeded (HTTP
// 429) and the latter to an internal error. A nil checker skips the check
// entirely (the CE build); a tenant without an active token plan
// subscription must be allowed through.
type TokenPlanQuotaChecker interface {
	CheckTokenPlanQuota(ctx context.Context, req commontypes.TokenPlanQuotaReq) error
}

// UserRateLimitChecker enforces the per-user rate limit (RPM/TPM) configured
// at the model or gateway-global level, for the resolved model target.
//
// CheckUserRateLimit runs once per request on the first plan round, after
// the balance check and before capacity admission. It ATOMICALLY checks the
// policy and consumes one unit of the user's RPM budget when allowed (a
// hard limit: concurrent bursts cannot overshoot). The consumption is final
// regardless of the later admission outcome — a deliberate product
// trade-off: when the user's RPM passes but the upstream capacity rejects,
// the upstream is saturated, and charging every attempt against the user's
// budget damps the retry storm against the already-pressured upstream
// instead of letting it amplify. Rejections BY the check itself reserve
// nothing.
//
// An implementation must return *types.UserRateLimitExceededError when the
// user is over the limit, and fail open (return nil) on infrastructure
// failures: a rate limiter outage must never take the gateway down. A nil
// checker skips the check entirely.
type UserRateLimitChecker interface {
	CheckUserRateLimit(ctx context.Context, meta *types.RequestMetadata, mt *types.ModelTarget) error
}

// AdmissionChecker enforces capacity admission (CapacityPolicy) for the
// resolved model target. It runs BEFORE the content-safety check (step 7 vs
// 8): the sensitive check is the expensive Plan-phase step (whitelist query
// + moderation RPC) and should only be paid by requests that have the
// capacity to run; and the safety gate's whitelist targets are built from
// the upstream provider, so admission (which may re-select the upstream)
// must settle the final target first.
//
// Boundary: the Router owns the candidate set ("where should this request
// go"); the checker only evaluates feasibility within that set ("can it be
// accepted"). When the preferred upstream is infeasible and re-selection is
// allowed (no pinned upstream, no session affinity), the checker may return
// an outcome whose ReSelectedTarget points at another candidate — it must
// never build a candidate set of its own.
type AdmissionChecker interface {
	CheckAdmission(ctx context.Context, meta *types.RequestMetadata, mt *types.ModelTarget) (*types.AdmissionOutcome, error)
}

// AdmissionReleaser is the Orchestrator's safety net: it finalizes the
// admission lease still recorded on the plan after the Execute phase returns
// (including error/panic paths). The usage commit paths finalize the same
// lease first with usage — both are idempotent.
type AdmissionReleaser interface {
	ReleaseAdmission(c *gin.Context, p *types.RequestPlan)
}

// ContentSafetyCheckRequest carries the inputs of the plan-phase prompt
// content safety check.
type ContentSafetyCheckRequest struct {
	// Model is the final resolved model target the request will run on.
	Model *types.Model
	// PromptText is the flattened prompt to check.
	PromptText string
	// TenantID is the namespace/user uuid the request is attributed to.
	TenantID string
	// Username is the caller's login name, recorded with security events.
	Username string
	// RequestID is the id security events are keyed by; see EvalRequestID.
	RequestID string
	// SecurityEval marks traffic from a security-evaluation job: the check
	// records an allow row when it finds nothing, so the report can tell
	// "checked and clean" from "write failed".
	SecurityEval bool
	// Reliable asks for the synchronous event write path; only trusted
	// evaluation callers set it (see SecurityEvalReliable).
	Reliable bool
	// Task is the protocol task name (e.g. "chat", "responses").
	Task string
	// Streaming reports whether the request expects a streamed response.
	Streaming bool
	// Provider is the final upstream's provider (feeds the whitelist targets).
	Provider string
}

// ContentSafetyChecker checks prompt text for sensitive content.
// Returns (isSensitive, message, error). The handler adapter converts
// *rpc.CheckResult to this simplified contract so the Planner never
// depends on the rpc package.
//
// The task parameter identifies the protocol for the adapter, which delegates
// to the policy for every task and lets the model configuration decide. Tasks
// whose handler checks the prompt itself in Execute (speech, and the media
// generation tasks that never reach this check) are skipped to avoid a
// duplicate moderation call.
type ContentSafetyChecker interface {
	Check(ctx context.Context, req ContentSafetyCheckRequest) (bool, string, error)
}

// detailedContentSafetyChecker is optionally implemented by ContentSafetyChecker
// adapters that distinguish not-required, explicit allow, pending async, block,
// and unavailable states without changing the public ContentSafetyChecker contract.
type detailedContentSafetyChecker interface {
	CheckDetailed(ctx context.Context, req ContentSafetyCheckRequest) (types.InputSafetyVerdict, string, error)
}

// CodedError is implemented by errors that carry a structured error code.
// The handler package's modelTargetError implements this method so the
// Planner can categorize errors via errors.As without depending on the
// concrete private type.
type CodedError interface {
	ModelErrorCode() string
}
