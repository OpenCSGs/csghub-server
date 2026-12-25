package handler

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component"
	llmtrace "opencsg.com/csghub-server/aigateway/component/trace"
	responsespkg "opencsg.com/csghub-server/aigateway/handler/responses"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/compress"
)

// responsesAdapterRejection marks a Responses request the chat-completions
// adapter cannot serve. Planning (the upstream candidate filter) and execution
// (the selected target's adapter conversion) produce the same verdict; carrying
// the stage with the adapter error lets the plan-error path record the same
// metrics/log evidence and render the same wire body as execution.
type responsesAdapterRejection struct {
	Stage string
	Err   error
}

func (e *responsesAdapterRejection) Error() string { return e.Err.Error() }

func (e *responsesAdapterRejection) Unwrap() error { return e.Err }

// recordResponsesAdapterRequestError marks a gateway-side request rejection:
// the client's Responses request cannot be adapted to the upstream chat
// protocol, so no upstream call is made. It records the metrics error type and
// a structured warning shared by the planning and execution paths.
//
// The warning log deliberately omits the error text: conversion errors embed
// client-supplied input types and tool names, and the always-on log pipeline
// neither redacts arbitrary user data nor bounds the field length. Only
// low-cardinality enums are logged; the full text stays in the client response
// (and in the metrics event's client-visible error_message).
func recordResponsesAdapterRequestError(c *gin.Context, modelName, stage string, err error) {
	slog.WarnContext(c.Request.Context(), "responses chat adapter rejected request",
		slog.String("api", "/v1/responses"),
		slog.String("adapter", "chat_completions"),
		slog.String("stage", stage),
		slog.String("error_source", "gateway"),
		slog.String("error_type", types.TraceErrGateway),
		slog.String("error_code", adapterErrorCode(err)),
		slog.String("model", modelName))
	SetMetricsError(c, types.TraceErrGateway, err.Error())
}

// finishResponsesAdapterRequestError records the rejection and finishes the LLM
// trace as gateway-originated so operators do not mistake it for an upstream
// failure.
func finishResponsesAdapterRequestError(c *gin.Context, modelTarget *resolvedModelTarget, generationRecorder llmtrace.GenerationRecorder, stage string, err error) {
	modelName := ""
	if modelTarget != nil {
		modelName = modelTarget.ModelName
	}
	recordResponsesAdapterRequestError(c, modelName, stage, err)
	finishLLMTraceWithError(generationRecorder, err, types.TraceErrGateway)
}

func (h *OpenAIHandlerImpl) runAdapterResponsesAttempt(attempt responsesAttemptRequest) responsesAttemptOutcome {
	c := attempt.C
	ctx := c.Request.Context()
	req := attempt.Req
	modelTarget := attempt.ModelTarget
	if err := validateResponsesAdapterRequest(req); err != nil {
		endExecutePrepare(c, adapterErrorCode(err))
		return responsesAttemptOutcome{Target: modelTarget, Err: err, RejectRequest: true, RejectStage: "validation"}
	}
	chatReq, toolAliases, err := responsesToChatRequestResolved(ctx, req, modelTarget.ModelName, modelTarget.Upstream.Metadata)
	if err != nil {
		endExecutePrepare(c, adapterErrorCode(err))
		return responsesAttemptOutcome{Target: modelTarget, Err: err, RejectRequest: true, RejectStage: "conversion"}
	}
	responsesCounter := h.newResponsesTokenCounter(modelTarget)
	responsesCounter.Request(req)
	if req.Stream && !strings.Contains(modelTarget.Model.ImageID, "vllm-cpu") {
		chatReq.StreamOptions = &types.StreamOptions{IncludeUsage: true}
	}
	if err := applyModelAuthHeadersToRequest(c.Request, modelTarget.Model); err != nil {
		slog.WarnContext(ctx, "invalid auth header", slog.String("model", modelTarget.ModelName), slog.Any("error", err))
	}
	sessionID := types.ModerationSessionIDFromContext(ctx)
	if sessionID == "" {
		sessionID = newResponsesModerationSessionID()
	}
	writer := newResponsesAdapterResponseWriter(c.Writer, req.Stream, attempt.PublicModelID, responsesCounter, attempt.Moderation, sessionID, attempt.LogCapture)
	setResponsesAdapterToolResolver(writer, toolAliases)
	retryWriter, proxyErr := h.executeChatProxyAttemptWithOptions(c, writer, modelTarget, chatReq, attempt.Plan, attempt.BufferOpts)
	if proxyErr != nil {
		return responsesAttemptOutcome{Target: modelTarget, Err: proxyErr}
	}
	return responsesAttemptOutcome{
		Target:      modelTarget,
		RetryWriter: retryWriter,
		Counter:     responsesCounter,
		LogCapture:  attempt.LogCapture,
		Finalize: func() error {
			return writer.Finalize(retryWriterStatusCode(retryWriter))
		},
	}
}

