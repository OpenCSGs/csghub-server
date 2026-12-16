package router

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"opencsg.com/csghub-server/aigateway/httparchive"
	bldprometheus "opencsg.com/csghub-server/builder/prometheus"

	"opencsg.com/csghub-server/builder/instrumentation"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/handler"
	gwmw "opencsg.com/csghub-server/aigateway/middleware"
	gatewaytypes "opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/i18n"
)

// NewRouter initializes handlers and registers authenticated service routes.
func NewRouter(config *config.Config) (*gin.Engine, func(), error) {
	archiveConfig := *config
	if archiveConfig.HTTPArchive.Directory != "" {
		archiveConfig.HTTPArchive.Directory = filepath.Join(config.HTTPArchive.Directory, "gateway")
	}
	archiveCleanup, err := httparchive.Init(&archiveConfig)
	if err != nil {
		// Archive availability must not prevent model serving. The initialization
		// error metric remains visible even when no recorder could start.
		slog.Error("HTTP archive unavailable; serving continues without capture until restart", "error", err)
		archiveCleanup = func() {}
	}
	routerInitialized := false
	defer func() {
		if !routerInitialized && archiveCleanup != nil {
			archiveCleanup()
		}
	}()
	r := gin.New()
	middleware.SetInfraMiddleware(r, config, instrumentation.Aigateway)
	r.Use(middleware.BuildCORS(config))
	store := cookie.NewStore([]byte(config.Space.SessionSecretKey))
	store.Options(sessions.Options{
		// SameSite: http.SameSiteNoneMode, // support 3rd part
		SameSite: http.SameSiteLaxMode,
		Secure:   config.EnableHTTPS,
		HttpOnly: true,
	})
	r.Use(sessions.Sessions("opencsg_jwt_session", store))
	r.Use(middleware.BuildJwtSession(config.JWT.SigningKey))

	bldprometheus.InitMetrics()

	middlewareCollection := middleware.MiddlewareCollection{}
	middlewareCollection.Auth.NeedLogin = middleware.MustLogin()
	middlewareCollection.Auth.PlatformAdmin = middleware.NewPlatformAdmin()
	middlewareCollection.Auth.NeedPhoneVerified = middleware.NeedPhoneVerified(config)
	middlewareCollection.Auth.NeedAccessToken = middleware.NeedAccessToken()
	middlewareCollection.License.Check = middleware.CheckLicense(config)
	middlewareCollection.Auth.MustUserOrgApiKey = middleware.MustUserOrgApiKey(config)

	openAIhandler, err := handler.NewOpenAIHandlerFromConfig(config)
	if err != nil {
		return nil, nil, fmt.Errorf("error creating openai handler :%w", err)
	}
	defer func() {
		if !routerInitialized {
			_ = openAIhandler.Shutdown(context.Background())
		}
	}()

	r.Use(openAIhandler.PinPolicy)

	// Metrics middleware: manages request lifecycle metrics for inference
	// routes.  Each route opts in by including metricsMw in its handler chain.
	// Returns a no-op handler + cleanup when the metrics feature is not
	// compiled in (ce build).
	metricsMW, metricsCleanup := newMetricsMiddleware(config, openAIhandler.UpstreamLoadAtStart)
	// quota limit middleware
	quotaMW := gwmw.NewApiKeyQuotaMiddleware(config)

	// api key scope resolution middleware: records the model/priority scope
	// on the media inference routes that do not run the quota middleware, so
	// the planner's model scope guard sees the same scope there. It never
	// parses request bodies and never enforces usage limits.
	scopeMW := gwmw.NewApiKeyScopeMiddleware(config)

	// User-tag resolution middleware: the inference APIs and the single-model
	// detail endpoint consume the caller's upstream channel priority; the
	// public catalogue listing does not, so it is not mounted there (no
	// unused join query per list request).
	userTagsMW := gwmw.NewUserTagsMiddleware(gwmw.NewDBUserPriorityResolver())

	groups := createAuthenticatedRoutes(r, config, openAIhandler, inferenceMiddlewares{
		apiKey: middlewareCollection.Auth.MustUserOrgApiKey,
		quota:  quotaMW, scope: scopeMW, userTags: userTagsMW, metrics: metricsMW,
		securityEvents: handler.NewSecurityEventsHandler(config),
	})

	// Only admin routes need localized error messages; customer-facing
	// inference APIs skip i18n initialization entirely.
	i18n.InitLocalizersFromEmbedFile()
	groups.admin.Use(middleware.ModifyAcceptLanguageMiddleware(), middleware.LocalizedErrorMiddleware())
	createAdminTokenPlanModelRoutes(groups.admin, middlewareCollection, openAIhandler, scopeMW)
	createMarketRoutes(groups.apiV1, openAIhandler)

	mcpProxy, err := handler.NewMCPProxyHandler(config)
	if err != nil {
		return nil, nil, fmt.Errorf("error creating mcp proxy handler :%w", err)
	}
	createMCPRoute(groups.v1, mcpProxy)

	cleanup, err := extendRoutes(groups.v1, groups.apiV1, groups.admin, middlewareCollection, config)
	if err != nil {
		return nil, nil, fmt.Errorf("error creating extended routes :%w", err)
	}
	cleanup = combineCleanup(cleanup, metricsCleanup)
	cleanup = combineCleanup(cleanup, func() {
		_ = openAIhandler.Shutdown(context.Background())
	})

	cleanup = sync.OnceFunc(combineCleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if err := groups.realtime.Shutdown(ctx); err != nil {
			slog.Error("realtime shutdown did not drain all sessions and metering publishes", "error", err)
		}
	}, cleanup, archiveCleanup))
	routerInitialized = true
	return r, cleanup, nil
}

