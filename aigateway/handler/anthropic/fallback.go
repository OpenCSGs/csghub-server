package anthropic

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/handler/protocol"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	commontypes "opencsg.com/csghub-server/common/types"
)

const (
	messagesAttemptPhasePrimary  = "primary"
	messagesAttemptPhaseFallback = "fallback"
)

type messagesAttemptState struct {
	plan       *types.RequestPlan
	adapted    *types.AdaptResult
	logCapture LLMLogRecorder
	outcome    AttemptOutcome
}

type messagesSafetyScope struct {
	modelID            string
	provider           string
	needSensitiveCheck bool
}

type messagesSafetyVerdict struct {
	status    InputSafetyStatus
	message   string
	sessionID string
	resolved  bool
}

type messagesExecutionRunner struct {
	handler            *Handler
	c                  *gin.Context
	meta               *types.RequestMetadata
	plan               *types.RequestPlan
	requestID          string
	generationRecorder GenerationRecorder
	primaryTarget      *types.ModelTarget
	baseHeaders        http.Header
	isBound            bool
	safetyCache        map[messagesSafetyScope]messagesSafetyVerdict

	lastAttempt          *messagesAttemptState
	lastAdaptErr         error
	lastErr              error
	internalErr          error
	admissionDenied      error
	sensitiveBlocked     bool
	sensitiveMessage     string
	safetyUnavailableErr error
	completedOrPinned    bool
}

func (h *Handler) executeWithFallback(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, requestID string, generationRecorder GenerationRecorder) error {
	primary := cloneMessagesModelTarget(p.ModelTarget)
	initialModSessionID := types.ModerationSessionIDFromContext(c.Request.Context())
	safetyCache := make(map[messagesSafetyScope]messagesSafetyVerdict, 2)
	if scope, ok := messagesSafetyScopeForTarget(primary); ok {
		switch p.InputSafetyVerdict {
		case types.InputSafetyVerdictNotRequired:
			safetyCache[scope] = messagesSafetyVerdict{
				status:   InputSafetyAllow,
				resolved: true,
			}
		case types.InputSafetyVerdictAllow:
			safetyCache[scope] = messagesSafetyVerdict{
				status:    InputSafetyAllow,
				sessionID: initialModSessionID,
				resolved:  true,
			}
		case types.InputSafetyVerdictPending:
			if initialModSessionID != "" {
				safetyCache[scope] = messagesSafetyVerdict{
					status:    InputSafetyAllow,
					sessionID: initialModSessionID,
					resolved:  false,
				}
			}
		}
		// InputSafetyVerdictUnavailable (error, nil result, or Skipped) and
		// empty/unproven verdicts are intentionally not seeded so the primary
		// attempt re-runs input moderation and never forwards on an unverified
		// planner check.
	}
	runner := &messagesExecutionRunner{
		handler:            h,
		c:                  c,
		meta:               meta,
		plan:               p,
		requestID:          requestID,
		generationRecorder: generationRecorder,
		primaryTarget:      primary,
		baseHeaders:        c.Request.Header.Clone(),
		isBound:            p.IsBound() || meta.RequiredUpstreamID != 0,
		safetyCache:        safetyCache,
	}
	runner.run()
	return nil
}

func messagesSafetyScopeForTarget(target *types.ModelTarget) (messagesSafetyScope, bool) {
	if target == nil || target.Model == nil {
		return messagesSafetyScope{}, false
	}
	return messagesSafetyScope{
		modelID:            target.Model.ID,
		provider:           target.Upstream.Provider,
		needSensitiveCheck: target.Model.NeedSensitiveCheck,
	}, true
}

