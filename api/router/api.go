package router

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	cache "github.com/chenyahui/gin-cache"
	"github.com/chenyahui/gin-cache/persist"
	"github.com/gin-contrib/pprof"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/handler/callback"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/api/workflow"
	"opencsg.com/csghub-server/builder/analytics"
	"opencsg.com/csghub-server/builder/deploy"
	"opencsg.com/csghub-server/builder/instrumentation"
	bldmq "opencsg.com/csghub-server/builder/mq"
	bldprometheus "opencsg.com/csghub-server/builder/prometheus"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/gitlfs"
	"opencsg.com/csghub-server/common/i18n"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/component"
)

func RunServer(config *config.Config, enableSwagger bool) {
	analyticsPublisher, err := analytics.New(analytics.Config{
		Enabled:      config.PostHog.Enabled,
		ProjectToken: config.PostHog.ProjectToken,
		APIHost:      config.PostHog.APIHost,
		Environment:  config.PostHog.Environment,
	})
	if err != nil {
		slog.Error("PostHog publisher is disabled", slog.Any("error", err))
	}
	analytics.Assign(analyticsPublisher)
	defer func() {
		if err := analyticsPublisher.Close(); err != nil {
			slog.Warn("Failed to flush PostHog events during shutdown", slog.Any("error", err))
		}
		analytics.Assign(nil)
	}()

	deploy.DeployWorkflow = func(buildTask, runTask *database.DeployTask) {
		if err := workflow.StartNewDeployTaskWithCancelOld(buildTask, runTask); err != nil {
			slog.Error("start new deploy task failed", slog.Any("error", err))
		}
	}
	stopOtel, err := instrumentation.SetupOTelSDK(context.Background(), config, instrumentation.Server)
	if err != nil {
		panic(err)
	}
	slog.Info("init gin http router")
	r, err := NewRouter(config, enableSwagger)
	if err != nil {
		panic(err)
	}
	slog.Info("csghub service is running", slog.Any("port", config.APIServer.Port))
	server := httpbase.NewGracefulServer(
		httpbase.GraceServerOpt{
			Port: config.APIServer.Port,
		},
		r,
	)

	i18n.InitLocalizersFromEmbedFile()

	server.Run()
	_ = stopOtel(context.Background())

}

// auditMetricsAuthFailures records rejected metric scrapes at warn level so the
// observation-surface exposure can be alerted on. It runs before the API-key gate.
func auditMetricsAuthFailures() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		ctx.Next()
		if ctx.Writer.Status() == http.StatusUnauthorized {
			slog.WarnContext(ctx.Request.Context(), "metrics request rejected",
				slog.String("path", ctx.Request.URL.Path),
				slog.String("client_ip", ctx.ClientIP()),
			)
		}
	}
}

// registerSensitiveRoutes gates the platform sensitive-check proxy with the
// shared API token. The handlers forward to the moderation service with the
// platform token, so anonymous callers must not reach them.
func registerSensitiveRoutes(apiGroup *gin.RouterGroup, needAPIKey gin.HandlerFunc, sensitive *handler.SensitiveHandler) {
	group := apiGroup.Group("/sensitive", needAPIKey)
	group.POST("/text", sensitive.Text)
	group.POST("/image", sensitive.Image)
}

// registerMetricsRoute owns the production assembly for the Prometheus endpoint:
// rejected scrapes are logged, then the shared platform API token is required.
func registerMetricsRoute(r *gin.Engine, needAPIKey gin.HandlerFunc) {
	r.GET("/metrics", auditMetricsAuthFailures(), needAPIKey, gin.WrapH(promhttp.Handler()))
}

