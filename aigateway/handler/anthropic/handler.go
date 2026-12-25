// Package anthropic implements the Anthropic Messages API (/v1/messages) for the
// AIGateway.  It follows the three-phase architecture:
//
//  1. Extract — parse the Anthropic Messages request and extract identity.
//  2. Plan — (delegated to the shared Planner) resolve model target, check
//     balance/quota/safety.
//  3. Execute — adapt the request for the upstream protocol (native = identity,
//     adapter = protocol transform), proxy, finalize, record metrics, usage,
//     LLM trace, and LLM training log.
//
// The handler implements both MetadataExtractor and ProtocolHandler.  The
// Orchestrator calls Extract → Plan → Execute in sequence.
package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/handler/protocol"
	"opencsg.com/csghub-server/aigateway/httparchive"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	commontypes "opencsg.com/csghub-server/common/types"
	commontrace "opencsg.com/csghub-server/common/utils/trace"
)

// Handler handles Anthropic Messages API requests.
// It implements both MetadataExtractor and ProtocolHandler.
type Handler struct {
	Deps
}

// New creates a new anthropic Handler with the given dependencies.
func New(deps Deps) *Handler {
	return &Handler{deps}
}

// Ensure Handler implements MetadataExtractor and ProtocolHandler.
var (
	_ plan.MetadataExtractor = (*Handler)(nil)
	_ plan.ProtocolHandler   = (*Handler)(nil)
)

// --- Phase 1: Extract ---

// Extract parses the Anthropic Messages request and extracts identity
// information.  No business logic is performed here.
func (h *Handler) Extract(c *gin.Context) (*types.RequestMetadata, error) {
	username := httpbase.GetCurrentUser(c)
	nsUUID := httpbase.GetCurrentNamespaceUUID(c)
	// Resolve the security-evaluation identity before the control headers are
	// stripped: the Planner must see the same request id the chat path uses.
	plan.ResolveSecurityEvalState(c)

	req := &types.AnthropicMessagesRequest{RetainRoutingBody: h.RetainRoutingBody}
	if err := c.BindJSON(req); err != nil {
		writeBadRequest(c, fmt.Sprintf("invalid request body: %v", err))
		return nil, err
	}
	if err := req.Validate(); err != nil {
		writeBadRequest(c, err.Error())
		return nil, err
	}

	// The evaluation control headers are gateway metadata; the upstream must
	// never see them (a chained gateway would re-record, strict upstreams may
	// reject unknown headers).
	plan.StripSecurityEvalHeaders(c)

	return &types.RequestMetadata{
		Protocol:        string(types.ProtocolMessages),
		Task:            "messages",
		Model:           req.Model,
		TenantID:        nsUUID,
		UserID:          username,
		PriorityScope:   httpbase.GetAPIKeyPriorityScope(c),
		Streaming:       req.Stream,
		Headers:         c.Request.Header,
		ParsedBody:      req,
		CandidateFilter: messagesCandidateFilter(req),
	}, nil
}

func messagesCandidateFilter(req *types.AnthropicMessagesRequest) types.UpstreamCandidateFilter {
	if !plan.CandidateFilteringEnabled {
		return nil
	}
	checked := make(map[protocol.AdapterKind]error)
	return func(_ context.Context, model types.Model, upstream commontypes.UpstreamConfig) error {
		if upstream.Source == commontypes.UpstreamSourceLite {
			return nil
		}
		decision, err := plan.ResolveCandidateProtocol(types.ProtocolMessages, model, upstream, upstream.URL)
		if err != nil || decision.Mode != protocol.ModeAdapter {
			return err
		}
		if err, ok := checked[decision.AdapterKind]; ok {
			return err
		}
		err = checkMessagesAdapterRequest(req, decision.AdapterKind, types.CapabilityFor(decision.UpstreamProtocol))
		checked[decision.AdapterKind] = err
		return err
	}
}

