package handler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/aigateway/component"
	mocktoken "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	commontypes "opencsg.com/csghub-server/common/types"
)

// TestEmbeddingPipelineExecute_ProxiesEndpointPathToUpstream pins how the
// embeddings proxy (embedding_handler.go) combines the upstream endpoint URL
// with the client request path via resolveProxyPathFromModelEndpoint. The
// embeddings Execute does not go through the planner's BackendURL, so the
// stored upstream URL is the single source of the forwarded path.
func TestEmbeddingPipelineExecute_ProxiesEndpointPathToUpstream(t *testing.T) {
	tests := []struct {
		name             string
		endpointSuffix   string
		wantReceivedPath string
	}{
		{
			name:             "full endpoint url with non-v1 prefix forwards endpoint path",
			endpointSuffix:   "/compatible-mode/v1/embeddings",
			wantReceivedPath: "/compatible-mode/v1/embeddings",
		},
		{
			name:             "bare host endpoint forwards client path",
			endpointSuffix:   "",
			wantReceivedPath: "/v1/embeddings",
		},
		{
			// Documented limitation: a base URL without the terminal segment
			// replaces the client path with its own prefix path. The endpoint
			// must be stored as a full URL.
			name:             "base url with prefix replaces client path",
			endpointSuffix:   "/compatible-mode/v1",
			wantReceivedPath: "/compatible-mode/v1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tester, c, w := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil

			var receivedPath string
			upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				receivedPath = r.URL.Path
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Contains(t, string(body), `"model":"provider-model"`)
				rw.Header().Set("Content-Type", "application/json")
				rw.WriteHeader(http.StatusOK)
				_, err = rw.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2]}],"model":"provider-model","usage":{"prompt_tokens":2,"total_tokens":2}}`))
				require.NoError(t, err)
			}))
			defer upstream.Close()

			targetURL := upstream.URL + tt.endpointSuffix
			model := &types.Model{
				BaseModel: types.BaseModel{ID: "test-model"},
				Endpoint:  targetURL,
			}
			modelTarget := &types.ModelTarget{
				Model:     model,
				Upstream:  commontypes.UpstreamConfig{ID: 1, URL: targetURL, Enabled: true},
				Target:    targetURL,
				ModelName: "provider-model",
			}

			mockCounter := mocktoken.NewMockEmbeddingTokenCounter(t)
			mockCounter.EXPECT().Input(mock.Anything).Maybe().Return()
			mockCounter.EXPECT().Embedding(mock.Anything).Maybe().Return()
			// Usage returning no usage keeps the async post-process goroutine
			// from touching billing mocks; the path assertions do not depend on it.
			mockCounter.EXPECT().Usage(mock.Anything).Maybe().Return((*token.Usage)(nil), nil)
			tester.mocks.tokenCounterFactory.EXPECT().
				NewEmbedding(token.CreateParam{Endpoint: targetURL, Model: "provider-model"}).
				Return(mockCounter).Once()
			tester.mocks.openAIComp.EXPECT().
				RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
				Maybe().
				Return(nil)

			req := &types.EmbeddingRequest{}
			req.Model = "provider-model"
			req.Input = openai.EmbeddingNewParamsInputUnion{OfString: openai.String("hello world")}

			c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader([]byte(`{"model":"test-model","input":"hello world"}`)))
			c.Request.Header.Set("Content-Type", "application/json")

			meta := &types.RequestMetadata{
				Protocol:   string(types.ProtocolChat),
				Task:       "embedding",
				Model:      "test-model",
				TenantID:   "testuuid",
				UserID:     "testuser",
				ParsedBody: req,
			}
			plan := &types.RequestPlan{ModelTarget: modelTarget}

			h := &embeddingPipelineHandler{handler: tester.handler}
			err := h.Execute(c, meta, plan)

			require.NoError(t, err)
			require.Equal(t, tt.wantReceivedPath, receivedPath)
			require.Equal(t, http.StatusOK, w.Code)
		})
	}
}

// TestEmbeddingPipelineExecute_ArrayInputFeedsTokenizerFallback guards the
// billing fallback: when the upstream response carries no usage (or is too
// large to capture), the counter estimates tokens from the text handed to
// Input. An array-of-strings request must hand it every string, not nothing.
func TestEmbeddingPipelineExecute_ArrayInputFeedsTokenizerFallback(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusOK)
		_, err := rw.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1]},{"object":"embedding","index":1,"embedding":[0.2]}],"model":"provider-model"}`))
		require.NoError(t, err)
	}))
	defer upstream.Close()

	model := &types.Model{
		BaseModel: types.BaseModel{ID: "test-model"},
		Endpoint:  upstream.URL,
	}
	modelTarget := &types.ModelTarget{
		Model:     model,
		Upstream:  commontypes.UpstreamConfig{ID: 1, URL: upstream.URL, Enabled: true},
		Target:    upstream.URL,
		ModelName: "provider-model",
	}

	mockCounter := mocktoken.NewMockEmbeddingTokenCounter(t)
	mockCounter.EXPECT().Input("hello\nworld").Return().Once()
	mockCounter.EXPECT().Embedding(mock.Anything).Maybe().Return()
	mockCounter.EXPECT().Usage(mock.Anything).Maybe().Return((*token.Usage)(nil), nil)
	tester.mocks.tokenCounterFactory.EXPECT().
		NewEmbedding(token.CreateParam{Endpoint: upstream.URL, Model: "provider-model"}).
		Return(mockCounter).Once()
	tester.mocks.openAIComp.EXPECT().
		RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Maybe().
		Return(nil)

	req := &types.EmbeddingRequest{}
	req.Model = "provider-model"
	req.Input = openai.EmbeddingNewParamsInputUnion{OfArrayOfStrings: []string{"hello", "world"}}

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader([]byte(`{"model":"test-model","input":["hello","world"]}`)))
	c.Request.Header.Set("Content-Type", "application/json")

	meta := &types.RequestMetadata{
		Protocol:   string(types.ProtocolChat),
		Task:       "embedding",
		Model:      "test-model",
		TenantID:   "testuuid",
		UserID:     "testuser",
		ParsedBody: req,
	}
	h := &embeddingPipelineHandler{handler: tester.handler}
	require.NoError(t, h.Execute(c, meta, &types.RequestPlan{ModelTarget: modelTarget}))
}

