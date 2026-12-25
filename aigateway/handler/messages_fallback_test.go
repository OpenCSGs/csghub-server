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

	"opencsg.com/csghub-server/aigateway/handler/anthropic"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/handler/protocol"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	commontypes "opencsg.com/csghub-server/common/types"
)

func messagesNativeOKJSON(text string) string {
	return fmt.Sprintf(`{"id":"msg_native_1","type":"message","role":"assistant","model":"native-up","content":[{"type":"text","text":%q}],"stop_reason":"end_turn","usage":{"input_tokens":12,"output_tokens":6}}`, text)
}

func runMessagesExecute(t *testing.T, h *OpenAIHandlerImpl, req *types.AnthropicMessagesRequest, meta *types.RequestMetadata, p *types.RequestPlan, headers http.Header, ctx context.Context) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := json.Marshal(req)
	require.NoError(t, err)
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(raw)).WithContext(ctx)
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
	ah := anthropic.New(newMessagesHandlerBridge(h).toMessagesDeps())
	require.NoError(t, ah.Execute(c, meta, p))
	return rec
}

func newTestMessagesRequest(model string, stream bool) *types.AnthropicMessagesRequest {
	return &types.AnthropicMessagesRequest{
		Model:     model,
		MaxTokens: 128,
		Stream:    stream,
		Messages: []types.AnthropicMessage{
			{Role: "user", Content: json.RawMessage(`"hello messages"`)},
		},
	}
}

