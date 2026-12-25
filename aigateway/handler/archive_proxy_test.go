package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	gwtypes "opencsg.com/csghub-server/aigateway/types"
)

func TestArchiveProxyOriginByBoundary(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Observed-Origin", r.Header.Get("Origin"))
		w.Header().Set("X-Observed-Upgrade", r.Header.Get("Upgrade"))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: streamed\n\n"))
	}))
	defer upstream.Close()

	const origin = "https://hub.example"
	rp, err := newArchiveProxy(upstream.URL)
	require.NoError(t, err)
	for _, tc := range []struct {
		name       string
		inference  bool
		upgrade    string
		wantOrigin string
	}{
		{name: "model HTTP", inference: true},
		{name: "generic HTTP", wantOrigin: origin},
		{name: "upgrade", inference: true, upgrade: "websocket", wantOrigin: origin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/same-path", nil)
			req.Header.Set("Origin", origin)
			if tc.inference {
				req = req.WithContext(WithInferenceProxyRequest(req.Context()))
			}
			if tc.upgrade != "" {
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", tc.upgrade)
			}

			w := httptest.NewRecorder()
			rp.ServeHTTP(w, req, "", "")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, tc.wantOrigin, w.Header().Get("X-Observed-Origin"))
			require.Equal(t, tc.upgrade, w.Header().Get("X-Observed-Upgrade"))
			require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
			require.Equal(t, "data: streamed\n\n", w.Body.String())
			require.Equal(t, origin, req.Header.Get("Origin"))
		})
	}
}

