package anthropic

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/shared"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

// Deps bundles all dependencies required by the anthropic Handler.
//
// The Handler owns its Execute-phase logic (proxy, auth headers, SSE
// headers, usage recording, metrics, usage-limit commit, preflight tracing,
// LLM trace, and LLM log publishing).  Each dependency is an explicit
// interface so the Handler has no compile-time dependency on the handler
// package — the handler package provides concrete adapters.
type Deps struct {
	// RetainRoutingBody selects requests requiring submitted routing provenance.
	RetainRoutingBody func(string) bool
	// ProxyExecutor executes a reverse proxy request to the upstream.
	ProxyExecutor ProxyExecutor
	// FallbackCoordinator optionally orchestrates execution-time fallback across
	// same-model AttemptTargets and Auto-routed Alternates. When nil, Execute
	// falls back to single-attempt ProxyExecutor.ServeProxy (tests).
	FallbackCoordinator FallbackCoordinator
	// UsageRecorder records token usage for billing/metering.
	UsageRecorder UsageRecorder
	// AdmissionFinalizer closes the capacity admission lease lifecycle after
	// the upstream response (release + TPM correction with real usage).
	// Optional: nil skips admission finalization (tests).
	AdmissionFinalizer AdmissionFinalizer
	// MetricsRecorder records request-level metrics.
	MetricsRecorder MetricsRecorder

	// LLMTracer is optional. When set, the Handler starts an LLM generation
	// trace before proxying and records completion/error after.
	LLMTracer LLMTracer
	// LLMLogRecorderFactory creates an LLM log recorder for capturing
	// input/output messages for training log publishing.
	LLMLogRecorderFactory LLMLogRecorderFactory
	// LLMLogPublisher is optional. When set, the Handler publishes the
	// captured LLM log record asynchronously after the response completes.
	LLMLogPublisher LLMLogPublisher
}

// ProxyExecutor executes a reverse proxy request to the upstream and writes
// the response through the provided writer.
type ProxyExecutor interface {
	ServeProxy(c *gin.Context, backendURL, host string, responseWriter types.HTTPResponseWriter)
}

// AttemptExecuteRequest bundles inputs for one proxied Messages attempt.
type AttemptExecuteRequest struct {
	Plan               *types.RequestPlan
	AttemptPlan        *types.RequestPlan
	Body               []byte
	Writer             types.HTTPResponseWriter
	Streaming          bool
	Phase              string
	FallbackAttempt    int
	RequestModelID     string
	BufferRetryable    bool
	BufferClientErrors bool
}

// AttemptOutcome reports the result of one proxied Messages attempt.
type AttemptOutcome struct {
	StatusCode         int
	Committed          bool
	StreamStarted      bool
	Buffered           bool
	FirstWriteAt       time.Time
	ResponseBodyForLog string
	Replay             func() error
	Err                error
	AdmissionDenied    bool
}

// InputSafetyStatus classifies the pre-forward input content-safety verdict
// for a Messages attempt so unavailable or unfinished checks are never treated
// as an explicit allow.
type InputSafetyStatus int

const (
	InputSafetyAllow InputSafetyStatus = iota
	InputSafetyBlock
	InputSafetyUnavailable
)

// FallbackCoordinator adapts handler-layer model resolution, admission lease
// rotation, bounded error buffering, metrics attribution, and circuit-breaker
// reporting for the anthropic package without introducing an import cycle.
type FallbackCoordinator interface {
	PrepareSameModelAttempt(ctx context.Context, meta *types.RequestMetadata, basePlan *types.RequestPlan, upstream commontypes.UpstreamConfig) (*types.RequestPlan, error)
	ResolveAlternateModel(c *gin.Context, meta *types.RequestMetadata, primaryTarget *types.ModelTarget, p *types.RequestPlan, modelID string, headers http.Header) (*types.RequestPlan, error)
	CheckInputSafety(c *gin.Context, meta *types.RequestMetadata, target *types.ModelTarget) (status InputSafetyStatus, message string, sessionID string, cacheable bool)
	AwaitPendingInputSafety(c *gin.Context, sessionID string) (status InputSafetyStatus, message string)
	ExecuteAttempt(c *gin.Context, req AttemptExecuteRequest) AttemptOutcome
	RecordAutoRouteFallback(ctx context.Context, alternate *types.AutoRouteCandidate)
	AlignMetricsTarget(c *gin.Context, target *types.ModelTarget, isStream bool)
	RecordMetricsError(c *gin.Context, statusCode int, body string)
}

