package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"opencsg.com/csghub-server/aigateway/component"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	commontypes "opencsg.com/csghub-server/common/types"
)

func responsesNativeOKJSON(respID, text string) string {
	return fmt.Sprintf(`{"id":%q,"object":"response","status":"completed","output":[{"type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":%q}]}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`, respID, text)
}

func responsesChatOKJSON(text string) string {
	return fmt.Sprintf(`{"id":"chatcmpl-1","object":"chat.completion","model":"chat-up","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`, text)
}

func makeResponsesUpstream(id int64, url, modelName, provider, authHeader string, proto commontypes.ApiFormat) commontypes.UpstreamConfig {
	u := commontypes.UpstreamConfig{
		ID:         id,
		URL:        url,
		Enabled:    true,
		ModelName:  modelName,
		Provider:   provider,
		AuthHeader: authHeader,
		IsFullURL:  true,
	}
	if proto != "" {
		u.SupportedEndpoints = map[commontypes.ApiFormat]string{proto: url}
	}
	return u
}

func runResponsesExecute(t *testing.T, h *OpenAIHandlerImpl, req *types.ResponsesRequest, meta *types.RequestMetadata, p *types.RequestPlan, headers http.Header, ctx context.Context) *httptest.ResponseRecorder {
	t.Helper()
	if h.config != nil && h.config.AIGateway.ResponsesIDSecret == "" {
		h.config.AIGateway.ResponsesIDSecret = "test-responses-secret"
	}
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := json.Marshal(req)
	require.NoError(t, err)
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(raw)).WithContext(ctx)
	for k, vs := range headers {
		for _, v := range vs {
			httpReq.Header.Add(k, v)
		}
	}
	c.Request = httpReq
	httpbase.SetCurrentUser(c, "testuser")
	httpbase.SetCurrentNamespaceUUID(c, "testuuid")
	if meta.Headers == nil {
		meta.Headers = httpReq.Header
	}
	pipeline := &responsesPipelineHandler{handler: h}
	require.NoError(t, pipeline.Execute(c, meta, p))
	return rec
}

