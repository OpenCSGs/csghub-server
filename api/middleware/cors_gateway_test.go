package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"opencsg.com/csghub-server/common/utils/trace"
)

func TestGatewayCORSPreflight(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Request(), BuildGatewayCORS(corsTestConfig([]string{"https://hub.example"}, "")))
	r.POST("/v1/chat/completions", func(c *gin.Context) { c.Status(http.StatusOK) })
	req := httptest.NewRequest(http.MethodOptions, "/v1/chat/completions", nil)
	req.Header.Set("Origin", "https://hub.example")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	req.Header.Set("Access-Control-Request-Headers", "authorization, content-type, anthropic-version, csg-router-session-id")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code)
	require.Equal(t, "https://hub.example", w.Header().Get("Access-Control-Allow-Origin"))
	require.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"))
	require.Equal(t, "Authorization, Content-Type, Anthropic-Version, Csg-Router-Session-Id", w.Header().Get("Access-Control-Allow-Headers"))
	require.Contains(t, w.Header().Get("Access-Control-Allow-Methods"), "POST")
	require.Contains(t, w.Header().Values("Vary"), "Access-Control-Request-Headers")

	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Origin", "https://hub.example")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "https://hub.example", w.Header().Get("Access-Control-Allow-Origin"))
	require.True(t, strings.EqualFold(trace.HeaderRequestID, w.Header().Get("Access-Control-Expose-Headers")))
	require.NotEmpty(t, w.Header().Get(trace.HeaderRequestID))
}

func TestCORSRejectionLogAndTrace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := captureLog(t)
	spanRecorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
	t.Cleanup(func() { require.NoError(t, tracerProvider.Shutdown(context.WithoutCancel(t.Context()))) })

	r := gin.New()
	r.Use(otelgin.Middleware("aigateway", otelgin.WithTracerProvider(tracerProvider)), Log(), Request())
	r.Use(BuildGatewayCORS(corsTestConfig([]string{"https://hub.example"}, "")))
	r.POST("/v1/chat/completions", func(c *gin.Context) { t.Fatal("origin rejection reached the handler") })
	for _, test := range []struct {
		input string
		want  string
	}{
		{"https://Other.Example:8443", "https://other.example:8443"},
		{"https://user:secret@example.com/?credential=hidden", "invalid"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req.Header.Set("Origin", test.input)
		req.Header.Set("Authorization", "Bearer private-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
		require.Empty(t, w.Header().Get("Access-Control-Expose-Headers"))
		requestID := w.Header().Get(trace.HeaderRequestID)
		require.NotEmpty(t, requestID)
		records := logs()
		entry := records[len(records)-1]
		require.Equal(t, test.want, entry["origin"])
		require.Equal(t, CORSOriginDenied, entry["error_type"])
		require.Equal(t, requestID, entry["request_id"])
		spans := spanRecorder.Ended()
		require.Contains(t, spans[len(spans)-1].Attributes(), attribute.String("cors.origin", test.want))
		require.Contains(t, spans[len(spans)-1].Attributes(), attribute.String("error.type", CORSOriginDenied))
		require.Contains(t, spans[len(spans)-1].Attributes(), attribute.String("request.id", requestID))
	}
	encoded, err := json.Marshal(logs())
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "secret")
	require.NotContains(t, string(encoded), "private-key")
	require.NotContains(t, string(encoded), "credential=hidden")
}
