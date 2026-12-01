package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component"
	llmtrace "opencsg.com/csghub-server/aigateway/component/trace"
	responsespkg "opencsg.com/csghub-server/aigateway/handler/responses"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/proxy"
)

func (h *OpenAIHandlerImpl) executeNativeResponses(c *gin.Context, req *types.ResponsesRequest, modelTarget *resolvedModelTarget, decision responsespkg.RoutingDecision, owner, nsUUID, publicModelID, publicPreviousResponseID string, moderation component.Moderation, logCapture *responsespkg.LLMLogRecorder, generationRecorder llmtrace.GenerationRecorder, p *types.RequestPlan) {
	backendURL := decision.BackendURL
	// Capacity admission: the plan-phase lease covers the pinned primary
	// upstream; rotate when this execution resolves a different upstream.
	if err := ensureAdmissionForAttempt(c.Request.Context(), h, p, modelTarget); err != nil {
		finishLLMTraceWithError(generationRecorder, err, types.TraceErrUpstreamError)
		h.handleAdmissionDenied(c, req.Stream, err)
		return
	}
	responsesCounter := h.newResponsesTokenCounter(modelTarget)
	responsesCounter.Request(req)
	mapper, err := h.getResponsesIDMapper()
	if err != nil {
		finishLLMTraceWithError(generationRecorder, err, types.TraceErrUpstreamError)
		writeResponsesError(c, http.StatusInternalServerError, types.ErrCodeInternal, types.ErrTypeServer, err.Error())
		return
	}
	reqCopy := *req
	reqCopy.Model = modelTarget.ModelName
	body, err := json.Marshal(&reqCopy)
	if err != nil {
		finishLLMTraceWithError(generationRecorder, err, types.TraceErrUpstreamError)
		writeResponsesError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, types.ErrTypeInvalidRequest, err.Error())
		return
	}
	if err := applyModelAuthHeaders(c.Request.Header, modelTarget.Model); err != nil {
		slog.WarnContext(c.Request.Context(), "invalid auth header", slog.String("model", modelTarget.ModelName), slog.Any("error", err))
	}
	if decision := types.AutoRouteDecisionFromContext(c.Request.Context()); decision != nil && decision.RewriteReasoning != nil {
		body, err = decision.RewriteReasoning(modelTarget.Upstream.ID, "responses", body)
		if err != nil {
			finishLLMTraceWithError(generationRecorder, err, types.TraceErrUpstreamError)
			h.handleProxyError(c, req.Stream, err)
			return
		}
	}
	observation := component.ObserveRouteCall(c.Request.Context(), types.RouteCallTarget{Model: modelTarget.Model.ID, UpstreamID: modelTarget.Upstream.ID, Protocol: "responses"}, body)
	rp, err := newArchiveProxy(backendURL, proxy.WithoutAcceptEncoding(), proxy.WithResponseModifier(observation.Modify))
	if err != nil {
		observation.Finish(err)
		finishLLMTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		h.handleProxyError(c, req.Stream, err)
		return
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.Request.ContentLength = int64(len(body))
	transformer := newResponsesNativePayloadTransformer(
		mapper,
		responsespkg.IDClaims{
			NamespaceUUID: owner,
			UpstreamID:    modelTarget.Upstream.ID,
		},
		publicPreviousResponseID,
		responsesCounter,
		logCapture,
	)
	slog.InfoContext(c.Request.Context(), "proxy responses request to native upstream",
		slog.String("api", "/v1/responses"),
		slog.String("backend_api", "/v1/responses"),
		slog.String("responses_execution_mode", string(responsespkg.ResponsesModeNative)),
		slog.Int64("responses_route_upstream_id", modelTarget.Upstream.ID),
		slog.String("responses_route_provider", modelTarget.Model.Provider),
		slog.String("responses_route_model", modelTarget.ModelName),
	)
	proxyPath := resolveProxyPathFromModelEndpoint(backendURL, modelTarget.ModelName)
	// Reuse the per-request moderation session id the planner generated so
	// an asynchronous prompt verdict recorded under it gates this response;
	// when the prompt check never ran, fall back to a writer-local id.
	sessionID := types.ModerationSessionIDFromContext(c.Request.Context())
	if sessionID == "" {
		sessionID = newResponsesModerationSessionID()
	}
	writer := newResponsesNativeResponseWriter(c.Writer, req.Stream, transformer, moderation, sessionID)
	proxyStartTime := time.Now()
	proxyErr := rp.(proxy.ErrorReportingReverseProxy).ServeHTTPWithError(writer, c.Request, proxyPath, modelTarget.Host)
	observation.Finish(proxyErr)
	if err := writer.Finalize(); err != nil {
		finishLLMTraceWithError(generationRecorder, err, types.TraceErrUpstreamError)
		writeResponsesError(c, http.StatusBadGateway, types.ErrCodeUpstreamResponseInvalid, types.ErrTypeAPI, err.Error())
		return
	}

	// Finalize transforms non-streaming responses and captures their usage, so
	// collect metrics only after it completes while still on the request path.
	// Pre-compute usage once and share with the async post-process goroutine
	// to avoid duplicate counter.Usage() calls.
	responsesUsage := preComputeUsage(c.Request.Context(), responsesCounter)
	RecordMetrics(RecordMetricsParams{
		C:              c,
		Ctx:            c.Request.Context(),
		FinalWrite:     writer,
		Counter:        responsesCounter,
		ProxyStartTime: proxyStartTime,
		Usage:          responsesUsage,
	})
	traceInput := newResponsesTracePostProcessInput(generationRecorder, req, writer.StatusCode(), writer.FirstWriteAt())
	h.recordResponsesUsageWithTrace(c, responsesCounter, responsesUsage, nsUUID, modelTarget, logCapture, traceInput, admissionLeaseFromPlan(p))
}
