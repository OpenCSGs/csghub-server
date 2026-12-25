package handler

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"
	llmtrace "opencsg.com/csghub-server/aigateway/component/trace"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/handler/speech/dashscope"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/proxy"
	commontrace "opencsg.com/csghub-server/common/utils/trace"
)

// SpeechHandlerImpl extends OpenAIHandlerImpl to serve the
// /v1/audio/speech and /v1/audio/speech/batch endpoints through the
// three-stage pipeline.
type SpeechHandlerImpl struct {
	*OpenAIHandlerImpl
	speechPipeline *speechPipelineHandler
	orchestrator   *plan.Orchestrator
}

func NewSpeechHandler(openai *OpenAIHandlerImpl) *SpeechHandlerImpl {
	h := &SpeechHandlerImpl{
		OpenAIHandlerImpl: openai,
		speechPipeline:    &speechPipelineHandler{handler: openai},
	}

	h.orchestrator = newOrchestrator(openai)

	return h
}

// Speech handles POST /v1/audio/speech.
// @Summary      Generate speech from text
// @Description  Sends an OpenAI-compatible text-to-speech request to the backend model and returns audio. Without stream_format the response is one complete audio body. With stream_format="audio" the configured encoding is streamed as chunked audio (audio/mpeg, audio/wav, audio/pcm, ...) and the end of the body marks completion. With stream_format="sse" (or the legacy stream=true alias) the response is text/event-stream carrying speech.audio.delta (base64 audio chunks), speech.audio.done (usage and duration) and speech.audio.error events. voice accepts a preset name or a custom voice object {"id":"..."}; instructions, speed and response_format are forwarded to the backend. Closing the client connection cancels the gateway request to the backend.
// @Tags         AIGateway
// @Accept       json
// @Produce      audio/wav,audio/mpeg,audio/pcm,text/event-stream
// @Param        request body  types.SpeechRequest true "Speech generation request"
// @Success      200  {file}  binary "Audio data or streaming response"
// @Failure      400  {object}  error "Bad request, unsupported parameter or sensitive input"
// @Failure      404  {object}  error "Model not found"
// @Failure      500  {object}  error "Internal server error"
// @Router       /v1/audio/speech [post]
func (h *SpeechHandlerImpl) Speech(c *gin.Context) {
	h.orchestrator.Dispatch(c, h.speechPipeline, h.speechPipeline)
}

// SpeechBatch handles POST /v1/audio/speech/batch.
// @Summary      Generate speech for multiple texts in a single request
// @Description  Sends an OpenAI-compatible batch text-to-speech request to the backend model and returns base64-encoded audio results
// @Tags         AIGateway
// @Accept       json
// @Produce      json
// @Param        request body  types.BatchSpeechRequest true "Batch speech generation request"
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  error "Bad request or sensitive input"
// @Failure      404  {object}  error "Model not found"
// @Failure      500  {object}  error "Internal server error"
// @Router       /v1/audio/speech/batch [post]
func (h *SpeechHandlerImpl) SpeechBatch(c *gin.Context) {
	h.orchestrator.Dispatch(c, h.speechPipeline, h.speechPipeline)
}

// speechPipelineHandler implements plan.MetadataExtractor and
// plan.ProtocolHandler for the /v1/audio/speech and /v1/audio/speech/batch endpoints.
type speechPipelineHandler struct {
	handler *OpenAIHandlerImpl
}

var (
	_ plan.MetadataExtractor = (*speechPipelineHandler)(nil)
	_ plan.ProtocolHandler   = (*speechPipelineHandler)(nil)
)

// speechParsedBody carries the parsed speech request through the pipeline.
// For batch requests, isBatch is true and batchReq is set.
type speechParsedBody struct {
	IsBatch  bool
	Req      *types.SpeechRequest
	BatchReq *types.BatchSpeechRequest
}

// PromptText extracts the TTS input text for the capacity admission TPM
// estimate (satisfies types.PromptTextProvider). Speech content moderation
// runs in Execute via CheckImagePrompts and does NOT use this method. The
// input is plain text, so speech requests reserve like text generation (the
// reservation is reclaimed at finalize because speech upstreams report no
// token usage).
func (b *speechParsedBody) PromptText() string {
	if b == nil {
		return ""
	}
	if b.Req != nil {
		return b.Req.Input
	}
	if b.BatchReq != nil {
		return strings.Join(b.BatchReq.InputTexts(), "\n")
	}
	return ""
}

// --- Phase 1: Extract ---

