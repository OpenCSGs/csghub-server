package handler

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"opencsg.com/csghub-server/aigateway/component/pii"
	"opencsg.com/csghub-server/aigateway/component/securityevents"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	commontypes "opencsg.com/csghub-server/common/types"
)

// ChatHandlerImpl extends OpenAIHandlerImpl to serve the
// /v1/chat/completions endpoint through the three-stage pipeline
// (Extract → Plan → Execute).  It embeds *OpenAIHandlerImpl so all
// shared infrastructure is reused, and adds the chat-specific pipeline
// handler + Orchestrator wiring.
type ChatHandlerImpl struct {
	*OpenAIHandlerImpl
	chatPipeline *chatPipelineHandler
	orchestrator *plan.Orchestrator
}

// NewChatHandler creates a ChatHandlerImpl from an existing
// OpenAIHandlerImpl.
func NewChatHandler(openai *OpenAIHandlerImpl) *ChatHandlerImpl {
	h := &ChatHandlerImpl{
		OpenAIHandlerImpl: openai,
		chatPipeline:      &chatPipelineHandler{handler: openai},
	}

	h.orchestrator = newOrchestrator(openai)

	return h
}

// Chat handles POST /v1/chat/completions.
// @Security     ApiKey
// @Summary      Create chat completion
// @Description  Sends an OpenAI-compatible chat completion request to the backend model and returns the response. Streams Server-Sent Events when `stream: true`.
// @Tags         AIGateway
// @Accept       json
// @Produce      json
// @Param        request body types.ChatCompletionRequest true "Chat completion request"
// @Success      200  {object}  map[string]interface{} "OK"
// @Success      200  {object}  string "Server-Sent Events stream when stream=true"
// @Failure      400  {object}  error "Bad request"
// @Failure      402  {object}  error "Insufficient balance"
// @Failure      404  {object}  error "Model not found"
// @Failure      429  {object}  error "Usage limit exceeded"
// @Failure      500  {object}  error "Internal server error"
// @Router       /v1/chat/completions [post]
func (h *ChatHandlerImpl) Chat(c *gin.Context) {
	h.orchestrator.Dispatch(c, h.chatPipeline, h.chatPipeline)
}

// chatPipelineHandler implements plan.MetadataExtractor and
// plan.ProtocolHandler for the /v1/chat/completions endpoint.  It moves
// the shared admission logic (model resolution, balance, usage limit,
// content safety) into the Planner, keeping only the protocol-specific
// Execute logic (endpoint compatibility, trace setup, proxy with
// fallback/retry, metrics, async post-process) in this handler.
type chatPipelineHandler struct {
	handler *OpenAIHandlerImpl
}

// Ensure chatPipelineHandler implements both interfaces.
var (
	_ plan.MetadataExtractor = (*chatPipelineHandler)(nil)
	_ plan.ProtocolHandler   = (*chatPipelineHandler)(nil)
)

// chatParsedBody carries the parsed request plus fields the Execute
// phase needs but the Planner does not.
type chatParsedBody struct {
	Req *types.ChatCompletionRequest
}

// PromptText satisfies types.PromptTextProvider so the Planner can extract
// prompt text for input content-safety checking.
func (b *chatParsedBody) PromptText() string {
	if b == nil || b.Req == nil {
		return ""
	}
	return b.Req.PromptText()
}

// HasMultimodalContent implements types.MultimodalContentProvider so the
// capacity admission adapter sees through this wrapper to the request's
// multimodal content (image/audio parts skip the text-based TPM estimate).
func (b *chatParsedBody) HasMultimodalContent() bool {
	if b == nil || b.Req == nil {
		return false
	}
	return b.Req.HasMultimodalContent()
}

// AutoRouteContext satisfies types.AutoRouteContextProvider so the Planner
// can describe the turn to the model ranking service.
func (b *chatParsedBody) AutoRouteContext() types.AutoRouteInput {
	if b == nil || b.Req == nil {
		return types.AutoRouteInput{}
	}
	return b.Req.AutoRouteContext()
}

// --- Phase 1: Extract ---

func (b *chatParsedBody) UpstreamCandidateFilter() types.UpstreamCandidateFilter {
	// Plan supplies the shared wire-protocol compatibility check. The Chat
	// path needs no additional adapter validation.
	return func(context.Context, types.Model, commontypes.UpstreamConfig) error { return nil }
}

