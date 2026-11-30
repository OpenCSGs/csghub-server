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
	require.NoError(t, createAdminSecurityScanRoutes(engine.Group("/api/v1"), middleware.MiddlewareCollection{}, nil))
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/asset/model/models/team/model/security-scans/summary", nil))
	require.Equal(t, http.StatusNotFound, recorder.Code)
}
