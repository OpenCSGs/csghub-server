package sample

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestDashScopeTTSProvider(t *testing.T) {
	p := newDashScopeTTSProvider()
	native := "https://dashscope.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation"
	require.True(t, p.Supports(native))
	require.True(t, p.Supports("https://proxy.example.com/api/v1/services/aigc/multimodal-generation/generation"))
	require.False(t, p.Supports("https://example.com/v1/audio/speech"))

	// L7 probe targets the host's /models endpoint.
	l7, err := p.Build(types.SampleKindL7API, types.SampleInput{Endpoint: native, Headers: http.Header{}})
	require.NoError(t, err)
	require.Equal(t, http.MethodGet, l7.Method)
	require.Equal(t, "https://dashscope.aliyuncs.com/models", l7.Endpoint)

	// Inference probe builds the DashScope-native body.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		var body struct {
			Model string `json:"model"`
			Input struct {
				Text  string `json:"text"`
				Voice string `json:"voice"`
			} `json:"input"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "qwen3-tts-flash", body.Model)
		require.NotEmpty(t, body.Input.Text)
		require.Equal(t, "Cherry", body.Input.Voice)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output":{"audio":{"url":"https://example.com/a.wav"}}}`))
	}))
	defer server.Close()

	input := types.SampleInput{
		Endpoint: server.URL + "/api/v1/services/aigc/multimodal-generation/generation",
		Model:    "qwen3-tts-flash",
		Headers:  http.Header{},
	}
	result, err := p.Execute(context.Background(), types.SampleKindInference, input, server.Client())
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, result.StatusCode)
	require.NoError(t, result.Error)
}