func TestMessagesFallback_StatusMatrixAndCrossProtocolPaths(t *testing.T) {
	statusCases := []struct {
		name              string
		status            int
		connErr           bool
		expectL1Tried     bool
		expectCircuitFail bool
		expectCircuitNone bool
	}{
		{name: "connection error tries L1 then L2", connErr: true, expectL1Tried: true, expectCircuitFail: true},
		{name: "400 skips L1 and goes directly to Auto alternate", status: http.StatusBadRequest, expectL1Tried: false, expectCircuitFail: false},
		{name: "422 tries L1 then L2", status: http.StatusUnprocessableEntity, expectL1Tried: true, expectCircuitFail: true},
		{name: "429 tries L1 then L2 and stays circuit-neutral", status: http.StatusTooManyRequests, expectL1Tried: true, expectCircuitNone: true},
		{name: "500 tries L1 then L2", status: http.StatusInternalServerError, expectL1Tried: true, expectCircuitFail: true},
		{name: "502 tries L1 then L2", status: http.StatusBadGateway, expectL1Tried: true, expectCircuitFail: true},
		{name: "503 tries L1 then L2", status: http.StatusServiceUnavailable, expectL1Tried: true, expectCircuitFail: true},
		{name: "504 tries L1 then L2", status: http.StatusGatewayTimeout, expectL1Tried: true, expectCircuitFail: true},
	}

	for _, tc := range statusCases {
		t.Run(tc.name, func(t *testing.T) {
			tester, _, _ := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil
			am := &recordingAvailabilityManager{}
			tester.handler.availabilityManager = am

			var (
				mu           sync.Mutex
				callOrder    []string
				rewrites     []string
				a2AuthHeader string
				b1AuthHeader string
			)
			recordCall := func(name string) {
				mu.Lock()
				callOrder = append(callOrder, name)
				mu.Unlock()
			}

			var a1URL string
			if tc.connErr {
				closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
				a1URL = closed.URL + "/v1/messages"
				closed.Close()
			} else {
				a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					recordCall("a1")
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = fmt.Fprintf(w, `{"type":"error","error":{"type":"api_error","message":"a1 %d"}}`, tc.status)
				}))
				defer a1.Close()
				a1URL = a1.URL + "/v1/messages"
			}

			// L1 same-model fallback uses messages_to_chat adapter.
			a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordCall("a2")
				a2AuthHeader = r.Header.Get("X-Api-Key")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"message":"a2 chat overloaded"}}`))
			}))
			defer a2.Close()

			// L2 alternate model uses messages_to_responses adapter.
			b1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordCall("b1")
				b1AuthHeader = r.Header.Get("Authorization")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(responsesNativeOKJSON("resp_b1_msg", "served via messages_to_responses")))
			}))
			defer b1.Close()

			uA1 := makeResponsesUpstream(301, a1URL, "claude-a1", "anthropic", `{"X-Api-Key":"secret-a1"}`, commontypes.ApiFormatMessages)
			uA2 := makeResponsesUpstream(302, a2.URL+"/v1/chat/completions", "chat-a2", "openai", "", commontypes.ApiFormatChat)
			uB1 := makeResponsesUpstream(401, b1.URL+"/v1/responses", "resp-b1", "openai", `{"Authorization":"Bearer secret-b1"}`, commontypes.ApiFormatResponses)
			uBIncompat := makeResponsesUpstream(402, "https://blocked.example/v1/messages", "blocked-b", "anthropic", "", commontypes.ApiFormatMessages)
			uBIncompat.Priority = 10

			modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Provider: "anthropic", Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}
			modelB := &types.Model{BaseModel: types.BaseModel{ID: "model-b"}, Endpoint: uB1.URL, Provider: "openai", Upstreams: []commontypes.UpstreamConfig{uBIncompat, uB1}}

			tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, &types.GetModelByIDReq{
				Caller: &commontypes.GatewayWhitelistCaller{NsUUID: "testuuid"}, ModelID: "model-b",
			}).Return(modelB, nil).Once()
			tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil).Once()
			tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			billedCh := make(chan string, 1)
			tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, "testuuid", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
				Run(func(_ context.Context, _ string, m *types.Model, targetName string, _ *token.Usage, _ int64) {
					select {
					case billedCh <- m.ID + ":" + targetName:
					default:
					}
				}).Return(nil).Once()

			decision := &types.AutoRouteDecision{
				ModelID:     "model-a",
				BenchmarkID: "bench-a",
				Rank:        1,
				Alternates:  []types.AutoRouteCandidate{{ModelID: "model-b", BenchmarkID: "bench-b", Rank: 2}},
				RewriteReasoning: func(upstreamID int64, proto string, body []byte) ([]byte, error) {
					mu.Lock()
					rewrites = append(rewrites, fmt.Sprintf("%d:%s", upstreamID, proto))
					mu.Unlock()
					return body, nil
				},
			}

			req := newTestMessagesRequest("auto", false)
			meta := &types.RequestMetadata{
				Protocol:   string(types.ProtocolMessages),
				Task:       "messages",
				Model:      "model-a",
				TenantID:   "testuuid",
				UserID:     "testuser",
				ParsedBody: req,
			}
			p := &types.RequestPlan{
				ModelTarget: &types.ModelTarget{
					Model:          modelA,
					Upstream:       uA1,
					Target:         uA1.URL,
					ModelName:      uA1.ModelName,
					AttemptTargets: []commontypes.UpstreamConfig{uA2},
				},
				BackendURL:       uA1.URL,
				ClientProtocol:   string(types.ProtocolMessages),
				RouteMode:        string(protocol.ModeNative),
				UpstreamProtocol: string(types.ProtocolMessages),
				BalanceOK:        true,
				AutoRoute:        decision,
				CandidateFilter: func(_ context.Context, _ types.Model, u commontypes.UpstreamConfig) error {
					if u.ID == 402 {
						return fmt.Errorf("unsupported_feature:blocked_upstream")
					}
					return nil
				},
			}

			rec := runMessagesExecute(t, tester.handler, req, meta, p, http.Header{"X-Api-Key": {"client-key"}}, types.WithAutoRouteDecision(context.Background(), decision))
			require.Equal(t, http.StatusOK, rec.Code)
			require.Contains(t, rec.Body.String(), "served via messages_to_responses")
			require.Equal(t, "model-b", decision.ModelID)
			require.Equal(t, 1, decision.Fallbacks)
			require.Equal(t, "Bearer secret-b1", b1AuthHeader)

			mu.Lock()
			gotOrder := append([]string(nil), callOrder...)
			gotRewrites := append([]string(nil), rewrites...)
			mu.Unlock()
			if tc.expectL1Tried {
				if tc.connErr {
					require.Equal(t, []string{"a2", "b1"}, gotOrder)
				} else {
					require.Equal(t, []string{"a1", "a2", "b1"}, gotOrder)
				}
				require.Empty(t, a2AuthHeader, "upstream a1 auth header must not leak to unauthenticated a2")
				require.Equal(t, []string{"301:messages", "302:chat", "401:responses"}, gotRewrites)
			} else {
				require.Equal(t, []string{"a1", "b1"}, gotOrder)
				require.Equal(t, []string{"301:messages", "401:responses"}, gotRewrites)
			}

			select {
			case billed := <-billedCh:
				require.Equal(t, "model-b:resp-b1", billed)
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for async billing")
			}

			require.Eventually(t, func() bool {
				for _, call := range am.callsSnapshot() {
					if call.upstreamID == 401 && call.success {
						return true
					}
				}
				return false
			}, time.Second, 10*time.Millisecond)

			var a1Calls []recordedRequestResult
			for _, call := range am.callsSnapshot() {
				if call.upstreamID == 301 {
					a1Calls = append(a1Calls, call)
				}
			}
			if tc.expectCircuitNone {
				require.Empty(t, a1Calls)
			} else if tc.expectCircuitFail {
				require.NotEmpty(t, a1Calls)
				require.False(t, a1Calls[0].success)
			} else {
				for _, call := range a1Calls {
					require.True(t, call.success)
				}
			}
		})
	}
}

func TestMessagesFallback_AdapterToNativeAndGuards(t *testing.T) {
	t.Run("messages_to_chat -> Native streaming fallback succeeds cleanly", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		chatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"chat stream down"}}`))
		}))
		defer chatSrv.Close()
		var nativeReqBody map[string]any
		nativeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &nativeReqBody)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_s1\",\"usage\":{\"input_tokens\":5}}}\n\n"))
			_, _ = w.Write([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello native sse\"}}\n\n"))
			_, _ = w.Write([]byte("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\n"))
			_, _ = w.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
		}))
		defer nativeSrv.Close()

		uChat := makeResponsesUpstream(501, chatSrv.URL+"/v1/chat/completions", "chat-m", "openai", "", commontypes.ApiFormatChat)
		uNative := makeResponsesUpstream(502, nativeSrv.URL+"/v1/messages", "claude-m", "anthropic", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-chat"}, Endpoint: uChat.URL, Upstreams: []commontypes.UpstreamConfig{uChat}}
		modelB := &types.Model{BaseModel: types.BaseModel{ID: "model-native"}, Endpoint: uNative.URL, Upstreams: []commontypes.UpstreamConfig{uNative}}

		tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, mock.Anything).Return(modelB, nil).Once()
		tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil).Once()

		decision := &types.AutoRouteDecision{
			ModelID:    "model-chat",
			Alternates: []types.AutoRouteCandidate{{ModelID: "model-native", Rank: 2}},
		}
		req := newTestMessagesRequest("auto", true)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-chat",
			TenantID:   "testuuid",
			UserID:     "testuser",
			Streaming:  true,
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:      &types.ModelTarget{Model: modelA, Upstream: uChat, Target: uChat.URL, ModelName: uChat.ModelName},
			BackendURL:       uChat.URL,
			ClientProtocol:   string(types.ProtocolMessages),
			RouteMode:        string(protocol.ModeAdapter),
			AdapterKind:      string(protocol.AdapterMessagesToChat),
			UpstreamProtocol: string(types.ProtocolChat),
			UpstreamCap:      types.CapabilityFor(types.ProtocolChat),
			BalanceOK:        true,
			AutoRoute:        decision,
		}
		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, types.WithAutoRouteDecision(context.Background(), decision))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "hello native sse")
		require.Equal(t, "claude-m", nativeReqBody["model"])
	})

	t.Run("exhausted attempts replay last error in Anthropic format", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"first error"}}`))
		}))
		defer a1.Close()
		b1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"last rate limit error"}}`))
		}))
		defer b1.Close()

		uA1 := makeResponsesUpstream(601, a1.URL+"/v1/messages", "a1", "anthropic", "", commontypes.ApiFormatMessages)
		uB1 := makeResponsesUpstream(602, b1.URL+"/v1/messages", "b1", "anthropic", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1}}
		modelB := &types.Model{BaseModel: types.BaseModel{ID: "model-b"}, Endpoint: uB1.URL, Upstreams: []commontypes.UpstreamConfig{uB1}}
		tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, mock.Anything).Return(modelB, nil).Once()
		tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil).Once()

		decision := &types.AutoRouteDecision{
			ModelID:    "model-a",
			Alternates: []types.AutoRouteCandidate{{ModelID: "model-b", Rank: 2}},
		}
		req := newTestMessagesRequest("auto", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:      &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName},
			BackendURL:       uA1.URL,
			ClientProtocol:   string(types.ProtocolMessages),
			RouteMode:        string(protocol.ModeNative),
			UpstreamProtocol: string(types.ProtocolMessages),
			BalanceOK:        true,
			AutoRoute:        decision,
		}
		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, types.WithAutoRouteDecision(context.Background(), decision))
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Contains(t, rec.Body.String(), "last rate limit error")
		require.Contains(t, rec.Body.String(), "rate_limit_error")
	})

	t.Run("pinned request and SSE first-byte committed never switch", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		var fallbackHits atomic.Int32
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"pinned down"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fallbackHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(701, a1.URL+"/v1/messages", "a1", "anthropic", "", commontypes.ApiFormatMessages)
		uA2 := makeResponsesUpstream(702, a2.URL+"/v1/messages", "a2", "anthropic", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

		req := newTestMessagesRequest("auto", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:      &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			BackendURL:       uA1.URL,
			ClientProtocol:   string(types.ProtocolMessages),
			RouteMode:        string(protocol.ModeNative),
			UpstreamProtocol: string(types.ProtocolMessages),
			BalanceOK:        true,
			AutoRoute:        &types.AutoRouteDecision{ModelID: "model-a", Pinned: true, Alternates: []types.AutoRouteCandidate{{ModelID: "model-b", Rank: 2}}},
		}
		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, 529, rec.Code)
		require.Zero(t, fallbackHits.Load())
		require.Equal(t, 1, p.AutoRouteAlternatesRemaining())
	})

	t.Run("rotates AdmissionLease on fallback", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"a1 busy"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("ok after lease rotation")))
		}))
		defer a2.Close()

		lease1 := &types.AdmissionLease{ModelID: "model-a", UpstreamID: 801, Token: "msg-lease-1", ReservedTokens: 300}
		lease2 := &types.AdmissionLease{ModelID: "model-a", UpstreamID: 802, Token: "msg-lease-2", ReservedTokens: 300}
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, int64(802), int64(300)).Return(&types.AdmissionDecision{
			Action:             types.AdmissionAdmit,
			Lease:              lease2,
			SelectedUpstreamID: 802,
		}).Once()
		doneCh := make(chan string, 2)
		tester.mocks.openAIComp.EXPECT().FinalizeCapacityAdmission(mock.Anything, mock.Anything, mock.Anything).
			Run(func(_ context.Context, l *types.AdmissionLease, _ *token.Usage) {
				doneCh <- l.Token
			}).Twice()

		uA1 := makeResponsesUpstream(801, a1.URL+"/v1/messages", "a1", "anthropic", "", commontypes.ApiFormatMessages)
		uA2 := makeResponsesUpstream(802, a2.URL+"/v1/messages", "a2", "anthropic", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

		req := newTestMessagesRequest("model-a", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:      &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			BackendURL:       uA1.URL,
			ClientProtocol:   string(types.ProtocolMessages),
			RouteMode:        string(protocol.ModeNative),
			UpstreamProtocol: string(types.ProtocolMessages),
			BalanceOK:        true,
			Admission:        &types.AdmissionDecision{Action: types.AdmissionAdmit, Lease: lease1, SelectedUpstreamID: 801},
		}
		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Nil(t, p.Admission.Lease, "the usage worker owns the successful fallback lease")
		var finalized []string
		for range 2 {
			select {
			case tok := <-doneCh:
				finalized = append(finalized, tok)
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for lease finalization")
			}
		}
		require.ElementsMatch(t, []string{"msg-lease-1", "msg-lease-2"}, finalized)
	})

	t.Run("SSE first byte committed and client cancel never switch", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		var fallbackHits atomic.Int32

		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_committed\",\"usage\":{\"input_tokens\":4}}}\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			_, _ = w.Write([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"partial\"}}\n\n"))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fallbackHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(811, a1.URL+"/v1/messages", "a1", "anthropic", "", commontypes.ApiFormatMessages)
		uA2 := makeResponsesUpstream(812, a2.URL+"/v1/messages", "a2", "anthropic", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

		req := newTestMessagesRequest("auto", true)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			Streaming:  true,
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:      &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			BackendURL:       uA1.URL,
			ClientProtocol:   string(types.ProtocolMessages),
			RouteMode:        string(protocol.ModeNative),
			UpstreamProtocol: string(types.ProtocolMessages),
			BalanceOK:        true,
			AutoRoute:        &types.AutoRouteDecision{ModelID: "model-a", Alternates: []types.AutoRouteCandidate{{ModelID: "model-b", Rank: 2}}},
		}
		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "partial")
		require.Zero(t, fallbackHits.Load())
		require.Equal(t, 1, p.AutoRouteAlternatesRemaining())
	})

	t.Run("explicit model returns 400 immediately without retrying same-model L1", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		var a2Hits atomic.Int32
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid messages param"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a2Hits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(821, a1.URL+"/v1/messages", "a1", "anthropic", "", commontypes.ApiFormatMessages)
		uA2 := makeResponsesUpstream(822, a2.URL+"/v1/messages", "a2", "anthropic", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

		req := newTestMessagesRequest("model-a", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:      &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			BackendURL:       uA1.URL,
			ClientProtocol:   string(types.ProtocolMessages),
			RouteMode:        string(protocol.ModeNative),
			UpstreamProtocol: string(types.ProtocolMessages),
			BalanceOK:        true,
		}
		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), "invalid messages param")
		require.Zero(t, a2Hits.Load())
	})
}

