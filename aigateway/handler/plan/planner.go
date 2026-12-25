package plan

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/gin-gonic/gin"

	"opencsg.com/csghub-server/aigateway/handler/protocol"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	commontypes "opencsg.com/csghub-server/common/types"
)

// plannerImpl is the protocol-agnostic request planner.  It is shared across
// all inference protocols in the aigateway module: every request goes through
// the same model resolution, routing, balance, quota, and content-safety
// checks.
//
// If the Planner decides a request must not proceed (model not found,
// insufficient balance, protocol disabled, sensitive content),
// it returns a non-nil error together with a partially populated RequestPlan
// whose ErrorCode identifies the category.  The Orchestrator passes this to
// the protocol handler's HandlePlanError so it can render the correct
// protocol-specific error response.
type plannerImpl struct {
	modelResolver     ModelResolver
	balanceChecker    BalanceChecker
	contentSafety     ContentSafetyChecker
	admissionChecker  AdmissionChecker
	metricsEnricher   MetricsEnricher
	autoModelSelector AutoModelSelector
	// tokenPlanQuotaChecker enforces the per-model token allowance of a
	// tenant's active token plan subscription. Nil disables the check (the
	// CE build, or a gateway with no accounting service configured).
	tokenPlanQuotaChecker TokenPlanQuotaChecker
	// userRateLimitChecker enforces the per-user RPM/TPM rate limits
	// configured at the model or gateway-global level. Nil disables the
	// check (no policy configured anywhere).
	userRateLimitChecker UserRateLimitChecker
	// queueMaxRePlans bounds the re-plans triggered by an admission reroute
	// (an upstream turned unavailable while the request waited in its
	// reservation queue). The queue never picks another upstream itself;
	// the re-plan re-runs the full Router→Admission sequence against a
	// fresh candidate set.
	queueMaxRePlans int
}

// PlannerDeps bundles the Planner's dependencies so the set can grow
// without breaking every call site.  AdmissionChecker and AutoModelSelector
// are optional: when either is nil that step is simply skipped.
type PlannerDeps struct {
	ModelResolver         ModelResolver
	BalanceChecker        BalanceChecker
	ContentSafety         ContentSafetyChecker
	AdmissionChecker      AdmissionChecker
	MetricsEnricher       MetricsEnricher
	AutoModelSelector     AutoModelSelector
	TokenPlanQuotaChecker TokenPlanQuotaChecker
	UserRateLimitChecker  UserRateLimitChecker
}

// PlannerOption customizes optional planner behavior.
type PlannerOption func(*plannerImpl)

// WithQueueMaxRePlans sets how many times the planner re-runs the plan when
// admission signals a reroute (queued request's upstream went unavailable).
// Values <= 0 keep the default of 1.
func WithQueueMaxRePlans(n int) PlannerOption {
	return func(p *plannerImpl) {
		if n > 0 {
			p.queueMaxRePlans = n
		}
	}
}

