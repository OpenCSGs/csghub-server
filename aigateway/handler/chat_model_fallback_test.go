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
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/common/errorx"
	commontypes "opencsg.com/csghub-server/common/types"
)

type recordingTokenPlanQuotaChecker struct {
	requests []commontypes.TokenPlanQuotaReq
	err      error
}

func (c *recordingTokenPlanQuotaChecker) CheckTokenPlanQuota(_ context.Context, req commontypes.TokenPlanQuotaReq) error {
	c.requests = append(c.requests, req)
	return c.err
}

// autoRoutePlan is the plan a request that asked for the virtual model
// carries once the plan phase has run: the balance check was made and
// passed for the primary model.
func autoRoutePlan(alternates ...types.AutoRouteCandidate) *types.RequestPlan {
	return &types.RequestPlan{
		BalanceOK: true,
		AutoRoute: &types.AutoRouteDecision{
			ModelID:    "first-model",
			Alternates: alternates,
		},
	}
}

func TestShouldRetryChatAttemptWithAnotherModel(t *testing.T) {
	// A 400 says the request does not suit this model, which another model
	// may still accept; the upstream-level predicate deliberately refuses it.
	assert.True(t, shouldRetryChatAttemptWithAnotherModel(http.StatusBadRequest, false))
	assert.False(t, shouldRetryChatAttempt(http.StatusBadRequest, false))

	assert.True(t, shouldRetryChatAttemptWithAnotherModel(http.StatusServiceUnavailable, false))
	assert.False(t, shouldRetryChatAttemptWithAnotherModel(http.StatusOK, false))
	assert.False(t, shouldRetryChatAttemptWithAnotherModel(499, false),
		"a client-closed connection has nobody left to serve")
	assert.False(t, shouldRetryChatAttemptWithAnotherModel(http.StatusBadRequest, true),
		"a response already streaming cannot be replaced")
}

func TestChatRetryResponseWriterBuffersClientErrorWhileAModelRemains(t *testing.T) {
	downstream := newTestCommonResponseWriter()
	w := newChatRetryResponseWriterWithClientErrors(downstream, true)

	w.WriteHeader(http.StatusBadRequest)
	_, err := w.Write([]byte(`{"error":"max_tokens"}`))
	require.NoError(t, err)

	assert.Equal(t, 0, downstream.statusCode, "the failure must not reach the client yet")
	assert.Empty(t, downstream.body.String())

	require.NoError(t, w.ReplayBufferedResponse())
	assert.Equal(t, http.StatusBadRequest, downstream.statusCode)
	assert.Equal(t, `{"error":"max_tokens"}`, downstream.body.String())
}

func TestChatRetryResponseWriterCommitsClientErrorWithoutAlternates(t *testing.T) {
	downstream := newTestCommonResponseWriter()
	w := newChatRetryResponseWriterWithClientErrors(downstream, false)

	w.WriteHeader(http.StatusBadRequest)
	_, err := w.Write([]byte(`{"error":"max_tokens"}`))
	require.NoError(t, err)

	assert.Equal(t, http.StatusBadRequest, downstream.statusCode,
		"without another model the failure is the answer and goes straight out")
	assert.Equal(t, `{"error":"max_tokens"}`, downstream.body.String())
}

func TestTakeAutoRouteAlternateDrainsInRankOrder(t *testing.T) {
	p := autoRoutePlan(
		types.AutoRouteCandidate{ModelID: "second-model", Rank: 2},
		types.AutoRouteCandidate{ModelID: "third-model", Rank: 3},
	)

	assert.Equal(t, 2, p.AutoRouteAlternatesRemaining())
	assert.Equal(t, "second-model", p.TakeAutoRouteAlternate().ModelID)
	assert.Equal(t, "third-model", p.TakeAutoRouteAlternate().ModelID)
	assert.Nil(t, p.TakeAutoRouteAlternate())
	assert.Equal(t, 0, p.AutoRouteAlternatesRemaining())
}

func TestAutoRouteAlternatesRemainingIsZeroForADirectRequest(t *testing.T) {
	assert.Equal(t, 0, (*types.RequestPlan)(nil).AutoRouteAlternatesRemaining())
	assert.Equal(t, 0, (&types.RequestPlan{}).AutoRouteAlternatesRemaining())
	assert.Nil(t, (&types.RequestPlan{}).TakeAutoRouteAlternate())
}