func TestResponsesFallback_StatusMatrixAndConnectionError(t *testing.T) {
	statusCases := []struct {
		name              string
		status            int
		connErr           bool
		expectL1Tried     bool
		expectCircuitFail bool
		expectCircuitNone bool
	}{
		{name: "connection refused tries L1 first", connErr: true, expectL1Tried: true, expectCircuitFail: true},
		{name: "400 skips L1 and goes directly to Auto alternate", status: http.StatusBadRequest, expectL1Tried: false, expectCircuitFail: false},
		{name: "422 tries L1 first", status: http.StatusUnprocessableEntity, expectL1Tried: true, expectCircuitFail: true},
		{name: "429 tries L1 first and stays circuit-neutral", status: http.StatusTooManyRequests, expectL1Tried: true, expectCircuitNone: true},
		{name: "500 tries L1 first", status: http.StatusInternalServerError, expectL1Tried: true, expectCircuitFail: true},
		{name: "502 tries L1 first", status: http.StatusBadGateway, expectL1Tried: true, expectCircuitFail: true},
		{name: "503 tries L1 first", status: http.StatusServiceUnavailable, expectL1Tried: true, expectCircuitFail: true},
		{name: "504 tries L1 first", status: http.StatusGatewayTimeout, expectL1Tried: true, expectCircuitFail: true},
	}

	for _, tc := range statusCases {
		t.Run(tc.name, func(t *testing.T) {
			tester, _, _ := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil
			am := &recordingAvailabilityManager{}
			tester.handler.availabilityManager = am

			var (
				mu         sync.Mutex
				callOrder  []string
				a2AuthSeen string
				b1AuthSeen string
			)
			recordCall := func(name string) {
				mu.Lock()
				callOrder = append(callOrder, name)
				mu.Unlock()
			}

			var a1URL string
			if tc.connErr {
				closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
				a1URL = closed.URL + "/v1/responses"
				closed.Close()
			} else {
				a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					recordCall("a1")
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = fmt.Fprintf(w, `{"error":{"message":"a1 status %d"}}`, tc.status)
				}))
				defer a1.Close()
				a1URL = a1.URL + "/v1/responses"
			}

			a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordCall("a2")
				a2AuthSeen = r.Header.Get("Authorization")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"message":"a2 unavailable"}}`))
			}))
			defer a2.Close()

			b1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordCall("b1")
				b1AuthSeen = r.Header.Get("Authorization")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(responsesNativeOKJSON("resp_b1", "served by b1")))
			}))
			defer b1.Close()

			uA1 := makeResponsesUpstream(101, a1URL, "model-a-u1", "prov-a", `{"Authorization":"Bearer secret-a1"}`, commontypes.ApiFormatResponses)
			uA2 := makeResponsesUpstream(102, a2.URL+"/v1/responses", "model-a-u2", "prov-a", "", commontypes.ApiFormatResponses)
			uB1 := makeResponsesUpstream(201, b1.URL+"/v1/responses", "model-b-u1", "prov-b", `{"Authorization":"Bearer secret-b1"}`, commontypes.ApiFormatResponses)

			modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Provider: "prov-a", Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}
			modelB := &types.Model{BaseModel: types.BaseModel{ID: "model-b"}, Endpoint: uB1.URL, Provider: "prov-b", Upstreams: []commontypes.UpstreamConfig{uB1}}

			tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, &types.GetModelByIDReq{
				Caller: &commontypes.GatewayWhitelistCaller{NsUUID: "testuuid"}, ModelID: "model-b",
			}).Return(modelB, nil).Once()
			tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.MatchedBy(func(m *types.Model) bool {
				return m.ID == "model-b"
			})).Return(nil).Once()
			tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			var billedModel string
			var billedCh = make(chan string, 1)
			tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, "testuuid", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
				Run(func(_ context.Context, _ string, m *types.Model, targetName string, _ *token.Usage, _ int64) {
					billedModel = m.ID + ":" + targetName
					select {
					case billedCh <- billedModel:
					default:
					}
				}).Return(nil).Once()

			decision := &types.AutoRouteDecision{
				ModelID:     "model-a",
				BenchmarkID: "bench-a",
				Rank:        1,
				Alternates:  []types.AutoRouteCandidate{{ModelID: "model-b", BenchmarkID: "bench-b", Rank: 2}},
			}
			req := &types.ResponsesRequest{Model: "auto", Input: json.RawMessage(`"hello"`)}
			meta := &types.RequestMetadata{
				Protocol:   string(types.ProtocolResponses),
				Task:       "responses",
				Model:      "model-a",
				TenantID:   "testuuid",
				UserID:     "testuser",
				ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "auto", Owner: "testuuid"},
			}
			p := &types.RequestPlan{
				ModelTarget: &types.ModelTarget{
					Model:          modelA,
					Upstream:       uA1,
					Target:         uA1.URL,
					ModelName:      uA1.ModelName,
					AttemptTargets: []commontypes.UpstreamConfig{uA2},
				},
				ClientProtocol: string(types.ProtocolResponses),
				BalanceOK:      true,
				AutoRoute:      decision,
			}

			ctx := types.WithAutoRouteDecision(context.Background(), decision)
			rec := runResponsesExecute(t, tester.handler, req, meta, p, http.Header{"Authorization": {"Bearer client-gw-key"}}, ctx)

			require.Equal(t, http.StatusOK, rec.Code)
			require.Contains(t, rec.Body.String(), "served by b1")
			require.Equal(t, "model-b", decision.ModelID)
			require.Equal(t, "bench-b", decision.BenchmarkID)
			require.Equal(t, 2, decision.Rank)
			require.Equal(t, 1, decision.Fallbacks)
			require.Equal(t, "Bearer secret-b1", b1AuthSeen)

			mu.Lock()
			gotOrder := append([]string(nil), callOrder...)
			mu.Unlock()
			if tc.expectL1Tried {
				if tc.connErr {
					require.Equal(t, []string{"a2", "b1"}, gotOrder)
				} else {
					require.Equal(t, []string{"a1", "a2", "b1"}, gotOrder)
				}
				require.Empty(t, a2AuthSeen, "upstream a1 auth header must not leak to unauthenticated a2")
			} else {
				require.Equal(t, []string{"a1", "b1"}, gotOrder, "HTTP 400 must skip same-model L1 and move directly to Auto alternate")
			}

			select {
			case gotBilled := <-billedCh:
				require.Equal(t, "model-b:model-b-u1", gotBilled)
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for async billing")
			}

			require.Eventually(t, func() bool {
				calls := am.callsSnapshot()
				for _, call := range calls {
					if call.upstreamID == 201 && call.success {
						return true
					}
				}
				return false
			}, time.Second, 10*time.Millisecond)

			calls := am.callsSnapshot()
			var a1Calls []recordedRequestResult
			for _, call := range calls {
				if call.upstreamID == 101 {
					a1Calls = append(a1Calls, call)
				}
			}
			if tc.expectCircuitNone {
				require.Empty(t, a1Calls, "429 must remain circuit-neutral")
			} else if tc.expectCircuitFail {
				require.NotEmpty(t, a1Calls)
				require.False(t, a1Calls[0].success)
			} else {
				// 400 must NOT record a circuit failure.
				for _, call := range a1Calls {
					require.True(t, call.success, "HTTP 400 must never count as a circuit breaker failure")
				}
			}
		})
	}
}

func TestResponsesFallback_CrossModeTransitions(t *testing.T) {
	t.Run("Native -> ChatAdapter across Auto models", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		var chatBodySeen map[string]any
		nativeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"native down"}}`))
		}))
		defer nativeSrv.Close()
		chatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &chatBodySeen)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(responsesChatOKJSON("from chat adapter")))
		}))
		defer chatSrv.Close()

		uNative := makeResponsesUpstream(11, nativeSrv.URL+"/v1/responses", "native-m", "prov-n", "", commontypes.ApiFormatResponses)
		uChat := makeResponsesUpstream(12, chatSrv.URL+"/v1/chat/completions", "chat-m", "prov-c", "", commontypes.ApiFormatChat)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-native"}, Endpoint: uNative.URL, Upstreams: []commontypes.UpstreamConfig{uNative}}
		modelB := &types.Model{BaseModel: types.BaseModel{ID: "model-chat"}, Endpoint: uChat.URL, Upstreams: []commontypes.UpstreamConfig{uChat}}

		tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, mock.Anything).Return(modelB, nil).Once()
		tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil).Once()

		decision := &types.AutoRouteDecision{
			ModelID:    "model-native",
			Alternates: []types.AutoRouteCandidate{{ModelID: "model-chat", Rank: 2}},
		}
		req := &types.ResponsesRequest{Model: "auto", Input: json.RawMessage(`"hello adapter"`)}
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "model-native",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "auto", Owner: "testuuid"},
		}
		p := &types.RequestPlan{
			ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uNative, Target: uNative.URL, ModelName: uNative.ModelName},
			ClientProtocol: string(types.ProtocolResponses),
			BalanceOK:      true,
			AutoRoute:      decision,
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, types.WithAutoRouteDecision(context.Background(), decision))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "from chat adapter")
		require.Equal(t, "chat-m", chatBodySeen["model"])
		require.NotNil(t, chatBodySeen["messages"], "ChatAdapter fallback must rebuild Chat payload from original Responses request")
	})

	t.Run("ChatAdapter -> Native across Auto models", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		var nativeBodySeen map[string]any
		chatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"chat adapter down"}}`))
		}))
		defer chatSrv.Close()
		nativeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &nativeBodySeen)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(responsesNativeOKJSON("resp_native_2", "from native responses")))
		}))
		defer nativeSrv.Close()

		uChat := makeResponsesUpstream(21, chatSrv.URL+"/v1/chat/completions", "chat-m", "prov-c", "", commontypes.ApiFormatChat)
		uNative := makeResponsesUpstream(22, nativeSrv.URL+"/v1/responses", "native-m", "prov-n", "", commontypes.ApiFormatResponses)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-chat"}, Endpoint: uChat.URL, Upstreams: []commontypes.UpstreamConfig{uChat}}
		modelB := &types.Model{BaseModel: types.BaseModel{ID: "model-native"}, Endpoint: uNative.URL, Upstreams: []commontypes.UpstreamConfig{uNative}}

		tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, mock.Anything).Return(modelB, nil).Once()
		tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil).Once()

		decision := &types.AutoRouteDecision{
			ModelID:    "model-chat",
			Alternates: []types.AutoRouteCandidate{{ModelID: "model-native", Rank: 2}},
		}
		req := &types.ResponsesRequest{Model: "auto", Input: json.RawMessage(`"hello native"`)}
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "model-chat",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "auto", Owner: "testuuid"},
		}
		p := &types.RequestPlan{
			ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uChat, Target: uChat.URL, ModelName: uChat.ModelName},
			ClientProtocol: string(types.ProtocolResponses),
			BalanceOK:      true,
			AutoRoute:      decision,
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, types.WithAutoRouteDecision(context.Background(), decision))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "from native responses")
		require.Contains(t, rec.Body.String(), "resp_agw_v1.")
		require.Equal(t, "native-m", nativeBodySeen["model"])
		require.Equal(t, "hello native", nativeBodySeen["input"], "ChatAdapter -> Native fallback must send original Responses payload")
	})
}

func TestResponsesFallback_ExhaustedReplaysLastErrorAndHonorsGuards(t *testing.T) {
	t.Run("exhausted attempts replay last error response", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"err from a1"}}`))
		}))
		defer a1.Close()
		b1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusGatewayTimeout)
			_, _ = w.Write([]byte(`{"error":{"message":"err from b1"}}`))
		}))
		defer b1.Close()

		uA1 := makeResponsesUpstream(31, a1.URL+"/v1/responses", "a1", "pa", "", commontypes.ApiFormatResponses)
		uB1 := makeResponsesUpstream(32, b1.URL+"/v1/responses", "b1", "pb", "", commontypes.ApiFormatResponses)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1}}
		modelB := &types.Model{BaseModel: types.BaseModel{ID: "model-b"}, Endpoint: uB1.URL, Upstreams: []commontypes.UpstreamConfig{uB1}}
		tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, mock.Anything).Return(modelB, nil).Once()
		tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil).Once()

		decision := &types.AutoRouteDecision{
			ModelID:    "model-a",
			Alternates: []types.AutoRouteCandidate{{ModelID: "model-b", Rank: 2}},
		}
		req := &types.ResponsesRequest{Model: "auto", Input: json.RawMessage(`"hi"`)}
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "auto", Owner: "testuuid"},
		}
		p := &types.RequestPlan{
			ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName},
			ClientProtocol: string(types.ProtocolResponses),
			BalanceOK:      true,
			AutoRoute:      decision,
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, types.WithAutoRouteDecision(context.Background(), decision))
		require.Equal(t, http.StatusGatewayTimeout, rec.Code)
		require.Contains(t, rec.Body.String(), "err from b1")
	})

	t.Run("bound previous_response_id never switches", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		var fallbackHits atomic.Int32

		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"bound a1 down"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fallbackHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(41, a1.URL+"/v1/responses", "a1", "pa", "", commontypes.ApiFormatResponses)
		uA2 := makeResponsesUpstream(42, a2.URL+"/v1/responses", "a2", "pa", "", commontypes.ApiFormatResponses)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

		req := &types.ResponsesRequest{Model: "auto", Input: json.RawMessage(`"hi"`), PreviousResponseID: "resp_upstream_prev"}
		meta := &types.RequestMetadata{
			Protocol:           string(types.ProtocolResponses),
			Task:               "responses",
			Model:              "model-a",
			TenantID:           "testuuid",
			UserID:             "testuser",
			RequiredUpstreamID: 41,
			ParsedBody:         &responsesParsedBody{Req: req, PublicModelID: "auto", PublicPreviousRespID: "resp_agw_v1.prev", Owner: "testuuid"},
		}
		p := &types.RequestPlan{
			ModelTarget:        &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			ClientProtocol:     string(types.ProtocolResponses),
			RequiredUpstreamID: 41,
			BalanceOK:          true,
			AutoRoute:          &types.AutoRouteDecision{ModelID: "model-a", Pinned: true, Alternates: []types.AutoRouteCandidate{{ModelID: "model-b", Rank: 2}}},
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Contains(t, rec.Body.String(), "bound a1 down")
		require.Zero(t, fallbackHits.Load())
		require.Equal(t, 1, p.AutoRouteAlternatesRemaining())
	})

	t.Run("SSE first byte committed stops fallback", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		var fallbackHits atomic.Int32

		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"first\"}\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			_, _ = w.Write([]byte("event: error\ndata: {\"error\":{\"message\":\"mid-stream fail\"}}\n\n"))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fallbackHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(51, a1.URL+"/v1/responses", "a1", "pa", "", commontypes.ApiFormatResponses)
		uA2 := makeResponsesUpstream(52, a2.URL+"/v1/responses", "a2", "pa", "", commontypes.ApiFormatResponses)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

		req := &types.ResponsesRequest{Model: "auto", Stream: true, Input: json.RawMessage(`"hi"`)}
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			Streaming:  true,
			ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "auto", Owner: "testuuid"},
		}
		p := &types.RequestPlan{
			ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			ClientProtocol: string(types.ProtocolResponses),
			BalanceOK:      true,
			AutoRoute:      &types.AutoRouteDecision{ModelID: "model-a", Alternates: []types.AutoRouteCandidate{{ModelID: "model-b", Rank: 2}}},
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "first")
		require.Zero(t, fallbackHits.Load())
		require.Equal(t, 1, p.AutoRouteAlternatesRemaining())
	})

	t.Run("explicit model retries L1 but never crosses to another model", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"a1 down"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(responsesNativeOKJSON("resp_a2", "served by a2")))
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(61, a1.URL+"/v1/responses", "a1", "pa", "", commontypes.ApiFormatResponses)
		uA2 := makeResponsesUpstream(62, a2.URL+"/v1/responses", "a2", "pa", "", commontypes.ApiFormatResponses)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

		req := &types.ResponsesRequest{Model: "model-a", Input: json.RawMessage(`"hi"`)}
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "model-a", Owner: "testuuid"},
		}
		p := &types.RequestPlan{
			ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			ClientProtocol: string(types.ProtocolResponses),
			BalanceOK:      true,
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "served by a2")
	})

	t.Run("rotates AdmissionLease across fallback attempts", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"a1 502"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(responsesNativeOKJSON("resp_a2_lease", "ok lease")))
		}))
		defer a2.Close()

		lease1 := &types.AdmissionLease{ModelID: "model-a", UpstreamID: 71, Token: "lease-71", ReservedTokens: 500}
		lease2 := &types.AdmissionLease{ModelID: "model-a", UpstreamID: 72, Token: "lease-72", ReservedTokens: 500}
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, int64(72), int64(500)).Return(&types.AdmissionDecision{
			Action:             types.AdmissionAdmit,
			Lease:              lease2,
			SelectedUpstreamID: 72,
		}).Once()
		var finalizedTokens []string
		var mu sync.Mutex
		doneCh := make(chan struct{}, 2)
		tester.mocks.openAIComp.EXPECT().FinalizeCapacityAdmission(mock.Anything, mock.Anything, mock.Anything).
			Run(func(_ context.Context, l *types.AdmissionLease, _ *token.Usage) {
				mu.Lock()
				finalizedTokens = append(finalizedTokens, l.Token)
				mu.Unlock()
				doneCh <- struct{}{}
			}).Twice()

		uA1 := makeResponsesUpstream(71, a1.URL+"/v1/responses", "a1", "pa", "", commontypes.ApiFormatResponses)
		uA2 := makeResponsesUpstream(72, a2.URL+"/v1/responses", "a2", "pa", "", commontypes.ApiFormatResponses)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

		req := &types.ResponsesRequest{Model: "model-a", Input: json.RawMessage(`"hi"`)}
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "model-a", Owner: "testuuid"},
		}
		p := &types.RequestPlan{
			ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			ClientProtocol: string(types.ProtocolResponses),
			BalanceOK:      true,
			Admission:      &types.AdmissionDecision{Action: types.AdmissionAdmit, Lease: lease1, SelectedUpstreamID: 71},
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Nil(t, p.Admission.Lease, "the usage worker owns the successful fallback lease")
		for range 2 {
			select {
			case <-doneCh:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for lease finalization")
			}
		}
		mu.Lock()
		require.Contains(t, finalizedTokens, "lease-71")
		require.Contains(t, finalizedTokens, "lease-72")
		mu.Unlock()
	})

	t.Run("Native -> Native streaming fallback rewrites ID with winning upstream and preserves order", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"a1 stream down"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_raw_a2\",\"object\":\"response\",\"status\":\"in_progress\"}}\n\n"))
			_, _ = w.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"stream ok\"}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(81, a1.URL+"/v1/responses", "a1", "pa", "", commontypes.ApiFormatResponses)
		uA2 := makeResponsesUpstream(82, a2.URL+"/v1/responses", "a2", "pa", "", commontypes.ApiFormatResponses)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

		req := &types.ResponsesRequest{Model: "model-a", Stream: true, Input: json.RawMessage(`"hi"`)}
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			Streaming:  true,
			ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "model-a", Owner: "testuuid"},
		}
		p := &types.RequestPlan{
			ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			ClientProtocol: string(types.ProtocolResponses),
			BalanceOK:      true,
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "stream ok")
		require.Contains(t, rec.Body.String(), "resp_agw_v1.")
		require.NotContains(t, rec.Body.String(), "resp_raw_a2")
	})

	t.Run("client cancel stops switching and 499 stays circuit-neutral", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		am := &recordingAvailabilityManager{}
		tester.handler.availabilityManager = am
		var fallbackHits atomic.Int32

		ctx, cancel := context.WithCancel(context.Background())
		releaseUpstream := make(chan struct{})
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cancel()
			select {
			case <-r.Context().Done():
			case <-releaseUpstream:
			}
		}))
		defer func() {
			close(releaseUpstream)
			a1.CloseClientConnections()
			a1.Close()
		}()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fallbackHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(83, a1.URL+"/v1/responses", "a1", "pa", "", commontypes.ApiFormatResponses)
		uA2 := makeResponsesUpstream(84, a2.URL+"/v1/responses", "a2", "pa", "", commontypes.ApiFormatResponses)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

		req := &types.ResponsesRequest{Model: "auto", Input: json.RawMessage(`"hi"`)}
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "auto", Owner: "testuuid"},
		}
		p := &types.RequestPlan{
			ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			ClientProtocol: string(types.ProtocolResponses),
			BalanceOK:      true,
			AutoRoute:      &types.AutoRouteDecision{ModelID: "model-a", Alternates: []types.AutoRouteCandidate{{ModelID: "model-b", Rank: 2}}},
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, ctx)
		require.Equal(t, 499, rec.Code)
		require.Zero(t, fallbackHits.Load())
		require.Equal(t, 1, p.AutoRouteAlternatesRemaining())
		time.Sleep(50 * time.Millisecond)
		require.Empty(t, am.callsSnapshot(), "499 must stay circuit-neutral")
	})

	t.Run("Auto alternate resolution passes Phase 1 CandidateFilter and honors multi-model order", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		var order []string
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "a1")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"a1 500"}}`))
		}))
		defer a1.Close()
		b1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "b1")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"b1 502"}}`))
		}))
		defer b1.Close()
		c1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "c1")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(responsesNativeOKJSON("resp_c1", "served by c1")))
		}))
		defer c1.Close()

		uA1 := makeResponsesUpstream(91, a1.URL+"/v1/responses", "a1", "pa", "", commontypes.ApiFormatResponses)
		uBIncompat := makeResponsesUpstream(92, "https://incompat-chat.example/v1/chat/completions", "b-incompat", "pb", "", commontypes.ApiFormatChat)
		uBIncompat.Priority = 10
		uB1 := makeResponsesUpstream(93, b1.URL+"/v1/responses", "b1", "pb", "", commontypes.ApiFormatResponses)
		uC1 := makeResponsesUpstream(94, c1.URL+"/v1/responses", "c1", "pc", "", commontypes.ApiFormatResponses)

		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1}}
		modelB := &types.Model{BaseModel: types.BaseModel{ID: "model-b"}, Endpoint: uB1.URL, Upstreams: []commontypes.UpstreamConfig{uBIncompat, uB1}}
		modelC := &types.Model{BaseModel: types.BaseModel{ID: "model-c"}, Endpoint: uC1.URL, Upstreams: []commontypes.UpstreamConfig{uC1}}

		tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, &types.GetModelByIDReq{Caller: &commontypes.GatewayWhitelistCaller{NsUUID: "testuuid"}, ModelID: "model-b"}).Return(modelB, nil).Once()
		tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, &types.GetModelByIDReq{Caller: &commontypes.GatewayWhitelistCaller{NsUUID: "testuuid"}, ModelID: "model-c"}).Return(modelC, nil).Once()
		tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil).Twice()

		decision := &types.AutoRouteDecision{
			ModelID: "model-a",
			Rank:    1,
			Alternates: []types.AutoRouteCandidate{
				{ModelID: "model-b", Rank: 2},
				{ModelID: "model-c", Rank: 3},
			},
		}
		req := &types.ResponsesRequest{Model: "auto", Input: json.RawMessage(`[{"type":"web_search_call"}]`)}
		pb := &responsesParsedBody{Req: req, PublicModelID: "auto", Owner: "testuuid"}
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: pb,
		}
		p := &types.RequestPlan{
			ModelTarget:     &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName},
			ClientProtocol:  string(types.ProtocolResponses),
			BalanceOK:       true,
			AutoRoute:       decision,
			CandidateFilter: pb.UpstreamCandidateFilter(),
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, types.WithAutoRouteDecision(context.Background(), decision))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "served by c1")
		require.Equal(t, []string{"a1", "b1", "c1"}, order)
		require.Equal(t, "model-c", decision.ModelID)
		require.Equal(t, 2, decision.Fallbacks)
	})
}

