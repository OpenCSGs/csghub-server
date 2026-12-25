package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

type testRetryResponseWriter struct {
	headers    http.Header
	body       bytes.Buffer
	statusCode int
}

func newTestRetryResponseWriter() *testRetryResponseWriter {
	return &testRetryResponseWriter{
		headers: make(http.Header),
	}
}

func (w *testRetryResponseWriter) Header() http.Header {
	return w.headers
}

func (w *testRetryResponseWriter) WriteHeader(statusCode int) {
	w.statusCode = statusCode
}

func (w *testRetryResponseWriter) Write(data []byte) (int, error) {
	if w.statusCode == 0 {
		w.statusCode = http.StatusOK
	}
	return w.body.Write(data)
}

func (w *testRetryResponseWriter) Flush() {}

func (w *testRetryResponseWriter) ClearBuffer() {}

func TestShouldRetryChatAttempt(t *testing.T) {
	require.False(t, shouldRetryChatAttempt(http.StatusOK, false))
	require.False(t, shouldRetryChatAttempt(http.StatusBadRequest, false))
	require.True(t, shouldRetryChatAttempt(http.StatusUnauthorized, false))
	require.True(t, shouldRetryChatAttempt(http.StatusNotFound, false))
	require.True(t, shouldRetryChatAttempt(http.StatusTooManyRequests, false))
	require.True(t, shouldRetryChatAttempt(http.StatusBadGateway, false))
	require.True(t, shouldRetryChatAttempt(http.StatusServiceUnavailable, false))
	require.True(t, shouldRetryChatAttempt(http.StatusGatewayTimeout, false))
	require.False(t, shouldRetryChatAttempt(http.StatusBadGateway, true))
}

func TestChatRetryResponseWriter_BuffersFailedAttemptUntilReplay(t *testing.T) {
	downstream := newTestRetryResponseWriter()
	writer := newChatRetryResponseWriter(downstream)

	writer.WriteHeader(http.StatusBadGateway)
	_, err := writer.Write([]byte(`gateway error body`))

	require.NoError(t, err)
	require.Equal(t, 0, downstream.statusCode)
	require.Empty(t, downstream.body.String())
	require.False(t, writer.StreamStarted())
	require.NoError(t, writer.ReplayBufferedResponse())
	require.Equal(t, http.StatusBadGateway, downstream.statusCode)
	require.Equal(t, `gateway error body`, downstream.body.String())
}

func TestChatRetryResponseWriter_RecordsPassthroughErrorBody(t *testing.T) {
	downstream := newTestRetryResponseWriter()
	writer := newChatRetryResponseWriter(downstream)

	// 400 is a client-argument error: not buffered, streamed straight to the
	// client, but its body must still be recorded for diagnostic logging.
	writer.WriteHeader(http.StatusBadRequest)
	_, err := writer.Write([]byte(`{"error":{"message":"bad request"}}`))
	require.NoError(t, err)

	require.Equal(t, http.StatusBadRequest, downstream.statusCode)
	require.Equal(t, `{"error":{"message":"bad request"}}`, downstream.body.String())
	require.Equal(t, `{"error":{"message":"bad request"}}`, writer.responseBodyForLog())
}

func TestChatRetryResponseWriter_ErrorBodyCaptureLimit(t *testing.T) {
	downstream := newTestRetryResponseWriter()
	writer := newChatRetryResponseWriter(downstream)

	writer.WriteHeader(http.StatusBadRequest)
	big := strings.Repeat("x", chatErrorBodyCaptureLimit+2048)
	_, err := writer.Write([]byte(big))
	require.NoError(t, err)

	require.Equal(t, chatErrorBodyCaptureLimit, writer.errorBody.Len(),
		"error body capture must stop at the capture limit")
	require.Equal(t, big[:chatErrorBodyCaptureLimit], writer.responseBodyForLog())
	// The client must still receive the original, untruncated response body.
	require.Equal(t, big, downstream.body.String(),
		"diagnostics capture must not truncate the passthrough response")
}

