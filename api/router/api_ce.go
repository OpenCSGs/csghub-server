//go:build !ee && !saas

package router

import (
	"fmt"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/middleware"
	bldmq "opencsg.com/csghub-server/builder/mq"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

// registerEditionDeprecatedRoutes leaves the shared retirement list unchanged in CE.
func registerEditionDeprecatedRoutes(_ *gin.RouterGroup) {}

func addBatchMirrorRoutes(_ *gin.RouterGroup, _ *handler.MirrorHandler) {}

func useAdvancedMiddleware(r *gin.Engine, config *config.Config) {}

// addOrganizationKeyMemberRoutes leaves member binding lookup unavailable in CE.
func addOrganizationKeyMemberRoutes(_ *gin.RouterGroup, _ middleware.MiddlewareCollection, _ *handler.InternalServiceProxyHandler) {
}

// addOrgRoutes registers edition-specific hierarchy organization routes.
func addOrgRoutes(_ *gin.RouterGroup, _ middleware.MiddlewareCollection, _ *config.Config) error {
	return nil
}

// addInstanceShareRoutes keeps private instance sharing unavailable in CE.
func addInstanceShareRoutes(_ *gin.RouterGroup, _ middleware.MiddlewareCollection, _ *config.Config) error {
	return nil
}

func createAdvancedRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, config *config.Config, mqFactory bldmq.MessageQueueFactory) error {
	repoHandler, err := handler.NewRepoHandler(config)
	if err != nil {
		return fmt.Errorf("failed to create repo handler: %w", err)
	}
	createRepoRoutes(apiGroup, middlewareCollection, repoHandler)

	return nil
}

func createExtendedUserRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, userProxyHandler *handler.InternalServiceProxyHandler) {
}

func validateAgentIDPConfig(_ *config.Config) error {
	return nil
}

func registerAgentIDPWellKnownProxyRoutes(_ *gin.Engine, _ middleware.MiddlewareCollection, _ *handler.InternalServiceProxyHandler) {
}

func createXnetRoutes(_ *gin.Engine, _ middleware.MiddlewareCollection, _ *config.Config) error {
	return nil
}

// createCSGRelayRoutes leaves the CSGRelay proxy disabled in CE.
func createCSGRelayRoutes(_ *gin.RouterGroup, _ middleware.MiddlewareCollection, _ *config.Config) error {
	return nil
}

// createComputingRoutes leaves advanced compute administration disabled in CE.
func createComputingRoutes(_ *gin.RouterGroup, _ middleware.MiddlewareCollection, _ *handler.ClusterHandler) error {
	return nil
}

func createRepoRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, repoHandler *handler.RepoHandler) {
	modelsGroup := apiGroup.Group("/models")
	modelsGroup.Use(middleware.RepoType(types.ModelRepo), middlewareCollection.Repo.RepoExists)
	modelsGroup.POST("/:namespace/:name/mirror_from_saas", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaas)
	modelsGroup.GET("/:namespace/:name/mirror_from_saas/status", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaasStatus)

	datasetsGroup := apiGroup.Group("/datasets")
	datasetsGroup.Use(middleware.RepoType(types.DatasetRepo), middlewareCollection.Repo.RepoExists)
	datasetsGroup.POST("/:namespace/:name/mirror_from_saas", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaas)
	datasetsGroup.GET("/:namespace/:name/mirror_from_saas/status", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaasStatus)

	codesGroup := apiGroup.Group("/codes")
	codesGroup.Use(middleware.RepoType(types.CodeRepo), middlewareCollection.Repo.RepoExists)
	codesGroup.POST("/:namespace/:name/mirror_from_saas", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaas)
	codesGroup.GET("/:namespace/:name/mirror_from_saas/status", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaasStatus)

	spacesGroup := apiGroup.Group("/spaces")
	spacesGroup.Use(middleware.RepoType(types.SpaceRepo), middlewareCollection.Repo.RepoExists)
	spacesGroup.POST("/:namespace/:name/mirror_from_saas", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaas)
	spacesGroup.GET("/:namespace/:name/mirror_from_saas/status", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaasStatus)

	promptGroup := apiGroup.Group("/prompts")
	promptGroup.Use(middleware.RepoType(types.PromptRepo), middlewareCollection.Repo.RepoExists)
	promptGroup.POST("/:namespace/:name/mirror_from_saas", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaas)
	promptGroup.GET("/:namespace/:name/mirror_from_saas/status", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaasStatus)

	mcpGroup := apiGroup.Group("/mcps")
	mcpGroup.Use(middleware.RepoType(types.MCPServerRepo), middlewareCollection.Repo.RepoExists)
	mcpGroup.POST("/:namespace/:name/mirror_from_saas", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaas)
	mcpGroup.GET("/:namespace/:name/mirror_from_saas/status", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaasStatus)

	skillGroup := apiGroup.Group("/skills")
	skillGroup.Use(middleware.RepoType(types.SkillRepo), middlewareCollection.Repo.RepoExists)
	skillGroup.POST("/:namespace/:name/mirror_from_saas", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaas)
	skillGroup.GET("/:namespace/:name/mirror_from_saas/status", middlewareCollection.Auth.NeedLogin, repoHandler.MirrorFromSaasStatus)
}

func createAccountClosureRoutes(apiGroup *gin.RouterGroup, middlewareCollection middleware.MiddlewareCollection, userProxyHandler *handler.InternalServiceProxyHandler) {
	apiGroup.DELETE("/user/:username/close_account", middlewareCollection.Auth.NeedLogin, userProxyHandler.Proxy)
}
