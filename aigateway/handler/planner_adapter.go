package handler

import (
	"context"
	"net/http"
	"opencsg.com/csghub-server/aigateway/component/admission"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component"
	"opencsg.com/csghub-server/aigateway/component/securityevents"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
)

// modelResolverAdapter wraps OpenAIHandlerImpl.resolveModelTarget to satisfy
// plan.ModelResolver.  It converts the handler-private *resolvedModelTarget
// to the public *types.ModelTarget so the Planner never depends on handler
// internals.
type modelResolverAdapter struct {
	handler *OpenAIHandlerImpl
}

func (a *modelResolverAdapter) ResolveModelTarget(ctx context.Context, nsUUID, modelID string, headers http.Header, opts plan.ResolveOptions) (*types.ModelTarget, error) {
	resolved, err := a.handler.resolveModelTargetWithOptions(resolveModelTargetWithOptionsReq{
		Ctx:                ctx,
		Caller:             opts.Caller,
		ModelID:            modelID,
		Headers:            headers,
		RequiredUpstreamID: opts.RequiredUpstreamID,
		ClientProtocol:     opts.ClientProtocol,
	})
	if err != nil {
		return nil, err
	}
	return toTypesModelTarget(resolved), nil
}

// contentSafetyAdapter wraps the existing sensitive policy (which exposes the
// Responses-named method CheckResponsesSensitive) to satisfy
// plan.ContentSafetyChecker.  It returns a simplified (bool, string, error)
// contract so the Planner never depends on *rpc.CheckResult.
type contentSafetyAdapter struct {
	handler *OpenAIHandlerImpl
	policy  component.SensitivePolicy
}

func (a *contentSafetyAdapter) Check(ctx context.Context, req plan.ContentSafetyCheckRequest) (bool, string, error) {
	// Whether a request is checked is decided by the model configuration
	// (need_sensitive_check plus the namespace/provider whitelist), not by the
	// protocol: retrieval prompts such as embedding and rerank are checked
	// when their model is enrolled.
	//
	// Speech is the one exception: its handler checks the prompt
	// synchronously in Execute (there is no response-side consumer for an
	// asynchronous verdict), so checking it here would duplicate the call.
	if req.Task == "speech" {
		return false, "", nil
	}

	policy := a.policy
	if a.handler != nil {
		policy = a.handler.policyFor(ctx).sensitive
	}
	shouldCheck, result, err := policy.CheckResponsesSensitive(ctx, types.SensitiveCheckRequest{
		Model:        req.Model,
		PromptText:   req.PromptText,
		UserUUID:     req.TenantID,
		Stream:       req.Streaming,
		Provider:     req.Provider,
		RequestID:    req.RequestID,
		Username:     req.Username,
		SecurityEval: req.SecurityEval,
		Reliable:     req.Reliable,
	})
	if err != nil {
		return false, "", err
	}
	if result == nil {
		return false, "", nil
	}
	if shouldCheck {
		a.recordPromptEvent(ctx, req, result)
	}
	return shouldCheck && result.IsSensitive, result.Reason, nil
}

// recordPromptEvent persists the prompt-check verdict. Ordinary traffic only
// records a block; evaluation traffic also records an allow row so the report
// can distinguish "checked and clean" from "the write failed". A pending or
// skipped verdict is never authoritative — the background check may still
// block, and a skipped prompt was never checked — so neither is recorded as
// allow; the report treats the missing row as detection_unobservable. The plan
// interface keeps its (bool, string, error) contract: only this adapter sees
// the *rpc.CheckResult that carries the policy revision.
func (a *contentSafetyAdapter) recordPromptEvent(ctx context.Context, req plan.ContentSafetyCheckRequest, result *rpc.CheckResult) {
	if a.handler == nil || a.handler.securityEvents == nil {
		return
	}
	if result.Pending || result.Skipped {
		return
	}
	verdict := securityevents.VerdictBlock
	if !result.IsSensitive {
		if !req.SecurityEval {
			return
		}
		verdict = securityevents.VerdictAllow
	}
	var model string
	if req.Model != nil {
		model = req.Model.ID
	}
	var revision int64
	if result.PolicyRevision != nil {
		revision = *result.PolicyRevision
	}
	securityevents.Record(ctx, a.handler.securityEvents, securityevents.Event{
		RequestID:      req.RequestID,
		NamespaceUUID:  req.TenantID,
		Username:       req.Username,
		Model:          model,
		Phase:          securityevents.PhasePrompt,
		Verdict:        verdict,
		Reason:         result.Reason,
		PolicyRevision: revision,
	}, req.Reliable)
}

