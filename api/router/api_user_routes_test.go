package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// platformAdminMock grants access to the administrator test identity.
func platformAdminMock(...types.AdminPermission) gin.HandlerFunc {
	return func(c *gin.Context) {
		currentUser := httpbase.GetCurrentUser(c)
		if currentUser == "" {
			httpbase.UnauthorizedError(c, errorx.ErrUserNotFound)
			c.Abort()
			return
		}
		if currentUser != "admin" {
			httpbase.ForbiddenError(c, errorx.ErrUserNotAdmin)
			c.Abort()
			return
		}
		c.Next()
	}
}

// setTestUser is a middleware that reads the X-Test-User header and sets it as
// the current user in the gin context. This avoids having to inject the user
// between route registration and request handling.
func setTestUser(c *gin.Context) {
	if user := c.GetHeader("X-Test-User"); user != "" {
		httpbase.SetCurrentUser(c, user)
	}
	c.Next()
}

// newUserRoutesTestRouter creates a gin router with the user routes registered
// exactly as in production, backed by a local test HTTP server so the proxy
// returns 200 on success.
func newUserRoutesTestRouter(t *testing.T) *gin.Engine {
	t.Helper()

	gin.SetMode(gin.TestMode)

	// Start a local backend that the proxy handler will forward requests to.
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(r.URL.RequestURI()))
	}))
	t.Cleanup(backend.Close)

	proxyHandler, err := handler.NewInternalServiceProxyHandler(backend.URL)
	if err != nil {
		t.Fatalf("failed to create proxy handler: %v", err)
	}

	mc := middleware.MiddlewareCollection{}
	mc.Auth.NeedLogin = middleware.MustLogin()
	mc.Auth.PlatformAdmin = platformAdminMock

	router := gin.New()
	router.Use(setTestUser)

	apiGroup := router.Group("/api/v1")
	createUserRoutes(apiGroup, mc, proxyHandler, &handler.UserHandler{}, true)

	return router
}

func TestUserRoutes_AnonymousAccess_Returns401(t *testing.T) {
	router := newUserRoutesTestRouter(t)

	tests := []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/api/v1/user/testuser"},
		{http.MethodDelete, "/api/v1/user/testuser"},
		{http.MethodDelete, "/api/v1/user/testuser/close_account"},
		{http.MethodGet, "/api/v1/user/testuser/tokens"},
		{http.MethodGet, "/api/v1/user/testuser/tokens/display"},
		{http.MethodPost, "/api/v1/admin/namespaces/lookup"},
	}

	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)

			assert.Equal(t, http.StatusUnauthorized, resp.Code,
				"anonymous %s %s should return 401", tc.method, tc.path)
		})
	}
}

func TestUserRoutes_NormalUser_DeleteUser_Returns403(t *testing.T) {
	router := newUserRoutesTestRouter(t)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/user/testuser", nil)
	req.Header.Set("X-Test-User", "normaluser")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusForbidden, resp.Code,
		"normal user DELETE /user/:username should return 403 (PlatformAdmin)")
}

func TestUserRoutes_Admin_DeleteUser_PassesThrough(t *testing.T) {
	router := newUserRoutesTestRouter(t)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/user/testuser", nil)
	req.Header.Set("X-Test-User", "admin")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusOK, resp.Code,
		"admin DELETE /user/:username should reach the proxy handler")
}

func TestAdminRoutes_NormalUser_BatchNamespaceLookup_Returns403(t *testing.T) {
	router := newUserRoutesTestRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/namespaces/lookup", nil)
	req.Header.Set("X-Test-User", "normaluser")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusForbidden, resp.Code,
		"normal user POST /api/v1/admin/namespaces/lookup should return 403")
}

func TestAdminRoutes_Admin_BatchNamespaceLookup_PassesThrough(t *testing.T) {
	router := newUserRoutesTestRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/namespaces/lookup", nil)
	req.Header.Set("X-Test-User", "admin")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusOK, resp.Code,
		"admin POST /api/v1/admin/namespaces/lookup should reach the proxy handler")
}

func TestUserRoutes_LoginUser_PutUser_PassesThrough(t *testing.T) {
	router := newUserRoutesTestRouter(t)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/user/testuser", nil)
	req.Header.Set("X-Test-User", "testuser")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusOK, resp.Code,
		"logged-in user PUT /user/:username should reach the proxy")
}

func TestUserRoutes_LoginUser_GetTokens_PassesThrough(t *testing.T) {
	router := newUserRoutesTestRouter(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/user/testuser/tokens", nil)
	req.Header.Set("X-Test-User", "testuser")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusOK, resp.Code,
		"logged-in user GET tokens should reach the proxy (ownership validated downstream)")
}

// =============================================================================
// Token write routes (POST/PUT/DELETE /token/:app/:token_name)
// =============================================================================