func checkMessagesAdapterRequest(req *types.AnthropicMessagesRequest, kind protocol.AdapterKind, capability types.ProtocolCapability) error {
	if missing := checkAdapterCapabilities(req, capability); len(missing) != 0 {
		return unsupportedFeature(missing[0])
	}
	switch kind {
	case protocol.AdapterMessagesToChat:
		_, err := messagesToChatRequest(req, "", capability.Thinking)
		return err
	case protocol.AdapterMessagesToResponses:
		_, err := messagesToResponsesRequest(req, "")
		return err
	}
	return nil
}

// --- Phase 3: Execute ---

// Execute adapts the request for the upstream protocol, then runs the
// common execution skeleton: set body, apply auth headers, set SSE headers,
// proxy, finalize, record usage/metrics, start/finish LLM trace, publish
// LLM training log, and commit usage limit.
//
// If the adapt step fails the error is rendered inline and Execute returns nil.
func (h *Handler) Execute(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan) error {
	// Planning has consumed the routing snapshot; adaptation uses the parsed fields.
	if req, ok := meta.ParsedBody.(*types.AnthropicMessagesRequest); ok {
		req.RawBody = nil
	}

	// Record resolved model on the preflight span and end it.
	if pt := plan.GetPreflightTracer(c); pt != nil {
		pt.SetTargetModel(meta.Model, p.ModelTarget)
		pt.End()
		plan.SetPreflightTracer(c, nil)
	}

	// Start LLM generation trace.
	requestID := commontrace.GetTraceIDInGinContext(c)
	traceCtx, generationRecorder := h.startMessagesTrace(c.Request.Context(), c.Request.Header, meta, p, requestID)
	c.Request = c.Request.WithContext(traceCtx)

	if h.FallbackCoordinator != nil {
		return h.executeWithFallback(c, meta, p, requestID, generationRecorder)
	}

	// Create LLM log recorder for training log capture.
	logCapture := h.createLogCapture(c.Request.Context(), meta, p, requestID)

	adapted, err := h.adapt(c, meta, p, logCapture)
	if err != nil {
		finishLLMTraceWithError(generationRecorder, err, types.TraceErrUpstreamError)
		// Check for unsupported capability errors (from checkAdapterCapabilities).
		if missing := extractUnsupportedCapabilities(err); len(missing) > 0 {
			writeUnsupportedCapability(c, missing)
			return nil
		}
		writeError(c, http.StatusBadRequest, ErrTypeInvalidRequest, err.Error())
		return nil
	}

	// 1. Set the request body.
	c.Request.Body = types.NewRequestBody(adapted.Body)
	c.Request.ContentLength = int64(len(adapted.Body))

	// 2. Apply auth headers. This must run even when the upstream has no
	// configured auth: ApplyRequestAuthHeadersToRequest also removes the gateway's
	// inbound bearer and clears any stale upstream Proxy-Authorization context.
	upstreamAuthHeader := ""
	modelName := ""
	if p.ModelTarget != nil {
		upstreamAuthHeader = p.ModelTarget.Upstream.AuthHeader
		modelName = p.ModelTarget.ModelName
	}
	if err := types.ApplyRequestAuthHeadersToRequest(c.Request, upstreamAuthHeader); err != nil {
		finishLLMTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		slog.ErrorContext(c.Request.Context(), "invalid auth header",
			slog.String("model", modelName),
			slog.Any("error", err))
		writeError(c, http.StatusInternalServerError, ErrTypeAPI, "an internal error occurred while processing the request")
		return nil
	}

	// 3. Set SSE headers for streaming.
	if meta.Streaming {
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("Connection", "keep-alive")
	}

	// 4. Execute the proxy request.
	host := ""
	if p.ModelTarget != nil {
		host = p.ModelTarget.Host
		if p.ModelTarget.Model != nil {
			c.Request = c.Request.WithContext(types.WithRouteCallTarget(c.Request.Context(), types.RouteCallTarget{Model: p.ModelTarget.Model.ID, UpstreamID: p.ModelTarget.Upstream.ID, Protocol: string(p.UpstreamProtocol)}))
		}
	}
	h.ProxyExecutor.ServeProxy(c, p.BackendURL, host, adapted.Writer)

	// 5. Finalize the writer.
	if f, ok := adapted.Writer.(finalizer); ok {
		if err := f.Finalize(); err != nil {
			slog.WarnContext(c.Request.Context(), "response writer finalize error",
				slog.Any("error", err))
		}
	}

	// 6. Extract usage.
	var usage tokenUsage
	if up, ok := adapted.Writer.(usageProvider); ok {
		usage = up.Usage()
	}

	// 8. Record token usage metrics (sync — before c.Next() returns).
	if h.MetricsRecorder != nil {
		h.MetricsRecorder.RecordTokenUsage(c, usage.PromptTokens, usage.CompletionTokens, usage.CachedPromptTokens)
	}

	// 9. Async post-process: usage record, usage limit commit, LLM trace
	//    completion, and LLM training log publishing.
	statusCode := 200
	if sw, ok := adapted.Writer.(statusProvider); ok {
		statusCode = sw.StatusCode()
	}
	request, _ := meta.ParsedBody.(*types.AnthropicMessagesRequest)
	usageCtx := types.WithMessagesInputMedia(c.Request.Context(), p.ModelTarget.Upstream, request)
	h.runPostProcessAsync(usageCtx, postProcessInput{
		NSUUID:          meta.TenantID,
		TokenID:         httpbase.GetCurrentTokenID(c),
		Model:           p.ModelTarget.Model,
		TargetModelName: p.ModelTarget.ModelName,
		Usage:           &usage,
		LogCapture:      logCapture,
		Trace: tracePostProcessInput{
			Recorder:   generationRecorder,
			Completion: generationRecorder != nil,
			Stream:     meta.Streaming,
			StatusCode: statusCode,
		},
		StatusCode:     statusCode,
		AdmissionLease: h.takeAdmissionLease(usageCtx, p, statusCode),
	})

	return nil
}

