package middleware

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const (
	jwtBlacklistKey = "jwt_blacklist"
)

// delegatedAuthPathPrefixes contains handler-owned authentication routes.
// Entries ending in / match a path prefix; all other entries require an exact match.
var delegatedAuthPathPrefixes = []string{
	"/api/v1/agent/credentials/runtime/",
	"/api/v1/oauth/exchange",
}

// BuildJwtSession exchanges a verified query JWT for a browser session using the configured user store.
func BuildJwtSession(jwtSignKey string) gin.HandlerFunc {
	return buildJwtSession(jwtSignKey, database.NewUserStore())
}

// buildJwtSession binds the injected user store before handling any JWT exchange requests.
func buildJwtSession(jwtSignKey string, users database.UserStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := c.Query("jwt")
		// If no JWT provided, continue with the next middleware
		if token == "" {
			c.Next()
			return
		}
		claims, err := parseJWTToken(jwtSignKey, token)
		if err != nil {
			slog.Debug("fail to parse jwt token", slog.Any("error", err))
			httpbase.UnauthorizedError(c, errorx.InvalidAuthHeader(err, nil))
			c.Abort()
			return
		}

		if err := checkAccountIdentity(c, users, claims.UUID); err != nil {
			abortAuthentication(c, err)
			return
		}

		sessions.Default(c).Set(httpbase.CurrentUserCtxVar, claims.CurrentUser)
		sessions.Default(c).Set(httpbase.CurrentUserUUIDCtxVar, claims.UUID)
		err = sessions.Default(c).Save()
		if err != nil {
			slog.ErrorContext(c.Request.Context(), "fail to save session", slog.Any("error", err))
			httpbase.UnauthorizedError(c, errorx.InvalidAuthHeader(err, nil))
			c.Abort()
			return
		}

		c.Next()
	}
}

// AuthSession restores session identity using the edition's account authorization policy.
func AuthSession() gin.HandlerFunc {
	return authSession(database.NewUserStore())
}

// authSession binds the injected user store before restoring browser session identities.
func authSession(users database.UserStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		session := sessions.Default(c)
		userName := session.Get(httpbase.CurrentUserCtxVar)
		uuid := session.Get(httpbase.CurrentUserUUIDCtxVar)
		if userName != nil && httpbase.GetCurrentUser(c) == "" {
			name, ok := userName.(string)
			if !ok {
				abortAuthentication(c, errorx.ErrInvalidAuthHeader)
				return
			}
			userUUID, _ := uuid.(string)
			if err := checkAccountIdentity(c, users, userUUID); err != nil {
				abortAuthentication(c, err)
				return
			}
			httpbase.SetAuthType(c, httpbase.AuthTypeJwt)
			httpbase.SetCurrentUser(c, name)
			httpbase.SetCurrentUserUUID(c, userUUID)
		}

		c.Next()
	}
}

// authenticatorOptions controls which credential types a route accepts.
type authenticatorOptions struct {
	allowInferenceKey bool
}

// AuthenticatorOption configures optional authentication behavior for a route group.
type AuthenticatorOption func(*authenticatorOptions)

// WithAPIKey enables user/organization inference API keys in addition to ordinary credentials.
// Inference operations must additionally use MustUserOrgApiKey; model discovery permits other identities.
func WithAPIKey(options *authenticatorOptions) {
	options.allowInferenceKey = true
}

// Authenticator verifies ordinary credentials; inference API keys require an explicit WithAPIKey option.
func Authenticator(config *config.Config, authOpts ...AuthenticatorOption) gin.HandlerFunc {
	return NewAuthenticator(config)(authOpts...)
}

// NewAuthenticator initializes shared clients once and returns a middleware builder.
// Each middleware receives independent options; enabling API keys never changes another middleware.
func NewAuthenticator(config *config.Config) func(...AuthenticatorOption) gin.HandlerFunc {
	return NewAuthenticatorWithUserServiceTimeout(config, 0)
}

// NewAuthenticatorWithUserServiceTimeout bounds calls to the user service.
func NewAuthenticatorWithUserServiceTimeout(config *config.Config, timeout time.Duration) func(...AuthenticatorOption) gin.HandlerFunc {
	svcAddr := fmt.Sprintf("%s:%d", config.User.Host, config.User.Port)
	userSvcClient := rpc.NewUserSvcHttpClientWithTimeout(svcAddr, timeout, rpc.AuthWithApiKey(config.APIToken))

	redisClient, err := cache.NewCache(context.Background(), cache.RedisConfig{
		Addr:     config.Redis.Endpoint,
		Username: config.Redis.User,
		Password: config.Redis.Password,
	})
	if err != nil {
		slog.Error("failed to initialize redis client in authenticator", slog.Any("error", err))
	}

	deps := authenticatorDependencies{
		users: userSvcClient, redis: redisClient, userStore: database.NewUserStore(),
	}
	return func(authOpts ...AuthenticatorOption) gin.HandlerFunc {
		var options authenticatorOptions
		for _, opt := range authOpts {
			opt(&options)
		}
		// Copy the dependency container so route options never mutate shared state.
		handlerDeps := deps
		handlerDeps.allowInferenceKey = options.allowInferenceKey
		return newAuthenticator(config, handlerDeps)
	}
}

