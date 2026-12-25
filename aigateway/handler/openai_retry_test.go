package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mocktoken "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/aigateway/token"
	llmtrace "opencsg.com/csghub-server/aigateway/component/trace"
	"opencsg.com/csghub-server/aigateway/token"
	commontypes "opencsg.com/csghub-server/common/types"

	"opencsg.com/csghub-server/aigateway/types"
)

type testCommonResponseWriter struct {
	headers    http.Header
	body       bytes.Buffer
	statusCode int
}

type testChatAttemptFailureReporter struct {
	mu     sync.Mutex
	doneCh chan struct{}
	events []ChatAttemptFailureEvent
}

type testGenerationRecorderWithMutex struct {
	mu         sync.Mutex
	doneCh     chan struct{}
	usage      *types.TokenUsage
	response   *types.GenerationResponse
	firstChunk *types.GenerationFirstChunk
	errorCode  string
	ended      bool
	events     []string
}

type testLLMTracerWithMutex struct {
	mu                sync.Mutex
	recorder          *testGenerationRecorderWithMutex
	embeddingRecorder *testEmbeddingRecorderWithMutex
	starts            []types.GenerationStart
	embeddingStarts   []types.EmbeddingStart
	streams           []bool
}

type testEmbeddingRecorderWithMutex struct {
	mu        sync.Mutex
	result    *types.EmbeddingResult
	errorCode string
	ended     bool
	events    []string
}

func (t *testLLMTracerWithMutex) StartGeneration(ctx context.Context, input types.GenerationStart) (context.Context, llmtrace.GenerationRecorder) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.starts = append(t.starts, input)
	t.streams = append(t.streams, false)
	return ctx, t.recorder
}

func (t *testLLMTracerWithMutex) StartStreamingGeneration(ctx context.Context, input types.GenerationStart) (context.Context, llmtrace.GenerationRecorder) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.starts = append(t.starts, input)
	t.streams = append(t.streams, true)
	return ctx, t.recorder
}

func (t *testLLMTracerWithMutex) StartEmbedding(ctx context.Context, input types.EmbeddingStart) (context.Context, llmtrace.EmbeddingRecorder) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.embeddingStarts = append(t.embeddingStarts, input)
	return ctx, t.embeddingRecorder
}

func (t *testLLMTracerWithMutex) Shutdown(context.Context) error {
	return nil
}

func (t *testLLMTracerWithMutex) Starts() []types.GenerationStart {
	t.mu.Lock()
	defer t.mu.Unlock()
	starts := make([]types.GenerationStart, len(t.starts))
	copy(starts, t.starts)
	return starts
}

func (t *testLLMTracerWithMutex) EmbeddingStarts() []types.EmbeddingStart {
	t.mu.Lock()
	defer t.mu.Unlock()
	starts := make([]types.EmbeddingStart, len(t.embeddingStarts))
	copy(starts, t.embeddingStarts)
	return starts
}

func (t *testLLMTracerWithMutex) Streams() []bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	streams := make([]bool, len(t.streams))
	copy(streams, t.streams)
	return streams
}

func (r *testEmbeddingRecorderWithMutex) SetResult(result types.EmbeddingResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.result = &result
	r.events = append(r.events, "result")
}

func (r *testEmbeddingRecorderWithMutex) SetError(_ error, code string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errorCode = code
	r.events = append(r.events, "error")
}

func (r *testEmbeddingRecorderWithMutex) End() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended = true
	r.events = append(r.events, "end")
}

func (r *testGenerationRecorderWithMutex) SetUsage(usage types.TokenUsage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.usage = &usage
	r.events = append(r.events, "usage")
}

func (r *testGenerationRecorderWithMutex) SetResponse(response types.GenerationResponse) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.response = &response
	r.events = append(r.events, "response")
}

func (r *testGenerationRecorderWithMutex) SetFirstChunk(firstChunk types.GenerationFirstChunk) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.firstChunk = &firstChunk
	r.events = append(r.events, "first_chunk")
}

func (r *testGenerationRecorderWithMutex) SetError(_ error, code string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errorCode = code
	r.events = append(r.events, "error")
}

func (r *testGenerationRecorderWithMutex) End() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended = true
	r.events = append(r.events, "end")
	if r.doneCh != nil {
		close(r.doneCh)
		r.doneCh = nil
	}
}

func (r *testGenerationRecorderWithMutex) snapshot() (*types.TokenUsage, bool, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := append([]string(nil), r.events...)
	return r.usage, r.ended, events
}

func (r *testGenerationRecorderWithMutex) traceSnapshot() (*types.GenerationResponse, *types.GenerationFirstChunk, string, bool, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := append([]string(nil), r.events...)
	return r.response, r.firstChunk, r.errorCode, r.ended, events
}

func newTestChatAttemptFailureReporter() *testChatAttemptFailureReporter {
	return &testChatAttemptFailureReporter{
		doneCh: make(chan struct{}, 10),
	}
}