// NewRouter initializes handlers and registers authenticated service routes.
// NewRouter wires API and Git routes, including account checks on independent Git credentials.
func NewRouter(config *config.Config, enableSwagger bool) (*gin.Engine, error) {
	if err := gitlfs.ValidateShellSecret(config); err != nil {
		return nil, err
	}
	// Validate the revocation store before initializing other router dependencies.
	gitJWTAuth, err := middleware.GitJWTAuthenticator(config)
	if err != nil {
		return nil, fmt.Errorf("error creating Git JWT authenticator: %w", err)
	}
	if err := validateAgentIDPConfig(config); err != nil {
		return nil, fmt.Errorf("error initializing agent idp verifier: %w", err)
	}
	revocations := middleware.NewJWTRevocationStore(config)
	authenticator := middleware.NewAuthenticatorWithRevocationStore(config, 0, revocations)
	r := gin.New()
	middleware.SetInfraMiddleware(r, config, instrumentation.Server)
	if err := middleware.InstallActorIdentityBoundary(r, config); err != nil {
		return nil, err
	}
	r.Use(middleware.BuildCORS(config))
	r.Use(middleware.XOpenCSGHeader())
	r.Use(middleware.ModifyAcceptLanguageMiddleware())
	middlewareCollection := middleware.MiddlewareCollection{}
	middlewareCollection.EmailVerification.Redis = revocations.RedisClient()
	middlewareCollection.Auth.NeedAPIKey = middleware.NeedAPIKey(config)
	middlewareCollection.Auth.NeedLogin = middleware.MustLogin()
	middlewareCollection.Auth.PlatformAdmin = middleware.NewPlatformAdmin()
	middlewareCollection.Auth.OptionalPlatformAdmin = middleware.OptionalPlatformAdmin()
	middlewareCollection.Auth.UserMatch = middleware.UserMatch()
	middlewareCollection.Auth.NeedPhoneVerified = middleware.NeedPhoneVerified(config)
	middlewareCollection.Auth.NeedEmailVerified = middleware.NeedEmailVerified(config)
	middlewareCollection.Repo.RepoExists = middleware.RepoExists(config)
	middlewareCollection.License.Check = middleware.CheckLicense(config)
	middlewareCollection.License.StrictCheck = middleware.CheckLicenseStrict(config)

	featureGate, err := middleware.NewFeatureGate(config)
	if err != nil {
		return nil, fmt.Errorf("error creating license feature gate: %w", err)
	}
	middlewareCollection.License.FeatureGate = featureGate

	//add router for golang pprof
	debugGroup := r.Group("/debug", middlewareCollection.Auth.NeedAPIKey)
	pprof.RouteRegister(debugGroup, "pprof")
	//add router for prometheus metrics
	// Metrics expose internal topology and per-route labels, so gate them with
	// the same platform API key as /debug. Prometheus must send that token.
	bldprometheus.InitMetrics()
	registerMetricsRoute(r, middlewareCollection.Auth.NeedAPIKey)

	mqFactory, err := bldmq.GetOrInitMessageQueueFactory(config)
	if err != nil {
		return nil, fmt.Errorf("error creating message queue factory: %w", err)
	}

	activityLogComp, err := component.NewActivityLogComponent(config, mqFactory)
	if err != nil {
		return nil, fmt.Errorf("error creating activity log component: %w", err)
	}

	gitHTTPHandler, err := handler.NewGitHTTPHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating git http handler:%w", err)
	}
	r.POST("/api/v1/complete_multipart", gitHTTPHandler.CompleteMultipartUpload)
	gitHTTP := r.Group("/:repo_type/:namespace/:name")
	gitHTTP.Use(middleware.GitHTTPParamMiddleware())
	gitHTTP.Use(gitJWTAuth)
	gitHTTP.Use(middleware.GetCurrentUserFromHeader())
	gitHTTP.Use(middleware.MirrorTokenAccountCheck())
	gitHTTP.Use(middleware.RestrictMultiSyncGitToRead(config))
	gitHTTP.Use(middleware.ActivityLog(config, activityLogComp))
	{
		gitHTTP.GET("/info/refs", gitHTTPHandler.InfoRefs)
		gitHTTP.POST("/git-upload-pack", middleware.ContentEncoding(), gitHTTPHandler.GitUploadPack)
		gitHTTP.POST("/git-receive-pack", middleware.ContentEncoding(), gitHTTPHandler.GitReceivePack)
		// gitHTTP.GET("/objects/info/alternates", gitHTTPHandler.Serve)
		// gitHTTP.GET("/objects/info/http-alternates", gitHTTPHandler.Serve)
		// gitHTTP.GET("/objects/info/packs", gitHTTPHandler.Serve)
		// gitHTTP.GET("/objects/info/:file", gitHTTPHandler.Serve)
		// gitHTTP.GET("/objects/:head/:hash", gitHTTPHandler.Serve)
		// gitHTTP.GET("/objects/pack/pack-:file", gitHTTPHandler.Serve)
		lfsGroup := gitHTTP.Group("/info/lfs")
		{
			objectsGroup := lfsGroup.Group("/objects")
			{
				objectsGroup.POST("/batch", gitHTTPHandler.LfsBatch)
				objectsGroup.PUT("/:oid/:size", gitHTTPHandler.LfsUpload)
				lfsGroup.GET("/:oid", gitHTTPHandler.LfsDownload)
			}
			lfsGroup.POST("/verify", gitHTTPHandler.LfsVerify)

			locksGroup := lfsGroup.Group("/locks")
			{
				locksGroup.GET("", gitHTTPHandler.ListLocks)
				locksGroup.POST("", gitHTTPHandler.CreateLock)
				locksGroup.POST("/verify", gitHTTPHandler.VerifyLock)
				locksGroup.POST("/:lid/unlock", gitHTTPHandler.UnLock)
			}

		}

	}

	sdkGroup := r.Group("")
	sdkGroup.Use(authenticator(middleware.WithAgentAccessToken))
	// Apply token restrictions after authentication has established the credential type.
	sdkGroup.Use(middleware.RestrictMultiSyncTokenToRead(config))

	if enableSwagger {
		r.GET("/api/v1/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	}

	// User routes
	userHandler, err := handler.NewUserHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating user controller:%w", err)
	}
	orgHandler, err := handler.NewOrganizationHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating organization controller:%w", err)
	}

	repoCommonHandler, err := handler.NewRepoHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating repo common handler: %w", err)
	}
	pullRequestHandler, err := handler.NewPullRequestHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating pull request handler: %w", err)
	}
	modelHandler, err := handler.NewModelHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating model controller:%w", err)
	}
	dsHandler, err := handler.NewDatasetHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating dataset handler:%w", err)
	}

	// Mirror
	mirrorHandler, err := handler.NewMirrorHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating mirror controller:%w", err)
	}

	hfdsHandler, err := handler.NewHFDatasetHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating HF dataset handler: %w", err)
	}
	//create routes for hf
	createMappingRoutes(sdkGroup, "/hf", middlewareCollection, hfdsHandler, repoCommonHandler, modelHandler, userHandler, gitHTTPHandler)
	//create routes for ms
	createMappingRoutes(sdkGroup, "/ms", middlewareCollection, hfdsHandler, repoCommonHandler, modelHandler, userHandler, gitHTTPHandler)
	//create routes for csg
	createMappingRoutes(sdkGroup, "/csg", middlewareCollection, hfdsHandler, repoCommonHandler, modelHandler, userHandler, gitHTTPHandler)

	modelScopeHandler := handler.NewModelScopeHandlerFromHandlers(repoCommonHandler, gitHTTPHandler)
	modelScopeHandler.SetCreateHandlers(modelHandler, dsHandler)
	registerModelScopeRoutes(sdkGroup, modelScopeHandler, middlewareCollection.Auth.NeedPhoneVerified)

	// Retired endpoints must terminate before authentication or repository lookups.
	retired := r.Group("/api/v1")
	registerDeprecatedRoutes(retired)
	registerEditionDeprecatedRoutes(retired)

	r.Use(middleware.LocalizedErrorMiddleware())
	r.Use(middleware.SensitiveFederationProxyNoStoreNoReferrer())
	r.Use(middleware.SensitiveOAuthNoStoreNoReferrer())
	r.Use(authenticator(middleware.WithAgentAccessToken))
	r.Use(middleware.RestrictMultiSyncTokenToRead(config))
	r.Use(middleware.ActivityLog(config, activityLogComp))
	useAdvancedMiddleware(r, config)
	err = createCustomValidator()
	if err != nil {
		return nil, fmt.Errorf("error create validator, error: %w", err)
	}
	apiGroup := r.Group("/api/v1")
	createAdminAccountAdminRoutes(apiGroup, middlewareCollection, handler.NewAdminHandler())
	createMirrorMetricsRoute(apiGroup, middlewareCollection, handler.NewMirrorMetricsHandler(config).Get)

	versionHandler := handler.NewVersionHandler()
	apiGroup.GET("/version", versionHandler.Version)

	// TODO:use middleware to handle common response
	//
	memoryStore := persist.NewMemoryStore(1 * time.Minute)

	// List trending models and datasets routes
	listHandler, err := handler.NewListHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creatring list handler: %v", err)
	}
	createListRoutes(apiGroup, memoryStore, listHandler)

	//evaluation handler
	evaluationHandler, err := handler.NewEvaluationHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creatring evaluation handler: %v", err)
	}

	createEvaluationRoutes(apiGroup, middlewareCollection, evaluationHandler)

	// monitor handler
	monitorHandler, err := handler.NewMonitorHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creatring monitor handler: %v", err)
	}

	// Model routes
	createModelRoutes(config, apiGroup, middlewareCollection, modelHandler, repoCommonHandler, pullRequestHandler, monitorHandler)
	createAdminAssetModelRoutes(apiGroup, middlewareCollection, modelHandler, repoCommonHandler)
	createAdminModelCrossRoutes(apiGroup, middlewareCollection, modelHandler, repoCommonHandler)
	createAdminAssetMirrorRoutes(apiGroup, middlewareCollection, repoCommonHandler)

	// Dataset routes
	createDatasetRoutes(apiGroup, middlewareCollection, dsHandler, repoCommonHandler, pullRequestHandler)
	createAdminAssetDatasetRoutes(apiGroup, middlewareCollection, dsHandler, repoCommonHandler)

	codeHandler, err := handler.NewCodeHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating code handler:%w", err)
	}
	// Code routes
	createCodeRoutes(config, apiGroup, middlewareCollection, codeHandler, repoCommonHandler, pullRequestHandler)
	createAdminAssetCodeRoutes(apiGroup, middlewareCollection, codeHandler, repoCommonHandler)
	createAdminMarketingCodeRoute(apiGroup, middlewareCollection, codeHandler)

	skillHandler, err := handler.NewSkillHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating skill handler:%w", err)
	}
	// Skill routes
	createSkillRoutes(config, apiGroup, middlewareCollection, skillHandler, repoCommonHandler, pullRequestHandler)
	createAdminAssetSkillRoutes(apiGroup, middlewareCollection, skillHandler, repoCommonHandler)

	spaceHandler, err := handler.NewSpaceHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating space handler:%w", err)
	}
	// space routers
	createSpaceRoutes(config, apiGroup, middlewareCollection, spaceHandler, repoCommonHandler, pullRequestHandler, monitorHandler)
	if err := createSecurityScanRoutes(apiGroup, middlewareCollection, config, spaceHandler); err != nil {
		return nil, fmt.Errorf("create security scan routes: %w", err)
	}
	createAdminAssetSpaceRoutes(apiGroup, middlewareCollection, spaceHandler, repoCommonHandler)

	notebookHandler, err := handler.NewNotebookHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating notebook handler:%w", err)
	}
	// notebook routers
	createNotebookRoutes(apiGroup, middlewareCollection, notebookHandler)

	spaceResourceHandler, err := handler.NewSpaceResourceHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating space resource handler:%w", err)
	}

	spaceResource := apiGroup.Group("space_resources")
	{
		spaceResource.GET("", spaceResourceHandler.Index)
		spaceResource.POST("", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminComputeSpec), spaceResourceHandler.Create)
		spaceResource.PUT("/:id", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminComputeSpec), spaceResourceHandler.Update)
		spaceResource.DELETE("/:id", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminComputeSpec), spaceResourceHandler.Delete)
		spaceResource.GET("/hardware_types", spaceResourceHandler.ListHardwareTypes)
		spaceResource.GET("/scenarios", spaceResourceHandler.ListScenarios)
	}
	apiGroup.GET("/admin/space_resources", middlewareCollection.Auth.PlatformAdmin(types.AdminComputeInstance), middlewareCollection.License.FeatureGate(types.FeatureComputeManagement), spaceResourceHandler.ListAll)
	apiGroup.PUT("/admin/scenario_constraints/:id", middlewareCollection.Auth.PlatformAdmin(types.AdminComputeScenario), spaceResourceHandler.UpdateScenarioConstraint)
	createAdminSharedResourceRoutes(apiGroup, middlewareCollection, spaceResourceHandler)

	spaceSdkHandler, err := handler.NewSpaceSdkHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating space sdk handler:%w", err)
	}

	spaceSdk := apiGroup.Group("space_sdks")
	{
		spaceSdk.GET("", spaceSdkHandler.Index)
		spaceSdk.POST("", middlewareCollection.Auth.NeedAPIKey, spaceSdkHandler.Create)
		spaceSdk.PUT("/:id", middlewareCollection.Auth.NeedAPIKey, spaceSdkHandler.Update)
		spaceSdk.DELETE("/:id", middlewareCollection.Auth.NeedAPIKey, spaceSdkHandler.Delete)
	}

	userProxyHandler, err := handler.NewInternalServiceProxyHandler(fmt.Sprintf("%s:%d", config.User.Host, config.User.Port))
	if err != nil {
		return nil, fmt.Errorf("error creating user proxy handler:%w", err)
	}

	verificationEnabled := config.RealNameVerificationEnabled()
	createUserRoutes(apiGroup, middlewareCollection, userProxyHandler, userHandler, verificationEnabled)
	createAdminAccountUserRoutes(apiGroup, middlewareCollection, userProxyHandler, verificationEnabled)
	createAdminCommonUserRoutes(apiGroup, middlewareCollection, userProxyHandler)
	createAdminSharedUserProxyRoutes(apiGroup, middlewareCollection, userProxyHandler)
	registerAgentIDPWellKnownProxyRoutes(r, middlewareCollection, userProxyHandler)
	createAdminUserRiskCheckRoutes(apiGroup, middlewareCollection, userProxyHandler)

	createTokenRoutes(apiGroup, middlewareCollection, userProxyHandler)

	sshKeyHandler, err := handler.NewSSHKeyHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating user controller:%w", err)
	}
	{
		apiGroup.GET("/user/:username/ssh_keys", middlewareCollection.Auth.UserMatch, sshKeyHandler.Index)
		apiGroup.POST("/user/:username/ssh_keys", middlewareCollection.Auth.UserMatch, sshKeyHandler.Create)
		apiGroup.DELETE("/user/:username/ssh_key/:name", middlewareCollection.Auth.UserMatch, sshKeyHandler.Delete)
	}

	// Organization routes
	createOrgRoutes(apiGroup, middlewareCollection, userProxyHandler, orgHandler, config)
	if err := addOrgRoutes(apiGroup, middlewareCollection, config); err != nil {
		return nil, fmt.Errorf("error creating organization unit routes:%w", err)
	}
	if err := addInstanceShareRoutes(apiGroup, middlewareCollection, config); err != nil {
		return nil, fmt.Errorf("error creating instance share routes:%w", err)
	}

	// Tag
	tagCtrl, err := handler.NewTagHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating tag controller:%w", err)
	}
	createTagsRoutes(apiGroup, middlewareCollection, tagCtrl)
	createAdminCommonTagRoute(apiGroup, middlewareCollection, tagCtrl.AllTags)
	createAdminAssetTagReadRoutes(apiGroup, middlewareCollection, tagCtrl)
	createAdminAccountOrganizationRoutes(apiGroup, middlewareCollection, userProxyHandler, tagCtrl)

	// Administrator session refresh retains independent authorization in the user service.
	createAdminCommonJWTRoutes(apiGroup, middlewareCollection, userProxyHandler)
	// JWT token
	apiGroup.POST("/jwt/token", middleware.NoStoreNoReferrer(), middlewareCollection.Auth.NeedAPIKey, userProxyHandler.Proxy)
	apiGroup.GET("/jwt/:token", middlewareCollection.Auth.NeedAPIKey, userProxyHandler.ProxyToApi("/api/v1/jwt/%s", "token"))
	apiGroup.GET("/users/stream-export", middlewareCollection.Auth.PlatformAdmin(types.AdminAccountUser), userProxyHandler.Proxy)

	// callback
	callbackCtrl, err := callback.NewGitCallbackHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating callback controller:%w", err)
	}
	apiGroup.POST("/callback/git", callbackCtrl.Handle)
	apiGroup.GET("/signin/casdoor", userProxyHandler.Proxy)
	apiGroup.GET("/callback/casdoor", userProxyHandler.Proxy)
	apiGroup.GET("/signin/portico", userProxyHandler.Proxy)
	apiGroup.GET("/callback/portico", userProxyHandler.Proxy)
	// OAuth 2.1 external endpoints proxied to user service (internal endpoints are never proxied).
	r.GET("/.well-known/oauth-authorization-server", middleware.NoStoreNoReferrer(), userProxyHandler.Proxy)
	oauthProxyGroup := apiGroup.Group("/oauth", middleware.NoStoreNoReferrer())
	oauthProxyGroup.GET("/metadata", userProxyHandler.Proxy)
	oauthProxyGroup.GET("/authorize", userProxyHandler.Proxy)
	oauthProxyGroup.GET("/authorize/context", middlewareCollection.Auth.NeedLogin, userProxyHandler.Proxy)
	oauthProxyGroup.POST("/authorize/decision", middlewareCollection.Auth.NeedLogin, userProxyHandler.Proxy)
	oauthProxyGroup.POST("/token", userProxyHandler.Proxy)
	oauthProxyGroup.POST("/revoke", userProxyHandler.Proxy)
	adminOAuthProxyGroup := apiGroup.Group("/admin/oauth", middleware.NoStoreNoReferrer(), middlewareCollection.Auth.PlatformAdmin(types.AdminPermissionAll))
	adminOAuthProxyGroup.GET("/clients", userProxyHandler.Proxy)
	adminOAuthProxyGroup.POST("/clients", userProxyHandler.Proxy)
	adminOAuthProxyGroup.PUT("/clients/:client_id", userProxyHandler.Proxy)
	adminOAuthProxyGroup.POST("/clients/:client_id/rotate_secret", userProxyHandler.Proxy)
	// Sensitive check
	sensitiveCtrl, err := handler.NewSensitiveHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating sensitive handler:%w", err)
	}
	registerSensitiveRoutes(apiGroup, middlewareCollection.Auth.NeedAPIKey, sensitiveCtrl)

	// MirrorSource
	msHandler, err := handler.NewMirrorSourceHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating mirror source controller:%w", err)
	}

	apiGroup.GET("/mirrors", middlewareCollection.Auth.PlatformAdmin(types.AdminAssetMirror), middlewareCollection.License.FeatureGate(types.FeatureAssetMirror), mirrorHandler.Index)

	lfsSyncProxyHandler, err := handler.NewInternalServiceProxyHandler(fmt.Sprintf("%s:%d", config.LfsSync.Host, config.LfsSync.Port))
	if err != nil {
		return nil, fmt.Errorf("error creating multi sync proxy handler:%w", err)
	}
	createLfsSyncRoutes(apiGroup, middlewareCollection, lfsSyncProxyHandler)
	createAdminAssetSyncRoutes(apiGroup, middlewareCollection, repoCommonHandler.SyncMirror, lfsSyncProxyHandler.ProxyToApi("/api/v1/admin/asset/sync/lfs_sync/cancel"))

	mirror := apiGroup.Group("/mirror")
	mirror.Use(middlewareCollection.Auth.PlatformAdmin(types.AdminAssetMirror), middlewareCollection.License.FeatureGate(types.FeatureAssetMirror))
	{
		mirror.GET("/sources", msHandler.Index)
		mirror.POST("/sources", msHandler.Create)
		mirror.PUT("/sources/:id", msHandler.Update)
		mirror.DELETE("/sources/:id", msHandler.Delete)
		mirror.GET("/sources/:id", msHandler.Get)
		mirror.POST("/repo", mirrorHandler.CreateMirrorRepo)
		mirror.GET("/statistics", mirrorHandler.Statistics)
		addBatchMirrorRoutes(mirror, mirrorHandler)
		mirror.GET("/tasks", lfsSyncProxyHandler.ProxyToApi("/api/v1/mirror/tasks"))
		mirror.DELETE("/:id", mirrorHandler.Delete)
	}

	collectionHandler, err := handler.NewCollectionHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating collection handler:%w", err)
	}
	collections := apiGroup.Group("/collections")
	{
		// list all collection
		collections.GET("", collectionHandler.Index)
		collections.POST("", middlewareCollection.Auth.NeedPhoneVerified, collectionHandler.Create)
		collections.GET("/:id", collectionHandler.GetCollection)
		collections.PUT("/:id", middlewareCollection.Auth.NeedLogin, collectionHandler.UpdateCollection)
		collections.DELETE("/:id", middlewareCollection.Auth.NeedLogin, collectionHandler.DeleteCollection)
		collections.POST("/:id/repos", middlewareCollection.Auth.NeedPhoneVerified, collectionHandler.AddRepoToCollection)
		collections.DELETE("/:id/repos", middlewareCollection.Auth.NeedLogin, collectionHandler.RemoveRepoFromCollection)
		collections.PUT("/:id/repos/:repo_id", middlewareCollection.Auth.NeedLogin, collectionHandler.UpdateCollectionRepo)
	}

	err = createClusterRoutes(apiGroup, middlewareCollection, config)
	if err != nil {
		return nil, fmt.Errorf("error creating cluster routes:%w", err)
	}

	eventHandler, err := handler.NewEventHandler()
	if err != nil {
		return nil, fmt.Errorf("error creating event handler:%w", err)
	}
	event := apiGroup.Group("/events")
	event.POST("", middlewareCollection.Auth.NeedLogin, eventHandler.Create)

	createAdminAssetChangePathRoutes(apiGroup, middlewareCollection, repoCommonHandler)

	// Admin user get repo path list
	apiGroup.GET("/admin/repos", middlewareCollection.Auth.PlatformAdmin(types.AdminAssetMirror), middlewareCollection.License.FeatureGate(types.FeatureAssetMirror), repoCommonHandler.GetRepos)

	// Batch get repository extra information for multiple repositories
	apiGroup.POST("/repos/extra", repoCommonHandler.BatchGetRepoExtra)

	// routes for broadcast
	broadcastHandler, err := handler.NewBroadcastHandler()
	if err != nil {
		return nil, fmt.Errorf("error creating broadcast handler:%w", err)
	}
	broadcast := apiGroup.Group("/broadcasts")

	broadcast.GET("/active", broadcastHandler.Active)
	createAdminBroadcastRoutes(apiGroup, middlewareCollection, broadcastHandler)
	createAdminCommonReadRoutes(apiGroup, middlewareCollection, broadcastHandler, versionHandler)
	broadcast.GET("/:id", broadcastHandler.Show)
	// end routes for broadcast

	runtimeArchHandler, err := handler.NewRuntimeArchitectureHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating runtime framework architecture handler:%w", err)
	}

	createRuntimeFrameworkRoutes(apiGroup, middlewareCollection, modelHandler, runtimeArchHandler, repoCommonHandler)
	createAdminRuntimeFrameworkRoute(apiGroup, middlewareCollection, modelHandler)

	syncHandler, err := handler.NewSyncHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating sync handler:%w", err)
	}
	syncClientSettingHandler, err := handler.NewSyncClientSettingHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating sync client setting handler:%w", err)
	}
	syncGroup := apiGroup.Group("sync")
	{
		syncGroup.GET("/version/latest", middlewareCollection.Auth.NeedLogin, syncHandler.Latest)
		// syncGroup.GET("/version/oldest", syncHandler.Oldest)
	}
	createAdminAssetSyncExclusiveRoutes(apiGroup, middlewareCollection, syncClientSettingHandler, mirrorHandler)

	meteringHandler, err := handler.NewAccountingHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating accounting handler setting handler:%w", err)
	}

	createMeteringRoutes(apiGroup, middlewareCollection, meteringHandler)
	createAdminSystemConfigSelectorRoutes(apiGroup, middlewareCollection, modelHandler, tagCtrl, meteringHandler)
	createAdminCommercialAPISelectorRoutes(apiGroup, middlewareCollection, modelHandler, tagCtrl, meteringHandler)

	recomHandler, err := handler.NewRecomHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating recomHandler,%w", err)
	}
	createAdminAssetRecommendationRoutes(apiGroup, middlewareCollection, recomHandler.SetOpWeight)

	// telemetry
	telemetryHandler, err := handler.NewTelemetryHandler()
	if err != nil {
		return nil, fmt.Errorf("error creating telemetry handler:%w", err)
	}
	teleGroup := apiGroup.Group("/telemetry")
	teleGroup.POST("/usage", telemetryHandler.Usage)

	// internal API for gitaly to check request permissions
	internalHandler, err := handler.NewInternalHandler(config, revocations.RedisClient())
	if err != nil {
		return nil, fmt.Errorf("error creating internalHandler,%w", err)
	}
	registerInternalRoutes(r, apiGroup, config, internalHandler)

	discussionHandler, err := handler.NewDiscussionHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating discussion handler:%w", err)
	}
	createDiscussionRoutes(apiGroup, middlewareCollection, discussionHandler)

	// prompt
	promptHandler, err := handler.NewPromptHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating prompt handler,%w", err)
	}
	createPromptRoutes(apiGroup, middlewareCollection, promptHandler, repoCommonHandler, pullRequestHandler)

	// memory service
	memoryComp, err := component.NewMemoryComponent(config)
	if err != nil {
		return nil, fmt.Errorf("error creating memory component,%w", err)
	}
	memoryHandler := handler.NewMemoryHandler(memoryComp)
	createMemoryRoutes(apiGroup, middlewareCollection, memoryHandler)

	// platform dataflow
	platformDFHandler, err := handler.NewPlatformDataflowHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating platform dataflow handler:%w", err)
	}
	createPlatformDataflowRoutes(apiGroup, platformDFHandler)

	// ClawHub Registry
	err = createClawHubRoutes(r, apiGroup, config)
	if err != nil {
		return nil, fmt.Errorf("error creating clawhub routes:%w", err)
	}

	err = createAdvancedRoutes(apiGroup, middlewareCollection, config, mqFactory)
	if err != nil {
		return nil, fmt.Errorf("error creating advance routes:%w", err)
	}

	if err := createSubstrateActorRoutes(apiGroup, middlewareCollection, config); err != nil {
		return nil, fmt.Errorf("error creating substrate actor routes:%w", err)
	}

	// Activity collection continues independently of the retired listing endpoint.
	if err := activityLogComp.StartConsuming(); err != nil {
		return nil, fmt.Errorf("error starting activity log consumer: %w", err)
	}

	err = createXnetRoutes(r, middlewareCollection, config)
	if err != nil {
		return nil, fmt.Errorf("error creating xnet routes:%w", err)
	}

	err = createCSGRelayRoutes(apiGroup, middlewareCollection, config)
	if err != nil {
		return nil, fmt.Errorf("error creating csgrelay routes:%w", err)
	}

	// Dataset viewer proxy
	dataViewerAddr := fmt.Sprintf("%s:%d", config.DataViewer.Host, config.DataViewer.Port)
	dsViewerHandler, err := handler.NewInternalServiceProxyHandler(dataViewerAddr)
	if err != nil {
		return nil, fmt.Errorf("error creating dataset viewer proxy:%w", err)
	}

	createDataViewerRoutes(apiGroup, middlewareCollection, dsViewerHandler)

	// space template
	templateHandler, err := handler.NewSpaceTemplateHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating space template proxy:%w", err)
	}
	apiGroup.GET("/space_templates/:type", templateHandler.List)

	// mcp server
	mcpHandler, err := handler.NewMCPServerHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating mcp server handler: %w", err)
	}
	CreateMCPServerRoutes(apiGroup, middlewareCollection, mcpHandler, repoCommonHandler, pullRequestHandler)
	createAdminAssetMCPRoutes(apiGroup, middlewareCollection, mcpHandler, repoCommonHandler)
	createAdminMCPToolsRoute(apiGroup, middlewareCollection, mcpHandler)

	if err := createNotificationRoutes(config, apiGroup, middlewareCollection); err != nil {
		return nil, fmt.Errorf("error creating notifier routes: %w", err)
	}

	err = createWebHookRoutes(apiGroup, middlewareCollection, config, mqFactory)
	if err != nil {
		return nil, fmt.Errorf("error creating webhook routes: %w", err)
	}

	finetuneJobHandler, err := handler.NewFinetuneHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating finetune job handler: %w", err)
	}
	createFinetuneRoutes(apiGroup, middlewareCollection, finetuneJobHandler)

	err = createForwardRoutes(apiGroup, middlewareCollection, config)
	if err != nil {
		return nil, fmt.Errorf("error creating forward routes:%w", err)
	}

	return r, nil
}

