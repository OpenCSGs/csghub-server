package handler

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	otelcodes "go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
	responsespkg "opencsg.com/csghub-server/aigateway/handler/responses"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

// TestExecuteNativeResponses_ProxiesBackendURLPathToUpstream pins the
// responses-native call site (openai_responses_native.go): unlike the chat,
// embeddings, and rerank call sites it resolves the proxy path from the
// planner's BackendURL (decision.BackendURL), not from Model.Endpoint.
func TestExecuteNativeResponses_ProxiesBackendURLPathToUpstream(t *testing.T) {
	tests := []struct {
		name             string
		backendURLSuffix string
		wantReceivedPath string
	}{
		{
			name:             "full backend url with non-v1 prefix forwards backend path",
			backendURLSuffix: "/compatible-mode/v1/responses",
			wantReceivedPath: "/compatible-mode/v1/responses",
		},
		{
			name:             "bare host backend url forwards client path",
			backendURLSuffix: "",
			wantReceivedPath: "/v1/responses",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tester, c, w := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil
			// The responses ID mapper is built from config; a non-empty secret
			// keeps getResponsesIDMapper working and lets Finalize rewrite the
			// upstream response id.
			tester.handler.config.AIGateway.ResponsesIDSecret = "unit-test-responses-id-secret"

			var receivedPath string
			upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				receivedPath = r.URL.Path
				rw.Header().Set("Content-Type", "application/json")
				rw.WriteHeader(http.StatusOK)
				_, err := rw.Write([]byte(`{"id":"resp_upstream_1","object":"response","created_at":1700000000,"status":"completed","output":[]}`))
				require.NoError(t, err)
			}))
			defer upstream.Close()

			backendURL := upstream.URL + tt.backendURLSuffix
			modelTarget := &resolvedModelTarget{
				Model: &types.Model{
					BaseModel: types.BaseModel{ID: "test-model"},
					Endpoint:  backendURL,
				},
				Upstream:  commontypes.UpstreamConfig{ID: 1, URL: backendURL, Enabled: true},
				ModelName: "provider-model",
				Target:    backendURL,
			}
			decision := responsespkg.RoutingDecision{
				Mode:       responsespkg.ResponsesModeNative,
				BackendURL: backendURL,
			}
			tester.mocks.openAIComp.EXPECT().
				RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
				Maybe().
				Return(nil)

			req := &types.ResponsesRequest{
				Model: "provider-model",
				Input: []byte(`"hi"`),
			}
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte(`{"model":"test-model","input":"hi"}`)))
			c.Request.Header.Set("Content-Type", "application/json")

			h := tester.handler
			h.executeNativeResponses(c, req, modelTarget, decision, "testuuid", "testuuid", "test-model", "", nil, nil, nil, nil)

			require.Equal(t, tt.wantReceivedPath, receivedPath)
			require.Equal(t, http.StatusOK, w.Code)
			require.Contains(t, w.Body.String(), `"id":`)
		})
	}
}

// TestExecuteNativeResponses_BackendURL404Passthrough pins that a responses
// upstream which does not serve the forwarded backend path answers 404 and the
// native writer passes the upstream error through to the client untouched.
func TestExecuteNativeResponses_BackendURL404Passthrough(t *testing.T) {
	tester, c, w := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	tester.handler.config.AIGateway.ResponsesIDSecret = "unit-test-responses-id-secret"

	upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusNotFound)
		_, err := rw.Write([]byte(`{"error":{"message":"not found"}}`))
		require.NoError(t, err)
	}))
	defer upstream.Close()

	backendURL := upstream.URL + "/compatible-mode/v1/responses"
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
			Endpoint:  backendURL,
		},
		Upstream:  commontypes.UpstreamConfig{ID: 1, URL: backendURL, Enabled: true},
		ModelName: "provider-model",
		Target:    backendURL,
	}
	decision := responsespkg.RoutingDecision{
		Mode:       responsespkg.ResponsesModeNative,
		BackendURL: backendURL,
	}

	req := &types.ResponsesRequest{
		Model: "provider-model",
		Input: []byte(`"hi"`),
	}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte(`{"model":"test-model","input":"hi"}`)))
	c.Request.Header.Set("Content-Type", "application/json")

	tester.handler.executeNativeResponses(c, req, modelTarget, decision, "testuuid", "testuuid", "test-model", "", nil, nil, nil, nil)

	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "not found")
}