func (r *testChatAttemptFailureReporter) ReportChatAttemptFailure(_ context.Context, event ChatAttemptFailureEvent) error {
	r.mu.Lock()
	r.events = append(r.events, event)
	r.mu.Unlock()
	r.doneCh <- struct{}{}
	return nil
}

func (r *testChatAttemptFailureReporter) Wait() {
	<-r.doneCh
}

func (r *testChatAttemptFailureReporter) Events() []ChatAttemptFailureEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := make([]ChatAttemptFailureEvent, len(r.events))
	copy(cp, r.events)
	return cp
}

func (r *testChatAttemptFailureReporter) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events)
}

func newTestCommonResponseWriter() *testCommonResponseWriter {
	return &testCommonResponseWriter{
		headers: make(http.Header),
	}
}

func (w *testCommonResponseWriter) Header() http.Header {
	return w.headers
}

func (w *testCommonResponseWriter) WriteHeader(statusCode int) {
	w.statusCode = statusCode
}

func (w *testCommonResponseWriter) Write(data []byte) (int, error) {
	if w.statusCode == 0 {
		w.statusCode = http.StatusOK
	}
	return w.body.Write(data)
}

func (w *testCommonResponseWriter) Flush() {}

func (w *testCommonResponseWriter) ClearBuffer() {}

func TestApplyChatFallbackTarget(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel:         types.BaseModel{ID: "test-model"},
			ExternalModelInfo: types.ExternalModelInfo{AuthHead: `{"Authorization":"Bearer primary-token"}`, Provider: "primary-provider"},
			Upstreams: []commontypes.UpstreamConfig{
				{
					URL:     "https://primary.example.com/v1/chat/completions",
					Enabled: true,
				},
				{
					URL:       "https://fallback.example.com/v1/chat/completions",
					Enabled:   true,
					ModelName: "fallback-model",
				},
			},
		},
		ModelName: "test-model",
		Target:    "https://primary.example.com/v1/chat/completions",
	}

	applyChatFallbackTarget(chatFallbackAttempt{
		ctx:         context.Background(),
		req:         req,
		modelTarget: modelTarget,
		upstream: commontypes.UpstreamConfig{
			ID:         77,
			URL:        "https://fallback.example.com/v1/chat/completions",
			Enabled:    true,
			Provider:   "fallback-provider",
			AuthHeader: `{"Authorization":"Bearer fallback-token"}`,
			ModelName:  "fallback-model",
		},
		clientProtocol: "chat",
	})

	require.Equal(t, "https://fallback.example.com/v1/chat/completions", modelTarget.Target)
	require.Equal(t, "https://fallback.example.com/v1/chat/completions", modelTarget.Model.Endpoint)
	require.Equal(t, "https://fallback.example.com/v1/chat/completions", modelTarget.Upstream.URL)
	require.Equal(t, int64(77), modelTarget.Model.UpstreamID)
	require.Equal(t, "fallback-model", modelTarget.ModelName)
	require.Equal(t, "fallback-provider", modelTarget.Model.Provider)
	require.Equal(t, `{"Authorization":"Bearer fallback-token"}`, modelTarget.Model.AuthHead)
	require.Equal(t, "Bearer fallback-token", req.Header.Get("Authorization"))
}

func TestExecuteChatProxyAttempt_ProxiesRequest(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	var receivedPath string
	var receivedBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		receivedBody = string(body)
		w.WriteHeader(http.StatusOK)
		_, err = w.Write([]byte(`{"status":"ok"}`))
		require.NoError(t, err)
	}))
	defer upstream.Close()

	targetURL := upstream.URL + "/v1/chat/completions"
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
			Endpoint:  targetURL,
		},
		ModelName: "test-model",
		Target:    targetURL,
	}

	requestBody := []byte(`{"message":"hello"}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(requestBody))
	writer := newTestCommonResponseWriter()
	chatReq := &types.ChatCompletionRequest{
		Model: "test-model",
	}

	retryWriter, err := tester.handler.executeChatProxyAttempt(c, writer, modelTarget, chatReq, nil)

	require.NoError(t, err)
	require.NotNil(t, retryWriter)
	require.Equal(t, "/v1/chat/completions", receivedPath)
	var forwardedBody map[string]any
	require.NoError(t, json.Unmarshal([]byte(receivedBody), &forwardedBody))
	require.Equal(t, "test-model", forwardedBody["model"])
	require.Equal(t, http.StatusOK, retryWriter.StatusCode())
	require.True(t, retryWriter.StreamStarted())
}

func TestExecuteChatProxyAttempt_RewritesResponsesURLForChatRequest(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	var receivedPath string
	var receivedBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		receivedBody = string(body)
		w.WriteHeader(http.StatusOK)
		_, err = w.Write([]byte(`{"status":"ok"}`))
		require.NoError(t, err)
	}))
	defer upstream.Close()

	responsesURL := upstream.URL + "/v1/responses"
	chatURL := upstream.URL + "/v1/chat/completions"
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
			Endpoint:  responsesURL,
		},
		Upstream:  commontypes.UpstreamConfig{ID: 1, URL: responsesURL, Enabled: true},
		ModelName: "provider-model",
		Target:    responsesURL,
	}
	applyChatCompletionsEndpointCompatibility(c.Request.Context(), modelTarget)

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"message":"hello"}`)))
	writer := newTestCommonResponseWriter()
	chatReq := &types.ChatCompletionRequest{
		Model: "test-model",
	}

	retryWriter, err := tester.handler.executeChatProxyAttempt(c, writer, modelTarget, chatReq, nil)

	require.NoError(t, err)
	require.NotNil(t, retryWriter)
	require.Equal(t, chatURL, modelTarget.Target)
	require.Equal(t, chatURL, modelTarget.Model.Endpoint)
	require.Equal(t, chatURL, modelTarget.Upstream.URL)
	require.Equal(t, "/v1/chat/completions", receivedPath)
	var forwardedBody map[string]any
	require.NoError(t, json.Unmarshal([]byte(receivedBody), &forwardedBody))
	require.Equal(t, "provider-model", forwardedBody["model"])
	require.Equal(t, http.StatusOK, retryWriter.StatusCode())
}