// registerDeprecatedRoutes keeps retired URLs observable without invoking business handlers.
func registerDeprecatedRoutes(api *gin.RouterGroup) {
	deprecated := middleware.DeprecatedRoute
	api.POST("/admin/:repo_type/:namespace/:name/change_path", deprecated)
	api.GET("/admin/activity_logs", deprecated)

	models := api.Group("/models/:namespace/:name")
	models.PUT("/relations", deprecated)
	models.DELETE("/relations/dataset", deprecated)
	serverless := models.Group("/serverless/:id")
	serverless.GET("/status", deprecated)
	serverless.GET("/logs", deprecated)
	serverless.GET("/versions/:commit_id", deprecated)

	prompts := api.Group("/prompts/:namespace/:name")
	prompts.POST("/relations/model", deprecated)
	prompts.DELETE("/relations/model", deprecated)
	prompts.POST("/update_downloads", deprecated)
	for _, resource := range []string{"models", "datasets", "codes", "spaces", "mcps", "skills"} {
		repo := api.Group("/" + resource + "/:namespace/:name")
		repo.POST("/update_downloads", deprecated)
		repo.PUT("/incr_downloads", deprecated)
	}

	api.GET("/inference_arch", deprecated)
	api.PUT("/inference_arch", deprecated)
	frameworks := api.Group("/runtime_framework")
	frameworks.PUT("/:id/models", deprecated)
	frameworks.DELETE("/:id/models", deprecated)
	frameworks.GET("/:id/architecture", deprecated)
	frameworks.PUT("/:id/architecture", deprecated)
	frameworks.DELETE("/:id/architecture", deprecated)
	frameworks.POST("/scan", deprecated)

	templates := api.Group("/space_templates")
	templates.GET("", deprecated)
	templates.POST("", deprecated)
	templates.PUT("/:id", deprecated)
	templates.DELETE("/:id", deprecated)

	api.GET("/cluster/usage", deprecated)
	api.GET("/cluster/deploys", deprecated)
	api.GET("/cluster/deploys_report", deprecated)
	api.POST("/lfs_sync/stop_worker_by_id", deprecated)
}

func createEvaluationRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, evaluationHandler *handler.EvaluationHandler) {
	// Models routes
	evaluationsGroup := apiGroup.Group("/evaluations")
	evaluationsGroup.Use(middlewareCollection.Auth.NeedLogin)
	{
		evaluationsGroup.POST("", evaluationHandler.RunEvaluation)
		evaluationsGroup.DELETE("/:id", evaluationHandler.DeleteEvaluation)
		evaluationsGroup.GET("/task/:task_id", evaluationHandler.GetEvaluationByTaskID)
		evaluationsGroup.GET("/:id", evaluationHandler.GetEvaluation)
		evaluationsGroup.GET("/:id/logs", evaluationHandler.GetLogs)
	}
}

func createFinetuneRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, finetuneJobHandler *handler.FinetuneHandler) {
	apiGroup.POST("/finetuneV2", middlewareCollection.Auth.NeedLogin, finetuneJobHandler.RunFinetuneJobV2)
	ftGroup := apiGroup.Group("/finetunes")
	ftGroup.Use(middlewareCollection.Auth.NeedLogin)
	{
		ftGroup.POST("", finetuneJobHandler.RunFinetuneJob)
		ftGroup.GET("/:id", finetuneJobHandler.GetFinetuneJob)
		ftGroup.DELETE("/:id", finetuneJobHandler.DeleteFinetuneJob)
		ftGroup.GET("/:id/logs", finetuneJobHandler.GetLogs)
	}
}

