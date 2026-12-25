package component

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	mockdatabase "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/aigateway/sample"
	aigatewaytypes "opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type policyCapturingSampleProvider struct {
	policy                aigatewaytypes.SampleExecutionPolicy
	capturedDeadline      time.Time
	capturedClientTimeout time.Duration
}

func (*policyCapturingSampleProvider) Supports(string) bool { return true }

func (p *policyCapturingSampleProvider) ExecutionPolicy(aigatewaytypes.SampleKind) (aigatewaytypes.SampleExecutionPolicy, error) {
	return p.policy, nil
}

func (p *policyCapturingSampleProvider) Execute(ctx context.Context, _ aigatewaytypes.SampleKind, input aigatewaytypes.SampleInput, client aigatewaytypes.HTTPDoer) (*aigatewaytypes.SampleExecutionResult, error) {
	p.capturedDeadline, _ = ctx.Deadline()
	p.capturedClientTimeout = client.(*http.Client).Timeout
	return &aigatewaytypes.SampleExecutionResult{
		Request:    &aigatewaytypes.SampleRequest{Endpoint: input.Endpoint, Headers: input.Headers},
		StatusCode: http.StatusOK,
		Status:     "200 OK",
	}, nil
}

func TestValidateHealthCheckEndpoint(t *testing.T) {
	mc := &llmServiceComponentImpl{sampleRegistry: sample.NewDefaultRegistry()}
	require.NoError(t, mc.validateHealthCheckEndpoint(types.UpstreamConfig{URL: "https://api.example.com/v1/embeddings", IsFullURL: false, Source: types.UpstreamSourceExternal, SupportedEndpoints: nil}, false))
	require.NoError(t, mc.validateHealthCheckEndpoint(types.UpstreamConfig{URL: "https://api.example.com/v1/chat/completions", IsFullURL: true, Source: types.UpstreamSourceExternal, SupportedEndpoints: nil}, true))
	require.NoError(t, mc.validateHealthCheckEndpoint(types.UpstreamConfig{URL: "https://api.example.com/v1/responses", IsFullURL: true, Source: types.UpstreamSourceExternal, SupportedEndpoints: nil}, true))

	err := mc.validateHealthCheckEndpoint(types.UpstreamConfig{URL: "https://api.example.com/v1/ocr", IsFullURL: true, Source: types.UpstreamSourceExternal, SupportedEndpoints: nil}, true)
	require.Error(t, err)
	customErr, ok := errorx.GetFirstCustomError(err)
	require.True(t, ok)
	require.ErrorIs(t, customErr, errorx.ErrUpstreamHealthCheckNotSupported)

	customRegistry := sample.NewRegistry(&policyCapturingSampleProvider{})
	customComponent := &llmServiceComponentImpl{sampleRegistry: customRegistry}
	require.NoError(t, customComponent.validateHealthCheckEndpoint(types.UpstreamConfig{URL: "https://api.example.com/v1/ocr", IsFullURL: true, Source: types.UpstreamSourceExternal, SupportedEndpoints: nil}, true))
}

func TestParseAuthHeader(t *testing.T) {
	t.Run("empty returns empty map", func(t *testing.T) {
		headers, err := parseAuthHeader("")
		require.NoError(t, err)
		require.Empty(t, headers)
	})
	t.Run("json object", func(t *testing.T) {
		headers, err := parseAuthHeader(`{"Authorization":"Bearer secret","X-Api-Key":"key123"}`)
		require.NoError(t, err)
		require.Equal(t, "Bearer secret", headers["Authorization"])
		require.Equal(t, "key123", headers["X-Api-Key"])
	})
	t.Run("bare bearer string", func(t *testing.T) {
		headers, err := parseAuthHeader("Bearer mytoken")
		require.NoError(t, err)
		require.Equal(t, "Bearer mytoken", headers["Authorization"])
	})
	t.Run("whitespace only", func(t *testing.T) {
		headers, err := parseAuthHeader("   ")
		require.NoError(t, err)
		require.Empty(t, headers)
	})
}

func TestDoUpstreamTestUsesProviderExecutionPolicy(t *testing.T) {
	provider := &policyCapturingSampleProvider{policy: aigatewaytypes.SampleExecutionPolicy{Timeout: 2 * time.Minute}}
	result, err := doUpstreamCheck(context.Background(), provider, upstreamCheckParams{url: "https://api.example.com/v1/test", modelName: "model"})
	require.NoError(t, err)
	require.True(t, result.OK)
	require.Equal(t, 2*time.Minute, provider.capturedClientTimeout)
	require.WithinDuration(t, time.Now().Add(2*time.Minute), provider.capturedDeadline, time.Second)
}