func (r *messagesExecutionRunner) checkAttemptInputSafety(target *types.ModelTarget) (InputSafetyStatus, string, string) {
	scope, ok := messagesSafetyScopeForTarget(target)
	if !ok || !scope.needSensitiveCheck {
		return InputSafetyAllow, "", ""
	}
	if verdict, exists := r.safetyCache[scope]; exists {
		if !verdict.resolved && verdict.sessionID != "" {
			status, msg := r.handler.FallbackCoordinator.AwaitPendingInputSafety(r.c, verdict.sessionID)
			if status == InputSafetyUnavailable {
				// Never cache an unavailable/unfinished verdict; drop the
				// pending seed so a later attempt in the same scope re-checks.
				delete(r.safetyCache, scope)
				return InputSafetyUnavailable, msg, ""
			}
			verdict.status = status
			verdict.message = msg
			verdict.resolved = true
			r.safetyCache[scope] = verdict
		}
		return verdict.status, verdict.message, verdict.sessionID
	}
	status, msg, sessionID, cacheable := r.handler.FallbackCoordinator.CheckInputSafety(r.c, r.meta, target)
	if cacheable && status != InputSafetyUnavailable {
		r.safetyCache[scope] = messagesSafetyVerdict{
			status:    status,
			message:   msg,
			sessionID: sessionID,
			resolved:  true,
		}
	}
	return status, msg, sessionID
}

func (r *messagesExecutionRunner) run() {
	r.runModelAttempts(r.plan, r.meta.Model, true, nil)

	for r.shouldTryAlternateModel() {
		alternate := r.plan.TakeAutoRouteAlternate()
		if alternate == nil {
			break
		}
		nextPlan, err := r.handler.FallbackCoordinator.ResolveAlternateModel(
			r.c,
			r.meta,
			r.primaryTarget,
			r.plan,
			alternate.ModelID,
			r.baseHeaders,
		)
		if err != nil {
			slog.WarnContext(r.c.Request.Context(), "automatic routing could not use the next ranked model for messages",
				slog.String("next_model", alternate.ModelID),
				slog.Any("error", err))
			continue
		}
		slog.InfoContext(r.c.Request.Context(), "retry messages request with the next ranked model",
			slog.String("next_model", alternate.ModelID),
			slog.Int("next_rank", alternate.Rank),
			slog.Int("remaining_alternates", r.plan.AutoRouteAlternatesRemaining()))
		r.runModelAttempts(nextPlan, alternate.ModelID, false, alternate)
	}

	r.finalize()
}

func (r *messagesExecutionRunner) shouldTryAlternateModel() bool {
	if r.isBound || r.completedOrPinned || r.admissionDenied != nil {
		return false
	}
	ctx := r.c.Request.Context()
	if errors.Is(ctx.Err(), context.Canceled) || ctx.Err() != nil || r.plan.AutoRouteAlternatesRemaining() == 0 {
		return false
	}
	if r.lastAttempt == nil {
		return true
	}
	out := r.lastAttempt.outcome
	if out.Committed || out.StreamStarted || out.StatusCode == 499 {
		return false
	}
	return out.StatusCode == http.StatusBadRequest || types.ShouldAttemptFailureStatus(out.StatusCode)
}

func (r *messagesExecutionRunner) runModelAttempts(modelPlan *types.RequestPlan, requestModelID string, isPrimaryModel bool, alternate *types.AutoRouteCandidate) {
	ctx := r.c.Request.Context()
	upstreams := sameModelMessagesUpstreams(modelPlan.ModelTarget, r.isBound)
	recordedAlternate := false
	markAlternate := func() {
		if !isPrimaryModel && alternate != nil && !recordedAlternate {
			r.handler.FallbackCoordinator.RecordAutoRouteFallback(ctx, alternate)
			recordedAlternate = true
		}
	}

	for idx, upstream := range upstreams {
		if ctx.Err() != nil {
			r.completedOrPinned = true
			return
		}
		attemptPlan, adapted, logCapture, ok := r.prepareAttempt(modelPlan, upstream, idx)
		if !ok {
			continue
		}
		safetyStatus, msg, modSessionID := r.checkAttemptInputSafety(attemptPlan.ModelTarget)
		switch safetyStatus {
		case InputSafetyBlock:
			r.sensitiveBlocked = true
			r.sensitiveMessage = msg
			r.completedOrPinned = true
			return
		case InputSafetyUnavailable:
			if msg == "" {
				msg = "content safety check unavailable"
			}
			r.safetyUnavailableErr = errors.New(msg)
			continue
		case InputSafetyAllow:
			r.c.Request = r.c.Request.WithContext(types.WithModerationSessionID(r.c.Request.Context(), modSessionID))
		default:
			r.safetyUnavailableErr = errors.New("content safety check unavailable")
			continue
		}
		phase := messagesAttemptPhaseFallback
		fallbackAttempt := idx
		if isPrimaryModel && idx == 0 {
			phase = messagesAttemptPhasePrimary
			fallbackAttempt = 0
		}
		hasMoreSameModel := !r.isBound && idx < len(upstreams)-1
		hasMoreModels := !r.isBound && r.plan.AutoRouteAlternatesRemaining() > 0

		outcome := r.handler.FallbackCoordinator.ExecuteAttempt(r.c, AttemptExecuteRequest{
			Plan:               r.plan,
			AttemptPlan:        attemptPlan,
			Body:               adapted.Body,
			Writer:             adapted.Writer,
			Streaming:          r.meta.Streaming,
			Phase:              phase,
			FallbackAttempt:    fallbackAttempt,
			RequestModelID:     requestModelID,
			BufferRetryable:    hasMoreSameModel || hasMoreModels,
			BufferClientErrors: hasMoreModels,
		})
		if !r.handleAttemptOutcome(attemptPlan, adapted, logCapture, outcome, isPrimaryModel, markAlternate) {
			return
		}
	}
}