// finalizer is implemented by response writers that need a Finalize step
// after the proxy completes (e.g. to extract usage or convert the response
// body).
type finalizer interface {
	Finalize() error
}

// usageProvider is implemented by response writers that can report token
// usage after the response is finalized.
type usageProvider interface {
	Usage() tokenUsage
}

// statusProvider is implemented by response writers that can report their
// final HTTP status code.
type statusProvider interface {
	StatusCode() int
}

// startMessagesTrace starts an LLM generation trace for the Messages protocol.
// Returns (ctx, nil) when tracing is disabled.
func (h *Handler) startMessagesTrace(ctx context.Context, headers http.Header, meta *types.RequestMetadata, p *types.RequestPlan, requestID string) (context.Context, GenerationRecorder) {
	if h.LLMTracer == nil || p.ModelTarget == nil || p.ModelTarget.Model == nil {
		return ctx, nil
	}
	mode := types.GenerationModeSync
	if meta.Streaming {
		mode = types.GenerationModeStream
	}
	req := meta.ParsedBody.(*types.AnthropicMessagesRequest)
	return h.LLMTracer.StartGeneration(ctx, types.GenerationStart{
		RequestID:      requestID,
		ConversationID: extractMessagesSessionID(headers),
		UserID:         meta.TenantID,
		Provider:       p.ModelTarget.Model.Provider,
		RequestModel:   meta.Model,
		ResolvedModel:  p.ModelTarget.ModelName,
		Mode:           mode,
		Tools:          messagesTraceTools(req),
		ToolCount:      len(req.Tools),
		MaxTokens:      messagesTraceMaxTokens(req),
		Temperature:    req.Temperature,
		TopP:           req.TopP,
		Metadata: map[string]any{
			"aigateway.api":      "/v1/messages",
			"aigateway.model_id": p.ModelTarget.Model.ID,
		},
	})
}