func TestDoUpstreamTest_ASRUsesInputAudio(t *testing.T) {
	var captured []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer srv.Close()

	url := srv.URL + "/v1/chat/completions"
	tasks := []string{"auto-speech-recognition"}
	result, err := doUpstreamCheck(context.Background(), mustSampleProvider(t, url), upstreamCheckParams{url: url, modelName: "qwen3-asr-flash", tasks: tasks})
	require.NoError(t, err)
	require.True(t, result.OK)

	var body struct {
		Messages []struct {
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(captured, &body))
	require.Len(t, body.Messages, 1)
	require.Len(t, body.Messages[0].Content, 1)
	require.Equal(t, "input_audio", body.Messages[0].Content[0]["type"])
}

func TestLLMServiceComponent_CheckUpstream_ASRResolvesTasks(t *testing.T) {
	var captured []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer srv.Close()

	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(42)).Return(&database.Upstream{
		ID:          42,
		LLMConfigID: 7,
		URL:         srv.URL + "/v1/chat/completions",
		ModelName:   "qwen3-asr-flash",
	}, nil)

	llmConfigStore := mockdatabase.NewMockLLMConfigStore(t)
	llmConfigStore.EXPECT().GetByID(ctx, int64(7)).Return(&database.LLMConfig{
		ID:       7,
		Metadata: map[string]any{"tasks": []any{"auto-speech-recognition"}},
	}, nil)

	mc := &llmServiceComponentImpl{
		upstreamStore:  upstreamStore,
		llmConfigStore: llmConfigStore,
		sampleRegistry: sample.NewDefaultRegistry(),
	}
	result, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 42})
	require.NoError(t, err)
	require.True(t, result.OK)

	var body struct {
		Messages []struct {
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(captured, &body))
	require.Len(t, body.Messages, 1)
	require.Equal(t, "input_audio", body.Messages[0].Content[0]["type"])
}

func mustSampleProvider(t *testing.T, url string) aigatewaytypes.SampleProvider {
	t.Helper()
	provider, ok := sample.NewDefaultRegistry().Find(url)
	require.True(t, ok)
	return provider
}

func TestLLMServiceComponent_CheckUpstream_ChatCompletions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()

	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(42)).Return(&database.Upstream{
		ID:         42,
		URL:        srv.URL + "/v1/chat/completions",
		ModelName:  "gpt-4",
		AuthHeader: `{"Authorization":"Bearer secret"}`,
	}, nil)

	mc := &llmServiceComponentImpl{
		upstreamStore:  upstreamStore,
		sampleRegistry: sample.NewDefaultRegistry(),
	}
	result, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 42})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.OK)
	require.Contains(t, result.Content, "ok")
}