// chatModelFallbackTarget builds a resolved target pointing at one upstream
// with no same-model fallbacks, so only model-level fallback can rescue it.
func chatModelFallbackTarget(modelID, url string) *resolvedModelTarget {
	return &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: modelID},
			Endpoint:  url,
			Upstreams: []commontypes.UpstreamConfig{{URL: url, Enabled: true, ModelName: modelID}},
		},
		Upstream:       commontypes.UpstreamConfig{URL: url, Enabled: true, ModelName: modelID},
		ModelName:      modelID,
		Target:         url,
		AttemptTargets: nil,
	}
}

func TestFinishOrTryAnotherModel_ServesTheNextRankedModelAfterA400(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	quotaChecker := &recordingTokenPlanQuotaChecker{}
	tester.handler.tokenPlanQuotaChecker = quotaChecker

	secondUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`{"choices":[{"message":{"content":"served by the second model"}}]}`))
		require.NoError(t, err)
	}))
	defer secondUpstream.Close()
	secondURL := secondUpstream.URL + "/v1/chat/completions"

	tester.mocks.openAIComp.EXPECT().
		GetModelByID(mock.Anything, &types.GetModelByIDReq{Caller: &commontypes.GatewayWhitelistCaller{NsUUID: "testuuid"}, ModelID: "second-model"}).
		Return(chatModelFallbackTarget("second-model", secondURL).Model, nil)
	tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.MatchedBy(func(m *types.Model) bool { return m.ID == "second-model" })).Return(nil)
	// The alternate model brings its own upstream, so the attempt acquires a
	// lease for it; nil means the upstream has no capacity policy.
	tester.mocks.openAIComp.EXPECT().
		AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(nil).Maybe()

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		bytes.NewReader([]byte(`{"model":"auto","messages":[]}`)))

	downstream := newTestCommonResponseWriter()
	// The first model answered 400, buffered because an alternate remains.
	failed := newChatRetryResponseWriterWithClientErrors(downstream, true)
	failed.WriteHeader(http.StatusBadRequest)
	_, err := failed.Write([]byte(`{"error":{"message":"Range of max_tokens should be [1, 65536]"}}`))
	require.NoError(t, err)

	p := autoRoutePlan(types.AutoRouteCandidate{ModelID: "second-model", Rank: 2})
	modelTarget := chatModelFallbackTarget("first-model", "https://first.example.com/v1/chat/completions")
	chatCtx := &chatContext{responseWriter: downstream}
	chatReq := &types.ChatCompletionRequest{Model: "first-model"}

	final := tester.handler.finishOrTryAnotherModel(c, chatCtx, modelTarget, chatReq, failed, "testuser", p, types.ProtocolChat)

	require.NotNil(t, final)
	assert.Equal(t, http.StatusOK, final.StatusCode())
	assert.Equal(t, http.StatusOK, downstream.statusCode,
		"the client must receive the second model's answer, not the first model's 400")
	assert.Contains(t, downstream.body.String(), "served by the second model")
	assert.NotContains(t, downstream.body.String(), "max_tokens",
		"the replaced failure must never reach the client")
	assert.Equal(t, "second-model", modelTarget.Model.ID,
		"billing reads the model target afterwards, so it must name the model that served the turn")
	assert.Equal(t, 0, p.AutoRouteAlternatesRemaining())
	assert.Equal(t, []commontypes.TokenPlanQuotaReq{{NsUUID: "testuuid", ModelID: "second-model"}}, quotaChecker.requests)
}