func (h *chatPipelineHandler) Extract(c *gin.Context) (*types.RequestMetadata, error) {
	ctx := c.Request.Context()
	username := httpbase.GetCurrentUser(c)
	nsUUID := httpbase.GetCurrentNamespaceUUID(c)
	// Resolve the security-evaluation identity before the control headers are
	// stripped: the planner and the response writer must see the same id.
	evalState := plan.ResolveSecurityEvalState(c)

	chatReq := &types.ChatCompletionRequest{}
	if err := c.BindJSON(chatReq); err != nil {
		slog.ErrorContext(ctx, "invalid chat completion request body", slog.Any("error", err))
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: "", Message: routingRequestErrorMessage(err, "invalid chat completion request body"), Type: types.ErrTypeInvalidRequest,
		}})
		return nil, err
	}

	// PII masking rewrites the request before anything downstream sees it
	// (planner checks, auto-route context, token counting, trace, LLM log,
	// proxied body), so those consumers never observe the raw sensitive
	// text. It only runs when the deployment enabled masking AND the client
	// opted in via header — the gateway never rewrites payloads silently.
	optIn := piiCheckRequested(c)
	// The opt-in header is gateway control metadata: strip it so the
	// reverse proxy never forwards it upstream (a chained gateway would
	// re-mask, and strict upstreams may reject unknown control headers).
	c.Request.Header.Del(PIICheckHeader)
	if optIn {
		// The client asked for the check: make every "did not happen"
		// outcome visible at debug level so a missing mask is diagnosable.
		if h.handler.piiMasker == nil || !h.handler.piiMasker.Enabled() {
			slog.DebugContext(ctx, "pii check requested but disabled at deployment level")
		} else {
			switch outcome := h.handler.piiMasker.MaskChatRequest(ctx, chatReq); outcome {
			case pii.MaskApplied:
				slog.InfoContext(ctx, "pii check masked chat prompt")
				h.handler.newSecurityEventMeta(evalState, nsUUID, username, chatReq.Model).
					record(ctx, securityevents.PhasePII, securityevents.VerdictMask, nil)
			case pii.MaskClean:
				slog.DebugContext(ctx, "pii check ran, nothing to mask")
				h.handler.newSecurityEventMeta(evalState, nsUUID, username, chatReq.Model).
					record(ctx, securityevents.PhasePII, securityevents.VerdictAllow, nil)
			case pii.MaskFailed:
				// The check did not complete, so this request is not a clean
				// observation: leave it without an event rather than record an
				// allow row the report would count as a completed check.
				slog.WarnContext(ctx, "pii check failed, forwarding original request")
			default:
				slog.DebugContext(ctx, "pii check requested but did not run")
			}
		}
	}
	// The evaluation control headers are gateway metadata; the upstream must
	// never see them (a chained gateway would re-record, strict upstreams may
	// reject unknown headers).
	plan.StripSecurityEvalHeaders(c)

	return &types.RequestMetadata{
		Protocol:      string(types.ProtocolChat),
		Task:          "chat",
		Model:         chatReq.Model,
		TenantID:      nsUUID,
		UserID:        username,
		PriorityScope: httpbase.GetAPIKeyPriorityScope(c),
		Streaming:     chatReq.Stream,
		Headers:       c.Request.Header,
		ParsedBody:    &chatParsedBody{Req: chatReq},
	}, nil
}

// --- Phase 3: Execute ---