func TestChatRetryResponseWriter_DoesNotRecordSuccessBody(t *testing.T) {
	downstream := newTestRetryResponseWriter()
	writer := newChatRetryResponseWriter(downstream)

	writer.WriteHeader(http.StatusOK)
	_, err := writer.Write([]byte(`{"choices":[]}`))
	require.NoError(t, err)

	require.Empty(t, writer.responseBodyForLog())
}

func TestBuildChatAttemptTargets(t *testing.T) {
	targets := buildChatAttemptTargets(
		commontypes.UpstreamConfig{ID: 1, URL: "https://api.example.com/node-b/v1/chat/completions", Enabled: true, ModelName: "provider-model-b"},
		[]commontypes.UpstreamConfig{
			{ID: 1, URL: "https://api.example.com/node-b/v1/chat/completions", Enabled: true, ModelName: "provider-model-b"},
			{ID: 2, URL: "https://api.example.com/node-a/v1/chat/completions", Enabled: true, ModelName: "provider-model-a"},
		},
		2,
	)
	require.Equal(t, []commontypes.UpstreamConfig{
		{ID: 2, URL: "https://api.example.com/node-a/v1/chat/completions", Enabled: true, ModelName: "provider-model-a"},
	}, targets)
}

func TestBuildChatAttemptTargets_RespectMaxFallbackAttempts(t *testing.T) {
	targets := buildChatAttemptTargets(
		commontypes.UpstreamConfig{ID: 1, URL: "https://api.example.com/node-d/v1/chat/completions", Enabled: true},
		[]commontypes.UpstreamConfig{
			{ID: 1, URL: "https://api.example.com/node-d/v1/chat/completions", Enabled: true},
			{ID: 2, URL: "https://api.example.com/node-c/v1/chat/completions", Enabled: true, ModelName: "provider-model-c"},
			{ID: 3, URL: "https://api.example.com/node-b/v1/chat/completions", Enabled: true},
			{ID: 4, URL: "https://api.example.com/node-a/v1/chat/completions", Enabled: true},
			{ID: 5, URL: "https://api.example.com/node-a/v1/chat/completions", Enabled: true},
		},
		2,
	)
	require.Equal(t, []commontypes.UpstreamConfig{
		{ID: 2, URL: "https://api.example.com/node-c/v1/chat/completions", Enabled: true, ModelName: "provider-model-c"},
		{ID: 3, URL: "https://api.example.com/node-b/v1/chat/completions", Enabled: true},
	}, targets)
}

func TestBuildChatAttemptTargets_DisableFallbacks(t *testing.T) {
	targets := buildChatAttemptTargets(
		commontypes.UpstreamConfig{ID: 1, URL: "https://api.example.com/node-b/v1/chat/completions", Enabled: true},
		[]commontypes.UpstreamConfig{
			{ID: 1, URL: "https://api.example.com/node-b/v1/chat/completions", Enabled: true},
			{ID: 2, URL: "https://api.example.com/node-a/v1/chat/completions", Enabled: true},
		},
		0,
	)
	require.Empty(t, targets)
}

func TestRewriteResponsesURLToChatCompletions(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		expected  string
		rewritten bool
	}{
		{
			name:      "openai responses",
			input:     "https://api.openai.com/v1/responses",
			expected:  "https://api.openai.com/v1/chat/completions",
			rewritten: true,
		},
		{
			name:      "azure responses with query",
			input:     "https://example.openai.azure.com/openai/deployments/gpt/responses?api-version=2026-01-01-preview",
			expected:  "https://example.openai.azure.com/openai/deployments/gpt/chat/completions?api-version=2026-01-01-preview",
			rewritten: true,
		},
		{
			name:      "trailing slash",
			input:     "https://api.openai.com/v1/responses/",
			expected:  "https://api.openai.com/v1/chat/completions",
			rewritten: true,
		},
		{
			name:      "chat completions unchanged",
			input:     "https://api.openai.com/v1/chat/completions",
			expected:  "https://api.openai.com/v1/chat/completions",
			rewritten: false,
		},
		{
			name:      "responses extra unchanged",
			input:     "https://api.openai.com/v1/responses-extra",
			expected:  "https://api.openai.com/v1/responses-extra",
			rewritten: false,
		},
		{
			name:      "invalid unchanged",
			input:     "://bad-url",
			expected:  "://bad-url",
			rewritten: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actual, rewritten := rewriteResponsesURLToChatCompletions(tt.input)

			require.Equal(t, tt.rewritten, rewritten)
			require.Equal(t, tt.expected, actual)
		})
	}
}