func TestMessagesFallback_InputModerationPerActualTargetAndScopeReuse(t *testing.T) {
	t.Run("provider switch enforces input moderation and blocks before forwarding", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		policy := &stubFallbackSensitivePolicy{
			verdict: func(_ context.Context, req types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
				if req.Provider == "prov-b" {
					return true, &rpc.CheckResult{IsSensitive: true, Reason: "blocked by prov-b messages policy"}, nil
				}
				return true, &rpc.CheckResult{IsSensitive: false}, nil
			},
		}
		tester.handler.sensitivePolicy = policy

		var a2Hits atomic.Int32
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"a1 down"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a2Hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("should not run")))
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(831, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
		uA2 := makeResponsesUpstream(832, a2.URL+"/v1/messages", "a2", "prov-b", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{
			BaseModel:         types.BaseModel{ID: "model-a"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
			Endpoint:          uA1.URL,
			Upstreams:         []commontypes.UpstreamConfig{uA1, uA2},
		}

		req := newTestMessagesRequest("model-a", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:        &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			BackendURL:         uA1.URL,
			ClientProtocol:     string(types.ProtocolMessages),
			RouteMode:          string(protocol.ModeNative),
			UpstreamProtocol:   string(types.ProtocolMessages),
			BalanceOK:          true,
			InputSafetyVerdict: types.InputSafetyVerdictAllow,
		}
		const primarySessionID = "sess-msg-primary"
		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, types.WithModerationSessionID(context.Background(), primarySessionID))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "blocked by prov-b messages policy")
		require.Zero(t, a2Hits.Load(), "blocked fallback upstream must never receive the prompt")
		require.Equal(t, 1, policy.callCount())
		require.Equal(t, "prov-b", policy.calls[0].Provider)
		require.NotEmpty(t, policy.sessionIDs[0])
		require.NotEqual(t, primarySessionID, policy.sessionIDs[0], "messages fallback policy scope must use a dedicated moderation session ID")
	})

	t.Run("same model and provider scope reuses initial verdict without extra moderation RPC", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		policy := &stubFallbackSensitivePolicy{}
		tester.handler.sensitivePolicy = policy

		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"a1 down"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("same provider ok")))
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(833, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
		uA2 := makeResponsesUpstream(834, a2.URL+"/v1/messages", "a2", "prov-a", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{
			BaseModel:         types.BaseModel{ID: "model-a"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
			Endpoint:          uA1.URL,
			Upstreams:         []commontypes.UpstreamConfig{uA1, uA2},
		}

		req := newTestMessagesRequest("model-a", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:        &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			BackendURL:         uA1.URL,
			ClientProtocol:     string(types.ProtocolMessages),
			RouteMode:          string(protocol.ModeNative),
			UpstreamProtocol:   string(types.ProtocolMessages),
			BalanceOK:          true,
			InputSafetyVerdict: types.InputSafetyVerdictAllow,
		}
		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "same provider ok")
		require.Zero(t, policy.callCount())
	})
}

