package router

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/config"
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