func TestSessionKeyDigest(t *testing.T) {
	digest1 := sessionKeyDigest("session-1")
	digest2 := sessionKeyDigest("session-1")
	digest3 := sessionKeyDigest("session-2")

	require.NotEmpty(t, digest1)
	require.Equal(t, digest1, digest2)
	require.NotEqual(t, digest1, digest3)
}

func TestRetryWriterTTFTMs(t *testing.T) {
	startTime := time.Now()

	// Test nil writer
	require.Equal(t, int64(0), retryWriterTTFTMs(nil, startTime, true))

	// Test writer with zero firstWriteAt
	downstream := newTestRetryResponseWriter()
	writer := newChatRetryResponseWriter(downstream)
	require.Equal(t, int64(0), retryWriterTTFTMs(writer, startTime, true))

	// Test writer with firstWriteAt
	time.Sleep(10 * time.Millisecond) // Add a small delay to ensure TTFT > 0
	_, err := writer.Write([]byte("first token"))
	require.NoError(t, err)
	ttftMs := retryWriterTTFTMs(writer, startTime, true)
	require.Greater(t, ttftMs, int64(0))
	require.Less(t, ttftMs, int64(1000)) // Should be less than 1 second

	// Non-streaming requests never report TTFT: their single body write
	// happens after the upstream finished, so it is the whole latency.
	require.Equal(t, int64(0), retryWriterTTFTMs(writer, startTime, false))
}

// TestResolveProxyPathFromModelEndpoint pins the proxy-path contract of the
// locally modified resolveProxyPathFromModelEndpoint:
//
//   - The extracted endpoint path replaces the client request path in the
//     reverse-proxy Director (builder/proxy/reverse_proxy.go only rewrites
//     req.URL.Path when the returned api path is non-empty).
//   - Storage contract: external upstream endpoints must be stored either as
//     the full endpoint URL (path includes the terminal segment such as
//     /v1/chat/completions, e.g.
//     https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions) or
//     as a bare host. A base URL with a path prefix but no terminal segment
//     (e.g. https://host/v1) has its path replace the client path as-is,
//     which drops /v1/chat/completions upstream — a documented limitation.
//   - An endpoint that is non-empty but has no usable path logs the
//     "endpoint has wrong struct" warning; empty/whitespace endpoints are
//     silently ignored.
func TestResolveProxyPathFromModelEndpoint(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		wantPath string
		wantWarn bool
	}{
		{
			name:     "empty endpoint keeps client path",
			endpoint: "",
			wantPath: "",
			wantWarn: false,
		},
		{
			name:     "whitespace endpoint keeps client path without warning",
			endpoint: "   ",
			wantPath: "",
			wantWarn: false,
		},
		{
			name:     "bare host keeps client path and warns",
			endpoint: "https://api.openai.com",
			wantPath: "",
			wantWarn: true,
		},
		{
			name:     "host with port and no path keeps client path and warns",
			endpoint: "http://127.0.0.1:8080",
			wantPath: "",
			wantWarn: true,
		},
		{
			name:     "openai style base url extracts /v1",
			endpoint: "https://api.openai.com/v1",
			wantPath: "/v1",
			wantWarn: false,
		},
		{
			name:     "internal deploy target base url extracts /v1",
			endpoint: "http://svc-e2e-running.svc.cluster.local:8080/v1",
			wantPath: "/v1",
			wantWarn: false,
		},
		{
			// The fixed scenario: the upstream lives under a non-/v1 path
			// prefix, so the client path /v1/chat/completions must NOT be
			// forwarded as-is.
			name:     "dashscope style full endpoint url extracts full prefix path",
			endpoint: "https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions",
			wantPath: "/compatible-mode/v1/chat/completions",
			wantWarn: false,
		},
		{
			name:     "deep prefix full endpoint url extracts full prefix path",
			endpoint: "https://host.example.com/api/v1/chat/completions",
			wantPath: "/api/v1/chat/completions",
			wantWarn: false,
		},
		{
			// Documented limitation: this base-URL form replaces the client
			// path with /compatible-mode/v1, dropping /chat/completions.
			name:     "base url with non-v1 prefix and no terminal segment extracts prefix path",
			endpoint: "https://dashscope.aliyuncs.com/compatible-mode/v1",
			wantPath: "/compatible-mode/v1",
			wantWarn: false,
		},
		{
			name:     "responses terminated endpoint extracts full path",
			endpoint: "https://host.example.com/api/v1/responses",
			wantPath: "/api/v1/responses",
			wantWarn: false,
		},
		{
			name:     "query string is not part of the path",
			endpoint: "https://host.example.com/api/v1/chat/completions?api-version=2026-01-01",
			wantPath: "/api/v1/chat/completions",
			wantWarn: false,
		},
		{
			name:     "trailing slash is preserved",
			endpoint: "https://host.example.com/v1/chat/completions/",
			wantPath: "/v1/chat/completions/",
			wantWarn: false,
		},
		{
			name:     "root path extracts slash",
			endpoint: "https://host.example.com/",
			wantPath: "/",
			wantWarn: false,
		},
		{
			name:     "invalid url keeps client path and warns",
			endpoint: "://bad-url",
			wantPath: "",
			wantWarn: true,
		},
		{
			name:     "scheme-less host with path is not a parseable endpoint and warns",
			endpoint: "host.example.com/v1",
			wantPath: "",
			wantWarn: true,
		},
		{
			name:     "scheme-less host port path has no url path and warns",
			endpoint: "myhost:8080/v1",
			wantPath: "",
			wantWarn: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			got := resolveProxyPathFromModelEndpoint(tt.endpoint, "test-model")

			require.Equal(t, tt.wantPath, got)
			require.Equal(t, tt.wantWarn, strings.Contains(buf.String(), "endpoint has wrong struct"))
			if tt.wantWarn {
				require.Contains(t, buf.String(), "model=test-model")
			}
		})
	}
}

