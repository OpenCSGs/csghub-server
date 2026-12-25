package middleware

import (
	"log/slog"
	"slices"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// isAgentCredentialAuthType reports whether authType is an agent credential that must never receive administrator access.
func isAgentCredentialAuthType(authType httpbase.AuthType) bool {
	switch authType {
	case httpbase.AuthTypeAgentJwt, httpbase.AuthTypeCustomUIAgentJwt, httpbase.AuthTypeAgentAccessToken:
		return true
	default:
		return false
	}
}

// OptionalPlatformAdmin marks platform administrators in the request context
// without rejecting other callers. Owner-facing routes use it when a component
// needs an administrator path for platform-managed resources, such as reading a
// serverless deployment detail, while ordinary users keep owner-based access.
// Callers pass the specific module permission the route represents; CE maps it
// to its global administrator policy exactly as PlatformAdmin does.
func OptionalPlatformAdmin() func(...types.AdminPermission) gin.HandlerFunc {
	return optionalPlatformAdmin(database.NewAdminRoleStore())
}

// optionalPlatformAdmin injects the permission store for tests.
func optionalPlatformAdmin(store database.AdminRoleStore) func(...types.AdminPermission) gin.HandlerFunc {
	return func(permissions ...types.AdminPermission) gin.HandlerFunc {
		permissions = slices.Clone(permissions)
		permissionErr := types.ValidateAdminPermissions(permissions...)
		if permissionErr != nil || len(permissions) == 0 || slices.Contains(permissions, types.AdminPermissionAny) {
			// Empty, invalid, or membership-only requirements must never mark a
			// caller as an administrator; the route falls back to its ordinary
			// access check. AdminPermissionAny preserves business authorization
			// and does not grant it, matching PlatformAdmin.
			return func(ctx *gin.Context) { ctx.Next() }
		}
		lookupPermissions := config.PlatformAdminPermissions(permissions)
		return func(ctx *gin.Context) {
			username := httpbase.GetCurrentUser(ctx)
			if username == "" {
				ctx.Next()
				return
			}
			if isAdminDisallowedAuthType(httpbase.GetAuthType(ctx)) {
				ctx.Next()
				return
			}
			allowed, err := store.HasPermission(ctx.Request.Context(), username, lookupPermissions...)
			if err != nil {
				slog.ErrorContext(ctx.Request.Context(), "failed to check optional admin permission", "error", err)
				ctx.Next()
				return
			}
			if allowed {
				ctx.Request = ctx.Request.WithContext(types.WithAdminAuthorization(ctx.Request.Context()))
			}
			ctx.Next()
		}
	}
}

// NewPlatformAdmin creates a gate factory using the edition's administrator policy.
// CE requires the global wildcard grant; EE and SaaS accept any requested permission.
// AdminPermissionAny preserves business authorization in every edition.
func NewPlatformAdmin() func(...types.AdminPermission) gin.HandlerFunc {
	return newPlatformAdmin(database.NewAdminRoleStore())
}

// newPlatformAdmin constructs the gate factory with an injectable permission store.
func newPlatformAdmin(store database.AdminRoleStore) func(...types.AdminPermission) gin.HandlerFunc {
	return func(permissions ...types.AdminPermission) gin.HandlerFunc {
		permissions = slices.Clone(permissions)
		permissionErr := types.ValidateAdminPermissions(permissions...)
		lookupPermissions := config.PlatformAdminPermissions(permissions)
		return func(ctx *gin.Context) {
			// Authenticator sets the current user for every supported credential type.
			username := httpbase.GetCurrentUser(ctx)
			if username == "" {
				httpbase.UnauthorizedError(ctx, errorx.ErrUnauthorized)
				ctx.Abort()
				return
			}
			if isAdminDisallowedAuthType(httpbase.GetAuthType(ctx)) {
				httpbase.ForbiddenError(ctx, errorx.ErrForbidden)
				ctx.Abort()
				return
			}

			// An empty permission list must never authorize an administrator request.
			if len(permissions) == 0 {
				httpbase.ForbiddenError(ctx, errorx.ErrForbidden)
				ctx.Abort()
				return
			}

			var allowed bool
			err := permissionErr
			if err == nil {
				allowed, err = store.HasPermission(ctx.Request.Context(), username, lookupPermissions...)
			}
			if err != nil {
				slog.ErrorContext(ctx.Request.Context(), "failed to check admin permission", "permissions", permissions, "error", err)
				httpbase.ServerError(ctx, errorx.ErrInternalServerError)
				ctx.Abort()
				return
			}
			if !allowed {
				httpbase.ForbiddenError(ctx, errorx.ErrForbidden)
				ctx.Abort()
				return
			}

			// Any preserves business authorization even when CE requires a global grant.
			// Only explicit module or global requirements permit a business-permission bypass.
			if !slices.Contains(permissions, types.AdminPermissionAny) {
				ctx.Request = ctx.Request.WithContext(types.WithAdminAuthorization(ctx.Request.Context()))
			}
			ctx.Next()
		}
	}
}

func isAdminDisallowedAuthType(authType httpbase.AuthType) bool {
	return isAgentCredentialAuthType(authType) || authType == httpbase.AuthTypeOAuthAccessToken
}
