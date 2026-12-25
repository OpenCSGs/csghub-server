//go:build !ee && !saas

package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/middleware"
)

func TestAdminSecurityScanRoutesAbsentInCE(t *testing.T) {
	engine := gin.New()
	require.NoError(t, createSecurityScanRoutes(engine.Group("/api/v1"), middleware.MiddlewareCollection{}, nil, nil))
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/admin/asset/model/models/team/model/security-scans/summary"},
		{http.MethodGet, "/admin/asset/space/spaces/team/demo/security-scans/summary"},
		{http.MethodPost, "/admin/asset/space/spaces/team/demo/security-scans/runs"},
		{http.MethodPost, "/spaces/team/demo/security-scans/rescan"},
		{http.MethodGet, "/spaces/team/demo/security-scans/admission"},
	} {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(route.method, "/api/v1"+route.path, nil))
		require.Equal(t, http.StatusNotFound, recorder.Code, route.path)
	}
}
