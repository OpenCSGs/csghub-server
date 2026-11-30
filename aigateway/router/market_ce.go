//go:build !ee && !saas

package router

import (
	"github.com/gin-gonic/gin"

	"opencsg.com/csghub-server/aigateway/handler"
)

// createMarketRoutes is a no-op: the API market is an EE/SaaS feature.
func createMarketRoutes(*gin.RouterGroup, *handler.OpenAIHandlerImpl) {}