func (r *messagesExecutionRunner) prepareAttempt(modelPlan *types.RequestPlan, upstream commontypes.UpstreamConfig, idx int) (*types.RequestPlan, *types.AdaptResult, LLMLogRecorder, bool) {
	ctx := r.c.Request.Context()
	var (
		attemptPlan *types.RequestPlan
		err         error
	)
	if idx == 0 {
		cp := *modelPlan
		cp.ModelTarget = cloneMessagesModelTarget(modelPlan.ModelTarget)
		attemptPlan = &cp
	} else {
		attemptPlan, err = r.handler.FallbackCoordinator.PrepareSameModelAttempt(ctx, r.meta, modelPlan, upstream)
		if err != nil {
			slog.WarnContext(ctx, "skip incompatible same-model fallback upstream for messages",
				slog.Int64("upstream_id", upstream.ID),
				slog.Any("error", err))
			return nil, nil, nil, false
		}
	}
	if !messagesUpstreamSupportsReasoning(ctx, attemptPlan) {
		return nil, nil, nil, false
	}

	attemptLogCapture := r.handler.createLogCapture(ctx, r.meta, attemptPlan, r.requestID)
	adapted, err := r.handler.adapt(r.c, r.meta, attemptPlan, attemptLogCapture)
	if err != nil {
		r.lastAdaptErr = err
		return nil, nil, nil, false
	}

	r.c.Request.Header = r.baseHeaders.Clone()
	upstreamAuthHeader := ""
	modelName := ""
	if attemptPlan.ModelTarget != nil {
		upstreamAuthHeader = attemptPlan.ModelTarget.Upstream.AuthHeader
		modelName = attemptPlan.ModelTarget.ModelName
	}
	if err := types.ApplyRequestAuthHeadersToRequest(r.c.Request, upstreamAuthHeader); err != nil {
		slog.ErrorContext(ctx, "invalid auth header",
			slog.String("model", modelName),
			slog.Any("error", err))
		r.lastErr = err
		return nil, nil, nil, false
	}
	if r.meta.Streaming {
		r.c.Header("Content-Type", "text/event-stream")
		r.c.Header("Cache-Control", "no-cache")
		r.c.Header("Connection", "keep-alive")
	}
	return attemptPlan, adapted, attemptLogCapture, true
}

func (r *messagesExecutionRunner) handleAttemptOutcome(attemptPlan *types.RequestPlan, adapted *types.AdaptResult, logCapture LLMLogRecorder, outcome AttemptOutcome, isPrimaryModel bool, markAlternate func()) bool {
	ctx := r.c.Request.Context()
	if outcome.Err != nil {
		if outcome.AdmissionDenied {
			if isPrimaryModel || r.lastAttempt == nil {
				r.admissionDenied = outcome.Err
			}
			r.completedOrPinned = true
			return false
		}
		var rewriteErr *types.ReasoningRewriteError
		if errors.As(outcome.Err, &rewriteErr) {
			r.internalErr = outcome.Err
			r.completedOrPinned = true
			return false
		}
		markAlternate()
		r.lastErr = outcome.Err
		slog.WarnContext(ctx, "messages attempt failed before upstream response, continuing fallback",
			slog.String("model", attemptPlan.ModelTarget.ModelName),
			slog.Any("error", outcome.Err))
		return true
	}

	markAlternate()
	r.lastAttempt = &messagesAttemptState{
		plan:       attemptPlan,
		adapted:    adapted,
		logCapture: logCapture,
		outcome:    outcome,
	}
	if outcome.Committed || outcome.StreamStarted || outcome.StatusCode == 499 || ctx.Err() != nil {
		r.completedOrPinned = true
		return false
	}
	if outcome.StatusCode == http.StatusBadRequest {
		// A 400 indicates the request does not suit this model; skip remaining
		// upstreams of the same model and let Auto try the next ranked model.
		return false
	}
	if r.isBound || !types.ShouldAttemptFailureStatus(outcome.StatusCode) {
		r.completedOrPinned = true
		return false
	}
	return true
}