// UsageRecorder records token usage for billing/metering.
type UsageRecorder interface {
	RecordUsage(ctx context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) error
}

// AdmissionFinalizer closes the capacity admission lease after the upstream
// response: it releases the lease and corrects the TPM reservation with the
// real usage. usage == nil means no usable usage (full reservation reclaim).
type AdmissionFinalizer interface {
	FinalizeCapacityAdmission(ctx context.Context, lease *types.AdmissionLease, usage *types.AdmissionUsage)
}

// MetricsRecorder records request-level token usage metrics.
type MetricsRecorder interface {
	RecordTokenUsage(c *gin.Context, inputTokens, outputTokens, cachedPromptTokens int64)
}

// PreflightTracer is now defined in the plan package. The Orchestrator
// starts the preflight span and stores the tracer in the gin context via
// plan.SetPreflightTracer. Execute and HandlePlanError retrieve it via
// plan.GetPreflightTracer.

// LLMTracer starts an LLM generation trace.  The returned GenerationRecorder
// captures usage, response, and error information for the trace.
type LLMTracer interface {
	StartGeneration(ctx context.Context, input types.GenerationStart) (context.Context, GenerationRecorder)
}

// GenerationRecorder records an LLM generation trace.
type GenerationRecorder interface {
	SetUsage(usage types.TokenUsage)
	SetResponse(response types.GenerationResponse)
	SetFirstChunk(firstChunk types.GenerationFirstChunk)
	SetError(err error, code string)
	End()
}

// LLMLogRecorder captures input/output messages for training log publishing.
type LLMLogRecorder interface {
	Completion(resp types.ChatCompletion)
	AppendCompletionChunk(chunk types.ChatCompletionChunk)
	Record() (*commontypes.LLMLogRecord, error)
	Messages() (input, output []commontypes.LLMLogMessage)
	TraceInfo() commontypes.LLMLogTraceInfo
}

// LLMLogRecorderFactory creates an LLM log recorder for a request.
type LLMLogRecorderFactory interface {
	NewLLMLogRecorder(requestID, modelID, userUUID string, req commontypes.LLMLogRequest, metadata map[string]any) (LLMLogRecorder, error)
}

// LLMLogPublisher publishes training log records.
type LLMLogPublisher interface {
	PublishTrainingLog(message []byte) error
}

// SensitiveResult is a protocol-agnostic representation of a sensitive
// check result.
type SensitiveResult struct {
	IsSensitive bool
	Message     string
}

// postProcessInput holds the data needed for async post-processing after
// the upstream response completes.  It mirrors handler.runChatPostProcessAsync.
type postProcessInput struct {
	NSUUID          string
	TokenID         int64
	Model           *types.Model
	TargetModelName string
	Usage           *tokenUsage
	LogCapture      LLMLogRecorder
	Trace           tracePostProcessInput
	StatusCode      int
	// AdmissionLease finalizes the capacity admission lease with the
	// real usage. Idempotent with the Orchestrator's safety-net release.
	AdmissionLease *types.AdmissionLease
}

type tracePostProcessInput struct {
	Recorder     GenerationRecorder
	Completion   bool
	Stream       bool
	FirstWriteAt time.Time
	StatusCode   int
}

// tokenUsage is the local usage struct used by the anthropic package.
type tokenUsage struct {
	PromptTokens              int64
	CompletionTokens          int64
	TotalTokens               int64
	CachedPromptTokens        int64
	CacheCreationPromptTokens int64
	// ReasoningTokens is display-only: already included in CompletionTokens.
	ReasoningTokens           int64
	PromptIncludesMediaTokens bool
}

func (u *tokenUsage) toUsage() *token.Usage {
	if u == nil {
		return nil
	}
	return &token.Usage{
		PromptTokens:              u.PromptTokens,
		CompletionTokens:          u.CompletionTokens,
		TotalTokens:               u.TotalTokens,
		CachedPromptTokens:        u.CachedPromptTokens,
		CacheCreationPromptTokens: u.CacheCreationPromptTokens,
		ReasoningTokens:           u.ReasoningTokens,
		PromptIncludesMediaTokens: u.PromptIncludesMediaTokens,
	}
}

