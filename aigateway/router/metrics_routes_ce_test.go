//go:build !ee && !saas

package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/config"
)

func TestCEMetricsDoesNotRecordIngressEvents(t *testing.T) {
	mw, cleanup := newMetricsMiddleware(&config.Config{}, nil, make(measuredInferenceRoutes))
	t.Cleanup(cleanup)
	require.Nil(t, mw.rejections)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/route", mw.requests, func(c *gin.Context) { c.Status(http.StatusNoContent) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/route", nil))
	require.Equal(t, http.StatusNoContent, w.Code)
}