func (r *messagesExecutionRunner) finalize() {
	c := r.c
	ctx := c.Request.Context()

	if r.sensitiveBlocked {
		finishLLMTraceWithError(r.generationRecorder, errors.New(types.MsgContentBlocked), types.TraceErrGateway)
		writeSensitiveResponse(c, r.meta.Streaming, &SensitiveResult{
			IsSensitive: true,
			Message:     r.sensitiveMessage,
		})
		return
	}
	if r.internalErr != nil {
		finishLLMTraceWithError(r.generationRecorder, r.internalErr, types.TraceErrUpstreamError)
		writeError(c, http.StatusInternalServerError, ErrTypeAPI, r.internalErr.Error())
		return
	}
	if r.admissionDenied != nil {
		finishLLMTraceWithError(r.generationRecorder, r.admissionDenied, types.TraceErrUpstreamError)
		renderAnthropicAdmissionDenied(c, r.admissionDenied)
		return
	}
	if r.lastAttempt == nil {
		if r.safetyUnavailableErr != nil {
			finishLLMTraceWithError(r.generationRecorder, r.safetyUnavailableErr, types.TraceErrUpstreamUnavailable)
			writeError(c, http.StatusServiceUnavailable, ErrTypeAPI, r.safetyUnavailableErr.Error())
			return
		}
		if r.lastAdaptErr != nil {
			finishLLMTraceWithError(r.generationRecorder, r.lastAdaptErr, types.TraceErrUpstreamError)
			if missing := extractUnsupportedCapabilities(r.lastAdaptErr); len(missing) > 0 {
				writeUnsupportedCapability(c, missing)
				return
			}
			writeError(c, http.StatusBadRequest, ErrTypeInvalidRequest, r.lastAdaptErr.Error())
			return
		}
		err := r.lastErr
		if err == nil {
			err = errors.New("failed to execute messages request")
		}
		finishLLMTraceWithError(r.generationRecorder, err, types.TraceErrUpstreamUnavailable)
		var rewriteErr *types.ReasoningRewriteError
		if errors.As(err, &rewriteErr) {
			writeError(c, http.StatusInternalServerError, ErrTypeAPI, err.Error())
			return
		}
		writeError(c, http.StatusBadGateway, ErrTypeAPI, err.Error())
		return
	}

	final := r.lastAttempt
	// Align the request plan with the winning/replayed attempt so post-processing
	// attributes usage, media context, trace, and LLM log to the actual target.
	r.plan.ModelTarget = final.plan.ModelTarget
	r.plan.BackendURL = final.plan.BackendURL
	r.plan.RouteMode = final.plan.RouteMode
	r.plan.AdapterKind = final.plan.AdapterKind
	r.plan.UpstreamProtocol = final.plan.UpstreamProtocol
	r.plan.UpstreamCap = final.plan.UpstreamCap

	if final.outcome.Buffered && final.outcome.Replay != nil {
		r.handler.FallbackCoordinator.AlignMetricsTarget(c, final.plan.ModelTarget, r.meta.Streaming)
		if replayErr := final.outcome.Replay(); replayErr != nil {
			slog.WarnContext(ctx, "failed to replay buffered messages response", slog.Any("error", replayErr))
		}
	}

	if f, ok := final.adapted.Writer.(finalizer); ok {
		if err := f.Finalize(); err != nil {
			slog.WarnContext(ctx, "response writer finalize error", slog.Any("error", err))
		}
	}

	var usage tokenUsage
	if up, ok := final.adapted.Writer.(usageProvider); ok {
		usage = up.Usage()
	}

	if final.outcome.StatusCode >= http.StatusBadRequest {
		r.handler.FallbackCoordinator.RecordMetricsError(c, final.outcome.StatusCode, final.outcome.ResponseBodyForLog)
	}
	if r.handler.MetricsRecorder != nil {
		r.handler.MetricsRecorder.RecordTokenUsage(c, usage.PromptTokens, usage.CompletionTokens, usage.CachedPromptTokens)
	}

	statusCode := 200
	if sw, ok := final.adapted.Writer.(statusProvider); ok {
		statusCode = sw.StatusCode()
	}
	if statusCode == http.StatusOK && final.outcome.StatusCode >= http.StatusBadRequest {
		statusCode = final.outcome.StatusCode
	}
	request, _ := r.meta.ParsedBody.(*types.AnthropicMessagesRequest)
	usageCtx := types.WithMessagesInputMedia(ctx, r.plan.ModelTarget.Upstream, request)
	r.handler.runPostProcessAsync(usageCtx, postProcessInput{
		NSUUID:          r.meta.TenantID,
		TokenID:         httpbase.GetCurrentTokenID(c),
		Model:           r.plan.ModelTarget.Model,
		TargetModelName: r.plan.ModelTarget.ModelName,
		Usage:           &usage,
		LogCapture:      final.logCapture,
		Trace: tracePostProcessInput{
			Recorder:     r.generationRecorder,
			Completion:   r.generationRecorder != nil,
			Stream:       r.meta.Streaming,
			FirstWriteAt: final.outcome.FirstWriteAt,
			StatusCode:   statusCode,
		},
		StatusCode:     statusCode,
		AdmissionLease: r.handler.takeAdmissionLease(usageCtx, r.plan, statusCode),
	})
}

