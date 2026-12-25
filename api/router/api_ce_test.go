//go:build !ee && !saas

package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/component"
)

func TestCreateRepoRoutes_AdminIndustryScanNotRegistered_CE(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	apiGroup := engine.Group("/api/v1")

	createRepoRoutes(apiGroup, middleware.MiddlewareCollection{}, &handler.RepoHandler{})

	requireRoute(t, engine.Routes(), http.MethodPost, "/api/v1/models/:namespace/:name/mirror_from_saas")
	requireRoute(t, engine.Routes(), http.MethodGet, "/api/v1/models/:namespace/:name/mirror_from_saas/status")
	assertNoRoute(t, engine.Routes(), http.MethodPost, "/api/v1/admin/:repo_type/:namespace/:name/industry_tags/scan")
}

// TestAddOrgRoutes_CE verifies CE never enables hierarchy or Key member lookup routes.
func TestAddOrgRoutes_CE(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config := &config.Config{}
	config.Organization.EnableUnit = true
	require.False(t, config.IsHierarchicalOrganization())
	require.False(t, config.SupportsOrganizationKeyBinding())

	engine := gin.New()
	require.NoError(t, addOrgRoutes(engine.Group("/api/v1"), middleware.MiddlewareCollection{}, config))
	addOrganizationKeyMemberRoutes(engine.Group("/api/v1"), middleware.MiddlewareCollection{}, nil)
	assertNoRoute(t, engine.Routes(), http.MethodGet, "/api/v1/:repo_type/:namespace/:name/authorization/inheritance")
	require.Empty(t, engine.Routes())
}

func TestAddBatchMirrorRoutesNotRegisteredCE(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	addBatchMirrorRoutes(engine.Group("/api/v1/mirror"), &handler.MirrorHandler{})

	assertNoRoute(t, engine.Routes(), http.MethodPost, "/api/v1/mirror/batch")
}

// TestSystemConfigSelectorRoutesAbsent_CE verifies CE does not expose edition-specific system configuration routes.
func TestSystemConfigSelectorRoutesAbsent_CE(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	apiGroup := engine.Group("/api/v1")

	createAdminSystemConfigSelectorRoutes(apiGroup, middleware.MiddlewareCollection{}, &handler.ModelHandler{}, &handler.TagsHandler{}, &handler.AccountingHandler{})

	assertNoRoute(t, engine.Routes(), http.MethodGet, "/api/v1/admin/system/system_config/models")
	assertNoRoute(t, engine.Routes(), http.MethodGet, "/api/v1/admin/system/system_config/tags")
	require.Empty(t, engine.Routes())
}

// TestAccountStatusRoutesAbsentCE ensures community builds do not expose account restrictions.
func TestAccountStatusRoutesAbsentCE(t *testing.T) {
	engine := gin.New()
	createAdminAccountUserRoutes(engine.Group("/api/v1"), adminRouteTestMiddleware(), &handler.InternalServiceProxyHandler{}, true)
	for _, action := range []string{"ban", "unban", "revoke-tokens", "sync-casdoor-freeze"} {
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/v1/admin/account/user/user-uuid/"+action, nil))
		require.Equal(t, http.StatusNotFound, res.Code)
	}
}

// TestResourceStopWorkerDisabledCE verifies command startup needs no enterprise worker dependencies.
func TestResourceStopWorkerDisabledCE(t *testing.T) {
	stop, err := component.StartResourceStopWorker(context.Background(), nil)
	require.NoError(t, err)
	require.NotNil(t, stop)
	require.NotPanics(t, stop)
}

func TestInstanceShareRoutesUnavailableInCE(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	require.NoError(t, addInstanceShareRoutes(engine.Group("/api/v1"), middleware.MiddlewareCollection{}, &config.Config{}))
	res := httptest.NewRecorder()
	engine.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/instances/space/10/shares", nil))
	require.Equal(t, http.StatusNotFound, res.Code)
}
