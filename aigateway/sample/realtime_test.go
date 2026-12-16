package sample

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestRealtimeProviderSupports(t *testing.T) {
	provider := newRealtimeProvider()
	for _, endpoint := range []string{
		"https://api.openai.com/v1/realtime",
		"wss://dashscope.aliyuncs.com/api-ws/v1/realtime",
		"ws://model-gateway:8080/v1/realtime",
		"dashscope.aliyuncs.com/api-ws/v1/realtime",
	} {
		require.True(t, provider.Supports(endpoint), endpoint)
	}
	for _, endpoint := range []string{
		"https://api.openai.com/v1/chat/completions",
		"https://api.openai.com/v1/realtime/events",
		"https://api.openai.com/v1/realtim",
		"",
	} {
		require.False(t, provider.Supports(endpoint), endpoint)
	}
}

func TestRealtimeProviderBuildInference(t *testing.T) {
	provider := newRealtimeProvider()
	request, err := provider.Build(types.SampleKindInference, sampleInput(
		"https://dashscope.aliyuncs.com/api-ws/v1/realtime", "qwen3-asr-flash-realtime"))
	require.NoError(t, err)
	require.Equal(t, http.MethodGet, request.Method)
	// http(s) is normalized to the WebSocket scheme the runtime dials.
	require.Equal(t, "wss://dashscope.aliyuncs.com/api-ws/v1/realtime?model=qwen3-asr-flash-realtime", request.Endpoint)
	require.Equal(t, "Bearer test-token", request.Headers.Get("Authorization"))
	require.Empty(t, request.Body)
}

func TestRealtimeProviderBuildL7UsesHTTP(t *testing.T) {
	provider := newRealtimeProvider()
	request, err := provider.Build(types.SampleKindL7API, sampleInput(
		"wss://dashscope.aliyuncs.com/api-ws/v1/realtime", "qwen3-asr-flash-realtime"))
	require.NoError(t, err)
	require.Equal(t, http.MethodGet, request.Method)
	// The L7 probe is a plain HTTP GET, so the ws scheme is converted.
	require.Equal(t, "https://dashscope.aliyuncs.com/api-ws/v1/models", request.Endpoint)
}

func TestRealtimeProviderExecuteHandshake(t *testing.T) {
	var (
		gotAuth  string
		gotModel string
	)
	done := make(chan struct{})
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotModel = r.URL.Query().Get("model")
		conn, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			_ = conn.Close()
		}
		close(done)
	}))
	defer server.Close()

	provider := newRealtimeProvider()
	result, err := provider.Execute(context.Background(), types.SampleKindInference, types.SampleInput{
		Endpoint: server.URL + "/v1/realtime",
		Headers:  sampleInput("", "model").Headers,
		Model:    "qwen3-asr-flash-realtime",
	}, sampleHTTPDoer(func(*http.Request) (*http.Response, error) {
		t.Fatal("realtime probes must not use the HTTP client")
		return nil, nil
	}))
	require.NoError(t, err)
	<-done
	require.Equal(t, "Bearer test-token", gotAuth)
	require.Equal(t, "qwen3-asr-flash-realtime", gotModel)
	require.NoError(t, result.Error)
	require.Equal(t, http.StatusSwitchingProtocols, result.StatusCode)
	require.Equal(t, "101 Switching Protocols", result.Status)
	require.Contains(t, string(result.ResponseBody), "realtime.handshake")
	require.Equal(t, "ws://"+strings.TrimPrefix(server.URL, "http://")+"/v1/realtime?model=qwen3-asr-flash-realtime", result.Request.Endpoint)
}

func TestRealtimeProviderExecuteHandshakeRejected(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"InvalidApiKey","message":"invalid key"}`))
	}))
	defer server.Close()

	provider := newRealtimeProvider()
	result, err := provider.Execute(context.Background(), types.SampleKindInference, types.SampleInput{
		Endpoint: server.URL + "/v1/realtime",
		Headers:  sampleInput("", "model").Headers,
		Model:    "qwen3-asr-flash-realtime",
	}, nil)
	require.NoError(t, err)
	// A rejected handshake keeps the HTTP status and vendor body so the admin
	// connection test shows why the upstream refused the upgrade.
	require.NoError(t, result.Error)
	require.Equal(t, http.StatusUnauthorized, result.StatusCode)
	require.Equal(t, "401 Unauthorized", result.Status)
	require.Contains(t, string(result.ResponseBody), "InvalidApiKey")
}

func TestRealtimeProviderRejectsInvalidSuccessfulHandshake(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusSwitchingProtocols} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
			defer server.Close()
			result, err := newRealtimeProvider().Execute(context.Background(), types.SampleKindInference, types.SampleInput{Endpoint: server.URL + "/v1/realtime"}, nil)
			require.NoError(t, err)
			require.Error(t, result.Error)
			require.Equal(t, status, result.StatusCode)
		})
	}
}

func TestRealtimeProviderExecuteNetworkError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	endpoint := server.URL + "/v1/realtime"
	server.Close()

	provider := newRealtimeProvider()
	result, err := provider.Execute(context.Background(), types.SampleKindInference, types.SampleInput{
		Endpoint: endpoint,
		Headers:  sampleInput("", "model").Headers,
		Model:    "any",
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, result.Request)
	require.Error(t, result.Error)
}

func TestRealtimeProviderL7FallsBackWhenModelsIsUnsupported(t *testing.T) {
	provider := newRealtimeProvider()
	result, err := provider.Execute(context.Background(), types.SampleKindL7API, types.SampleInput{
		Endpoint: "wss://dashscope.aliyuncs.com/api-ws/v1/realtime",
		Headers:  sampleInput("", "model").Headers,
	}, sampleHTTPDoer(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "https://dashscope.aliyuncs.com/api-ws/v1/models", req.URL.String())
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
	}))
	require.NoError(t, err)
	require.Equal(t, http.StatusNotFound, result.StatusCode)
	require.True(t, result.InferenceFallbackRequired)
}

func TestRealtimeDialURL(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		model   string
		want    string
		wantErr string
	}{
		{name: "https to wss", raw: "https://api.openai.com/v1/realtime", model: "gpt-realtime", want: "wss://api.openai.com/v1/realtime?model=gpt-realtime"},
		{name: "http to ws", raw: "http://model-gateway:8080/v1/realtime", model: "omni", want: "ws://model-gateway:8080/v1/realtime?model=omni"},
		{name: "bare host defaults to wss", raw: "dashscope.aliyuncs.com/api-ws/v1/realtime", model: "asr", want: "wss://dashscope.aliyuncs.com/api-ws/v1/realtime?model=asr"},
		{name: "overrides existing model", raw: "wss://host/v1/realtime?model=old", model: "new", want: "wss://host/v1/realtime?model=new"},
		{name: "keeps model when empty", raw: "wss://host/v1/realtime?model=kept", model: "", want: "wss://host/v1/realtime?model=kept"},
		{name: "rejects empty", raw: " ", wantErr: "empty"},
		{name: "rejects non websocket scheme", raw: "ftp://host/v1/realtime", wantErr: "unsupported"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := realtimeDialURL(test.raw, test.model)
			if test.wantErr != "" {
				require.ErrorContains(t, err, test.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.want, got)
		})
	}
}