func TestFinishOrTryAnotherModel_SkipsAnAlternateWithExhaustedTokenPlanQuota(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	quotaChecker := &recordingTokenPlanQuotaChecker{err: &types.TokenPlanQuotaExceededError{
		ModelID: "second-model", UsedTokens: 120, QuotaTokens: 100,
	}}
	tester.handler.tokenPlanQuotaChecker = quotaChecker
	tester.mocks.openAIComp.EXPECT().
		GetModelByID(mock.Anything, &types.GetModelByIDReq{Caller: &commontypes.GatewayWhitelistCaller{NsUUID: "testuuid"}, ModelID: "second-model"}).
		Return(chatModelFallbackTarget("second-model", "https://second.example.com/v1/chat/completions").Model, nil)
	tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil)

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		bytes.NewReader([]byte(`{"model":"auto","messages":[]}`)))
	downstream := newTestCommonResponseWriter()
	failed := newChatRetryResponseWriterWithClientErrors(downstream, true)
	failed.WriteHeader(http.StatusBadRequest)
	_, err := failed.Write([]byte(`{"error":"first model failed"}`))
	require.NoError(t, err)

	p := autoRoutePlan(types.AutoRouteCandidate{ModelID: "second-model", Rank: 2})
	modelTarget := chatModelFallbackTarget("first-model", "https://first.example.com/v1/chat/completions")
	chatReq := &types.ChatCompletionRequest{Model: "first-model"}
	final := tester.handler.finishOrTryAnotherModel(c, &chatContext{responseWriter: downstream},
		modelTarget, chatReq, failed, "testuser", p, types.ProtocolChat)

	require.NotNil(t, final)
	assert.Equal(t, http.StatusBadRequest, downstream.statusCode)
	assert.Equal(t, `{"error":"first model failed"}`, downstream.body.String())
	assert.Equal(t, "first-model", modelTarget.Model.ID)
	assert.Equal(t, "first-model", chatReq.Model)
	assert.Equal(t, []commontypes.TokenPlanQuotaReq{{NsUUID: "testuuid", ModelID: "second-model"}}, quotaChecker.requests)
}

func TestApplyChatAlternateModelRejectsInsufficientBalance(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, mock.Anything).
		Return(chatModelFallbackTarget("second-model", "https://second.example.com/v1/chat/completions").Model, nil)
	tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.MatchedBy(func(m *types.Model) bool { return m.ID == "second-model" })).Return(errorx.ErrInsufficientBalance)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	err := tester.handler.applyChatAlternateModel(c, &chatContext{}, chatModelFallbackTarget("first-model", "https://first.example.com/v1/chat/completions"), &types.ChatCompletionRequest{}, "second-model", autoRoutePlan(), types.ProtocolChat)
	assert.ErrorIs(t, err, errorx.ErrInsufficientBalance)
}

func TestFinishOrTryAnotherModel_ReplaysTheFailureWhenNoModelRemains(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		bytes.NewReader([]byte(`{"model":"auto","messages":[]}`)))

	downstream := newTestCommonResponseWriter()
	failed := newChatRetryResponseWriterWithClientErrors(downstream, true)
	failed.WriteHeader(http.StatusBadRequest)
	_, err := failed.Write([]byte(`{"error":"no model left"}`))
	require.NoError(t, err)

	p := autoRoutePlan()
	modelTarget := chatModelFallbackTarget("first-model", "https://first.example.com/v1/chat/completions")

	final := tester.handler.finishOrTryAnotherModel(c, &chatContext{responseWriter: downstream},
		modelTarget, &types.ChatCompletionRequest{Model: "first-model"}, failed, "testuser", p, types.ProtocolChat)

	require.NotNil(t, final)
	assert.Equal(t, http.StatusBadRequest, downstream.statusCode)
	assert.Equal(t, `{"error":"no model left"}`, downstream.body.String())
}

func TestFinishOrTryAnotherModel_LeavesASuccessfulResponseAlone(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		bytes.NewReader([]byte(`{"model":"auto","messages":[]}`)))

	downstream := newTestCommonResponseWriter()
	ok := newChatRetryResponseWriterWithClientErrors(downstream, true)
	ok.WriteHeader(http.StatusOK)
	_, err := ok.Write([]byte(`{"choices":[]}`))
	require.NoError(t, err)

	p := autoRoutePlan(types.AutoRouteCandidate{ModelID: "second-model", Rank: 2})
	modelTarget := chatModelFallbackTarget("first-model", "https://first.example.com/v1/chat/completions")

	final := tester.handler.finishOrTryAnotherModel(c, &chatContext{responseWriter: downstream},
		modelTarget, &types.ChatCompletionRequest{Model: "first-model"}, ok, "testuser", p, types.ProtocolChat)

	require.NotNil(t, final)
	assert.Equal(t, http.StatusOK, downstream.statusCode)
	assert.Equal(t, "first-model", modelTarget.Model.ID, "a successful model must not be switched away from")
	assert.Equal(t, 1, p.AutoRouteAlternatesRemaining(), "an unused alternate must not be consumed")
}

