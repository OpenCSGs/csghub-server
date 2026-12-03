package handler

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component"
	llmtrace "opencsg.com/csghub-server/aigateway/component/trace"
	"opencsg.com/csghub-server/aigateway/handler/anthropic"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/proxy"
	commontypes "opencsg.com/csghub-server/common/types"
)

// messagesHandlerBridge adapts OpenAIHandlerImpl to the anthropic.Handler
// dependency interfaces.  It delegates proxy execution, usage recording,
// metrics recording, LLM tracing, and LLM log publishing to the existing
// handler infrastructure.
//
// The Planner is constructed directly from OpenAIHandlerImpl and does not
// go through the bridge.
type messagesHandlerBridge struct {
	handler *OpenAIHandlerImpl
}

// newMessagesHandlerBridge creates a bridge from an OpenAIHandlerImpl.
func newMessagesHandlerBridge(h *OpenAIHandlerImpl) *messagesHandlerBridge {
	return &messagesHandlerBridge{handler: h}
}

// toMessagesDeps converts the bridge into the Deps struct expected by
// anthropic.New.  The bridge implements all required interfaces.
func (b *messagesHandlerBridge) toMessagesDeps() anthropic.Deps {
	deps := anthropic.Deps{
		RetainRoutingBody:  b.handler.retainAutoRoutingBody,
		ProxyExecutor:      b,
		UsageRecorder:      b,
		AdmissionFinalizer: b,
		MetricsRecorder:    b,
	}
	if b.handler.llmTracer != nil {
		deps.LLMTracer = &llmTracerAdapter{tracer: b.handler.llmTracer}
	}
	deps.LLMLogRecorderFactory = &llmLogRecorderFactoryAdapter{}
	if b.handler.llmLogPublisher != nil {
		deps.LLMLogPublisher = &llmLogPublisherAdapter{publisher: b.handler.llmLogPublisher}
	}
	return deps
}

// --- ProxyExecutor ---

func (b *messagesHandlerBridge) ServeProxy(c *gin.Context, backendURL, host string, responseWriter types.HTTPResponseWriter) {
	target := types.RouteCallTargetFromContext(c.Request.Context())
	// The planner's protocol is authoritative, including custom upstream paths.
	if target.Protocol == "" {
		target.Protocol = "messages"
		if strings.Contains(backendURL, "/chat/completions") {
			target.Protocol = "chat"
		} else if strings.Contains(backendURL, "/responses") {
			target.Protocol = "responses"
		}
	}
	var body []byte
	if decision := types.AutoRouteDecisionFromContext(c.Request.Context()); decision != nil && decision.Feedback != nil {
		var readErr error
		body, readErr = types.ReadRequestBody(c.Request.Body)
		if readErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"type": "error", "error": gin.H{"type": types.ErrTypeInvalidRequest, "message": readErr.Error()}})
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
	}
	if decision := types.AutoRouteDecisionFromContext(c.Request.Context()); decision != nil && decision.RewriteReasoning != nil {
		var err error
		body, err = types.ReadRequestBody(c.Request.Body)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"type": "error", "error": gin.H{"type": types.ErrTypeInvalidRequest, "message": err.Error()}})
			return
		}
		body, err = decision.RewriteReasoning(target.UpstreamID, target.Protocol, body)
		if err != nil {
			SetMetricsError(c, "proxy_error", err.Error())
			c.JSON(http.StatusInternalServerError, gin.H{"type": "error", "error": gin.H{"type": types.ErrTypeAPI, "message": err.Error()}})
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		c.Request.ContentLength = int64(len(body))
	}
	observation := component.ObserveRouteCall(c.Request.Context(), target, body)
	rp, err := newArchiveProxy(backendURL, proxy.WithoutAcceptEncoding(), proxy.WithResponseModifier(observation.Modify))
	if err != nil {
		observation.Finish(err)
		c.JSON(http.StatusBadGateway, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    types.ErrTypeAPI,
				"message": "failed to create reverse proxy: " + err.Error(),
			},
		})
		return
	}
	// Extract the path from backendURL so the reverse proxy director
	// overrides the client's request path (e.g. /v1/messages) with the
	// correct upstream path (e.g. /v1/chat/completions).
	apiPath := ""
	if parsed, perr := url.Parse(backendURL); perr == nil && parsed.Path != "" {
		apiPath = parsed.Path
	}
	proxyErr := rp.(proxy.ErrorReportingReverseProxy).ServeHTTPWithError(responseWriter, c.Request, apiPath, host)
	observation.Finish(proxyErr)
}

// --- UsageRecorder ---

func (b *messagesHandlerBridge) RecordUsage(ctx context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) error {
	return b.handler.openaiComponent.RecordUsageFromTokenUsage(ctx, nsUUID, model, targetModelName, usage, tokenID)
}

// --- AdmissionFinalizer ---

