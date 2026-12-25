package handler

import (
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component"
	llmtrace "opencsg.com/csghub-server/aigateway/component/trace"
	responsespkg "opencsg.com/csghub-server/aigateway/handler/responses"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
	commontypes "opencsg.com/csghub-server/common/types"
	commontrace "opencsg.com/csghub-server/common/utils/trace"
)

type responsesAttemptRequest struct {
	C                        *gin.Context
	Req                      *types.ResponsesRequest
	ModelTarget              *resolvedModelTarget
	RoutingDecision          responsespkg.RoutingDecision
	Owner                    string
	NSUUID                   string
	PublicModelID            string
	PublicPreviousResponseID string
	Moderation               component.Moderation
	LogCapture               *responsespkg.LLMLogRecorder
	Plan                     *types.RequestPlan
	BufferOpts               retryBufferOptions
}

type responsesAttemptOutcome struct {
	Target        *resolvedModelTarget
	RetryWriter   *chatRetryResponseWriter
	Counter       token.ResponsesTokenCounter
	LogCapture    *responsespkg.LLMLogRecorder
	Finalize      func() error
	RejectRequest bool
	RejectStage   string
	InternalError bool
	Err           error
}

// responsesExecutionRunner orchestrates execution-time dynamic fallback for
// POST /v1/responses across Native and ChatAdapter targets, handling L1
// same-model AttemptTargets first and L2 Auto-routed Alternates second.
type responsesExecutionRunner struct {
	handler            *OpenAIHandlerImpl
	c                  *gin.Context
	meta               *types.RequestMetadata
	pb                 *responsesParsedBody
	plan               *types.RequestPlan
	primaryGateTarget  *resolvedModelTarget
	baseHeaders        http.Header
	isBound            bool
	safetyCache        *inputSafetyCache
	generationRecorder llmtrace.GenerationRecorder
	proxyStartTime     time.Time

	lastOutcome       *responsesAttemptOutcome
	lastReject        *responsesAttemptOutcome
	lastErr           error
	internalErr       error
	admissionDenied   error
	sensitiveBlocked  bool
	sensitiveMessage  string
	completedOrPinned bool
}

func (h *responsesPipelineHandler) executeResponsesWithFallback(c *gin.Context, meta *types.RequestMetadata, pb *responsesParsedBody, p *types.RequestPlan) error {
	ctx := c.Request.Context()
	req := pb.Req
	primaryTarget := modelTargetToResolved(p.ModelTarget)
	isBound := isBoundRequest(meta, p) || pb.PublicPreviousRespID != ""

	initialDecision, initialErr := responsespkg.ResolveRouting(responsesExecutionTarget(primaryTarget))
	if (initialErr != nil || initialDecision.Mode == responsespkg.ResponsesModeDisabled) &&
		(isBound || (len(primaryTarget.AttemptTargets) == 0 && p.AutoRouteAlternatesRemaining() == 0)) {
		if initialErr != nil {
			writeResponsesError(c, http.StatusBadRequest, types.ErrCodeUnsupportedFeature, types.ErrTypeInvalidRequest, initialErr.Error())
		} else {
			writeResponsesError(c, http.StatusBadRequest, types.ErrCodeUnsupportedFeature, types.ErrTypeInvalidRequest, "/v1/responses is disabled for this model")
		}
		return nil
	}

	traceTarget := primaryTarget
	if initialErr == nil && initialDecision.BackendURL != "" {
		traceTarget = withResponsesBackendURL(primaryTarget, initialDecision.BackendURL)
	}
	requestID := commontrace.GetTraceIDInGinContext(c)
	traceCtx, generationRecorder := h.handler.startResponsesTrace(
		ctx,
		c.Request.Header,
		pb.PublicModelID,
		traceTarget,
		req,
		initialDecision,
		requestID,
		meta.TenantID,
	)
	c.Request = c.Request.WithContext(traceCtx)

	startExecutePrepare(c, "/v1/responses", string(initialDecision.Mode))
	defer endExecutePrepare(c, "")

	runner := &responsesExecutionRunner{
		handler:            h.handler,
		c:                  c,
		meta:               meta,
		pb:                 pb,
		plan:               p,
		primaryGateTarget:  cloneResolvedModelTarget(primaryTarget),
		baseHeaders:        c.Request.Header.Clone(),
		isBound:            isBound,
		safetyCache:        newInputSafetyCache(primaryTarget, types.ModerationSessionIDFromContext(traceCtx)),
		generationRecorder: generationRecorder,
		proxyStartTime:     time.Now(),
	}
	runner.run(primaryTarget)
	return nil
}

