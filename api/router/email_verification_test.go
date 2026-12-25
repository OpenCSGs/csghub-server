package router

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/common/types"
)

func newEmailVerificationRouter(t *testing.T, server *miniredis.Miniredis) *gin.Engine {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(w, r.Body)
	}))
	t.Cleanup(upstream.Close)
	proxy, err := handler.NewInternalServiceProxyHandler(upstream.URL)
	require.NoError(t, err)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	mc := adminRouteTestMiddleware()
	mc.Auth.PlatformAdmin = func(...types.AdminPermission) gin.HandlerFunc {
		return func(c *gin.Context) { c.Next() }
	}
	mc.EmailVerification.Redis = cache.NewCacheWithClient(t.Context(), client)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		httpbase.SetCurrentUserUUID(c, "owner")
		httpbase.SetIPAddress(c, c.ClientIP())
	})
	g := router.Group("/api/v1")
	createUserRoutes(g, mc, proxy, &handler.UserHandler{}, true)
	createAdminCommonUserRoutes(g, mc, proxy)
	createAdminAccountUserRoutes(g, mc, proxy, true)
	return router
}

func TestEmailVerificationIPLimit(t *testing.T) {
	const (
		profile = "/user/owner"
		ip      = "192.0.2.7"
		body    = `{ "email":"new@example.com", "email_verification_code":"001234" }`
	)
	server := miniredis.RunT(t)
	router := newEmailVerificationRouter(t, server)
	put := func(route, clientIP, payload string, expected int) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1"+route, strings.NewReader(payload))
		req.RemoteAddr = "10.0.0.5:4400"
		req.Header.Set("X-Forwarded-For", clientIP)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, expected, w.Code)
		if expected == http.StatusOK {
			require.Equal(t, payload, w.Body.String())
		}
	}
	for range 30 {
		put(profile, ip, body, http.StatusOK)
	}
	server.FastForward(59 * time.Second)
	put(profile, "192.0.2.8", body, http.StatusOK)
	put(profile, ip, `{"name":"profile update"}`, http.StatusOK)
	put(profile, ip, `{"email":"unchanged@example.com"}`, http.StatusOK)

	// The administrative aliases and another API replica share the budget.
	router = newEmailVerificationRouter(t, server)
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	for _, path := range []string{profile, "/admin/common/user/owner", "/admin/account/user/user/owner"} {
		put(path, "::ffff:"+ip, body, http.StatusTooManyRequests)
	}
	require.Contains(t, output.String(), `"result":"throttled"`)
	require.Contains(t, output.String(), `"ip":"192.0.2.7"`)
	require.NotContains(t, output.String(), "new@example.com")
	require.NotContains(t, output.String(), "001234")
	server.FastForward(time.Second)
	put(profile, ip, body, http.StatusOK)
	server.SetError("ERR unavailable")
	put(profile, ip, body, http.StatusInternalServerError)
	put(profile, ip, `{"name":"profile update"}`, http.StatusOK)
	put(profile, ip, "null", http.StatusBadRequest)
	put(profile, ip, strings.Repeat(" ", 1<<20)+body, http.StatusRequestEntityTooLarge)
}