// newBillingSignalExpectation wires a RecordUsageFromTokenUsage expectation to
// a channel so tests can wait for (or prove the absence of) the async billing
// goroutine's outcome.
func newBillingSignalExpectation(t *testing.T, comp *mockcomp.MockOpenAIComponent) chan struct{} {
	t.Helper()
	billed := make(chan struct{}, 1)
	comp.EXPECT().
		RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(context.Context, string, *types.Model, string, *token.Usage, int64) error {
			billed <- struct{}{}
			return nil
		}).
		Maybe()
	return billed
}

// TestEmbeddingPipelineExecute_UnusableResponseSkipsBilling guards the billing
// gate: a 200 that delivers no usable vectors (empty data, no body at all, or
// an interrupted body) must not be settled from the tokenizer estimate.
func TestEmbeddingPipelineExecute_UnusableResponseSkipsBilling(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       string
	}{
		{
			name:       "empty data list",
			statusCode: http.StatusOK,
			body:       `{"object":"list","data":[],"model":"provider-model","usage":{"prompt_tokens":5,"total_tokens":5}}`,
		},
		{
			name:       "no content status",
			statusCode: http.StatusNoContent,
			body:       "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tester, c, _ := setupTest(t)
			tester.mocks.openAIComp.ExpectedCalls = nil

			upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if tt.statusCode != http.StatusOK {
					rw.WriteHeader(tt.statusCode)
					return
				}
				rw.Header().Set("Content-Type", "application/json")
				rw.WriteHeader(http.StatusOK)
				_, err := rw.Write([]byte(tt.body))
				require.NoError(t, err)
			}))
			defer upstream.Close()

			model := &types.Model{
				BaseModel: types.BaseModel{ID: "test-model"},
				Endpoint:  upstream.URL,
			}
			modelTarget := &types.ModelTarget{
				Model:     model,
				Upstream:  commontypes.UpstreamConfig{ID: 1, URL: upstream.URL, Enabled: true},
				Target:    upstream.URL,
				ModelName: "provider-model",
			}

			mockCounter := mocktoken.NewMockEmbeddingTokenCounter(t)
			mockCounter.EXPECT().Input(mock.Anything).Maybe().Return()
			mockCounter.EXPECT().Embedding(mock.Anything).Maybe().Return()
			mockCounter.EXPECT().Usage(mock.Anything).Maybe().Return(&token.Usage{PromptTokens: 3, TotalTokens: 3}, nil)
			tester.mocks.tokenCounterFactory.EXPECT().
				NewEmbedding(token.CreateParam{Endpoint: upstream.URL, Model: "provider-model"}).
				Return(mockCounter).Once()

			billed := newBillingSignalExpectation(t, tester.mocks.openAIComp)

			req := &types.EmbeddingRequest{}
			req.Model = "provider-model"
			req.Input = openai.EmbeddingNewParamsInputUnion{OfString: openai.String("hello world")}

			c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader([]byte(`{"model":"test-model","input":"hello world"}`)))
			c.Request.Header.Set("Content-Type", "application/json")

			meta := &types.RequestMetadata{
				Protocol:   string(types.ProtocolChat),
				Task:       "embedding",
				Model:      "test-model",
				TenantID:   "testuuid",
				UserID:     "testuser",
				ParsedBody: req,
			}
			h := &embeddingPipelineHandler{handler: tester.handler}
			require.NoError(t, h.Execute(c, meta, &types.RequestPlan{ModelTarget: modelTarget}))

			// The async post-process must settle nothing from the estimate.
			require.Never(t, func() bool {
				select {
				case <-billed:
					return true
				default:
					return false
				}
			}, 300*time.Millisecond, 30*time.Millisecond)
		})
	}
}