// NewPlanner constructs a Planner from its dependencies.  The handler
// package provides concrete adapters at the composition root.
func NewPlanner(deps PlannerDeps, opts ...PlannerOption) Planner {
	p := &plannerImpl{
		modelResolver:         deps.ModelResolver,
		balanceChecker:        deps.BalanceChecker,
		contentSafety:         deps.ContentSafety,
		admissionChecker:      deps.AdmissionChecker,
		metricsEnricher:       deps.MetricsEnricher,
		autoModelSelector:     deps.AutoModelSelector,
		tokenPlanQuotaChecker: deps.TokenPlanQuotaChecker,
		userRateLimitChecker:  deps.UserRateLimitChecker,
		queueMaxRePlans:       1,
	}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// Plan produces a RequestPlan from the RequestMetadata.
func (p *plannerImpl) Plan(c *gin.Context, meta *types.RequestMetadata) (*types.RequestPlan, error) {
	meta.EdgeFormat = commontypes.EdgeInferenceFormat(c.Request)
	// 0. Automatic model selection.  It runs once for the request, ahead
	// of any re-plan: a reroute is about an upstream of the chosen model
	// going away, not about the choice itself, and by then the model has
	// already been named.
	// Model is still the raw request field here. Preserve it for metrics
	// before automatic routing (below) replaces it with the concrete model,
	// so the request_model dimension stays the model the client asked for.
	if meta.RequestModel == "" {
		meta.RequestModel = meta.Model
	}
	if p.metricsEnricher != nil {
		p.metricsEnricher.SetRequestModel(c, meta.RequestModel)
	}
	// Publish the requested model on the request context so the metering event
	// built after the response is attributed to the model the client named
	// (e.g. the virtual "auto" model) while the serving model stays in the
	// event's customer/model dimension.
	c.Request = c.Request.WithContext(types.WithRequestModel(c.Request.Context(), meta.RequestModel))
	// User-tag queue priority: the user-tags middleware resolved the caller's
	// upstream channel priority into the request context; carry it onto the
	// metadata so the admission checker can merge it with the API key's
	// priority scope (the tag dominates in both directions, see
	// ResolveQueuePriority). Set once here — meta is the same struct across
	// the re-plan loop below.
	meta.UserPriority = httpbase.GetCurrentUserPriority(c)

	if provider, ok := meta.ParsedBody.(types.UpstreamFilterProvider); ok && CandidateFilteringEnabled && meta.CandidateFilter == nil {
		meta.CandidateFilter = provider.UpstreamCandidateFilter()
	}

	routed := &types.RequestPlan{}
	if err := p.applyAutoModel(c, meta, routed); err != nil {
		return routed, err
	}

	for attempt := 0; ; attempt++ {
		if attempt != 0 || routed.ModelTarget == nil {
			_ = WithGinStageSpan(c, "upstream_routing_facts", func() error {
				attachUpstreamRoutingFacts(c, meta)
				return nil
			})
		}
		pl, err, reroute := p.planOnce(c, meta, attempt, routed.ModelTarget)
		// planOnce builds a fresh plan each time, so the decision taken
		// above is carried onto whichever plan is returned.
		if pl != nil {
			pl.AutoRoute = routed.AutoRoute
		}
		if !reroute {
			return pl, err
		}
		// Admission reroute: the upstream the ticket was queued on turned
		// unavailable while waiting. Re-run the whole plan against a fresh
		// candidate set (resolution re-filters by availability); the
		// ticket was already cancelled by the queue.
		slog.InfoContext(c.Request.Context(), "admission queue reroute, re-planning",
			slog.String("model", meta.Model), slog.Int("attempt", attempt+1))
		if attempt >= p.queueMaxRePlans {
			pl.ErrorCode = types.PlanErrModelUnavailable
			return pl, fmt.Errorf("model upstream became unavailable while the request was queued")
		}
	}
}

func (p *plannerImpl) planOnce(c *gin.Context, meta *types.RequestMetadata, attempt int, initialTarget *types.ModelTarget) (pl *types.RequestPlan, err error, reroute bool) {
	ctx := c.Request.Context()
	pl = &types.RequestPlan{
		CandidateFilter:    protocolCandidateFilter(meta),
		EdgeFormat:         meta.EdgeFormat,
		RequiredUpstreamID: meta.RequiredUpstreamID,
	}

	// 1. Model Resolution.  Automatic model selection already ran in Plan,
	// so meta.Model names a concrete model here and ctx carries whichever
	// decision produced it.
	if scope := types.ParseModelScope(httpbase.GetAPIKeyModelScope(c)); len(scope) > 0 && !types.ModelInScope(scope, meta.Model) {
		// Attribute the rejected request the same way the not-found path
		// does: with the requested model ID and no resolved target.
		if p.metricsEnricher != nil {
			p.metricsEnricher.SetModelTarget(c, meta.Model, nil, meta.MetricsStreaming())
		}
		return pl, rejectUnknownModel(pl, meta.Model), false
	}
	mt := initialTarget
	if attempt != 0 || mt == nil {
		resolveCtx, endResolve := StartPreflightStage(ctx, "resolve_model")
		mt, err = p.modelResolver.ResolveModelTarget(resolveCtx, meta.TenantID, meta.Model, meta.Headers, modelResolveOptions(c, meta))
		endResolve(err)
	}
	// Enrich metrics with the resolved model target right after resolution,
	// before error checking.  When resolution fails (mt == nil) the enricher
	// falls back to the requested model ID so the error is still attributed.
	if p.metricsEnricher != nil {
		p.metricsEnricher.SetModelTarget(c, meta.Model, mt, meta.MetricsStreaming())
	}
	if err != nil {
		pl.ErrorCode = categorizePlanError(err)
		return pl, err, false
	}
	if mt == nil {
		return pl, rejectUnknownModel(pl, meta.Model), false
	}
	pl.ModelTarget = mt

	// 2. Protocol Routing. The helper also resolves the backend URL and
	// rejects disabled protocol/upstream combinations (steps 3 and 5 of the
	// original inline flow).
	if err := applyProtocolRouting(pl, meta, mt); err != nil {
		if pl.ErrorCode == types.PlanErrDisabled {
			return pl, err, false
		}
		pl.ErrorCode = types.PlanErrUnknown
		return pl, err, false
	}

	if err := p.checkBilling(ctx, pl, meta); err != nil {
		return pl, err, false
	}

	// 5. Per-user rate limit (RPM/TPM) — only on the FIRST plan round, so an
	// admission-queue reroute re-plan never double-counts the request. The
	// check atomically CONSUMES one unit of the user's RPM budget when
	// allowed (hard limit) and runs BEFORE capacity admission: a user over
	// their own limit must not occupy upstream capacity. The consumption is
	// final regardless of the admission outcome (deliberate product
	// trade-off: charging every attempt against a saturated upstream damps
	// retry storms — see the admission package documentation). TPM commits
	// after Execute from the actual usage (RecordUsageFromTokenUsage).
	if attempt == 0 {
		if err := p.checkUserRateLimit(ctx, pl, meta, mt); err != nil {
			return pl, err, false
		}
	}

	// 7. Capacity admission control — the first backpressure layer in front
	// of the runtimes. It runs BEFORE the content-safety check for two
	// reasons:
	//   - The sensitive check is the expensive step (whitelist query +
	//     moderation RPC): requests that have no capacity to run should not
	//     pay for it.
	//   - A capacity re-selection MUST happen before the sensitive check:
	//     the check's whitelist targets are built from the upstream
	//     provider, so it must observe the FINAL upstream, not the
	//     router-picked one that admission may replace.
	// A sensitive rejection after acquire releases the just-acquired lease
	// immediately (Orchestrator safety net / error return paths), so a
	// policy-blocked request never queues on upstream capacity. The RPM
	// counter keeps its one immutable increment — the attempt genuinely
	// reached the upstream's admission gate.
	if p.admissionChecker != nil && (shouldAdmitCapacity(meta.Task) || mt.Upstream.Source == commontypes.UpstreamSourceLite) {
		admissionCtx, endAdmission := StartPreflightStage(ctx, "capacity_admission")
		outcome, admissionErr := p.admissionChecker.CheckAdmission(admissionCtx, meta, mt)
		endAdmission(admissionErr)
		if admissionErr != nil {
			// Checker programming errors surface as internal errors; the
			// checker itself never fails on Redis issues (fail-open).
			pl.ErrorCode = types.PlanErrInternal
			return pl, admissionErr, false
		}
		if outcome != nil && outcome.Decision != nil {
			var reroute bool
			var admissionErr error
			pl, mt, admissionErr, reroute = p.applyAdmissionOutcome(pl, meta, mt, outcome)
			if reroute {
				return pl, nil, true
			}
			if admissionErr != nil {
				return pl, admissionErr, false
			}
		}
	}

	// 8. Content-safety check (input) — runs against the FINAL upstream
	// (possibly admission-re-selected above; its provider feeds the
	// whitelist targets), and only for requests that passed admission, so
	// the expensive moderation RPC is never paid for requests that had no
	// capacity to run anyway.
	// Gate on model enrollment before calling meta.PromptText() so disabled
	// models never pay for flattening large JSON inputs into a prompt string.
	if !p.shouldCheckContentSafety(mt.Model, meta.Task) {
		pl.InputSafetyVerdict = types.InputSafetyVerdictNotRequired
	} else if promptText := meta.PromptText(); promptText == "" {
		pl.InputSafetyVerdict = types.InputSafetyVerdictNotRequired
	} else {
		safetyReq := ContentSafetyCheckRequest{
			Model:        mt.Model,
			PromptText:   promptText,
			TenantID:     meta.TenantID,
			Username:     meta.UserID,
			RequestID:    EvalRequestID(c),
			SecurityEval: SecurityEvalRequested(c),
			Reliable:     SecurityEvalReliable(c),
			Task:         meta.Task,
			Streaming:    meta.Streaming,
			Provider:     mt.Upstream.Provider,
		}
		var (
			verdict  types.InputSafetyVerdict
			message  string
			checkErr error
		)
		safetyCtx, endSafety := StartPreflightStage(ensureModerationSessionID(c), "content_safety")
		if detailed, ok := p.contentSafety.(detailedContentSafetyChecker); ok {
			verdict, message, checkErr = detailed.CheckDetailed(safetyCtx, safetyReq)
		} else {
			var isSensitive bool
			isSensitive, message, checkErr = p.contentSafety.Check(safetyCtx, safetyReq)
			switch {
			case checkErr != nil:
				verdict = types.InputSafetyVerdictUnavailable
			case isSensitive:
				verdict = types.InputSafetyVerdictBlock
			default:
				verdict = types.InputSafetyVerdictAllow
			}
		}
		endSafety(checkErr)
		if checkErr != nil {
			slog.WarnContext(ctx, "planner sensitive check error", slog.Any("error", checkErr))
			pl.InputSafetyVerdict = types.InputSafetyVerdictUnavailable
		} else if verdict == types.InputSafetyVerdictBlock {
			pl.Safety = &types.SafetyDecision{IsSensitive: true, Message: message}
			pl.InputSafetyVerdict = types.InputSafetyVerdictBlock
			pl.ErrorCode = types.PlanErrSensitive
			return pl, fmt.Errorf(types.MsgContentBlocked), false
		} else {
			pl.InputSafetyVerdict = verdict
		}
	}

	return pl, nil, false
}

// shouldCheckContentSafety performs an in-memory fast gate before extracting
// meta.PromptText(). Models with NeedSensitiveCheck == false (and tasks
// exempted by the safety adapter, such as speech) skip prompt flattening.
func (p *plannerImpl) shouldCheckContentSafety(model *types.Model, task string) bool {
	if p.contentSafety == nil || model == nil || !model.NeedSensitiveCheck {
		return false
	}
	if gate, ok := p.contentSafety.(interface {
		NeedsCheck(model *types.Model, task string) bool
	}); ok {
		return gate.NeedsCheck(model, task)
	}
	return true
}

// checkBilling overlaps independent reads while preserving quota error
// precedence. A balance error alone cannot cancel the quota read because
// that would mask exhausted allowances and quota infrastructure failures.
func (p *plannerImpl) checkBilling(ctx context.Context, pl *types.RequestPlan, meta *types.RequestMetadata) error {
	model := pl.ModelTarget.Model
	tenant := meta.TenantID
	if model.SkipBalance() {
		err := p.checkTokenPlanQuota(ctx, pl, meta)
		pl.BalanceOK = err == nil
		return err
	}
	checkBalance := func(ctx context.Context) error {
		balanceCtx, endBalance := StartPreflightStage(ctx, "balance_check")
		err := p.balanceChecker.CheckBalance(balanceCtx, tenant, model)
		endBalance(err)
		return err
	}
	var balanceErr error
	if p.tokenPlanQuotaChecker == nil || tenant == "" {
		balanceErr = checkBalance(ctx)
	} else {
		type outcome struct {
			err        error
			panicValue any
		}
		balanceCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan outcome, 1)
		go func() {
			result := outcome{}
			defer func() {
				result.panicValue = recover()
				done <- result
			}()
			result.err = checkBalance(balanceCtx)
		}()
		if err := p.checkTokenPlanQuota(ctx, pl, meta); err != nil {
			return err
		}
		result := <-done
		if result.panicValue != nil {
			panic(result.panicValue)
		}
		balanceErr = result.err
	}
	if balanceErr != nil {
		pl.ErrorCode = categorizePlanError(balanceErr)
		return balanceErr
	}
	pl.BalanceOK = true
	return nil
}