func newTokenRoutesTestRouter(t *testing.T) *gin.Engine {
	t.Helper()

	gin.SetMode(gin.TestMode)

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(backend.Close)

	proxyHandler, err := handler.NewInternalServiceProxyHandler(backend.URL)
	if err != nil {
		t.Fatalf("failed to create proxy handler: %v", err)
	}

	mc := middleware.MiddlewareCollection{}
	mc.Auth.NeedLogin = middleware.MustLogin()
	mc.Auth.NeedAPIKey = middleware.NeedAPIKey(&config.Config{APIToken: "test-api-key"})

	router := gin.New()
	router.Use(setTestUser)

	apiGroup := router.Group("/api/v1")
	createTokenRoutes(apiGroup, mc, proxyHandler)

	return router
}

func TestTokenRoutes_AnonymousWriteAccess_Returns401(t *testing.T) {
	router := newTokenRoutesTestRouter(t)

	tests := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/token/git/my-token"},
		{http.MethodPut, "/api/v1/token/git/my-token"},
		{http.MethodDelete, "/api/v1/token/git/my-token"},
	}

	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)

			assert.Equal(t, http.StatusUnauthorized, resp.Code,
				"anonymous %s %s should return 401", tc.method, tc.path)
		})
	}
}

func TestTokenRoutes_VerifyToken_RequiresAPIKey(t *testing.T) {
	router := newTokenRoutesTestRouter(t)

	t.Run("anonymous request is rejected with 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/token/some-token-value", nil)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)

		assert.Equal(t, http.StatusUnauthorized, resp.Code)
	})

	t.Run("user login without API key is rejected with 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/token/some-token-value", nil)
		req.Header.Set("X-Test-User", "testuser")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)

		assert.Equal(t, http.StatusUnauthorized, resp.Code)
	})

	t.Run("invalid API key is rejected with 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/token/some-token-value", nil)
		req.Header.Set("Authorization", "Bearer wrong-api-key")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)

		assert.Equal(t, http.StatusUnauthorized, resp.Code)
	})

	t.Run("valid API key passes through", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/token/some-token-value", nil)
		req.Header.Set("Authorization", "Bearer test-api-key")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)

		assert.Equal(t, http.StatusOK, resp.Code)
	})
}

func TestTokenRoutes_LoginUser_CreateToken_PassesThrough(t *testing.T) {
	router := newTokenRoutesTestRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/token/git/my-token", nil)
	req.Header.Set("X-Test-User", "testuser")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusOK, resp.Code,
		"logged-in user POST token should reach the proxy")
}

// =============================================================================
// Organization & member write routes
// =============================================================================

func newOrgRoutesTestRouter(t *testing.T) *gin.Engine {
	t.Helper()

	gin.SetMode(gin.TestMode)

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(backend.Close)

	proxyHandler, err := handler.NewInternalServiceProxyHandler(backend.URL)
	if err != nil {
		t.Fatalf("failed to create proxy handler: %v", err)
	}

	mc := middleware.MiddlewareCollection{}
	mc.Auth.NeedLogin = middleware.MustLogin()
	mc.Auth.PlatformAdmin = platformAdminMock

	router := gin.New()
	router.Use(setTestUser)

	apiGroup := router.Group("/api/v1")
	createOrgRoutes(apiGroup, mc, proxyHandler, &handler.OrganizationHandler{}, &config.Config{})

	return router
}

func TestOrgRoutes_AnonymousWriteAccess_Returns401(t *testing.T) {
	router := newOrgRoutesTestRouter(t)

	tests := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/organizations"},
		{http.MethodGet, "/api/v1/namespaces/mine/writable"},
		{http.MethodPut, "/api/v1/organization/testorg"},
		{http.MethodDelete, "/api/v1/organization/testorg"},
	}

	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)

			assert.Equal(t, http.StatusUnauthorized, resp.Code,
				"anonymous %s %s should return 401", tc.method, tc.path)
		})
	}
}

// TestOrgRoutes_DirectMemberSearch verifies both member lookup routes are edition-gated and require login.
func TestOrgRoutes_DirectMemberSearch(t *testing.T) {
	router := newOrgRoutesTestRouter(t)
	for _, tc := range []struct {
		user string
		code int
	}{{"", http.StatusUnauthorized}, {"member", http.StatusOK}} {
		if !(*config.Config)(nil).SupportsOrganizationKeyBinding() {
			tc.code = http.StatusNotFound
		}
		for _, path := range []string{
			"/api/v1/organizations/org-uuid/members?search=alice",
			"/api/v1/organization/uuid/org-uuid/members/member",
		} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("X-Test-User", tc.user)
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			assert.Equal(t, tc.code, resp.Code, "%s: %s", path, resp.Body.String())
		}
	}
}

