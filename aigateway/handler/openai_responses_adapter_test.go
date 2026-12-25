package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	otelcodes "go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

func TestExecuteAdapterResponsesSetsStreamHeader(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"m","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","created":1,"model":"u","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer upstream.Close()

	model := &types.Model{
		BaseModel:         types.BaseModel{ID: "adapter-model"},
		InternalModelInfo: types.InternalModelInfo{ImageID: "vllm-gpu"},
		Upstreams: []commontypes.UpstreamConfig{{
			ID:        1,
			URL:       upstream.URL + "/v1/chat/completions",
			Enabled:   true,
			ModelName: "upstream-model",
		}},
	}
	tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, &types.GetModelByIDReq{ModelID: "adapter-model"}).Return(model, nil).Maybe()
	tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil).Maybe()
	tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, model, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	req := &types.ResponsesRequest{Model: "adapter-model", Input: json.RawMessage(`"hi"`), Stream: true}
	modelTarget := &resolvedModelTarget{Model: model, ModelName: "upstream-model", Target: upstream.URL + "/v1/chat/completions", Host: upstream.URL}

	tester.handler.executeAdapterResponses(c, req, modelTarget, "testuuid", "adapter-model", nil, nil, nil, nil)

	require.Equal(t, "text/event-stream", c.Writer.Header().Get("Content-Type"))
}

func TestExecuteAdapterResponsesMarksLocalRejectionAsGatewayError(t *testing.T) {
	store := true
	tests := []struct {
		name        string
		req         *types.ResponsesRequest
		wantMessage string
	}{
		{
			name:        "validation failure",
			req:         &types.ResponsesRequest{Model: "adapter-model", Input: json.RawMessage(`"hi"`), Store: &store},
			wantMessage: "unsupported_feature:store",
		},
		{
			name:        "conversion failure",
			req:         &types.ResponsesRequest{Model: "adapter-model", Input: json.RawMessage(`[{"type":"web_search_call"}]`)},
			wantMessage: "unsupported_feature:input.web_search_call",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tester, c, w := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{}`))
			c.Request.Header.Set("Content-Type", "application/json")
			recorder := &testGenerationRecorderWithMutex{}
			modelTarget := &resolvedModelTarget{
				Model:     &types.Model{BaseModel: types.BaseModel{ID: "adapter-model"}},
				ModelName: "upstream-model",
			}

			tester.handler.executeAdapterResponses(c, tt.req, modelTarget, "testuuid", "adapter-model", nil, nil, recorder, nil)

			require.Equal(t, http.StatusBadRequest, w.Code)
			require.Contains(t, w.Body.String(), `"code":"unsupported_feature"`)
			require.Contains(t, w.Body.String(), `"message":"`+tt.wantMessage+`"`)
			_, _, errorCode, ended, _ := recorder.traceSnapshot()
			require.Equal(t, types.TraceErrGateway, errorCode)
			require.True(t, ended)
		})
	}
}

func TestExecuteAdapterResponsesGatewayLogOmitsRequestData(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	tester, c, w := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{}`))
	req := &types.ResponsesRequest{
		Model: "adapter-model",
		Input: json.RawMessage(`[{"type":"secret_client_type"}]`),
	}
	modelTarget := &resolvedModelTarget{
		Model:     &types.Model{BaseModel: types.BaseModel{ID: "adapter-model"}},
		ModelName: "upstream-model",
	}

	tester.handler.executeAdapterResponses(c, req, modelTarget, "testuuid", "adapter-model", nil, nil, nil, nil)

	require.Equal(t, http.StatusBadRequest, w.Code)
	var logLine string
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, "responses chat adapter rejected request") {
			logLine = line
		}
	}
	require.NotEmpty(t, logLine)
	require.Contains(t, logLine, `"stage":"conversion"`)
	require.Contains(t, logLine, `"error_code":"unsupported_feature"`)
	require.Contains(t, logLine, `"error_type":"gateway_error"`)
	require.NotContains(t, logLine, "secret_client_type")
}