// checkTokenPlanQuota enforces the per-model token allowance of the tenant's
// active token plan subscription for the plan's resolved target. It returns
// nil when the request may proceed; otherwise it sets the plan's ErrorCode --
// PlanErrQuotaExceeded for an exhausted allowance, PlanErrInternal for an
// infrastructure failure (an accounting outage must never be reported to the
// client as quota exhaustion) -- and returns the error for the caller to
// propagate.
//
// The lookup is keyed on the resolved model's public ID rather than the raw
// request string, so aliases, legacy IDs and the automatic-routing choice are
// all canonicalized to the model that will actually serve the turn. The
// requested ID is only a fallback for the abnormal case where resolution left
// the resolved ID unset. A nil checker (editions without token plans) or a
// request without a tenant allows the request through.
func (p *plannerImpl) checkTokenPlanQuota(ctx context.Context, pl *types.RequestPlan, meta *types.RequestMetadata) error {
	if p.tokenPlanQuotaChecker == nil || meta.TenantID == "" {
		return nil
	}

	quotaModelID := meta.Model
	if mt := pl.ModelTarget; mt != nil && mt.Model != nil && mt.Model.ID != "" {
		quotaModelID = mt.Model.ID
	}

	quotaCtx, endQuota := StartPreflightStage(ctx, "token_plan_quota")
	err := p.tokenPlanQuotaChecker.CheckTokenPlanQuota(quotaCtx, commontypes.TokenPlanQuotaReq{
		NsUUID:  meta.TenantID,
		ModelID: quotaModelID,
	})
	endQuota(err)
	if err == nil {
		return nil
	}

	if _, ok := errors.AsType[*types.TokenPlanQuotaExceededError](err); ok {
		pl.ErrorCode = types.PlanErrQuotaExceeded
	} else {
		pl.ErrorCode = types.PlanErrInternal
	}
	return err
}