func TestMessagesFallback_ReasoningRewriteErrorReturns500ImmediatelyAndCircuitNeutral(t *testing.T) {
	tester, _, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	am := &recordingAvailabilityManager{}
	tester.handler.config.AIGateway.CircuitBreakerEnabled = true
	tester.handler.availabilityManager = am

	var a2Hits atomic.Int32
	a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"a1 down"}}`))
	}))
	defer a1.Close()
	a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a2Hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(messagesNativeOKJSON("must not run")))
	}))
	defer a2.Close()

	uA1 := makeResponsesUpstream(841, a1.URL+"/v1/messages", "a1", "anthropic", "", commontypes.ApiFormatMessages)
	uA2 := makeResponsesUpstream(842, a2.URL+"/v1/messages", "a2", "anthropic", "", commontypes.ApiFormatMessages)
	modelA := &types.Model{BaseModel: types.BaseModel{ID: "model-a"}, Endpoint: uA1.URL, Upstreams: []commontypes.UpstreamConfig{uA1, uA2}}

	decision := &types.AutoRouteDecision{
		ModelID: "model-a",
		RewriteReasoning: func(upstreamID int64, _ string, body []byte) ([]byte, error) {
			if upstreamID == 842 {
				return nil, &types.ReasoningRewriteError{Err: errors.New("missing reasoning profile")}
			}
			return body, nil
		},
	}
	req := newTestMessagesRequest("auto", false)
	meta := &types.RequestMetadata{
		Protocol:   string(types.ProtocolMessages),
		Task:       "messages",
		Model:      "model-a",
		TenantID:   "testuuid",
		UserID:     "testuser",
		ParsedBody: req,
	}
	p := &types.RequestPlan{
		ModelTarget:      &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
		BackendURL:       uA1.URL,
		ClientProtocol:   string(types.ProtocolMessages),
		RouteMode:        string(protocol.ModeNative),
		UpstreamProtocol: string(types.ProtocolMessages),
		BalanceOK:        true,
		AutoRoute:        decision,
	}
	rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, types.WithAutoRouteDecision(context.Background(), decision))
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
	require.Equal(t, int64(841), calls[0].upstreamID)
	require.False(t, calls[0].success)
}

func TestMessagesFallback_AsyncInputModerationRejectionBlocksNativeAndAdapted(t *testing.T) {
	modes := []struct {
		name      string
		format    commontypes.ApiFormat
		path      string
		okPayload string
	}{
		{
			name:      "native",
			format:    commontypes.ApiFormatMessages,
			path:      "/v1/messages",
			okPayload: messagesNativeOKJSON("served-native-b"),
		},
		{
			name:      "messages_to_chat",
			format:    commontypes.ApiFormatChat,
			path:      "/v1/chat/completions",
			okPayload: responsesChatOKJSON("served-chat-b"),
		},
		{
			name:      "messages_to_responses",
			format:    commontypes.ApiFormatResponses,
			path:      "/v1/responses",
			okPayload: responsesNativeOKJSON("resp_msg_b", "served-responses-b"),
		},
	}

	for _, mode := range modes {
		for _, blockScopeB := range []bool{true, false} {
			caseName := fmt.Sprintf("%s/scopeB_blocked=%v", mode.name, blockScopeB)
			t.Run(caseName, func(t *testing.T) {
				tester, _, _ := setupTest(t)
				tester.mocks.openAIComp.ExpectedCalls = nil
				tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
				tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

				modStub := newInterleavedAsyncModerationStub(t)
				const primarySessionID = "sess-msg-scope-a"
				modStub.register(primarySessionID)
				// Primary scope completes clean so primary attempt forwards and gets 503.
				modStub.complete(primarySessionID, &rpc.CheckResult{IsSensitive: false})

				var scopeBSessionID atomic.Value
				modStub.onPrompt = func(sessionID string) {
					scopeBSessionID.Store(sessionID)
					go func() {
						time.Sleep(15 * time.Millisecond)
						modStub.complete(sessionID, &rpc.CheckResult{
							IsSensitive: blockScopeB,
							Reason:      "async rejected by prov-b",
						})
					}()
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

				var a2Hits atomic.Int32
				a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"a1 down"}}`))
				}))
				defer a1.Close()
				a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					a2Hits.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(mode.okPayload))
				}))
				defer a2.Close()

				uA1 := makeResponsesUpstream(851, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
				uA2 := makeResponsesUpstream(852, a2.URL+mode.path, "a2", "prov-b", "", mode.format)
				modelA := &types.Model{
					BaseModel:         types.BaseModel{ID: "model-a"},
					ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
					Endpoint:          uA1.URL,
					Upstreams:         []commontypes.UpstreamConfig{uA1, uA2},
				}

				req := newTestMessagesRequest("model-a", false)
				meta := &types.RequestMetadata{
					Protocol:   string(types.ProtocolMessages),
					Task:       "messages",
					Model:      "model-a",
					TenantID:   "testuuid",
					UserID:     "testuser",
					ParsedBody: req,
				}
				p := &types.RequestPlan{
					ModelTarget:        &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
					BackendURL:         uA1.URL,
					ClientProtocol:     string(types.ProtocolMessages),
					RouteMode:          string(protocol.ModeNative),
					UpstreamProtocol:   string(types.ProtocolMessages),
					BalanceOK:          true,
					InputSafetyVerdict: types.InputSafetyVerdictPending,
				}

				ctx := types.WithModerationSessionID(context.Background(), primarySessionID)
				rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, ctx)
				require.Equal(t, http.StatusOK, rec.Code)

				sidB, ok := scopeBSessionID.Load().(string)
				require.True(t, ok)
				require.NotEmpty(t, sidB)
				require.NotEqual(t, primarySessionID, sidB)

				if blockScopeB {
					require.Zero(t, a2Hits.Load(), "async rejection must block before forwarding to %s upstream", mode.name)
					require.Contains(t, rec.Body.String(), "async rejected by prov-b")
				} else {
					require.EqualValues(t, 1, a2Hits.Load())
					require.Contains(t, rec.Body.String(), "served-")
					require.NotContains(t, rec.Body.String(), "async rejected by prov-b")
				}
			})
		}
	}
}

