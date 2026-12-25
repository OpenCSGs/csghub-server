package handler

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	commonType "opencsg.com/csghub-server/common/types"
)

// alternateModelResolveReq bundles the inputs needed to resolve and gate-check
// an Auto-routed alternate model during execution-time fallback.
type alternateModelResolveReq struct {
	C                  *gin.Context
	ModelID            string
	PrimaryTarget      *resolvedModelTarget
	Plan               *types.RequestPlan
	ClientProtocol     types.Protocol
	Headers            http.Header
	EdgeFormat         commonType.ApiFormat
	CandidateFilter    types.UpstreamCandidateFilter
	SkipPlanSafetyGate bool
}

// resolveAlternateModelTarget resolves the next Auto-routed model using the
// same Phase 1 CandidateFilter, EdgeFormat, API-key model scope, and plan-phase
// balance/quota/content-safety gates as the initial request.
func (h *OpenAIHandlerImpl) resolveAlternateModelTarget(req alternateModelResolveReq) (*resolvedModelTarget, error) {
	c := req.C
	ctx := c.Request.Context()
	if scope := types.ParseModelScope(httpbase.GetAPIKeyModelScope(c)); len(scope) > 0 && !types.ModelInScope(scope, req.ModelID) {
		return nil, fmt.Errorf("alternate model %q is outside API key model scope", req.ModelID)
	}

	headers := req.Headers
	if headers == nil {
		headers = c.Request.Header
	}
	candidateFilter := req.CandidateFilter
	if candidateFilter == nil && req.Plan != nil {
		candidateFilter = req.Plan.CandidateFilter
	}
	edgeFormat := req.EdgeFormat
	if edgeFormat == "" && req.Plan != nil {
		edgeFormat = req.Plan.EdgeFormat
	}
	if edgeFormat == "" && c.Request != nil {
		edgeFormat = commonType.EdgeInferenceFormat(c.Request)
	}
	if edgeFormat == "" {
		edgeFormat = commonType.ApiFormat(req.ClientProtocol)
	}

	resolved, err := h.resolveModelTargetWithOptions(resolveModelTargetWithOptionsReq{
		Ctx:             ctx,
		Caller:          plan.ModelCallerFromGin(c),
		ModelID:         req.ModelID,
		Headers:         headers,
		ClientProtocol:  commonType.ApiFormat(req.ClientProtocol),
		EdgeFormat:      edgeFormat,
		CandidateFilter: candidateFilter,
	})
	if err != nil {
		return nil, err
	}
	if resolved == nil || resolved.Model == nil {
		return nil, fmt.Errorf("model %q resolved to no target", req.ModelID)
	}
	if req.SkipPlanSafetyGate {
		if !resolved.Model.SkipBalance() && (req.Plan == nil || !req.Plan.BalanceOK) {
			return nil, fmt.Errorf("model %q needs a balance check this request has not made", resolved.Model.ID)
		}
	} else if err := chatAlternateSatisfiesPlanGates(resolved, req.PrimaryTarget, req.Plan); err != nil {
		return nil, err
	}
	if !resolved.Model.SkipBalance() {
		if err := h.openaiComponent.CheckBalance(ctx, httpbase.GetCurrentNamespaceUUID(c), resolved.Model); err != nil {
			return nil, fmt.Errorf("check balance for alternate model %q: %w", resolved.Model.ID, err)
		}
	}
	if h.tokenPlanQuotaChecker != nil {
		if nsUUID := httpbase.GetCurrentNamespaceUUID(c); nsUUID != "" {
			if err := h.tokenPlanQuotaChecker.CheckTokenPlanQuota(ctx, commonType.TokenPlanQuotaReq{
				NsUUID: nsUUID, ModelID: resolved.Model.ID,
			}); err != nil {
				return nil, fmt.Errorf("check token plan quota for alternate model %q: %w", resolved.Model.ID, err)
			}
		}
	}
	return resolved, nil
}

// cloneResolvedModelTarget returns a shallow copy of src with an independent
// Model struct copy so mutating per-attempt fields does not clobber snapshots.
func cloneResolvedModelTarget(src *resolvedModelTarget) *resolvedModelTarget {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Model != nil {
		modelCopy := *src.Model
		cp.Model = &modelCopy
	}
	return &cp
}

// cloneModelTargetForUpstream builds an isolated per-attempt resolvedModelTarget
// pointing at an alternate upstream of base's model without mutating base or
// leaking the previous upstream's credentials or Host override.
func cloneModelTargetForUpstream(base *resolvedModelTarget, upstream commonType.UpstreamConfig) *resolvedModelTarget {
	cp := cloneResolvedModelTarget(base)
	if cp == nil {
		return nil
	}
	prevAuth := strings.TrimSpace(base.Upstream.AuthHeader)
	if cp.Model != nil {
		// Prevent a previous upstream's per-upstream AuthHeader from leaking
		// onto a fallback upstream that has no configured auth header.
		if strings.TrimSpace(upstream.AuthHeader) == "" && prevAuth != "" {
			cp.Model.AuthHead = ""
		}
		cp.Model.Endpoint = upstream.URL
	}
	cp.Upstream = upstream
	cp.Target = upstream.URL
	cp.TokenizerTarget = upstream.URL
	cp.Host = upstreamHostOverride(upstream)
	if cp.Model != nil {
		cp.ModelName = resolveEndpointModelName(cp.Model.ID, upstream)
		applyEndpointOverrides(cp.Model, upstream)
	}
	cp.AttemptTargets = nil
	return cp
}

