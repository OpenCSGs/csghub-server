package router

import (
	"fmt"
	"net/http"
	"sync"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
)

func NewRProxyRouter(config *config.Config) (*gin.Engine, error) {
	r, _, err := NewRProxyRouterWithCleanup(config)
	return r, err
}

// NewRProxyRouterWithCleanup creates the RProxy router with a single shared
// JWTRevocationStore reused across query-JWT session exchange, request
// authentication, and Custom UI callbacks. Call cleanup on server shutdown to
// release the shared Redis connection pool.
func NewRProxyRouterWithCleanup(config *config.Config) (*gin.Engine, func(), error) {
	revocationStore := middleware.NewJWTRevocationStore(config)
	initialized := false
	defer func() {
		if !initialized {
			_ = revocationStore.Close()
		}
	}()

	rproxyHandler, err := handler.NewRProxyHandlerWithRevocationStore(config, revocationStore)
	if err != nil {
		return nil, nil, fmt.Errorf("error creating rproxy handler:%w", err)
	}

	r := buildRProxyRouter(config, revocationStore, rproxyHandler)
	initialized = true
	cleanup := sync.OnceFunc(func() {
		_ = revocationStore.Close()
	})
	return r, cleanup, nil
}

func buildRProxyRouter(config *config.Config, revocationStore *middleware.JWTRevocationStore, rproxyHandler *handler.RProxyHandler) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(middleware.Log())
	r.Use(middleware.BuildCORS(config))
	store := cookie.NewStore([]byte(config.Space.SessionSecretKey))
	store.Options(sessions.Options{
		// SameSite: http.SameSiteNoneMode, // support 3rd part
		SameSite: http.SameSiteLaxMode,
		Secure:   config.EnableHTTPS,
		HttpOnly: true,
	})
	r.Use(sessions.Sessions("opencsg_jwt_session", store))
	// to access space with jwt token in query string
	r.Use(middleware.BuildJwtSessionWithRevocationStore(config.JWT.SigningKey, revocationStore))
	// to access model, finetune with any kind of tokens in auth header
	r.Use(middleware.NewAuthenticatorWithRevocationStore(config, 0, revocationStore)(middleware.WithAgentAccessToken))
	r.Any("/*api", middleware.AuthSessionWithRevocationStore(config, revocationStore), middleware.ForbidMultiSyncReadOnlyAccount(config), rproxyHandler.Proxy)
	return r
}
