package router

import (
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/config"
)

// TestNewRouterRejectsUnavailableGitJWTStore ensures every edition aborts router initialization on Redis failure.
func TestNewRouterRejectsUnavailableGitJWTStore(t *testing.T) {
	redis := miniredis.RunT(t)
	redis.SetError("ERR Redis unavailable")
	cfg := &config.Config{}
	cfg.GitalyServer.JWTSecret = "test-shell-secret"
	cfg.Redis.Endpoint = redis.Addr()
	router, err := NewRouter(cfg, false)
	require.ErrorContains(t, err, "error creating Git JWT authenticator")
	require.ErrorContains(t, err, "pinging Redis")
	require.Nil(t, router, "the API must not start with an unusable Git/LFS JWT authenticator")
}

func requireRoute(t *testing.T, routes gin.RoutesInfo, method, path string) {
	t.Helper()

	for _, route := range routes {
		if route.Method == method && route.Path == path {
			return
		}
	}

	require.Failf(t, "route not found", "expected route %s %s to be registered", method, path)
}

func assertNoRoute(t *testing.T, routes gin.RoutesInfo, method, path string) {
	t.Helper()

	for _, route := range routes {
		if route.Method == method && route.Path == path {
			require.Failf(t, "unexpected route found", "did not expect route %s %s to be registered", method, path)
		}
	}
}
