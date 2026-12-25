//go:build !ee && !saas

package router

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/user/handler"
)

// addDirectOrganizationMemberRoute leaves member binding search unavailable in CE.
func addDirectOrganizationMemberRoute(_ *gin.RouterGroup, _ gin.HandlerFunc) {}

func extendRoutes(_ *gin.Engine, api *gin.RouterGroup, _ middleware.MiddlewareCollection, _ *config.Config, h *handler.UserHandler) error {
	api.DELETE("/user/:username/close_account", h.CloseAccount)
	return nil
}

// createAdminBillingOrganizationRoutes leaves billing organization selectors unavailable in this edition.
func createAdminBillingOrganizationRoutes(_ *gin.RouterGroup, _ middleware.MiddlewareCollection, _ *handler.OrganizationHandler) {
}

// createAdminAccountStatusRoutes leaves account restrictions unavailable in CE.
func createAdminAccountStatusRoutes(_ *gin.RouterGroup, _ middleware.MiddlewareCollection, _ *handler.UserHandler) {
}
