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

func TestSubstrateActorRoutesAbsentInCE(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	require.NoError(t, createSubstrateActorRoutes(engine.Group("/api/v1"), middleware.MiddlewareCollection{}, nil))

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/substrate/actors"},
		{http.MethodGet, "/api/v1/substrate/actors"},
		{http.MethodGet, "/api/v1/substrate/actors/1"},
		{http.MethodPost, "/api/v1/substrate/actors/1/suspend"},
		{http.MethodPost, "/api/v1/substrate/actors/1/resume"},
		{http.MethodPost, "/api/v1/substrate/actors/1/restart"},
		{http.MethodDelete, "/api/v1/substrate/actors/1"},
	} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, http.StatusNotFound, rec.Code, "%s %s", tc.method, tc.path)
	}
}