// createLogCapture creates an LLM log recorder for training log capture.
// Returns nil when the factory is not configured.
func (h *Handler) createLogCapture(ctx context.Context, meta *types.RequestMetadata, p *types.RequestPlan, requestID string) LLMLogRecorder {
	if h.LLMLogRecorderFactory == nil || p.ModelTarget == nil || p.ModelTarget.Model.ServedByEdgeNode() {
		return nil
	}
	req := meta.ParsedBody.(*types.AnthropicMessagesRequest)
	logReq, err := anthropicRequestToLLMLogRequest(req)
	if err != nil {
		slog.WarnContext(ctx, "failed to convert request for llmlog capture", slog.Any("error", err))
		logReq = commontypes.LLMLogRequest{Stream: req.Stream}
	}
	recorder, err := h.LLMLogRecorderFactory.NewLLMLogRecorder(
		requestID,
		p.ModelTarget.ModelName,
		meta.TenantID,
		logReq,
		map[string]any{
			"source":   "aigateway",
			"api":      "/v1/messages",
			"stream":   req.Stream,
			"provider": p.ModelTarget.Model.Provider,
			"svc_name": p.ModelTarget.Model.SvcName,
		},
	)
	if err != nil {
		slog.WarnContext(ctx, "failed to initialize llmlog training capture", slog.Any("error", err))
		return nil
	}
	return recorder
}

// runPostProcessAsync runs the post-processing goroutine after the upstream
// response completes.  It mirrors handler.runChatPostProcessAsync:
//   - LLM trace completion (usage, response, error status)
//   - Usage limit commit
//   - Usage record (only on successful status)
//   - LLM training log publishing
func (h *Handler) runPostProcessAsync(ctx context.Context, input postProcessInput) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in messages post-process", slog.Any("panic", r))
				if h.AdmissionFinalizer != nil && input.AdmissionLease != nil {
					h.AdmissionFinalizer.FinalizeCapacityAdmission(context.WithoutCancel(ctx), input.AdmissionLease, nil)
				}
				if input.Trace.Recorder != nil {
					input.Trace.Recorder.End()
				}
			}
		}()

		usageCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()

		// LLM trace completion.
		if input.Trace.Recorder != nil {
			var inputMsgs, outputMsgs []types.GenerationMessage
			var traceInfo commontypes.LLMLogTraceInfo
			if input.LogCapture != nil {
				in, out := input.LogCapture.Messages()
				inputMsgs = llmlogMessagesToGenerationMessages(in)
				outputMsgs = llmlogMessagesToGenerationMessages(out)
				traceInfo = input.LogCapture.TraceInfo()
			}
			recordMessagesTraceCompletion(input.Trace, input.Model, input.TargetModelName, input.Usage, inputMsgs, outputMsgs, traceInfo)
			input.Trace.Recorder.End()
		}

		// Finalize the capacity admission lease owned by this worker.
		if h.AdmissionFinalizer != nil && input.AdmissionLease != nil {
			var admissionUsage *types.AdmissionUsage
			if input.Usage != nil {
				admissionUsage = &types.AdmissionUsage{TotalTokens: input.Usage.TotalTokens}
			}
			lease := input.AdmissionLease
			input.AdmissionLease = nil
			h.AdmissionFinalizer.FinalizeCapacityAdmission(usageCtx, lease, admissionUsage)
		}

		// Record usage (only on successful status).
		if h.UsageRecorder != nil && input.Model != nil && input.Usage != nil && isSuccessfulStatus(input.StatusCode) {
			if err := h.UsageRecorder.RecordUsage(usageCtx, input.NSUUID, input.Model, input.TargetModelName, input.Usage.toUsage(), input.TokenID); err != nil {
				slog.ErrorContext(usageCtx, "failed to record token usage", slog.Any("error", err))
			}
		}

		// Publish LLM training log.
		if h.LLMLogPublisher != nil && input.LogCapture != nil && !input.Model.ServedByEdgeNode() {
			record, recordErr := input.LogCapture.Record()
			if recordErr != nil {
				// This can happen when the upstream returns an empty response
				// (e.g. no SSE events).  Log as a warning rather than an error
				// since it is not actionable.
				slog.WarnContext(usageCtx, "no llmlog training record to publish", slog.Any("error", recordErr))
				return
			}
			if record == nil {
				return
			}
			payload, marshalErr := json.Marshal(record)
			if marshalErr != nil {
				slog.ErrorContext(usageCtx, "failed to marshal llmlog training record", slog.Any("error", marshalErr))
				return
			}
			if publishErr := h.LLMLogPublisher.PublishTrainingLog(payload); publishErr != nil {
				slog.ErrorContext(usageCtx, "failed to publish llmlog training record", slog.Any("error", publishErr))
			}
		}
	}()
}

