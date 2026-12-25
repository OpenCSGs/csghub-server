//go:build !ee && !saas

package router

import (
	"github.com/gin-gonic/gin"

	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
)

// createSubstrateActorRoutes leaves the generic Substrate actor API out of CE.
func createSubstrateActorRoutes(_ *gin.RouterGroup, _ middleware.MiddlewareCollection, _ *config.Config) error {
	return nil
}
