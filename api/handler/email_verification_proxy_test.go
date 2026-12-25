package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailVerificationProxyPreservesRateLimit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/user/user-id", r.URL.Path)
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "203.0.113.7, 192.0.2.5", r.Header.Get("X-Forwarded-For"))
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message":"too many email verification attempts"}`))
	}))
	defer upstream.Close()
	proxy, err := NewInternalServiceProxyHandler(upstream.URL)
	require.NoError(t, err)
	router := gin.New()
	router.PUT("/api/v1/user/:username", proxy.Proxy)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/user/user-id", strings.NewReader(`{"email":"new@example.com"}`))
	req.RemoteAddr = "192.0.2.5:4094"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	require.JSONEq(t, `{"message":"too many email verification attempts"}`, w.Body.String())
}