func TestExecuteAdapterResponsesStreamPassthroughUpstreamJSONError(t *testing.T) {
	tester, c, w := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"m","input":"hi","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited","type":"rate_limit_error","code":"rate_limit_exceeded"}}`))
	}))
	defer upstream.Close()

	model := &types.Model{
		BaseModel:         types.BaseModel{ID: "adapter-model"},
		InternalModelInfo: types.InternalModelInfo{ImageID: "vllm-gpu"},
		Upstreams: []commontypes.UpstreamConfig{{
			ID:        1,
			URL:       upstream.URL + "/v1/chat/completions",
			Enabled:   true,
			ModelName: "upstream-model",
		}},
	}
	tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, model, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	req := &types.ResponsesRequest{Model: "adapter-model", Input: json.RawMessage(`"hi"`), Stream: true}
	modelTarget := &resolvedModelTarget{Model: model, ModelName: "upstream-model", Target: upstream.URL + "/v1/chat/completions", Host: upstream.URL}

	tester.handler.executeAdapterResponses(c, req, modelTarget, "testuuid", "adapter-model", nil, nil, nil, nil)

	require.Equal(t, http.StatusTooManyRequests, w.Code)
	require.Equal(t, "application/json", w.Header().Get("Content-Type"))
	require.Contains(t, w.Body.String(), `"code":"rate_limit_exceeded"`)
	require.NotContains(t, w.Body.String(), "response.completed")
	require.NotContains(t, w.Body.String(), "[DONE]")
}

func TestExecuteAdapterResponses_PrepareSpanCoversProxyPreparationAndStableErrorCode(t *testing.T) {
	setupExporter := func(t *testing.T) *tracetest.InMemoryExporter {
		t.Helper()
		exporter := tracetest.NewInMemoryExporter()
		provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
		oldProvider := otel.GetTracerProvider()
		otel.SetTracerProvider(provider)
		t.Cleanup(func() {
			otel.SetTracerProvider(oldProvider)
			_ = provider.Shutdown(context.Background())
		})
		return exporter
	}

	t.Run("ends right before upstream IO after shared proxy preparation", func(t *testing.T) {
		exporter := setupExporter(t)
		tester, c, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil

		var spanDuringRewrite string
		var parentAtUpstream oteltrace.SpanID
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","created":1,"model":"u","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
		}))
		defer upstream.Close()

		parentCtx, parentSpan := otel.Tracer(requestPreflightTracerName).Start(context.Background(), "gen_ai.responses")
		reqCtx := types.WithAutoRouteDecision(parentCtx, &types.AutoRouteDecision{
			RewriteReasoning: func(upstreamID int64, protocol string, body []byte) ([]byte, error) {
				if cur := oteltrace.SpanFromContext(c.Request.Context()); cur != nil {
					if ro, ok := cur.(sdktrace.ReadOnlySpan); ok {
						spanDuringRewrite = ro.Name()
					}
				}
				return body, nil
			},
		})
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"adapter-model","input":"hi"}`)).WithContext(reqCtx)
		c.Request.Header.Set("Content-Type", "application/json")

		model := &types.Model{
			BaseModel: types.BaseModel{ID: "adapter-model"},
			Upstreams: []commontypes.UpstreamConfig{{
				ID:        1,
				URL:       upstream.URL + "/v1/chat/completions",
				Enabled:   true,
				ModelName: "upstream-model",
			}},
		}
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, model, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		req := &types.ResponsesRequest{Model: "adapter-model", Input: json.RawMessage(`"hi"`)}
		modelTarget := &resolvedModelTarget{Model: model, ModelName: "upstream-model", Target: upstream.URL + "/v1/chat/completions", Host: upstream.URL}

		startExecutePrepare(c, "/v1/responses", "chat_adapter")
		defer endExecutePrepare(c, "")
		tester.handler.executeAdapterResponses(c, req, modelTarget, "testuuid", "adapter-model", nil, nil, nil, nil)
		parentAtUpstream = oteltrace.SpanFromContext(c.Request.Context()).SpanContext().SpanID()
		parentSpan.End()

		require.Equal(t, "aigateway.execute.prepare", spanDuringRewrite, "prepare span must remain active during executeChatProxyAttempt preparation")
		require.Equal(t, parentSpan.SpanContext().SpanID(), parentAtUpstream, "parent span must be restored before upstream IO")

		var prepareSpan *tracetest.SpanStub
		for _, sp := range exporter.GetSpans() {
			if sp.Name == "aigateway.execute.prepare" {
				spCopy := sp
				prepareSpan = &spCopy
			}
		}
		require.NotNil(t, prepareSpan)
		require.Equal(t, otelcodes.Unset, prepareSpan.Status.Code)
	})

	t.Run("marks prepare span error when shared proxy preparation fails", func(t *testing.T) {
		exporter := setupExporter(t)
		tester, c, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil

		parentCtx, parentSpan := otel.Tracer(requestPreflightTracerName).Start(context.Background(), "gen_ai.responses")
		reqCtx := types.WithAutoRouteDecision(parentCtx, &types.AutoRouteDecision{
			RewriteReasoning: func(upstreamID int64, protocol string, body []byte) ([]byte, error) {
				return nil, errors.New("raw-secret-rewrite-failure")
			},
		})
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"adapter-model","input":"hi"}`)).WithContext(reqCtx)
		c.Request.Header.Set("Content-Type", "application/json")

		model := &types.Model{BaseModel: types.BaseModel{ID: "adapter-model"}}
		req := &types.ResponsesRequest{Model: "adapter-model", Input: json.RawMessage(`"hi"`)}
		modelTarget := &resolvedModelTarget{Model: model, ModelName: "upstream-model", Target: "http://127.0.0.1:1/v1/chat/completions"}

		startExecutePrepare(c, "/v1/responses", "chat_adapter")
		defer endExecutePrepare(c, "")
		tester.handler.executeAdapterResponses(c, req, modelTarget, "testuuid", "adapter-model", nil, nil, nil, nil)
		parentSpan.End()

		var prepareSpan *tracetest.SpanStub
		for _, sp := range exporter.GetSpans() {
			if sp.Name == "aigateway.execute.prepare" {
				spCopy := sp
				prepareSpan = &spCopy
			}
		}
		require.NotNil(t, prepareSpan)
		require.Equal(t, otelcodes.Error, prepareSpan.Status.Code)
		require.Equal(t, "reasoning_rewrite_error", prepareSpan.Status.Description)
		require.Empty(t, prepareSpan.Events)
		requireSpanAttrValue(t, prepareSpan.Attributes, "error.type", "reasoning_rewrite_error")
	})

	t.Run("adapter rejection records stable error code without raw client input", func(t *testing.T) {
		exporter := setupExporter(t)
		tester, c, w := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil

		parentCtx, parentSpan := otel.Tracer(requestPreflightTracerName).Start(context.Background(), "gen_ai.responses")
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{}`)).WithContext(parentCtx)
		req := &types.ResponsesRequest{
			Model: "adapter-model",
			Input: json.RawMessage(`[{"type":"secret_client_input_type"}]`),
		}
		modelTarget := &resolvedModelTarget{
			Model:     &types.Model{BaseModel: types.BaseModel{ID: "adapter-model"}},
			ModelName: "upstream-model",
		}

		startExecutePrepare(c, "/v1/responses", "chat_adapter")
		defer endExecutePrepare(c, "")
		tester.handler.executeAdapterResponses(c, req, modelTarget, "testuuid", "adapter-model", nil, nil, nil, nil)
		parentSpan.End()

		require.Equal(t, http.StatusBadRequest, w.Code)
		var prepareSpan *tracetest.SpanStub
		for _, sp := range exporter.GetSpans() {
			if sp.Name == "aigateway.execute.prepare" {
				spCopy := sp
				prepareSpan = &spCopy
			}
		}
		require.NotNil(t, prepareSpan)
		require.Equal(t, otelcodes.Error, prepareSpan.Status.Code)
		require.Equal(t, types.ErrCodeUnsupportedFeature, prepareSpan.Status.Description)
		require.NotContains(t, prepareSpan.Status.Description, "secret_client_input_type")
		require.Empty(t, prepareSpan.Events)
		requireSpanAttrValue(t, prepareSpan.Attributes, "error.type", types.ErrCodeUnsupportedFeature)
	})
}