// checkUserRateLimit enforces the per-user RPM/TPM rate limit configured at
// the model or gateway-global level for the plan's resolved target. It
// returns nil when the request may proceed; otherwise it sets the plan's
// ErrorCode -- PlanErrUserRateLimitExceeded for an exhausted user limit,
// PlanErrInternal for an unexpected checker failure (which the limiter
// itself should never produce: Redis outages fail open) -- and returns the
// error for the caller to propagate.
func (p *plannerImpl) checkUserRateLimit(ctx context.Context, pl *types.RequestPlan, meta *types.RequestMetadata, mt *types.ModelTarget) error {
	if p.userRateLimitChecker == nil {
		return nil
	}
	rateLimitCtx, endRateLimit := StartPreflightStage(ctx, "user_rate_limit")
	err := p.userRateLimitChecker.CheckUserRateLimit(rateLimitCtx, meta, mt)
	endRateLimit(err)
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*types.UserRateLimitExceededError](err); ok {
		pl.ErrorCode = types.PlanErrUserRateLimitExceeded
	} else {
		pl.ErrorCode = types.PlanErrInternal
	}
	return err
}

// applyAdmissionOutcome folds one admission decision into the plan. It
// returns the (plan, effective model target, error, reroute) tuple for
// planOnce:
//
//   - reroute: the queued ticket was cancelled because its upstream turned
//     unavailable while waiting — planOnce re-runs the whole plan (bounded).
//   - denied: the request must not proceed (queue full / queue timeout /
//     capacity), with the plan ErrorCode chosen per rejection reason.
//   - admitted: the plan carries the lease; when admission re-selected a
//     different upstream, protocol routing is re-applied for the new target
//     and the returned target pointer is advanced so the content-safety
//     check in the caller sees the FINAL upstream (its provider feeds the
//     whitelist targets).
func (p *plannerImpl) applyAdmissionOutcome(pl *types.RequestPlan, meta *types.RequestMetadata, mt *types.ModelTarget, outcome *types.AdmissionOutcome) (*types.RequestPlan, *types.ModelTarget, error, bool) {
	decision := outcome.Decision
	// Record the decision on the plan for both observability and the
	// Orchestrator's lease-release safety net.
	pl.Admission = decision
	// Queue metrics are recorded ONLY for requests that actually entered a
	// reservation queue (Queued); immediate admits, queue-full rejections and
	// non-queue rejections must not dilute the queue statistics. The wait
	// accumulates across plan rounds (reroute re-plans run admission again;
	// the per-request event must carry the TOTAL wait).
	if decision.Queued {
		meta.QueueWaitMs += decision.QueueWaitMs
		if decision.QueueDepth > meta.QueueDepth {
			meta.QueueDepth = decision.QueueDepth
		}
	}
	if decision.Action == types.AdmissionReroute {
		// The queued ticket was cancelled because its upstream turned
		// unavailable while waiting; the planner re-runs the plan (bounded
		// by queueMaxRePlans). No lease is held.
		return pl, mt, nil, true
	}
	if decision.Action != types.AdmissionAdmit {
		switch decision.Reason {
		case types.AdmissionReasonQueueTimeout:
			pl.ErrorCode = types.PlanErrQueueTimeout
		case types.AdmissionReasonQueueCancelled:
			pl.ErrorCode = types.PlanErrQueueCancelled
		default:
			pl.ErrorCode = types.PlanErrCapacityExceeded
		}
		return pl, mt, &types.AdmissionDeniedError{Decision: decision}, false
	}
	// Capacity-aware fallback: the admission layer re-selected a different
	// upstream of the same candidate set. Re-apply the protocol routing for
	// the new target and update the plan — BEFORE the sensitive check below,
	// so the safety gate sees the final upstream (its provider feeds the
	// whitelist targets).
	if outcome.ReSelectedTarget != nil {
		if err := applyProtocolRouting(pl, meta, outcome.ReSelectedTarget); err != nil {
			pl.ErrorCode = types.PlanErrModelUnavailable
			return pl, mt, err, false
		}
		pl.ModelTarget = outcome.ReSelectedTarget
		// BackendURL is already set by applyProtocolRouting above; do not
		// overwrite it with the raw upstream URL.
		return pl, outcome.ReSelectedTarget, nil, false
	}
	return pl, mt, nil, false
}

