package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

func TestCreateAIGatewayPlaygroundRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	apiGroup := engine.Group("/api/v1")

	require.NoError(t, createAIGatewayPlaygroundRoutes(apiGroup, &config.Config{}))

	for _, method := range []string{http.MethodPost, http.MethodGet} {
		requireRoute(t, engine.Routes(), method, "/api/v1/aigateway/playground/*path")
	}
}

func TestRegisterForwardProxyRoutesWiring(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if user := c.GetHeader("X-Test-Login-User"); user != "" {
			httpbase.SetCurrentUser(c, user)
		}
		c.Next()
	})
	apiGroup := engine.Group("/api/v1")

	var hits []string
	recordHandler := func(name string) gin.HandlerFunc {
		return func(c *gin.Context) {
			hits = append(hits, name)
			c.Status(http.StatusNoContent)
		}
	}
	var mc middleware.MiddlewareCollection
	mc.Auth.PlatformAdmin = func(...types.AdminPermission) gin.HandlerFunc {
		return func(c *gin.Context) { c.Next() }
	}
	registerForwardProxyRoutes(
		apiGroup,
		mc,
		recordHandler("dataflow"),
		recordHandler("academy"),
		func(api string, originParams ...string) gin.HandlerFunc {
			return recordHandler("academy-admin:" + api)
		},
		recordHandler("supplydemand"),
	)

	// /dataflow enforces MustLogin().
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/dataflow/jobs", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Empty(t, hits)

	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/dataflow/jobs", nil)
	req.Header.Set("X-Test-Login-User", "alice")
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code)

	// /academy and /supplydemand route to their registered forward handlers.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/academy/courses"},
		{http.MethodPost, "/api/v1/supplydemand/orders"},
	} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, http.StatusNoContent, w.Code)
	}
	require.Equal(t, []string{"dataflow", "academy", "supplydemand"}, hits)
}

func TestSanitizeUntrustedProxyRequestBoundary(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/supplydemand/orders?jwt=secret;jwt_token=secret2&x=%ZZ&keep=1", nil)
	req.Header.Set("Authorization", "Bearer user-jwt")
	req.Header.Set("Proxy-Authorization", "Basic secret")
	req.Header.Set("Cookie", "opencsg_jwt_session=secret")
	req.Header.Set("X-Api-Key", "api-key")
	req.Header.Set("Api-Key", "api-key-2")
	req.Header.Set("User-Agent", "supplydemand-client/1.0")
	for _, key := range []string{
		"User-Id", "User-Name", "User-Token", "User-Email", "User-UUID",
		"X-Academy-User-Uuid", "isadmin", "X-Admin", "X-Admin-Authorized", "X-Admin-Role", "X-Admin-User",
		"X-CSG-User-UUID", "X-CSG-User-Name", "X-CSG-User-Token", "X-CSG-User-Role",
		"X-CSGHub-Actor-ID", "X-CSGHub-Actor-Name", "X-CSGHub-Role", "X-CSGHub-Agent-Auth-Mode",
		"X-CSG-Agent-Name", "X-CSG-Agent-Execution-ID", "X-CSG-Session-Id", "X-CSG-Guest-ID",
		"X-Opencsg-User-Uuid", "X-User-Token",
	} {
		req.Header.Set(key, "spoofed")
	}

	common.SanitizeUntrustedProxyRequest(req)
	for _, key := range []string{
		"Authorization", "Proxy-Authorization", "Cookie", "X-Api-Key", "Api-Key",
		"User-Id", "User-Name", "User-Token", "User-Email", "User-UUID",
		"X-Academy-User-Uuid", "isadmin", "X-Admin", "X-Admin-Authorized", "X-Admin-Role", "X-Admin-User",
		"X-CSG-User-UUID", "X-CSG-User-Name", "X-CSG-User-Token", "X-CSG-User-Role",
		"X-CSGHub-Actor-ID", "X-CSGHub-Actor-Name", "X-CSGHub-Role", "X-CSGHub-Agent-Auth-Mode",
		"X-CSG-Agent-Name", "X-CSG-Agent-Execution-ID", "X-CSG-Session-Id", "X-CSG-Guest-ID",
		"X-Opencsg-User-Uuid", "X-User-Token",
	} {
		require.Empty(t, req.Header.Get(key), key)
	}
	require.Equal(t, "supplydemand-client/1.0", req.Header.Get("User-Agent"))
	require.Equal(t, "keep=1", req.URL.RawQuery)
}
