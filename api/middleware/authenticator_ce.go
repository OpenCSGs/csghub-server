//go:build !saas && !ee

package middleware

import (
	"context"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// gitJWTUserQueryOptions keeps CE Git JWT lookups free of administrator permission preloading.
func gitJWTUserQueryOptions(_ bool) []types.UserQueryOption {
	return nil
}

// checkGitAdminSessionIdle keeps administrator idle timeouts disabled in CE.
func checkGitAdminSessionIdle(_ context.Context, _ *config.Config, _ cache.RedisClient, _ *database.User, _ string) error {
	return nil
}

// isValidOAuthToken always returns false because OAuth token exchange is not supported in CE.
func isValidOAuthToken(_ *gin.Context, _ rpc.UserSvcClient, _ string) (bool, error) {
	return false, nil
}

// authenticateAgentJWT rejects external Agent JWTs in CE because Agent IDP is an EE/SaaS feature.
func authenticateAgentJWT(_ *gin.Context, _ *config.Config, _ authenticatorDependencies, _ string) (bool, error) {
	return false, errorx.ErrInvalidAuthHeader
}

// NeedPhoneVerified falls back to the default login requirement in CE.
func NeedPhoneVerified(config *config.Config) gin.HandlerFunc {
	return MustLogin()
}

// NeedEmailVerified falls back to the default login requirement in CE.
func NeedEmailVerified(config *config.Config) gin.HandlerFunc {
	return MustLogin()
}

// MustUserOrgApiKey validates the auth context for CE requests.
func MustUserOrgApiKey(config *config.Config) gin.HandlerFunc {
	return mustUserOrgApiKey(config)
}

// MirrorTokenAccountCheck preserves CE sync proxy authorization without account restrictions.
func MirrorTokenAccountCheck() gin.HandlerFunc {
	return func(c *gin.Context) { c.Next() }
}

// continueUserSession resolves the latest CE username through the user service.
func continueUserSession(c *gin.Context, _ *config.Config, deps authenticatorDependencies) bool {
	if !resolveJWTUser(c, deps.users) {
		httpbase.UnauthorizedError(c, errorx.ErrInvalidJWT)
		c.Abort()
		return false
	}
	return true
}

// continueOAuthSession resolves the latest CE username through the user service for OAuth tokens.
func continueOAuthSession(c *gin.Context, _ *config.Config, deps authenticatorDependencies) bool {
	if !resolveJWTUser(c, deps.users) {
		c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
		httpbase.UnauthorizedError(c, errorx.ErrInvalidAuthHeader)
		c.Abort()
		return false
	}
	return true
}