// TestEmbeddingPipelineExecute_ProxyInterruptSkipsBilling guards the proxy
// result path: when the upstream response body is interrupted after the 200
// was started, the truncated response must not be billed.
func TestEmbeddingPipelineExecute_ProxyInterruptSkipsBilling(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// Announce more bytes than are sent, then abort: the proxy copy to the
		// gateway fails and the gateway must treat the response as unusable.
		rw.Header().Set("Content-Type", "application/json")
		rw.Header().Set("Content-Length", "200")
		rw.WriteHeader(http.StatusOK)
		_, err := rw.Write([]byte(`{"object":"list","data":[{"object":"emb`))
		require.NoError(t, err)
		panic(http.ErrAbortHandler)
	}))
	defer upstream.Close()

	model := &types.Model{
		BaseModel: types.BaseModel{ID: "test-model"},
		Endpoint:  upstream.URL,
	}
	modelTarget := &types.ModelTarget{
		Model:     model,
		Upstream:  commontypes.UpstreamConfig{ID: 1, URL: upstream.URL, Enabled: true},
		Target:    upstream.URL,
		ModelName: "provider-model",
	}

	mockCounter := mocktoken.NewMockEmbeddingTokenCounter(t)
	mockCounter.EXPECT().Input(mock.Anything).Maybe().Return()
	mockCounter.EXPECT().Embedding(mock.Anything).Maybe().Return()
	mockCounter.EXPECT().Usage(mock.Anything).Maybe().Return(&token.Usage{PromptTokens: 3, TotalTokens: 3}, nil)
	tester.mocks.tokenCounterFactory.EXPECT().
		NewEmbedding(token.CreateParam{Endpoint: upstream.URL, Model: "provider-model"}).
		Return(mockCounter).Once()

	billed := newBillingSignalExpectation(t, tester.mocks.openAIComp)

	req := &types.EmbeddingRequest{}
	req.Model = "provider-model"
	req.Input = openai.EmbeddingNewParamsInputUnion{OfString: openai.String("hello world")}

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader([]byte(`{"model":"test-model","input":"hello world"}`)))
	c.Request.Header.Set("Content-Type", "application/json")

	meta := &types.RequestMetadata{
		Protocol:   string(types.ProtocolChat),
		Task:       "embedding",
		Model:      "test-model",
		TenantID:   "testuuid",
		UserID:     "testuser",
		ParsedBody: req,
	}
	h := &embeddingPipelineHandler{handler: tester.handler}
	require.NoError(t, h.Execute(c, meta, &types.RequestPlan{ModelTarget: modelTarget}))

	require.Never(t, func() bool {
		select {
		case <-billed:
			return true
		default:
			return false
		}
	}, 300*time.Millisecond, 30*time.Millisecond)
}

