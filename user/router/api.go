package router

import (
	"fmt"
	"log/slog"

	"opencsg.com/csghub-server/builder/instrumentation"

	"github.com/gin-contrib/pprof"
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/i18n"
	"opencsg.com/csghub-server/user/handler"
)

// NewRouter loads language resources before registering user APIs and administrator authorization.
func NewRouter(config *config.Config) (*gin.Engine, error) {
	i18n.InitLocalizersFromEmbedFile()
	r := gin.New()
	r.Use(middleware.ModifyAcceptLanguageMiddleware())
	middleware.SetInfraMiddleware(r, config, instrumentation.User)
	needAPIKey := middleware.NeedAPIKey(config)
	//add router for golang pprof
	debugGroup := r.Group("/debug", needAPIKey)
	pprof.RouteRegister(debugGroup, "pprof")

	registerDeprecatedUserRoutes(r.Group("/api/v1"))
	r.Use(middleware.Authenticator(config))

	userHandler, err := handler.NewUserHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating user handler:%w", err)
	}
	acHandler, err := handler.NewAccessTokenHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating token handler:%w", err)
	}
	orgHandler, err := handler.NewOrganizationHandler(config, config.IsHierarchicalOrganization())
	if err != nil {
		return nil, fmt.Errorf("error creating user controller:%w", err)
	}
	// The member handler is also used by the service-to-service role query
	// endpoint, which remains available when public legacy membership APIs are
	// disabled in hierarchy mode.
	memberCtrl, err := handler.NewMemberHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating user controller:%w", err)
	}
	//namespace
	nsCtrl, err := handler.NewNamespaceHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating namespace controller:%w", err)
	}

	apiV1Group := r.Group("/api/v1")
	jwtGroup := apiV1Group.Group("/jwt")
	userGroup := apiV1Group.Group("/user")
	tokenGroup := apiV1Group.Group("/token")
	adminGroup := apiV1Group.Group("/admin")
	internalGroup := apiV1Group.Group("/internal", needAPIKey)
	internalUserGroup := internalGroup.Group("/user")
	internalOrganizationGroup := internalGroup.Group("/organization")

	jwtHandler, err := handler.NewJWTHandler(config)
	if err != nil {
		return nil, fmt.Errorf("error creating jwt handler:%w", err)
	}

	//don't need login
	{
		//casdoor
		apiV1Group.GET("/callback/casdoor", userHandler.Casdoor)
		//portico
		apiV1Group.GET("/signin/portico", userHandler.PorticoSignin)
		apiV1Group.GET("/callback/portico", userHandler.Portico)
		//user
		userGroup.GET("/:username", userHandler.Get)
		// find user by uuids
		apiV1Group.GET("/users/by-uuids", userHandler.FindByUUIDs)
		// user's organizations
		// Deprecated: remove this route after all clients migrate away from the user organization list API.
		userGroup.GET("/:username/organizations", orgHandler.ListUserOrgs)
		// org and members
		apiV1Group.GET("/organizations", orgHandler.Index)
		apiV1Group.GET("/organization/:namespace", orgHandler.Get)
		apiV1Group.GET("/organization/uuid/:uuid", orgHandler.GetByUUID)
		if !config.IsHierarchicalOrganization() {
			apiV1Group.GET("/organization/:namespace/members", memberCtrl.OrgMembers)
		}
	}

	//internal only
	{
		//organization
		//namespace
		apiV1Group.GET("/namespace/:path", needAPIKey, nsCtrl.GetInfo)
		apiV1Group.GET("/namespace/uuid/:uuid", needAPIKey, nsCtrl.GetInfoByUUID)
		internalGroup.GET("/namespace/uuid/:uuid/notification-recipients", nsCtrl.GetNotificationRecipients)
		//jwt
		jwtGroup.POST("/token", needAPIKey, jwtHandler.Create)
		jwtGroup.GET("/:token", needAPIKey, jwtHandler.Verify)
		// check token info
		tokenGroup.GET("/:token_value", acHandler.Get)
		tokenGroup.GET("/:token_value/quotas", acHandler.GetAPIKeyQuotas)
		userGroup.GET("/user_uuids", needAPIKey, userHandler.GetUserUUIDs)
		userGroup.GET("/admin_uuids", needAPIKey, userHandler.GetAdminUserUUIDs)
		userGroup.GET("/admin_emails", needAPIKey, userHandler.GetAdminEmails)

		internalUserGroup.GET("/emails", userHandler.GetEmailsInternal)
		// Role queries are internal facts used by other services for authorization.
		// Public legacy membership mutations remain edition/config gated below.
		internalOrganizationGroup.GET("/:namespace/members/:username", memberCtrl.GetMemberRole)
		internalOrganizationGroup.GET("/uuid/:uuid/members/:username", memberCtrl.GetMemberRoleByUUID)
		// The model playground proxy resolves the builtin AI Gateway key
		// server-side; the raw key must never be reachable from a browser.
		internalGroup.GET("/playground/builtin-key", acHandler.GetPlaygroundBuiltinKey)
	}

	middlewareCollection := middleware.MiddlewareCollection{}
	middlewareCollection.Auth.NeedAPIKey = needAPIKey
	middlewareCollection.Auth.NeedLogin = mustLogin()
	middlewareCollection.Auth.PlatformAdmin = middleware.NewPlatformAdmin()
	verificationEnabled := config.RealNameVerificationEnabled()
	createAdminUserRoutes(apiV1Group, middlewareCollection, userHandler, verificationEnabled)
	createAdminCommonUserRoutes(apiV1Group, middlewareCollection, userHandler)
	createAdminCommonJWTRoutes(apiV1Group, middlewareCollection, jwtHandler)
	createAdminOrganizationVerificationRoutes(apiV1Group, middlewareCollection, orgHandler)
	createAdminOrganizationQueryRoutes(apiV1Group, middlewareCollection, orgHandler)
	createAdminBillingOrganizationRoutes(apiV1Group, middlewareCollection, orgHandler)
	if err := extendRoutes(apiV1Group, middlewareCollection, config, userHandler); err != nil {
		return nil, fmt.Errorf("error extending routes:%w", err)
	}
	apiV1Group.GET("/namespaces/mine/writable", mustLogin(), orgHandler.ListCurrentUserWritableNamespaces)
	createAdminNamespaceLookupRoute(adminGroup, middlewareCollection, nsCtrl.GetInfoByUUIDs)

	apiV1Group.Use(mustLogin())
	userMatch := userMatch("username")
	// The ordinary organization UI checks the caller's direct role in either mode.
	apiV1Group.GET("/organization/uuid/:uuid/members/:username", userMatch, memberCtrl.GetMemberRoleByUUID)

	// routers for users
	{
		// userGroup.POST("", userHandler.Create)
		addUserUpdateRoutes(userGroup, userHandler.Update, acHandler.EditPersonalAccessToken)
		//TODO:
		// userGroup.DELETE("/:username", userMatch, userHandler.Delete)
		// get user's all tokens
		userGroup.GET("/:username/tokens", userMatch, acHandler.GetUserTokens)
		userGroup.GET("/:username/tokens/display", userMatch, acHandler.GetUserTokensDisplay)
		userGroup.GET("/:username/tokens/first", userMatch, acHandler.GetOrCreateFirstAvaiTokens)
		// Personal access token management shares the account-owner gate.
		personalTokens := userGroup.Group("/:username/access-tokens", userMatch)
		personalTokens.GET("", acHandler.ListPersonalAccessTokens)
		personalTokens.POST("", acHandler.CreatePersonalAccessToken)
		personalTokens.PATCH("/:token_id/status", acHandler.SetPersonalAccessTokenStatus)
		personalTokens.POST("/:token_id/refresh", acHandler.RefreshPersonalAccessToken)
		personalTokens.DELETE("/:token_id", acHandler.DeletePersonalAccessToken)
		// get user list
		apiV1Group.GET("/users", mustLogin(), userHandler.Index)
	}
	createUserVerificationRoutes(userGroup, middlewareCollection.Auth.NeedLogin, userHandler, verificationEnabled)
	// Legacy organization mutations and membership APIs are unavailable in hierarchy mode.
	if !config.IsHierarchicalOrganization() {
		addDirectOrganizationMemberRoute(apiV1Group, memberCtrl.ListDirectMembers)
		apiV1Group.POST("/organizations", orgHandler.Create)
		createAdminOrganizationCreateRoute(apiV1Group, middlewareCollection, orgHandler.Create)
		apiV1Group.PUT("/organization/:namespace", orgHandler.Update)
		apiV1Group.DELETE("/organization/:namespace", orgHandler.Delete)
		apiV1Group.GET("/organization/:namespace/members/:username", userMatch, memberCtrl.GetMemberRole)
		apiV1Group.POST("/organization/:namespace/members", memberCtrl.Create)
		apiV1Group.PUT("/organization/:namespace/members/:username", memberCtrl.Update)
		apiV1Group.DELETE("/organization/:namespace/members/:username", memberCtrl.Delete)
	}
	// routers for organization verify
	{
		apiV1Group.POST("/organization/verify", mustLogin(), orgHandler.CreateVerify)
		apiV1Group.GET("/organization/verify/:namespace", orgHandler.GetVerify)
	}
	keysGroup := apiV1Group.Group("/namespaces")
	// routers for API keys
	{
		keysGroup.POST("/:uuid/apikeys", mustLogin(), acHandler.CreateAPIKey)
		keysGroup.GET("/:uuid/apikeys/builtin", mustLogin(), acHandler.GetBuiltinKeys)
		keysGroup.GET("/:uuid/apikeys/builtin/display", mustLogin(), acHandler.GetBuiltinKeysDisplay)
		keysGroup.PUT("/:uuid/apikeys/builtin/refresh", mustLogin(), acHandler.RefreshBuiltinKey)
		keysGroup.GET("/:uuid/apikeys", mustLogin(), acHandler.GetAPIKeys)
		keysGroup.PUT("/:uuid/apikeys/:id", mustLogin(), acHandler.UpdateAPIKey)
		keysGroup.PUT("/:uuid/apikeys/:id/status", mustLogin(), acHandler.UpdateAPIKeyStatus)
		keysGroup.DELETE("/:uuid/apikeys/:id", mustLogin(), acHandler.DeleteAPIKey)
	}
	// routers for access tokens and API keys
	{
		tokenGroup.POST("/:app/:token_name", acHandler.CreateAppToken)
		tokenGroup.PUT("/:app/:token_name", acHandler.Refresh)
		tokenGroup.DELETE("/:app/:token_name", acHandler.DeleteAppToken)
	}

	{
		userGroup.POST("/email-verification-code/:email", mustLogin(), userHandler.GenerateVerificationCodeAndSendEmail)
	}

	{
		userGroup.POST("/tags", mustLogin(), userHandler.ResetUserTags)
	}

	return r, nil
}