func TestRetryChatWithFallback_ReturnsNilWithoutFallbackTargets(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{}`)))

	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
			Endpoint:  "https://primary.example.com/v1/chat/completions",
		},
		ModelName:      "test-model",
		Target:         "https://primary.example.com/v1/chat/completions",
		AttemptTargets: nil,
	}

	_, err := tester.handler.retryChatWithFallback(c, newTestCommonResponseWriter(), modelTarget, &types.ChatCompletionRequest{Model: "test-model"}, nil, nil, nil)

	require.NoError(t, err)
}

func TestRetryChatWithFallback_ReplaysLastRetryableFallbackResponse(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	lastFallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, err := w.Write([]byte(`fallback unavailable`))
		require.NoError(t, err)
	}))
	defer lastFallback.Close()

	lastFallbackURL := lastFallback.URL + "/v1/chat/completions"
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
			Endpoint:  "https://primary.example.com/v1/chat/completions",
			Upstreams: []commontypes.UpstreamConfig{
				{URL: lastFallbackURL, Enabled: true},
			},
		},
		ModelName: "test-model",
		Target:    "https://primary.example.com/v1/chat/completions",
		AttemptTargets: []commontypes.UpstreamConfig{
			{URL: lastFallbackURL, Enabled: true},
		},
	}

	body := []byte(`{"message":"hello"}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	writer := newTestCommonResponseWriter()

	_, err := tester.handler.retryChatWithFallback(c, writer, modelTarget, &types.ChatCompletionRequest{Model: "test-model"}, nil, nil, nil)

	require.NoError(t, err)
	require.Equal(t, http.StatusServiceUnavailable, writer.statusCode)
	require.Equal(t, `fallback unavailable`, writer.body.String())
}

