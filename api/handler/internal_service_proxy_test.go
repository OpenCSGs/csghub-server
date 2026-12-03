package handler

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestProxyOAuthExchangeRequiresExplicitSelectors blocks legacy login issuance through the public proxy.
func TestProxyOAuthExchangeRequiresExplicitSelectors(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	h, err := NewInternalServiceProxyHandler(upstream.URL)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, key, body string
		status          int
	}{
		{"legacy login request", "internal-key", `{"access_token":"oauth"}`, 400},
		{"missing access token", "internal-key", `{"type":"jwt","purpose":"repo_read","repository":"/models/ns/repo.git"}`, 400},
		{"missing type", "internal-key", `{"access_token":"oauth","purpose":"repo_read","repository":"/models/ns/repo.git"}`, 400},
		{"missing purpose", "internal-key", `{"access_token":"oauth","type":"jwt","repository":"/models/ns/repo.git"}`, 400},
		{"missing repository", "internal-key", `{"access_token":"oauth","type":"jwt","purpose":"repo_read"}`, 400},
		{"malformed body", "internal-key", `{`, 400},
		{"missing internal key", "", `{"access_token":"oauth","type":"jwt","purpose":"repo_read","repository":"/models/ns/repo.git"}`, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.POST("/oauth/exchange", h.ProxyOAuthExchange(tc.key))
			request := httptest.NewRequest(http.MethodPost, "/oauth/exchange", strings.NewReader(tc.body))
			request.Header.Set("Authorization", "OAuth header-token")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			require.Equal(t, tc.status, response.Code)
			require.Zero(t, calls.Load())
		})
	}
}

// TestProxyOAuthExchangePreservesUserResponse verifies transport-only forwarding with server credentials.
func TestProxyOAuthExchangePreservesUserResponse(t *testing.T) {
	for _, status := range []int{200, 400, 401, 403, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			body := `{"access_token":"oauth-secret","type":"jwt","purpose":"repo_read","repository":"/models/ns/repo.git"}`
			responseBody := `{"data":{"jwt":"scoped-jwt","current_user":"remote-user","user_uuid":"remote-uuid"}}`
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/api/v1/internal/oauth/exchange", r.URL.Path)
				assert.Empty(t, r.URL.RawQuery)
				assert.Empty(t, r.Header.Get("Cookie"))
				assert.Equal(t, "Bearer internal-key", r.Header.Get("Authorization"))
				data, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.Equal(t, body, string(data))
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, responseBody)
			}))
			defer upstream.Close()
			h, err := NewInternalServiceProxyHandler(upstream.URL)
			require.NoError(t, err)
			router := gin.New()
			router.POST("/oauth/exchange", h.ProxyOAuthExchange("internal-key"))
			server := httptest.NewServer(router)
			defer server.Close()
			request, err := http.NewRequest(http.MethodPost, server.URL+"/oauth/exchange?current_user=forged", strings.NewReader(body))
			require.NoError(t, err)
			request.Header.Set("Authorization", "Bearer untrusted-client-key")
			request.Header.Set("Cookie", "session=untrusted")
			response, err := server.Client().Do(request)
			require.NoError(t, err)
			defer response.Body.Close()
			require.Equal(t, status, response.StatusCode)
			require.Equal(t, "no-store", response.Header.Get("Cache-Control"))
			data, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.Equal(t, responseBody, string(data))
		})
	}
}

// TestProxyOAuthExchangeBodyLimit checks the exact limit and rejects oversized requests before proxying.
func TestProxyOAuthExchangeBodyLimit(t *testing.T) {
	const limit = 64 << 10
	const validBody = `{"access_token":"oauth","type":"jwt","purpose":"repo_read","repository":"/models/ns/repo.git"}`
	maxBody := validBody + strings.Repeat(" ", limit-len(validBody))
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, maxBody, string(body))
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	h, err := NewInternalServiceProxyHandler(upstream.URL)
	require.NoError(t, err)
	router := gin.New()
	router.POST("/oauth/exchange", h.ProxyOAuthExchange("internal-key"))
	server := httptest.NewServer(router)
	defer server.Close()

	for _, tc := range []struct {
		name    string
		body    string
		chunked bool
		status  int
	}{
		{name: "at limit", body: maxBody, status: http.StatusOK},
		{name: "at limit with chunked encoding", body: maxBody, chunked: true, status: http.StatusOK},
		{name: "over limit", body: maxBody + " ", status: http.StatusRequestEntityTooLarge},
		{name: "over limit without valid OAuth fields or Content-Length", body: "{}" + strings.Repeat(" ", limit-1), chunked: true, status: http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls.Store(0)
			var body io.Reader = strings.NewReader(tc.body)
			if tc.chunked {
				// Hide the body length so the Go client sends a chunked request.
				body = io.NopCloser(body)
			}
			req, err := http.NewRequest(http.MethodPost, server.URL+"/oauth/exchange", body)
			require.NoError(t, err)
			resp, err := server.Client().Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, tc.status, resp.StatusCode)
			if tc.status == http.StatusRequestEntityTooLarge {
				require.Zero(t, calls.Load())
			} else {
				require.EqualValues(t, 1, calls.Load())
			}
		})
	}
}

func TestInternalServiceProxyOAuthCallbackLogsAreSafe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var logs bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/fedap/oauth/callback", r.URL.Path)
		assert.Equal(t, "code-secret", r.URL.Query().Get("code"))
		assert.Equal(t, "state-secret", r.URL.Query().Get("state"))
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	h, err := NewInternalServiceProxyHandler(upstream.URL)
	require.NoError(t, err)
	router := gin.New()
	router.GET("/federation-adapter/oauth/callback", h.ProxyToApi("/api/v1/fedap/oauth/callback"))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/federation-adapter/oauth/callback?code=code-secret&state=state-secret", nil))
	require.Equal(t, http.StatusOK, response.Code)
	require.NotContains(t, logs.String(), "code-secret")
	require.NotContains(t, logs.String(), "state-secret")
	require.Contains(t, logs.String(), "proxy user request")
}
