package httpbase

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestShouldRedirectAfterAuthQueryStrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name    string
		method  string
		upgrade string
		want    bool
	}{
		{name: "GET browser request", method: http.MethodGet, want: true},
		{name: "HEAD browser request", method: http.MethodHead, want: true},
		{name: "POST request", method: http.MethodPost, want: false},
		{name: "GET websocket upgrade", method: http.MethodGet, upgrade: "WebSocket", want: false},
		{name: "HEAD websocket upgrade", method: http.MethodHead, upgrade: "websocket", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(tc.method, "/app?keep=1", nil)
			if tc.upgrade != "" {
				c.Request.Header.Set("Upgrade", tc.upgrade)
			}
			require.Equal(t, tc.want, ShouldRedirectAfterAuthQueryStrip(c))
		})
	}
	require.False(t, ShouldRedirectAfterAuthQueryStrip(nil))
}

func TestSanitizedSameOriginRedirectLocation(t *testing.T) {
	for _, tc := range []struct {
		name string
		u    *url.URL
		want string
	}{
		{name: "standard path", u: &url.URL{Path: "/space/app", RawQuery: "keep=1"}, want: "/space/app?keep=1"},
		{name: "double-slash path", u: &url.URL{Path: "//evil.example/path", RawQuery: "keep=1"}, want: "/evil.example/path?keep=1"},
		{name: "triple-slash path", u: &url.URL{Path: "///evil.example/path"}, want: "/evil.example/path"},
		{name: "relative path", u: &url.URL{Path: "relative/path", RawQuery: "x=1"}, want: "/relative/path?x=1"},
		{name: "empty path", u: &url.URL{}, want: "/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, SanitizedSameOriginRedirectLocation(tc.u))
		})
	}
	require.Equal(t, "/", SanitizedSameOriginRedirectLocation(nil))
}

func TestRedirectAfterAuthQueryStrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, status := range []int{http.StatusFound, http.StatusSeeOther} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/placeholder", nil)
		c.Request.URL = &url.URL{Path: "//evil.example/ui", RawQuery: "keep=1"}

		RedirectAfterAuthQueryStrip(c, status, c.Request.URL)
		require.True(t, c.IsAborted())
		require.Equal(t, status, w.Code)
		require.Equal(t, "/evil.example/ui?keep=1", w.Header().Get("Location"))
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"))
	}
}
