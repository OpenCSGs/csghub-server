package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
)

func TestSpaceLogsRoute_RequiresLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if user := c.GetHeader("X-Test-User"); user != "" {
			httpbase.SetCurrentUser(c, user)
		}
		c.Next()
	})

	var trace []string
	mustLogin := middleware.MustLogin()
	mc := middleware.MiddlewareCollection{}
	mc.Auth.NeedLogin = func(c *gin.Context) {
		trace = append(trace, "need_login:enter")
		require.False(t, c.Writer.Written(), "handler must not run before NeedLogin")
		mustLogin(c)
		if c.IsAborted() {
			trace = append(trace, "need_login:aborted")
			return
		}
		trace = append(trace, "need_login:next")
		c.Next()
		require.True(t, c.Writer.Written(), "handler should run after NeedLogin")
		trace = append(trace, "need_login:exit")
	}
	mc.Auth.NeedPhoneVerified = func(c *gin.Context) { c.Next() }
	mc.Repo.RepoExists = func(c *gin.Context) { c.Next() }

	spaceHandler := &handler.SpaceHandler{}
	group := engine.Group("/api/v1")
	createSpaceRoutes(
		&config.Config{},
		group,
		mc,
		spaceHandler,
		&handler.RepoHandler{},
		&handler.PullRequestHandler{},
		&handler.MonitorHandler{},
	)

	// Verify route exists and NeedLogin middleware is registered and executes before handler.
	requireRoute(t, engine.Routes(), http.MethodGet, "/api/v1/spaces/:namespace/:name/logs")

	req := httptest.NewRequest(http.MethodGet, "/api/v1/spaces/alice/demo/logs", nil)
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)
	require.Equal(t, http.StatusUnauthorized, resp.Code)
	require.Equal(t, []string{"need_login:enter", "need_login:aborted"}, trace)

	// Authenticated request passes NeedLogin first, then reaches SpaceHandler.Logs.
	trace = nil
	authReq := httptest.NewRequest(http.MethodGet, "/api/v1/spaces/alice/demo/logs?instance=bad%22", nil)
	authReq.Header.Set("X-Test-User", "alice")
	authResp := httptest.NewRecorder()
	engine.ServeHTTP(authResp, authReq)
	require.Equal(t, http.StatusBadRequest, authResp.Code)
	require.Equal(t, []string{"need_login:enter", "need_login:next", "need_login:exit"}, trace)
}