func TestChatRetryResponseWriter_CapsBufferedErrorBodyAndDropsFramingHeaders(t *testing.T) {
	t.Run("OpenAI/Responses truncated error replays valid JSON error envelope", func(t *testing.T) {
		downstream := newTestRetryResponseWriter()
		writer := newChatRetryResponseWriterWithOptions(downstream, retryBufferOptions{
			bufferRetryable: true,
			protocol:        types.ProtocolResponses,
		})

		writer.Header().Set("Content-Type", "text/plain")
		writer.Header().Set("Content-Length", "999999")
		writer.Header().Set("Content-Encoding", "gzip")
		writer.Header().Set("Transfer-Encoding", "chunked")
		writer.WriteHeader(http.StatusBadGateway)

		oversized := `{"error":{"message":"` + strings.Repeat("e", chatBufferedErrorBodyLimit+4096) + `"}}`
		n, err := writer.Write([]byte(oversized))
		require.NoError(t, err)
		require.Equal(t, len(oversized), n, "Write must accept full slice so reverse proxy does not report a copy error")
		require.True(t, writer.Buffered())
		require.False(t, writer.Committed())
		require.Equal(t, chatBufferedErrorBodyLimit, writer.bufferedBody.Len())

		require.NoError(t, writer.ReplayBufferedResponse())
		require.True(t, writer.Committed())
		require.False(t, writer.Buffered())
		require.Equal(t, http.StatusBadGateway, downstream.statusCode)
		require.Empty(t, downstream.Header().Get("Content-Length"))
		require.Empty(t, downstream.Header().Get("Content-Encoding"))
		require.Empty(t, downstream.Header().Get("Transfer-Encoding"))
		require.Equal(t, "application/json", downstream.Header().Get("Content-Type"))

		var decoded struct {
			Error types.Error `json:"error"`
		}
		require.NoError(t, json.Unmarshal(downstream.body.Bytes(), &decoded), "replayed truncated error must be valid JSON")
		require.Equal(t, types.ErrTypeAPI, decoded.Error.Type)
		require.Equal(t, "upstream_error", decoded.Error.Code)
		require.Contains(t, decoded.Error.Message, "502")
	})

	t.Run("Messages truncated error replays valid Anthropic JSON error envelope", func(t *testing.T) {
		downstream := newTestRetryResponseWriter()
		writer := newChatRetryResponseWriterWithOptions(downstream, retryBufferOptions{
			bufferRetryable: true,
			protocol:        types.ProtocolMessages,
		})

		writer.Header().Set("Content-Type", "text/html")
		writer.WriteHeader(http.StatusServiceUnavailable)
		_, err := writer.Write([]byte(strings.Repeat("x", chatBufferedErrorBodyLimit+1024)))
		require.NoError(t, err)

		require.NoError(t, writer.ReplayBufferedResponse())
		require.Equal(t, http.StatusServiceUnavailable, downstream.statusCode)
		require.Equal(t, "application/json", downstream.Header().Get("Content-Type"))

		var decoded struct {
			Type  string `json:"type"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(downstream.body.Bytes(), &decoded))
		require.Equal(t, "error", decoded.Type)
		require.Equal(t, types.ErrTypeAPI, decoded.Error.Type)
		require.Contains(t, decoded.Error.Message, "503")
	})
}

func TestChatRetryResponseWriter_Immediate2xxPassthroughAndNeverBuffers499(t *testing.T) {
	t.Run("2xx commits immediately", func(t *testing.T) {
		downstream := newTestRetryResponseWriter()
		writer := newChatRetryResponseWriterWithOptions(downstream, retryBufferOptions{
			bufferRetryable:    true,
			bufferClientErrors: true,
		})
		writer.WriteHeader(http.StatusOK)
		require.True(t, writer.Committed())
		require.False(t, writer.Buffered())
		_, err := writer.Write([]byte("data: first\n\n"))
		require.NoError(t, err)
		require.True(t, writer.StreamStarted())
		require.Equal(t, http.StatusOK, downstream.statusCode)
		require.Equal(t, "data: first\n\n", downstream.body.String())
	})

	t.Run("499 is never buffered", func(t *testing.T) {
		downstream := newTestRetryResponseWriter()
		writer := newChatRetryResponseWriterWithOptions(downstream, retryBufferOptions{
			bufferRetryable:    true,
			bufferClientErrors: true,
		})
		writer.WriteHeader(499)
		require.True(t, writer.Committed())
		require.False(t, writer.Buffered())
		require.Equal(t, 499, downstream.statusCode)
	})

	t.Run("disabled buffering streams errors directly", func(t *testing.T) {
		downstream := newTestRetryResponseWriter()
		writer := newChatRetryResponseWriterWithOptions(downstream, retryBufferOptions{})
		writer.WriteHeader(http.StatusServiceUnavailable)
		_, err := writer.Write([]byte(`{"error":"busy"}`))
		require.NoError(t, err)
		require.True(t, writer.Committed())
		require.False(t, writer.Buffered())
		require.Equal(t, http.StatusServiceUnavailable, downstream.statusCode)
		require.Equal(t, `{"error":"busy"}`, downstream.body.String())
	})
}

func TestNormalizeProxyAttemptWriter(t *testing.T) {
	t.Run("non-canceled transport error maps to 502", func(t *testing.T) {
		writer := newChatRetryResponseWriter(newTestRetryResponseWriter())
		normalizeProxyAttemptWriter(context.Background(), writer, errors.New("connection reset"))
		require.Equal(t, http.StatusBadGateway, writer.StatusCode())
		require.True(t, writer.Buffered())
	})

	t.Run("canceled context maps to 499 without buffering", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		downstream := newTestRetryResponseWriter()
		writer := newChatRetryResponseWriter(downstream)
		normalizeProxyAttemptWriter(ctx, writer, context.Canceled)
		require.Equal(t, 499, writer.StatusCode())
		require.False(t, writer.Buffered())
		require.Equal(t, 499, downstream.statusCode)
	})
}