// authenticatorDependencies keeps credential verification and account lookup independently testable.
type authenticatorDependencies struct {
	users     rpc.UserSvcClient
	redis     cache.RedisClient
	userStore database.UserStore
	// allowInferenceKey is enabled only when the route opts in with WithAPIKey.
	allowInferenceKey bool
}

// newAuthenticator authorizes the account only after a credential has established its identity.
func newAuthenticator(cfg *config.Config, deps authenticatorDependencies) gin.HandlerFunc {
	if deps.userStore == nil {
		deps.userStore = database.NewUserStore()
	}
	return func(c *gin.Context) {
		if usesDelegatedAuth(c.Request.Method, c.Request.URL.Path) {
			c.Next()
			return
		}
		httpbase.SetIPAddress(c, c.ClientIP())
		matched, err := authenticateIdentity(c, cfg, deps)
		if err != nil {
			abortAuthentication(c, err)
			return
		}
		if matched && httpbase.GetAuthType(c) != httpbase.AuthTypeSystemApiKey && !c.GetBool("verifiedOrganizationKey") {
			if err := checkAccountIdentity(c, deps.userStore, httpbase.GetCurrentUserUUID(c)); err != nil {
				abortAuthentication(c, err)
				return
			}
		}
		if matched && httpbase.GetAuthType(c) == httpbase.AuthTypeJwt {
			// Revalidate session freezing and refresh the username only after the ban check passes.
			continueUserSession(c, deps.users)
			return
		}
		c.Next()
	}
}

// authenticateIdentity distinguishes invalid credentials from terminal service or account errors.
func authenticateIdentity(c *gin.Context, cfg *config.Config, deps authenticatorDependencies) (bool, error) {
	if isValidBrowserSession(c) {
		return true, nil
	}
	header := c.GetHeader(types.HeaderAuthorization)
	if header == "" {
		return false, nil
	}
	var matched bool
	var err error
	switch {
	case strings.HasPrefix(header, types.HeaderBearerPrefix):
		token := strings.TrimPrefix(header, types.HeaderBearerPrefix)
		if isValidApiToken(c, cfg, token) {
			return true, nil
		}
		matched, err = isValidJWTToken(c, cfg, token, deps.redis)
		if matched || err != nil {
			return matched, err
		}
		matched, err = isValidAccessToken(c, deps.users, token, deps.allowInferenceKey)
	case strings.HasPrefix(header, types.HeaderOAuthPrefix):
		matched, err = isValidOAuthToken(c, deps.users, strings.TrimPrefix(header, types.HeaderOAuthPrefix))
	case strings.HasPrefix(header, types.HeaderBasicPrefix):
		matched, err = isValidBasicToken(c, deps.users, strings.TrimPrefix(header, types.HeaderBasicPrefix))
	}
	if err != nil {
		return false, err
	}
	if !matched {
		return false, errorx.ErrInvalidAuthHeader
	}
	return true, nil
}

// abortAuthentication never downgrades a verified banned account to anonymous access.
func abortAuthentication(c *gin.Context, err error) {
	var remote *rpc.HTTPStatusError
	switch {
	case rpc.IsDependencyUnavailable(err):
		httpbase.ServiceUnavailableError(c, errors.New("authentication service temporarily unavailable"))
	case errors.Is(err, errorx.ErrAccountBanned):
		httpbase.ForbiddenError(c, errorx.ErrAccountBanned)
	case errors.Is(err, errorx.ErrInvalidAuthHeader), errors.Is(err, errorx.ErrUserNotFound), errors.Is(err, errorx.ErrDatabaseNoRows):
		httpbase.UnauthorizedError(c, errorx.ErrInvalidAuthHeader)
	case errors.As(err, &remote) && remote.StatusCode == 403:
		httpbase.ForbiddenError(c, errorx.ErrForbidden)
	case errors.As(err, &remote) && remote.StatusCode >= 400 && remote.StatusCode < 500:
		httpbase.UnauthorizedError(c, errorx.ErrInvalidAuthHeader)
	default:
		httpbase.ServerError(c, err)
	}
	c.Abort()
}