func (r *responsesExecutionRunner) run(primaryTarget *resolvedModelTarget) {
	r.runModelAttempts(primaryTarget, r.pb.PublicModelID, true, nil)

	for r.shouldTryAlternateModel() {
		alternate := r.plan.TakeAutoRouteAlternate()
		if alternate == nil {
			break
		}
		resolved, err := r.handler.resolveAlternateModelTarget(alternateModelResolveReq{
			C:                  r.c,
			ModelID:            alternate.ModelID,
			PrimaryTarget:      r.primaryGateTarget,
			Plan:               r.plan,
			ClientProtocol:     types.ProtocolResponses,
			Headers:            r.baseHeaders,
			EdgeFormat:         r.meta.EdgeFormat,
			SkipPlanSafetyGate: true,
		})
		if err != nil {
			slog.WarnContext(r.c.Request.Context(), "automatic routing could not use the next ranked model for responses",
				slog.String("next_model", alternate.ModelID),
				slog.Any("error", err))
			continue
		}
		slog.InfoContext(r.c.Request.Context(), "retry responses request with the next ranked model",
			slog.String("next_model", alternate.ModelID),
			slog.Int("next_rank", alternate.Rank),
			slog.Int("remaining_alternates", r.plan.AutoRouteAlternatesRemaining()))
		r.runModelAttempts(resolved, alternate.ModelID, false, alternate)
	}

	r.finalize()
}

func (r *responsesExecutionRunner) shouldTryAlternateModel() bool {
	if r.isBound || r.completedOrPinned || r.admissionDenied != nil {
		return false
	}
	ctx := r.c.Request.Context()
	if clientCanceledAttempt(ctx, 0) || r.plan.AutoRouteAlternatesRemaining() == 0 {
		return false
	}
	if r.lastOutcome == nil {
		return true
	}
	w := r.lastOutcome.RetryWriter
	return canRetryWithAnotherModel(ctx, r.plan, w.StatusCode(), w.StreamStarted(), w.Committed())
}

func (r *responsesExecutionRunner) runModelAttempts(modelTarget *resolvedModelTarget, requestModelID string, isPrimaryModel bool, alternate *types.AutoRouteCandidate) {
	ctx := r.c.Request.Context()
	upstreams := sameModelAttemptUpstreams(modelTarget, r.isBound)
	recordedAlternate := false
	markAlternate := func() {
		if !isPrimaryModel && alternate != nil && !recordedAlternate {
			recordAutoRouteFallback(ctx, alternate)
			recordedAlternate = true
		}
	}

	for idx, upstream := range upstreams {
		if clientCanceledAttempt(ctx, 0) {
			r.completedOrPinned = true
			return
		}
		attemptReq, ok := r.prepareUpstreamAttempt(modelTarget, upstream, idx, len(upstreams))
		if !ok {
			continue
		}
		blocked, msg, modSessionID := r.safetyCache.check(r.handler, r.c, r.meta, attemptReq.ModelTarget)
		if blocked {
			r.sensitiveBlocked = true
			r.sensitiveMessage = msg
			r.completedOrPinned = true
			return
		}
		// Bind this attempt's request context to its own policy scope's
		// moderation session ID so the response writer awaits only this
		// target's async prompt verdict (never a previous attempt's scope).
		r.c.Request = r.c.Request.WithContext(types.WithModerationSessionID(r.c.Request.Context(), modSessionID))
		var outcome responsesAttemptOutcome
		switch attemptReq.RoutingDecision.Mode {
		case responsespkg.ResponsesModeNative:
			outcome = r.handler.runNativeResponsesAttempt(attemptReq)
		case responsespkg.ResponsesModeChatAdapter:
			outcome = r.handler.runAdapterResponsesAttempt(attemptReq)
		default:
			continue
		}
		if !r.recordAndAdvance(outcome, attemptReq.ModelTarget, requestModelID, isPrimaryModel, idx, markAlternate) {
			return
		}
	}
}

