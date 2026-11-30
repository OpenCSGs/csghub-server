//go:build !saas && !ee

package middleware

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
)

// checkAccountIdentity preserves CE authentication without querying account restrictions.
func checkAccountIdentity(_ *gin.Context, _ database.UserStore, _ string) error {
	return nil
}

// checkGitUserLookupError preserves anonymous Git access after lookup errors in CE.
func checkGitUserLookupError(ctx context.Context, err error) error {
	slog.InfoContext(ctx, "failed to find user by git access token", slog.Any("error", err))
	return nil
}

// checkGitUserAccount leaves Git account restrictions disabled in CE.
func checkGitUserAccount(_ *database.User) error {
	return nil
}

// isValidOAuthToken always returns false because OAuth token exchange is not supported in CE.
func isValidOAuthToken(_ *gin.Context, _ rpc.UserSvcClient, _ string) (bool, error) {
	return false, nil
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
	return func(ctx *gin.Context) {
		authType := httpbase.GetAuthType(ctx)
		apikey := httpbase.GetAccessToken(ctx)
		tokenName := httpbase.GetCurrentTokenName(ctx)
		currentNamespaceUUID := httpbase.GetCurrentNamespaceUUID(ctx)
		if len(currentNamespaceUUID) < 1 {
			currentNamespaceUUID = httpbase.GetCurrentUserUUID(ctx)
			httpbase.SetCurrentNamespaceUUID(ctx, currentNamespaceUUID)
		}
		if authType != httpbase.AuthTypeUserOrgApiKey {
			slog.ErrorContext(ctx.Request.Context(), "invalid auth type", slog.Any("authType", authType), slog.Any("nsuuid", currentNamespaceUUID), slog.String("tokenName", tokenName))
			httpbase.UnauthorizedError(ctx, fmt.Errorf("token %s invalid auth type", tokenName))
			ctx.Abort()
			return
		}
		if len(currentNamespaceUUID) < 1 || len(apikey) < 1 {
			slog.ErrorContext(ctx.Request.Context(), "invalid token",
				slog.Any("nsuuid", currentNamespaceUUID), slog.String("tokenName", tokenName))
			httpbase.UnauthorizedError(ctx, fmt.Errorf("token %s invalid", tokenName))
			ctx.Abort()
			return
		}
		ctx.Next()
	}
}

// MirrorTokenAccountCheck preserves CE sync proxy authorization without account restrictions.
func MirrorTokenAccountCheck() gin.HandlerFunc {
	return func(c *gin.Context) { c.Next() }
}

// continueUserSession resolves the latest CE username through the user service.
func continueUserSession(c *gin.Context, client rpc.UserSvcClient) {
	if !resolveJWTUser(c, client) {
		httpbase.UnauthorizedError(c, errorx.ErrInvalidJWT)
		c.Abort()
		return
	}
	c.Next()
}