// authenticatedRouteGroups holds the ordinary-auth groups and the realtime handler used during shutdown.
type authenticatedRouteGroups struct {
	v1       *gin.RouterGroup
	apiV1    *gin.RouterGroup
	admin    *gin.RouterGroup
	realtime *handler.RealtimeHandlerImpl
}

// createAuthenticatedRoutes owns the authentication boundary shared by production and route tests.
// Inference routes are registered before ordinary authentication, and all other groups are created after it.
func createAuthenticatedRoutes(r *gin.Engine, config *config.Config, openAIhandler *handler.OpenAIHandlerImpl, mw inferenceMiddlewares) authenticatedRouteGroups {
	auth := middleware.NewAuthenticatorWithUserServiceTimeout(config, gatewaytypes.LookupTimeout)
	inference := r.Group("", auth(middleware.WithAPIKey))
	realtime := createInferenceRoutes(inference, openAIhandler, mw)

	r.Use(auth())
	r.GET("/metrics", gin.WrapH(promhttp.Handler()))
	v1Group := r.Group("/v1")
	apiV1Group := r.Group("/api/v1")
	return authenticatedRouteGroups{
		v1:       v1Group,
		apiV1:    apiV1Group,
		admin:    apiV1Group.Group("/admin"),
		realtime: realtime,
	}
}

func combineCleanup(cleanups ...func()) func() {
	return func() {
		for _, cleanup := range cleanups {
			if cleanup != nil {
				cleanup()
			}
		}
	}
}

func createMCPRoute(v1Group *gin.RouterGroup, mcpProxy handler.MCPProxyHandler) {
	mcpGroup := v1Group.Group("mcp")
	mcpGroup.GET("/resources", mcpProxy.Resources)

	mcpGroup.Any("/:servicename/*any", mcpProxy.ProxyToApi(""))
}

// inferenceMiddlewares preserves the existing per-operation authorization and accounting chain.
type inferenceMiddlewares struct {
	apiKey   gin.HandlerFunc
	quota    gin.HandlerFunc
	scope    gin.HandlerFunc
	userTags gin.HandlerFunc
	metrics  gin.HandlerFunc
	// securityEvents serves the verdict query API of security-evaluation
	// jobs. Nil (route tests) skips the route.
	securityEvents *handler.SecurityEventsHandler
}