// createModelRoutes registers business routes with separate permissions for administrator operations.
func createModelRoutes(config *config.Config,
	apiGroup *gin.RouterGroup,
	middlewareCollection middleware.MiddlewareCollection,
	modelHandler *handler.ModelHandler,
	repoCommonHandler *handler.RepoHandler,
	pullRequestHandler *handler.PullRequestHandler,
	monitorHandler *handler.MonitorHandler) {
	// gin cache
	memoryStore := persist.NewMemoryStore(2 * time.Minute)
	// Models routes
	modelsGroup := apiGroup.Group("/models")
	modelsGroup.Use(middleware.RepoType(types.ModelRepo), middlewareCollection.Repo.RepoExists)
	{
		// The local-model-filter endpoint is PG-only and can be switched off; both
		// cases return 404 so clients fall back to their legacy scan.
		if config.Model.LocalModelFilterAPIEnabled && config.Database.Driver == "pg" {
			modelsGroup.POST("/local_filter", modelHandler.ListLocalModelFilter)
		}
		modelsGroup.POST("", middlewareCollection.Auth.NeedPhoneVerified, modelHandler.Create)
		modelsGroup.GET("", cache.Cache(memoryStore, time.Minute, middleware.CacheStrategyTrendingRepos()), modelHandler.Index)
		// V2 API for faster model list loading
		modelsGroup.GET("/v2", modelHandler.IndexV2)
		modelsGroup.PUT("/:namespace/:name", middlewareCollection.Auth.NeedLogin, modelHandler.Update)
		modelsGroup.DELETE("/:namespace/:name", middlewareCollection.Auth.NeedLogin, modelHandler.Delete)
		modelsGroup.GET("/:namespace/:name", cache.Cache(memoryStore, time.Minute*2, middleware.CacheRepoInfo()), modelHandler.Show)
		modelsGroup.GET("/:namespace/:name/relations", modelHandler.Relations)
		modelsGroup.POST("/:namespace/:name/relations/dataset", middlewareCollection.Auth.NeedPhoneVerified, modelHandler.AddDatasetRelation)
		modelsGroup.GET("/:namespace/:name/quantizations", modelHandler.ListQuantizations)
	}

	// Models repo operation routes
	{
		modelsGroup.GET("/:namespace/:name/branches", repoCommonHandler.Branches)
		registerProtectedBranchRoutes(modelsGroup, middlewareCollection, repoCommonHandler)
		registerPullRequestRoutes(modelsGroup, middlewareCollection, pullRequestHandler)
		modelsGroup.GET("/:namespace/:name/tags", repoCommonHandler.Tags)
		modelsGroup.POST("/:namespace/:name/transfer", middlewareCollection.Auth.NeedLogin, repoCommonHandler.TransferOwnership)
		modelsGroup.POST("/:namespace/:name/preupload/:revision", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.Preupload)
		// update tags of a certain category
		modelsGroup.GET("/:namespace/:name/all_files", cache.Cache(memoryStore, time.Minute*2, middleware.CacheRepoInfo()), repoCommonHandler.AllFiles)
		modelsGroup.POST("/:namespace/:name/tags/:category", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.UpdateTags)
		modelsGroup.GET("/:namespace/:name/last_commit", repoCommonHandler.LastCommit)
		modelsGroup.GET("/:namespace/:name/commit/:commit_id", repoCommonHandler.CommitWithDiff)
		modelsGroup.POST("/:namespace/:name/commit/:revision", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.CommitFiles)
		registerCommitSessionRoutes(modelsGroup, middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler)
		modelsGroup.GET("/:namespace/:name/diff", repoCommonHandler.DiffBetweenTwoCommits)
		modelsGroup.GET("/:namespace/:name/remote_diff", repoCommonHandler.RemoteDiff)
		modelsGroup.GET("/:namespace/:name/tree", repoCommonHandler.Tree)
		modelsGroup.GET("/:namespace/:name/refs/:ref/tree/*path", repoCommonHandler.TreeV2)
		modelsGroup.GET("/:namespace/:name/refs/:ref/remote_tree/*path", repoCommonHandler.RemoteTree)
		modelsGroup.GET("/:namespace/:name/refs/:ref/logs_tree/*path", repoCommonHandler.LogsTree)
		modelsGroup.GET("/:namespace/:name/commits", repoCommonHandler.Commits)
		modelsGroup.GET("/:namespace/:name/raw/*file_path", cache.Cache(memoryStore, time.Minute*2, middleware.CacheRepoInfo()), repoCommonHandler.FileRaw)
		modelsGroup.GET("/:namespace/:name/blob/*file_path", repoCommonHandler.FileInfo)
		// The DownloadFile method differs from the SDKDownload interface in a few ways

		// 1.When passing the file_path parameter to the SDKDownload method,
		// it only needs to pass the path of the file itself,
		// whether it is an lfs file or a non-lfs file.
		// The DownloadFile has a different file_path format for lfs files and non-lfs files,
		// and an lfs parameter needs to be added.
		// 2. DownloadFile returns an object store url for lfs files, while SDKDownload redirects directly.
		modelsGroup.GET("/:namespace/:name/download/*file_path", repoCommonHandler.DownloadFile)
		modelsGroup.GET("/:namespace/:name/resolve/*file_path", repoCommonHandler.ResolveDownload)
		modelsGroup.POST("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.CreateFile)
		modelsGroup.PUT("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateFile)
		modelsGroup.DELETE("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeleteFile)
		modelsGroup.POST("/:namespace/:name/upload_file", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.UploadFile)
		modelsGroup.POST("/:namespace/:name/upload_file/new_branch", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.UploadFilesOnNewBranch)
		modelsGroup.POST("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.CreateMirror)
		modelsGroup.GET("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.GetMirror)
		modelsGroup.PUT("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateMirror)
		modelsGroup.DELETE("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeleteMirror)
		modelsGroup.POST("/:namespace/:name/mirror/sync", middlewareCollection.Auth.NeedLogin, repoCommonHandler.SyncMirror)
		// Get repo size by branch
		modelsGroup.GET("/:namespace/:name/size/:branch", repoCommonHandler.GetRepoSizeByBranch)
		// runtime framework
		modelsGroup.GET("/:namespace/:name/runtime_framework", repoCommonHandler.RuntimeFrameworkList)
		modelsGroup.GET("/:namespace/:name/runtime_framework_v2", repoCommonHandler.RuntimeFrameworkListV2)
		// runtime framework for both finetune and inference
		modelsGroup.GET("/runtime_framework", middlewareCollection.Auth.NeedLogin, repoCommonHandler.RuntimeFrameworkListWithType)
	}

	modelsDeployGroup := modelsGroup.Group("")
	modelsDeployGroup.Use(middlewareCollection.Auth.NeedLogin)
	{
		// list model inference
		modelsDeployGroup.GET("/:namespace/:name/run", repoCommonHandler.DeployList)
		// deploy model as inference
		modelsDeployGroup.POST("/:namespace/:name/run", modelHandler.DeployDedicated)
		// delete a deployed inference
		modelsDeployGroup.DELETE("/:namespace/:name/run/:id", modelHandler.DeployDelete)
		modelsDeployGroup.GET("/:namespace/:name/run/:id", middlewareCollection.Auth.OptionalPlatformAdmin(types.AdminAPIGatewayPublicInference), repoCommonHandler.DeployDetail)
		modelsDeployGroup.GET("/:namespace/:name/run/:id/status", middlewareCollection.Auth.OptionalPlatformAdmin(types.AdminAPIGatewayPublicInference), repoCommonHandler.DeployStatus)
		modelsDeployGroup.GET("/:namespace/:name/run/:id/logs", middlewareCollection.Auth.OptionalPlatformAdmin(types.AdminAPIGatewayPublicInference), repoCommonHandler.DeployInstanceLogs)
		modelsDeployGroup.PUT("/:namespace/:name/run/:id", repoCommonHandler.DeployUpdate)
		modelsDeployGroup.PUT("/:namespace/:name/run/:id/stop", modelHandler.DeployStop)
		modelsDeployGroup.PUT("/:namespace/:name/run/:id/start", modelHandler.DeployStart)
		modelsDeployGroup.PUT("/:namespace/:name/run/:id/wakeup", modelHandler.DeployWakeup)
		modelsDeployGroup.PUT("/:namespace/:name/run/versions/:id/traffic", modelHandler.UpdateInferenceTraffic)
		modelsDeployGroup.GET("/:namespace/:name/run/versions/:id", modelHandler.ListInferenceVersions)
		modelsDeployGroup.POST("/:namespace/:name/run/versions/:id", modelHandler.CreateInferenceVersion)
		modelsDeployGroup.DELETE("/:namespace/:name/run/versions/:id/:commit_id", modelHandler.DeleteInferenceVersion)

		// deploy model as finetune instance
		modelsDeployGroup.POST("/:namespace/:name/finetune", modelHandler.FinetuneCreate)
		// update finetune instance (resource_id and cluster_id)
		modelsDeployGroup.PUT("/:namespace/:name/finetune/:id", modelHandler.FinetuneUpdate)
		// stop a finetune instance
		modelsDeployGroup.PUT("/:namespace/:name/finetune/:id/stop", modelHandler.FinetuneStop)
		// start a finetune instance
		modelsDeployGroup.PUT("/:namespace/:name/finetune/:id/start", modelHandler.FinetuneStart)
		// delete a finetune instance
		modelsDeployGroup.DELETE("/:namespace/:name/finetune/:id", modelHandler.FinetuneDelete)
		// get finetune instance logs
		modelsDeployGroup.GET("/:namespace/:name/finetune/:id/logs", repoCommonHandler.FinetuneInstanceLogs)
	}

	modelsMonitorGroup := modelsGroup.Group("")
	modelsMonitorGroup.Use(middlewareCollection.Auth.NeedLogin)
	{
		// inference monitor
		modelsMonitorGroup.GET("/:namespace/:name/run/:id/cpu/:instance/usage", monitorHandler.CPUUsage)
		modelsMonitorGroup.GET("/:namespace/:name/run/:id/memory/:instance/usage", monitorHandler.MemoryUsage)
		modelsMonitorGroup.GET("/:namespace/:name/run/:id/request/:instance/count", monitorHandler.RequestCount)
		modelsMonitorGroup.GET("/:namespace/:name/run/:id/request/:instance/latency", monitorHandler.RequestLatency)

		// finetune monitor
		modelsMonitorGroup.GET("/:namespace/:name/finetune/:id/cpu/:instance/usage", monitorHandler.CPUUsage)
		modelsMonitorGroup.GET("/:namespace/:name/finetune/:id/memory/:instance/usage", monitorHandler.MemoryUsage)
		modelsMonitorGroup.GET("/:namespace/:name/finetune/:id/request/:instance/count", monitorHandler.RequestCount)
		modelsMonitorGroup.GET("/:namespace/:name/finetune/:id/request/:instance/latency", monitorHandler.RequestLatency)

		// evaluation monitor
		modelsMonitorGroup.GET("/evaluations/:id/cpu/:instance/usage", monitorHandler.CPUUsageEvaluation)
		modelsMonitorGroup.GET("/evaluations/:id/memory/:instance/usage", monitorHandler.MemoryUsageEvaluation)
	}

	modelsServerlessGroup := modelsGroup.Group("")
	{
		// deploy model as serverless
		modelsServerlessGroup.GET("/:namespace/:name/serverless", modelHandler.GetDeployServerless)
		modelsServerlessGroup.POST("/:namespace/:name/serverless", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminAPIGatewayPublicInference), modelHandler.DeployServerless)
		modelsServerlessGroup.DELETE("/:namespace/:name/serverless", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminAPIGatewayPublicInference), modelHandler.RemoveServerless)
		modelsServerlessGroup.PUT("/:namespace/:name/serverless/:id/start", middlewareCollection.Auth.PlatformAdmin(types.AdminAPIGatewayPublicInference), modelHandler.ServerlessStart)
		modelsServerlessGroup.PUT("/:namespace/:name/serverless/:id/stop", middlewareCollection.Auth.PlatformAdmin(types.AdminAPIGatewayPublicInference), modelHandler.ServerlessStop)
		modelsServerlessGroup.GET("/:namespace/:name/serverless/:id", middlewareCollection.Auth.PlatformAdmin(types.AdminAPIGatewayPublicInference), repoCommonHandler.ServerlessDetail)
		modelsServerlessGroup.GET("/:namespace/:name/serverless/:id/logs/last", middlewareCollection.Auth.PlatformAdmin(types.AdminAPIGatewayPublicInference), repoCommonHandler.ServerlessLastLogs)
		modelsServerlessGroup.PUT("/:namespace/:name/serverless/:id", middlewareCollection.Auth.PlatformAdmin(types.AdminAPIGatewayPublicInference), repoCommonHandler.ServerlessUpdate)
		registerServerlessBenchmarkRoutes(modelsServerlessGroup, middlewareCollection, repoCommonHandler)

	}
	{
		// serverless monitor
		modelsMonitorGroup.GET("/:namespace/:name/serverless/:id/cpu/:instance/usage", monitorHandler.CPUUsage)
		modelsMonitorGroup.GET("/:namespace/:name/serverless/:id/memory/:instance/usage", monitorHandler.MemoryUsage)
		modelsMonitorGroup.GET("/:namespace/:name/serverless/:id/request/:instance/count", monitorHandler.RequestCount)
		modelsMonitorGroup.GET("/:namespace/:name/serverless/:id/request/:instance/latency", monitorHandler.RequestLatency)
	}

	// Engine args optimization
	apiGroup.POST("/models/:namespace/:name/engine_args/optimize",
		middlewareCollection.Auth.NeedLogin, modelHandler.OptimizeEngineArgs)
}

// createDatasetRoutes registers business routes with separate permissions for administrator operations.
func createDatasetRoutes(
	apiGroup *gin.RouterGroup,
	middlewareCollection middleware.MiddlewareCollection,
	dsHandler *handler.DatasetHandler,
	repoCommonHandler *handler.RepoHandler,
	pullRequestHandler *handler.PullRequestHandler,
) {
	// gin cache
	memoryStore := persist.NewMemoryStore(2 * time.Minute)
	datasetsGroup := apiGroup.Group("/datasets")
	// allow access without login
	datasetsGroup.GET("", dsHandler.Index)
	// must login
	datasetsGroup.Use(middleware.RepoType(types.DatasetRepo), middlewareCollection.Repo.RepoExists)
	{
		datasetsGroup.POST("", middlewareCollection.Auth.NeedPhoneVerified, dsHandler.Create)
		datasetsGroup.PUT("/:namespace/:name", middleware.MustLogin(), dsHandler.Update)
		datasetsGroup.DELETE("/:namespace/:name", middleware.MustLogin(), dsHandler.Delete)
		datasetsGroup.GET("/:namespace/:name", cache.Cache(memoryStore, time.Minute*2, middleware.CacheRepoInfo()), dsHandler.Show)
		datasetsGroup.GET("/:namespace/:name/relations", middleware.MustLogin(), dsHandler.Relations)

		datasetsGroup.GET("/:namespace/:name/branches", middleware.MustLogin(), repoCommonHandler.Branches)
		registerProtectedBranchRoutes(datasetsGroup, middlewareCollection, repoCommonHandler)
		registerPullRequestRoutes(datasetsGroup, middlewareCollection, pullRequestHandler)
		datasetsGroup.GET("/:namespace/:name/tags", middleware.MustLogin(), repoCommonHandler.Tags)
		datasetsGroup.POST("/:namespace/:name/transfer", middleware.MustLogin(), repoCommonHandler.TransferOwnership)
		datasetsGroup.POST("/:namespace/:name/preupload/:revision", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.Preupload)
		// update tags of a certain category
		datasetsGroup.GET("/:namespace/:name/all_files", middleware.MustLogin(), cache.Cache(memoryStore, time.Minute*2, middleware.CacheRepoInfo()), repoCommonHandler.AllFiles)
		datasetsGroup.POST("/:namespace/:name/tags/:category", middleware.MustLogin(), repoCommonHandler.UpdateTags)
		datasetsGroup.GET("/:namespace/:name/last_commit", repoCommonHandler.LastCommit)
		datasetsGroup.GET("/:namespace/:name/commit/:commit_id", middleware.MustLogin(), repoCommonHandler.CommitWithDiff)
		datasetsGroup.POST("/:namespace/:name/commit/:revision", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.CommitFiles)
		registerCommitSessionRoutes(datasetsGroup, middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler)
		datasetsGroup.GET("/:namespace/:name/diff", middleware.MustLogin(), repoCommonHandler.DiffBetweenTwoCommits)
		datasetsGroup.GET("/:namespace/:name/remote_diff", middleware.MustLogin(), repoCommonHandler.RemoteDiff)
		datasetsGroup.GET("/:namespace/:name/tree", middleware.MustLogin(), repoCommonHandler.Tree)
		datasetsGroup.GET("/:namespace/:name/refs/:ref/tree/*path", middleware.MustLogin(), repoCommonHandler.TreeV2)
		datasetsGroup.GET("/:namespace/:name/refs/:ref/remote_tree/*path", middleware.MustLogin(), repoCommonHandler.RemoteTree)
		datasetsGroup.GET("/:namespace/:name/refs/:ref/logs_tree/*path", middleware.MustLogin(), repoCommonHandler.LogsTree)
		datasetsGroup.GET("/:namespace/:name/commits", middleware.MustLogin(), repoCommonHandler.Commits)
		datasetsGroup.POST("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.CreateFile)
		datasetsGroup.GET("/:namespace/:name/raw/*file_path", middleware.MustLogin(), cache.Cache(memoryStore, time.Minute*2, middleware.CacheRepoInfo()), repoCommonHandler.FileRaw)
		datasetsGroup.GET("/:namespace/:name/blob/*file_path", repoCommonHandler.FileInfo)
		datasetsGroup.GET("/:namespace/:name/simready_assets", repoCommonHandler.SimReadyAssets)
		datasetsGroup.GET("/:namespace/:name/download/*file_path", middleware.MustLogin(), repoCommonHandler.DownloadFile)
		datasetsGroup.GET("/:namespace/:name/resolve/*file_path", middleware.MustLogin(), repoCommonHandler.ResolveDownload)
		datasetsGroup.PUT("/:namespace/:name/raw/*file_path", middleware.MustLogin(), repoCommonHandler.UpdateFile)
		datasetsGroup.DELETE("/:namespace/:name/raw/*file_path", middleware.MustLogin(), repoCommonHandler.DeleteFile)
		datasetsGroup.POST("/:namespace/:name/upload_file", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.UploadFile)
		datasetsGroup.POST("/:namespace/:name/upload_file/new_branch", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.UploadFilesOnNewBranch)
		datasetsGroup.POST("/:namespace/:name/mirror", middleware.MustLogin(), repoCommonHandler.CreateMirror)
		datasetsGroup.GET("/:namespace/:name/mirror", middleware.MustLogin(), repoCommonHandler.GetMirror)
		datasetsGroup.PUT("/:namespace/:name/mirror", middleware.MustLogin(), repoCommonHandler.UpdateMirror)
		datasetsGroup.DELETE("/:namespace/:name/mirror", middleware.MustLogin(), repoCommonHandler.DeleteMirror)
		datasetsGroup.POST("/:namespace/:name/mirror/sync", middleware.MustLogin(), repoCommonHandler.SyncMirror) // TODO: check license
		// Get repo size by branch
		datasetsGroup.GET("/:namespace/:name/size/:branch", repoCommonHandler.GetRepoSizeByBranch)
	}
}

// createCodeRoutes registers business routes with separate permissions for administrator operations.
func createCodeRoutes(
	config *config.Config,
	apiGroup *gin.RouterGroup,
	middlewareCollection middleware.MiddlewareCollection,
	codeHandler *handler.CodeHandler,
	repoCommonHandler *handler.RepoHandler,
	pullRequestHandler *handler.PullRequestHandler,
) {
	codesGroup := apiGroup.Group("/codes")
	codesGroup.Use(middleware.RepoType(types.CodeRepo), middlewareCollection.Repo.RepoExists)
	{
		codesGroup.POST("/upload_url", middlewareCollection.Auth.NeedPhoneVerified, codeHandler.GetUploadUrl)
		codesGroup.POST("", middlewareCollection.Auth.NeedPhoneVerified, codeHandler.Create)
		codesGroup.GET("", codeHandler.Index)
		codesGroup.PUT("/:namespace/:name", middlewareCollection.Auth.NeedLogin, codeHandler.Update)
		codesGroup.DELETE("/:namespace/:name", middlewareCollection.Auth.NeedLogin, codeHandler.Delete)
		codesGroup.GET("/:namespace/:name", codeHandler.Show)
		codesGroup.GET("/:namespace/:name/relations", codeHandler.Relations)
		codesGroup.GET("/:namespace/:name/branches", repoCommonHandler.Branches)
		registerProtectedBranchRoutes(codesGroup, middlewareCollection, repoCommonHandler)
		registerPullRequestRoutes(codesGroup, middlewareCollection, pullRequestHandler)
		codesGroup.GET("/:namespace/:name/tags", repoCommonHandler.Tags)
		codesGroup.POST("/:namespace/:name/transfer", middlewareCollection.Auth.NeedLogin, repoCommonHandler.TransferOwnership)
		codesGroup.POST("/:namespace/:name/preupload/:revision", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.Preupload)

		// update tags of a certain category
		codesGroup.GET("/:namespace/:name/all_files", repoCommonHandler.AllFiles)
		codesGroup.POST("/:namespace/:name/tags/:category", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateTags)
		codesGroup.GET("/:namespace/:name/last_commit", repoCommonHandler.LastCommit)
		codesGroup.GET("/:namespace/:name/commit/:commit_id", repoCommonHandler.CommitWithDiff)
		codesGroup.POST("/:namespace/:name/commit/:revision", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.CommitFiles)
		registerCommitSessionRoutes(codesGroup, middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler)
		codesGroup.GET("/:namespace/:name/diff", repoCommonHandler.DiffBetweenTwoCommits)
		codesGroup.GET("/:namespace/:name/remote_diff", repoCommonHandler.RemoteDiff)
		codesGroup.GET("/:namespace/:name/tree", repoCommonHandler.Tree)
		codesGroup.GET("/:namespace/:name/refs/:ref/tree/*path", repoCommonHandler.TreeV2)
		codesGroup.GET("/:namespace/:name/refs/:ref/remote_tree/*path", repoCommonHandler.RemoteTree)
		codesGroup.GET("/:namespace/:name/refs/:ref/logs_tree/*path", repoCommonHandler.LogsTree)
		codesGroup.GET("/:namespace/:name/commits", repoCommonHandler.Commits)
		codesGroup.POST("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.CreateFile)
		codesGroup.GET("/:namespace/:name/raw/*file_path", repoCommonHandler.FileRaw)
		codesGroup.GET("/:namespace/:name/blob/*file_path", repoCommonHandler.FileInfo)
		codesGroup.GET("/:namespace/:name/download/*file_path", repoCommonHandler.DownloadFile)
		codesGroup.GET("/:namespace/:name/resolve/*file_path", repoCommonHandler.ResolveDownload)
		codesGroup.GET("/:namespace/:name/download_archive/refs/*ref", repoCommonHandler.DownloadCodeZip)
		codesGroup.PUT("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateFile)
		codesGroup.DELETE("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeleteFile)
		codesGroup.POST("/:namespace/:name/upload_file", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.UploadFile)
		codesGroup.POST("/:namespace/:name/upload_file/new_branch", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.UploadFilesOnNewBranch)
		codesGroup.POST("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.CreateMirror)
		codesGroup.GET("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.GetMirror)
		codesGroup.PUT("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateMirror)
		codesGroup.DELETE("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeleteMirror)
		codesGroup.POST("/:namespace/:name/mirror/sync", middlewareCollection.Auth.NeedLogin, repoCommonHandler.SyncMirror)
		// Get repo size by branch
		codesGroup.GET("/:namespace/:name/size/:branch", repoCommonHandler.GetRepoSizeByBranch)
	}
}

func createNotebookRoutes(
	apiGroup *gin.RouterGroup,
	middlewareCollection middleware.MiddlewareCollection,
	notebookHandler *handler.NotebookHandler) {
	notebooks := apiGroup.Group("/notebooks")
	{
		// create a notebook
		notebooks.POST("", middlewareCollection.Auth.NeedLogin, notebookHandler.Create)
		// get notebook detail
		notebooks.GET("/:id", middlewareCollection.Auth.NeedLogin, notebookHandler.Get)
		// update notebook
		notebooks.PUT("/:id", middlewareCollection.Auth.NeedLogin, notebookHandler.Update)
		notebooks.GET("/:id/status", middlewareCollection.Auth.NeedLogin, notebookHandler.Status)
		notebooks.GET("/:id/logs", middlewareCollection.Auth.NeedLogin, notebookHandler.Logs)
		// stop a notebook
		notebooks.PUT("/:id/stop", middlewareCollection.Auth.NeedLogin, notebookHandler.Stop)
		// start a notebook
		notebooks.PUT("/:id/start", middlewareCollection.Auth.NeedLogin, notebookHandler.Start)
		// wakeup a notebook
		notebooks.PUT("/:id/wakeup", middlewareCollection.Auth.NeedLogin, notebookHandler.Wakeup)
		// delete a notebook
		notebooks.DELETE("/:id", middlewareCollection.Auth.NeedLogin, notebookHandler.Delete)
	}
}

// createSpaceRoutes registers business routes with separate permissions for administrator operations.
func createSpaceRoutes(config *config.Config,
	apiGroup *gin.RouterGroup,
	middlewareCollection middleware.MiddlewareCollection,
	spaceHandler *handler.SpaceHandler,
	repoCommonHandler *handler.RepoHandler,
	pullRequestHandler *handler.PullRequestHandler,
	monitorHandler *handler.MonitorHandler) {
	spaces := apiGroup.Group("/spaces")
	spaces.GET("/cuda-versions", spaceHandler.GetSupportedCUDAVersions)
	spaces.Use(middleware.RepoType(types.SpaceRepo), middlewareCollection.Repo.RepoExists)
	{
		// list all spaces
		spaces.GET("", spaceHandler.Index)
		spaces.POST("", middlewareCollection.Auth.NeedPhoneVerified, spaceHandler.Create)
		// show a user or org's space
		spaces.GET("/:namespace/:name", middlewareCollection.Auth.NeedLogin, spaceHandler.Show)
		spaces.PUT("/:namespace/:name", middlewareCollection.Auth.NeedLogin, spaceHandler.Update)
		// get supported cuda versions
		spaces.DELETE("/:namespace/:name", middlewareCollection.Auth.NeedLogin, spaceHandler.Delete)
		// depoly and start running the space
		spaces.POST("/:namespace/:name/run", middlewareCollection.Auth.NeedLogin, spaceHandler.Run)
		// wake a sleeping space
		spaces.POST("/:namespace/:name/wakeup", middlewareCollection.Auth.NeedLogin, spaceHandler.Wakeup)
		// stop running space
		spaces.POST("/:namespace/:name/stop", middlewareCollection.Auth.NeedLogin, spaceHandler.Stop)
		// pull space running status
		spaces.GET("/:namespace/:name/status", spaceHandler.Status)
		// pull space building and running logs
		spaces.GET("/:namespace/:name/logs", middlewareCollection.Auth.NeedLogin, spaceHandler.Logs)
		// call space webhook api
		spaces.POST("/:namespace/:name/webhook", nil)
	}
	{
		spaces.GET("/:namespace/:name/branches", repoCommonHandler.Branches)
		registerProtectedBranchRoutes(spaces, middlewareCollection, repoCommonHandler)
		registerPullRequestRoutes(spaces, middlewareCollection, pullRequestHandler)
		spaces.GET("/:namespace/:name/tags", repoCommonHandler.Tags)
		spaces.POST("/:namespace/:name/preupload/:revision", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.Preupload)
		// update tags of a certain category
		spaces.POST("/:namespace/:name/tags/:category", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateTags)
		spaces.GET("/:namespace/:name/last_commit", repoCommonHandler.LastCommit)
		spaces.GET("/:namespace/:name/commit/:commit_id", repoCommonHandler.CommitWithDiff)
		spaces.POST("/:namespace/:name/commit/:revision", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.CommitFiles)
		registerCommitSessionRoutes(spaces, middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler)
		spaces.GET("/:namespace/:name/diff", repoCommonHandler.DiffBetweenTwoCommits)
		spaces.GET("/:namespace/:name/remote_diff", repoCommonHandler.RemoteDiff)
		spaces.GET("/:namespace/:name/tree", repoCommonHandler.Tree)
		spaces.GET("/:namespace/:name/refs/:ref/tree/*path", repoCommonHandler.TreeV2)
		spaces.GET("/:namespace/:name/refs/:ref/remote_tree/*path", repoCommonHandler.RemoteTree)
		spaces.GET("/:namespace/:name/refs/:ref/logs_tree/*path", repoCommonHandler.LogsTree)
		spaces.GET("/:namespace/:name/commits", repoCommonHandler.Commits)
		spaces.POST("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.CreateFile)
		spaces.GET("/:namespace/:name/raw/*file_path", repoCommonHandler.FileRaw)
		spaces.GET("/:namespace/:name/blob/*file_path", repoCommonHandler.FileInfo)
		spaces.GET("/:namespace/:name/download/*file_path", repoCommonHandler.DownloadFile)
		spaces.GET("/:namespace/:name/resolve/*file_path", repoCommonHandler.ResolveDownload)
		spaces.PUT("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateFile)
		spaces.DELETE("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeleteFile)
		spaces.POST("/:namespace/:name/upload_file", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.UploadFile)
		spaces.POST("/:namespace/:name/upload_file/new_branch", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.UploadFilesOnNewBranch)
		spaces.POST("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.CreateMirror)
		spaces.GET("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.GetMirror)
		spaces.PUT("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateMirror)
		spaces.DELETE("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeleteMirror)
		spaces.POST("/:namespace/:name/mirror/sync", middlewareCollection.Auth.NeedLogin, repoCommonHandler.SyncMirror)
		// Get repo size by branch
		spaces.GET("/:namespace/:name/size/:branch", repoCommonHandler.GetRepoSizeByBranch)
		spaces.GET("/:namespace/:name/run", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeployList)
		spaces.GET("/:namespace/:name/run/:id", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeployDetail)
		spaces.GET("/:namespace/:name/run/:id/status", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeployStatus)
		spaces.GET("/:namespace/:name/run/:id/logs", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeployInstanceLogs)
	}
	spaceMonitorGroup := spaces.Group("")
	spaceMonitorGroup.Use(middlewareCollection.Auth.NeedLogin)
	{
		// space monitor
		spaceMonitorGroup.GET("/:namespace/:name/run/:id/cpu/:instance/usage",
			monitorHandler.CPUUsage)
		spaceMonitorGroup.GET("/:namespace/:name/run/:id/memory/:instance/usage",
			monitorHandler.MemoryUsage)
		spaceMonitorGroup.GET("/:namespace/:name/run/:id/request/:instance/count",
			monitorHandler.RequestCount)
		spaceMonitorGroup.GET("/:namespace/:name/run/:id/request/:instance/latency",
			monitorHandler.RequestLatency)
	}
}

// createUserRoutes registers ordinary user routes and independently authorized administrator lookups.
func createUserRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, userProxyHandler *handler.InternalServiceProxyHandler, userHandler *handler.UserHandler, verificationEnabled bool) {
	// api keys
	keysGroup := apiGroup.Group("/namespaces")
	keysGroup.Use(middleware.NoStoreNoReferrer(), middlewareCollection.Auth.NeedLogin)
	{
		keysGroup.GET("/:uuid/apikeys/builtin", userProxyHandler.ProxyToApi("/api/v1/namespaces/%s/apikeys/builtin/display", "uuid"))
		keysGroup.GET("/:uuid/apikeys/builtin/display", userProxyHandler.Proxy)
		keysGroup.GET("/:uuid/apikeys", userProxyHandler.Proxy)
		keysGroup.POST("/:uuid/apikeys", userProxyHandler.Proxy)
		keysGroup.PUT("/:uuid/apikeys/:id", userProxyHandler.Proxy)
		keysGroup.DELETE("/:uuid/apikeys/:id", userProxyHandler.Proxy)
		keysGroup.PUT("/:uuid/apikeys/:id/status", userProxyHandler.Proxy)
		keysGroup.PUT("/:uuid/apikeys/builtin/refresh", userProxyHandler.Proxy)
	}

	{
		apiGroup.GET("/user/:username", userProxyHandler.Proxy)
		apiGroup.PUT("/user/:username", middlewareCollection.Auth.NeedLogin, middlewareCollection.EmailVerification.Check, userProxyHandler.Proxy)
		apiGroup.DELETE("/user/:username", middlewareCollection.Auth.PlatformAdmin(types.AdminAccountUserDelete), userProxyHandler.Proxy)
		apiGroup.PUT("/user/labels", middlewareCollection.Auth.PlatformAdmin(types.AdminAccountUserSetTags), userProxyHandler.Proxy)
		// Deprecated: remove this proxy route after all clients migrate away from the user organization list API.
		apiGroup.GET("/user/:username/organizations", userProxyHandler.Proxy)
	}

	if verificationEnabled {
		apiGroup.POST("/user/verify", middlewareCollection.Auth.NeedLogin, userProxyHandler.Proxy)
		apiGroup.PUT("/user/verify/:id", middlewareCollection.Auth.PlatformAdmin(types.AdminAccountUser), userProxyHandler.ProxyToApi("/api/v1/user/verify/%s", "id"))
		apiGroup.GET("/user/verify/:id", middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/user/verify/%s", "id"))
	}
	apiGroup.POST("/user/email-verification-code/:email", middlewareCollection.Auth.NeedLogin, userProxyHandler.Proxy)

	{
		// User models
		apiGroup.GET("/user/:username/models", userHandler.Models)
		// User datasets
		apiGroup.GET("/user/:username/datasets", userHandler.Datasets)
		apiGroup.GET("/user/:username/codes", userHandler.Codes)
		apiGroup.GET("/user/:username/spaces", userHandler.Spaces)
		apiGroup.GET("/user/:username/prompts", userHandler.Prompts)
		apiGroup.GET("/user/:username/mcps", userHandler.MCPServers)
		apiGroup.GET("/user/:username/skills", userHandler.Skills)
	}

	{
		// User likes
		apiGroup.PUT("/user/:username/likes/:repo_id", middlewareCollection.Auth.NeedLogin, userHandler.LikesAdd)
		apiGroup.DELETE("/user/:username/likes/:repo_id", middlewareCollection.Auth.NeedLogin, userHandler.LikesDelete)
		apiGroup.GET("/user/:username/likes/spaces", middlewareCollection.Auth.NeedLogin, userHandler.LikesSpaces)
		apiGroup.GET("/user/:username/likes/codes", middlewareCollection.Auth.NeedLogin, userHandler.LikesCodes)
		apiGroup.GET("/user/:username/likes/models", middlewareCollection.Auth.NeedLogin, userHandler.LikesModels)
		apiGroup.GET("/user/:username/likes/datasets", middlewareCollection.Auth.NeedLogin, userHandler.LikesDatasets)
		apiGroup.GET("/user/:username/likes/mcps", middlewareCollection.Auth.NeedLogin, userHandler.LikesMCPServers)
		apiGroup.GET("/user/:username/likes/skills", middlewareCollection.Auth.NeedLogin, userHandler.LikesSkills)
	}

	{
		apiGroup.GET("/user/:username/run/:repo_type", middlewareCollection.Auth.UserMatch, userHandler.GetRunDeploys)
		apiGroup.GET("/user/:username/finetune/instances", middlewareCollection.Auth.UserMatch, userHandler.GetFinetuneInstances)
		apiGroup.GET("/user/:username/finetune/jobs", middlewareCollection.Auth.UserMatch, userHandler.GetUserFinetunes)
		// User evaluations
		apiGroup.GET("/user/:username/evaluations", middlewareCollection.Auth.UserMatch, userHandler.GetEvaluations)
		// User notebooks
		apiGroup.GET("/user/:username/notebooks", middlewareCollection.Auth.UserMatch, userHandler.GetUserNotebooks)
	}

	// User collection
	apiGroup.GET("/user/:username/collections", userHandler.UserCollections)
	apiGroup.GET("/user/:username/likes/collections", middlewareCollection.Auth.NeedLogin, userHandler.LikesCollections)
	apiGroup.PUT("/user/:username/likes/collections/:id", middlewareCollection.Auth.NeedLogin, userHandler.LikeCollection)
	apiGroup.DELETE("/user/:username/likes/collections/:id", middlewareCollection.Auth.NeedLogin, userHandler.UnLikeCollection)
	// user owned tokens
	apiGroup.GET("/user/:username/tokens", middleware.NoStoreNoReferrer(), middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/user/%s/tokens/display", "username"))
	apiGroup.GET("/user/:username/tokens/display", middleware.NoStoreNoReferrer(), middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/user/%s/tokens/display", "username"))
	// Forward management requests only when the caller owns the account.
	personalTokens := apiGroup.Group("/user/:username/access-tokens", middleware.NoStoreNoReferrer(), middlewareCollection.Auth.UserMatch)
	personalTokens.GET("", userProxyHandler.ProxyToApi("/api/v1/user/%s/access-tokens", "username"))
	personalTokens.POST("", userProxyHandler.ProxyToApi("/api/v1/user/%s/access-tokens", "username"))
	personalTokens.PUT("/:id", userProxyHandler.ProxyToApi("/api/v1/user/%s/access-tokens/%s", "username", "id"))
	personalTokens.PATCH("/:id/status", userProxyHandler.ProxyToApi("/api/v1/user/%s/access-tokens/%s/status", "username", "id"))
	personalTokens.POST("/:id/refresh", userProxyHandler.ProxyToApi("/api/v1/user/%s/access-tokens/%s/refresh", "username", "id"))
	personalTokens.DELETE("/:id", userProxyHandler.ProxyToApi("/api/v1/user/%s/access-tokens/%s", "username", "id"))

	// serverless list
	apiGroup.GET("/user/:username/run/serverless", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminAPIGatewayPublicInference), userHandler.GetRunServerless)
	// get user resource
	apiGroup.GET("/user/:username/order/resources", middlewareCollection.Auth.UserMatch, userHandler.GetUserResource)
	// create user resource
	apiGroup.POST("/user/:username/order/resources", middlewareCollection.Auth.NeedAPIKey, userHandler.CreateUserResource)
	// delete user resource
	apiGroup.DELETE("/user/:username/order/resources/:id", middlewareCollection.Auth.NeedAPIKey, userHandler.DeleteUserResource)

	apiGroup.POST("/user/tags", middlewareCollection.Auth.NeedLogin, userProxyHandler.Proxy)

	// Give the legacy directory alias the same permission as the administrator list.
	apiGroup.GET("/users", middlewareCollection.Auth.PlatformAdmin(types.AdminAccountUserRead), userProxyHandler.Proxy)

	// Register separately from the legacy global-admin group so module grants are sufficient.
	apiGroup.POST("/admin/namespaces/lookup", middlewareCollection.Auth.PlatformAdmin(types.AdminAPIGatewayTokenPlan), (&adminSharedRouteHandler{target: userProxyHandler.Proxy}).TokenPlanNamespaces)
	createAccountClosureRoutes(apiGroup, middlewareCollection, userProxyHandler)
	createExtendedUserRoutes(apiGroup, middlewareCollection, userProxyHandler)
}

// createRuntimeFrameworkRoutes registers business routes with separate permissions for administrator operations.
func createRuntimeFrameworkRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, modelHandler *handler.ModelHandler, runtimeArchHandler *handler.RuntimeArchitectureHandler, repoCommonHandler *handler.RepoHandler) {
	runtimeFramework := apiGroup.Group("/runtime_framework") // TODO: check license
	{
		runtimeFramework.GET("/:id/models", middlewareCollection.Auth.NeedLogin, modelHandler.ListByRuntimeFrameworkID)
		runtimeFramework.GET("", middlewareCollection.Auth.NeedLogin, modelHandler.ListAllRuntimeFramework)
		runtimeFramework.POST("", middlewareCollection.Auth.PlatformAdmin(types.AdminAssetRuntimeFramework), repoCommonHandler.RuntimeFrameworkCreate)
		runtimeFramework.PUT("/:id", middlewareCollection.Auth.PlatformAdmin(types.AdminAssetRuntimeFramework), repoCommonHandler.RuntimeFrameworkUpdate)
		runtimeFramework.DELETE("/:id", middlewareCollection.Auth.PlatformAdmin(types.AdminAssetRuntimeFramework), repoCommonHandler.RuntimeFrameworkDelete)
		runtimeFramework.GET("/models", middlewareCollection.Auth.NeedLogin, modelHandler.ListModelsOfRuntimeFrameworks)

		runtimeFramework.POST("/:namespace/:name/scan", middlewareCollection.Auth.PlatformAdmin(types.AdminAssetModel), runtimeArchHandler.ScanArchForSingleModel)
	}
}

func registerModelScopeRoutes(r *gin.RouterGroup, h *handler.ModelScopeHandler, createMiddleware ...gin.HandlerFunc) {
	ms := r.Group("/ms/api/v1")
	create := append(createMiddleware, h.Create)
	ms.POST("/models", create...)
	ms.POST("/datasets", create...)
	ms.GET("/models/:namespace/:name/repo/files", h.Files)
	ms.GET("/datasets/:namespace/:name/repo/tree", h.Files)
	ms.GET("/datasets/:namespace/:name/repo", h.Download)
	ms.GET("/models/:namespace/:name/repo", h.Download)
	ms.POST("/repos/models/:namespace/:name/info/lfs/objects/batch", h.Batch)
	ms.PUT("/repos/models/:namespace/:name/objects/:oid/:size", h.Upload)
	ms.POST("/repos/models/:namespace/:name/commit/*revision", h.Commit)
	ms.POST("/repos/datasets/:namespace/:name/info/lfs/objects/batch", h.Batch)
	ms.PUT("/repos/datasets/:namespace/:name/objects/:oid/:size", h.Upload)
	ms.POST("/repos/datasets/:namespace/:name/commit/*revision", h.Commit)
}

func createMappingRoutes(
	r *gin.RouterGroup,
	group string,
	middlewareCollection middleware.MiddlewareCollection,
	hfdsHandler *handler.HFDatasetHandler,
	repoCommonHandler *handler.RepoHandler,
	modelHandler *handler.ModelHandler,
	userHandler *handler.UserHandler,
	gitHTTPHandler *handler.GitHTTPHandler,
) {
	// Huggingface SDK routes
	hfGroup := r.Group(group)
	{
		hfGroup.GET("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.ModelRepo), repoCommonHandler.SDKDownload)
		hfGroup.HEAD("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.ModelRepo), repoCommonHandler.HeadSDKDownload)
		lfsGroup := hfGroup.Group("/:namespace/:name/info/lfs")
		{
			objectsGroup := lfsGroup.Group("/objects")
			{
				objectsGroup.POST("/batch", gitHTTPHandler.LfsBatchHF)
				objectsGroup.PUT("/:oid/:size", gitHTTPHandler.LfsUpload)
				lfsGroup.GET("/:oid", gitHTTPHandler.LfsDownload)
			}
			lfsGroup.POST("/verify", gitHTTPHandler.LfsVerify)
		}
		hfdsFileGroup := hfGroup.Group("/datasets")
		{
			hfdsFileGroup.GET("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.DatasetRepo), repoCommonHandler.SDKDownload)
			hfdsFileGroup.HEAD("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.DatasetRepo), repoCommonHandler.HeadSDKDownload)
			dsLfsGroup := hfdsFileGroup.Group("/:namespace/:name/info/lfs")
			dsLfsGroup.Use(middleware.RepoType(types.DatasetRepo))
			{
				dsObjectsGroup := dsLfsGroup.Group("/objects")
				{
					dsObjectsGroup.POST("/batch", gitHTTPHandler.LfsBatchHF)
					dsObjectsGroup.PUT("/:oid/:size", gitHTTPHandler.LfsUpload)
					dsLfsGroup.GET("/:oid", gitHTTPHandler.LfsDownload)
				}
				dsObjectsGroup.POST("/verify", gitHTTPHandler.LfsVerify)
			}
		}
		hfSpaceFileGroup := hfGroup.Group("/spaces")
		{
			hfSpaceFileGroup.GET("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.SpaceRepo), repoCommonHandler.SDKDownload)
			hfSpaceFileGroup.HEAD("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.SpaceRepo), repoCommonHandler.HeadSDKDownload)
		}
		hfCodeFileGroup := hfGroup.Group("/codes")
		{
			hfCodeFileGroup.GET("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.CodeRepo), repoCommonHandler.SDKDownload)
			hfCodeFileGroup.HEAD("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.CodeRepo), repoCommonHandler.HeadSDKDownload)
		}
		hfMcpserverFileGroup := hfGroup.Group("/mcps")
		{
			hfMcpserverFileGroup.GET("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.MCPServerRepo), repoCommonHandler.SDKDownload)
			hfMcpserverFileGroup.HEAD("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.MCPServerRepo), repoCommonHandler.HeadSDKDownload)
		}
		hfSkillFileGroup := hfGroup.Group("/skills")
		{
			hfSkillFileGroup.GET("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.SkillRepo), repoCommonHandler.SDKDownload)
			hfSkillFileGroup.HEAD("/:namespace/:name/resolve/:branch/*file_path", middleware.RepoMapping(types.SkillRepo), repoCommonHandler.HeadSDKDownload)
		}
		hfAPIGroup := hfGroup.Group("/api")
		{
			hfAPIGroup.GET("/whoami-v2", middlewareCollection.Auth.NeedLogin, userHandler.UserPermission)
			hfModelAPIGroup := hfAPIGroup.Group("/models")
			{
				// compatible with HF model info api, used for sdk like this:  huggingface_hub.model_info(repo_id, revision)
				hfModelAPIGroup.GET("/:namespace/:name/revision/:ref", middleware.RepoMapping(types.ModelRepo), modelHandler.SDKModelInfo)
				hfModelAPIGroup.GET("/:namespace/:name", middleware.RepoMapping(types.ModelRepo), modelHandler.SDKModelInfo)
				hfModelAPIGroup.POST("/:namespace/:name/preupload/:revision", middleware.RepoMapping(types.ModelRepo), repoCommonHandler.PreuploadHF)
				hfModelAPIGroup.POST("/:namespace/:name/commit/:revision", middleware.RepoMapping(types.ModelRepo), repoCommonHandler.CommitFilesHF)
				hfModelAPIGroup.GET("/:namespace/:name/tree/:ref/*path_in_repo", middleware.RepoMapping(types.ModelRepo), modelHandler.SDKModelTree)

			}
			hfDSAPIGroup := hfAPIGroup.Group("/datasets")
			{
				// compatible with HF dataset info api, used for sdk like this: huggingface_hub.dataset_info(repo_id, revision)
				hfDSAPIGroup.GET("/:namespace/:name/revision/:ref", middleware.RepoMapping(types.DatasetRepo), repoCommonHandler.SDKListFiles)
				hfDSAPIGroup.GET("/:namespace/:name", middleware.RepoMapping(types.DatasetRepo), repoCommonHandler.SDKListFiles)
				hfDSAPIGroup.POST("/:namespace/:name/paths-info/:ref", middleware.RepoMapping(types.DatasetRepo), hfdsHandler.DatasetPathsInfo)
				hfDSAPIGroup.GET("/:namespace/:name/tree/:ref/*path_in_repo", middleware.RepoMapping(types.DatasetRepo), hfdsHandler.DatasetTree)
				hfDSAPIGroup.GET("/:namespace/:name/resolve/:ref/.huggingface.yaml", middleware.RepoMapping(types.DatasetRepo), hfdsHandler.HandleHFYaml)
				hfDSAPIGroup.POST("/:namespace/:name/preupload/:revision", middleware.RepoMapping(types.DatasetRepo), repoCommonHandler.PreuploadHF)
				hfDSAPIGroup.POST("/:namespace/:name/commit/:revision", middleware.RepoMapping(types.DatasetRepo), repoCommonHandler.CommitFilesHF)
			}
			hfSpaceAPIGroup := hfAPIGroup.Group("/spaces")
			{
				hfSpaceAPIGroup.GET("/:namespace/:name/revision/:ref", middleware.RepoMapping(types.SpaceRepo), repoCommonHandler.SDKListFiles)
				hfSpaceAPIGroup.GET("/:namespace/:name", middleware.RepoMapping(types.SpaceRepo), repoCommonHandler.SDKListFiles)
			}
			hfCodeAPIGroup := hfAPIGroup.Group("/codes")
			{
				hfCodeAPIGroup.GET("/:namespace/:name/revision/:ref", middleware.RepoMapping(types.CodeRepo), repoCommonHandler.SDKListFiles)
				hfCodeAPIGroup.GET("/:namespace/:name", middleware.RepoMapping(types.CodeRepo), repoCommonHandler.SDKListFiles)
			}
			hfMcperverAPIGroup := hfAPIGroup.Group("/mcps")
			{
				hfMcperverAPIGroup.GET("/:namespace/:name/revision/:ref", middleware.RepoMapping(types.MCPServerRepo), repoCommonHandler.SDKListFiles)
				hfMcperverAPIGroup.GET("/:namespace/:name", middleware.RepoMapping(types.MCPServerRepo), repoCommonHandler.SDKListFiles)
			}
			hfSkillAPIGroup := hfAPIGroup.Group("/skills")
			{
				hfSkillAPIGroup.GET("/:namespace/:name/revision/:ref", middleware.RepoMapping(types.SkillRepo), repoCommonHandler.SDKListFiles)
				hfSkillAPIGroup.GET("/:namespace/:name", middleware.RepoMapping(types.SkillRepo), repoCommonHandler.SDKListFiles)
			}
			hfReposAPIGroup := hfAPIGroup.Group("/repos")
			{
				hfReposAPIGroup.POST("/create", middlewareCollection.Auth.NeedLogin, repoCommonHandler.CreateRepo)
			}
			hfAPIGroup.POST("/validate-yaml", middlewareCollection.Auth.NeedLogin, repoCommonHandler.ValidateYaml)
		}
	}

}

func createMeteringRoutes(
	apiGroup *gin.RouterGroup,
	middlewareCollection middleware.MiddlewareCollection,
	accountingHandler *handler.AccountingHandler,
) {
	accoutingGroup := apiGroup.Group("/accounting")
	{
		meterGroup := accoutingGroup.Group("/metering")
		meterGroup.Use(middlewareCollection.Auth.NeedLogin)
		{
			meterGroup.GET("/:id/statements", accountingHandler.QueryMeteringStatementByUserID)
			meterGroup.GET("/:id/statistics", accountingHandler.QueryStatisticsByUserID)
			meterGroup.GET("/:id/statistics/instance", accountingHandler.QueryStatisticsDetailByUserID)
			meterGroup.GET("/:id/summary", accountingHandler.QueryStatisticsSummary)
		}
	}
}

// registerProtectedBranchRoutes exposes protected-branch rule management on a repository group.
func registerProtectedBranchRoutes(group *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, repoCommonHandler *handler.RepoHandler) {
	group.GET("/:namespace/:name/branch_write_permission", middlewareCollection.Auth.NeedLogin, repoCommonHandler.GetBranchWritePermission)
	group.GET("/:namespace/:name/protected_branches", repoCommonHandler.ListProtectedBranches)
	group.POST("/:namespace/:name/protected_branches", middlewareCollection.Auth.NeedLogin, repoCommonHandler.CreateProtectedBranch)
	group.PUT("/:namespace/:name/protected_branches/:id", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateProtectedBranch)
	group.DELETE("/:namespace/:name/protected_branches/:id", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeleteProtectedBranch)
}

// registerPullRequestRoutes exposes pull request management on a repository group.
func registerPullRequestRoutes(group *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, pullRequestHandler *handler.PullRequestHandler) {
	group.GET("/:namespace/:name/pulls", pullRequestHandler.ListPullRequests)
	group.POST("/:namespace/:name/pulls", middlewareCollection.Auth.NeedLogin, pullRequestHandler.CreatePullRequest)
	group.GET("/:namespace/:name/pulls/:number", pullRequestHandler.ShowPullRequest)
	group.GET("/:namespace/:name/pulls/:number/files", pullRequestHandler.ListPullRequestFiles)
	group.GET("/:namespace/:name/pulls/:number/activities", pullRequestHandler.ListPullRequestActivities)
	group.POST("/:namespace/:name/pulls/:number/activities", middlewareCollection.Auth.NeedLogin, pullRequestHandler.CreatePullRequestActivity)
	group.GET("/:namespace/:name/pulls/:number/review-comments", pullRequestHandler.ListPullRequestReviewComments)
	group.POST("/:namespace/:name/pulls/:number/reviews", middlewareCollection.Auth.NeedLogin, pullRequestHandler.CreatePullRequestReview)
	group.POST("/:namespace/:name/pulls/:number/merge", middlewareCollection.Auth.NeedLogin, pullRequestHandler.MergePullRequest)
}

func createDiscussionRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, discussionHandler *handler.DiscussionHandler) {
	apiGroup.POST("/:repo_type/:namespace/:name/discussions", middlewareCollection.Auth.NeedPhoneVerified, discussionHandler.CreateRepoDiscussion)
	apiGroup.GET("/:repo_type/:namespace/:name/discussions", discussionHandler.ListRepoDiscussions)
	apiGroup.GET("/discussions/:id", discussionHandler.ShowDiscussion)
	apiGroup.PUT("/discussions/:id", middlewareCollection.Auth.NeedLogin, discussionHandler.UpdateDiscussion)
	apiGroup.DELETE("/discussions/:id", middlewareCollection.Auth.NeedLogin, discussionHandler.DeleteDiscussion)
	apiGroup.POST("/discussions/:id/comments", middlewareCollection.Auth.NeedPhoneVerified, discussionHandler.CreateDiscussionComment)
	apiGroup.GET("/discussions/:id/comments", discussionHandler.ListDiscussionComments)
	apiGroup.PUT("/discussions/:id/comments/:comment_id", middlewareCollection.Auth.NeedLogin, discussionHandler.UpdateComment)
	apiGroup.DELETE("/discussions/:id/comments/:comment_id", middlewareCollection.Auth.NeedLogin, discussionHandler.DeleteComment)
}

func createPromptRoutes(
	apiGroup *gin.RouterGroup,
	middlewareCollection middleware.MiddlewareCollection,
	promptHandler *handler.PromptHandler,
	repoCommonHandler *handler.RepoHandler,
	pullRequestHandler *handler.PullRequestHandler,
) {
	promptGrp := apiGroup.Group("/prompts")
	promptGrp.Use(middleware.RepoType(types.PromptRepo), middlewareCollection.Repo.RepoExists)
	{
		promptGrp.GET("", promptHandler.Index)
		promptGrp.GET("/:namespace/:name", promptHandler.ListPrompt)
		promptGrp.GET("/:namespace/:name/relations", promptHandler.Relations)
		promptGrp.GET("/:namespace/:name/prompt/view/*file_path", promptHandler.GetPrompt)
		promptGrp.POST("/:namespace/:name/prompt/record", middlewareCollection.Auth.NeedLogin, promptHandler.CreatePrompt)
		promptGrp.PUT("/:namespace/:name/prompt/record/*file_path", middlewareCollection.Auth.NeedLogin, promptHandler.UpdatePrompt)
		promptGrp.DELETE("/:namespace/:name/prompt/record/*file_path", middlewareCollection.Auth.NeedLogin, promptHandler.DeletePrompt)

		promptGrp.PUT("/:namespace/:name/relations", middlewareCollection.Auth.NeedLogin, promptHandler.SetRelations)

		promptGrp.POST("", middlewareCollection.Auth.NeedLogin, promptHandler.Create)
		promptGrp.PUT("/:namespace/:name", middlewareCollection.Auth.NeedLogin, promptHandler.Update)
		promptGrp.DELETE("/:namespace/:name", middlewareCollection.Auth.NeedLogin, promptHandler.Delete)

		promptGrp.GET("/:namespace/:name/branches", promptHandler.Branches)
		registerProtectedBranchRoutes(promptGrp, middlewareCollection, repoCommonHandler)
		registerPullRequestRoutes(promptGrp, middlewareCollection, pullRequestHandler)
		promptGrp.GET("/:namespace/:name/tags", promptHandler.Tags)
		promptGrp.POST("/:namespace/:name/tags/:category", middlewareCollection.Auth.NeedLogin, promptHandler.UpdateTags)
	}
	{
		promptGrp.GET("/:namespace/:name/all_files", repoCommonHandler.AllFiles)
		promptGrp.POST("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.CreateMirror)
		promptGrp.GET("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.GetMirror)
		promptGrp.PUT("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateMirror)
		promptGrp.DELETE("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeleteMirror)
		promptGrp.POST("/:namespace/:name/mirror/sync", middlewareCollection.Auth.NeedLogin, repoCommonHandler.SyncMirror)
	}
	promptInfoGrp := apiGroup.Group("/prompts_info")
	promptInfoGrp.GET("/:namespace/:name", promptHandler.PromptDetail)
}

func createPlatformDataflowRoutes(apiGroup *gin.RouterGroup, platformDFHandler *handler.PlatformDataflowHandler) {
	platformGrp := apiGroup.Group("/platform")
	platformDFGrp := platformGrp.Group("/dataflow")
	platformDFGrp.Use(middleware.MustLogin())
	platformDFGrp.POST("/:uuid/jobs", platformDFHandler.CreateJob)
	platformDFGrp.DELETE("/:uuid/jobs/:task_id", platformDFHandler.DeleteJob)
	platformDFGrp.GET("/:uuid/jobs/:task_id", platformDFHandler.GetJob)
	platformDFGrp.GET("/:uuid/jobs/:task_id/logs", platformDFHandler.GetLogs)
}

func createMemoryRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, memoryHandler *handler.MemoryHandler) {
	memoryGroup := apiGroup.Group("/memory")
	memoryGroup.Use(middlewareCollection.Auth.NeedLogin)
	{
		memoryGroup.POST("/projects", memoryHandler.CreateProject)
		memoryGroup.POST("/projects/get", memoryHandler.GetProject)
		memoryGroup.POST("/projects/list", memoryHandler.ListProjects)
		memoryGroup.POST("/projects/delete", memoryHandler.DeleteProject)
		memoryGroup.POST("/memories", memoryHandler.AddMemories)
		memoryGroup.POST("/memories/search", memoryHandler.SearchMemories)
		memoryGroup.POST("/memories/list", memoryHandler.ListMemories)
		memoryGroup.POST("/memories/delete", memoryHandler.DeleteMemories)
		memoryGroup.GET("/health", memoryHandler.Health)
	}
}

// createTagsRoutes registers business routes with separate permissions for administrator operations.
func createTagsRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, tagHandler *handler.TagsHandler) {
	tagsGrp := apiGroup.Group("/tags")
	{
		// TODO: Remove admin check in tagComponent
		categoryGrp := tagsGrp.Group("/categories")
		{
			categoryGrp.GET("", tagHandler.AllCategories)
			categoryGrp.POST("", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminAssetTag), tagHandler.CreateCategory)
			categoryGrp.PUT("/:id", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminAssetTag), tagHandler.UpdateCategory)
			categoryGrp.DELETE("/:id", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminAssetTag), tagHandler.DeleteCategory)
		}
		tagsGrp.GET("", tagHandler.AllTags)
		tagsGrp.POST("", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminAssetTag), tagHandler.CreateTag)
		tagsGrp.GET("/:id", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminAssetTag), tagHandler.GetTagByID)
		tagsGrp.PUT("/:id", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminAssetTag), tagHandler.UpdateTag)
		tagsGrp.DELETE("/:id", middlewareCollection.License.Check, middlewareCollection.Auth.PlatformAdmin(types.AdminAssetTag), tagHandler.DeleteTag)
	}
}

func createDataViewerRoutes(
	apiGroup *gin.RouterGroup,
	middlewareCollection middleware.MiddlewareCollection,
	dsViewerHandler *handler.InternalServiceProxyHandler,
) {
	datasetRepoGrp := apiGroup.Group("/datasets/:namespace/:name")
	datasetRepoGrp.Use(middlewareCollection.Auth.NeedLogin)
	fileViewerGrp := datasetRepoGrp.Group("/viewer")
	{
		fileViewerGrp.Any("/*any", dsViewerHandler.Proxy)
	}
	dataViewerGrp := datasetRepoGrp.Group("/dataviewer")
	{
		dataViewerGrp.Any("/*any", dsViewerHandler.Proxy)
	}
}

// createLfsSyncRoutes registers business routes with separate permissions for administrator operations.
func createLfsSyncRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, lfsSyncHandler *handler.InternalServiceProxyHandler) {
	lfsSyncGrp := apiGroup.Group("/lfs_sync")
	{
		lfsSyncGrp.POST("/sync_now", middlewareCollection.Auth.PlatformAdmin(types.AdminAssetMirror), middlewareCollection.License.FeatureGate(types.FeatureAssetMirror), lfsSyncHandler.ProxyToApi("/api/v1/lfs_sync/sync_now"))
		lfsSyncGrp.POST("/cancel", middlewareCollection.Auth.PlatformAdmin(types.AdminAssetMirror), middlewareCollection.License.FeatureGate(types.FeatureAssetMirror), lfsSyncHandler.ProxyToApi("/api/v1/admin/asset/mirror/lfs_sync/cancel"))
	}
}

func createTokenRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, userProxyHandler *handler.InternalServiceProxyHandler) {
	tokenGroup := apiGroup.Group("/token", middleware.NoStoreNoReferrer())
	{
		tokenGroup.POST("/:app/:token_name", middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/token/%s/%s", "app", "token_name"))
		tokenGroup.PUT("/:app/:token_name", middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/token/%s/%s", "app", "token_name"))
		tokenGroup.DELETE("/:app/:token_name", middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/token/%s/%s", "app", "token_name"))
		// check token info
		tokenGroup.GET("/:token_value", middlewareCollection.Auth.NeedAPIKey, userProxyHandler.ProxyToApi("/api/v1/token/%s", "token_value"))
	}
}

func createOrgRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, userProxyHandler *handler.InternalServiceProxyHandler, orgHandler *handler.OrganizationHandler, config *config.Config) {
	{
		apiGroup.GET("/organizations", middlewareCollection.License.Check, userProxyHandler.Proxy)
		apiGroup.GET("/organization/:namespace", userProxyHandler.ProxyToApi("/api/v1/organization/%s", "namespace"))
		// Organization assets
		apiGroup.GET("/organization/:namespace/models", orgHandler.Models)
		apiGroup.GET("/organization/:namespace/datasets", orgHandler.Datasets)
		apiGroup.GET("/organization/:namespace/codes", orgHandler.Codes)
		apiGroup.GET("/organization/:namespace/spaces", orgHandler.Spaces)
		apiGroup.GET("/organization/:namespace/collections", orgHandler.Collections)
		apiGroup.GET("/organization/:namespace/prompts", orgHandler.Prompts)
		apiGroup.GET("/organization/:namespace/mcps", orgHandler.MCPServers)
		apiGroup.GET("/organization/:namespace/finetune/instances", middlewareCollection.Auth.NeedLogin, orgHandler.FinetuneInstances)
		apiGroup.GET("/organization/:namespace/finetune/jobs", middlewareCollection.Auth.NeedLogin, orgHandler.FinetuneJobs)
		apiGroup.GET("/organization/:namespace/evaluations", middlewareCollection.Auth.NeedLogin, orgHandler.Evaluations)
		apiGroup.GET("/organization/:namespace/run/:repo_type", middlewareCollection.Auth.NeedLogin, orgHandler.RunDeploys)
		apiGroup.GET("/organization/:namespace/notebooks", middlewareCollection.Auth.NeedLogin, orgHandler.Notebooks)
		apiGroup.GET("/organization/:namespace/skills", orgHandler.Skills)
	}

	addOrganizationKeyMemberRoutes(apiGroup, middlewareCollection, userProxyHandler)
	if !config.IsHierarchicalOrganization() {
		apiGroup.POST("/organizations", middlewareCollection.Auth.NeedLogin, userProxyHandler.Proxy)
		apiGroup.PUT("/organization/:namespace", middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/organization/%s", "namespace"))
		apiGroup.DELETE("/organization/:namespace", middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/organization/%s", "namespace"))

		apiGroup.GET("/organization/:namespace/members", userProxyHandler.ProxyToApi("/api/v1/organization/%s/members", "namespace"))
		apiGroup.POST("/organization/:namespace/members", middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/organization/%s/members", "namespace"))
		apiGroup.GET("/organization/:namespace/members/:username", userProxyHandler.ProxyToApi("/api/v1/organization/%s/members/%s", "namespace", "username"))
		apiGroup.PUT("/organization/:namespace/members/:username", middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/organization/%s/members/%s", "namespace", "username"))
		apiGroup.DELETE("/organization/:namespace/members/:username", middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/organization/%s/members/%s", "namespace", "username"))
	}
	apiGroup.GET("/namespaces/mine/writable", middlewareCollection.Auth.NeedLogin, userProxyHandler.Proxy)
	{
		apiGroup.POST("/organization/verify", middlewareCollection.Auth.NeedLogin, userProxyHandler.Proxy)
		apiGroup.PUT("/organization/verify/:id", middlewareCollection.Auth.PlatformAdmin(types.AdminAccountOrganization), userProxyHandler.ProxyToApi("/api/v1/organization/verify/%s", "id"))
		apiGroup.GET("/organization/verify/:namespace", middlewareCollection.Auth.NeedLogin, userProxyHandler.ProxyToApi("/api/v1/organization/verify/%s", "namespace"))
	}
}

// createNotificationRoutes registers business routes with separate permissions for administrator operations.
func createNotificationRoutes(config *config.Config, apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection) error {
	notificationProxyHandler, err := handler.NewInternalServiceProxyHandler(fmt.Sprintf("%s:%d", config.Notification.Host, config.Notification.Port))
	if err != nil {
		return fmt.Errorf("error creating notifier controller: %w", err)
	}

	notificationsGroup := apiGroup.Group("/notifications")
	notificationsGroup.Use(middlewareCollection.Auth.NeedLogin)
	{
		notificationsGroup.GET("/count", notificationProxyHandler.Proxy)
		notificationsGroup.GET("", notificationProxyHandler.Proxy)
		notificationsGroup.POST("", middleware.BindResourceApplicationIdentity(), notificationProxyHandler.Proxy)
		notificationsGroup.DELETE("", notificationProxyHandler.Proxy)
		notificationsGroup.PUT("/read", notificationProxyHandler.Proxy)
		notificationsGroup.PUT("/unread", notificationProxyHandler.Proxy)
		notificationsGroup.PUT("/setting", notificationProxyHandler.Proxy)
		notificationsGroup.GET("/setting", notificationProxyHandler.Proxy)
		notificationsGroup.GET("/poll/:limit", notificationProxyHandler.Proxy)
		notificationsGroup.GET("/message-types", notificationProxyHandler.Proxy)
	}
	createAdminMarketingEmailNotificationRoute(apiGroup, middlewareCollection, notificationProxyHandler)
	createAdminCommonNotificationRoutes(apiGroup, middlewareCollection, notificationProxyHandler)

	return nil
}

func createWebHookRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, config *config.Config, mqFactory bldmq.MessageQueueFactory) error {
	// webhook
	webhookHandler, err := handler.NewWebHookHandler(config, mqFactory)
	if err != nil {
		return fmt.Errorf("error creating webhook handler: %w", err)
	}
	{
		webhookGrp := apiGroup.Group("/webhook")
		runnerHookGrp := webhookGrp.Group("/runner")
		runnerHookGrp.POST("", middlewareCollection.Auth.NeedAPIKey, middleware.WebhookMetrics(), webhookHandler.ReceiveRunnerWebHook)
	}
	return nil
}

func createCustomValidator() error {
	if v, ok := binding.Validator.Engine().(*validator.Validate); ok {
		if err := v.RegisterValidation("resource_type", types.ResourceTypeValidator); err != nil {
			return fmt.Errorf("fail to register custom validation functions:%w", err)
		}
		return nil // Return nil if no error occurred during registration of custom validation functions
	} else {
		return fmt.Errorf("fail to register custom validation functions")
	}
}

// createClusterRoutes registers business routes with separate permissions for administrator operations.
func createClusterRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, config *config.Config) error {
	// cluster infos
	clusterHandler, err := handler.NewClusterHandler(config)
	if err != nil {
		return fmt.Errorf("failed to creating cluster handler: %w", err)
	}
	if err := registerClusterRoutes(apiGroup, middlewareCollection, clusterHandler); err != nil {
		return err
	}
	return createAdminSandboxRoutes(apiGroup, middlewareCollection, config)
}

// registerClusterRoutes wires cluster and edition-specific compute routes for an existing handler.
func registerClusterRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, clusterHandler *handler.ClusterHandler) error {
	clusterGrp := apiGroup.Group("/cluster")
	{
		clusterGrp.GET("", middlewareCollection.Auth.NeedLogin, clusterHandler.Index)
		clusterGrp.GET("/:id", middlewareCollection.Auth.NeedLogin, clusterHandler.GetClusterById)
		clusterGrp.PUT("/:id", middlewareCollection.Auth.PlatformAdmin(types.AdminComputeCluster), middlewareCollection.License.FeatureGate(types.FeatureComputeManagement), clusterHandler.Update)
		clusterGrp.GET("/public", clusterHandler.GetClusterPublic)
	}
	createAdminSharedClusterRoutes(apiGroup, middlewareCollection, clusterHandler)

	err := createComputingRoutes(apiGroup, middlewareCollection, clusterHandler)
	if err != nil {
		return fmt.Errorf("error creating computing routes: %w", err)
	}

	return nil
}

// createSkillRoutes registers business routes with separate permissions for administrator operations.
func createSkillRoutes(
	config *config.Config,
	apiGroup *gin.RouterGroup,
	middlewareCollection middleware.MiddlewareCollection,
	skillHandler *handler.SkillHandler,
	repoCommonHandler *handler.RepoHandler,
	pullRequestHandler *handler.PullRequestHandler,
) {
	skillGroup := apiGroup.Group("/skills")

	// Upload skill package endpoint - doesn't require existing repo
	skillGroup.POST("/upload_url", middlewareCollection.Auth.NeedPhoneVerified, skillHandler.GetUploadUrl)

	// Routes that require existing repo
	skillGroup.Use(middleware.RepoType(types.SkillRepo), middlewareCollection.Repo.RepoExists)
	{
		skillGroup.POST("", middlewareCollection.Auth.NeedPhoneVerified, skillHandler.Create)
		skillGroup.GET("", skillHandler.Index)
		skillGroup.PUT("/:namespace/:name", middlewareCollection.Auth.NeedLogin, skillHandler.Update)
		skillGroup.DELETE("/:namespace/:name", middlewareCollection.Auth.NeedLogin, skillHandler.Delete)
		skillGroup.GET("/:namespace/:name", skillHandler.Show)
		skillGroup.POST("/:namespace/:name/publish", middlewareCollection.Auth.NeedPhoneVerified, skillHandler.Publish)
		skillGroup.GET("/:namespace/:name/download_archive/refs/*ref", skillHandler.DownloadZip)
		skillGroup.GET("/:namespace/:name/branches", repoCommonHandler.Branches)
		registerProtectedBranchRoutes(skillGroup, middlewareCollection, repoCommonHandler)
		registerPullRequestRoutes(skillGroup, middlewareCollection, pullRequestHandler)
		skillGroup.GET("/:namespace/:name/tags", repoCommonHandler.Tags)
		skillGroup.POST("/:namespace/:name/preupload/:revision", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.Preupload)

		// update tags of a certain category
		skillGroup.GET("/:namespace/:name/all_files", repoCommonHandler.AllFiles)
		skillGroup.POST("/:namespace/:name/tags/:category", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateTags)
		skillGroup.GET("/:namespace/:name/last_commit", repoCommonHandler.LastCommit)
		skillGroup.GET("/:namespace/:name/commit/:commit_id", repoCommonHandler.CommitWithDiff)
		skillGroup.POST("/:namespace/:name/commit/:revision", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.CommitFiles)
		registerCommitSessionRoutes(skillGroup, middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler)
		skillGroup.GET("/:namespace/:name/diff", repoCommonHandler.DiffBetweenTwoCommits)
		skillGroup.GET("/:namespace/:name/remote_diff", repoCommonHandler.RemoteDiff)
		skillGroup.GET("/:namespace/:name/tree", repoCommonHandler.Tree)
		skillGroup.GET("/:namespace/:name/refs/:ref/tree/*path", repoCommonHandler.TreeV2)
		skillGroup.GET("/:namespace/:name/refs/:ref/remote_tree/*path", repoCommonHandler.RemoteTree)
		skillGroup.GET("/:namespace/:name/refs/:ref/logs_tree/*path", repoCommonHandler.LogsTree)
		skillGroup.GET("/:namespace/:name/commits", repoCommonHandler.Commits)
		skillGroup.POST("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.CreateFile)
		skillGroup.GET("/:namespace/:name/raw/*file_path", repoCommonHandler.FileRaw)
		skillGroup.GET("/:namespace/:name/blob/*file_path", repoCommonHandler.FileInfo)
		skillGroup.GET("/:namespace/:name/download/*file_path", repoCommonHandler.DownloadFile)
		skillGroup.GET("/:namespace/:name/resolve/*file_path", repoCommonHandler.ResolveDownload)
		skillGroup.PUT("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateFile)
		skillGroup.DELETE("/:namespace/:name/raw/*file_path", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeleteFile)
		skillGroup.POST("/:namespace/:name/upload_file", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.UploadFile)
		skillGroup.POST("/:namespace/:name/upload_file/new_branch", middlewareCollection.Auth.NeedPhoneVerified, repoCommonHandler.UploadFilesOnNewBranch)
		skillGroup.POST("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.CreateMirror)
		skillGroup.GET("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.GetMirror)
		skillGroup.PUT("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.UpdateMirror)
		skillGroup.DELETE("/:namespace/:name/mirror", middlewareCollection.Auth.NeedLogin, repoCommonHandler.DeleteMirror)
		skillGroup.POST("/:namespace/:name/mirror/sync", middlewareCollection.Auth.NeedLogin, repoCommonHandler.SyncMirror)
		skillGroup.GET("/:namespace/:name/size/:branch", repoCommonHandler.GetRepoSizeByBranch)
		skillGroup.POST("/:namespace/:name/transfer", middlewareCollection.Auth.NeedLogin, repoCommonHandler.TransferOwnership)
	}
}

func createListRoutes(apiGroup *gin.RouterGroup, memoryStore persist.CacheStore, listHandler *handler.ListHandler) {
	apiGroup.POST("/list/models_by_path", cache.CacheByRequestURI(memoryStore, 1*time.Minute), listHandler.ListModelsByPath)
	apiGroup.POST("/list/datasets_by_path", cache.CacheByRequestURI(memoryStore, 1*time.Minute), listHandler.ListDatasetsByPath)
	apiGroup.POST("/list/spaces_by_path", listHandler.ListSpacesByPath)
}

// registerInternalRoutes applies Shell authentication to both callback generations.
func registerInternalRoutes(r *gin.Engine, apiGroup *gin.RouterGroup, config *config.Config, internalHandler *handler.InternalHandler) {
	needGitlabShellJWTToken := middleware.CheckGitlabShellJWTToken(config)
	r.GET("/api/v4/internal/authorized_keys", needGitlabShellJWTToken, internalHandler.GetAuthorizedKeys)
	r.POST("/api/v4/internal/allowed", needGitlabShellJWTToken, internalHandler.SSHAllowed)
	r.POST("/api/v4/internal/pre_receive", needGitlabShellJWTToken, internalHandler.PreReceive)
	r.POST("/api/v4/internal/lfs_authenticate", needGitlabShellJWTToken, internalHandler.LfsAuthenticate)
	r.POST("/api/v4/internal/post_receive", needGitlabShellJWTToken, internalHandler.PostReceive)
	internalGroup := apiGroup.Group("/internal")
	{
		internalGroup.POST("/allowed", needGitlabShellJWTToken, internalHandler.Allowed)
		internalGroup.POST("/pre_receive", needGitlabShellJWTToken, internalHandler.PreReceive)
		internalGroup.POST("/post_receive", needGitlabShellJWTToken, internalHandler.PostReceive)
	}
}