// usesDelegatedAuth leaves authentication to handlers that validate their own credential format.
func usesDelegatedAuth(method, path string) bool {
	// These Gitaly callbacks authenticate the Bearer token with CheckGitlabShellJWTToken.
	if method == http.MethodPost {
		switch path {
		case "/api/v1/internal/allowed", "/api/v1/internal/pre_receive", "/api/v1/internal/post_receive":
			return true
		}
	}

	// Some routes use Authorization for route-specific tokens instead of user/API/access tokens.
	// The route handler or component must validate those tokens before doing work.
	for _, prefix := range delegatedAuthPathPrefixes {
		if path == prefix || (strings.HasSuffix(prefix, "/") && strings.HasPrefix(path, prefix)) {
			return true
		}
	}
	return false
}

func isValidBrowserSession(c *gin.Context) bool {
	// check access from UI
	sessionObj, sessionExists := c.Get(sessions.DefaultKey)
	if sessionExists && sessionObj != nil {
		session := sessions.Default(c)
		sessionUserName := session.Get(httpbase.CurrentUserCtxVar)
		sessionUserUUID := session.Get(httpbase.CurrentUserUUIDCtxVar)
		if sessionUserName != nil {
			slog.Debug("get username from session", slog.Any("session username", sessionUserName.(string)))
			if len(sessionUserName.(string)) > 0 {
				// login success on UI
				httpbase.SetCurrentUser(c, sessionUserName.(string))
				if sessionUserUUIDStr, ok := sessionUserUUID.(string); ok && sessionUserUUIDStr != "" {
					httpbase.SetCurrentUserUUID(c, sessionUserUUIDStr)
				}
				httpbase.SetAuthType(c, httpbase.AuthTypeJwt)
				return true
			}
		}
	}
	return false
}

func isValidApiToken(c *gin.Context, config *config.Config, token string) bool {
	apiToken := config.APIToken
	if token == apiToken {
		// get current user from query string
		currentUser := c.Query(httpbase.CurrentUserQueryVar)
		if len(currentUser) > 0 {
			httpbase.SetCurrentUser(c, currentUser)
		}
		currentUserUUID := c.Query(httpbase.CurrentUserUUIDQueryVar)
		if len(currentUserUUID) > 0 {
			httpbase.SetCurrentUserUUID(c, currentUserUUID)
		}
		httpbase.SetAuthType(c, httpbase.AuthTypeSystemApiKey)
		return true
	}
	return false
}

// isValidJWTToken rejects verified JWTs without identity instead of falling back to access-token lookup.
func isValidJWTToken(c *gin.Context, config *config.Config, token string, rc cache.RedisClient) (bool, error) {
	if strings.Contains(token, ".") {
		if rc != nil {
			isMember, _ := rc.SIsMember(c.Request.Context(), jwtBlacklistKey, token)
			if isMember {
				slog.WarnContext(c.Request.Context(), "jwt token is in blacklist")
				return false, nil
			}
		}
		claims, err := parseJWTToken(config.JWT.SigningKey, token)
		if err == nil {
			httpbase.SetCurrentUser(c, claims.CurrentUser)
			httpbase.SetCurrentUserUUID(c, claims.UUID)
			httpbase.SetAuthType(c, httpbase.AuthTypeJwt)
			httpbase.SetAccessToken(c, token)
			return true, nil
		} else {
			if errors.Is(err, errorx.ErrInvalidJWT) {
				return false, errorx.ErrInvalidAuthHeader
			}
			slog.ErrorContext(c.Request.Context(), "verify jwt token error", slog.Any("error", err))
		}
	}
	return false, nil
}

// isValidAccessToken establishes identity only for tokens accepted by the route's authentication scope.
func isValidAccessToken(c *gin.Context, userSvcClient rpc.UserSvcClient, token string, allowInferenceKey bool) (bool, error) {
	user, err := userSvcClient.VerifyByAccessToken(c.Request.Context(), token)
	if err != nil {
		slog.ErrorContext(c, "verify access token error", slog.Any("error", err))
		return false, err
	}
	if user != nil && user.Application == types.AccessTokenAppAIGateway && !allowInferenceKey {
		return false, nil
	}
	return setAccessTokenIdentity(c, user, token), nil
}