// FinalizeCapacityAdmission converts the anthropic-local usage into the
// gateway token usage and closes the capacity admission lease.
func (b *messagesHandlerBridge) FinalizeCapacityAdmission(ctx context.Context, lease *types.AdmissionLease, usage *types.AdmissionUsage) {
	if usage == nil {
		b.handler.openaiComponent.FinalizeCapacityAdmission(ctx, lease, nil)
		return
	}
	b.handler.openaiComponent.FinalizeCapacityAdmission(ctx, lease, &token.Usage{
		TotalTokens: usage.TotalTokens,
	})
}

// --- MetricsRecorder ---

func (b *messagesHandlerBridge) RecordTokenUsage(c *gin.Context, inputTokens, outputTokens, cachedPromptTokens int64) {
	if inputTokens == 0 && outputTokens == 0 {
		return
	}
	usage := &token.Usage{
		PromptTokens:       inputTokens,
		CompletionTokens:   outputTokens,
		TotalTokens:        inputTokens + outputTokens,
		CachedPromptTokens: cachedPromptTokens,
	}
	RecordMetrics(RecordMetricsParams{
		C:     c,
		Ctx:   c.Request.Context(),
		Usage: usage,
	})
}

// --- LLMTracer ---

// llmTracerAdapter wraps the handler's llmtrace.LLMTracer to satisfy
// anthropic.LLMTracer.  It selects StartGeneration or StartStreamingGeneration
// based on the GenerationStart.Mode.
type llmTracerAdapter struct {
	tracer llmtrace.LLMTracer
}

func (a *llmTracerAdapter) StartGeneration(ctx context.Context, input types.GenerationStart) (context.Context, anthropic.GenerationRecorder) {
	var start func(ctx context.Context, input types.GenerationStart) (context.Context, llmtrace.GenerationRecorder)
	if input.Mode == types.GenerationModeStream {
		start = a.tracer.StartStreamingGeneration
	} else {
		start = a.tracer.StartGeneration
	}
	traceCtx, recorder := start(ctx, input)
	if traceCtx == nil {
		traceCtx = ctx
	}
	if recorder == nil {
		return traceCtx, nil
	}
	return traceCtx, &generationRecorderWrapper{recorder: recorder}
}

// generationRecorderWrapper adapts trace.GenerationRecorder to
// anthropic.GenerationRecorder.
type generationRecorderWrapper struct {
	recorder llmtrace.GenerationRecorder
}

func (w *generationRecorderWrapper) SetUsage(usage types.TokenUsage) {
	w.recorder.SetUsage(usage)
}

func (w *generationRecorderWrapper) SetResponse(response types.GenerationResponse) {
	w.recorder.SetResponse(response)
}

func (w *generationRecorderWrapper) SetFirstChunk(firstChunk types.GenerationFirstChunk) {
	w.recorder.SetFirstChunk(firstChunk)
}

func (w *generationRecorderWrapper) SetError(err error, code string) {
	w.recorder.SetError(err, code)
}

func (w *generationRecorderWrapper) End() {
	w.recorder.End()
}

// --- LLMLogRecorderFactory ---

// llmLogRecorderFactoryAdapter wraps component.NewLLMLogRecorder to satisfy
// anthropic.LLMLogRecorderFactory.
type llmLogRecorderFactoryAdapter struct{}

func (a *llmLogRecorderFactoryAdapter) NewLLMLogRecorder(requestID, modelID, userUUID string, req commontypes.LLMLogRequest, metadata map[string]any) (anthropic.LLMLogRecorder, error) {
	recorder, err := component.NewLLMLogRecorder(requestID, modelID, userUUID, req, metadata)
	if err != nil {
		return nil, err
	}
	return &llmLogRecorderWrapper{recorder: recorder}, nil
}

// llmLogRecorderWrapper adapts component.LLMLogRecorder to
// anthropic.LLMLogRecorder.
type llmLogRecorderWrapper struct {
	recorder component.LLMLogRecorder
}

func (w *llmLogRecorderWrapper) Completion(resp types.ChatCompletion) {
	w.recorder.Completion(resp)
}

func (w *llmLogRecorderWrapper) AppendCompletionChunk(chunk types.ChatCompletionChunk) {
	w.recorder.AppendCompletionChunk(chunk)
}

func (w *llmLogRecorderWrapper) Record() (*commontypes.LLMLogRecord, error) {
	return w.recorder.Record()
}

func (w *llmLogRecorderWrapper) Messages() ([]commontypes.LLMLogMessage, []commontypes.LLMLogMessage) {
	return w.recorder.Messages()
}

func (w *llmLogRecorderWrapper) TraceInfo() commontypes.LLMLogTraceInfo {
	return w.recorder.TraceInfo()
}

// --- LLMLogPublisher ---

// llmLogPublisherAdapter wraps component.LLMLogPublisher to satisfy
// anthropic.LLMLogPublisher.
type llmLogPublisherAdapter struct {
	publisher component.LLMLogPublisher
}

func (a *llmLogPublisherAdapter) PublishTrainingLog(message []byte) error {
	return a.publisher.PublishTrainingLog(message)
}

// --- PreflightTracer ---
//
// preflightTracerAdapter and related types are defined in preflight_tracer.go.
