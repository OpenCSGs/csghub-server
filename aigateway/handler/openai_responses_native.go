package handler

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component"
	llmtrace "opencsg.com/csghub-server/aigateway/component/trace"
	responsespkg "opencsg.com/csghub-server/aigateway/handler/responses"
	"opencsg.com/csghub-server/aigateway/httparchive"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/proxy"
)

func (h *OpenAIHandlerImpl) runNativeResponsesAttempt(attempt responsesAttemptRequest) responsesAttemptOutcome {
	c := attempt.C
	ctx := c.Request.Context()
	req := attempt.Req
	modelTarget := attempt.ModelTarget
	backendURL := attempt.RoutingDecision.BackendURL
	// Capacity admission: the plan-phase lease covers the pinned primary
	// upstream; rotate when this execution resolves a different upstream.
	if err := ensureAdmissionForAttempt(ctx, h, attempt.Plan, modelTarget); err != nil {
		endExecutePrepare(c, "admission_denied")
		return responsesAttemptOutcome{Target: modelTarget, Err: err}
	}
	responsesCounter := h.newResponsesTokenCounter(modelTarget)
	responsesCounter.Request(req)
	mapper, err := h.getResponsesIDMapper()
	if err != nil {
		endExecutePrepare(c, types.ErrCodeInternal)
		return responsesAttemptOutcome{Target: modelTarget, Err: err, InternalError: true}
	}
	body, err := req.MarshalNativeBody(modelTarget.ModelName)
	if err != nil {
		endExecutePrepare(c, types.ErrCodeInvalidRequest)
		return responsesAttemptOutcome{Target: modelTarget, Err: err, RejectRequest: true, RejectStage: "marshal"}
	}
	if err := applyModelAuthHeadersToRequest(c.Request, modelTarget.Model); err != nil {
		slog.WarnContext(ctx, "invalid auth header", slog.String("model", modelTarget.ModelName), slog.Any("error", err))
	}
	if decision := types.AutoRouteDecisionFromContext(ctx); decision != nil && decision.RewriteReasoning != nil {
		body, err = decision.RewriteReasoning(modelTarget.Upstream.ID, "responses", body)
		if err != nil {
			endExecutePrepare(c, "reasoning_rewrite_error")
			return responsesAttemptOutcome{Target: modelTarget, Err: err}
		}
	}
	SetMetricsModelTarget(SetMetricsModelParams{C: c, ModelTarget: modelTarget, IsStream: req.Stream})
	observation := component.ObserveRouteCall(ctx, types.RouteCallTarget{Model: modelTarget.Model.ID, UpstreamID: modelTarget.Upstream.ID, Protocol: "responses"}, body)
	rp, err := newArchiveProxy(backendURL, proxy.WithoutAcceptEncoding(), proxy.WithResponseModifier(observation.Modify))
	if err != nil {
		endExecutePrepare(c, "upstream_proxy_init_error")
		observation.Finish(err)
		return responsesAttemptOutcome{Target: modelTarget, Err: err}
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.Request.ContentLength = int64(len(body))
	transformer := newResponsesNativePayloadTransformer(
		mapper,
		responsespkg.IDClaims{
			NamespaceUUID: attempt.Owner,
			UpstreamID:    modelTarget.Upstream.ID,
		},
		attempt.PublicPreviousResponseID,
		responsesCounter,
		attempt.LogCapture,
	)
	slog.InfoContext(ctx, "proxy responses request to native upstream",
		slog.String("api", "/v1/responses"),
		slog.String("backend_api", "/v1/responses"),
		slog.String("responses_execution_mode", string(responsespkg.ResponsesModeNative)),
		slog.Int64("responses_route_upstream_id", modelTarget.Upstream.ID),
		slog.String("responses_route_provider", modelTarget.Model.Provider),
		slog.String("responses_route_model", modelTarget.ModelName),
	)
	proxyPath := resolveProxyPathFromModelEndpoint(backendURL, modelTarget.ModelName)
	sessionID := types.ModerationSessionIDFromContext(ctx)
	if sessionID == "" {
		sessionID = newResponsesModerationSessionID()
	}
	if req.Stream {
		transformer.upstreamPayload = observation.ShareResponsesStream()
	}
	nativeWriter := newResponsesNativeResponseWriter(c.Writer, req.Stream, transformer, attempt.Moderation, sessionID)
	retryWriter := newChatRetryResponseWriterWithOptions(nativeWriter, attempt.BufferOpts)
	endExecutePrepare(c, "")
	proxyErr := rp.(proxy.ErrorReportingReverseProxy).ServeHTTPWithError(retryWriter, httparchive.WithObservedModelAttempt(c.Request, modelTarget.Model.ID, observation.ArchiveAttempt), proxyPath, modelTarget.Host)
	normalizeProxyAttemptWriter(ctx, retryWriter, proxyErr)
	observation.Finish(proxyErr)
	return responsesAttemptOutcome{
		Target:      modelTarget,
		RetryWriter: retryWriter,
		Counter:     responsesCounter,
		LogCapture:  attempt.LogCapture,
		Finalize:    nativeWriter.Finalize,
	}
}

func (h *OpenAIHandlerImpl) executeNativeResponses(c *gin.Context, req *types.ResponsesRequest, modelTarget *resolvedModelTarget, decision responsespkg.RoutingDecision, owner, nsUUID, publicModelID, publicPreviousResponseID string, moderation component.Moderation, logCapture *responsespkg.LLMLogRecorder, generationRecorder llmtrace.GenerationRecorder, p *types.RequestPlan) {
	proxyStartTime := time.Now()
	outcome := h.runNativeResponsesAttempt(responsesAttemptRequest{
		C:                        c,
		Req:                      req,
		ModelTarget:              modelTarget,
		RoutingDecision:          decision,
		Owner:                    owner,
		NSUUID:                   nsUUID,
		PublicModelID:            publicModelID,
		PublicPreviousResponseID: publicPreviousResponseID,
		Moderation:               moderation,
		LogCapture:               logCapture,
		Plan:                     p,
	})
	if outcome.Err != nil {
		if types.IsAdmissionDenied(outcome.Err) {
			finishLLMTraceWithError(generationRecorder, outcome.Err, types.TraceErrUpstreamError)
			h.handleAdmissionDenied(c, req.Stream, outcome.Err)
			return
		}
		if outcome.InternalError {
			finishLLMTraceWithError(generationRecorder, outcome.Err, types.TraceErrUpstreamError)
			writeResponsesError(c, http.StatusInternalServerError, types.ErrCodeInternal, types.ErrTypeServer, outcome.Err.Error())
			return
		}
		if outcome.RejectRequest {
			finishLLMTraceWithError(generationRecorder, outcome.Err, types.TraceErrUpstreamError)
			writeResponsesError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, types.ErrTypeInvalidRequest, outcome.Err.Error())
			return
		}
		finishLLMTraceWithError(generationRecorder, outcome.Err, types.TraceErrUpstreamUnavailable)
		h.handleProxyError(c, req.Stream, outcome.Err)
		return
	}
	if err := outcome.Finalize(); err != nil {
		finishLLMTraceWithError(generationRecorder, err, types.TraceErrUpstreamError)
		writeResponsesError(c, http.StatusBadGateway, types.ErrCodeUpstreamResponseInvalid, types.ErrTypeAPI, err.Error())
		return
	}

	responsesUsage := preComputeUsage(c.Request.Context(), outcome.Counter)
	RecordMetrics(RecordMetricsParams{
		C:              c,
		Ctx:            c.Request.Context(),
		FinalWrite:     outcome.RetryWriter,
		Counter:        outcome.Counter,
		ProxyStartTime: proxyStartTime,
		Usage:          responsesUsage,
	})
	traceInput := newResponsesTracePostProcessInput(generationRecorder, req, retryWriterStatusCode(outcome.RetryWriter), outcome.RetryWriter.FirstWriteAt())
	h.recordResponsesUsageWithTrace(c, outcome.Counter, responsesUsage, nsUUID, modelTarget, logCapture, traceInput, p)
}