// setAccessTokenIdentity applies the same verified token identity for Bearer and Basic authentication.
func setAccessTokenIdentity(c *gin.Context, user *types.CheckAccessTokenResp, token string) bool {
	if user != nil {
		switch user.Application {
		case types.AccessTokenAppCSGHub:
			httpbase.SetCurrentUser(c, user.Username)
			httpbase.SetCurrentUserUUID(c, user.UserUUID)
			nsUUID := user.NSUUID
			if nsUUID == "" {
				// user-scoped csghub token: personal namespace UUID equals the user UUID
				nsUUID = user.UserUUID
			}
			httpbase.SetCurrentNamespaceUUID(c, nsUUID)
			httpbase.SetAccessToken(c, token)
			httpbase.SetAuthType(c, httpbase.AuthTypeAccessToken)
			httpbase.SetCurrentTokenName(c, user.TokenName)
			return true
		case types.AccessTokenAppMirror:
			httpbase.SetCurrentUser(c, user.Username)
			httpbase.SetCurrentUserUUID(c, user.UserUUID)
			httpbase.SetCurrentNamespaceUUID(c, user.NSUUID)
			httpbase.SetAccessToken(c, token)
			httpbase.SetAuthType(c, httpbase.AuthTypeMultiSyncToken)
			httpbase.SetCurrentTokenName(c, user.TokenName)
			return true
		case types.AccessTokenAppAIGateway:
			// user and org level API key
			c.Set("verifiedOrganizationKey", user.OrganizationKey)
			httpbase.SetCurrentUser(c, user.Username)
			httpbase.SetCurrentUserUUID(c, user.UserUUID)
			httpbase.SetAccessToken(c, token)
			httpbase.SetCurrentNamespaceUUID(c, user.NSUUID)
			httpbase.SetAuthType(c, httpbase.AuthTypeUserOrgApiKey)
			httpbase.SetCurrentTokenName(c, user.TokenName)
			httpbase.SetCurrentTokenID(c, user.ID)
			httpbase.SetCurrentTokenType(c, user.TokenType)
			return true
		}
	}
	return false
}

// parseJWTToken validates the signature and claims before requiring an immutable user identity.
func parseJWTToken(signKey, tokenString string) (*types.JWTClaims, error) {
	token, err := jwt.ParseWithClaims(tokenString, &types.JWTClaims{}, func(token *jwt.Token) (interface{}, error) {
		return []byte(signKey), nil
	})
	if err != nil {
		return nil, errorx.ErrInvalidAuthHeader
	}

	if !token.Valid {
		return nil, errorx.ErrInvalidAuthHeader
	}

	claims, ok := token.Claims.(*types.JWTClaims)
	if ok {
		if claims.UUID == "" {
			return nil, errorx.ErrInvalidJWT
		}
		return claims, nil
	}
	err = errors.New("JWT token claims do not match expected claims type")
	return nil, errorx.InvalidAuthHeader(err, nil)
}

// parseGitReadJWT verifies the signature, issuer, audience and mandatory expiry of a repository read JWT.
func parseGitReadJWT(key, token string) (*types.GitReadJWTClaims, error) {
	claims := new(types.GitReadJWTClaims)
	_, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (interface{}, error) { return []byte(key), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("OpenCSG"), jwt.WithAudience(types.GitReadJWTAudience), jwt.WithExpirationRequired())
	if err != nil {
		return nil, err
	}
	if claims.Subject == "" {
		return nil, fmt.Errorf("missing subject")
	}
	if err := claims.ValidateRepository(); err != nil {
		return nil, err
	}
	return claims, nil
}

// isValidBasicToken rejects gateway keys and verifies other credentials without swallowing account denial.
func isValidBasicToken(c *gin.Context, userSvcClient rpc.UserSvcClient, token string) (bool, error) {
	authInfo, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		return false, nil
	}
	username, accessToken, ok := strings.Cut(string(authInfo), ":")
	if !ok || username == "" || accessToken == "" {
		return false, nil
	}
	user, err := userSvcClient.VerifyByAccessToken(c.Request.Context(), accessToken)
	if err != nil {
		return false, err
	}
	if user == nil || user.Application == types.AccessTokenAppAIGateway || user.Username != username {
		return false, nil
	}
	if !setAccessTokenIdentity(c, user, accessToken) {
		// Preserve Basic authentication for other applications, such as CSGShip.
		httpbase.SetCurrentUser(c, user.Username)
		httpbase.SetCurrentUserUUID(c, user.UserUUID)
	}
	return true, nil
}