// createInferenceRoutes registers model discovery and API-key-only operations on the inference group.
func createInferenceRoutes(inference *gin.RouterGroup, openAIhandler *handler.OpenAIHandlerImpl, mw inferenceMiddlewares) *handler.RealtimeHandlerImpl {
	inference.Use(gwmw.AutoProfileHeaderGuard())
	v1Group := inference.Group("/v1")
	APIKeyMW, quotaMW, scopeMW := mw.apiKey, mw.quota, mw.scope
	userTagsMW, metricsMW := mw.userTags, mw.metrics

	// AnthropicHandlerImpl embeds OpenAIHandlerImpl and adds the
	// Anthropic Messages protocol on top of the shared infrastructure.
	anthropicHandler := handler.NewAnthropicHandler(openAIhandler)
	rerankHandler := handler.NewRerankHandler(openAIhandler)
	embeddingHandler := handler.NewEmbeddingHandler(openAIhandler)
	ocrHandler := handler.NewOcrHandler(openAIhandler)
	visionHandler := handler.NewVisionHandler(openAIhandler)
	audioHandler := handler.NewAudioHandler(openAIhandler)
	speechHandler := handler.NewSpeechHandler(openAIhandler)
	imageHandler := handler.NewImageHandler(openAIhandler)
	videoHandler := handler.NewVideoHandler(openAIhandler)
	responsesHandler := handler.NewResponsesHandler(openAIhandler)
	chatHandler := handler.NewChatHandler(openAIhandler)
	jevHandler := handler.NewJevHandler(openAIhandler)
	decisionsHandler := handler.NewDecisionsHandler(openAIhandler)
	realtimeHandler := handler.NewRealtimeHandler(openAIhandler)
	// text token routes
	// Also mount the Anthropic Messages API under /anthropic/v1 to match the
	// official Anthropic API path layout. Both /v1/messages and
	// /anthropic/v1/messages are supported.
	anthropicGroup := inference.Group("/anthropic/v1")
	anthropicGroup.POST("/messages", APIKeyMW, quotaMW, userTagsMW, metricsMW, anthropicHandler.Messages)

	// The scope middleware feeds the API key model scope consumed by
	// ListModels/GetModel. The full quota middleware would bring usage
	// limits (429) into these metadata endpoints and probe the user
	// service with non-API-key tokens (JWT/OAuth), so only scope is
	// resolved here; non-API-key identities pass through unrestricted.
	v1Group.GET("/models", scopeMW, openAIhandler.ListModels)
	v1Group.GET("/models/*model", scopeMW, userTagsMW, openAIhandler.GetModel)
	v1Group.POST("/responses", APIKeyMW, quotaMW, userTagsMW, metricsMW, responsesHandler.Responses)
	v1Group.POST("/chat/completions", APIKeyMW, quotaMW, userTagsMW, metricsMW, chatHandler.Chat)
	v1Group.POST("/systemone", APIKeyMW, quotaMW, userTagsMW, metricsMW, jevHandler.SystemOne)
	v1Group.POST("/decisions", APIKeyMW, quotaMW, userTagsMW, metricsMW, decisionsHandler.Decisions)
	v1Group.POST("/messages", APIKeyMW, quotaMW, userTagsMW, metricsMW, anthropicHandler.Messages)
	// Realtime (WebSocket, OpenAI Realtime protocol): the connection is
	// hijacked in the handler after auth/quota/metrics have run.
	v1Group.GET("/realtime", APIKeyMW, quotaMW, userTagsMW, metricsMW, realtimeHandler.Realtime)
	v1Group.POST("/embeddings", APIKeyMW, quotaMW, userTagsMW, metricsMW, embeddingHandler.Embedding)
	v1Group.POST("/rerank", APIKeyMW, quotaMW, userTagsMW, metricsMW, rerankHandler.Rerank)

	// image and audio and video routes
	v1Group.POST("/images/generations", APIKeyMW, scopeMW, userTagsMW, metricsMW, imageHandler.GenerateImage)
	v1Group.POST("/images/edits", APIKeyMW, scopeMW, userTagsMW, metricsMW, imageHandler.EditImage)
	v1Group.POST("/audio/transcriptions", APIKeyMW, scopeMW, userTagsMW, metricsMW, audioHandler.Transcription)
	v1Group.POST("/audio/speech", APIKeyMW, scopeMW, userTagsMW, metricsMW, speechHandler.Speech)
	v1Group.POST("/audio/speech/batch", APIKeyMW, scopeMW, userTagsMW, metricsMW, speechHandler.SpeechBatch)
	// Voice management and video retrieval resolve a model target (and proxy
	// to the picked upstream), so they need the same channel-priority gate as
	// the generation routes above; otherwise a restricted caller could reach
	// an upstream tier their user tags deny.
	v1Group.GET("/audio/voices", APIKeyMW, userTagsMW, openAIhandler.ListVoices)
	v1Group.POST("/audio/voices", APIKeyMW, userTagsMW, openAIhandler.UploadVoice)
	v1Group.PUT("/audio/voices", APIKeyMW, userTagsMW, openAIhandler.UpdateVoice)
	v1Group.DELETE("/audio/voices/:name", APIKeyMW, userTagsMW, openAIhandler.DeleteVoice)
	v1Group.POST("/videos", APIKeyMW, scopeMW, userTagsMW, metricsMW, videoHandler.CreateVideo)
	v1Group.GET("/videos/:video_id", APIKeyMW, userTagsMW, metricsMW, videoHandler.GetVideo)
	v1Group.GET("/videos/:video_id/content", APIKeyMW, userTagsMW, metricsMW, videoHandler.GetVideoContent)
	v1Group.POST("/video/generations", APIKeyMW, scopeMW, userTagsMW, metricsMW, videoHandler.CreateVideo)
	v1Group.GET("/video/generations/:video_id", APIKeyMW, userTagsMW, metricsMW, videoHandler.GetVideo)
	v1Group.GET("/video/generations/:video_id/content", APIKeyMW, userTagsMW, metricsMW, videoHandler.GetVideoContent)
	v1Group.POST("/ocr", APIKeyMW, scopeMW, userTagsMW, metricsMW, ocrHandler.OCR)
	v1Group.POST("/detections", APIKeyMW, scopeMW, userTagsMW, metricsMW, visionHandler.Detect)
	v1Group.POST("/segmentations", APIKeyMW, scopeMW, userTagsMW, metricsMW, visionHandler.Segment)

	// Security-evaluation jobs query their own verdicts here. The route lives
	// on the inference group because the evaluation job authenticates with a
	// builtin user/org API key, which the ordinary JWT-only groups reject.
	if mw.securityEvents != nil {
		v1Group.GET("/security/events", APIKeyMW, mw.securityEvents.ListSecurityEvents)
		v1Group.POST("/security/events", APIKeyMW, mw.securityEvents.ListSecurityEvents)
	}

	return realtimeHandler
}
