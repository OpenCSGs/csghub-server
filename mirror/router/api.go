package router

import (
	"github.com/gin-contrib/pprof"
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/mirror/handler"
)

// NewRouter serves repository and LFS synchronization, including independently authorized administrator requests.
func NewRouter(config *config.Config) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(middleware.Log())
	needAPIKey := middleware.NeedAPIKey(config)

	//add router for golang pprof
	debugGroup := r.Group("/debug", needAPIKey)
	pprof.RouteRegister(debugGroup, "pprof")

	managerHandler, err := handler.NewManagerHandler(config)
	if err != nil {
		return nil, err
	}
	registerMirrorRoutes(r.Group("/api/v1"), middleware.Authenticator(config), needAPIKey, managerHandler)
	return r, nil
}

// registerMirrorRoutes keeps retired endpoints outside the authenticated Mirror API group.
func registerMirrorRoutes(api *gin.RouterGroup, authenticate, needAPIKey gin.HandlerFunc, manager *handler.ManagerHandler) {
	api.POST("/lfs_sync/stop_worker_by_id", middleware.DeprecatedRoute)
	api.POST("/lfs_sync/cancel", middleware.DeprecatedRoute)

	authenticated := api.Group("", authenticate)
	createAdminRoutes(authenticated, middleware.NewPlatformAdmin(), manager)
	authenticated.POST("/lfs_sync_internal/cancel", needAPIKey, manager.Cancel)
}