func TestRetryChatWithFallback_ContinuesUntilNextFallbackSucceeds(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	firstFallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, err := w.Write([]byte(`bad gateway`))
		require.NoError(t, err)
	}))
	defer firstFallback.Close()

	secondFallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`ok from second fallback`))
		require.NoError(t, err)
	}))
	defer secondFallback.Close()

	firstFallbackURL := firstFallback.URL + "/v1/chat/completions"
	secondFallbackURL := secondFallback.URL + "/v1/chat/completions"
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
			Endpoint:  "https://primary.example.com/v1/chat/completions",
			Upstreams: []commontypes.UpstreamConfig{
				{URL: firstFallbackURL, Enabled: true},
				{URL: secondFallbackURL, Enabled: true},
			},
		},
		ModelName: "test-model",
		Target:    "https://primary.example.com/v1/chat/completions",
		AttemptTargets: []commontypes.UpstreamConfig{
			{URL: firstFallbackURL, Enabled: true},
			{URL: secondFallbackURL, Enabled: true},
		},
	}

	body := []byte(`{"message":"hello"}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	writer := newTestCommonResponseWriter()

	_, err := tester.handler.retryChatWithFallback(c, writer, modelTarget, &types.ChatCompletionRequest{Model: "test-model"}, nil, nil, nil)

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, writer.statusCode)
	require.Equal(t, `ok from second fallback`, writer.body.String())
	require.Equal(t, secondFallbackURL, modelTarget.Target)
	require.Equal(t, secondFallbackURL, modelTarget.Model.Endpoint)
}

func TestRetryChatWithFallback_RewritesResponsesFallbackURLForChatRequest(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	var receivedPath string
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`ok from fallback`))
		require.NoError(t, err)
	}))
	defer fallback.Close()

	responsesURL := fallback.URL + "/v1/responses"
	chatURL := fallback.URL + "/v1/chat/completions"
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
			Endpoint:  "https://primary.example.com/v1/chat/completions",
			Upstreams: []commontypes.UpstreamConfig{
				{ID: 2, URL: responsesURL, Enabled: true},
			},
		},
		ModelName: "test-model",
		Target:    "https://primary.example.com/v1/chat/completions",
		AttemptTargets: []commontypes.UpstreamConfig{
			{ID: 2, URL: responsesURL, Enabled: true, ModelName: "fallback-model"},
		},
	}

	body := []byte(`{"message":"hello"}`)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	writer := newTestCommonResponseWriter()

	_, err := tester.handler.retryChatWithFallback(c, writer, modelTarget, &types.ChatCompletionRequest{Model: "test-model"}, nil, nil, nil)

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, writer.statusCode)
	require.Equal(t, `ok from fallback`, writer.body.String())
	require.Equal(t, "/v1/chat/completions", receivedPath)
	require.Equal(t, chatURL, modelTarget.Target)
	require.Equal(t, chatURL, modelTarget.Model.Endpoint)
	require.Equal(t, chatURL, modelTarget.Upstream.URL)
	require.Equal(t, "fallback-model", modelTarget.ModelName)
}

func TestRetryChatWithFallback_UsesFallbackModelName(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	var fallbackModelName string
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		payload := map[string]any{}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		if model, ok := payload["model"].(string); ok {
			fallbackModelName = model
		}
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`ok`))
		require.NoError(t, err)
	}))
	defer fallback.Close()

	fallbackURL := fallback.URL + "/v1/chat/completions"
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "logical-model"},
			Endpoint:  "https://primary.example.com/v1/chat/completions",
			Upstreams: []commontypes.UpstreamConfig{
				{
					URL:       fallbackURL,
					Enabled:   true,
					ModelName: "provider-fallback-model",
				},
			},
		},
		ModelName: "logical-model",
		Target:    "https://primary.example.com/v1/chat/completions",
		AttemptTargets: []commontypes.UpstreamConfig{
			{URL: fallbackURL, Enabled: true, ModelName: "provider-fallback-model"},
		},
	}

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{}`)))
	_, err := tester.handler.retryChatWithFallback(
		c,
		newTestCommonResponseWriter(),
		modelTarget,
		&types.ChatCompletionRequest{Model: "logical-model"},
		nil,
		nil,
		nil,
	)

	require.NoError(t, err)
	require.Equal(t, "provider-fallback-model", fallbackModelName)
	require.Equal(t, "provider-fallback-model", modelTarget.ModelName)

	tokenCounter := mocktoken.NewMockCounter(t)
	tokenCounter.EXPECT().
		Usage(mock.Anything).
		Return(&token.Usage{}, nil).
		Once()
	var wg sync.WaitGroup
	wg.Add(1)
	tester.mocks.openAIComp.EXPECT().
		RecordUsageFromTokenUsage(mock.Anything, "user-1", modelTarget.Model, "provider-fallback-model", mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, userUUID string, model *types.Model, targetModelName string, usage *token.Usage, _ int64) error {
			wg.Done()
			return nil
		}).
		Once()

	tester.handler.runChatPostProcessAsync(c.Request.Context(), chatPostProcessInput{
		NSUUID:          "user-1",
		Model:           modelTarget.Model,
		TargetModelName: modelTarget.ModelName,
		TokenCounter:    tokenCounter,
		StatusCode:      http.StatusOK,
	})
	wg.Wait()
}

func TestRunChatPostProcessAsync_RecordsTraceUsageBeforeAccounting(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	model := &types.Model{
		BaseModel: types.BaseModel{
			ID: "model-1",
		},
		ExternalModelInfo: types.ExternalModelInfo{
			Provider: "deepseek",
		},
	}
	tokenCounter := mocktoken.NewMockCounter(t)
	tokenCounter.EXPECT().
		Usage(mock.Anything).
		Return(&token.Usage{
			PromptTokens:     11,
			CompletionTokens: 7,
			TotalTokens:      18,
			ReasoningTokens:  3,
		}, nil).
		Once()

	recorder := &testGenerationRecorderWithMutex{}
	var wg sync.WaitGroup
	wg.Add(1)
	tester.mocks.openAIComp.EXPECT().
		RecordUsageFromTokenUsage(mock.Anything, "user-1", model, "target-model", mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, userUUID string, model *types.Model, targetModelName string, usage *token.Usage, _ int64) error {
			wg.Done()
			return nil
		}).
		Once()

	tester.handler.runChatPostProcessAsync(c.Request.Context(), chatPostProcessInput{
		NSUUID:          "user-1",
		Model:           model,
		TargetModelName: "target-model",
		TokenCounter:    tokenCounter,
		StatusCode:      http.StatusOK,
		Trace: chatTracePostProcessInput{
			Recorder: recorder,
		},
	})
	wg.Wait()
}