func TestLLMServiceComponent_CheckUpstream_Responses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"output":[{"content":[{"type":"output_text","text":"resp"}]}]}`))
	}))
	defer srv.Close()

	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(43)).Return(&database.Upstream{
		ID:         43,
		URL:        srv.URL + "/v1/responses",
		ModelName:  "gpt-4o",
		AuthHeader: "",
	}, nil)

	mc := &llmServiceComponentImpl{
		upstreamStore:  upstreamStore,
		sampleRegistry: sample.NewDefaultRegistry(),
	}
	result, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 43})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.OK)
	require.Contains(t, result.Content, "resp")
}

func TestLLMServiceComponent_CheckUpstream_Realtime(t *testing.T) {
	var gotModel string
	done := make(chan struct{})
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The probe dials ws://<upstream>/v1/realtime?model=<upstream model>.
		gotModel = r.URL.Query().Get("model")
		conn, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			_ = conn.Close()
		}
		close(done)
	}))
	defer srv.Close()

	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(45)).Return(&database.Upstream{
		ID:        45,
		URL:       srv.URL + "/v1/realtime",
		ModelName: "qwen3-asr-flash-realtime",
		SupportedEndpoints: map[types.ApiFormat]string{
			types.ApiFormatRealtime: "",
		},
	}, nil)

	mc := &llmServiceComponentImpl{
		upstreamStore:  upstreamStore,
		sampleRegistry: sample.NewDefaultRegistry(),
	}
	result, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 45})
	<-done
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "qwen3-asr-flash-realtime", gotModel)
	// A successful WebSocket upgrade is 101 Switching Protocols, not 2xx.
	require.Equal(t, http.StatusSwitchingProtocols, result.Status)
	require.True(t, result.OK)
	require.Contains(t, result.Content, "realtime.handshake")
}

func TestLLMServiceComponent_CheckUpstream_UnsupportedEndpoint(t *testing.T) {
	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(44)).Return(&database.Upstream{
		ID:        44,
		URL:       "https://api.example.com/v1/ocr",
		ModelName: "text-embedding",
	}, nil)

	mc := &llmServiceComponentImpl{
		upstreamStore:  upstreamStore,
		sampleRegistry: sample.NewDefaultRegistry(),
	}
	_, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 44})
	require.Error(t, err)
	// The unsupported endpoint error must be an errorx custom error so the
	// handler can map it to a 422 response instead of 500.
	customErr, ok := errorx.GetFirstCustomError(err)
	require.True(t, ok, "expected an errorx custom error for unsupported endpoint")
	require.ErrorIs(t, customErr, errorx.ErrUpstreamConnectionCheckNotSupported)
}

// fakeAIGatewayPoster records the internal request the component delegates an
// edge upstream test to.
type fakeAIGatewayPoster struct {
	path   string
	err    error
	result *types.CheckUpstreamResult
}

func (f *fakeAIGatewayPoster) Post(_ context.Context, path string, _ interface{}, outObj interface{}) error {
	f.path = path
	if f.err != nil {
		return f.err
	}
	resp, ok := outObj.(*edgeUpstreamTestResponse)
	if !ok {
		return fmt.Errorf("unexpected out object %T", outObj)
	}
	resp.Data = f.result
	return nil
}

// fakeStatusPoster returns a gateway HTTP status error, as *rpc.HttpClient
// does for a non-200 response.
type fakeStatusPoster struct {
	status int
}

func (f *fakeStatusPoster) Post(context.Context, string, interface{}, interface{}) error {
	return &rpc.HTTPStatusError{Path: "/api/v1/internal/edge/upstreams/48/test", StatusCode: f.status}
}

func TestLLMServiceComponent_CheckUpstream_EdgeDelegatesToAIGateway(t *testing.T) {
	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(46)).Return(&database.Upstream{
		ID:        46,
		URL:       "http://127.0.0.1:18080/edge/nodes/node-1/v1/chat/completions",
		ModelName: "local-gen",
		Source:    types.UpstreamSourceLite,
		IsFullURL: true,
	}, nil)

	want := &types.CheckUpstreamResult{OK: true, Status: http.StatusOK, Content: "hi"}
	poster := &fakeAIGatewayPoster{result: want}
	mc := &llmServiceComponentImpl{
		upstreamStore:   upstreamStore,
		sampleRegistry:  sample.NewDefaultRegistry(),
		aigatewayClient: poster,
	}
	result, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 46})
	require.NoError(t, err)
	require.Same(t, want, result)
	// The test must run in the gateway, which owns the relay the upstream URL
	// points at, not against the relay address from this process.
	require.Equal(t, "/api/v1/internal/edge/upstreams/46/test", poster.path)
}

func TestLLMServiceComponent_CheckUpstream_EdgeGatewayUnprobeable(t *testing.T) {
	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(48)).Return(&database.Upstream{
		ID:        48,
		URL:       "http://127.0.0.1:18080/edge/nodes/node-1/v1/chat/completions",
		ModelName: "local-gen",
		Source:    types.UpstreamSourceLite,
		IsFullURL: true,
	}, nil)

	mc := &llmServiceComponentImpl{
		upstreamStore:   upstreamStore,
		sampleRegistry:  sample.NewDefaultRegistry(),
		aigatewayClient: &fakeStatusPoster{status: http.StatusUnprocessableEntity},
	}
	_, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 48})
	// An unprobeable protocol stays a 422 client error rather than a 500.
	customErr, ok := errorx.GetFirstCustomError(err)
	require.True(t, ok, "expected an errorx custom error for an unprobeable edge upstream")
	require.ErrorIs(t, customErr, errorx.ErrUpstreamConnectionCheckNotSupported)
}

func TestLLMServiceComponent_CheckUpstream_EdgeGatewayUnreachable(t *testing.T) {
	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(49)).Return(&database.Upstream{
		ID:        49,
		URL:       "http://127.0.0.1:18080/edge/nodes/node-1/v1/chat/completions",
		ModelName: "local-gen",
		Source:    types.UpstreamSourceLite,
		IsFullURL: true,
	}, nil)

	mc := &llmServiceComponentImpl{
		upstreamStore:   upstreamStore,
		sampleRegistry:  sample.NewDefaultRegistry(),
		aigatewayClient: &fakeAIGatewayPoster{err: errors.New("connection refused")},
	}
	_, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 49})
	require.ErrorContains(t, err, "test edge upstream through aigateway")
}

func TestLLMServiceComponent_CheckUpstream_EdgeWithoutGatewayClient(t *testing.T) {
	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(50)).Return(&database.Upstream{
		ID:        50,
		URL:       "http://127.0.0.1:18080/edge/nodes/node-1/v1/chat/completions",
		ModelName: "local-gen",
		Source:    types.UpstreamSourceLite,
		IsFullURL: true,
	}, nil)

	mc := &llmServiceComponentImpl{upstreamStore: upstreamStore}
	_, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 50})
	require.ErrorContains(t, err, "not configured")
}

func TestLLMServiceComponent_CheckUpstreamUsesComponentRegistry(t *testing.T) {
	ctx := context.Background()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(47)).Return(&database.Upstream{
		ID:        47,
		URL:       "https://api.example.com/v1/custom",
		ModelName: "custom-model",
	}, nil)
	provider := &policyCapturingSampleProvider{
		policy: aigatewaytypes.SampleExecutionPolicy{Timeout: time.Minute},
	}
	mc := &llmServiceComponentImpl{
		upstreamStore:  upstreamStore,
		sampleRegistry: sample.NewRegistry(provider),
	}

	result, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 47})
	require.NoError(t, err)
	require.True(t, result.OK)
}

func TestLLMServiceComponent_CheckUpstream_EmptyURL(t *testing.T) {
	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(45)).Return(&database.Upstream{
		ID:        45,
		URL:       "  ",
		ModelName: "gpt-4",
	}, nil)

	mc := &llmServiceComponentImpl{
		upstreamStore: upstreamStore,
	}
	_, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 45})
	require.Error(t, err)
}

func TestLLMServiceComponent_CheckUpstream_EmptyModelName(t *testing.T) {
	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(46)).Return(&database.Upstream{
		ID:        46,
		URL:       "https://api.example.com/v1/chat/completions",
		ModelName: "",
	}, nil)

	mc := &llmServiceComponentImpl{
		upstreamStore: upstreamStore,
	}
	_, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 46})
	require.Error(t, err)
}

func TestLLMServiceComponent_CheckUpstream_NotFound(t *testing.T) {
	ctx := context.TODO()
	upstreamStore := mockdatabase.NewMockUpstreamStore(t)
	upstreamStore.EXPECT().GetByID(ctx, int64(99)).Return(nil, fmt.Errorf("record not found"))

	mc := &llmServiceComponentImpl{
		upstreamStore: upstreamStore,
	}
	_, err := mc.CheckUpstream(ctx, &types.CheckUpstreamReq{ID: 99})
	require.Error(t, err)
}

func TestValidateAPIFormat(t *testing.T) {
	t.Run("empty declaration is allowed", func(t *testing.T) {
		require.NoError(t, validateAPIFormat("https://api.example.com/v1", false, nil))
		require.NoError(t, validateAPIFormat("https://api.example.com/v1", true, nil))
	})

	t.Run("valid declarations", func(t *testing.T) {
		require.NoError(t, validateAPIFormat("https://api.example.com/v1", false, map[types.ApiFormat]string{"chat": "", "responses": "", "messages": ""}))
		require.NoError(t, validateAPIFormat("https://api.example.com/v1", true, map[types.ApiFormat]string{" chat ": ""}))
		require.NoError(t, validateAPIFormat("https://api.example.com/v1", true, map[types.ApiFormat]string{"chat": "", "messages": "https://api.deepseek.com/anthropic"}))
	})

	t.Run("invalid key rejected", func(t *testing.T) {
		err := validateAPIFormat("https://api.example.com/v1", false, map[types.ApiFormat]string{"chat": "", "embeddings": ""})
		require.Error(t, err)
	})

	t.Run("endpoint override must be a valid http(s) URL", func(t *testing.T) {
		require.Error(t, validateAPIFormat("https://api.example.com/v1", false, map[types.ApiFormat]string{"messages": "not-a-url"}))
		require.Error(t, validateAPIFormat("https://api.example.com/v1", false, map[types.ApiFormat]string{"messages": "ftp://x/y"}))
		require.NoError(t, validateAPIFormat("https://api.example.com/v1", false, map[types.ApiFormat]string{"messages": "https://api.deepseek.com/anthropic"}))
	})

	t.Run("base URL must not end with a protocol resource path", func(t *testing.T) {
		require.Error(t, validateAPIFormat("https://api.example.com/v1/chat/completions", false, nil))
		require.Error(t, validateAPIFormat("https://api.example.com/v1/responses", false, nil))
		require.Error(t, validateAPIFormat("https://api.deepseek.com/anthropic/messages", false, map[types.ApiFormat]string{"messages": ""}))
		require.NoError(t, validateAPIFormat("https://api.example.com/v1", false, nil))
		require.NoError(t, validateAPIFormat("https://api.example.com/api", false, nil))
		// A terminal /anthropic is a namespace prefix, not a resource path:
		// it is a valid base URL (the gateway appends /v1/messages), and the
		// migration-shaped rows stay updatable.
		require.NoError(t, validateAPIFormat("https://vpc.example.com/compatible-mode/apps/anthropic", false, map[types.ApiFormat]string{"messages": ""}))
		// Full-URL mode is exempt: that is exactly what the toggle is for.
		require.NoError(t, validateAPIFormat("https://api.example.com/v1/chat/completions", true, map[types.ApiFormat]string{"chat": ""}))
	})

	t.Run("realtime accepts WebSocket endpoint overrides", func(t *testing.T) {
		require.NoError(t, validateAPIFormat("https://dashscope.aliyuncs.com/api-ws/v1", false, map[types.ApiFormat]string{"realtime": ""}))
		require.NoError(t, validateAPIFormat("https://dashscope.aliyuncs.com/api-ws/v1", false, map[types.ApiFormat]string{
			"realtime": "wss://dashscope.aliyuncs.com/api-ws/v1/realtime",
		}))
		require.NoError(t, validateAPIFormat("https://dashscope.aliyuncs.com/api-ws/v1", false, map[types.ApiFormat]string{
			"realtime": "https://dashscope.aliyuncs.com/api-ws/v1/realtime",
		}))
		require.Error(t, validateAPIFormat("https://dashscope.aliyuncs.com/api-ws/v1", false, map[types.ApiFormat]string{
			"realtime": "ftp://dashscope.aliyuncs.com/api-ws/v1/realtime",
		}))
		// A base URL must not end with the realtime resource path; the full
		// URL mode is the complete-endpoint form.
		require.Error(t, validateAPIFormat("https://dashscope.aliyuncs.com/api-ws/v1/realtime", false, nil))
		require.NoError(t, validateAPIFormat("https://dashscope.aliyuncs.com/api-ws/v1/realtime", true, map[types.ApiFormat]string{"realtime": ""}))
	})

	t.Run("full URL cannot serve responses from the main URL", func(t *testing.T) {
		err := validateAPIFormat("https://api.example.com/v1/chat/completions", true, map[types.ApiFormat]string{"chat": "", "responses": ""})
		require.Error(t, err)
		// Migration-backfilled rows whose main URL IS the responses endpoint
		// stay updatable.
		require.NoError(t, validateAPIFormat("https://api.example.com/v1/responses", true, map[types.ApiFormat]string{"responses": ""}))
		// With its own endpoint, responses is fine next to a full main URL.
		require.NoError(t, validateAPIFormat("https://api.example.com/v1/chat/completions", true, map[types.ApiFormat]string{
			"chat":      "",
			"responses": "https://responses.example.com/v1/responses",
		}))
	})

	t.Run("full URL allows at most one format without its own endpoint", func(t *testing.T) {
		err := validateAPIFormat("https://api.example.com/v1", true, map[types.ApiFormat]string{"chat": "", "responses": ""})
		require.Error(t, err)
		require.NoError(t, validateAPIFormat("https://api.example.com/v1", true, map[types.ApiFormat]string{"chat": ""}))
	})
}

func TestNormalizeSupportedEndpoints(t *testing.T) {
	require.Nil(t, normalizeSupportedEndpoints(nil))
	require.Nil(t, normalizeSupportedEndpoints(map[types.ApiFormat]string{"": "", "  ": " "}))
	require.Nil(t, normalizeSupportedEndpoints(map[types.ApiFormat]string{}))
	require.Equal(t, map[types.ApiFormat]string{"chat": "", "responses": "https://x.example.com/v1/responses"},
		normalizeSupportedEndpoints(map[types.ApiFormat]string{" Chat ": "", "responses": " https://x.example.com/v1/responses "}))
}