// TestEmbeddingPipelineExecute_MissingUsageBillsFromEstimate guards the
// complementary case: a complete usable 200 without a usage block (TEI-style
// upstreams) still bills, from the tokenizer estimate.
func TestEmbeddingPipelineExecute_MissingUsageBillsFromEstimate(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusOK)
		_, err := rw.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1]}],"model":"provider-model"}`))
		require.NoError(t, err)
	}))
	defer upstream.Close()

	model := &types.Model{
		BaseModel: types.BaseModel{ID: "test-model"},
		Endpoint:  upstream.URL,
	}
	modelTarget := &types.ModelTarget{
		Model:     model,
		Upstream:  commontypes.UpstreamConfig{ID: 1, URL: upstream.URL, Enabled: true},
		Target:    upstream.URL,
		ModelName: "provider-model",
	}

	mockCounter := mocktoken.NewMockEmbeddingTokenCounter(t)
	mockCounter.EXPECT().Input("hello world").Return().Once()
	// No usage in the response body: the counter falls back to the tokenizer
	// estimate seeded by Input.
	mockCounter.EXPECT().Usage(mock.Anything).Return(&token.Usage{PromptTokens: 2, TotalTokens: 2}, nil).Once()
	tester.mocks.tokenCounterFactory.EXPECT().
		NewEmbedding(token.CreateParam{Endpoint: upstream.URL, Model: "provider-model"}).
		Return(mockCounter).Once()

	billed := newBillingSignalExpectation(t, tester.mocks.openAIComp)

	req := &types.EmbeddingRequest{}
	req.Model = "provider-model"
	req.Input = openai.EmbeddingNewParamsInputUnion{OfString: openai.String("hello world")}

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader([]byte(`{"model":"test-model","input":"hello world"}`)))
	c.Request.Header.Set("Content-Type", "application/json")

	meta := &types.RequestMetadata{
		Protocol:   string(types.ProtocolChat),
		Task:       "embedding",
		Model:      "test-model",
		TenantID:   "testuuid",
		UserID:     "testuser",
		ParsedBody: req,
	}
	h := &embeddingPipelineHandler{handler: tester.handler}
	require.NoError(t, h.Execute(c, meta, &types.RequestPlan{ModelTarget: modelTarget}))

	select {
	case <-billed:
	case <-time.After(2 * time.Second):
		t.Fatal("expected the usable response to be billed from the tokenizer estimate")
	}
}

// TestEmbeddingPipelineExecute_BillsTokenIDCapturedBeforeAsyncRecord guards
// the async billing goroutine against the pooled gin context: gin recycles
// the *gin.Context once the handler returns, so an API key ID read inside the
// goroutine can be wiped or belong to a later request. The token ID must be
// captured synchronously before the goroutine starts.
func TestEmbeddingPipelineExecute_BillsTokenIDCapturedBeforeAsyncRecord(t *testing.T) {
	tester, c, _ := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusOK)
		_, err := rw.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1]}],"model":"provider-model"}`))
		require.NoError(t, err)
	}))
	defer upstream.Close()

	model := &types.Model{
		BaseModel: types.BaseModel{ID: "test-model"},
		Endpoint:  upstream.URL,
	}
	modelTarget := &types.ModelTarget{
		Model:     model,
		Upstream:  commontypes.UpstreamConfig{ID: 1, URL: upstream.URL, Enabled: true},
		Target:    upstream.URL,
		ModelName: "provider-model",
	}

	// The gate keeps tokenCounter.Usage blocked until the test has simulated
	// gin's context reuse, so on the pre-fix code the goroutine's
	// GetCurrentTokenID read deterministically happens after the overwrite.
	gate := make(chan struct{})
	billedTokenID := make(chan int64, 1)

	httpbase.SetCurrentTokenID(c, 111)
	mockCounter := mocktoken.NewMockEmbeddingTokenCounter(t)
	mockCounter.EXPECT().Input("hello world").Return().Once()
	// preComputeUsage consumes the first Usage call synchronously inside
	// Execute; fail it so the billing goroutine performs the second call,
	// which stays blocked on the gate until the test has simulated gin's
	// context reuse.
	mockCounter.EXPECT().Usage(mock.Anything).Return((*token.Usage)(nil), errors.New("not computed yet")).Once()
	mockCounter.EXPECT().Usage(mock.Anything).RunAndReturn(func(context.Context) (*token.Usage, error) {
		<-gate
		return &token.Usage{PromptTokens: 2, TotalTokens: 2}, nil
	}).Once()
	tester.mocks.tokenCounterFactory.EXPECT().
		NewEmbedding(token.CreateParam{Endpoint: upstream.URL, Model: "provider-model"}).
		Return(mockCounter).Once()

	tester.mocks.openAIComp.EXPECT().
		RecordUsageFromTokenUsage(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, _ string, _ *types.Model, _ string, _ *token.Usage, tokenID int64) error {
			billedTokenID <- tokenID
			return nil
		}).Maybe()

	req := &types.EmbeddingRequest{}
	req.Model = "provider-model"
	req.Input = openai.EmbeddingNewParamsInputUnion{OfString: openai.String("hello world")}

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader([]byte(`{"model":"test-model","input":"hello world"}`)))
	c.Request.Header.Set("Content-Type", "application/json")

	meta := &types.RequestMetadata{
		Protocol:   string(types.ProtocolChat),
		Task:       "embedding",
		Model:      "test-model",
		TenantID:   "testuuid",
		UserID:     "testuser",
		ParsedBody: req,
	}
	h := &embeddingPipelineHandler{handler: tester.handler}
	require.NoError(t, h.Execute(c, meta, &types.RequestPlan{ModelTarget: modelTarget}))

	// Simulate gin pooling the context out and handing it to the next request
	// before the async goroutine reads the API key ID.
	httpbase.SetCurrentTokenID(c, 222)
	close(gate)

	select {
	case tokenID := <-billedTokenID:
		require.Equal(t, int64(111), tokenID, "usage must be attributed to the API key ID captured before the goroutine started")
	case <-time.After(2 * time.Second):
		t.Fatal("expected the usage to be billed with the original API key ID")
	}
}