func (h *speechPipelineHandler) Extract(c *gin.Context) (*types.RequestMetadata, error) {
	username := httpbase.GetCurrentUser(c)
	nsUUID := httpbase.GetCurrentNamespaceUUID(c)

	// Determine if this is a batch request based on the route.
	isBatch := c.FullPath() == "/v1/audio/speech/batch"

	if isBatch {
		var req types.BatchSpeechRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
				Code: types.ErrCodeInvalidRequest, Message: err.Error(), Type: types.ErrTypeInvalidRequest,
			}})
			return nil, err
		}
		if strings.TrimSpace(req.Model) == "" || len(req.Items) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
				Code: types.ErrCodeInvalidRequest, Message: "Model and items cannot be empty", Type: types.ErrTypeInvalidRequest,
			}})
			return nil, fmt.Errorf("model and items cannot be empty")
		}
		if len(req.Items) > maxSpeechBatchItems {
			c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
				Code: types.ErrCodeInvalidRequest, Message: fmt.Sprintf("too many items, at most %d items are allowed per batch", maxSpeechBatchItems), Type: types.ErrTypeInvalidRequest,
			}})
			return nil, fmt.Errorf("too many batch items")
		}
		inputTexts := req.InputTexts()
		totalChars := 0
		for _, text := range inputTexts {
			totalChars += len([]rune(text))
		}
		if totalChars > maxSpeechBatchInputChars {
			c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
				Code: types.ErrCodeInvalidRequest, Message: fmt.Sprintf("total input text too long, at most %d characters are allowed per batch", maxSpeechBatchInputChars), Type: types.ErrTypeInvalidRequest,
			}})
			return nil, fmt.Errorf("batch input too long")
		}

		return &types.RequestMetadata{
			Protocol:      string(types.ProtocolChat),
			Task:          "speech",
			Model:         req.Model,
			TenantID:      nsUUID,
			UserID:        username,
			PriorityScope: httpbase.GetAPIKeyPriorityScope(c),
			Streaming:     false,
			Headers:       c.Request.Header,
			ParsedBody:    &speechParsedBody{IsBatch: true, BatchReq: &req},
		}, nil
	}

	var req types.SpeechRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: err.Error(), Type: types.ErrTypeInvalidRequest,
		}})
		return nil, err
	}
	if strings.TrimSpace(req.Model) == "" || strings.TrimSpace(req.Input) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: "Model and input cannot be empty", Type: types.ErrTypeInvalidRequest,
		}})
		return nil, fmt.Errorf("model and input cannot be empty")
	}
	if err := validateSpeechRequest(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: err.Error(), Type: types.ErrTypeInvalidRequest,
		}})
		return nil, err
	}

	return &types.RequestMetadata{
		Protocol:          string(types.ProtocolChat),
		Task:              "speech",
		Model:             req.Model,
		TenantID:          nsUUID,
		UserID:            username,
		PriorityScope:     httpbase.GetAPIKeyPriorityScope(c),
		Streaming:         req.StreamFormat != nil && *req.StreamFormat == speechStreamFormatSSE,
		ResponseStreaming: req.StreamFormat != nil,
		Headers:           c.Request.Header,
		ParsedBody:        &speechParsedBody{IsBatch: false, Req: &req},
	}, nil
}

// --- Phase 3: Execute ---

