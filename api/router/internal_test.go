package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
)

func TestNewRouterRequiresPrivateShellSecret(t *testing.T) {
	for _, setting := range []string{"", " ", "signing-key", " signing-key ", "shared-key"} {
		cfg := &config.Config{}
		cfg.JWT.SigningKey = "shared-key"
		cfg.GitalyServer.JWTSecret = setting
		engine, err := NewRouter(cfg, false)
		require.Nil(t, engine)
		require.ErrorContains(t, err, "STARHUB_SERVER_GITALY_JWT_SECRET")
		require.ErrorContains(t, err, "GitLab Shell")
		require.NotContains(t, err.Error(), "shared-key")
	}
}

// Every registered callback must bypass platform auth and then require Shell auth.
func TestInternalRoutesDelegateOnlyToShell(t *testing.T) {
	cfg := &config.Config{}
	cfg.GitalyServer.JWTSecret = "test-shell-secret"
	r := gin.New()
	delegated := false
	r.Use(middleware.NewAuthenticator(cfg)(), func(c *gin.Context) {
		delegated = true
		c.Next()
	})
	registerInternalRoutes(r, r.Group("/api/v1"), cfg, &handler.InternalHandler{})
	var routes []string
	for _, route := range r.Routes() {
		routes = append(routes, route.Method+" "+route.Path)
		req := httptest.NewRequest(route.Method, route.Path, nil)
		req.Header.Set("Authorization", "Unsupported platform-credential")
		res := httptest.NewRecorder()
		delegated = false
		r.ServeHTTP(res, req)
		require.True(t, delegated, route.Path)
		require.Equal(t, http.StatusUnauthorized, res.Code, route.Path)
		require.JSONEq(t, `{"error":"invalid GitLab Shell token"}`, res.Body.String())
	}
	require.ElementsMatch(t, []string{
		"POST /api/v1/internal/allowed", "POST /api/v1/internal/pre_receive", "POST /api/v1/internal/post_receive",
		"GET /api/v4/internal/authorized_keys", "POST /api/v4/internal/allowed", "POST /api/v4/internal/lfs_authenticate",
		"POST /api/v4/internal/pre_receive", "POST /api/v4/internal/post_receive",
	}, routes)
}