// chatEchoUpstream records the body one attempt forwarded, so a test can
// assert on what the upstream would have received.
func chatEchoUpstream(t *testing.T, received *string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		*received = string(body)
		w.WriteHeader(http.StatusOK)
		_, err = w.Write([]byte(`{"choices":[]}`))
		require.NoError(t, err)
	}))
}

func forwardedMaxTokens(t *testing.T, body string) (int, bool) {
	t.Helper()
	var payload struct {
		MaxTokens *int `json:"max_tokens"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &payload))
	if payload.MaxTokens == nil {
		return 0, false
	}
	return *payload.MaxTokens, true
}

func TestExecuteChatProxyAttempt_CapsMaxTokensForAnAutomaticallyRoutedRequest(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	tester.mocks.openAIComp.EXPECT().
		AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(nil).Maybe()

	var received string
	upstream := chatEchoUpstream(t, &received)
	defer upstream.Close()

	raw := `{"model":"auto","messages":[{"role":"user","content":"hi"}],"max_tokens":131072}`
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(raw)))
	chatReq := &types.ChatCompletionRequest{Model: "qwen3.6-plus", ClientModel: "auto", MaxTokens: 131072}
	chatReq.RawBody = json.RawMessage(raw)

	modelTarget := chatModelFallbackTarget("qwen3.6-plus", upstream.URL+"/v1/chat/completions")
	p := autoRoutePlan()

	_, err := tester.handler.executeChatProxyAttempt(c, newTestCommonResponseWriter(), modelTarget, chatReq, p)

	require.NoError(t, err)
	maxTokens, ok := forwardedMaxTokens(t, received)
	require.True(t, ok, "max_tokens must still be present")
	assert.Equal(t, 65536, maxTokens, "a caller that did not choose its model cannot size this field")
}

func TestExecuteChatProxyAttempt_LeavesMaxTokensAloneForADirectlyNamedModel(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	tester.mocks.openAIComp.EXPECT().
		AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(nil).Maybe()

	var received string
	upstream := chatEchoUpstream(t, &received)
	defer upstream.Close()

	raw := `{"model":"qwen3.6-plus","messages":[{"role":"user","content":"hi"}],"max_tokens":131072}`
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(raw)))
	chatReq := &types.ChatCompletionRequest{Model: "qwen3.6-plus", ClientModel: "qwen3.6-plus", MaxTokens: 131072}
	chatReq.RawBody = json.RawMessage(raw)

	modelTarget := chatModelFallbackTarget("qwen3.6-plus", upstream.URL+"/v1/chat/completions")

	// No AutoRoute on the plan: the caller named this model itself.
	_, err := tester.handler.executeChatProxyAttempt(c, newTestCommonResponseWriter(), modelTarget, chatReq, &types.RequestPlan{})

	require.NoError(t, err)
	maxTokens, ok := forwardedMaxTokens(t, received)
	require.True(t, ok)
	assert.Equal(t, 131072, maxTokens, "a caller that chose its own model keeps the field it sent")
}

func TestChatAlternateSatisfiesPlanGates(t *testing.T) {
	primary := chatModelFallbackTarget("first-model", "https://first.example.com/v1/chat/completions")
	primary.Upstream.Provider = "deepseek-ai"

	alternateWith := func(mutate func(*resolvedModelTarget)) *resolvedModelTarget {
		alternate := chatModelFallbackTarget("second-model", "https://second.example.com/v1/chat/completions")
		alternate.Upstream.Provider = "deepseek-ai"
		mutate(alternate)
		return alternate
	}

	t.Run("accepts a model covered by the decisions already made", func(t *testing.T) {
		err := chatAlternateSatisfiesPlanGates(alternateWith(func(*resolvedModelTarget) {}), primary, autoRoutePlan())
		assert.NoError(t, err)
	})

	t.Run("refuses a model needing a balance check the request never made", func(t *testing.T) {
		// The primary skipped the balance check, so the request holds no
		// balance decision to extend to a model that needs one.
		p := autoRoutePlan()
		p.BalanceOK = false

		err := chatAlternateSatisfiesPlanGates(alternateWith(func(*resolvedModelTarget) {}), primary, p)

		assert.ErrorContains(t, err, "balance check")
	})

	t.Run("accepts a balance-exempt model without a balance decision", func(t *testing.T) {
		p := autoRoutePlan()
		p.BalanceOK = false
		alternate := alternateWith(func(a *resolvedModelTarget) {
			a.Model.Metadata = map[string]any{types.MetaTaskKey: []any{types.MetaTaskValGuard}}
		})

		assert.NoError(t, chatAlternateSatisfiesPlanGates(alternate, primary, p))
	})

	t.Run("refuses a checked model when the request enabled no checking", func(t *testing.T) {
		// The primary was not enrolled, so stream-time output moderation was
		// never switched on; serving an enrolled model under it would run
		// that model with no output check at all.
		alternate := alternateWith(func(a *resolvedModelTarget) { a.Model.NeedSensitiveCheck = true })

		err := chatAlternateSatisfiesPlanGates(alternate, primary, autoRoutePlan())

		assert.ErrorContains(t, err, "did not enable")
	})

	t.Run("refuses a checked model behind a different provider", func(t *testing.T) {
		// The content-safety whitelist is built from the serving provider,
		// so the verdict reached for the primary says nothing about this one.
		checkedPrimary := chatModelFallbackTarget("first-model", "https://first.example.com/v1/chat/completions")
		checkedPrimary.Upstream.Provider = "deepseek-ai"
		checkedPrimary.Model.NeedSensitiveCheck = true
		alternate := alternateWith(func(a *resolvedModelTarget) {
			a.Model.NeedSensitiveCheck = true
			a.Upstream.Provider = "aliyuncs"
		})

		err := chatAlternateSatisfiesPlanGates(alternate, checkedPrimary, autoRoutePlan())

		assert.ErrorContains(t, err, "content-safety check")
	})

	t.Run("accepts a checked model behind the same provider when the primary was checked too", func(t *testing.T) {
		checkedPrimary := chatModelFallbackTarget("first-model", "https://first.example.com/v1/chat/completions")
		checkedPrimary.Upstream.Provider = "deepseek-ai"
		checkedPrimary.Model.NeedSensitiveCheck = true
		alternate := alternateWith(func(a *resolvedModelTarget) { a.Model.NeedSensitiveCheck = true })

		assert.NoError(t, chatAlternateSatisfiesPlanGates(alternate, checkedPrimary, autoRoutePlan()))
	})
}

func TestChatAlternateBackendURLRecomputesProtocolRouting(t *testing.T) {
	// The plan's BackendURL belongs to the model it resolved, so the
	// alternate's own upstream has to be routed for this protocol afresh.
	alternate := chatModelFallbackTarget("second-model", "https://second.example.com/v1/chat/completions")

	backendURL, err := chatAlternateBackendURL(alternate, types.ProtocolChat)

	require.NoError(t, err)
	assert.Equal(t, "https://second.example.com/v1/chat/completions", backendURL)
}

func TestChatAlternateBackendURLDefaultsToChat(t *testing.T) {
	alternate := chatModelFallbackTarget("second-model", "https://second.example.com/v1/chat/completions")

	backendURL, err := chatAlternateBackendURL(alternate, "")

	require.NoError(t, err)
	assert.Equal(t, "https://second.example.com/v1/chat/completions", backendURL)
}

func TestRecordAutoRouteFallbackNamesTheServingModel(t *testing.T) {
	decision := &types.AutoRouteDecision{ModelID: "first-model", BenchmarkID: "first-bench", Rank: 1}
	ctx := types.WithAutoRouteDecision(context.Background(), decision)

	recordAutoRouteFallback(ctx, &types.AutoRouteCandidate{
		ModelID: "second-model", BenchmarkID: "second-bench", Rank: 2,
	})

	// The request-scoped decision follows the model selected for fallback.
	assert.Equal(t, "second-model", decision.ModelID)
	assert.Equal(t, "second-bench", decision.BenchmarkID)
	assert.Equal(t, 2, decision.Rank)
	assert.Equal(t, 1, decision.Fallbacks)
}

func TestRecordAutoRouteFallbackIsANoOpForADirectRequest(t *testing.T) {
	assert.NotPanics(t, func() {
		recordAutoRouteFallback(context.Background(), &types.AutoRouteCandidate{ModelID: "second-model"})
	})
}

func TestChatReasoningFallbackAfterUpstream503(t *testing.T) {
	for _, crossModel := range []bool{true, false} {
		name := "adapted responses"
		if crossModel {
			name = "next ranked model"
		}
		t.Run(name, func(t *testing.T) {
			tester, c, _ := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil
			tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/failed":
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"error":{"message":"unavailable"}}`))
				case "/v1/chat/completions":
					_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"fallback succeeded"}}]}`))
				default:
					t.Errorf("unexpected upstream path %s", r.URL.Path)
					w.WriteHeader(http.StatusBadGateway)
				}
			}))
			defer server.Close()
			primary := chatModelFallbackTarget("first-model", server.URL+"/failed")
			primary.Upstream.ID = 1
			healthy := commontypes.UpstreamConfig{ID: 3, Enabled: true, Weight: 1, ModelName: "healthy-model", URL: server.URL + "/v1/chat/completions", IsFullURL: true, SupportedEndpoints: map[commontypes.ApiFormat]string{"chat": server.URL + "/v1/chat/completions"}}
			clientProtocol := types.ProtocolResponses
			p := autoRoutePlan()
			if crossModel {
				clientProtocol = types.ProtocolChat
				p = autoRoutePlan(types.AutoRouteCandidate{ModelID: "second-model", Rank: 2})
				second := chatModelFallbackTarget("second-model", healthy.URL).Model
				second.Upstreams = []commontypes.UpstreamConfig{healthy}
				tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, mock.Anything).Return(second, nil)
				tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil)
			} else {
				responsesOnly := commontypes.UpstreamConfig{ID: 2, URL: server.URL + "/responses-only"}
				tester.handler.config.AIGateway.ChatMaxFallbackAttempts = 1
				primary.Model.Upstreams = []commontypes.UpstreamConfig{primary.Upstream, responsesOnly, healthy}
				primary.AttemptTargets = []commontypes.UpstreamConfig{responsesOnly}
			}
			p.ClientProtocol = string(clientProtocol)
			ctx := types.WithAutoRouteDecision(c.Request.Context(), &types.AutoRouteDecision{
				EligibleUpstreams: map[int64]bool{1: true, 2: true, 3: true},
				SupportsReasoningProtocol: func(id int64, wire string) bool {
					return (id == 2 && wire == "responses") || (id != 2 && wire == "chat")
				},
				RewriteReasoning: func(id int64, wire string, body []byte) ([]byte, error) {
					require.NotEqual(t, int64(2), id)
					require.Equal(t, "chat", wire)
					return body, nil
				},
			})
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
			downstream := newTestCommonResponseWriter()
			chatReq := &types.ChatCompletionRequest{Model: "first-model"}
			failed, err := tester.handler.executeChatProxyAttempt(c, downstream, primary, chatReq, p)
			require.NoError(t, err)
			require.Equal(t, http.StatusServiceUnavailable, failed.StatusCode())
			final, err := tester.handler.executeChatWithFallback(c, &chatContext{responseWriter: downstream}, primary, chatReq, failed, "testuser", "auto", p, clientProtocol)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, final.StatusCode())
			require.Contains(t, downstream.body.String(), "fallback succeeded")
			require.Equal(t, int64(3), primary.Upstream.ID)
		})
	}
}

func TestApplyChatAlternateModel_PropagatesPhase1CandidateFilter(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	incompat := commontypes.UpstreamConfig{ID: 10, URL: "https://incompat.example/v1/chat/completions", Enabled: true, ModelName: "bad-up", Priority: 10}
	compat := commontypes.UpstreamConfig{ID: 11, URL: "https://compat.example/v1/chat/completions", Enabled: true, ModelName: "good-up", Priority: 1}
	second := &types.Model{
		BaseModel: types.BaseModel{ID: "second-model"},
		Upstreams: []commontypes.UpstreamConfig{incompat, compat},
	}
	tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, mock.Anything).Return(second, nil).Once()
	tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil).Once()

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	p := autoRoutePlan()
	p.CandidateFilter = func(_ context.Context, _ types.Model, u commontypes.UpstreamConfig) error {
		if u.ID == 10 {
			return fmt.Errorf("unsupported_feature:chat_incompatible")
		}
		return nil
	}

	target := chatModelFallbackTarget("first-model", "https://first.example/v1/chat/completions")
	chatReq := &types.ChatCompletionRequest{Model: "first-model"}
	err := tester.handler.applyChatAlternateModel(c, &chatContext{}, target, chatReq, "second-model", p, types.ProtocolChat)
	require.NoError(t, err)
	require.Equal(t, int64(11), target.Upstream.ID, "higher-priority incompatible upstream must be excluded by Phase 1 CandidateFilter")
	require.Equal(t, "good-up", target.ModelName)
}

func TestChatFallback_NonAdmissionProxyErrorFallsBackToSameModelAndAlternate(t *testing.T) {
	t.Run("falls back to same-model upstream after primary proxy build error", func(t *testing.T) {
		tester, c, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		var authSeen string
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authSeen = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"recovered same-model"}}]}`))
		}))
		defer good.Close()

		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{}`)))
		c.Request.Header.Set("Authorization", "Bearer gateway-key")
		baseHeaders := c.Request.Header.Clone()

		primary := chatModelFallbackTarget("model-a", "://malformed-primary-url")
		primary.Upstream.ID = 1
		primary.Upstream.AuthHeader = `{"Authorization":"Bearer secret-primary"}`
		primary.Model.AuthHead = primary.Upstream.AuthHeader
		primary.AttemptTargets = []commontypes.UpstreamConfig{
			{ID: 2, URL: good.URL + "/v1/chat/completions", Enabled: true, ModelName: "model-a-backup"},
		}
		downstream := newTestCommonResponseWriter()
		chatCtx := &chatContext{responseWriter: downstream, baseHeaders: baseHeaders}
		chatReq := &types.ChatCompletionRequest{Model: "model-a"}
		p := &types.RequestPlan{ClientProtocol: string(types.ProtocolChat)}

		final, err := tester.handler.executeChatFallbackAfterPrimaryError(
			c, chatCtx, primary, chatReq, fmt.Errorf("invalid proxy url"), "testuser", "model-a", p, types.ProtocolChat,
		)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, final.StatusCode())
		require.Contains(t, downstream.body.String(), "recovered same-model")
		require.Equal(t, int64(2), primary.Upstream.ID)
		require.Empty(t, authSeen, "primary upstream auth header must not leak to unauthenticated fallback upstream")
	})

	t.Run("falls back to alternate model when primary proxy build error has no same-model targets", func(t *testing.T) {
		tester, c, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"recovered alternate"}}]}`))
		}))
		defer good.Close()

		second := chatModelFallbackTarget("model-b", good.URL+"/v1/chat/completions").Model
		second.Upstreams[0].ID = 20
		tester.mocks.openAIComp.EXPECT().GetModelByID(mock.Anything, mock.Anything).Return(second, nil).Once()
		tester.mocks.openAIComp.EXPECT().CheckBalance(mock.Anything, "testuuid", mock.Anything).Return(nil).Once()

		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{}`)))
		primary := chatModelFallbackTarget("model-a", "://malformed-primary-url")
		primary.Upstream.ID = 10
		downstream := newTestCommonResponseWriter()
		chatReq := &types.ChatCompletionRequest{Model: "model-a"}
		p := autoRoutePlan(types.AutoRouteCandidate{ModelID: "model-b", Rank: 2})
		p.ClientProtocol = string(types.ProtocolChat)

		final, err := tester.handler.executeChatFallbackAfterPrimaryError(
			c, &chatContext{responseWriter: downstream, baseHeaders: c.Request.Header.Clone()}, primary, chatReq, fmt.Errorf("invalid proxy url"), "testuser", "auto", p, types.ProtocolChat,
		)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, final.StatusCode())
		require.Contains(t, downstream.body.String(), "recovered alternate")
		require.Equal(t, "model-b", primary.Model.ID)
	})
}

func TestChatFallback_BoundAndCanceledRequestsNeverSwitch(t *testing.T) {
	t.Run("pinned request does not switch upstream or model", func(t *testing.T) {
		tester, c, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		var fallbackHits atomic.Int32
		fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fallbackHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer fallbackSrv.Close()

		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{}`)))
		downstream := newTestCommonResponseWriter()
		primary := chatModelFallbackTarget("model-a", "https://first.example/v1/chat/completions")
		primary.Upstream.ID = 1
		primary.AttemptTargets = []commontypes.UpstreamConfig{{ID: 2, URL: fallbackSrv.URL + "/v1/chat/completions", Enabled: true}}
		p := autoRoutePlan(types.AutoRouteCandidate{ModelID: "model-b", Rank: 2})
		p.AutoRoute.Pinned = true

		failed := newChatRetryResponseWriterWithOptions(downstream, retryBufferOptions{})
		failed.WriteHeader(http.StatusServiceUnavailable)
		_, _ = failed.Write([]byte(`{"error":"pinned down"}`))

		final, err := tester.handler.executeChatWithFallback(c, &chatContext{responseWriter: downstream}, primary, &types.ChatCompletionRequest{Model: "model-a"}, failed, "testuser", "auto", p, types.ProtocolChat)
		require.NoError(t, err)
		require.Equal(t, http.StatusServiceUnavailable, final.StatusCode())
		require.Zero(t, fallbackHits.Load())
		require.Equal(t, 1, p.AutoRouteAlternatesRemaining(), "pinned request must not consume alternates")
	})

	t.Run("canceled context stops switching", func(t *testing.T) {
		tester, c, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		var fallbackHits atomic.Int32
		fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fallbackHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer fallbackSrv.Close()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{}`))).WithContext(ctx)
		downstream := newTestCommonResponseWriter()
		primary := chatModelFallbackTarget("model-a", "https://first.example/v1/chat/completions")
		primary.Upstream.ID = 1
		primary.AttemptTargets = []commontypes.UpstreamConfig{{ID: 2, URL: fallbackSrv.URL + "/v1/chat/completions", Enabled: true}}
		p := autoRoutePlan(types.AutoRouteCandidate{ModelID: "model-b", Rank: 2})

		failed := newChatRetryResponseWriter(downstream)
		failed.WriteHeader(http.StatusServiceUnavailable)
		_, _ = failed.Write([]byte(`{"error":"canceled"}`))

		final, err := tester.handler.executeChatWithFallback(c, &chatContext{responseWriter: downstream}, primary, &types.ChatCompletionRequest{Model: "model-a"}, failed, "testuser", "auto", p, types.ProtocolChat)
		require.NoError(t, err)
		require.Equal(t, http.StatusServiceUnavailable, final.StatusCode())
		require.Zero(t, fallbackHits.Load())
		require.Equal(t, 1, p.AutoRouteAlternatesRemaining())
	})
}

func TestChatFallback_ReasoningRewriteErrorStopsImmediatelyAndCircuitNeutral(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	tester.mocks.openAIComp.EXPECT().AcquireCapacityAdmission(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	am := &recordingAvailabilityManager{}
	tester.handler.config.AIGateway.CircuitBreakerEnabled = true
	tester.handler.availabilityManager = am

	var backupHits atomic.Int32
	backupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer backupSrv.Close()

	decision := &types.AutoRouteDecision{
		ModelID: "model-a",
		RewriteReasoning: func(upstreamID int64, _ string, body []byte) ([]byte, error) {
			if upstreamID == 2 {
				return nil, &types.ReasoningRewriteError{Err: errors.New("missing reasoning profile")}
			}
			return body, nil
		},
	}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{}`))).
		WithContext(types.WithAutoRouteDecision(context.Background(), decision))
	downstream := newTestCommonResponseWriter()
	primary := chatModelFallbackTarget("model-a", "https://first.example/v1/chat/completions")
	primary.Upstream.ID = 1
	primary.AttemptTargets = []commontypes.UpstreamConfig{{ID: 2, URL: backupSrv.URL + "/v1/chat/completions", Enabled: true}}
	p := autoRoutePlan(types.AutoRouteCandidate{ModelID: "model-b", Rank: 2})

	failed := newChatRetryResponseWriter(downstream)
	failed.WriteHeader(http.StatusServiceUnavailable)
	_, _ = failed.Write([]byte(`{"error":"primary down"}`))

	_, err := tester.handler.executeChatWithFallback(c, &chatContext{responseWriter: downstream, baseHeaders: c.Request.Header.Clone()}, primary, &types.ChatCompletionRequest{Model: "model-a"}, failed, "testuser", "auto", p, types.ProtocolChat)
	require.Error(t, err)
	var rewriteErr *types.ReasoningRewriteError
	require.ErrorAs(t, err, &rewriteErr)
	require.Zero(t, backupHits.Load())
	require.Eventually(t, func() bool {
		return len(am.callsSnapshot()) == 1
	}, 2*time.Second, 10*time.Millisecond, "primary 503 should record one circuit failure")
	calls := am.callsSnapshot()
	require.Len(t, calls, 1, "ReasoningRewriteError on upstream 2 must stay circuit-neutral")
	require.Equal(t, int64(1), calls[0].upstreamID)
	require.False(t, calls[0].success)
	require.Equal(t, 1, p.AutoRouteAlternatesRemaining(), "must not fall back to alternates on ReasoningRewriteError")
}