// anthropicRequestToLLMLogRequest converts an AnthropicMessagesRequest into
// the OpenAI-typed LLMLogRequest expected by the LLM log recorder.
// The recorder's normalizeLogMessages does a JSON round-trip, so the messages
// just need to serialize to valid OpenAI Chat message structures.
func anthropicRequestToLLMLogRequest(req *types.AnthropicMessagesRequest) (commontypes.LLMLogRequest, error) {
	chatMsgs, err := messagesToChatMessages(req, true)
	if err != nil {
		return commontypes.LLMLogRequest{}, err
	}

	messages := make([]openai.ChatCompletionMessageParamUnion, 0, len(chatMsgs))
	for _, m := range chatMsgs {
		role, _ := m["role"].(string)
		switch role {
		case "system":
			systemText := jsonStringFromAny(m["content"])
			messages = append(messages, openai.SystemMessage(systemText))
		case "tool":
			toolCallID, _ := m["tool_call_id"].(string)
			toolText := jsonStringFromAny(m["content"])
			messages = append(messages, openai.ToolMessage(toolText, toolCallID))
		case "assistant":
			msg := buildAssistantMessageParam(m)
			messages = append(messages, msg)
		default: // "user" and anything else
			userText := jsonStringFromAny(m["content"])
			messages = append(messages, openai.UserMessage(userText))
		}
	}

	var tools []openai.ChatCompletionToolUnionParam
	if len(req.Tools) > 0 {
		tools = make([]openai.ChatCompletionToolUnionParam, 0, len(req.Tools))
		for _, tool := range req.Tools {
			schema := tool.InputSchema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			var params shared.FunctionParameters
			if err := json.Unmarshal(schema, &params); err != nil {
				params = shared.FunctionParameters{"type": "object"}
			}
			fn := shared.FunctionDefinitionParam{
				Name:       tool.Name,
				Parameters: params,
			}
			if tool.Description != "" {
				fn.Description = param.NewOpt(tool.Description)
			}
			tools = append(tools, openai.ChatCompletionFunctionTool(fn))
		}
	}

	return commontypes.LLMLogRequest{
		Messages: messages,
		Tools:    tools,
		Stream:   req.Stream,
	}, nil
}

// jsonStringFromAny converts a content value (string or []any of text parts)
// to a plain string, mirroring normalizeMessageContent in llmlog_capture_ee.go.
func jsonStringFromAny(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			part, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if partType, _ := part["type"].(string); partType == "text" {
				if text, _ := part["text"].(string); text != "" {
					parts = append(parts, text)
				}
			}
		}
		return joinStrings(parts, "")
	case map[string]any:
		data, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(data)
	default:
		return ""
	}
}

// buildAssistantMessageParam builds an assistant ChatCompletionMessageParamUnion
// from a converted chat message map, including tool_calls.
//
// Note: reasoning_content is not set because the openai-go v3 SDK's
// ChatCompletionAssistantMessageParam does not expose a reasoning_content
// field.  This only affects LLM training log capture (not the client-facing
// response), and is consistent with the SDK's own limitations.
func buildAssistantMessageParam(m map[string]any) openai.ChatCompletionMessageParamUnion {
	content, _ := m["content"].(string)
	msg := openai.ChatCompletionMessageParamUnion{}
	assistant := &openai.ChatCompletionAssistantMessageParam{}
	if content != "" {
		assistant.Content = openai.ChatCompletionAssistantMessageParamContentUnion{
			OfString: param.NewOpt(content),
		}
	}
	// tool_calls is []map[string]any as written by anthropicAssistantBlocksToChat;
	// keep the assertion in sync with that writer or LLM logs silently lose
	// the assistant tool calls.
	if toolCalls, ok := m["tool_calls"].([]map[string]any); ok {
		for _, tc := range toolCalls {
			fn, _ := tc["function"].(map[string]any)
			id, _ := tc["id"].(string)
			name, _ := fn["name"].(string)
			args, _ := fn["arguments"].(string)
			assistant.ToolCalls = append(assistant.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{
				OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
					ID:   id,
					Type: "function",
					Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
						Name:      name,
						Arguments: args,
					},
				},
			})
		}
	}
	msg.OfAssistant = assistant
	return msg
}