// registerDeprecatedUserRoutes serves retired endpoints before authentication.
// @Summary    Retired public user email list
// @Tags       User
// @Deprecated
// @Failure    410 "Gone"
// @Router     /user/emails [get]
func registerDeprecatedUserRoutes(api *gin.RouterGroup) {
	api.GET("/user/emails", middleware.DeprecatedRoute)
}

// createUserVerificationRoutes exposes personal submission and status when verification is enabled.
func createUserVerificationRoutes(group *gin.RouterGroup, login gin.HandlerFunc, users *handler.UserHandler, enabled bool) {
	if enabled {
		group.POST("/verify", login, users.CreateVerify)
		group.GET("/verify/:id", login, users.GetVerify)
	}
}

// addUserUpdateRoutes shares the PUT wildcard required by Gin. The first segment
// is a user ID for profile updates and a username for personal token edits.
func addUserUpdateRoutes(group *gin.RouterGroup, updateUser, editToken gin.HandlerFunc) {
	group.PUT("/:id", mustLogin(), updateUser)
	group.PUT("/:id/access-tokens/:token_id", userMatch("id"), editToken)
}

// userMatch checks that the user identified by the route owns the request.
func userMatch(parameter string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		currentUser := httpbase.GetCurrentUser(ctx)
		if currentUser == "" {
			httpbase.UnauthorizedError(ctx, errorx.ErrUserNotFound)
			ctx.Abort()
			return
		}

		userName := ctx.Param(parameter)
		if userName != currentUser {
			httpbase.UnauthorizedError(ctx, errorx.ErrUserNotMatch)
			slog.ErrorContext(ctx.Request.Context(), "user not match, try to query user account not owned", "currentUser", currentUser, "userName", userName)
			ctx.Abort()
			return
		}
	}
}

func mustLogin() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		currentUser := httpbase.GetCurrentUser(ctx)
		if currentUser == "" {
			httpbase.UnauthorizedError(ctx, errorx.ErrUserNotFound)
			ctx.Abort()
			return
		}
	}
}