// sameModelAttemptUpstreams returns the ordered list of upstreams to attempt
// for a resolved model target: the primary upstream first, followed by any
// distinct qualified AttemptTargets when the request is not bound.
func sameModelAttemptUpstreams(target *resolvedModelTarget, bound bool) []commonType.UpstreamConfig {
	if target == nil {
		return nil
	}
	if bound || len(target.AttemptTargets) == 0 {
		return []commonType.UpstreamConfig{target.Upstream}
	}
	upstreams := make([]commonType.UpstreamConfig, 0, 1+len(target.AttemptTargets))
	upstreams = append(upstreams, target.Upstream)
	for _, candidate := range target.AttemptTargets {
		if candidate.ID != 0 && candidate.ID == target.Upstream.ID {
			continue
		}
		if candidate.ID == 0 && strings.TrimSpace(candidate.URL) == strings.TrimSpace(target.Upstream.URL) {
			continue
		}
		upstreams = append(upstreams, candidate)
	}
	return upstreams
}

// restoreRequestHeaders resets c.Request.Header to a fresh clone of baseHeaders
// and clears any trusted upstream auth headers from request context so auth
// headers or proxy-added headers from a previous attempt never leak.
func restoreRequestHeaders(c *gin.Context, baseHeaders http.Header) {
	if c == nil || c.Request == nil || baseHeaders == nil {
		return
	}
	c.Request.Header = baseHeaders.Clone()
	*c.Request = *c.Request.WithContext(types.WithUpstreamAuthHeaders(c.Request.Context(), nil))
}

type inputSafetyScope struct {
	modelID            string
	provider           string
	needSensitiveCheck bool
}

type inputSafetyVerdict struct {
	blocked   bool
	message   string
	sessionID string
}

// inputSafetyCache memoizes prompt content-safety verdicts and their
// associated moderation session IDs per policy scope (model ID + upstream
// provider + enrollment flag) within a single request so same-scope retries
// reuse both verdict and session while provider/model switches run with an
// isolated moderation session ID.
type inputSafetyCache struct {
	verdicts map[inputSafetyScope]inputSafetyVerdict
}

func newInputSafetyCache(primary *resolvedModelTarget, initialSessionID string) *inputSafetyCache {
	cache := &inputSafetyCache{
		verdicts: make(map[inputSafetyScope]inputSafetyVerdict, 2),
	}
	if scope, ok := inputSafetyScopeForTarget(primary); ok {
		cache.verdicts[scope] = inputSafetyVerdict{
			blocked:   false,
			sessionID: initialSessionID,
		}
	}
	return cache
}

func inputSafetyScopeForTarget(target *resolvedModelTarget) (inputSafetyScope, bool) {
	if target == nil || target.Model == nil {
		return inputSafetyScope{}, false
	}
	return inputSafetyScope{
		modelID:            target.Model.ID,
		provider:           target.Upstream.Provider,
		needSensitiveCheck: target.Model.NeedSensitiveCheck,
	}, true
}

func (c *inputSafetyCache) check(h *OpenAIHandlerImpl, ginCtx *gin.Context, meta *types.RequestMetadata, target *resolvedModelTarget) (bool, string, string) {
	scope, ok := inputSafetyScopeForTarget(target)
	if !ok || !scope.needSensitiveCheck || meta == nil {
		return false, "", ""
	}
	if verdict, exists := c.verdicts[scope]; exists {
		return verdict.blocked, verdict.message, verdict.sessionID
	}
	blocked, message, sessionID, cacheable := h.checkFallbackInputSafety(ginCtx, meta, target)
	if cacheable {
		c.verdicts[scope] = inputSafetyVerdict{
			blocked:   blocked,
			message:   message,
			sessionID: sessionID,
		}
	}
	return blocked, message, sessionID
}

type inputSafetyStatus int

const (
	inputSafetyAllow inputSafetyStatus = iota
	inputSafetyBlock
	inputSafetyUnavailable
)

type pendingPromptOutcomeAwaiter interface {
	AwaitPendingPromptCheckOutcome(ctx context.Context, sessionID string) (result *rpc.CheckResult, found bool, completed bool)
}

func (h *OpenAIHandlerImpl) checkFallbackInputSafety(c *gin.Context, meta *types.RequestMetadata, target *resolvedModelTarget) (blocked bool, message string, sessionID string, cacheable bool) {
	status, msg, sid, ok := h.checkFallbackInputSafetyWithAwait(c, meta, target, false)
	return status == inputSafetyBlock, msg, sid, ok
}