func TestMessagesFallback_InputModerationUnavailableDoesNotForwardOrCache(t *testing.T) {
	t.Run("timeout and nil async verdict never forward and never cache across same-scope retries", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		modStub := newInterleavedAsyncModerationStub(t)
		const primarySessionID = "sess-msg-unavail-primary"
		modStub.register(primarySessionID)
		modStub.complete(primarySessionID, &rpc.CheckResult{IsSensitive: false})

		var checkSeq atomic.Int32
		modStub.onPrompt = func(sessionID string) {
			n := checkSeq.Add(1)
			if n == 1 {
				// First same-scope attempt (uA2, prov-b): simulate await timeout.
				modStub.markTimedOut(sessionID)
				return
			}
			// Second same-scope attempt (uA3, prov-b): async check finishes with nil (RPC error).
			modStub.complete(sessionID, nil)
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

		var a2Hits, a3Hits atomic.Int32
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"a1 down"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a2Hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("must-not-forward-a2")))
		}))
		defer a2.Close()
		a3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a3Hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("must-not-forward-a3")))
		}))
		defer a3.Close()

		uA1 := makeResponsesUpstream(861, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
		uA2 := makeResponsesUpstream(862, a2.URL+"/v1/messages", "a2", "prov-b", "", commontypes.ApiFormatMessages)
		uA3 := makeResponsesUpstream(863, a3.URL+"/v1/messages", "a3", "prov-b", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{
			BaseModel:         types.BaseModel{ID: "model-a"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
			Endpoint:          uA1.URL,
			Upstreams:         []commontypes.UpstreamConfig{uA1, uA2, uA3},
		}

		req := newTestMessagesRequest("model-a", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:        &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2, uA3}},
			BackendURL:         uA1.URL,
			ClientProtocol:     string(types.ProtocolMessages),
			RouteMode:          string(protocol.ModeNative),
			UpstreamProtocol:   string(types.ProtocolMessages),
			BalanceOK:          true,
			InputSafetyVerdict: types.InputSafetyVerdictPending,
		}

		ctx := types.WithModerationSessionID(context.Background(), primarySessionID)
		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, ctx)
		require.Zero(t, a2Hits.Load(), "uA2 must not receive prompt when async moderation times out")
		require.Zero(t, a3Hits.Load(), "uA3 must not receive prompt when async moderation returns nil")
		require.Equal(t, 2, policy.callCount(), "subsequent same-scope attempt uA3 must re-run moderation instead of reusing unfinished verdict")
		// Neither uA2 nor uA3 was forwarded; uA1's buffered 503 replays as Anthropic 529 overloaded_error.
		require.Equal(t, 529, rec.Code)
	})

	t.Run("moderation RPC error on first same-scope attempt is not cached and next same-scope attempt forwards only after explicit allow", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		var callNum atomic.Int32
		policy := &stubFallbackSensitivePolicy{
			verdict: func(_ context.Context, _ types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
				if callNum.Add(1) == 1 {
					return false, nil, errors.New("moderation rpc down")
				}
				return true, &rpc.CheckResult{IsSensitive: false}, nil
			},
		}
		tester.handler.sensitivePolicy = policy
		tester.handler.modComponent = nil

		var a2Hits, a3Hits atomic.Int32
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"a1 down"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a2Hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("must-not-forward-a2")))
		}))
		defer a2.Close()
		a3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a3Hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("allowed-after-recheck")))
		}))
		defer a3.Close()

		uA1 := makeResponsesUpstream(871, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
		uA2 := makeResponsesUpstream(872, a2.URL+"/v1/messages", "a2", "prov-b", "", commontypes.ApiFormatMessages)
		uA3 := makeResponsesUpstream(873, a3.URL+"/v1/messages", "a3", "prov-b", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{
			BaseModel:         types.BaseModel{ID: "model-a"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
			Endpoint:          uA1.URL,
			Upstreams:         []commontypes.UpstreamConfig{uA1, uA2, uA3},
		}

		req := newTestMessagesRequest("model-a", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:        &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2, uA3}},
			BackendURL:         uA1.URL,
			ClientProtocol:     string(types.ProtocolMessages),
			RouteMode:          string(protocol.ModeNative),
			UpstreamProtocol:   string(types.ProtocolMessages),
			BalanceOK:          true,
			InputSafetyVerdict: types.InputSafetyVerdictAllow,
		}

		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Zero(t, a2Hits.Load(), "uA2 must not receive prompt when moderation RPC errors")
		require.EqualValues(t, 1, a3Hits.Load(), "uA3 forwards only after explicit allow")
		require.Equal(t, 2, policy.callCount())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "allowed-after-recheck")
	})

	t.Run("primary planner async check unavailable prevents forwarding and forces re-check on same-scope backup", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		modStub := newInterleavedAsyncModerationStub(t)
		const primarySessionID = "sess-msg-primary-timeout"
		modStub.register(primarySessionID)
		modStub.markTimedOut(primarySessionID)

		policy := &stubFallbackSensitivePolicy{
			verdict: func(_ context.Context, _ types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
				return true, &rpc.CheckResult{IsSensitive: false}, nil
			},
		}
		tester.handler.sensitivePolicy = policy
		tester.handler.modComponent = modStub

		var a1Hits, a2Hits atomic.Int32
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a1Hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("must-not-forward-a1")))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a2Hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("a2-after-explicit-allow")))
		}))
		defer a2.Close()

		uA1 := makeResponsesUpstream(881, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
		uA2 := makeResponsesUpstream(882, a2.URL+"/v1/messages", "a2", "prov-a", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{
			BaseModel:         types.BaseModel{ID: "model-a"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
			Endpoint:          uA1.URL,
			Upstreams:         []commontypes.UpstreamConfig{uA1, uA2},
		}

		req := newTestMessagesRequest("model-a", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:        &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2}},
			BackendURL:         uA1.URL,
			ClientProtocol:     string(types.ProtocolMessages),
			RouteMode:          string(protocol.ModeNative),
			UpstreamProtocol:   string(types.ProtocolMessages),
			BalanceOK:          true,
			InputSafetyVerdict: types.InputSafetyVerdictPending,
		}

		ctx := types.WithModerationSessionID(context.Background(), primarySessionID)
		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, ctx)
		require.Zero(t, a1Hits.Load(), "uA1 must not forward when planner async verdict timed out")
		require.EqualValues(t, 1, a2Hits.Load(), "uA2 forwards only after explicit re-check allow")
		require.Equal(t, 1, policy.callCount(), "same-scope backup uA2 must re-check moderation instead of reusing timed-out primary verdict")
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "a2-after-explicit-allow")
	})
}

