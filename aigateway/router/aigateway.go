package router

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"opencsg.com/csghub-server/aigateway/httparchive"
	bldprometheus "opencsg.com/csghub-server/builder/prometheus"

	"opencsg.com/csghub-server/builder/instrumentation"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component"
	"opencsg.com/csghub-server/aigateway/handler"
	gwmw "opencsg.com/csghub-server/aigateway/middleware"
	gatewaytypes "opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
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
	if err := middleware.InstallActorIdentityBoundary(r, config); err != nil {
		return nil, nil, err
	}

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

	measuredRoutes := make(measuredInferenceRoutes)
	metrics, metricsCleanup := newMetricsMiddleware(config, openAIhandler.UpstreamLoadAtStart, measuredRoutes)
	if metrics.rejections != nil {
		r.Use(metrics.rejections)
	}
	r.Use(middleware.BuildGatewayCORS(config))
	store := cookie.NewStore([]byte(config.Space.SessionSecretKey))
	store.Options(sessions.Options{
		// SameSite: http.SameSiteNoneMode, // support 3rd part
		SameSite: http.SameSiteLaxMode,
		Secure:   config.EnableHTTPS,
		HttpOnly: true,
	})
	r.Use(sessions.Sessions("opencsg_jwt_session", store))
	revocationStore := middleware.NewJWTRevocationStore(config)
	defer func() {
		if !routerInitialized {
			_ = revocationStore.Close()
		}
	}()
	r.Use(middleware.BuildJwtSessionWithRevocationStore(config.JWT.SigningKey, revocationStore))

	r.Use(openAIhandler.PinPolicy)

	// L1 cache for inference API key verification (with preloaded quotas/scopes)
	// and user routing-tag priority, paired with Redis Pub/Sub active invalidation.
	authUserSvc := rpc.NewUserSvcHttpClientWithTimeout(
		fmt.Sprintf("%s:%d", config.User.Host, config.User.Port),
		gatewaytypes.LookupTimeout,
		rpc.AuthWithApiKey(config.APIToken),
	)
	authCache := component.NewAuthQuotaCache(authUserSvc, database.NewUserTagStore(), component.AuthQuotaCacheOptions{})
	if config.Redis.Endpoint != "" {
		invalidationRedis, rcErr := cache.NewAutoReconnectCache(context.Background(), cache.RedisConfig{
			Addr:     config.Redis.Endpoint,
			Username: config.Redis.User,
			Password: config.Redis.Password,
		})
		if rcErr != nil {
			slog.Warn("initial redis ping failed for auth cache invalidation; starting listener with auto-reconnect", slog.Any("error", rcErr))
		}
		if invalidationRedis != nil {
			authCache.StartInvalidationListener(invalidationRedis)
		}
	}
	defer func() {
		if !routerInitialized {
			authCache.Close()
		}
	}()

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
	userTagsMW := gwmw.NewUserTagsMiddleware(authCache)

	groups := createAuthenticatedRoutes(r, config, openAIhandler, inferenceMiddlewares{
		// Admission must observe a committed revocation even during pub/sub loss.
		// Keep the independent priority cache and quota preloading.
		authOpts:        []middleware.AuthenticatorOption{middleware.WithAccessTokenVerifier(authUserSvc.VerifyByAccessTokenWithQuotas)},
		revocationStore: revocationStore,
		apiKey:          middlewareCollection.Auth.MustUserOrgApiKey,
		quota:           quotaMW,
		scope:           scopeMW,
		userTags:        userTagsMW,
		metrics:         metrics.requests,
		measuredRoutes:  measuredRoutes,
		securityEvents:  handler.NewSecurityEventsHandler(config),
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
	createMCPRoute(groups.agentV1, mcpProxy)

	cleanup, err := extendRoutes(groups, middlewareCollection, config)
	if err != nil {
		return nil, nil, fmt.Errorf("error creating extended routes :%w", err)
	}
	cleanup = combineCleanup(cleanup, metricsCleanup, authCache.Close, func() {
		_ = revocationStore.Close()
	})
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

// authenticatedRouteGroups holds the route groups and the realtime handler used during shutdown.
type authenticatedRouteGroups struct {
	v1       *gin.RouterGroup
	agentV1  *gin.RouterGroup
	apiV1    *gin.RouterGroup
	admin    *gin.RouterGroup
	realtime *handler.RealtimeHandlerImpl
}

// createAuthenticatedRoutes owns the authentication boundary shared by production and route tests.
// Only inference and agent routes accept short-lived agent access tokens.
func createAuthenticatedRoutes(r *gin.Engine, config *config.Config, openAIhandler *handler.OpenAIHandlerImpl, mw inferenceMiddlewares) authenticatedRouteGroups {
	auth := middleware.NewAuthenticatorWithRevocationStore(config, gatewaytypes.LookupTimeout, mw.revocationStore)
	authOpts := make([]middleware.AuthenticatorOption, 0, 2+len(mw.authOpts))
	authOpts = append(authOpts, middleware.WithAPIKey, middleware.WithAgentAccessToken)
	authOpts = append(authOpts, mw.authOpts...)
	inference := r.Group("", auth(authOpts...))
	realtime := createInferenceRoutes(inference, openAIhandler, mw)

	ordinaryAuth := auth()
	r.GET("/metrics", ordinaryAuth, gin.WrapH(promhttp.Handler()))
	v1Group := r.Group("/v1", ordinaryAuth)
	// agentV1 carries the non-inference proxy/MCP routes that Substrate
	// agents reach through OPENCSG_AIGATEWAY_ORIGIN; admin and ordinary
	// /api/v1 routes stay on the agent-token-rejecting groups above.
	agentV1Group := r.Group("/v1", auth(middleware.WithAgentAccessToken))
	apiV1Group := r.Group("/api/v1", ordinaryAuth)
	return authenticatedRouteGroups{
		v1:       v1Group,
		agentV1:  agentV1Group,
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
	authOpts        []middleware.AuthenticatorOption
	revocationStore *middleware.JWTRevocationStore
	measuredRoutes  measuredInferenceRoutes
	apiKey          gin.HandlerFunc
	quota           gin.HandlerFunc
	scope           gin.HandlerFunc
	userTags        gin.HandlerFunc
	metrics         gin.HandlerFunc
	// securityEvents serves the verdict query API of security-evaluation
	// jobs. Nil (route tests) skips the route.
	securityEvents *handler.SecurityEventsHandler
}

// createInferenceRoutes registers model discovery and API-key-only operations on the inference group.
func createInferenceRoutes(inference *gin.RouterGroup, openAIhandler *handler.OpenAIHandlerImpl, mw inferenceMiddlewares) *handler.RealtimeHandlerImpl {
	inference.Use(gwmw.AutoProfileHeaderGuard(), func(c *gin.Context) {
		c.Request = c.Request.WithContext(handler.WithInferenceProxyRequest(c.Request.Context()))
	})
	v1Group := inference.Group("/v1")
	APIKeyMW, quotaMW, scopeMW := mw.apiKey, mw.quota, mw.scope
	userTagsMW := mw.userTags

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
	mw.registerMeasured(anthropicGroup, http.MethodPost, "/messages", anthropicHandler.Messages, APIKeyMW, quotaMW, userTagsMW)
	registerEdgeInferenceRoutes(inference, mw, anthropicHandler, realtimeHandler)

	// The scope middleware feeds the API key model scope consumed by
	// ListModels/GetModel. The full quota middleware would bring usage
	// limits (429) into these metadata endpoints and probe the user
	// service with non-API-key tokens (JWT/OAuth), so only scope is
	// resolved here; non-API-key identities pass through unrestricted.
	v1Group.GET("/models", scopeMW, openAIhandler.ListModels)
	v1Group.GET("/models/*model", scopeMW, userTagsMW, openAIhandler.GetModel)
	mw.registerMeasured(v1Group, http.MethodPost, "/responses", responsesHandler.Responses, APIKeyMW, quotaMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/chat/completions", chatHandler.Chat, APIKeyMW, quotaMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/systemone", jevHandler.SystemOne, APIKeyMW, quotaMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/decisions", decisionsHandler.Decisions, APIKeyMW, quotaMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/messages", anthropicHandler.Messages, APIKeyMW, quotaMW, userTagsMW)
	// Realtime (WebSocket, OpenAI Realtime protocol): the connection is
	// hijacked in the handler after auth/quota/metrics have run.
	mw.registerMeasured(v1Group, http.MethodGet, "/realtime", realtimeHandler.Realtime, APIKeyMW, quotaMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/embeddings", embeddingHandler.Embedding, APIKeyMW, quotaMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/rerank", rerankHandler.Rerank, APIKeyMW, quotaMW, userTagsMW)

	// image and audio and video routes
	mw.registerMeasured(v1Group, http.MethodPost, "/images/generations", imageHandler.GenerateImage, APIKeyMW, scopeMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/images/edits", imageHandler.EditImage, APIKeyMW, scopeMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/audio/transcriptions", audioHandler.Transcription, APIKeyMW, scopeMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/audio/speech", speechHandler.Speech, APIKeyMW, scopeMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/audio/speech/batch", speechHandler.SpeechBatch, APIKeyMW, scopeMW, userTagsMW)
	// Voice management and video retrieval resolve a model target (and proxy
	// to the picked upstream), so they need the same channel-priority gate as
	// the generation routes above; otherwise a restricted caller could reach
	// an upstream tier their user tags deny.
	v1Group.GET("/audio/voices", APIKeyMW, userTagsMW, openAIhandler.ListVoices)
	v1Group.POST("/audio/voices", APIKeyMW, userTagsMW, openAIhandler.UploadVoice)
	v1Group.PUT("/audio/voices", APIKeyMW, userTagsMW, openAIhandler.UpdateVoice)
	v1Group.DELETE("/audio/voices/:name", APIKeyMW, userTagsMW, openAIhandler.DeleteVoice)
	mw.registerMeasured(v1Group, http.MethodPost, "/videos", videoHandler.CreateVideo, APIKeyMW, scopeMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodGet, "/videos/:video_id", videoHandler.GetVideo, APIKeyMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodGet, "/videos/:video_id/content", videoHandler.GetVideoContent, APIKeyMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/video/generations", videoHandler.CreateVideo, APIKeyMW, scopeMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodGet, "/video/generations/:video_id", videoHandler.GetVideo, APIKeyMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodGet, "/video/generations/:video_id/content", videoHandler.GetVideoContent, APIKeyMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/ocr", ocrHandler.OCR, APIKeyMW, scopeMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/detections", visionHandler.Detect, APIKeyMW, scopeMW, userTagsMW)
	mw.registerMeasured(v1Group, http.MethodPost, "/segmentations", visionHandler.Segment, APIKeyMW, scopeMW, userTagsMW)

	// Security-evaluation jobs query their own verdicts here. The route lives
	// on the inference group because the evaluation job authenticates with a
	// builtin user/org API key, which the ordinary JWT-only groups reject.
	if mw.securityEvents != nil {
		v1Group.GET("/security/events", APIKeyMW, mw.securityEvents.ListSecurityEvents)
		v1Group.POST("/security/events", APIKeyMW, mw.securityEvents.ListSecurityEvents)
	}

	return realtimeHandler
}

type inferenceMetricsMiddleware struct {
	requests   gin.HandlerFunc
	rejections gin.HandlerFunc
}

type inferenceRoute struct {
	method string
	path   string
}

// Gin sets FullPath to the matched pattern before the first middleware runs.
type measuredInferenceRoutes map[inferenceRoute]struct{}

func (mw inferenceMiddlewares) registerMeasured(group *gin.RouterGroup, method, relativePath string, operation gin.HandlerFunc, beforeMetrics ...gin.HandlerFunc) {
	if mw.measuredRoutes != nil {
		mw.measuredRoutes[inferenceRoute{method: method, path: path.Join(group.BasePath(), relativePath)}] = struct{}{}
	}
	chain := slices.Concat(beforeMetrics, []gin.HandlerFunc{mw.metrics, operation})
	group.Handle(method, relativePath, chain...)
}
