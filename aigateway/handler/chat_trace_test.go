package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
	"opencsg.com/csghub-server/aigateway/component/router"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

func TestExtractChatSessionIDPrecedence(t *testing.T) {
	headers := http.Header{}
	headers.Set(sessionHeaderConvID, "conversation")
	headers.Set(sessionHeaderSessionID, "session")
	headers.Set(sessionHeaderClaudeCode, "claude")

	if got := extractChatSessionID(headers); got != "claude" {
		t.Fatalf("expected claude session id, got %q", got)
	}

	headers.Del(sessionHeaderClaudeCode)
	if got := extractChatSessionID(headers); got != "session" {
		t.Fatalf("expected x-session id, got %q", got)
	}

	headers.Del(sessionHeaderSessionID)
	if got := extractChatSessionID(headers); got != "conversation" {
		t.Fatalf("expected conversation id, got %q", got)
	}
}

func TestExtractChatSessionIDTruncatesLongValue(t *testing.T) {
	longValue := strings.Repeat("a", maxSessionKeyLength+10)
	headers := http.Header{}
	headers.Set(sessionHeaderSessionID, longValue)

	got := extractChatSessionID(headers)
	if len(got) != maxSessionKeyLength {
		t.Fatalf("expected truncated session length %d, got %d", maxSessionKeyLength, len(got))
	}
}

func TestExtractChatSessionIDMissing(t *testing.T) {
	if got := extractChatSessionID(http.Header{}); got != "" {
		t.Fatalf("expected empty session id, got %q", got)
	}
}

func TestChatTraceToolsAndToolChoice(t *testing.T) {
	var req types.ChatCompletionRequest
	require.NoError(t, json.Unmarshal([]byte(`{
		"model": "deepseek-v4-flash",
		"messages": [{"role": "user", "content": "weather"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "get_weather",
				"description": "Get weather",
				"parameters": {
					"type": "object",
					"properties": {
						"city": {"type": "string"}
					},
					"required": ["city"]
				}
			}
		}],
		"tool_choice": "auto"
	}`), &req))

	tools := chatTraceTools(&req)
	require.Len(t, tools, 1)
	require.Equal(t, "get_weather", tools[0].Name)
	require.Equal(t, "function", tools[0].Type)
	require.Equal(t, "Get weather", tools[0].Description)
	require.JSONEq(t, `{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}`, string(tools[0].InputSchema))

	toolChoice := chatTraceToolChoice(&req)
	require.NotNil(t, toolChoice)
	require.Equal(t, "auto", *toolChoice)
}

func TestPreflightTraceRecordsEarlyError(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	oldProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(oldProvider)
		_ = provider.Shutdown(context.Background())
	})

	ctx, preflight := startPreflightTrace(context.Background(), preflightTraceStart{
		API:       "/v1/chat/completions",
		RequestID: "req-1",
		UserID:    "user-1",
	})
	require.NotNil(t, ctx)
	preflight.RecordError(errors.New("model resolve failed"), "model_resolve")

	spans := exporter.GetSpans()
	require.Len(t, spans, 1)
	require.Equal(t, "aigateway.request.preflight", spans[0].Name)
	require.Equal(t, "Error", spans[0].Status.Code.String())
	requireSpanAttrValue(t, spans[0].Attributes, "aigateway.api", "/v1/chat/completions")
	requireSpanAttrValue(t, spans[0].Attributes, "aigateway.request.id", "req-1")
	requireSpanAttrValue(t, spans[0].Attributes, "user.id", "user-1")
	requireSpanAttrValue(t, spans[0].Attributes, "error.type", "model_resolve")
	requireSpanAttrValue(t, spans[0].Attributes, "error.category", "gateway_error")
}

func TestPreflightTraceRecordsModalPriceGuardError(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	oldProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(oldProvider)
		_ = provider.Shutdown(context.Background())
	})

	_, preflight := startPreflightTrace(context.Background(), preflightTraceStart{
		API:       "/v1/images/generations",
		RequestID: "req-1",
		UserID:    "user-1",
	})
	preflight.SetTargetModel("model1", &resolvedModelTarget{
		Model:     &types.Model{BaseModel: types.BaseModel{ID: "internal-model"}},
		ModelName: "resolved-model",
	})
	preflight.RecordError(newInvalidRequestModelTargetError(
		"invalid_request_error",
		"resolution exceeds the maximum supported resolution",
		modelTargetErrorOptions{},
	), "modal_price_guard")

	spans := exporter.GetSpans()
	require.Len(t, spans, 1)
	require.Equal(t, "Error", spans[0].Status.Code.String())
	requireSpanAttrValue(t, spans[0].Attributes, "error.type", "modal_price_guard")
	requireSpanAttrValue(t, spans[0].Attributes, "aigateway.request.model", "model1")
}