type stubPlanModelResolver struct {
	target *types.ModelTarget
}

func (s *stubPlanModelResolver) ResolveModelTarget(_ context.Context, _, _ string, _ http.Header, _ plan.ResolveOptions) (*types.ModelTarget, error) {
	return s.target, nil
}

type stubPlanBalanceChecker struct{}

func (s *stubPlanBalanceChecker) CheckBalance(_ context.Context, _ string, _ *types.Model) error {
	return nil
}

func TestMessagesFallback_PlannerSyncSafetyErrorReChecksBeforeForwarding(t *testing.T) {
	t.Run("planner sync moderation error never forwards to primary when re-check also fails", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		policy := &stubFallbackSensitivePolicy{
			verdict: func(_ context.Context, _ types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
				return false, nil, errors.New("moderation sync rpc unavailable")
			},
		}
		tester.handler.sensitivePolicy = policy
		tester.handler.modComponent = nil

		var a1Hits atomic.Int32
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a1Hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("must-not-forward-a1")))
		}))
		defer a1.Close()

		uA1 := makeResponsesUpstream(891, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{
			BaseModel:         types.BaseModel{ID: "model-a"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
			Endpoint:          uA1.URL,
			Upstreams:         []commontypes.UpstreamConfig{uA1},
		}

		req := newTestMessagesRequest("model-a", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}

		planner := plan.NewPlanner(plan.PlannerDeps{
			ModelResolver: &stubPlanModelResolver{
				target: &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName},
			},
			BalanceChecker: &stubPlanBalanceChecker{},
			ContentSafety:  &contentSafetyAdapter{handler: tester.handler},
		})
		gin.SetMode(gin.TestMode)
		planRec := httptest.NewRecorder()
		planCtx, _ := gin.CreateTestContext(planRec)
		planCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		p, err := planner.Plan(planCtx, meta)
		require.NoError(t, err)
		require.Nil(t, p.Safety)
		require.Equal(t, types.InputSafetyVerdictUnavailable, p.InputSafetyVerdict)

		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.Zero(t, a1Hits.Load(), "primary target must not receive prompt after planner sync moderation error")
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Equal(t, 2, policy.callCount(), "expected 1 planner check + 1 execution re-check on primary")
	})

	t.Run("planner sync moderation error forwards to primary only after explicit allow on re-check", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		var calls atomic.Int32
		policy := &stubFallbackSensitivePolicy{
			verdict: func(_ context.Context, _ types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
				if calls.Add(1) == 1 {
					return false, nil, errors.New("transient planner moderation error")
				}
				return true, &rpc.CheckResult{IsSensitive: false}, nil
			},
		}
		tester.handler.sensitivePolicy = policy
		tester.handler.modComponent = nil

		var a1Hits atomic.Int32
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a1Hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("primary-allowed-after-recheck")))
		}))
		defer a1.Close()

		uA1 := makeResponsesUpstream(892, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{
			BaseModel:         types.BaseModel{ID: "model-a"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
			Endpoint:          uA1.URL,
			Upstreams:         []commontypes.UpstreamConfig{uA1},
		}

		req := newTestMessagesRequest("model-a", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}

		planner := plan.NewPlanner(plan.PlannerDeps{
			ModelResolver: &stubPlanModelResolver{
				target: &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName},
			},
			BalanceChecker: &stubPlanBalanceChecker{},
			ContentSafety:  &contentSafetyAdapter{handler: tester.handler},
		})
		gin.SetMode(gin.TestMode)
		planRec := httptest.NewRecorder()
		planCtx, _ := gin.CreateTestContext(planRec)
		planCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		p, err := planner.Plan(planCtx, meta)
		require.NoError(t, err)
		require.Equal(t, types.InputSafetyVerdictUnavailable, p.InputSafetyVerdict)

		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.EqualValues(t, 1, a1Hits.Load())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "primary-allowed-after-recheck")
		require.Equal(t, 2, policy.callCount(), "expected 1 failed planner check + 1 passing execution re-check")
	})

	t.Run("pending verdict without registered tracking entry returns unavailable and never forwards", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		modStub := newInterleavedAsyncModerationStub(t)
		// Deliberately do NOT register primarySessionID in modStub.
		const primarySessionID = "sess-msg-missing-pending"
		tester.handler.modComponent = modStub

		var a1Hits atomic.Int32
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a1Hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("must-not-forward-missing-pending")))
		}))
		defer a1.Close()

		uA1 := makeResponsesUpstream(893, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{
			BaseModel:         types.BaseModel{ID: "model-a"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
			Endpoint:          uA1.URL,
			Upstreams:         []commontypes.UpstreamConfig{uA1},
		}

		req := newTestMessagesRequest("model-a", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}
		p := &types.RequestPlan{
			ModelTarget:        &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName},
			BackendURL:         uA1.URL,
			ClientProtocol:     string(types.ProtocolMessages),
			RouteMode:          string(protocol.ModeNative),
			UpstreamProtocol:   string(types.ProtocolMessages),
			BalanceOK:          true,
			InputSafetyVerdict: types.InputSafetyVerdictPending,
		}

		ctx := types.WithModerationSessionID(context.Background(), primarySessionID)
		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, ctx)
		require.Zero(t, a1Hits.Load(), "missing pending tracking entry must not be treated as allow")
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})
}