func NeedAPIKey(config *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		apiToken := config.APIToken

		// Get Authorization token
		authHeader := c.Request.Header.Get(types.HeaderAuthorization)

		// Check Authorization Header format
		if authHeader == "" {
			slog.Info("missing authorization header", slog.String("path", c.Request.URL.Path))
			httpbase.UnauthorizedError(c, errorx.ErrInvalidAuthHeader)
			c.Abort()
			return
		}

		// Get token
		token := strings.TrimPrefix(authHeader, "Bearer ")

		if token == apiToken {
			// get current user from query string
			currentUser := c.Query(httpbase.CurrentUserQueryVar)
			if len(currentUser) > 0 {
				httpbase.SetCurrentUser(c, currentUser)
			}
		} else {
			httpbase.UnauthorizedError(c, errorx.ErrNeedAPIKey)
			c.Abort()
			return
		}

		c.Next()
	}
}

func MustLogin() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		currentUser := httpbase.GetCurrentUser(ctx)
		if currentUser == "" {
			httpbase.UnauthorizedError(ctx, errorx.ErrUserNotFound)
			ctx.Abort()
			return
		}
	}
}

func UserMatch() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		currentUser := httpbase.GetCurrentUser(ctx)
		if currentUser == "" {
			httpbase.UnauthorizedError(ctx, errorx.ErrUserNotFound)
			ctx.Abort()
			return
		}

		userName := ctx.Param("username")
		if userName != currentUser {
			httpbase.UnauthorizedError(ctx, errorx.ErrUserNotMatch)
			slog.ErrorContext(ctx.Request.Context(), "user not match, try to query user account not owned", "currentUser", currentUser, "userName", userName)
			ctx.Abort()
			return
		}
	}
}

func NeedAccessToken() gin.HandlerFunc {
	return func(c *gin.Context) {
		authType := httpbase.GetAuthType(c)
		if authType != httpbase.AuthTypeAccessToken {
			httpbase.UnauthorizedError(c, errorx.ErrNeedAccessToken)
			c.Abort()
			return
		}
		c.Next()
	}
}

func RestrictMultiSyncTokenToRead() gin.HandlerFunc {
	return func(c *gin.Context) {
		authType := httpbase.GetAuthType(c)
		if authType == httpbase.AuthTypeMultiSyncToken {
			method := c.Request.Method
			allowedMethods := map[string]bool{
				"GET":  true,
				"HEAD": true,
			}
			if !allowedMethods[method] {
				slog.WarnContext(c.Request.Context(), "MultiSyncToken attempted write operation",
					slog.String("method", method),
					slog.String("path", c.Request.URL.Path),
					slog.String("user", httpbase.GetCurrentUser(c)),
				)
				httpbase.ForbiddenError(c, errorx.ErrForbidden)
				c.Abort()
				return
			}
		}
		c.Next()
	}
}

type MiddlewareCollection struct {
	Auth struct {
		// only can be accessed by api key
		NeedAPIKey gin.HandlerFunc
		// user need to login first
		NeedLogin gin.HandlerFunc
		// PlatformAdmin validates administrator access for the supplied permission requirements.
		// An empty list denies access. AdminPermissionAny preserves business authorization.
		PlatformAdmin func(...types.AdminPermission) gin.HandlerFunc
		// user must be the owner of the resource
		UserMatch gin.HandlerFunc
		// user must have phone verified
		NeedPhoneVerified gin.HandlerFunc
		// user must have email set
		NeedEmailVerified gin.HandlerFunc
		// request must be authenticated with an access token
		NeedAccessToken   gin.HandlerFunc
		MustUserOrgApiKey gin.HandlerFunc
	}

	Repo struct {
		// Check if repo exists
		RepoExists gin.HandlerFunc
	}

	License struct {
		// Check if license is active
		Check gin.HandlerFunc
		// FeatureGate returns a middleware that rejects the request when the
		// given license feature is disabled; attach per route after
		// auth/authorization middlewares
		FeatureGate func(def types.FeatureDefinition) gin.HandlerFunc
	}
}

// resolveJWTUser refreshes names from immutable UUIDs after JWT or signed browser-session verification.
// Session middleware later in the chain must see the same canonical name; never fall back to a reused old name.
func resolveJWTUser(c *gin.Context, client rpc.UserSvcClient) bool {
	uuid := httpbase.GetCurrentUserUUID(c)
	if uuid == "" || client == nil {
		return false
	}
	user, err := client.GetUserByUUID(c.Request.Context(), uuid)
	if err != nil || user == nil || user.UUID != uuid || user.Username == "" {
		return false
	}
	httpbase.SetCurrentUser(c, user.Username)
	if session, exists := c.Get(sessions.DefaultKey); exists && session != nil {
		current := sessions.Default(c)
		if current.Get(httpbase.CurrentUserUUIDCtxVar) == uuid {
			current.Set(httpbase.CurrentUserCtxVar, user.Username)
		}
	}
	return true
}