func TestRunChatPostProcessAsync_RecordsTraceCompletionBeforeUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tester, c, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil

		model := &types.Model{
			BaseModel: types.BaseModel{
				ID: "model-1",
			},
			ExternalModelInfo: types.ExternalModelInfo{
				Provider: "deepseek",
			},
		}
		tokenCounter := mocktoken.NewMockCounter(t)
		tokenCounter.EXPECT().
			Usage(mock.Anything).
			Return(&token.Usage{
				PromptTokens:     5,
				CompletionTokens: 8,
				TotalTokens:      13,
			}, nil).
			Once()

		recorder := &testGenerationRecorderWithMutex{}
		firstWriteAt := time.Now()
		tester.mocks.openAIComp.EXPECT().
			RecordUsageFromTokenUsage(mock.Anything, "user-1", model, "target-model", mock.Anything, mock.Anything).
			Return(nil).
			Once()

		tester.handler.runChatPostProcessAsync(c.Request.Context(), chatPostProcessInput{
			NSUUID:          "user-1",
			Model:           model,
			TargetModelName: "target-model",
			TokenCounter:    tokenCounter,
			StatusCode:      http.StatusOK,
			Trace: chatTracePostProcessInput{
				Recorder:     recorder,
				Completion:   true,
				Stream:       true,
				FirstWriteAt: firstWriteAt,
				StatusCode:   http.StatusBadGateway,
			},
		})

		// synctest.Wait blocks until all goroutines in the bubble are durably
		// blocked. This ensures the async post-processing goroutine has finished
		// all its work (including RecordUsageFromTokenUsage
		// which run after recorder.End), avoiding the race where the test checks
		// mock expectations before the goroutine completes.
		synctest.Wait()

		response, firstChunk, errorCode, ended, events := recorder.traceSnapshot()
		require.True(t, ended)
		require.Equal(t, []string{"first_chunk", "response", "error", "usage", "end"}, events)
		require.NotNil(t, response)
		require.Equal(t, "deepseek", response.Provider)
		require.Equal(t, "target-model", response.Model)
		require.Equal(t, "target-model", response.ResponseModel)
		require.NotNil(t, firstChunk)
		require.Equal(t, firstWriteAt, firstChunk.At)
		require.Equal(t, types.TraceErrUpstreamError, errorCode)
	})
}

func TestRunChatPostProcessAsync_SkipsBillingOnErrorStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tester, c, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)

		model := &types.Model{BaseModel: types.BaseModel{ID: "model-1"}}
		tokenCounter := mocktoken.NewMockCounter(t)
		tokenCounter.EXPECT().
			Usage(mock.Anything).
			Return(&token.Usage{
				PromptTokens:     5,
				CompletionTokens: 8,
				TotalTokens:      13,
			}, nil).
			Once()

		var billingCalled atomic.Bool
		tester.mocks.openAIComp.EXPECT().
			RecordUsageFromTokenUsage(mock.Anything, "user-1", model, "target-model", mock.Anything, mock.Anything).
			Run(func(context.Context, string, *types.Model, string, *token.Usage, int64) {
				billingCalled.Store(true)
			}).
			Maybe()

		tester.handler.runChatPostProcessAsync(c.Request.Context(), chatPostProcessInput{
			NSUUID:          "user-1",
			Model:           model,
			TargetModelName: "target-model",
			TokenCounter:    tokenCounter,
			StatusCode:      http.StatusBadGateway,
		})

		// synctest.Wait blocks until the async post-processing goroutine has
		// fully completed, so the billing flag is settled.
		synctest.Wait()
		require.False(t, billingCalled.Load())
	})
}

func TestRunChatPostProcessAsync_SkipsBillingOnRedirectStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tester, c, _ := setupTest(t)
		tester.mocks.openAIComp.ExpectedCalls = nil
		c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)

		model := &types.Model{BaseModel: types.BaseModel{ID: "model-1"}}
		tokenCounter := mocktoken.NewMockCounter(t)
		tokenCounter.EXPECT().
			Usage(mock.Anything).
			Return(&token.Usage{
				PromptTokens:     5,
				CompletionTokens: 8,
				TotalTokens:      13,
			}, nil).
			Once()

		var billingCalled atomic.Bool
		tester.mocks.openAIComp.EXPECT().
			RecordUsageFromTokenUsage(mock.Anything, "user-1", model, "target-model", mock.Anything, mock.Anything).
			Run(func(context.Context, string, *types.Model, string, *token.Usage, int64) {
				billingCalled.Store(true)
			}).
			Maybe()

		tester.handler.runChatPostProcessAsync(c.Request.Context(), chatPostProcessInput{
			NSUUID:          "user-1",
			Model:           model,
			TargetModelName: "target-model",
			TokenCounter:    tokenCounter,
			StatusCode:      http.StatusFound,
		})

		// synctest.Wait blocks until the async post-processing goroutine has
		// fully completed, so the billing flag is settled.
		synctest.Wait()
		require.False(t, billingCalled.Load())
	})
}

