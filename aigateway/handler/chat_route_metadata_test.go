package handler

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
)

func TestChatRouteMetadataRequiresAuthorizedOptIn(t *testing.T) {
	for _, tc := range []struct {
		name    string
		tokenID int64
		optIn   string
		want    bool
	}{
		{"authorized", 42, "Probe", true},
		{"ordinary", 42, "", false},
		{"numeric opt-in", 42, "1", false},
		{"another authenticated key", 43, "Probe", true},
		{"unauthenticated", 0, "Probe", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			c.Request.Header.Set(chatRouteMetadataRequestHeader, tc.optIn)
			if tc.tokenID != 0 {
				httpbase.SetAuthType(c, httpbase.AuthTypeUserOrgApiKey)
				httpbase.SetCurrentTokenID(c, tc.tokenID)
			}
			captureChatRouteMetadata(c)
			require.Equal(t, tc.want, c.GetBool(chatRouteMetadataContextKey))
			require.Empty(t, c.Request.Header.Get(chatRouteMetadataRequestHeader))
		})
	}
}

func TestChatRouteMetadataRejectsMalformedNonceWithoutLoggingIt(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	const valid = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		option string
		nonce  string
		warn   bool
	}{
		{"Probe-EOF " + valid, valid, false},
		{"Probe-EOF " + strings.ToUpper(valid), "", true},
		{"Probe-EOF wrong-length", "", true},
		{"Probe-EOF", "", true},
		{"ordinary", "", false},
	} {
		t.Run(tc.option, func(t *testing.T) {
			logs.Reset()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			c.Request.Header.Set(chatRouteMetadataRequestHeader, tc.option)
			httpbase.SetAuthType(c, httpbase.AuthTypeUserOrgApiKey)

			captureChatRouteMetadata(c)

			require.Empty(t, c.Request.Header.Get(chatRouteMetadataRequestHeader))
			require.Equal(t, tc.nonce, c.GetString(chatStreamEndNonceContextKey))
			require.Equal(t, tc.nonce != "", c.GetBool(chatRouteMetadataContextKey))
			require.Equal(t, tc.warn, strings.Contains(logs.String(), "ignored router EOF probe with malformed nonce"))
			if _, value, ok := strings.Cut(tc.option, " "); ok {
				require.NotContains(t, logs.String(), value)
			}
		})
	}
}

func TestChatRouteMetadataComesFromCommittedAttempt(t *testing.T) {
	downstream := newTestRetryResponseWriter()
	primary := newChatRetryResponseWriter(downstream)
	primary.routedModel = "primary"
	primary.Header().Set(chatRoutedModelHeader, "spoofed")
	primary.WriteHeader(http.StatusBadGateway)
	require.Empty(t, downstream.Header().Get(chatRoutedModelHeader))

	fallback := newChatRetryResponseWriter(downstream)
	fallback.routedModel = "fallback"
	fallback.Header().Set(chatRoutedModelHeader, "spoofed")
	fallback.WriteHeader(http.StatusOK)
	body := []byte("data: {\"model\":\"provider-model\"}\n\n")
	_, err := fallback.Write(body)
	require.NoError(t, err)
	require.Equal(t, "fallback", downstream.Header().Get(chatRoutedModelHeader))
	require.Equal(t, body, downstream.body.Bytes())
}

func TestChatRouteMetadataStripsUntrustedResponseHeader(t *testing.T) {
	downstream := newTestRetryResponseWriter()
	writer := newChatRetryResponseWriter(downstream)
	writer.Header().Set(chatRoutedModelHeader, "spoofed")
	writer.WriteHeader(http.StatusOK)
	require.Empty(t, downstream.Header().Get(chatRoutedModelHeader))
}