func TestArchiveProxyStripsQueryAndSessionWithoutClobberingUpstreamAuthHeaders(t *testing.T) {
	t.Run("strips caller credentials before upstream injection when provider only sets Authorization and X-Api-Key", func(t *testing.T) {
		var gotAuth, gotXAPIKey, gotCookie, gotProxyAuth, gotAPIKey, gotQuery string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotXAPIKey = r.Header.Get("X-Api-Key")
			gotAPIKey = r.Header.Get("Api-Key")
			gotCookie = r.Header.Get("Cookie")
			gotProxyAuth = r.Header.Get("Proxy-Authorization")
			gotQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
		}))
		defer upstream.Close()

		rp, err := newArchiveProxy(upstream.URL)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions?jwt=secret&jwt_token=secret2&api-version=2024-10-01", nil)
		req.Header.Set("Authorization", "Bearer caller-jwt")
		req.Header.Set("Cookie", "opencsg_jwt_session=secret")
		req.Header.Set("Proxy-Authorization", "Basic secret")
		req.Header.Set("X-Api-Key", "caller-key")
		req.Header.Set("Api-Key", "caller-api-key")
		require.NoError(t, gwtypes.ApplyRequestAuthHeaders(req.Header, `{"Authorization":"Bearer upstream-llm-key","X-Api-Key":"upstream-x-key"}`))

		w := httptest.NewRecorder()
		rp.ServeHTTP(w, req, "", "")
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, "Bearer upstream-llm-key", gotAuth)
		require.Equal(t, "upstream-x-key", gotXAPIKey)
		require.Empty(t, gotAPIKey)
		require.Empty(t, gotCookie)
		require.Empty(t, gotProxyAuth)
		require.Equal(t, "api-version=2024-10-01", gotQuery)
	})

	t.Run("forwards server-configured upstream Proxy-Authorization on the wire alongside provider auth headers", func(t *testing.T) {
		var gotAuth, gotCookie, gotProxyAuth, gotXAPIKey, gotAPIKey, gotCustomAuth, gotQuery string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotCookie = r.Header.Get("Cookie")
			gotProxyAuth = r.Header.Get("Proxy-Authorization")
			gotXAPIKey = r.Header.Get("X-Api-Key")
			gotAPIKey = r.Header.Get("Api-Key")
			gotCustomAuth = r.Header.Get("X-Custom-Auth")
			gotQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
		}))
		defer upstream.Close()

		rp, err := newArchiveProxy(upstream.URL)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions?jwt=secret;api-version=2024-10-01", nil)
		req.Header.Set("Authorization", "Bearer caller-jwt")
		req.Header.Set("Cookie", "opencsg_jwt_session=caller-secret")
		req.Header.Set("Proxy-Authorization", "Basic caller-proxy-secret")
		req.Header.Set("X-Api-Key", "caller-key")
		req.Header.Set("Api-Key", "caller-api-key")
		require.NoError(t, gwtypes.ApplyRequestAuthHeadersToRequest(req, `{"Authorization":"Bearer upstream-llm-key","Cookie":"provider_session=upstream-cookie","Proxy-Authorization":"Basic upstream-proxy-cred","Api-Key":"upstream-api-key","X-Custom-Auth":"provider-token"}`))

		w := httptest.NewRecorder()
		rp.ServeHTTP(w, req, "", "")
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, "Bearer upstream-llm-key", gotAuth)
		require.Equal(t, "provider_session=upstream-cookie", gotCookie)
		require.Equal(t, "Basic upstream-proxy-cred", gotProxyAuth)
		require.Equal(t, "upstream-api-key", gotAPIKey)
		require.Equal(t, "provider-token", gotCustomAuth)
		require.Empty(t, gotXAPIKey)
		require.Equal(t, "api-version=2024-10-01", gotQuery)
	})

	t.Run("never forwards caller-supplied Proxy-Authorization set directly on req.Header without ApplyRequestAuthHeadersToRequest", func(t *testing.T) {
		var gotProxyAuth string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotProxyAuth = r.Header.Get("Proxy-Authorization")
			w.WriteHeader(http.StatusOK)
		}))
		defer upstream.Close()

		rp, err := newArchiveProxy(upstream.URL)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req.Header.Set("Proxy-Authorization", "Basic caller-proxy-secret")

		w := httptest.NewRecorder()
		rp.ServeHTTP(w, req, "", "")
		require.Equal(t, http.StatusOK, w.Code)
		require.Empty(t, gotProxyAuth)
	})

	t.Run("re-applying fallback provider AuthHead without Proxy-Authorization clears trusted context value on wire", func(t *testing.T) {
		var primaryProxyAuth, fallbackProxyAuth, fallbackAuth string
		primaryUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			primaryProxyAuth = r.Header.Get("Proxy-Authorization")
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer primaryUpstream.Close()

		fallbackUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fallbackProxyAuth = r.Header.Get("Proxy-Authorization")
			fallbackAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
		}))
		defer fallbackUpstream.Close()

		primaryProxy, err := newArchiveProxy(primaryUpstream.URL)
		require.NoError(t, err)
		fallbackProxy, err := newArchiveProxy(fallbackUpstream.URL)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req.Header.Set("Proxy-Authorization", "Basic caller-secret")

		// Primary attempt configures Proxy-Authorization.
		require.NoError(t, gwtypes.ApplyRequestAuthHeadersToRequest(req, `{"Authorization":"Bearer primary-key","Proxy-Authorization":"Basic primary-proxy-cred"}`))
		w1 := httptest.NewRecorder()
		primaryProxy.ServeHTTP(w1, req, "", "")
		require.Equal(t, http.StatusBadGateway, w1.Code)
		require.Equal(t, "Basic primary-proxy-cred", primaryProxyAuth)

		// Fallback attempt configures only Authorization (no Proxy-Authorization).
		require.NoError(t, gwtypes.ApplyRequestAuthHeadersToRequest(req, `{"Authorization":"Bearer fallback-key"}`))
		w2 := httptest.NewRecorder()
		fallbackProxy.ServeHTTP(w2, req, "", "")
		require.Equal(t, http.StatusOK, w2.Code)
		require.Equal(t, "Bearer fallback-key", fallbackAuth)
		require.Empty(t, fallbackProxyAuth)
	})

	t.Run("preserves all server-configured upstream auth headers on wire even when caller nominates them in Connection hop-by-hop header (primary and fallback)", func(t *testing.T) {
		var primaryHeaders, fallbackHeaders http.Header
		primaryUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			primaryHeaders = r.Header.Clone()
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer primaryUpstream.Close()

		fallbackUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fallbackHeaders = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
		}))
		defer fallbackUpstream.Close()

		primaryProxy, err := newArchiveProxy(primaryUpstream.URL)
		require.NoError(t, err)
		fallbackProxy, err := newArchiveProxy(fallbackUpstream.URL)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		// Malicious or misbehaving caller nominates auth headers as hop-by-hop
		// Connection options; ReverseProxy strips them before transport.
		req.Header.Set("Connection", "Authorization, X-Api-Key, Api-Key, Cookie, X-Custom-Auth, X-Fallback-Auth, Proxy-Authorization")
		req.Header.Set("Authorization", "Bearer caller-jwt")
		req.Header.Set("Proxy-Authorization", "Basic caller-secret")
		req.Header.Set("Cookie", "opencsg_jwt_session=caller-secret")
		req.Header.Set("X-Api-Key", "caller-x-key")
		req.Header.Set("Api-Key", "caller-api-key")
		baseHeaders := req.Header.Clone()

		// Primary attempt configures Authorization, X-Api-Key, Api-Key, Cookie, Proxy-Authorization, and X-Custom-Auth.
		require.NoError(t, gwtypes.ApplyRequestAuthHeadersToRequest(req, `{"Authorization":"Bearer primary-key","X-Api-Key":"primary-x-key","Api-Key":"primary-api-key","Cookie":"provider_session=primary","Proxy-Authorization":"Basic primary-proxy-cred","X-Custom-Auth":"primary-custom"}`))
		w1 := httptest.NewRecorder()
		primaryProxy.ServeHTTP(w1, req, "", "")
		require.Equal(t, http.StatusBadGateway, w1.Code)
		require.Equal(t, "Bearer primary-key", primaryHeaders.Get("Authorization"))
		require.Equal(t, "primary-x-key", primaryHeaders.Get("X-Api-Key"))
		require.Equal(t, "primary-api-key", primaryHeaders.Get("Api-Key"))
		require.Equal(t, "provider_session=primary", primaryHeaders.Get("Cookie"))
		require.Equal(t, "Basic primary-proxy-cred", primaryHeaders.Get("Proxy-Authorization"))
		require.Equal(t, "primary-custom", primaryHeaders.Get("X-Custom-Auth"))
		require.Empty(t, primaryHeaders.Get("Connection"))

		// Fallback attempt restores caller base headers (still carrying Connection)
		// and configures only Authorization + X-Fallback-Auth.
		req.Header = baseHeaders.Clone()
		require.NoError(t, gwtypes.ApplyRequestAuthHeadersToRequest(req, `{"Authorization":"Bearer fallback-key","X-Fallback-Auth":"fallback-custom"}`))
		w2 := httptest.NewRecorder()
		fallbackProxy.ServeHTTP(w2, req, "", "")
		require.Equal(t, http.StatusOK, w2.Code)
		require.Equal(t, "Bearer fallback-key", fallbackHeaders.Get("Authorization"))
		require.Equal(t, "fallback-custom", fallbackHeaders.Get("X-Fallback-Auth"))
		require.Empty(t, fallbackHeaders.Get("Proxy-Authorization"))
		require.Empty(t, fallbackHeaders.Get("X-Api-Key"))
		require.Empty(t, fallbackHeaders.Get("Api-Key"))
		require.Empty(t, fallbackHeaders.Get("Cookie"))
		require.Empty(t, fallbackHeaders.Get("X-Custom-Auth"))
		require.Empty(t, fallbackHeaders.Get("Connection"))
	})

	t.Run("preserves provider-signed download URL jwt query while stripping caller jwt", func(t *testing.T) {
		var gotQuery string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
		}))
		defer upstream.Close()

		rp, err := newArchiveProxy(upstream.URL + "/v1/videos/download?jwt=provider-download-jwt&expires=1799999999")
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodGet, "/v1/videos/vid-1/content?jwt=caller-jwt&jwt_token=caller-jwt2&variant=video", nil)
		w := httptest.NewRecorder()
		rp.ServeHTTP(w, req, "", "")
		require.Equal(t, http.StatusOK, w.Code)
		require.NotContains(t, gotQuery, "caller-jwt")
		require.Contains(t, gotQuery, "jwt=provider-download-jwt")
		require.Contains(t, gotQuery, "expires=1799999999")
		require.Contains(t, gotQuery, "variant=video")
	})
}