func TestRetryChatWithFallback_ReportsFallbackAttemptFailure(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil
	reporter := newTestChatAttemptFailureReporter()
	tester.handler.SetChatAttemptFailureReporter(reporter)

	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, err := w.Write([]byte(`fallback unavailable`))
		require.NoError(t, err)
	}))
	defer fallback.Close()
	fallbackURL := fallback.URL + "/v1/chat/completions"
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "logical-model"},
			Endpoint:  "https://primary.example.com/v1/chat/completions",
		},
		ModelName: "logical-model",
		Target:    "https://primary.example.com/v1/chat/completions",
		AttemptTargets: []commontypes.UpstreamConfig{
			{URL: fallbackURL, Enabled: true},
		},
	}

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{}`)))
	_, err := tester.handler.retryChatWithFallback(
		c,
		newTestCommonResponseWriter(),
		modelTarget,
		&types.ChatCompletionRequest{Model: "logical-model"},
		nil,
		nil,
		nil,
	)

	require.NoError(t, err)
	reporter.Wait()
	events := reporter.Events()
	require.Len(t, events, 1)
	require.Equal(t, chatAttemptPhaseFallback, events[0].Phase)
	require.Equal(t, 1, events[0].FallbackAttempt)
	require.Equal(t, fallbackURL, events[0].Target)
	require.Equal(t, http.StatusServiceUnavailable, events[0].StatusCode)
	require.True(t, events[0].Retryable)
}

// TestExecuteChatProxyAttempt_ProxiesEndpointPathToUpstream pins how the chat
// proxy combines the upstream endpoint URL with the client request path. The
// reverse-proxy Director replaces req.URL.Path with the endpoint's own path
// whenever the endpoint carries one, so an upstream stored under a non-/v1
// prefix receives its own full path instead of the client's /v1/chat/completions.
func TestExecuteChatProxyAttempt_ProxiesEndpointPathToUpstream(t *testing.T) {
	tests := []struct {
		name             string
		endpointSuffix   string
		wantReceivedPath string
	}{
		{
			// The fixed 404 scenario: upstream lives under
			// /compatible-mode/v1 (e.g. dashscope), so forwarding the client
			// path /v1/chat/completions unchanged would 404 upstream.
			name:             "full endpoint url with non-v1 prefix forwards endpoint path",
			endpointSuffix:   "/compatible-mode/v1/chat/completions",
			wantReceivedPath: "/compatible-mode/v1/chat/completions",
		},
		{
			name:             "bare host endpoint forwards client path",
			endpointSuffix:   "",
			wantReceivedPath: "/v1/chat/completions",
		},
		{
			// Documented limitation: a base URL without the terminal segment
			// replaces the client path with its own prefix path, which a real
			// upstream would 404. The endpoint must be stored as a full URL.
			name:             "base url with prefix replaces client path",
			endpointSuffix:   "/compatible-mode/v1",
			wantReceivedPath: "/compatible-mode/v1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tester, c, _ := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil

			var receivedPath string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				receivedPath = r.URL.Path
				w.WriteHeader(http.StatusOK)
				_, err := w.Write([]byte(`{"status":"ok"}`))
				require.NoError(t, err)
			}))
			defer upstream.Close()

			targetURL := upstream.URL + tt.endpointSuffix
			modelTarget := &resolvedModelTarget{
				Model: &types.Model{
					BaseModel: types.BaseModel{ID: "test-model"},
					Endpoint:  targetURL,
				},
				Upstream:  commontypes.UpstreamConfig{ID: 1, URL: targetURL, Enabled: true},
				ModelName: "provider-model",
				Target:    targetURL,
			}

			requestBody := []byte(`{"message":"hello"}`)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(requestBody))
			writer := newTestCommonResponseWriter()
			chatReq := &types.ChatCompletionRequest{Model: "test-model"}

			retryWriter, err := tester.handler.executeChatProxyAttempt(c, writer, modelTarget, chatReq, nil)

			require.NoError(t, err)
			require.NotNil(t, retryWriter)
			require.Equal(t, tt.wantReceivedPath, receivedPath)
			require.Equal(t, http.StatusOK, retryWriter.StatusCode())
			require.True(t, retryWriter.StreamStarted())
		})
	}
}

// TestExecuteChatProxyAttempt_Upstream404FlowsThroughRetryWriter pins the
// failure signal of the original bug: an upstream that does not serve the
// forwarded path answers 404, the retry writer buffers it (so a fallback can
// still take over), and without fallbacks the 404 is replayed to the client
// instead of being masked.
func TestExecuteChatProxyAttempt_Upstream404FlowsThroughRetryWriter(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, err := w.Write([]byte(`{"error":"not found"}`))
		require.NoError(t, err)
	}))
	defer upstream.Close()

	targetURL := upstream.URL + "/compatible-mode/v1/chat/completions"
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
			Endpoint:  targetURL,
		},
		Upstream:  commontypes.UpstreamConfig{ID: 1, URL: targetURL, Enabled: true},
		ModelName: "provider-model",
		Target:    targetURL,
	}

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"message":"hello"}`)))
	writer := newTestCommonResponseWriter()

	retryWriter, err := tester.handler.executeChatProxyAttempt(c, writer, modelTarget, &types.ChatCompletionRequest{Model: "test-model"}, nil)

	require.NoError(t, err)
	require.NotNil(t, retryWriter)
	// The failed attempt stays buffered so a fallback attempt remains possible.
	require.Equal(t, http.StatusNotFound, retryWriter.StatusCode())
	require.False(t, retryWriter.StreamStarted())
	require.Empty(t, writer.body.String())
	require.Equal(t, 0, writer.statusCode)
	// 404 is a retryable status, and with no fallback left the buffered
	// response is replayed verbatim to the client.
	require.True(t, shouldRetryChatAttempt(retryWriter.StatusCode(), retryWriter.StreamStarted()))
	require.NoError(t, retryWriter.ReplayBufferedResponse())
	require.Equal(t, http.StatusNotFound, writer.statusCode)
	require.Equal(t, `{"error":"not found"}`, writer.body.String())
}

