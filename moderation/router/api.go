package router

import (
	"fmt"
	"log/slog"
	"net/http"

	"opencsg.com/csghub-server/builder/instrumentation"

	"github.com/gin-contrib/pprof"
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/moderation/handler"
)

// auditAuthFailures records rejected unauthenticated business calls at warn
// level so the moderation exposure can be alerted on. It wraps the API-key gate.
func auditAuthFailures() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		ctx.Next()
		if ctx.Writer.Status() == http.StatusUnauthorized {
			slog.WarnContext(ctx.Request.Context(), "moderation business request rejected",
				slog.String("path", ctx.Request.URL.Path),
				slog.String("client_ip", ctx.ClientIP()),
			)
		}
	}
}

// registerBusinessRoutes owns the production assembly for the internal business
// endpoints: the API-key gate, the anonymous-attempt audit wrapper, and the
// handlers. Router tests reuse it so a missing gate fails the test.
func registerBusinessRoutes(apiV1Group *gin.RouterGroup, config *config.Config, repo *handler.RepoHandler, sensitive *handler.SensitiveHandler) {
	group := apiV1Group.Group("", auditAuthFailures(), middleware.NeedAPIKey(config))
	registerModelSafety(group)
	group.POST("/repo", repo.FullCheck)
	group.POST("/text", sensitive.Text)
	group.POST("/image", sensitive.Image)
	group.POST("/llmresp", sensitive.LlmResp)
	group.POST("/llmprompt", sensitive.LlmPrompt)
	group.POST("/media", sensitive.Media)
	group.POST("/media/result", sensitive.MediaResult)
}

func NewRouter(config *config.Config) (*gin.Engine, error) {
	if config.APIToken == "" {
		// Fail closed: NeedAPIKey treats an empty configured token as matching an
		// empty "Bearer " header, which would leave the business endpoints open.
		return nil, fmt.Errorf("moderation business endpoints require a non-empty APIToken")
	}
	r := gin.New()
	middleware.SetInfraMiddleware(r, config, instrumentation.Moderation)

	needAPIKey := middleware.NeedAPIKey(config)

	//add router for golang pprof
	debugGroup := r.Group("/debug", needAPIKey)
	pprof.RouteRegister(debugGroup, "pprof")

	apiV1Group := r.Group("/api/v1")
	// Business endpoints are internal-only; restore the shared platform API-key
	// gate that was left disabled, and log rejected anonymous attempts.
	mc, err := handler.NewRepoHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating repo handler:%w", err)
	}
	sc, err := handler.NewSensitiveHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating sensitive handler:%w", err)
	}
	registerBusinessRoutes(apiV1Group, config, mc, sc)

	adminGroup := apiV1Group.Group("/admin", middleware.Authenticator(config))

	// route: /admin/*
	adminGate := middleware.NewPlatformAdmin()
	createAdminRoutes(adminGroup, adminGate, config)
	if err := registerSecurityScanRoutes(apiV1Group, adminGroup, config, needAPIKey, adminGate); err != nil {
		return nil, err
	}

	return r, nil
}