func (h *speechPipelineHandler) Execute(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan) error {
	nsUUID := meta.TenantID
	requestID := commontrace.GetTraceIDInGinContext(c)
	ctx := plan.FinishPreflight(c, meta.Model, p.ModelTarget)

	mt := p.ModelTarget
	parsed := meta.ParsedBody.(*speechParsedBody)

	// Check model task supports speech.
	if !supportsSpeechTask(mt.Model.Task) {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeModelTaskMismatch, Message: fmt.Sprintf("model '%s' does not support audio generation", meta.Model), Type: types.ErrTypeInvalidRequest,
		}})
		return nil
	}
	if parsed.IsBatch && dashscope.Matches(dashScopeTarget(mt)) {
		writeSpeechError(c, http.StatusBadRequest, types.ErrCodeUnsupportedFeature, "batch speech is not supported for this model", types.ErrTypeInvalidRequest)
		return nil
	}

	var traceMetadata map[string]any
	var inputTextForSafety string
	var marshalReq any

	if parsed.IsBatch {
		inputTexts := parsed.BatchReq.InputTexts()
		inputTextForSafety = strings.Join(inputTexts, "\n")
		traceMetadata = map[string]any{
			"aigateway.audio.batch_items": len(parsed.BatchReq.Items),
		}
		marshalReq = parsed.BatchReq
	} else {
		inputTextForSafety = parsed.Req.Input
		traceMetadata = speechTraceMetadata(parsed.Req)
		marshalReq = parsed.Req
	}

	traceCtx, generationRecorder := h.handler.startModalGenerationTrace(ctx, modalTraceStartInput{
		API:           c.FullPath(),
		OperationName: modalTraceOperationGenerateContent,
		OutputType:    modalTraceOutputAudio,
		RequestID:     requestID,
		NSUUID:        nsUUID,
		ModelID:       meta.Model,
		ModelTarget: &resolvedModelTarget{
			Model: mt.Model, Upstream: mt.Upstream, Target: mt.Target, Host: mt.Host, ModelName: mt.ModelName,
		},
		Metadata: traceMetadata,
	})
	ctx = traceCtx
	c.Request = c.Request.WithContext(traceCtx)

	// Content-safety check via CheckImagePrompts (stays in Execute). The
	// model-level enrollment gate applies here too: a model with the check
	// disabled must not reach the moderation service.
	if h.handler.checkModalPromptSensitive(modalPromptCheckInput{
		Ctx: ctx, Response: c, Recorder: generationRecorder,
		Model: mt.Model, Provider: mt.Upstream.Provider,
		Prompt: inputTextForSafety, AccountID: nsUUID,
		ErrorLabel: "failed to check speech input: ",
	}) {
		return nil
	}

	if !parsed.IsBatch && dashscope.Matches(dashScopeTarget(mt)) {
		statusCode, counter := dashscope.Execute(c, ctx, mt, parsed.Req, generationRecorder)
		if counter != nil {
			h.recordSpeechUsage(c, ctx, meta, mt, counter, generationRecorder, statusCode)
		}
		return nil
	}

	// Marshal request with resolved model name.
	if parsed.IsBatch {
		parsed.BatchReq.Model = mt.ModelName
	} else {
		parsed.Req.Model = mt.ModelName
	}
	bodyBytes, err := json.Marshal(marshalReq)
	if err != nil {
		finishModalGenerationTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		c.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{
			Code: types.ErrCodeInternal, Message: err.Error(), Type: types.ErrTypeServer,
		}})
		return nil
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	c.Request.ContentLength = int64(len(bodyBytes))
	c.Request.Header.Set("Content-Type", "application/json")

	if err := applyModelAuthHeadersToRequest(c.Request, mt.Model); err != nil {
		finishModalGenerationTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		slog.ErrorContext(ctx, "invalid auth head", slog.String("model", mt.ModelName), slog.Any("error", err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{
			Code: types.ErrCodeInternal, Message: types.MsgInternalError, Type: types.ErrTypeServer,
		}})
		return nil
	}

	proxyOptions := []proxy.ReverseProxyOption{proxy.WithoutAcceptEncoding()}
	if !parsed.IsBatch && meta.MetricsStreaming() {
		proxyOptions = append(proxyOptions, proxy.WithFlushInterval(-1))
	}
	rp, err := newArchiveProxy(mt.Target, proxyOptions...)
	if err != nil {
		finishModalGenerationTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		slog.ErrorContext(ctx, "failed to create reverse proxy", slog.Any("error", err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{
			Code: types.ErrCodeInternal, Message: types.MsgInternalError, Type: types.ErrTypeServer,
		}})
		return nil
	}

	var proxyToApi string
	if parsed.IsBatch {
		proxyToApi = speechBatchProxyPath(ctx, mt.Model.Endpoint)
		slog.InfoContext(ctx, "proxy audio speech batch request to model endpoint",
			slog.Any("target", mt.Target), slog.Any("host", mt.Host),
			slog.Any("user", meta.UserID), slog.Any("model_id", meta.Model),
			slog.Any("items", len(parsed.BatchReq.Items)))
	} else {
		proxyToApi = ""
		if mt.Model.Endpoint != "" {
			uri, err := url.ParseRequestURI(mt.Model.Endpoint)
			if err != nil {
				slog.WarnContext(ctx, "endpoint has wrong struct", slog.String("model", mt.ModelName))
			} else {
				proxyToApi = uri.Path
			}
		}
		slog.InfoContext(ctx, "proxy audio speech request to model endpoint",
			slog.Any("target", mt.Target), slog.Any("host", mt.Host),
			slog.Any("user", meta.UserID), slog.Any("model_id", meta.Model))
	}

	speechCounter := token.NewAudioUsageCounter(nil)
	speechCounter.Text(inputTextForSafety)

	var w http.ResponseWriter
	if parsed.IsBatch {
		w = NewResponseWriterWrapperSpeechBatch(c.Writer, speechCounter)
	} else {
		w = NewResponseWriterWrapperSpeech(c.Writer, speechCounter)
	}
	rp.ServeHTTP(w, c.Request, proxyToApi, mt.Host)

	// Record status code for non-streaming.
	var statusCode int
	if rw, ok := w.(interface{ StatusCode() int }); ok {
		statusCode = rw.StatusCode()
	}

	h.recordSpeechUsage(c, ctx, meta, mt, speechCounter, generationRecorder, statusCode)
	return nil
}

