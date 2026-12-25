//go:build !ee && !saas

package router

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/handler"
)

func registerEdgeInferenceRoutes(*gin.RouterGroup, inferenceMiddlewares, *handler.AnthropicHandlerImpl, *handler.RealtimeHandlerImpl) {
}