func (h *OpenAIHandlerImpl) executeAdapterResponses(c *gin.Context, req *types.ResponsesRequest, modelTarget *resolvedModelTarget, nsUUID, publicModelID string, moderation component.Moderation, logCapture *responsespkg.LLMLogRecorder, generationRecorder llmtrace.GenerationRecorder, p *types.RequestPlan) {
	if err := validateResponsesAdapterRequest(req); err != nil {
		endExecutePrepare(c, adapterErrorCode(err))
		finishResponsesAdapterRequestError(c, modelTarget, generationRecorder, "validation", err)
		writeResponsesError(c, http.StatusBadRequest, adapterErrorCode(err), types.ErrTypeInvalidRequest, err.Error())
		return
	}
	chatReq, toolAliases, err := responsesToChatRequestResolved(c.Request.Context(), req, modelTarget.ModelName, modelTarget.Upstream.Metadata)
	if err != nil {
		endExecutePrepare(c, adapterErrorCode(err))
		finishResponsesAdapterRequestError(c, modelTarget, generationRecorder, "conversion", err)
		writeResponsesError(c, http.StatusBadRequest, adapterErrorCode(err), types.ErrTypeInvalidRequest, err.Error())
		return
	}
	responsesCounter := h.newResponsesTokenCounter(modelTarget)
	responsesCounter.Request(req)
	if req.Stream {
		if !strings.Contains(modelTarget.Model.ImageID, "vllm-cpu") {
			chatReq.StreamOptions = &types.StreamOptions{IncludeUsage: true}
		}
	}
	if err := applyModelAuthHeadersToRequest(c.Request, modelTarget.Model); err != nil {
		slog.WarnContext(c.Request.Context(), "invalid auth header", slog.String("model", modelTarget.ModelName), slog.Any("error", err))
	}
	// Reuse the per-request moderation session id the planner generated so
	// an asynchronous prompt verdict recorded under it gates this response;
	// when the prompt check never ran, fall back to a writer-local id.
	sessionID := types.ModerationSessionIDFromContext(c.Request.Context())
	if sessionID == "" {
		sessionID = newResponsesModerationSessionID()
	}
	writer := newResponsesAdapterResponseWriter(c.Writer, req.Stream, publicModelID, responsesCounter, moderation, sessionID, logCapture)
	setResponsesAdapterToolResolver(writer, toolAliases)
	proxyStartTime := time.Now()
	primaryWriter, proxyErr := h.executeChatProxyAttempt(c, writer, modelTarget, chatReq, p)
	if proxyErr != nil {
		finishLLMTraceWithError(generationRecorder, proxyErr, types.TraceErrUpstreamUnavailable)
		h.handleProxyError(c, req.Stream, proxyErr)
		return
	}
	finalWriter, fallbackErr := h.executeChatWithFallback(c, &chatContext{responseWriter: writer}, modelTarget, chatReq, primaryWriter, nsUUID, publicModelID, p, types.ProtocolResponses)
	if fallbackErr != nil {
		finishLLMTraceWithError(generationRecorder, fallbackErr, types.TraceErrUpstreamUnavailable)
		h.handleProxyError(c, req.Stream, fallbackErr)
		return
	}
	if err := writer.Finalize(retryWriterStatusCode(finalWriter)); err != nil {
		finishLLMTraceWithError(generationRecorder, err, types.TraceErrUpstreamError)
		writeResponsesError(c, http.StatusBadGateway, types.ErrCodeUpstreamResponseInvalid, types.ErrTypeAPI, err.Error())
		return
	}

	// Synchronously record proxy-level metrics before c.Next() returns.
	// Pre-compute usage once and share with the async post-process goroutine
	// to avoid duplicate counter.Usage() calls.
	responsesUsage := preComputeUsage(c.Request.Context(), responsesCounter)
	RecordMetrics(RecordMetricsParams{
		C:              c,
		Ctx:            c.Request.Context(),
		FinalWrite:     finalWriter,
		Counter:        responsesCounter,
		ProxyStartTime: proxyStartTime,
		Usage:          responsesUsage,
	})

	traceInput := newResponsesTracePostProcessInput(generationRecorder, req, retryWriterStatusCode(finalWriter), finalWriter.FirstWriteAt())
	h.recordResponsesUsageWithTrace(c, responsesCounter, responsesUsage, nsUUID, modelTarget, logCapture, traceInput, p)
}

func decodeResponsesAdapterChatBody(bufferWriter *bufferCommonResponseWriter) ([]byte, error) {
	if bufferWriter == nil {
		return nil, fmt.Errorf("upstream chat response is empty")
	}
	return compress.Decode(bufferWriter.Header().Get("Content-Encoding"), bufferWriter.body.Bytes())
}