func (h *Handler) takeAdmissionLease(ctx context.Context, p *types.RequestPlan, statusCode int) *types.AdmissionLease {
	if h.AdmissionFinalizer == nil {
		return nil
	}
	return p.TakeSuccessfulAdmissionLease(ctx, statusCode)
}

// adapt transforms the request for the upstream protocol and creates the
// response writer.  This is the protocol-specific part of Execute.
func (h *Handler) adapt(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, logCapture LLMLogRecorder) (*types.AdaptResult, error) {
	req := meta.ParsedBody.(*types.AnthropicMessagesRequest)

	switch protocol.ExecutionMode(p.RouteMode) {
	case protocol.ModeNative:
		return h.adaptNative(c, req, p, logCapture)
	case protocol.ModeAdapter:
		c.Request = c.Request.WithContext(httparchive.WithAdaptedMessagesQuery(c.Request.Context(), func() []byte { return mixedArchiveQuery(req) }))
		switch protocol.AdapterKind(p.AdapterKind) {
		case protocol.AdapterMessagesToChat:
			return h.adaptToChat(c, req, p, logCapture)
		case protocol.AdapterMessagesToResponses:
			return h.adaptToResponses(c, req, p, logCapture)
		default:
			return nil, fmt.Errorf("unsupported adapter: %s", p.AdapterKind)
		}
	default:
		return nil, fmt.Errorf("unsupported route mode: %s", p.RouteMode)
	}
}

// --- Error handling ---

// HandlePlanError renders the protocol-specific error response for a Plan-phase
// rejection.  The RequestPlan's ErrorCode identifies the category.
func (h *Handler) HandlePlanError(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, err error) {
	// Record preflight error if the span is still open.
	if pt := plan.GetPreflightTracer(c); pt != nil {
		pt.RecordError(err, "plan_error")
		plan.SetPreflightTracer(c, nil)
	}

	if handleRoutingInputPlanError(c, p, err) {
		return
	}
	if p != nil {
		switch p.ErrorCode {
		case types.PlanErrModelNotFound:
			writeError(c, http.StatusNotFound, ErrTypeNotFound, err.Error())
			return
		case types.PlanErrModelUnavailable:
			writeError(c, http.StatusServiceUnavailable, ErrTypeOverloaded, err.Error())
			return
		case types.PlanErrUpstreamPriorityDenied:
			// The caller's user-tag priority admits no available upstream of
			// this model: a client-facing 403, not an outage.
			writeError(c, http.StatusForbidden, ErrTypePermission, err.Error())
			return
		case types.PlanErrInsufficientBalance:
			writeError(c, http.StatusPaymentRequired, ErrTypeInvalidRequest,
				fmt.Sprintf("insufficient balance: %v", err))
			return
		case types.PlanErrQuotaExceeded:
			// The tenant's token plan allowance for this model is spent.
			writeError(c, http.StatusTooManyRequests, ErrTypeRateLimit, err.Error())
			return
		case types.PlanErrUserRateLimitExceeded:
			// The USER's own per-user RPM/TPM limit (model-level or
			// gateway-global) is spent for the current window.
			retryAfter := int64(1)
			var rateLimitErr *types.UserRateLimitExceededError
			if errors.As(err, &rateLimitErr) {
				if rateLimitErr.RetryAfterSeconds > 0 {
					retryAfter = rateLimitErr.RetryAfterSeconds
				}
			}
			c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
			writeError(c, http.StatusTooManyRequests, ErrTypeRateLimit, err.Error())
			return
		case types.PlanErrQueueTimeout:
			// The client's queue-wait tolerance expired, not the capacity
			// gate: 408, no Retry-After.
			writeError(c, http.StatusRequestTimeout, ErrTypeAPI,
				types.MsgQueueTimeout)
			return
		case types.PlanErrQueueCancelled:
			// The request left the queue because the CLIENT went away
			// (mid-queue disconnect): same 408 shape as queue_timeout for
			// consistency with the OpenAI path. The response rarely reaches
			// a disconnected client; this covers the race where the
			// disconnect is only observed after the plan phase.
			writeError(c, http.StatusRequestTimeout, ErrTypeAPI,
				types.MsgQueueCancelled)
			return
		case types.PlanErrCapacityExceeded:
			message := types.MsgCapacityExceeded
			retryAfter := int64(1)
			if p.Admission != nil {
				if p.Admission.Reason != "" {
					message = "model capacity exceeded: " + p.Admission.Reason
				}
				if p.Admission.RetryAfterSeconds > 0 {
					retryAfter = p.Admission.RetryAfterSeconds
				}
			}
			// Retry-After is a retry hint, not a capacity guarantee.
			c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
			writeError(c, http.StatusTooManyRequests, ErrTypeRateLimit, message)
			return
		case types.PlanErrDisabled:
			if missing := extractUnsupportedCapabilities(err); len(missing) > 0 {
				writeUnsupportedCapability(c, missing)
				return
			}
			writeError(c, http.StatusBadRequest, ErrTypeUnsupported,
				fmt.Sprintf("/v1/messages is not available for this model: %v", err))
			return
		case types.PlanErrInternal:
			writeError(c, http.StatusInternalServerError, ErrTypeAPI,
				types.MsgInternalError)
			return
		case types.PlanErrSensitive:
			message := types.MsgContentBlocked
			if p.Safety != nil && p.Safety.Message != "" {
				message = p.Safety.Message
			}
			writeSensitiveResponse(c, meta.Streaming, &SensitiveResult{
				IsSensitive: true,
				Message:     message,
			})
			return
		}
	}
	slog.ErrorContext(c.Request.Context(), "messages plan error",
		slog.String("model", meta.Model), slog.Any("error", err))
	writeError(c, http.StatusInternalServerError, ErrTypeAPI, err.Error())
}