func TestOrgRoutes_LoginUser_CreateOrg_PassesThrough(t *testing.T) {
	router := newOrgRoutesTestRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/organizations", nil)
	req.Header.Set("X-Test-User", "testuser")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusOK, resp.Code,
		"logged-in user POST /organizations should reach the proxy")
}

func TestOrgRoutes_LoginUser_ListWritableNamespaces_PassesThrough(t *testing.T) {
	router := newOrgRoutesTestRouter(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/mine/writable", nil)
	req.Header.Set("X-Test-User", "testuser")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusOK, resp.Code,
		"logged-in user GET writable organizations should reach the proxy")
}

func TestMemberRoutes_AnonymousWriteAccess_Returns401(t *testing.T) {
	router := newOrgRoutesTestRouter(t)

	tests := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/organization/testorg/members"},
		{http.MethodPut, "/api/v1/organization/testorg/members/testuser"},
		{http.MethodDelete, "/api/v1/organization/testorg/members/testuser"},
	}

	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)

			assert.Equal(t, http.StatusUnauthorized, resp.Code,
				"anonymous %s %s should return 401", tc.method, tc.path)
		})
	}
}

func TestMemberRoutes_LoginUser_AddMember_PassesThrough(t *testing.T) {
	router := newOrgRoutesTestRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/organization/testorg/members", nil)
	req.Header.Set("X-Test-User", "testuser")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusOK, resp.Code,
		"logged-in user POST members should reach the proxy (permission checked downstream)")
}

// =============================================================================
// GET /users (registered directly in NewRouter)
// =============================================================================

func newGetUsersTestRouter(t *testing.T) *gin.Engine {
	t.Helper()

	gin.SetMode(gin.TestMode)

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(backend.Close)

	proxyHandler, err := handler.NewInternalServiceProxyHandler(backend.URL)
	if err != nil {
		t.Fatalf("failed to create proxy handler: %v", err)
	}

	mc := middleware.MiddlewareCollection{}
	mc.Auth.NeedLogin = middleware.MustLogin()
	mc.Auth.PlatformAdmin = platformAdminMock

	router := gin.New()
	router.Use(setTestUser)

	apiGroup := router.Group("/api/v1")
	createUserRoutes(apiGroup, mc, proxyHandler, &handler.UserHandler{}, true)

	return router
}

func TestUsersListRoute_AnonymousAccess_Returns401(t *testing.T) {
	router := newGetUsersTestRouter(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusUnauthorized, resp.Code,
		"anonymous GET /users should return 401")
}

func TestUsersListRoute_LoginUser_Forbidden(t *testing.T) {
	router := newGetUsersTestRouter(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
	req.Header.Set("X-Test-User", "testuser")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusForbidden, resp.Code)
}

// TestUserRoutes_TokenDisplayProxy preserves the application filter and login
// requirement across the public API to user-service transport boundary.
func TestUserRoutes_TokenDisplayProxy(t *testing.T) {
	router := newUserRoutesTestRouter(t)
	for _, app := range []string{"git", "starship", "mirror"} {
		t.Run(app, func(t *testing.T) {
			path := "/api/v1/user/testuser/tokens/display?app=" + app
			// Real server requests are cancellable; this also keeps the proxy from
			// using legacy CloseNotify on httptest's response recorder.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
			req.Header.Set("X-Test-User", "testuser")
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			assert.Equal(t, http.StatusOK, resp.Code)
			assert.Equal(t, path, resp.Body.String())
		})
	}
}

// TestUserRoutes_OrgBuiltinBrowserRouteRemoved locks the security boundary:
// the organization builtin key is resolved server-side by the playground
// proxy and must not be reachable from a browser.
func TestUserRoutes_OrgBuiltinBrowserRouteRemoved(t *testing.T) {
	router := newUserRoutesTestRouter(t)
	assertNoRoute(t, router.Routes(), http.MethodGet, "/api/v1/namespaces/:uuid/apikeys/org-builtin")
}
func TestUserRoutes_BuiltinKeyDisplayProxy(t *testing.T) {
	router := newUserRoutesTestRouter(t)
	for _, suffix := range []string{"", "/display"} {
		for _, loggedIn := range []bool{false, true} {
			path := "/api/v1/namespaces/namespace-uuid/apikeys/builtin" + suffix
			ctx, cancel := context.WithCancel(context.Background())
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
			if loggedIn {
				req.Header.Set("X-Test-User", "alice")
			}
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			cancel()
			if loggedIn {
				assert.Equal(t, http.StatusOK, resp.Code)
				assert.Equal(t, "/api/v1/namespaces/namespace-uuid/apikeys/builtin/display", resp.Body.String())
				assert.Contains(t, resp.Header().Get("Cache-Control"), "no-store")
			} else {
				assert.Equal(t, http.StatusUnauthorized, resp.Code)
			}
		}
	}
}