// shouldAdmitCapacity reports whether the task participates in capacity
// admission. All known token-generating and modal tasks are gated (the
// all-modalities rollout): text tasks reserve from the text estimate, media
// tasks are admitted without a TPM reservation (their parsed bodies report
// multimodal content). Unknown tasks bypass admission — they have no
// modality-specific eligibility review yet.
func shouldAdmitCapacity(task string) bool {
	switch task {
	case "chat", "responses", "messages", "text-to-image",
		"embedding", "rerank", "speech",
		"audio", "ocr", "text-to-video", "systemone", "decisions",
		"zero-shot-object-detection", "mask-generation":
		return true
	default:
		return false
	}
}

// ApplyProtocolRouting resolves the client protocol against mt and populates
// pl's routing fields (RouteMode, AdapterKind, UpstreamProtocol, UpstreamCap,
// BackendURL). Exported so execution-time fallback paths reuse the planner's
// exact routing rules without duplicating them.
func ApplyProtocolRouting(pl *types.RequestPlan, meta *types.RequestMetadata, mt *types.ModelTarget) error {
	return applyProtocolRouting(pl, meta, mt)
}

// ProtocolCandidateFilter wraps meta.CandidateFilter with generic protocol
// routing checks so execution-time alternate resolution enforces the same
// compatibility gate as initial planning.
func ProtocolCandidateFilter(meta *types.RequestMetadata) types.UpstreamCandidateFilter {
	return protocolCandidateFilter(meta)
}