func (h *chatPipelineHandler) Execute(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan) error {
	captureChatRouteMetadata(c)
	pb := meta.ParsedBody.(*chatParsedBody)
	chatReq := pb.Req
	username := meta.UserID
	nsUUID := meta.TenantID
	modelID := meta.Model
	tokenID := httpbase.GetCurrentTokenID(c)

	mt := modelTargetToResolved(p.ModelTarget)

	// Apply the Planner-resolved BackendURL.  When the upstream is configured
	// as /responses or /messages but the client requests /chat/completions,
	// the routing layer rewrites the path to /v1/chat/completions (chat
	// fallback).  Override the model target so the proxy uses the rewritten
	// path instead of the original upstream URL.
	mt = withBackendURL(mt, p.BackendURL)

	// End the preflight span that was started by the entry handler.
	ctx := plan.FinishPreflight(c, modelID, p.ModelTarget)

	applyChatCompletionsEndpointCompatibility(ctx, mt)
	chatReq.Model = mt.ModelName

	if chatReq.Stream {
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		if !strings.Contains(mt.Model.ImageID, "vllm-cpu") {
			// Usage metering needs the final usage chunk. The raw-body proxy
			// path patches stream_options only when the gateway itself made
			// this decision; a client-provided stream_options value is
			// forwarded verbatim otherwise (e.g. vllm-cpu targets).
			chatReq.ForceStreamUsage = true
		}
	}

	requestID := plan.EvalRequestID(c)
	traceCtx, generationRecorder := h.handler.startChatTrace(
		ctx,
		c.Request.Header,
		modelID,
		mt,
		chatReq,
		requestID,
		nsUUID,
	)
	ctx = traceCtx
	c.Request = c.Request.WithContext(traceCtx)

	// The Planner already checked prompt-level content safety; if sensitive
	// content was detected, HandlePlanError rendered the response.  Here we
	// only need to determine whether to enable the moderation component for
	// stream-time output moderation, using the same model enrollment gate as
	// the prompt check (NeedSensitiveCheck && not whitelisted).
	modComponent := h.handler.sensitiveModeration(ctx, mt.Model, mt.Upstream.Provider)

	chatCtx := h.handler.setupChatContext(
		ctx,
		mt,
		chatReq,
		modComponent,
		c.Writer,
		requestID,
		nsUUID,
		h.handler.newSecurityEventMeta(plan.ResolveSecurityEvalState(c), nsUUID, username, modelID),
	)
	chatCtx.baseHeaders = c.Request.Header.Clone()
	defer chatCtx.responseWriter.ClearBuffer()

	chatCtx.tokenCounter.AppendPrompts(chatReq.Messages)

	if err := applyModelAuthHeadersToRequest(c.Request, mt.Model); err != nil {
		slog.WarnContext(ctx, "invalid auth head",
			slog.String("model", mt.ModelName),
			slog.Any("error", err))
	}

	proxyStartTime := time.Now()
	// The fallback loop mutates mt in place (applyChatFallbackTarget), so the
	// phase loggers must bind the target that is current at their time — the
	// primary logger binds the primary target, the fallback one re-binds
	// mt.Target after executeChatWithFallback returns.
	chatLog := func(targetKey string) *slog.Logger {
		return slog.With(
			slog.String("proxy_start_time", proxyStartTime.Format(time.RFC3339)),
			slog.Any("model_name", mt.ModelName),
			slog.Any("current_user", username),
			slog.Any(targetKey, mt.Target),
			slog.Any("host", mt.Host),
		)
	}
	log := chatLog("target")
	primaryWriter, proxyErr := h.handler.executeChatProxyAttempt(c, chatCtx.responseWriter, mt, chatReq, p)
	var (
		finalWriter *chatRetryResponseWriter
		err         error
	)
	if proxyErr != nil {
		canFallback := !types.IsAdmissionDenied(proxyErr) && !isReasoningRewriteError(proxyErr) && !isBoundRequest(meta, p) &&
			!clientCanceledAttempt(ctx, 0) &&
			(len(mt.AttemptTargets) > 0 || p.AutoRouteAlternatesRemaining() > 0)
		if !canFallback {
			finishLLMTraceWithError(generationRecorder, proxyErr, types.TraceErrUpstreamUnavailable)
			h.handler.handleProxyError(c, chatReq.Stream, proxyErr)
			log.ErrorContext(ctx, "failed to execute chat proxy", slog.Int("status", retryWriterStatusCode(primaryWriter)), slog.Any("error", proxyErr))
			return nil
		}
		log.WarnContext(ctx, "primary chat proxy attempt failed, trying fallback", slog.Any("error", proxyErr))
		finalWriter, err = h.handler.executeChatFallbackAfterPrimaryError(c, chatCtx, mt, chatReq, proxyErr, username, modelID, p, types.Protocol(meta.Protocol))
	} else {
		log.InfoContext(ctx, "proxy chat request to model target", slog.Int("status", primaryWriter.statusCode), slog.Int64("proxy_latency(ms)", time.Since(proxyStartTime).Milliseconds()), slog.Int64("ttft(ms)", retryWriterTTFTMs(primaryWriter, proxyStartTime, chatReq.Stream)))
		finalWriter, err = h.handler.executeChatWithFallback(c, chatCtx, mt, chatReq, primaryWriter, username, modelID, p, types.Protocol(meta.Protocol))
	}
	fallbackLog := chatLog("fallback_target")
	if err != nil {
		finishLLMTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		h.handler.handleProxyError(c, chatReq.Stream, err)
		fallbackLog.ErrorContext(ctx, "failed to execute chat fallback", slog.Int("status", retryWriterStatusCode(finalWriter)), slog.Any("error", err))
		return nil
	}
	fallbackLog.InfoContext(ctx, "fallback chat request to model target", slog.Int("status", retryWriterStatusCode(finalWriter)), slog.Int64("proxy_latency(ms)", time.Since(proxyStartTime).Milliseconds()),
		slog.Int64("ttft(ms)", retryWriterTTFTMs(finalWriter, proxyStartTime, chatReq.Stream)))

	// Surface upstream error bodies for troubleshooting: the retry writer
	// records the response body of failed attempts, truncated here to keep
	// large payloads out of the logs. The same excerpt lands on the
	// per-request metrics event (error_message column).
	if status := retryWriterStatusCode(finalWriter); status != http.StatusOK {
		responseBody := truncateChatResponseBodyForLog(finalWriter.responseBodyForLog())
		fallbackLog.ErrorContext(ctx, "chat upstream returned non-200 response",
			slog.Int("status", status),
			slog.String("response_body", responseBody))
		SetMetricsError(c, "upstream_error", fmt.Sprintf("upstream returned %d: %s", status, responseBody))
	}

	// Synchronously record proxy-level metrics before c.Next() returns.
	chatUsage := preComputeUsage(ctx, chatCtx.tokenCounter)
	RecordMetrics(RecordMetricsParams{
		C:              c,
		Ctx:            ctx,
		FinalWrite:     finalWriter,
		Counter:        chatCtx.tokenCounter,
		ProxyStartTime: proxyStartTime,
		Usage:          chatUsage,
	})

	ctx = types.WithChatInputMedia(ctx, mt.Upstream, chatReq.RawBody)
	status := retryWriterStatusCode(finalWriter)
	h.handler.runChatPostProcessAsync(ctx, chatPostProcessInput{
		NSUUID:          nsUUID,
		TokenID:         tokenID,
		Model:           mt.Model,
		TargetModelName: mt.ModelName,
		TokenCounter:    chatCtx.tokenCounter,
		Usage:           chatUsage,
		LogCapture:      chatCtx.logCapture,
		Trace:           newChatTracePostProcessInput(generationRecorder, chatReq, finalWriter),
		StatusCode:      status,
		AdmissionLease:  p.TakeSuccessfulAdmissionLease(ctx, status),
	})

	return nil
}