// extractUnsupportedCapabilities checks if the error is an unsupported
// capability error and returns the missing capabilities list.
func extractUnsupportedCapabilities(err error) []string {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "unsupported_feature:") {
		return nil
	}
	feature := strings.TrimPrefix(msg, "unsupported_feature:")
	return []string{feature}
}

// writeSensitiveResponse writes a blocked-content response in Anthropic format.
func writeSensitiveResponse(c *gin.Context, stream bool, result *SensitiveResult) {
	message := types.MsgContentBlocked
	if result != nil && result.Message != "" {
		message = result.Message
	}
	if stream {
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("Connection", "keep-alive")
		msgID := newMessagesResponseID()
		writeSSEEvent(c, "message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":    msgID,
				"type":  "message",
				"role":  "assistant",
				"model": "",
				"usage": map[string]any{"input_tokens": 0, "output_tokens": 0},
			},
		})
		writeSSEEvent(c, "content_block_start", map[string]any{
			"type":          "content_block_start",
			"index":         0,
			"content_block": map[string]any{"type": "text", "text": ""},
		})
		writeSSEEvent(c, "content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": 0,
			"delta": map[string]any{"type": "text_delta", "text": message},
		})
		writeSSEEvent(c, "content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": 0,
		})
		stopReason := "end_turn"
		writeSSEEvent(c, "message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil},
			"usage": map[string]any{"output_tokens": 0},
		})
		writeSSEEvent(c, "message_stop", map[string]any{"type": "message_stop"})
		return
	}
	c.JSON(http.StatusOK, types.AnthropicMessagesResponse{
		ID:      newMessagesResponseID(),
		Type:    "message",
		Role:    "assistant",
		Model:   "",
		Content: []types.AnthropicContentBlock{{Type: "text", Text: message}},
		Usage:   types.AnthropicMessagesUsage{},
	})
}

// writeSSEEvent marshals data as JSON and writes it as an SSE event.
func writeSSEEvent(c *gin.Context, eventType string, data any) {
	jsonData, err := json.Marshal(data)
	if err != nil {
		return
	}
	fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", eventType, jsonData)
	c.Writer.Flush()
}