// applyProtocolRouting resolves the client protocol against the upstream,
// stores the routing decision and the backend URL on the plan, and rejects
// disabled protocol/upstream combinations. It runs once for the
// router-picked target and again when capacity admission re-selects a
// different upstream, whose protocol may differ.
func applyProtocolRouting(pl *types.RequestPlan, meta *types.RequestMetadata, mt *types.ModelTarget) error {
	pl.ClientProtocol = meta.Protocol
	if mt.Upstream.Source == commontypes.UpstreamSourceLite {
		return applyEdgeProtocolRouting(pl, meta.EdgeFormat, mt)
	}
	decision, err := ResolveCandidateProtocol(types.Protocol(meta.Protocol), *mt.Model, mt.Upstream, mt.Target)
	if err != nil {
		return err
	}
	pl.RouteMode = string(decision.Mode)
	pl.AdapterKind = string(decision.AdapterKind)
	pl.UpstreamProtocol = string(decision.UpstreamProtocol)
	if decision.Mode == protocol.ModeAdapter {
		pl.UpstreamCap = types.CapabilityFor(decision.UpstreamProtocol)
	}
	pl.BackendURL = decision.BackendURL
	if pl.BackendURL == "" {
		pl.BackendURL = mt.Target
	}
	if decision.Mode == protocol.ModeDisabled {
		// Return error so the Orchestrator routes to HandlePlanError. No
		// need to check balance/quota/safety/admission for a rejected
		// request.
		pl.BackendURL = mt.Target
		pl.ErrorCode = types.PlanErrDisabled
		return fmt.Errorf("protocol %s is not available for this model", meta.Protocol)
	}
	return nil
}

// ResolveCandidateProtocol shares the generic route rule between candidate
// validation and the final proxy plan.
func ResolveCandidateProtocol(client types.Protocol, model types.Model, upstream commontypes.UpstreamConfig, endpoint string) (protocol.RoutingDecision, error) {
	return protocol.ResolveRouting(client, protocol.RoutingTarget{
		ModelID: model.ID, Target: endpoint, CSGHubHosted: model.SvcName != "",
		RuntimeFramework: model.RuntimeFramework, ImageID: model.ImageID,
		ProtocolOverride: upstream.MetadataProtocol(), SupportedEndpoints: upstream.SupportedEndpoints,
		IsFullURL: upstream.IsFullURL,
	})
}

// Edge applications approve an explicit set of operations. Resolve the endpoint
// again after admission re-selection so the proxy and billing use the same node.
func applyEdgeProtocolRouting(pl *types.RequestPlan, format commontypes.ApiFormat, mt *types.ModelTarget) error {
	endpoint := mt.Upstream.DeclaredProtocolEndpoint(format)
	if endpoint == "" {
		pl.ErrorCode = types.PlanErrDisabled
		return fmt.Errorf("operation %s is not available for this shared model", format)
	}
	model := *mt.Model
	model.Endpoint = endpoint
	mt.Model = &model
	mt.Target = endpoint
	pl.BackendURL = endpoint
	pl.RouteMode = string(protocol.ModeNative)
	pl.AdapterKind = ""
	pl.UpstreamProtocol = string(format)
	pl.UpstreamCap = types.ProtocolCapability{}
	return nil
}

// Ensure plannerImpl satisfies the Planner interface.
var _ Planner = (*plannerImpl)(nil)

// categorizePlanError inspects a Plan-phase error and returns its category.
// Protocol handlers use this to select the correct HTTP status and error type.
func modelResolveOptions(c *gin.Context, meta *types.RequestMetadata) ResolveOptions {
	return ResolveOptions{
		RequiredUpstreamID: meta.RequiredUpstreamID,
		ClientProtocol:     commontypes.ApiFormat(meta.Protocol),
		EdgeFormat:         meta.EdgeFormat,
		CandidateFilter:    protocolCandidateFilter(meta),
		Caller:             ModelCallerFromGin(c),
	}
}

func protocolCandidateFilter(meta *types.RequestMetadata) types.UpstreamCandidateFilter {
	validate := meta.CandidateFilter
	if validate == nil {
		return nil
	}
	return func(ctx context.Context, model types.Model, upstream commontypes.UpstreamConfig) error {
		target := &types.ModelTarget{Model: &model, Upstream: upstream, Target: upstream.URL}
		if err := applyProtocolRouting(&types.RequestPlan{}, meta, target); err != nil {
			return err
		}
		return validate(ctx, model, upstream)
	}
}

// maxRankedRuntimeFallbacks mirrors the component layer's remaining
// maxAutoRouteModelAttempts after the selected model: execution-time fallback
// may try at most two more ranked models when the first one fails.
const maxRankedRuntimeFallbacks = 2