func TestExecuteNativeResponses_PrepareSpanTimingAndStableErrorCode(t *testing.T) {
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

	t.Run("ends right before upstream IO and restores parent span", func(t *testing.T) {
		exporter := setupExporter(t)
		tester, c, w := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.handler.config.AIGateway.ResponsesIDSecret = "unit-test-responses-id-secret"

		var spanDuringRewrite string
		upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(http.StatusOK)
			_, err := rw.Write([]byte(`{"id":"resp_upstream_1","object":"response","created_at":1700000000,"status":"completed","output":[]}`))
			require.NoError(t, err)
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
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte(`{"model":"test-model","input":"hi"}`))).WithContext(reqCtx)
		c.Request.Header.Set("Content-Type", "application/json")

		modelTarget := &resolvedModelTarget{
			Model:     &types.Model{BaseModel: types.BaseModel{ID: "test-model"}, Endpoint: upstream.URL},
			Upstream:  commontypes.UpstreamConfig{ID: 1, URL: upstream.URL, Enabled: true},
			ModelName: "provider-model",
			Target:    upstream.URL,
		}
		decision := responsespkg.RoutingDecision{Mode: responsespkg.ResponsesModeNative, BackendURL: upstream.URL}
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe().Return(nil)

		startExecutePrepare(c, "/v1/responses", "native")
		defer endExecutePrepare(c, "")
		tester.handler.executeNativeResponses(c, &types.ResponsesRequest{Model: "provider-model", Input: []byte(`"hi"`)}, modelTarget, decision, "testuuid", "testuuid", "test-model", "", nil, nil, nil, nil)
		restoredSpanID := oteltrace.SpanFromContext(c.Request.Context()).SpanContext().SpanID()
		parentSpan.End()

		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, "aigateway.execute.prepare", spanDuringRewrite)
		require.Equal(t, parentSpan.SpanContext().SpanID(), restoredSpanID)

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

	t.Run("marks prepare span error with stable code when preparation fails", func(t *testing.T) {
		exporter := setupExporter(t)
		tester, c, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.handler.config.AIGateway.ResponsesIDSecret = "unit-test-responses-id-secret"

		parentCtx, parentSpan := otel.Tracer(requestPreflightTracerName).Start(context.Background(), "gen_ai.responses")
		reqCtx := types.WithAutoRouteDecision(parentCtx, &types.AutoRouteDecision{
			RewriteReasoning: func(upstreamID int64, protocol string, body []byte) ([]byte, error) {
				return nil, errors.New("raw-secret-native-rewrite-failure")
			},
		})
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte(`{"model":"test-model","input":"hi"}`))).WithContext(reqCtx)
		c.Request.Header.Set("Content-Type", "application/json")

		modelTarget := &resolvedModelTarget{
			Model:     &types.Model{BaseModel: types.BaseModel{ID: "test-model"}, Endpoint: "http://127.0.0.1:1"},
			Upstream:  commontypes.UpstreamConfig{ID: 1, URL: "http://127.0.0.1:1", Enabled: true},
			ModelName: "provider-model",
			Target:    "http://127.0.0.1:1",
		}
		decision := responsespkg.RoutingDecision{Mode: responsespkg.ResponsesModeNative, BackendURL: "http://127.0.0.1:1"}

		startExecutePrepare(c, "/v1/responses", "native")
		defer endExecutePrepare(c, "")
		tester.handler.executeNativeResponses(c, &types.ResponsesRequest{Model: "provider-model", Input: []byte(`"hi"`)}, modelTarget, decision, "testuuid", "testuuid", "test-model", "", nil, nil, nil, nil)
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
		require.NotContains(t, prepareSpan.Status.Description, "raw-secret-native-rewrite-failure")
		require.Empty(t, prepareSpan.Events)
		requireSpanAttrValue(t, prepareSpan.Attributes, "error.type", "reasoning_rewrite_error")
	})
}