// recordSpeechUsage records the metering event and modal generation trace for
// a speech request. It is shared by the OpenAI-compatible proxy path and the
// DashScope native adapter.
func (h *speechPipelineHandler) recordSpeechUsage(
	c *gin.Context,
	ctx context.Context,
	meta *types.RequestMetadata,
	mt *types.ModelTarget,
	speechCounter *token.AudioUsageCounter,
	generationRecorder llmtrace.GenerationRecorder,
	statusCode int,
) {
	nsUUID := meta.TenantID
	tokenID := httpbase.GetCurrentTokenID(c)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.ErrorContext(ctx, "panic in speech usage recording", slog.Any("panic", r))
			}
		}()
		usageCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()

		var usage *token.Usage
		if isSuccessfulStatus(statusCode) {
			var usageErr error
			usage, usageErr = speechCounter.Usage(usageCtx)
			if usageErr != nil {
				slog.ErrorContext(usageCtx, "failed to get audio speech token usage", slog.Any("error", usageErr))
			}
		}
		if generationRecorder != nil {
			recordModalGenerationTraceCompletion(modalTraceCompletionInput{
				Recorder:   generationRecorder,
				Provider:   mt.Model.Provider,
				Model:      mt.ModelName,
				Usage:      usage,
				StatusCode: statusCode,
			})
			generationRecorder.End()
		}

		if isSuccessfulStatus(statusCode) && usage != nil {
			if err := h.handler.openaiComponent.RecordUsageFromTokenUsage(usageCtx, nsUUID, mt.Model, mt.ModelName, usage, tokenID); err != nil {
				slog.ErrorContext(usageCtx, "failed to record audio speech usage", slog.Any("error", err))
			}
		}
	}()
}

// dashScopeTarget adapts a resolved model target to the fields the DashScope
// speech adapter uses to recognise its native protocol.
func dashScopeTarget(mt *types.ModelTarget) dashscope.Target {
	if mt == nil {
		return dashscope.Target{}
	}
	var provider, endpoint string
	if mt.Model != nil {
		provider, endpoint = mt.Model.Provider, mt.Model.Endpoint
	}
	return dashScopeTargetFields(provider, mt.Upstream.Provider, endpoint, mt.Target)
}

func dashScopeResolvedTarget(mt *resolvedModelTarget) dashscope.Target {
	if mt == nil {
		return dashscope.Target{}
	}
	var provider, endpoint string
	if mt.Model != nil {
		provider, endpoint = mt.Model.Provider, mt.Model.Endpoint
	}
	return dashScopeTargetFields(provider, mt.Upstream.Provider, endpoint, mt.Target)
}

func dashScopeTargetFields(provider, upstreamProvider, endpoint, target string) dashscope.Target {
	if provider == "" {
		provider = upstreamProvider
	}
	return dashscope.Target{Provider: provider, Endpoint: endpoint, URL: target}
}

func writeSpeechError(c *gin.Context, status int, code, message, errType string) {
	c.JSON(status, gin.H{"error": types.Error{Code: code, Message: message, Type: errType}})
}

func speechTraceMetadata(req *types.SpeechRequest) map[string]any {
	metadata := make(map[string]any, 3)
	var preset string
	if len(req.Voice) > 0 && json.Unmarshal(req.Voice, &preset) == nil && preset != "" {
		metadata["aigateway.audio.voice"] = preset
	}
	if req.ResponseFormat != nil {
		metadata["aigateway.audio.response_format"] = *req.ResponseFormat
	}
	if req.StreamFormat != nil {
		metadata["aigateway.audio.stream_format"] = *req.StreamFormat
	}
	return metadata
}

// --- Error handling ---

func (h *speechPipelineHandler) HandlePlanError(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, err error) {
	if pt := plan.GetPreflightTracer(c); pt != nil {
		pt.RecordError(err, "plan_error")
		plan.SetPreflightTracer(c, nil)
	}

	frontendURL := ""
	if h.handler.config != nil {
		frontendURL = h.handler.config.Frontend.URL
	}
	handleOpenAIPlanError(c, meta, p, err, frontendURL)
}