func TestChatProbeStreamEndConfirmsOnlySuccessfulUpstreamTransfer(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name        string
		authorized  bool
		contentType string
		proxyErr    error
		want        bool
	}{
		{"clean stream", true, "text/event-stream", nil, true},
		{"truncated stream", true, "text/event-stream", io.ErrUnexpectedEOF, false},
		{"normal client", false, "text/event-stream", nil, false},
		{"json response", true, "application/json", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			c.Request.Header.Set(chatRouteMetadataRequestHeader, "Probe-EOF "+nonce)
			if tc.authorized {
				httpbase.SetAuthType(c, httpbase.AuthTypeUserOrgApiKey)
			}
			captureChatRouteMetadata(c)
			require.Empty(t, c.Request.Header.Get(chatRouteMetadataRequestHeader))
			writer := newChatRetryResponseWriter(newStreamResponseWriter(ChatWriterParams{InternalWriter: c.Writer}))
			writer.Header().Set("Content-Type", tc.contentType)
			_, err := writer.Write([]byte("data: {}\n\n"))
			require.NoError(t, err)
			recorder.Flushed = false
			end := chatProbeStreamEnd{framed: true}
			end.write(c, c.GetString(chatStreamEndNonceContextKey), writer, tc.proxyErr)
			require.Equal(t, tc.want, strings.Contains(recorder.Body.String(), ": csg-router-upstream-eof "+nonce))
			require.Equal(t, tc.want, recorder.Flushed)
		})
	}
}

func TestChatProbeProxyEndOnWire(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	const data = "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"step\"}}]}\n\n"
	const answer = "data: {\"choices\":[{\"delta\":{\"content\":\"answer\"}}]}"
	for _, scenario := range []string{"content length", "chunked", "unexpected EOF", "close delimited", "ordinary client",
		"partial SSE event", "unterminated SSE event", "split SSE event", "trailing blank line"} {
		t.Run(scenario, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assertNoNonce := r.Header.Get(chatRouteMetadataRequestHeader) == ""
				if !assertNoNonce {
					t.Error("probe nonce reached upstream")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				switch scenario {
				case "unexpected EOF":
					w.Header().Set("Content-Length", "1000")
				case "chunked":
					w.(http.Flusher).Flush()
				case "close delimited":
					conn, buffer, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.Close()
					_, _ = buffer.WriteString("HTTP/1.0 200 OK\r\nContent-Type: text/event-stream\r\n\r\n" + data)
					_ = buffer.Flush()
					return
				}
				_, _ = io.WriteString(w, data)
				switch scenario {
				case "partial SSE event":
					_, _ = io.WriteString(w, answer[:len(answer)-1])
				case "unterminated SSE event":
					_, _ = io.WriteString(w, answer+"\n")
				case "split SSE event":
					_, _ = io.WriteString(w, answer[:len(answer)-1])
					w.(http.Flusher).Flush()
					_, _ = io.WriteString(w, answer[len(answer)-1:]+"\n\n")
				case "trailing blank line":
					_, _ = io.WriteString(w, "\n")
				}
			}))
			defer upstream.Close()
			const chatPath = "/v1/chat/completions"
			const model = "probe-model"
			handler := &OpenAIHandlerImpl{}
			target := &resolvedModelTarget{
				Model:     &types.Model{BaseModel: types.BaseModel{ID: model}, Endpoint: upstream.URL + chatPath},
				ModelName: model,
				Target:    upstream.URL,
			}
			gateway := gin.New()
			gateway.POST(chatPath, func(c *gin.Context) {
				httpbase.SetAuthType(c, httpbase.AuthTypeUserOrgApiKey)
				captureChatRouteMetadata(c)
				writer := newStreamResponseWriter(ChatWriterParams{InternalWriter: c.Writer})
				_, err := handler.executeChatProxyAttemptWithOptions(c, writer, target,
					&types.ChatCompletionRequest{Model: model, Stream: true}, nil, retryBufferOptions{})
				if err != nil {
					t.Error(err)
				}
			})
			server := httptest.NewServer(gateway)
			defer server.Close()
			req, err := http.NewRequest(http.MethodPost, server.URL+chatPath, nil)
			require.NoError(t, err)
			if scenario != "ordinary client" {
				req.Header.Set(chatRouteMetadataRequestHeader, "Probe-EOF "+nonce)
			}
			resp, err := server.Client().Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			if scenario == "ordinary client" {
				require.Empty(t, resp.Header.Get(chatRoutedModelHeader))
			} else {
				require.Equal(t, model, resp.Header.Get(chatRoutedModelHeader))
			}
			raw, _ := io.ReadAll(resp.Body)
			require.Contains(t, string(raw), data)
			wantMarker := scenario == "content length" || scenario == "chunked" ||
				scenario == "split SSE event" || scenario == "trailing blank line"
			require.Equal(t, wantMarker, strings.Contains(string(raw), ": csg-router-upstream-eof "+nonce))
			require.Equal(t, scenario == "split SSE event", strings.Contains(string(raw), answer))
		})
	}
}