type stubFallbackSensitivePolicy struct {
	mu         sync.Mutex
	calls      []types.SensitiveCheckRequest
	sessionIDs []string
	verdict    func(ctx context.Context, req types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error)
}

func (s *stubFallbackSensitivePolicy) CheckResponsesSensitive(ctx context.Context, req types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
	s.mu.Lock()
	s.calls = append(s.calls, req)
	s.sessionIDs = append(s.sessionIDs, types.ModerationSessionIDFromContext(ctx))
	s.mu.Unlock()
	if s.verdict != nil {
		return s.verdict(ctx, req)
	}
	return false, nil, nil
}

func (s *stubFallbackSensitivePolicy) ShouldCheckSensitive(_ context.Context, _ *types.Model, _ string) (bool, error) {
	return true, nil
}

func (s *stubFallbackSensitivePolicy) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func TestResponsesFallback_InputModerationPerActualTargetAndScopeReuse(t *testing.T) {
	t.Run("provider switch enforces input moderation and blocks before forwarding", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		policy := &stubFallbackSensitivePolicy{
			verdict: func(_ context.Context, req types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
				if req.Provider == "prov-b" {
					return true, &rpc.CheckResult{IsSensitive: true, Reason: "blocked by prov-b policy"}, nil
				}
				return true, &rpc.CheckResult{IsSensitive: false}, nil
			},
		}
		tester.handler.sensitivePolicy = policy

		var a2Hits atomic.Int32
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"a1 down"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a2Hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(responsesNativeOKJSON("resp_a2", "should not run")))
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(301, a1.URL+"/v1/responses", "a1", "prov-a", "", commontypes.ApiFormatResponses)
		uA2 := makeResponsesUpstream(302, a2.URL+"/v1/responses", "a2", "prov-b", "", commontypes.ApiFormatResponses)
		modelA := &types.Model{
			BaseModel:         types.BaseModel{ID: "model-a"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
			Endpoint:          uA1.URL,
			Upstreams:         []commontypes.UpstreamConfig{uA1, uA2},
		}

		req := &types.ResponsesRequest{Model: "model-a", Input: json.RawMessage(`"sensitive prompt"`)}
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "model-a", Owner: "testuuid"},
		}
		p := &types.RequestPlan{
			ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			ClientProtocol: string(types.ProtocolResponses),
			BalanceOK:      true,
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "inappropriate content")
		require.Zero(t, a2Hits.Load(), "blocked fallback upstream must never receive the prompt")
		require.Equal(t, 1, policy.callCount())
		require.Equal(t, "prov-b", policy.calls[0].Provider)
	})

	t.Run("same model and provider scope reuses initial verdict without extra moderation RPC", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		policy := &stubFallbackSensitivePolicy{}
		tester.handler.sensitivePolicy = policy
		tester.handler.modComponent = nil

		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"a1 down"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(responsesNativeOKJSON("resp_a2", "same provider ok")))
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(303, a1.URL+"/v1/responses", "a1", "prov-a", "", commontypes.ApiFormatResponses)
		uA2 := makeResponsesUpstream(304, a2.URL+"/v1/responses", "a2", "prov-a", "", commontypes.ApiFormatResponses)
		modelA := &types.Model{
			BaseModel:         types.BaseModel{ID: "model-a"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
			Endpoint:          uA1.URL,
			Upstreams:         []commontypes.UpstreamConfig{uA1, uA2},
		}

		req := &types.ResponsesRequest{Model: "model-a", Input: json.RawMessage(`"hello"`)}
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolResponses),
			Task:       "responses",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "model-a", Owner: "testuuid"},
		}
		p := &types.RequestPlan{
			ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			ClientProtocol: string(types.ProtocolResponses),
			BalanceOK:      true,
		}
		rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "same provider ok")
		require.Zero(t, policy.callCount(), "same (model, provider) policy scope must reuse planner verdict")
	})
}