// checkFallbackInputSafetyWithAwait runs prompt content safety against target's
// model and provider under a dedicated moderation session ID. Protocols whose
// response writers do not await asynchronous prompt verdicts (such as Messages)
// pass awaitAsync=true so a Pending verdict is resolved before forwarding and
// unavailable/unfinished verdicts are explicitly distinguished from allow.
func (h *OpenAIHandlerImpl) checkFallbackInputSafetyWithAwait(c *gin.Context, meta *types.RequestMetadata, target *resolvedModelTarget, awaitAsync bool) (status inputSafetyStatus, message string, sessionID string, cacheable bool) {
	if h == nil || c == nil || meta == nil || target == nil || target.Model == nil || !target.Model.NeedSensitiveCheck {
		return inputSafetyAllow, "", "", true
	}
	promptText := meta.PromptText()
	if promptText == "" {
		return inputSafetyAllow, "", "", true
	}
	policy := h.policyFor(c.Request.Context()).sensitive
	if policy == nil {
		return inputSafetyAllow, "", "", true
	}
	// Allocate a dedicated moderation session ID for each distinct policy scope
	// so concurrent in-flight async prompt checks never collide in
	// moderationImpl.pendingPromptChecks or bind another scope's verdict to
	// this attempt's response writer.
	scopeSessionID := uuid.NewString()
	checkCtx := types.WithModerationSessionID(c.Request.Context(), scopeSessionID)
	adapter := &contentSafetyAdapter{handler: h, policy: policy}
	verdict, msg, err := adapter.CheckDetailed(checkCtx, plan.ContentSafetyCheckRequest{
		Model:        target.Model,
		PromptText:   promptText,
		TenantID:     meta.TenantID,
		Username:     meta.UserID,
		RequestID:    plan.EvalRequestID(c),
		SecurityEval: plan.SecurityEvalRequested(c),
		Reliable:     plan.SecurityEvalReliable(c),
		Task:         meta.Task,
		Streaming:    meta.Streaming,
		Provider:     target.Upstream.Provider,
	})
	if err != nil {
		slog.WarnContext(c.Request.Context(), "fallback input sensitive check error",
			slog.String("model_id", target.Model.ID),
			slog.String("provider", target.Upstream.Provider),
			slog.Any("error", err))
	}
	switch verdict {
	case types.InputSafetyVerdictNotRequired:
		return inputSafetyAllow, "", "", true
	case types.InputSafetyVerdictAllow:
		return inputSafetyAllow, msg, scopeSessionID, true
	case types.InputSafetyVerdictBlock:
		return inputSafetyBlock, msg, scopeSessionID, true
	case types.InputSafetyVerdictPending:
		if awaitAsync {
			st, asyncMsg := h.awaitPendingPromptOutcome(checkCtx, scopeSessionID, true)
			if st == inputSafetyUnavailable {
				return inputSafetyUnavailable, asyncMsg, "", false
			}
			return st, asyncMsg, scopeSessionID, true
		}
		return inputSafetyAllow, "", scopeSessionID, true
	default:
		// InputSafetyVerdictUnavailable (RPC error, nil result, or Skipped)
		// is never grounded as allow and must never be cached.
		if awaitAsync {
			return inputSafetyUnavailable, "content safety check unavailable", "", false
		}
		return inputSafetyAllow, "", "", false
	}
}

// awaitPendingPromptOutcome resolves an in-flight asynchronous prompt check.
// When requireFound is true (the caller just received Pending=true), a missing
// awaiter or missing tracking entry is reported as inputSafetyUnavailable so
// the caller never mistakes an unverified check for an explicit allow.
func (h *OpenAIHandlerImpl) awaitPendingPromptOutcome(ctx context.Context, sessionID string, requireFound bool) (inputSafetyStatus, string) {
	if h == nil || sessionID == "" {
		if requireFound {
			return inputSafetyUnavailable, "content safety check unavailable"
		}
		return inputSafetyAllow, ""
	}
	mod := h.policyFor(ctx).moderation
	if mod == nil {
		if requireFound {
			return inputSafetyUnavailable, "content safety check unavailable"
		}
		return inputSafetyAllow, ""
	}
	awaiter, ok := mod.(pendingPromptOutcomeAwaiter)
	if !ok {
		if requireFound {
			return inputSafetyUnavailable, "content safety check unavailable"
		}
		return inputSafetyAllow, ""
	}
	res, found, completed := awaiter.AwaitPendingPromptCheckOutcome(ctx, sessionID)
	if !found {
		if requireFound {
			return inputSafetyUnavailable, "content safety check unavailable"
		}
		return inputSafetyAllow, ""
	}
	if !completed {
		return inputSafetyUnavailable, "content safety check unavailable"
	}
	verdict, reason := classifyContentSafetyResult(true, res, nil)
	switch verdict {
	case types.InputSafetyVerdictAllow:
		return inputSafetyAllow, ""
	case types.InputSafetyVerdictBlock:
		return inputSafetyBlock, reason
	default:
		return inputSafetyUnavailable, "content safety check unavailable"
	}
}