func renderAnthropicAdmissionDenied(c *gin.Context, err error) {
	var denied *types.AdmissionDeniedError
	if !errors.As(err, &denied) || denied.Decision == nil {
		writeError(c, http.StatusTooManyRequests, ErrTypeRateLimit, types.MsgCapacityExceeded)
		return
	}
	switch denied.Decision.Reason {
	case types.AdmissionReasonQueueTimeout:
		writeError(c, http.StatusRequestTimeout, ErrTypeAPI, types.MsgQueueTimeout)
		return
	case types.AdmissionReasonQueueCancelled:
		writeError(c, http.StatusRequestTimeout, ErrTypeAPI, types.MsgQueueCancelled)
		return
	}
	message := types.MsgCapacityExceeded
	if denied.Decision.Reason != "" {
		message = "model capacity exceeded: " + denied.Decision.Reason
	}
	retryAfter := int64(1)
	if denied.Decision.RetryAfterSeconds > 0 {
		retryAfter = denied.Decision.RetryAfterSeconds
	}
	c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
	writeError(c, http.StatusTooManyRequests, ErrTypeRateLimit, message)
}

func messagesUpstreamSupportsReasoning(ctx context.Context, p *types.RequestPlan) bool {
	decision := types.AutoRouteDecisionFromContext(ctx)
	if decision == nil || decision.SupportsReasoningProtocol == nil || p == nil || p.ModelTarget == nil {
		return true
	}
	wireProto := p.UpstreamProtocol
	if wireProto == "" {
		switch protocol.AdapterKind(p.AdapterKind) {
		case protocol.AdapterMessagesToChat:
			wireProto = string(types.ProtocolChat)
		case protocol.AdapterMessagesToResponses:
			wireProto = string(types.ProtocolResponses)
		default:
			wireProto = string(types.ProtocolMessages)
		}
	}
	return decision.SupportsReasoningProtocol(p.ModelTarget.Upstream.ID, wireProto)
}

func cloneMessagesModelTarget(src *types.ModelTarget) *types.ModelTarget {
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

func sameModelMessagesUpstreams(target *types.ModelTarget, bound bool) []commontypes.UpstreamConfig {
	if target == nil {
		return nil
	}
	if bound || len(target.AttemptTargets) == 0 {
		return []commontypes.UpstreamConfig{target.Upstream}
	}
	upstreams := make([]commontypes.UpstreamConfig, 0, 1+len(target.AttemptTargets))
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