func TestResponsesFallback_ReasoningRewriteErrorReturns500ImmediatelyAndCircuitNeutral(t *testing.T) {
	tester, _, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	am := &recordingAvailabilityManager{}
	tester.handler.config.AIGateway.CircuitBreakerEnabled = true
	tester.handler.availabilityManager = am

	var a2Hits atomic.Int32
	a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"a1 down"}}`))
	}))
	defer a1.Close()
	a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a2Hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(responsesNativeOKJSON("resp_a2", "must not run")))
	}))
	defer a2.Close()

	uA1 := makeResponsesUpstream(311, a1.URL+"/v1/responses", "a1", "pa", "", commontypes.ApiFormatResponses)
	uA2 := makeResponsesUpstream(312, a2.URL+"/v1/responses", "a2", "pa", "", commontypes.ApiFormatResponses)
	modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

	decision := &types.AutoRouteDecision{
		ModelID: "model-a",
		RewriteReasoning: func(upstreamID int64, _ string, body []byte) ([]byte, error) {
			if upstreamID == 312 {
				return nil, &types.ReasoningRewriteError{Err: errors.New("missing reasoning profile")}
			}
			return body, nil
		},
	}
	req := &types.ResponsesRequest{Model: "auto", Input: json.RawMessage(`"hi"`)}
	meta := &types.RequestMetadata{
		Protocol:   string(types.ProtocolResponses),
		Task:       "responses",
		Model:      "model-a",
		TenantID:   "testuuid",
		UserID:     "testuser",
		ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "auto", Owner: "testuuid"},
	}
	p := &types.RequestPlan{
		ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
		ClientProtocol: string(types.ProtocolResponses),
		BalanceOK:      true,
		AutoRoute:      decision,
	}
	rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, types.WithAutoRouteDecision(context.Background(), decision))
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), `"type":"api_error"`)
	require.Contains(t, rec.Body.String(), "missing reasoning profile")
	require.Zero(t, a2Hits.Load())
	// Only uA1's 503 should have triggered a circuit failure; uA2's rewrite error must stay circuit-neutral.
	require.Eventually(t, func() bool {
		return len(am.callsSnapshot()) == 1
	}, 2*time.Second, 10*time.Millisecond)
	calls := am.callsSnapshot()
	require.Len(t, calls, 1)
	require.Equal(t, int64(311), calls[0].upstreamID)
	require.False(t, calls[0].success)
}

type asyncPromptSessionEntry struct {
	done   chan struct{}
	result *rpc.CheckResult
}

// interleavedAsyncModerationStub models moderationImpl's pendingPromptChecks
// map strictly: registering a duplicate session ID or double-completing a
// session fails the test immediately, and PhaseResponse awaits only the
// response writer's own session ID.
type interleavedAsyncModerationStub struct {
	component.Moderation
	t        *testing.T
	mu       sync.Mutex
	pending  map[string]*asyncPromptSessionEntry
	awaited  []string
	onPrompt func(sessionID string)
	timedOut map[string]bool
}

func newInterleavedAsyncModerationStub(t *testing.T) *interleavedAsyncModerationStub {
	return &interleavedAsyncModerationStub{
		t:        t,
		pending:  make(map[string]*asyncPromptSessionEntry),
		timedOut: make(map[string]bool),
	}
}

func (m *interleavedAsyncModerationStub) markTimedOut(sessionID string) {
	m.mu.Lock()
	m.timedOut[sessionID] = true
	m.mu.Unlock()
}

func (m *interleavedAsyncModerationStub) register(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	require.NotEmpty(m.t, sessionID, "async prompt check must carry a non-empty moderation session ID")
	_, exists := m.pending[sessionID]
	require.False(m.t, exists, "duplicate moderation session ID %q would overwrite an in-flight async prompt check", sessionID)
	m.pending[sessionID] = &asyncPromptSessionEntry{done: make(chan struct{})}
}

func (m *interleavedAsyncModerationStub) complete(sessionID string, result *rpc.CheckResult) {
	m.mu.Lock()
	entry, ok := m.pending[sessionID]
	m.mu.Unlock()
	require.True(m.t, ok, "missing pending prompt check for session %q", sessionID)
	entry.result = result
	close(entry.done)
}

func (m *interleavedAsyncModerationStub) AwaitPendingPromptCheckOutcome(_ context.Context, sessionID string) (*rpc.CheckResult, bool, bool) {
	m.mu.Lock()
	m.awaited = append(m.awaited, sessionID)
	entry := m.pending[sessionID]
	isTimedOut := m.timedOut[sessionID]
	m.mu.Unlock()
	if entry == nil {
		return nil, false, false
	}
	if isTimedOut {
		return nil, true, false
	}
	<-entry.done
	return entry.result, true, true
}

func (m *interleavedAsyncModerationStub) CheckText(ctx context.Context, req types.TextModerationRequest) (*rpc.CheckResult, error) {
	if req.Phase == types.TextModerationPhasePrompt {
		sessionID := types.ModerationSessionIDFromContext(ctx)
		m.register(sessionID)
		if m.onPrompt != nil {
			m.onPrompt(sessionID)
		}
		return &rpc.CheckResult{Pending: true}, nil
	}
	// PhaseResponse: await the pending prompt verdict bound to req.Key (writer sessionID).
	m.mu.Lock()
	m.awaited = append(m.awaited, req.Key)
	entry := m.pending[req.Key]
	m.mu.Unlock()
	if entry != nil {
		<-entry.done
		if entry.result != nil && entry.result.IsSensitive {
			return entry.result, nil
		}
	}
	return &rpc.CheckResult{IsSensitive: false}, nil
}

func TestResponsesFallback_InterleavedAsyncPromptModerationIsolation(t *testing.T) {
	cases := []struct {
		name           string
		scopeABlocked  bool
		scopeBBlocked  bool
		wantBlockedOut bool
	}{
		{
			name:           "scope A finishes blocked while scope B finishes clean -> response follows scope B (clean)",
			scopeABlocked:  true,
			scopeBBlocked:  false,
			wantBlockedOut: false,
		},
		{
			name:           "scope A finishes clean while scope B finishes blocked -> response follows scope B (blocked)",
			scopeABlocked:  false,
			scopeBBlocked:  true,
			wantBlockedOut: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tester, _, _ := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil
			tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

			modStub := newInterleavedAsyncModerationStub(t)
			const primarySessionID = "sess-scope-a-primary"
			modStub.register(primarySessionID)

			var scopeBSessionID atomic.Value
			scopeBRegistered := make(chan struct{})
			modStub.onPrompt = func(sessionID string) {
				scopeBSessionID.Store(sessionID)
				close(scopeBRegistered)
			}

			policy := &stubFallbackSensitivePolicy{
				verdict: func(ctx context.Context, req types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
					res, err := modStub.CheckText(ctx, types.TextModerationRequest{
						Content: req.PromptText,
						Phase:   types.TextModerationPhasePrompt,
					})
					return true, res, err
				},
			}
			tester.handler.sensitivePolicy = policy
			tester.handler.modComponent = modStub

			a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"message":"a1 down"}}`))
			}))
			defer a1.Close()

			a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// Interleave completion of both scopes while prov-b is serving:
				// scope A completes FIRST, then scope B completes SECOND.
				<-scopeBRegistered
				sidB := scopeBSessionID.Load().(string)
				modStub.complete(primarySessionID, &rpc.CheckResult{IsSensitive: tc.scopeABlocked, Reason: "scope-a"})
				modStub.complete(sidB, &rpc.CheckResult{IsSensitive: tc.scopeBBlocked, Reason: "scope-b"})

				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(responsesNativeOKJSON("resp_b_ok", "served by prov-b")))
			}))
			defer a2.Close()

			uA1 := makeResponsesUpstream(321, a1.URL+"/v1/responses", "a1", "prov-a", "", commontypes.ApiFormatResponses)
			uA2 := makeResponsesUpstream(322, a2.URL+"/v1/responses", "a2", "prov-b", "", commontypes.ApiFormatResponses)
			modelA := &types.Model{
				BaseModel:         types.BaseModel{ID: "model-a"},
				ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
				Endpoint:          uA1.URL,
				Upstreams:         []commontypes.UpstreamConfig{uA1, uA2},
			}

			req := &types.ResponsesRequest{Model: "model-a", Input: json.RawMessage(`"hello async"`)}
			meta := &types.RequestMetadata{
				Protocol:   string(types.ProtocolResponses),
				Task:       "responses",
				Model:      "model-a",
				TenantID:   "testuuid",
				UserID:     "testuser",
				ParsedBody: &responsesParsedBody{Req: req, PublicModelID: "model-a", Owner: "testuuid"},
			}
			p := &types.RequestPlan{
				ModelTarget:    &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
				ClientProtocol: string(types.ProtocolResponses),
				BalanceOK:      true,
			}

			ctx := types.WithModerationSessionID(context.Background(), primarySessionID)
			rec := runResponsesExecute(t, tester.handler, req, meta, p, nil, ctx)
			require.Equal(t, http.StatusOK, rec.Code)

			sidB, ok := scopeBSessionID.Load().(string)
			require.True(t, ok)
			require.NotEmpty(t, sidB)
			require.NotEqual(t, primarySessionID, sidB, "fallback policy scope must use a dedicated moderation session ID")
			require.Equal(t, []string{sidB}, modStub.awaited, "response writer must await only the actual serving target's moderation session")

			if tc.wantBlockedOut {
				require.Contains(t, rec.Body.String(), "inappropriate content")
				require.NotContains(t, rec.Body.String(), "served by prov-b")
			} else {
				require.Contains(t, rec.Body.String(), "served by prov-b")
				require.NotContains(t, rec.Body.String(), "inappropriate content")
			}
		})
	}
}