// TestRetryChatWithFallback_FallbackPathFollowsFallbackEndpoint pins that a
// fallback upstream with a different path prefix receives its own endpoint
// path: the proxy path is re-extracted from the fallback upstream URL, not
// carried over from the primary attempt.
func TestRetryChatWithFallback_FallbackPathFollowsFallbackEndpoint(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	var primaryPath, fallbackPath string
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryPath = r.URL.Path
		w.WriteHeader(http.StatusBadGateway)
		_, err := w.Write([]byte(`bad gateway`))
		require.NoError(t, err)
	}))
	defer primary.Close()

	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`ok from fallback`))
		require.NoError(t, err)
	}))
	defer fallback.Close()

	fallbackURL := fallback.URL + "/node-b/v1/chat/completions"
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
			Endpoint:  primary.URL + "/v1/chat/completions",
			Upstreams: []commontypes.UpstreamConfig{
				{ID: 2, URL: fallbackURL, Enabled: true},
			},
		},
		ModelName: "test-model",
		Target:    primary.URL + "/v1/chat/completions",
		AttemptTargets: []commontypes.UpstreamConfig{
			{ID: 2, URL: fallbackURL, Enabled: true},
		},
	}

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"message":"hello"}`)))
	writer := newTestCommonResponseWriter()

	_, err := tester.handler.retryChatWithFallback(c, writer, modelTarget, &types.ChatCompletionRequest{Model: "test-model"}, nil, nil, nil)

	require.NoError(t, err)
	require.Equal(t, "/node-b/v1/chat/completions", fallbackPath)
	// Only the fallback attempt runs here; the primary attempt belongs to the
	// caller's first executeChatProxyAttempt.
	require.Empty(t, primaryPath)
	require.Equal(t, http.StatusOK, writer.statusCode)
	require.Equal(t, `ok from fallback`, writer.body.String())
	require.Equal(t, fallbackURL, modelTarget.Target)
	require.Equal(t, fallbackURL, modelTarget.Model.Endpoint)
}

// TestExecuteChatProxyAttempt_ResponsesCompatRewritePreservesPrefix extends
// the /responses compatibility rewrite to a prefix that no longer coincides
// with the client path: /api/v1/responses must reach the upstream as
// /api/v1/chat/completions, not /v1/chat/completions.
func TestExecuteChatProxyAttempt_ResponsesCompatRewritePreservesPrefix(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	var receivedPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`{"status":"ok"}`))
		require.NoError(t, err)
	}))
	defer upstream.Close()

	responsesURL := upstream.URL + "/api/v1/responses"
	chatURL := upstream.URL + "/api/v1/chat/completions"
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
			Endpoint:  responsesURL,
		},
		Upstream:  commontypes.UpstreamConfig{ID: 1, URL: responsesURL, Enabled: true},
		ModelName: "provider-model",
		Target:    responsesURL,
	}
	applyChatCompletionsEndpointCompatibility(c.Request.Context(), modelTarget)

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"message":"hello"}`)))
	writer := newTestCommonResponseWriter()

	retryWriter, err := tester.handler.executeChatProxyAttempt(c, writer, modelTarget, &types.ChatCompletionRequest{Model: "test-model"}, nil)

	require.NoError(t, err)
	require.NotNil(t, retryWriter)
	require.Equal(t, chatURL, modelTarget.Target)
	require.Equal(t, chatURL, modelTarget.Model.Endpoint)
	require.Equal(t, "/api/v1/chat/completions", receivedPath)
	require.Equal(t, http.StatusOK, retryWriter.StatusCode())
}

func TestApplyChatFallbackTarget_ResolvesBaseUrlProtocolPath(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel:         types.BaseModel{ID: "test-model"},
			ExternalModelInfo: types.ExternalModelInfo{AuthHead: `{"Authorization":"Bearer primary-token"}`, Provider: "primary-provider"},
		},
		Target:    "https://primary.example.com/v1/chat/completions",
		ModelName: "test-model",
	}

	// Base-URL upstream (is_full_url=false) with a declared chat format: the
	// fallback target must keep the client protocol path appended, the same
	// way the planner resolves the primary attempt.
	applyChatFallbackTarget(chatFallbackAttempt{
		ctx:         context.Background(),
		req:         req,
		modelTarget: modelTarget,
		upstream: commontypes.UpstreamConfig{
			ID:                 88,
			URL:                "https://fallback.example.com/v1",
			Enabled:            true,
			Provider:           "fallback-provider",
			IsFullURL:          false,
			SupportedEndpoints: map[commontypes.ApiFormat]string{commontypes.ApiFormatChat: ""},
			ModelName:          "fallback-model",
		},
		clientProtocol: "chat",
	})

	require.Equal(t, "https://fallback.example.com/v1/chat/completions", modelTarget.Target)
	require.Equal(t, "https://fallback.example.com/v1/chat/completions", modelTarget.Model.Endpoint)
	require.Equal(t, "https://fallback.example.com/v1", modelTarget.Upstream.URL)
	require.Equal(t, int64(88), modelTarget.Model.UpstreamID)
}