// --- Error handling ---

// chatResponseBodyLogLimit caps how much of an upstream response body is
// written into logs for troubleshooting.
const chatResponseBodyLogLimit = 4 * 1024

// truncateChatResponseBodyForLog truncates an upstream response body so
// error diagnostics stay readable without flooding the log. The cut point
// backs off to a valid UTF-8 rune start so multibyte characters are not
// split mid-sequence.
func truncateChatResponseBodyForLog(body string) string {
	if len(body) <= chatResponseBodyLogLimit {
		return body
	}
	cut := chatResponseBodyLogLimit
	for cut > 0 && !utf8.RuneStart(body[cut]) {
		cut--
	}
	return body[:cut] + "...(truncated)"
}

func (h *chatPipelineHandler) HandlePlanError(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, err error) {
	if pt := plan.GetPreflightTracer(c); pt != nil {
		pt.RecordError(err, "plan_error")
		plan.SetPreflightTracer(c, nil)
	}

	// Chat has a special sensitive-content response: it returns a 200 OK
	// with a canned blocked message (stream or JSON) instead of an error.
	if p != nil && p.ErrorCode == types.PlanErrSensitive {
		blockedResult := &rpc.CheckResult{
			IsSensitive: true,
			Reason:      "",
		}
		if p.Safety != nil && p.Safety.Message != "" {
			blockedResult.Reason = p.Safety.Message
		}
		handleSensitiveResponse(c, meta.Streaming, blockedResult)
		return
	}

	// For all other error categories, use the standard OpenAI error format.
	frontendURL := ""
	if h.handler.config != nil {
		frontendURL = h.handler.config.Frontend.URL
	}
	handleOpenAIPlanError(c, meta, p, err, frontendURL)
}