func (r *responsesExecutionRunner) prepareUpstreamAttempt(modelTarget *resolvedModelTarget, upstream commontypes.UpstreamConfig, idx, totalUpstreams int) (responsesAttemptRequest, bool) {
	ctx := r.c.Request.Context()
	attemptTarget := cloneResolvedModelTarget(modelTarget)
	if idx > 0 {
		attemptTarget = cloneModelTargetForUpstream(modelTarget, upstream)
	}
	decision, err := responsespkg.ResolveRouting(responsesExecutionTarget(attemptTarget))
	if err != nil || decision.Mode == responsespkg.ResponsesModeDisabled {
		return responsesAttemptRequest{}, false
	}
	if autoDecision := types.AutoRouteDecisionFromContext(ctx); autoDecision != nil && autoDecision.SupportsReasoningProtocol != nil {
		wireProto := "chat"
		if decision.Mode == responsespkg.ResponsesModeNative {
			wireProto = "responses"
		}
		if !autoDecision.SupportsReasoningProtocol(attemptTarget.Upstream.ID, wireProto) {
			return responsesAttemptRequest{}, false
		}
	}

	attemptTarget = withResponsesBackendURL(attemptTarget, decision.BackendURL)
	hasMoreSameModel := !r.isBound && idx < totalUpstreams-1
	hasMoreModels := !r.isBound && r.plan.AutoRouteAlternatesRemaining() > 0

	restoreRequestHeaders(r.c, r.baseHeaders)
	logCapture := r.handler.setupResponsesCapture(r.c, r.pb.Req, attemptTarget, decision, r.meta.TenantID)
	moderation := r.handler.sensitiveModeration(ctx, attemptTarget.Model, attemptTarget.Upstream.Provider)
	return responsesAttemptRequest{
		C:                        r.c,
		Req:                      r.pb.Req,
		ModelTarget:              attemptTarget,
		RoutingDecision:          decision,
		Owner:                    r.pb.Owner,
		NSUUID:                   r.meta.TenantID,
		PublicModelID:            r.pb.PublicModelID,
		PublicPreviousResponseID: r.pb.PublicPreviousRespID,
		Moderation:               moderation,
		LogCapture:               logCapture,
		Plan:                     r.plan,
		BufferOpts: retryBufferOptions{
			bufferRetryable:    hasMoreSameModel || hasMoreModels,
			bufferClientErrors: hasMoreModels,
			protocol:           types.ProtocolResponses,
		},
	}, true
}

func (r *responsesExecutionRunner) recordAndAdvance(outcome responsesAttemptOutcome, attemptTarget *resolvedModelTarget, requestModelID string, isPrimaryModel bool, idx int, markAlternate func()) bool {
	ctx := r.c.Request.Context()
	phase := chatAttemptPhaseFallback
	fallbackAttempt := idx
	if isPrimaryModel && idx == 0 {
		phase = chatAttemptPhasePrimary
		fallbackAttempt = 0
	}

	if outcome.Err != nil {
		if types.IsAdmissionDenied(outcome.Err) {
			if isPrimaryModel || r.lastOutcome == nil {
				r.admissionDenied = outcome.Err
			}
			r.completedOrPinned = true
			return false
		}
		if outcome.InternalError || isReasoningRewriteError(outcome.Err) {
			r.internalErr = outcome.Err
			r.completedOrPinned = true
			return false
		}
		if outcome.RejectRequest {
			outcomeCopy := outcome
			r.lastReject = &outcomeCopy
			return true
		}
		markAlternate()
		r.lastErr = outcome.Err
		if !isReasoningRewriteError(outcome.Err) {
			r.handler.reportChatAttemptResult(ctx, chatAttemptReportParams{
				UpstreamID:      attemptTarget.Upstream.ID,
				Phase:           phase,
				RequestModelID:  requestModelID,
				ModelName:       attemptTarget.ModelName,
				Provider:        attemptTarget.Model.Provider,
				Endpoint:        attemptTarget.Upstream.URL,
				Target:          attemptTarget.Target,
				StatusCode:      http.StatusBadGateway,
				Retryable:       true,
				FallbackAttempt: fallbackAttempt,
				Model:           attemptTarget.Model,
			})
		}
		slog.WarnContext(ctx, "responses attempt failed before upstream response, continuing fallback",
			slog.String("model_id", attemptTarget.Model.ID),
			slog.Int64("upstream_id", attemptTarget.Upstream.ID),
			slog.Any("error", outcome.Err))
		return true
	}

	markAlternate()
	outcomeCopy := outcome
	r.lastOutcome = &outcomeCopy
	statusCode := outcome.RetryWriter.StatusCode()
	streamStarted := outcome.RetryWriter.StreamStarted()
	committed := outcome.RetryWriter.Committed()
	retryable := canRetrySameModelAttempt(ctx, r.plan, statusCode, streamStarted, committed) && !r.isBound

	r.handler.reportChatAttemptResult(ctx, chatAttemptReportParams{
		UpstreamID:      attemptTarget.Upstream.ID,
		Phase:           phase,
		RequestModelID:  requestModelID,
		ModelName:       attemptTarget.ModelName,
		Provider:        attemptTarget.Model.Provider,
		Endpoint:        attemptTarget.Upstream.URL,
		Target:          attemptTarget.Target,
		StatusCode:      statusCode,
		Retryable:       retryable,
		FallbackAttempt: fallbackAttempt,
		Model:           attemptTarget.Model,
	})

	if committed || streamStarted || clientCanceledAttempt(ctx, statusCode) {
		r.completedOrPinned = true
		return false
	}
	if statusCode == http.StatusBadRequest {
		// A 400 indicates the request does not suit this model; skip remaining
		// upstreams of the same model and let Auto try the next ranked model.
		return false
	}
	if !retryable {
		r.completedOrPinned = true
		return false
	}
	return true
}