func TestApplyChatFallbackTarget_FullURLPassesThrough(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	modelTarget := &resolvedModelTarget{
		Model:     &types.Model{BaseModel: types.BaseModel{ID: "test-model"}},
		Target:    "https://primary.example.com/v1/chat/completions",
		ModelName: "test-model",
	}

	applyChatFallbackTarget(chatFallbackAttempt{
		ctx: context.Background(), req: req, modelTarget: modelTarget,
		upstream: commontypes.UpstreamConfig{
			ID:        89,
			URL:       "https://fallback.example.com/v1/chat/completions",
			Enabled:   true,
			IsFullURL: true,
		}, clientProtocol: "chat",
		tokenCounter: nil, logCapture: nil,
	})

	require.Equal(t, "https://fallback.example.com/v1/chat/completions", modelTarget.Target)
	require.Equal(t, "https://fallback.example.com/v1/chat/completions", modelTarget.Model.Endpoint)
}

func TestApplyChatFallbackTarget_UpdatesUpstreamAuthHeadersContext(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	modelTarget := &resolvedModelTarget{
		Model: &types.Model{
			BaseModel: types.BaseModel{ID: "test-model"},
			ExternalModelInfo: types.ExternalModelInfo{
				AuthHead: `{"Authorization":"Bearer primary-token","Proxy-Authorization":"Basic primary-proxy","X-Custom-Auth":"primary-custom"}`,
				Provider: "primary-provider",
			},
		},
		Upstream: commontypes.UpstreamConfig{
			URL:        "https://primary.example.com/v1/chat/completions",
			AuthHeader: `{"Authorization":"Bearer primary-token","Proxy-Authorization":"Basic primary-proxy","X-Custom-Auth":"primary-custom"}`,
		},
		Target:    "https://primary.example.com/v1/chat/completions",
		ModelName: "test-model",
	}

	require.NoError(t, applyModelAuthHeadersToRequest(req, modelTarget.Model))
	primaryAuth := types.UpstreamAuthHeaders(req.Context())
	require.Equal(t, "Bearer primary-token", primaryAuth.Get("Authorization"))
	require.Equal(t, "Basic primary-proxy", primaryAuth.Get("Proxy-Authorization"))
	require.Equal(t, "primary-custom", primaryAuth.Get("X-Custom-Auth"))

	// Fallback with its own Proxy-Authorization and custom header replaces the trusted context map.
	applyChatFallbackTarget(chatFallbackAttempt{
		ctx:         req.Context(),
		req:         req,
		modelTarget: modelTarget,
		upstream: commontypes.UpstreamConfig{
			ID:         91,
			URL:        "https://fallback-1.example.com/v1/chat/completions",
			Enabled:    true,
			IsFullURL:  true,
			AuthHeader: `{"Authorization":"Bearer fb1-token","Proxy-Authorization":"Basic fb1-proxy","X-Fallback-Auth":"fb1-custom"}`,
		},
		clientProtocol: "chat",
	})
	fb1Auth := types.UpstreamAuthHeaders(req.Context())
	require.Equal(t, "Bearer fb1-token", fb1Auth.Get("Authorization"))
	require.Equal(t, "Basic fb1-proxy", fb1Auth.Get("Proxy-Authorization"))
	require.Equal(t, "fb1-custom", fb1Auth.Get("X-Fallback-Auth"))
	require.Empty(t, fb1Auth.Get("X-Custom-Auth"))
	require.Empty(t, req.Header.Get("X-Custom-Auth"))

	// Fallback without Proxy-Authorization or custom headers clears prior trusted values.
	applyChatFallbackTarget(chatFallbackAttempt{
		ctx:         req.Context(),
		req:         req,
		modelTarget: modelTarget,
		upstream: commontypes.UpstreamConfig{
			ID:         92,
			URL:        "https://fallback-2.example.com/v1/chat/completions",
			Enabled:    true,
			IsFullURL:  true,
			AuthHeader: `{"Authorization":"Bearer fb2-token"}`,
		},
		clientProtocol: "chat",
	})
	require.Equal(t, "Bearer fb2-token", req.Header.Get("Authorization"))
	require.Empty(t, req.Header.Get("Proxy-Authorization"))
	require.Empty(t, req.Header.Get("X-Fallback-Auth"))
	fb2Auth := types.UpstreamAuthHeaders(req.Context())
	require.Len(t, fb2Auth, 1)
	require.Equal(t, "Bearer fb2-token", fb2Auth.Get("Authorization"))
}