// nextAvailableCandidates fills the bounded execution-time fallback slots from
// the ranked models after the selected one.  Static selection deliberately
// walks the full ranking, unhealthy models included, so a temporary outage is
// reported as such; the runtime slots keep the availability filter, because an
// unhealthy model would otherwise consume a slot that a healthy lower-ranked
// model needs.
func nextAvailableCandidates(ranked []types.AutoRouteCandidate, limit int) []types.AutoRouteCandidate {
	alternates := make([]types.AutoRouteCandidate, 0, limit)
	for _, candidate := range ranked {
		if candidate.Unavailable {
			continue
		}
		alternates = append(alternates, candidate)
		if len(alternates) == limit {
			break
		}
	}
	return alternates
}

func (p *plannerImpl) resolveRankedTarget(c *gin.Context, meta *types.RequestMetadata, decision *types.AutoRouteDecision) (*types.ModelTarget, error) {
	ctx := c.Request.Context()
	opts := modelResolveOptions(c, meta)
	scope := types.ParseModelScope(httpbase.GetAPIKeyModelScope(c))
	var unavailable, incompatible, denied, missing error
	for i, ranked := range decision.RankedCandidates {
		if len(scope) > 0 && !types.ModelInScope(scope, ranked.ModelID) {
			continue
		}
		mt, err := p.modelResolver.ResolveModelTarget(ctx, meta.TenantID, ranked.ModelID, meta.Headers, opts)
		if err == nil && mt != nil {
			decision.ModelID, decision.BenchmarkID, decision.Rank = ranked.ModelID, ranked.BenchmarkID, ranked.Rank
			decision.Alternates = nextAvailableCandidates(decision.RankedCandidates[i+1:], maxRankedRuntimeFallbacks)
			decision.RankedCandidates = nil
			return mt, nil
		}
		if err == nil {
			// The resolver reported neither a target nor an error; try the next
			// ranked model.
			continue
		}
		var candidate *CandidateFailure
		if !errors.As(err, &candidate) {
			// The model disappeared from the live catalog between the ranking
			// snapshot and this lookup. That is a candidate miss, not a
			// request failure: a lower-ranked model may still serve the turn.
			// Every other unclassified error is an infrastructure failure and
			// stays terminal.
			if categorizePlanError(err) == types.PlanErrModelNotFound {
				if missing == nil {
					missing = err
				}
				continue
			}
			return nil, err
		}
		switch categorizePlanError(err) {
		case types.PlanErrModelUnavailable:
			if unavailable == nil {
				unavailable = err
			}
		case types.PlanErrDisabled:
			if incompatible == nil {
				incompatible = err
			}
		case types.PlanErrUpstreamPriorityDenied:
			if denied == nil {
				denied = err
			}
		default:
			return nil, err
		}
	}
	for _, err := range []error{unavailable, incompatible, denied, missing} {
		if err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("automatic routing has no resolvable ranked model")
}

// applyAutoModel replaces the virtual model ID with the model the ranking
// service chose for this turn.  It is a no-op for every other model ID.
// A failure here is reported as a model resolution failure: the caller
// asked for a model the gateway could not turn into a concrete one.
func (p *plannerImpl) applyAutoModel(c *gin.Context, meta *types.RequestMetadata, pl *types.RequestPlan) error {
	stripRoutingWeightsHeader(c)
	ctx := c.Request.Context()
	matches := false
	if p.autoModelSelector != nil {
		autoID := p.autoModelSelector.AutoModelID()
		matches = autoID != "" && strings.TrimSpace(meta.Model) == autoID
	}
	requestedProfile, err := prepareAutoProfileHeader(c, meta, matches)
	if err != nil {
		pl.ErrorCode = categorizePlanError(err)
		return err
	}
	if !matches {
		return nil
	}
	input := meta.AutoRouteContext()
	input.RequestedProfile = requestedProfile
	input.ResolveRankedCandidates = meta.CandidateFilter != nil && meta.RequiredUpstreamID == 0
	input.ResolveUpstreamProtocol = func(model types.Model, upstream commontypes.UpstreamConfig) (string, bool) {
		route, err := ResolveCandidateProtocol(types.Protocol(meta.Protocol), model, upstream, upstream.URL)
		return string(route.WireProtocol()), err == nil && route.Mode != protocol.ModeDisabled
	}
	autoRouteCtx, endAutoRoute := StartPreflightStage(ctx, "auto_model")
	decision, err := p.autoModelSelector.ResolveAutoModel(autoRouteCtx, types.AutoRouteRequest{
		RequestedModel:     meta.Model,
		TenantID:           meta.TenantID,
		Input:              input,
		RequiredUpstreamID: meta.RequiredUpstreamID,
		ModelScope:         types.ParseModelScope(httpbase.GetAPIKeyModelScope(c)),
		Caller:             ModelCallerFromGin(c),
	})
	endAutoRoute(err)
	if err != nil {
		// The plan-error path only renders an HTTP response, so without
		// this the request would be rejected with no trace of why.  The
		// selector has already logged the call itself; this adds the
		// request context that only the Planner has.
		slog.WarnContext(ctx, "automatic model routing failed, rejecting the request",
			slog.String("requested_model", meta.Model),
			slog.String("protocol", meta.Protocol),
			slog.String("task", meta.Task),
			slog.String("tenant", meta.TenantID),
			slog.Any("error", err),
		)
		// A ranking service that is merely down must surface as a
		// retryable 503, not as a model that does not exist; the selector
		// codes its errors so the shared categorization decides.
		pl.ErrorCode = categorizePlanError(err)
		return fmt.Errorf("automatic model routing failed: %w", err)
	}

	if len(decision.RankedCandidates) > 0 && !decision.Shadowed && !decision.Pinned {
		c.Request = c.Request.WithContext(types.WithAutoRouteDecision(ctx, decision))
		_ = WithGinStageSpan(c, "upstream_routing_facts", func() error {
			attachUpstreamRoutingFacts(c, meta)
			return nil
		})
		var mt *types.ModelTarget
		err := WithGinStageSpan(c, "resolve_model", func() error {
			var resolveErr error
			mt, resolveErr = p.resolveRankedTarget(c, meta, decision)
			return resolveErr
		})
		if err != nil {
			pl.ErrorCode = categorizePlanError(err)
			return err
		}
		pl.ModelTarget = mt
		ctx = c.Request.Context()
	}

	// The decision always names a model, and naming it here is what keeps
	// the rest of the pipeline working on one canonical ID.
	meta.Model = decision.ModelID
	// The routing identity headers are gateway-internal: strip them from the
	// outbound request so the model gateway never sees them.  X-Session-ID
	// is left in place because the SessionRouter still uses it for upstream
	// affinity.
	c.Request.Header.Del(types.HeaderRouterSessionID)
	c.Request.Header.Del(types.HeaderRouterTurnID)
	if decision.Shadowed {
		// A real model of this caller's owns the virtual ID, so this is an
		// ordinary request for that model and is not recorded as a routing
		// decision.
		return nil
	}
	pl.AutoRoute = decision
	slog.InfoContext(ctx, "automatic model routing resolved", slog.String("request_model", meta.RequestModel), slog.String("model", decision.ModelID), slog.String("routing_profile", decision.RoutingProfile))
	// Echo the router-assigned identity back to the client on the response
	// headers so it can send the same IDs back on later turns of this
	// session.  Empty for a pinned decision, where the router was not called.
	if decision.SessionID != "" {
		c.Writer.Header().Set(types.HeaderRouterSessionID, decision.SessionID)
	}
	if decision.TurnID != "" {
		c.Writer.Header().Set(types.HeaderRouterTurnID, decision.TurnID)
	}
	// Carry the decision on the request context so chat fallback can update
	// the current candidate after a model switch.
	c.Request = c.Request.WithContext(types.WithAutoRouteDecision(ctx, decision))
	return nil
}

// rejectUnknownModel marks the plan as a model-not-found failure and returns
// the error to render. A model outside the API key's scope and a nonexistent
// one share this answer on purpose, so the two are indistinguishable.
func rejectUnknownModel(pl *types.RequestPlan, modelID string) error {
	pl.ErrorCode = types.PlanErrModelNotFound
	return fmt.Errorf("model '%s' not found", modelID)
}

func categorizePlanError(err error) types.PlanErrorCategory {
	if err == nil {
		return types.PlanErrUnknown
	}

	// Check for CodedError (model not found, not running, unavailable, etc.).
	var ce CodedError
	if errors.As(err, &ce) {
		if category := routingInputCategory(ce.ModelErrorCode()); category != types.PlanErrUnknown {
			return category
		}
		switch ce.ModelErrorCode() {
		case types.ErrCodeModelNotFound, types.ErrCodeModelNotRunning:
			return types.PlanErrModelNotFound
		case types.ErrCodeModelUnavailable, types.ErrCodeRequiredUpstreamUnavailable:
			return types.PlanErrModelUnavailable
		case types.ErrCodeUpstreamPriorityDenied:
			return types.PlanErrUpstreamPriorityDenied
		case types.ErrCodeModelTaskMismatch, types.ErrCodeUnsupportedFeature:
			return types.PlanErrDisabled
		case types.ErrCodeInternal, types.ErrCodeClusterNotFound:
			return types.PlanErrInternal
		}
	}

	// Check for insufficient balance.
	if errors.Is(err, errorx.ErrInsufficientBalance) {
		return types.PlanErrInsufficientBalance
	}

	return types.PlanErrUnknown
}