func (r *responsesExecutionRunner) finalize() {
	c := r.c
	ctx := c.Request.Context()
	req := r.pb.Req

	if r.sensitiveBlocked {
		finishLLMTraceWithError(r.generationRecorder, fmt.Errorf(types.MsgContentBlocked), types.TraceErrGateway)
		responsespkg.HandleSensitiveResponse(c, req.Stream, &rpc.CheckResult{
			IsSensitive: true,
			Reason:      r.sensitiveMessage,
		})
		return
	}
	if r.admissionDenied != nil {
		finishLLMTraceWithError(r.generationRecorder, r.admissionDenied, types.TraceErrUpstreamError)
		r.handler.handleAdmissionDenied(c, req.Stream, r.admissionDenied)
		return
	}
	if r.internalErr != nil {
		finishLLMTraceWithError(r.generationRecorder, r.internalErr, types.TraceErrUpstreamError)
		if isReasoningRewriteError(r.internalErr) {
			r.handler.handleProxyError(c, req.Stream, r.internalErr)
			return
		}
		writeResponsesError(c, http.StatusInternalServerError, types.ErrCodeInternal, types.ErrTypeServer, r.internalErr.Error())
		return
	}
	if r.lastOutcome == nil {
		if r.lastReject != nil {
			finishResponsesAdapterRequestError(c, r.lastReject.Target, r.generationRecorder, r.lastReject.RejectStage, r.lastReject.Err)
			writeResponsesError(c, http.StatusBadRequest, adapterErrorCode(r.lastReject.Err), types.ErrTypeInvalidRequest, r.lastReject.Err.Error())
			return
		}
		err := r.lastErr
		if err == nil {
			err = fmt.Errorf("/v1/responses is disabled for this model")
			finishLLMTraceWithError(r.generationRecorder, err, types.TraceErrGateway)
			writeResponsesError(c, http.StatusBadRequest, types.ErrCodeUnsupportedFeature, types.ErrTypeInvalidRequest, err.Error())
			return
		}
		finishLLMTraceWithError(r.generationRecorder, err, types.TraceErrUpstreamUnavailable)
		r.handler.handleProxyError(c, req.Stream, err)
		return
	}

	final := r.lastOutcome
	if final.RetryWriter.Buffered() {
		SetMetricsModelTarget(SetMetricsModelParams{C: c, ModelTarget: final.Target, IsStream: req.Stream})
		if replayErr := final.RetryWriter.ReplayBufferedResponse(); replayErr != nil {
			slog.WarnContext(ctx, "failed to replay buffered responses error", slog.Any("error", replayErr))
		}
	}
	if err := final.Finalize(); err != nil {
		finishLLMTraceWithError(r.generationRecorder, err, types.TraceErrUpstreamError)
		writeResponsesError(c, http.StatusBadGateway, types.ErrCodeUpstreamResponseInvalid, types.ErrTypeAPI, err.Error())
		return
	}

	statusCode := retryWriterStatusCode(final.RetryWriter)
	if statusCode != http.StatusOK {
		responseBody := truncateChatResponseBodyForLog(final.RetryWriter.responseBodyForLog())
		SetMetricsError(c, "upstream_error", fmt.Sprintf("upstream returned %d: %s", statusCode, responseBody))
	}

	responsesUsage := preComputeUsage(ctx, final.Counter)
	RecordMetrics(RecordMetricsParams{
		C:              c,
		Ctx:            ctx,
		FinalWrite:     final.RetryWriter,
		Counter:        final.Counter,
		ProxyStartTime: r.proxyStartTime,
		Usage:          responsesUsage,
	})
	c.Request = c.Request.WithContext(types.WithResponsesInputMedia(ctx, final.Target.Upstream, req.Input))
	traceInput := newResponsesTracePostProcessInput(r.generationRecorder, req, statusCode, final.RetryWriter.FirstWriteAt())
	r.handler.recordResponsesUsageWithTrace(c, final.Counter, responsesUsage, r.meta.TenantID, final.Target, final.LogCapture, traceInput, r.plan)
}
