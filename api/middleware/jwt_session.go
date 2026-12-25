package middleware

import (
	"context"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const (
	jwtIssuedAtKey   = "jwt_issued_at"
	jwtExpiryKey     = "jwt_expires_at"
	jwtDigestKey     = "jwt_digest"
	agentAuthTimeKey = "agent_token_auth_time"
)

func issuedAtUnix(at *jwt.NumericDate) int64 {
	if at == nil {
		return 0
	}
	return at.Unix()
}

const accountStatusCheckedUUIDKey = "accountStatusCheckedUUID"

// checkAccountIdentity reuses successful account checks only for the same UUID within this request.
func checkAccountIdentity(c *gin.Context, users database.UserStore, uuid string) error {
	if uuid != "" && c.GetString(accountStatusCheckedUUIDKey) == uuid {
		return nil
	}
	if err := users.CheckAccountIdentity(c.Request.Context(), uuid); err != nil {
		return err
	}
	c.Set(accountStatusCheckedUUIDKey, uuid)
	return nil
}

type agentTokenIdentityChecker interface {
	CheckAgentTokenIdentity(ctx context.Context, uuid string, issuedAt int64) (string, error)
}

func checkAuthenticatedIdentity(c *gin.Context, users database.UserStore, authType httpbase.AuthType) error {
	uuid := httpbase.GetCurrentUserUUID(c)
	if authType == httpbase.AuthTypeAgentAccessToken {
		if checker, ok := users.(agentTokenIdentityChecker); ok {
			username, err := checker.CheckAgentTokenIdentity(c.Request.Context(), uuid, c.GetInt64(agentAuthTimeKey))
			if err != nil {
				return err
			}
			if username != "" {
				httpbase.SetCurrentUser(c, username)
			}
			return nil
		}
		return users.CheckTokenIdentity(c.Request.Context(), uuid, c.GetInt64(agentAuthTimeKey))
	}
	if authType == httpbase.AuthTypeJwt || authType == httpbase.AuthTypeCustomUIAgentJwt || authType == httpbase.AuthTypeOAuthAccessToken {
		return users.CheckTokenIdentity(c.Request.Context(), uuid, c.GetInt64(jwtIssuedAtKey))
	}
	return checkAccountIdentity(c, users, uuid)
}

// Save the source metadata only. The raw bearer token never becomes a cookie.
func saveJWTSession(c *gin.Context, users database.UserStore, claims *types.JWTClaims, token string) error {
	if err := users.CheckTokenIdentity(c.Request.Context(), claims.UUID, claims.IssuedAtUnix()); err != nil {
		return err
	}
	session := sessions.Default(c)
	session.Set(httpbase.CurrentUserCtxVar, claims.CurrentUser)
	session.Set(httpbase.CurrentUserUUIDCtxVar, claims.UUID)
	session.Set(httpbase.CurrentJWTSessionIDCtxVar, claims.ID)
	session.Set(jwtIssuedAtKey, claims.IssuedAtUnix())
	session.Set(jwtExpiryKey, claims.ExpiresAt.Unix())
	session.Set(jwtDigestKey, cache.JWTDigest(token))
	return session.Save()
}

// Restore only signed sessions with verifiable provenance and a live source.
func loadBrowserSession(c *gin.Context, rc cache.RedisClient) (bool, error) {
	if value, ok := c.Get(sessions.DefaultKey); !ok || value == nil {
		return false, nil
	}
	session := sessions.Default(c)
	name := session.Get(httpbase.CurrentUserCtxVar)
	if name == nil || name == "" {
		return false, nil
	}
	username, _ := name.(string)
	uuid, _ := session.Get(httpbase.CurrentUserUUIDCtxVar).(string)
	issuedAt, hasIssuedAt := session.Get(jwtIssuedAtKey).(int64)
	expiry, _ := session.Get(jwtExpiryKey).(int64)
	digest, _ := session.Get(jwtDigestKey).(string)
	if username == "" || uuid == "" || !hasIssuedAt || expiry <= time.Now().Unix() || digest == "" {
		return false, errorx.ErrInvalidAuthHeader
	}
	if err := cache.CheckJWTSession(c.Request.Context(), rc, digest); err != nil {
		return false, err
	}
	c.Set(jwtIssuedAtKey, issuedAt)
	httpbase.SetCurrentUser(c, username)
	httpbase.SetCurrentUserUUID(c, uuid)
	if sessionID, ok := session.Get(httpbase.CurrentJWTSessionIDCtxVar).(string); ok && sessionID != "" {
		httpbase.SetCurrentJWTSessionID(c, sessionID)
	}
	httpbase.SetAuthType(c, httpbase.AuthTypeJwt)
	return true, nil
}

// AuthSession restores a browser session in a standalone middleware chain.
func AuthSession(cfgs ...*config.Config) gin.HandlerFunc {
	return AuthSessionWithRevocationStore(firstConfig(cfgs), NewJWTRevocationStore(firstConfig(cfgs)))
}

// AuthSessionWithRevocationStore shares the router's Redis connection pool.
func AuthSessionWithRevocationStore(cfg *config.Config, store *JWTRevocationStore) gin.HandlerFunc {
	return restoreSession(database.NewUserStore(), cfg, store.RedisClient())
}

func restoreSession(users database.UserStore, cfg *config.Config, rc cache.RedisClient) gin.HandlerFunc {
	return func(c *gin.Context) {
		if httpbase.GetCurrentUser(c) == "" {
			matched, err := loadBrowserSession(c, rc)
			if err != nil {
				abortAuthentication(c, err)
				return
			}
			if matched {
				if err := checkAuthenticatedIdentity(c, users, httpbase.AuthTypeJwt); err != nil {
					abortAuthentication(c, err)
					return
				}
				if !enforceMultiSyncReadOnly(c, cfg, false) {
					return
				}
			}
		}
		c.Next()
	}
}
