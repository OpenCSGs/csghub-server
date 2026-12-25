package router

import (
	"fmt"

	"github.com/gin-contrib/pprof"
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/multisync/handler"
)

// NewRouter wires sync proxy routes with account checks before forwarding Git and LFS requests.
func NewRouter(config *config.Config) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(middleware.Log())
	needAPIKey := middleware.NeedAPIKey(config)

	//add router for golang pprof
	debugGroup := r.Group("/debug", needAPIKey)
	pprof.RouteRegister(debugGroup, "pprof")

	mpHandler, err := handler.NewMirrorProxyHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating rproxy handler:%w", err)
	}
	rGroup := r.Group("/:repo_type/:namespace/:name", middleware.MirrorTokenAccountCheck(), middleware.RestrictMultiSyncMirrorProxyToRead())
	{
		rGroup.POST("/git-upload-pack", mpHandler.Serve)
		rGroup.POST("/git-receive-pack", mpHandler.Serve)
		rGroup.GET("/info/refs", mpHandler.Serve)
		rGroup.GET("/HEAD", mpHandler.Serve)
		rGroup.GET("/objects/info/alternates", mpHandler.Serve)
		rGroup.GET("/objects/info/http-alternates", mpHandler.Serve)
		rGroup.GET("/objects/info/packs", mpHandler.Serve)
		rGroup.GET("/objects/info/:file", mpHandler.Serve)
		rGroup.GET("/objects/:head/:hash", mpHandler.Serve)
		rGroup.GET("/objects/pack/pack-:file", mpHandler.Serve)
		rGroup.POST("/info/lfs/objects/batch", mpHandler.ServeLFS)
		rGroup.GET("/info/lfs/objects/:oid", mpHandler.ServeLFS)
	}

	// r.Any("/*api", handler.Serve)

	return r, nil
}