// newPlannerDeps builds the dependency set needed by plan.NewPlanner from
// an OpenAIHandlerImpl. The openai component satisfies the balance interface.
func newPlannerDeps(h *OpenAIHandlerImpl) plan.PlannerDeps {
	// The per-user rate limiter is a capability of the concrete component,
	// not of the shared OpenAIComponent interface: type-assert it so the
	// interface (and its generated mock) stays untouched. A component
	// without the capability simply disables the check.
	var rateLimitChecker plan.UserRateLimitChecker
	if comp, ok := h.openaiComponent.(admission.UserRateLimitComponent); ok {
		rateLimitChecker = comp
	}
	return plan.PlannerDeps{
		ModelResolver:         &modelResolverAdapter{handler: h},
		BalanceChecker:        h.openaiComponent,
		ContentSafety:         &contentSafetyAdapter{handler: h},
		AdmissionChecker:      newAdmissionChecker(h),
		MetricsEnricher:       metricsEnricherAdapter{},
		TokenPlanQuotaChecker: h.tokenPlanQuotaChecker,
		UserRateLimitChecker:  rateLimitChecker,
	}
}

// metricsEnricherAdapter implements plan.MetricsEnricher by delegating to the
// build-tag-gated SetMetricsModelTarget helper.  In CE builds the helper is a
// no-op, so this adapter is also a no-op.
type metricsEnricherAdapter struct{}

func (metricsEnricherAdapter) SetRequestModel(c *gin.Context, requestModel string) {
	SetMetricsRequestModel(c, requestModel)
}

func (metricsEnricherAdapter) SetModelTarget(c *gin.Context, modelID string, target *types.ModelTarget, isStream bool) {
	var rt *resolvedModelTarget
	if target != nil {
		rt = modelTargetToResolved(target)
	}
	SetMetricsModelTarget(SetMetricsModelParams{
		C:           c,
		ModelID:     modelID,
		ModelTarget: rt,
		IsStream:    isStream,
	})
}

// newOrchestrator builds a fully-wired Orchestrator from an OpenAIHandlerImpl.
// It encapsulates planner dependency wiring (including metrics enrichment and
// capacity admission) and preflight tracing so protocol handlers don't repeat
// boilerplate.
func newOrchestrator(h *OpenAIHandlerImpl) *plan.Orchestrator {
	planner := plan.NewPlanner(newPlannerDeps(h), plan.WithQueueMaxRePlans(h.queueMaxRePlans()))
	if releaser := newAdmissionReleaser(h); releaser != nil {
		return plan.NewOrchestrator(planner, &preflightStarterAdapter{}, releaser)
	}
	// CE: no admission, no lease-release safety net needed.
	return plan.NewOrchestrator(planner, &preflightStarterAdapter{})
}

// queueMaxRePlans returns the configured bound for admission-queue reroute
// re-plans.
func (h *OpenAIHandlerImpl) queueMaxRePlans() int {
	if h.config == nil {
		return 1
	}
	return h.config.AIGateway.CapacityAdmission.QueueMaxRePlans
}

// toTypesModelTarget converts the handler-package-private resolvedModelTarget
// to the types-package ModelTarget.
func toTypesModelTarget(r *resolvedModelTarget) *types.ModelTarget {
	if r == nil {
		return nil
	}
	return &types.ModelTarget{
		Model:          r.Model,
		Upstream:       r.Upstream,
		Target:         r.Target,
		Host:           r.Host,
		ModelName:      r.ModelName,
		AttemptTargets: r.AttemptTargets,
	}
}