func TestPreflightTraceRecordsResolvedTargetModel(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	oldProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(oldProvider)
		_ = provider.Shutdown(context.Background())
	})

	_, preflight := startPreflightTrace(context.Background(), preflightTraceStart{
		API:       "/v1/chat/completions",
		RequestID: "req-1",
		UserID:    "user-1",
	})
	preflight.SetTargetModel("requested-model", &resolvedModelTarget{
		Model:          &types.Model{BaseModel: types.BaseModel{ID: "internal-model"}, ExternalModelInfo: types.ExternalModelInfo{Provider: "deepseek"}},
		ModelName:      "resolved-model",
		AttemptTargets: []commontypes.UpstreamConfig{{ID: 2}, {ID: 3}},
	})
	preflight.End()

	spans := exporter.GetSpans()
	require.Len(t, spans, 1)
	requireSpanAttrValue(t, spans[0].Attributes, "aigateway.request.model", "requested-model")
	requireSpanAttrValue(t, spans[0].Attributes, "aigateway.model.id", "internal-model")
	requireSpanAttrValue(t, spans[0].Attributes, "aigateway.target.provider", "deepseek")
	requireSpanAttrValue(t, spans[0].Attributes, "aigateway.target.model", "resolved-model")
	requireSpanAttrValue(t, spans[0].Attributes, "aigateway.target.has_fallbacks", true)
	requireSpanAttrValue(t, spans[0].Attributes, "aigateway.target.fallback_count", int64(2))
}

func requireSpanAttrValue(t *testing.T, attrs []attribute.KeyValue, key string, expected any) {
	t.Helper()
	for _, attr := range attrs {
		if string(attr.Key) == key {
			switch value := expected.(type) {
			case string:
				require.Equal(t, value, attr.Value.AsString())
			case bool:
				require.Equal(t, value, attr.Value.AsBool())
			case int64:
				require.Equal(t, value, attr.Value.AsInt64())
			default:
				t.Fatalf("unsupported expected value type %T", expected)
			}
			return
		}
	}
	t.Fatalf("missing span attribute %s", key)
}

func TestResolveEndpointModelTarget_RecordsPickUpstreamSpan(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	oldProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(oldProvider)
		_ = provider.Shutdown(context.Background())
	})

	h := &OpenAIHandlerImpl{
		sessionRouter: router.NewSessionRouter(),
	}
	model := &types.Model{
		BaseModel: types.BaseModel{ID: "demo-model"},
		Upstreams: []commontypes.UpstreamConfig{
			{
				ID:        11,
				URL:       "http://127.0.0.1:9099/v1",
				ModelName: "demo-upstream",
				Provider:  "openai",
				Weight:    1,
				Enabled:   true,
			},
		},
	}

	rootCtx, rootSpan := otel.Tracer(requestPreflightTracerName).Start(context.Background(), "aigateway.preflight.resolve_model")
	res, err := h.resolveEndpointModelTarget(rootCtx, endpointTargetResolveInput{
		Model:          model,
		ModelID:        "demo-model",
		NsUUID:         "tenant-1",
		Headers:        http.Header{},
		TargetReq:      &commontypes.EndpointReq{},
		ClientProtocol: commontypes.ApiFormatResponses,
	})
	rootSpan.End()

	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, int64(11), res.Upstream.ID)

	var foundPick bool
	for _, sp := range exporter.GetSpans() {
		if sp.Name == "aigateway.preflight.pick_upstream" {
			foundPick = true
			require.Equal(t, rootSpan.SpanContext().TraceID(), sp.SpanContext.TraceID())
			require.Equal(t, rootSpan.SpanContext().SpanID(), sp.Parent.SpanID())
		}
	}
	require.True(t, foundPick, "expected aigateway.preflight.pick_upstream sub-span")
}

func TestExecutePrepareSpan_RecordsSpanAndRestoresParent(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	oldProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(oldProvider)
		_ = provider.Shutdown(context.Background())
	})

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	parentCtx, parentSpan := otel.Tracer(requestPreflightTracerName).Start(context.Background(), "gen_ai.responses")
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(parentCtx)

	startExecutePrepare(c, "/v1/responses", "native")
	// Inside prepare, a child span (e.g., Redis UpstreamLoadAtStart) attaches to aigateway.execute.prepare.
	_, childSpan := otel.Tracer("test").Start(c.Request.Context(), "redis.get")
	childSpan.End()

	endExecutePrepare(c, "")
	// Calling endExecutePrepare a second time (e.g., via defer) is a safe no-op.
	endExecutePrepare(c, "ignored_after_end")

	// After prepare ends, c.Request context is restored to parentSpan so upstream proxy is a sibling.
	require.Equal(t, parentSpan.SpanContext().SpanID(), oteltrace.SpanFromContext(c.Request.Context()).SpanContext().SpanID())
	_, proxySpan := otel.Tracer("test").Start(c.Request.Context(), "upstream.proxy")
	proxySpan.End()
	parentSpan.End()

	byName := make(map[string]tracetest.SpanStub)
	for _, sp := range exporter.GetSpans() {
		byName[sp.Name] = sp
	}
	prepare, ok := byName["aigateway.execute.prepare"]
	require.True(t, ok)
	require.Equal(t, parentSpan.SpanContext().TraceID(), prepare.SpanContext.TraceID())
	require.Equal(t, parentSpan.SpanContext().SpanID(), prepare.Parent.SpanID())
	requireSpanAttrValue(t, prepare.Attributes, "aigateway.api", "/v1/responses")
	requireSpanAttrValue(t, prepare.Attributes, "aigateway.execute.mode", "native")
	require.Equal(t, "Unset", prepare.Status.Code.String())

	redisChild, ok := byName["redis.get"]
	require.True(t, ok)
	require.Equal(t, prepare.SpanContext.SpanID(), redisChild.Parent.SpanID())

	proxySibling, ok := byName["upstream.proxy"]
	require.True(t, ok)
	require.Equal(t, parentSpan.SpanContext().SpanID(), proxySibling.Parent.SpanID())
}
