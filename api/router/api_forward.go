package router

import (
	"fmt"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
)

// createForwardRoutes initializes proxy handlers and registers their access gates.
func createForwardRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, config *config.Config) error {
	// dataflow proxy
	dataflowHandler, err := handler.NewDataflowProxyHandler(config)
	if err != nil {
		return fmt.Errorf("error creating data flow proxy handler:%w", err)
	}

	academyHandler, err := handler.NewAcademyProxyHandler(config)
	if err != nil {
		return fmt.Errorf("error creating academy proxy handler:%w", err)
	}

	supplydemandHandler, err := handler.NewSupplydemandProxyHandler(config)
	if err != nil {
		return fmt.Errorf("error creating supplydemand proxy handler:%w", err)
	}

	// AI Gateway playground proxy: authenticates the browser user, resolves the
	// builtin key server-side and forwards only an allowlisted inference path
	// to the configured gateway origin.
	if err := createAIGatewayPlaygroundRoutes(apiGroup, config); err != nil {
		return err
	}

	dataflowGrp := apiGroup.Group("/dataflow")
	dataflowGrp.Use(middleware.MustLogin())
	dataflowGrp.Any("/*any", dataflowHandler.Proxy)

	createAcademyForwardRoutes(apiGroup, academyHandler.Proxy)
	createAdminAcademyRoutes(apiGroup, middlewareCollection, academyHandler.AcademyProxyToAPI)

	supplydemandGrp := apiGroup.Group("/supplydemand")
	supplydemandGrp.Any("/*any", supplydemandHandler.Proxy)

	return nil
}

// createAIGatewayPlaygroundRoutes registers the generic model playground proxy.
// The route is login-gated; the handler further restricts the identity to a
// browser user session (JWT or user access token).
func createAIGatewayPlaygroundRoutes(apiGroup *gin.RouterGroup, config *config.Config) error {
	playgroundHandler, err := handler.NewAIGatewayPlaygroundProxyHandler(config)
	if err != nil {
		return fmt.Errorf("error creating aigateway playground proxy handler:%w", err)
	}
	playgroundGrp := apiGroup.Group("/aigateway/playground")
	playgroundGrp.Use(middleware.MustLogin())
	playgroundGrp.Any("/*path", playgroundHandler.Proxy())
	return nil
}

// createAcademyForwardRoutes preserves public and personal academy requests.
// The proxy handler rejects legacy administration paths before forwarding.
func createAcademyForwardRoutes(apiGroup *gin.RouterGroup, forward gin.HandlerFunc) {
	academyGrp := apiGroup.Group("/academy")
	academyGrp.Any("/*any", forward)
}