func TestMessagesFallback_NilAndSkippedSafetyResultsNeverForwardOrCache(t *testing.T) {
	unverifiedCases := []struct {
		name   string
		result *rpc.CheckResult
	}{
		{name: "nil_result", result: nil},
		{name: "skipped_result", result: &rpc.CheckResult{IsSensitive: false, Skipped: true}},
	}

	for _, tc := range unverifiedCases {
		t.Run("primary path/"+tc.name+"/never forwards when unverified and re-checks same-scope backup", func(t *testing.T) {
			tester, _, _ := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil
			tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

			var calls atomic.Int32
			policy := &stubFallbackSensitivePolicy{
				verdict: func(_ context.Context, _ types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
					n := calls.Add(1)
					if n <= 2 {
						// Call 1: planner check on primary.
						// Call 2: primary execution re-check.
						return true, tc.result, nil
					}
					// Call 3: same-scope backup re-check returns explicit allow.
					return true, &rpc.CheckResult{IsSensitive: false}, nil
				},
			}
			tester.handler.sensitivePolicy = policy
			tester.handler.modComponent = nil

			var a1Hits, a2Hits atomic.Int32
			a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				a1Hits.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(messagesNativeOKJSON("must-not-forward-a1")))
			}))
			defer a1.Close()
			a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				a2Hits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(messagesNativeOKJSON("a2-allowed-after-unverified-primary")))
			}))
			defer a2.Close()

			uA1 := makeResponsesUpstream(901, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
			uA2 := makeResponsesUpstream(902, a2.URL+"/v1/messages", "a2", "prov-a", "", commontypes.ApiFormatMessages)
			modelA := &types.Model{
				BaseModel:         types.BaseModel{ID: "model-a"},
				ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
				Endpoint:          uA1.URL,
				Upstreams:         []commontypes.UpstreamConfig{uA1, uA2},
			}

			req := newTestMessagesRequest("model-a", false)
			meta := &types.RequestMetadata{
				Protocol:   string(types.ProtocolMessages),
				Task:       "messages",
				Model:      "model-a",
				TenantID:   "testuuid",
				UserID:     "testuser",
				ParsedBody: req,
			}

			planner := plan.NewPlanner(plan.PlannerDeps{
				ModelResolver: &stubPlanModelResolver{
					target: &types.ModelTarget{
						Model:          modelA,
						Upstream:       uA1,
						Target:         uA1.URL,
						ModelName:      uA1.ModelName,
						AttemptTargets: []commontypes.UpstreamConfig{uA2},
					},
				},
				BalanceChecker: &stubPlanBalanceChecker{},
				ContentSafety:  &contentSafetyAdapter{handler: tester.handler},
			})
			gin.SetMode(gin.TestMode)
			planRec := httptest.NewRecorder()
			planCtx, _ := gin.CreateTestContext(planRec)
			planCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

			p, err := planner.Plan(planCtx, meta)
			require.NoError(t, err)
			require.Nil(t, p.Safety)
			require.Equal(t, types.InputSafetyVerdictUnavailable, p.InputSafetyVerdict)

			rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
			require.Zero(t, a1Hits.Load(), "primary target must not forward on %s", tc.name)
			require.EqualValues(t, 1, a2Hits.Load(), "same-scope backup forwards only after explicit allow")
			require.Equal(t, 3, policy.callCount(), "expected 1 planner + 1 primary re-check + 1 same-scope backup re-check")
			require.Equal(t, http.StatusOK, rec.Code)
			require.Contains(t, rec.Body.String(), "a2-allowed-after-unverified-primary")
		})

		t.Run("primary path/"+tc.name+"/returns 503 with zero upstream hits when all checks stay unverified", func(t *testing.T) {
			tester, _, _ := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil
			tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

			policy := &stubFallbackSensitivePolicy{
				verdict: func(_ context.Context, _ types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
					return true, tc.result, nil
				},
			}
			tester.handler.sensitivePolicy = policy
			tester.handler.modComponent = nil

			var a1Hits atomic.Int32
			a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				a1Hits.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(messagesNativeOKJSON("must-not-forward")))
			}))
			defer a1.Close()

			uA1 := makeResponsesUpstream(903, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
			modelA := &types.Model{
				BaseModel:         types.BaseModel{ID: "model-a"},
				ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
				Endpoint:          uA1.URL,
				Upstreams:         []commontypes.UpstreamConfig{uA1},
			}

			req := newTestMessagesRequest("model-a", false)
			meta := &types.RequestMetadata{
				Protocol:   string(types.ProtocolMessages),
				Task:       "messages",
				Model:      "model-a",
				TenantID:   "testuuid",
				UserID:     "testuser",
				ParsedBody: req,
			}

			planner := plan.NewPlanner(plan.PlannerDeps{
				ModelResolver: &stubPlanModelResolver{
					target: &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName},
				},
				BalanceChecker: &stubPlanBalanceChecker{},
				ContentSafety:  &contentSafetyAdapter{handler: tester.handler},
			})
			gin.SetMode(gin.TestMode)
			planRec := httptest.NewRecorder()
			planCtx, _ := gin.CreateTestContext(planRec)
			planCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

			p, err := planner.Plan(planCtx, meta)
			require.NoError(t, err)
			require.Equal(t, types.InputSafetyVerdictUnavailable, p.InputSafetyVerdict)

			rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
			require.Zero(t, a1Hits.Load())
			require.Equal(t, http.StatusServiceUnavailable, rec.Code)
			require.Equal(t, 2, policy.callCount())
		})

		t.Run("fallback path/"+tc.name+"/never forwards or caches across same-scope fallback retries", func(t *testing.T) {
			tester, _, _ := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil
			tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

			var calls atomic.Int32
			policy := &stubFallbackSensitivePolicy{
				verdict: func(_ context.Context, _ types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
					if calls.Add(1) == 1 {
						// uA2 (prov-b): nil or skipped result must not forward or cache.
						return true, tc.result, nil
					}
					// uA3 (same scope prov-b): explicit allow forwards.
					return true, &rpc.CheckResult{IsSensitive: false}, nil
				},
			}
			tester.handler.sensitivePolicy = policy
			tester.handler.modComponent = nil

			var a2Hits, a3Hits atomic.Int32
			a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"a1 down"}}`))
			}))
			defer a1.Close()
			a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				a2Hits.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(messagesNativeOKJSON("must-not-forward-a2")))
			}))
			defer a2.Close()
			a3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				a3Hits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(messagesNativeOKJSON("a3-allowed-after-unverified-a2")))
			}))
			defer a3.Close()

			uA1 := makeResponsesUpstream(904, a1.URL+"/v1/messages", "a1", "prov-a", "", commontypes.ApiFormatMessages)
			uA2 := makeResponsesUpstream(905, a2.URL+"/v1/messages", "a2", "prov-b", "", commontypes.ApiFormatMessages)
			uA3 := makeResponsesUpstream(906, a3.URL+"/v1/messages", "a3", "prov-b", "", commontypes.ApiFormatMessages)
			modelA := &types.Model{
				BaseModel:         types.BaseModel{ID: "model-a"},
				ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
				Endpoint:          uA1.URL,
				Upstreams:         []commontypes.UpstreamConfig{uA1, uA2, uA3},
			}

			req := newTestMessagesRequest("model-a", false)
			meta := &types.RequestMetadata{
				Protocol:   string(types.ProtocolMessages),
				Task:       "messages",
				Model:      "model-a",
				TenantID:   "testuuid",
				UserID:     "testuser",
				ParsedBody: req,
			}
			p := &types.RequestPlan{
				ModelTarget:        &types.ModelTarget{Model: modelA, Upstream: uA1, Target: uA1.URL, ModelName: uA1.ModelName, AttemptTargets: []commontypes.UpstreamConfig{uA2, uA3}},
				BackendURL:         uA1.URL,
				ClientProtocol:     string(types.ProtocolMessages),
				RouteMode:          string(protocol.ModeNative),
				UpstreamProtocol:   string(types.ProtocolMessages),
				BalanceOK:          true,
				InputSafetyVerdict: types.InputSafetyVerdictAllow,
			}

			rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
			require.Zero(t, a2Hits.Load(), "uA2 must not forward on %s", tc.name)
			require.EqualValues(t, 1, a3Hits.Load(), "uA3 forwards only after explicit allow")
			require.Equal(t, 2, policy.callCount(), "same-scope retry uA3 must re-run moderation")
			require.Equal(t, http.StatusOK, rec.Code)
			require.Contains(t, rec.Body.String(), "a3-allowed-after-unverified-a2")
		})
	}

	t.Run("policy explicit exemption (not_required) is grounded and cached on primary and fallback", func(t *testing.T) {
		tester, _, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		tester.mocks.openAIComp.EXPECT().RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		policy := &stubFallbackSensitivePolicy{
			verdict: func(_ context.Context, _ types.SensitiveCheckRequest) (bool, *rpc.CheckResult, error) {
				// Explicit policy exemption (e.g., whitelist match): shouldCheck=false.
				return false, nil, nil
			},
		}
		tester.handler.sensitivePolicy = policy
		tester.handler.modComponent = nil

		var a1Hits, a2Hits, a3Hits atomic.Int32
		a1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a1Hits.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"a1 down"}}`))
		}))
		defer a1.Close()
		a2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a2Hits.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"a2 down"}}`))
		}))
		defer a2.Close()
		a3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a3Hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(messagesNativeOKJSON("exempt-fallback-ok")))
		}))
		defer a3.Close()

		uA1 := makeResponsesUpstream(907, a1.URL+"/v1/messages", "a1", "prov-exempt-a", "", commontypes.ApiFormatMessages)
		uA2 := makeResponsesUpstream(908, a2.URL+"/v1/messages", "a2", "prov-exempt-b", "", commontypes.ApiFormatMessages)
		uA3 := makeResponsesUpstream(909, a3.URL+"/v1/messages", "a3", "prov-exempt-b", "", commontypes.ApiFormatMessages)
		modelA := &types.Model{
			BaseModel:         types.BaseModel{ID: "model-a"},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: true},
			Endpoint:          uA1.URL,
			Upstreams:         []commontypes.UpstreamConfig{uA1, uA2, uA3},
		}

		req := newTestMessagesRequest("model-a", false)
		meta := &types.RequestMetadata{
			Protocol:   string(types.ProtocolMessages),
			Task:       "messages",
			Model:      "model-a",
			TenantID:   "testuuid",
			UserID:     "testuser",
			ParsedBody: req,
		}

		planner := plan.NewPlanner(plan.PlannerDeps{
			ModelResolver: &stubPlanModelResolver{
				target: &types.ModelTarget{
					Model:          modelA,
					Upstream:       uA1,
					Target:         uA1.URL,
					ModelName:      uA1.ModelName,
					AttemptTargets: []commontypes.UpstreamConfig{uA2, uA3},
				},
			},
			BalanceChecker: &stubPlanBalanceChecker{},
			ContentSafety:  &contentSafetyAdapter{handler: tester.handler},
		})
		gin.SetMode(gin.TestMode)
		planRec := httptest.NewRecorder()
		planCtx, _ := gin.CreateTestContext(planRec)
		planCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		p, err := planner.Plan(planCtx, meta)
		require.NoError(t, err)
		require.Equal(t, types.InputSafetyVerdictNotRequired, p.InputSafetyVerdict)

		rec := runMessagesExecute(t, tester.handler, req, meta, p, nil, context.Background())
		require.EqualValues(t, 1, a1Hits.Load())
		require.EqualValues(t, 1, a2Hits.Load())
		require.EqualValues(t, 1, a3Hits.Load())
		// Call 1: planner check for prov-exempt-a (cached for uA1).
		// Call 2: fallback check for prov-exempt-b (cached and reused for uA3).
		require.Equal(t, 2, policy.callCount())
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "exempt-fallback-ok")
	})
}
