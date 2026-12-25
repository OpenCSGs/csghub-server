package middleware

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/instrumentation"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/agentidp"
	"opencsg.com/csghub-server/common/utils/agenttoken"
	commonutils "opencsg.com/csghub-server/common/utils/common"
)

const (
	jwtBlacklistKey            = "jwt_blacklist"
	oauthBearerChallengeCtxKey = "oauth_bearer_challenge"
)

// delegatedAuthPathPrefixes contains handler-owned authentication routes.
// Entries ending in / match a path prefix; all other entries require an exact match.
var delegatedAuthPathPrefixes = []string{
	"/api/v1/agent/credentials/runtime/",
	"/.well-known/oauth-authorization-server",
	"/api/v1/oauth/exchange",
	"/api/v1/oauth/metadata",
	"/api/v1/oauth/authorize",
	"/api/v1/oauth/token",
	"/api/v1/oauth/revoke",
	types.AgentIDPTokenPath,
	types.AgentIDPConfigPath,
	types.AgentIDPJWKSPath,
}

// JWTRevocationStore owns the single auto-reconnecting Redis client (and any
// fatal startup initialization error) shared across JWT revocation checks in
// BuildJwtSession, Authenticator, and Custom UI session callbacks.
//
// Lifecycle: construct one store per router/server process via
// NewJWTRevocationStore(cfg), pass it to all authentication middlewares and
// handlers on that router so they share one connection pool and identical
// fail-closed policy, and call Close on server shutdown or startup rollback.
type JWTRevocationStore struct {
	redis   cache.RedisClient
	initErr error
}

// NewJWTRevocationStore initializes a shared auto-reconnecting Redis client
// against cfg.Redis.Endpoint for JWT revocation and admin session tracking.
// When cfg is nil or cfg.Redis.Endpoint is blank, no Redis connection is opened
// and JWT use fails closed. If the initial Ping fails while an
// auto-reconnecting client was still constructed, that client is retained so it
// recovers automatically; if no client could be constructed, initErr is
// recorded so revocation checks fail closed.
func NewJWTRevocationStore(cfg *config.Config) *JWTRevocationStore {
	if cfg == nil || strings.TrimSpace(cfg.Redis.Endpoint) == "" {
		return &JWTRevocationStore{}
	}
	// Keep the existing Redis.Endpoint topology so JWT blacklist and admin session
	// activity remain consistent with user/component and user/handler across rolling
	// upgrades, while enabling OTel tracing when configured.
	tracingEnabled := instrumentation.IsOTelEnabled(cfg)
	rc, err := cache.NewAutoReconnectCache(context.Background(), cache.RedisConfig{
		Addr:          cfg.Redis.Endpoint,
		Username:      cfg.Redis.User,
		Password:      cfg.Redis.Password,
		MaxRetries:    cfg.Redis.MaxRetries,
		MinIdleConns:  cfg.Redis.MinIdleConnections,
		EnableTracing: &tracingEnabled,
	})
	var initErr error
	if err != nil {
		slog.Error("failed to initialize shared jwt revocation redis client", slog.Any("error", err))
		if rc == nil {
			initErr = err
		}
	}
	return &JWTRevocationStore{
		redis:   rc,
		initErr: initErr,
	}
}

// NewJWTRevocationStoreWithClient wraps an existing Redis client and optional
// startup error as a shared JWTRevocationStore (for tests or custom wiring).
func NewJWTRevocationStoreWithClient(rc cache.RedisClient, initErr error) *JWTRevocationStore {
	return &JWTRevocationStore{
		redis:   rc,
		initErr: initErr,
	}
}

// Check verifies whether token is revoked in jwt_blacklist.
// It fails closed when startup initialization failed or when Redis errors.
func (s *JWTRevocationStore) Check(ctx context.Context, token string) error {
	if s == nil {
		return cache.ErrJWTRevocationUnavailable
	}
	return checkJWTBlacklist(ctx, s.redis, s.initErr, token)
}

// RedisClient returns the underlying shared Redis client, if any.
func (s *JWTRevocationStore) RedisClient() cache.RedisClient {
	if s == nil {
		return nil
	}
	return s.redis
}

// InitErr returns any fatal startup initialization error recorded by the store.
func (s *JWTRevocationStore) InitErr() error {
	if s == nil {
		return nil
	}
	return s.initErr
}

// Close releases the underlying Redis client connection pool when it implements
// io.Closer. Calling Close on a nil store or an unowned client is a no-op.
func (s *JWTRevocationStore) Close() error {
	if s == nil || s.redis == nil {
		return nil
	}
	if closer, ok := s.redis.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

// BuildJwtSession exchanges a verified query JWT for a browser session using the configured user store.
func BuildJwtSession(jwtSignKey string) gin.HandlerFunc {
	return buildJwtSession(jwtSignKey, database.NewUserStore())
}

// BuildJwtSessionWithConfig exchanges a verified query JWT for a browser session
// and requires successful revocation checks.
func BuildJwtSessionWithConfig(cfg *config.Config) gin.HandlerFunc {
	if cfg == nil {
		return buildJwtSessionWithDeps("", database.NewUserStore(), nil, errors.New("jwt session config is not configured"))
	}
	return BuildJwtSessionWithRevocationStore(cfg.JWT.SigningKey, NewJWTRevocationStore(cfg))
}

// BuildJwtSessionWithRevocationStore exchanges a verified query JWT for a
// browser session while sharing an externally owned JWTRevocationStore.
func BuildJwtSessionWithRevocationStore(jwtSignKey string, revocationStore *JWTRevocationStore) gin.HandlerFunc {
	return buildJwtSessionWithDeps(jwtSignKey, database.NewUserStore(), revocationStore.RedisClient(), revocationStore.InitErr())
}

// buildJwtSession binds the injected user store before handling any JWT exchange requests.
func buildJwtSession(jwtSignKey string, users database.UserStore) gin.HandlerFunc {
	return buildJwtSessionWithDeps(jwtSignKey, users, nil, nil)
}

func buildJwtSessionWithDeps(jwtSignKey string, users database.UserStore, rc cache.RedisClient, redisInitErr error) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, present, malformed := commonutils.ExtractQueryParamFold(c.Request.URL.RawQuery, "jwt")
		// If no JWT query parameter is present, continue with the next middleware
		// (so downstream handlers such as Custom UI's ?jwt_token= callback still run).
		if !present {
			c.Next()
			return
		}
		if malformed {
			httpbase.UnauthorizedError(c, errorx.InvalidAuthHeader(errors.New("malformed jwt query parameter"), nil))
			c.Abort()
			return
		}
		if token == "" {
			jwtTokenVal, _, malformedJWTToken := commonutils.ExtractQueryParamFold(c.Request.URL.RawQuery, "jwt_token")
			if malformedJWTToken {
				httpbase.UnauthorizedError(c, errorx.InvalidAuthHeader(errors.New("malformed jwt_token query parameter"), nil))
				c.Abort()
				return
			}
			// If a non-empty jwt_token callback parameter is also present, strip the
			// empty jwt in place and hand off to downstream handlers (such as Custom UI's
			// callback) so BuildJwtSession never emits a 302 Location carrying jwt_token.
			if jwtTokenVal != "" {
				c.Request.URL.RawQuery = commonutils.StripQueryParams(c.Request.URL.RawQuery, "jwt")
				c.Next()
				return
			}
			commonutils.StripAuthQueryParams(c.Request.URL)
			if httpbase.ShouldRedirectAfterAuthQueryStrip(c) {
				httpbase.RedirectAfterAuthQueryStrip(c, http.StatusFound, c.Request.URL)
				return
			}
			c.Next()
			return
		}
		if strings.TrimSpace(jwtSignKey) == "" {
			httpbase.UnauthorizedError(c, errorx.InvalidAuthHeader(errors.New("jwt signing key is not configured"), nil))
			c.Abort()
			return
		}
		claims, err := parseJWTToken(jwtSignKey, token)
		if err != nil {
			slog.Debug("fail to parse jwt token", slog.Any("error", err))
			httpbase.UnauthorizedError(c, errorx.InvalidAuthHeader(err, nil))
			c.Abort()
			return
		}

		if err := checkJWTBlacklist(c.Request.Context(), rc, redisInitErr, token); err != nil {
			slog.WarnContext(c.Request.Context(), "query jwt rejected by revocation check", slog.Any("error", err))
			if errors.Is(err, errorx.ErrInvalidAuthHeader) {
				httpbase.UnauthorizedError(c, errorx.InvalidAuthHeader(err, nil))
			} else {
				httpbase.ServiceUnavailableError(c, errors.New("authentication revocation check temporarily unavailable"))
			}
			c.Abort()
			return
		}

		err = saveJWTSession(c, users, claims, token)
		if err != nil {
			abortAuthentication(c, err)
			return
		}

		// Immediately strip jwt and jwt_token from the request query after
		// establishing the session so neither browser address bars / Referer
		// headers nor downstream proxies retain the raw credential.
		commonutils.StripAuthQueryParams(c.Request.URL)
		if httpbase.ShouldRedirectAfterAuthQueryStrip(c) {
			httpbase.RedirectAfterAuthQueryStrip(c, http.StatusFound, c.Request.URL)
			return
		}
		c.Next()
	}
}

func checkJWTBlacklist(ctx context.Context, rc cache.RedisClient, redisInitErr error, token string) error {
	if redisInitErr != nil {
		return cache.ErrJWTRevocationUnavailable
	}
	if err := cache.CheckJWTRevocation(ctx, rc, token); err != nil {
		if errors.Is(err, errorx.ErrInvalidJWT) {
			return errorx.ErrInvalidAuthHeader
		}
		return err
	}
	return nil
}

// AccessTokenVerifier verifies an access token and returns its resolved identity.
type AccessTokenVerifier func(ctx context.Context, token string) (*types.CheckAccessTokenResp, error)

// CustomUIAgentTargetResolver extracts the target agent content ID bound to a
// specific route that opts in to Custom UI scoped agent JWT authentication.
// Returning ("", false) rejects the scoped token for that request.
type CustomUIAgentTargetResolver func(c *gin.Context) (string, bool)

// authenticatorOptions controls which credential types a route accepts.
type authenticatorOptions struct {
	allowInferenceKey                bool
	allowMultiSyncAccountingDownload bool
	allowAgentAccessToken            bool
	verifyAccessToken                AccessTokenVerifier
	customUIAgentTarget              CustomUIAgentTargetResolver
}

// AuthenticatorOption configures optional authentication behavior for a route group.
type AuthenticatorOption func(*authenticatorOptions)

// WithAPIKey enables user/organization inference API keys in addition to ordinary credentials.
// Inference operations must additionally use MustUserOrgApiKey; model discovery permits other identities.
func WithAPIKey(options *authenticatorOptions) {
	options.allowInferenceKey = true
}

// WithAllowMultiSyncAccountingDownload permits the internal accounting service to accept
// multi-sync quota download recording requests from the internal sync proxy.
func WithAllowMultiSyncAccountingDownload(options *authenticatorOptions) {
	options.allowMultiSyncAccountingDownload = true
}

// WithAgentAccessToken enables short-lived agent access tokens on a route group.
// Shared authenticators without this option reject agent access tokens.
func WithAgentAccessToken(options *authenticatorOptions) {
	options.allowAgentAccessToken = true
}

// WithAccessTokenVerifier overrides the default user-service token verification call
// (for example, to use a cached verifier with preloaded quotas on the inference hot path).
func WithAccessTokenVerifier(verifier AccessTokenVerifier) AuthenticatorOption {
	return func(options *authenticatorOptions) {
		options.verifyAccessToken = verifier
	}
}

// WithCustomUIAgentJWT enables short-lived Custom UI agent-scoped JWTs on a
// specific route group, binding the token's agent_content_id claim strictly to
// the target resource resolved by targetResolver. Shared authenticators without
// this option (including RProxy and ordinary API routes) reject these tokens.
func WithCustomUIAgentJWT(targetResolver CustomUIAgentTargetResolver) AuthenticatorOption {
	return func(options *authenticatorOptions) {
		options.customUIAgentTarget = targetResolver
	}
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
	return NewAuthenticatorWithRevocationStore(config, timeout, nil)
}

// NewAuthenticatorWithRevocationStore initializes shared authenticator
// dependencies once while reusing an externally owned JWTRevocationStore
// instead of opening a separate Redis connection pool. When revocationStore is
// nil, a store is initialized from config.
func NewAuthenticatorWithRevocationStore(config *config.Config, timeout time.Duration, revocationStore *JWTRevocationStore) func(...AuthenticatorOption) gin.HandlerFunc {
	svcAddr := fmt.Sprintf("%s:%d", config.User.Host, config.User.Port)
	userSvcClient := rpc.NewUserSvcHttpClientWithTimeout(svcAddr, timeout, rpc.AuthWithApiKey(config.APIToken))

	if revocationStore == nil {
		revocationStore = NewJWTRevocationStore(config)
	}

	agentVerifier, keyErr := agentidp.NewVerifierFromConfig(config)
	if keyErr != nil {
		slog.Error("failed to initialize agent idp verifier in authenticator", slog.Any("error", keyErr))
	}

	var agentTokenKey []byte
	if config != nil && strings.TrimSpace(config.JWT.SigningKey) != "" {
		derivedKey, deriveErr := agenttoken.DeriveKey(config.JWT.SigningKey)
		if deriveErr != nil {
			slog.Error("failed to derive agent access token signing key in authenticator", slog.Any("error", deriveErr))
		} else {
			agentTokenKey = derivedKey
		}
	}

	deps := authenticatorDependencies{
		users:                       userSvcClient,
		redis:                       revocationStore.RedisClient(),
		redisInitErr:                revocationStore.InitErr(),
		userStore:                   database.NewUserStore(),
		agentPublicKeyStore:         database.NewAgentPublicKeyStore(),
		agentIDPVerifier:            agentVerifier,
		agentIDPVerifierInitialized: true,
		agentLicenseCheck:           NewLicenseActiveChecker(config),
		agentTokenKey:               agentTokenKey,
	}
	return func(authOpts ...AuthenticatorOption) gin.HandlerFunc {
		var options authenticatorOptions
		for _, opt := range authOpts {
			opt(&options)
		}
		// Copy the dependency container so route options never mutate shared state.
		handlerDeps := deps
		handlerDeps.allowInferenceKey = options.allowInferenceKey
		handlerDeps.allowMultiSyncAccountingDownload = options.allowMultiSyncAccountingDownload
		handlerDeps.allowAgentAccessToken = options.allowAgentAccessToken
		handlerDeps.verifyAccessToken = options.verifyAccessToken
		handlerDeps.customUIAgentTarget = options.customUIAgentTarget
		return newAuthenticator(config, handlerDeps)
	}
}

// authenticatorDependencies keeps credential verification and account lookup independently testable.
type authenticatorDependencies struct {
	users                       rpc.UserSvcClient
	redis                       cache.RedisClient
	redisInitErr                error
	userStore                   database.UserStore
	agentPublicKeyStore         database.AgentPublicKeyStore
	agentIDPVerifier            *agentidp.Verifier
	agentIDPVerifierInitialized bool
	agentLicenseCheck           LicenseActiveChecker
	// allowInferenceKey is enabled only when the route opts in with WithAPIKey.
	allowInferenceKey bool
	// allowMultiSyncAccountingDownload is enabled only on the internal accounting router.
	allowMultiSyncAccountingDownload bool
	// allowAgentAccessToken is enabled only when the route opts in with WithAgentAccessToken.
	allowAgentAccessToken bool
	// agentTokenKey verifies short-lived agent access tokens derived from the JWT signing key.
	agentTokenKey []byte
	// verifyAccessToken optionally overrides users.VerifyByAccessToken.
	verifyAccessToken AccessTokenVerifier
	// customUIAgentTarget is enabled only on dedicated AI Gateway Custom UI
	// routes via WithCustomUIAgentJWT; nil rejects Custom UI restricted tokens.
	customUIAgentTarget CustomUIAgentTargetResolver
}

// newAuthenticator authorizes the account only after a credential has established its identity.
func newAuthenticator(cfg *config.Config, deps authenticatorDependencies) gin.HandlerFunc {
	if deps.userStore == nil {
		deps.userStore = database.NewUserStore()
	}
	if deps.agentPublicKeyStore == nil {
		deps.agentPublicKeyStore = database.NewAgentPublicKeyStore()
	}
	if deps.agentLicenseCheck == nil && cfg != nil {
		deps.agentLicenseCheck = NewLicenseActiveChecker(cfg)
	}
	if !deps.agentIDPVerifierInitialized && deps.agentIDPVerifier == nil && cfg != nil {
		if v, err := agentidp.NewVerifierFromConfig(cfg); err == nil {
			deps.agentIDPVerifier = v
		} else {
			slog.Error("failed to initialize agent idp verifier in authenticator", slog.Any("error", err))
		}
	}
	return func(c *gin.Context) {
		if usesDelegatedAuth(c.Request.Method, c.Request.URL.Path) {
			c.Next()
			return
		}
		httpbase.SetIPAddress(c, c.ClientIP())
		// The shared platform gate checks any delegated account, including in CE.
		if handleSystemToken(c, cfg, deps.userStore) {
			return
		}
		matched, err := authenticateIdentity(c, cfg, deps)
		if err != nil {
			abortAuthentication(c, err)
			return
		}
		authType := httpbase.GetAuthType(c)
		// User verifies gateway keys against their actual owner. JWT admission
		// also checks the credential cutoff, including in CE.
		if matched && authType != httpbase.AuthTypeUserOrgApiKey && !c.GetBool("verifiedOrganizationKey") {
			if err := checkAuthenticatedIdentity(c, deps.userStore, authType); err != nil {
				abortAuthentication(c, err)
				return
			}
		}
		if matched && (authType == httpbase.AuthTypeJwt || authType == httpbase.AuthTypeCustomUIAgentJwt) {
			// Revalidate session freezing, admin idle timeout, and refresh the username only after the ban check passes.
			if !continueUserSession(c, cfg, deps) {
				return
			}
		}
		if matched && authType == httpbase.AuthTypeOAuthAccessToken {
			// Revalidate active account state (including closed accounts) and refresh username
			// without coupling OAuth sessions to Web admin idle timeout rules.
			if !continueOAuthSession(c, cfg, deps) {
				return
			}
		}
		if matched && !enforceMultiSyncReadOnly(c, cfg, deps.allowMultiSyncAccountingDownload) {
			return
		}
		c.Next()
	}
}

// authenticateIdentity distinguishes invalid credentials from terminal service or account errors.
func authenticateIdentity(c *gin.Context, cfg *config.Config, deps authenticatorDependencies) (bool, error) {
	if present, err := loadBrowserSession(c, deps.redis); present || err != nil {
		return present, err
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
		if agentidp.HasAgentJWTHeader(token) {
			return authenticateAgentJWT(c, cfg, deps, token)
		}
		if agenttoken.IsAgentAccessToken(token) {
			if !deps.allowAgentAccessToken {
				return false, errorx.ErrInvalidAuthHeader
			}
			return authenticateAgentAccessToken(c, cfg, deps, token)
		}
		if hasCustomUIAgentJWTAudience(token) {
			if deps.customUIAgentTarget == nil {
				return false, errorx.ErrInvalidAuthHeader
			}
			return authenticateCustomUIAgentJWT(c, cfg, deps, token)
		}
		if hasOAuthAccessJWTAudience(token) {
			c.Set(oauthBearerChallengeCtxKey, true)
			return authenticateOAuthAccessJWT(c, cfg, deps, token)
		}
		matched, err = isValidJWTToken(c, cfg, token, deps.redis)
		if matched || err != nil {
			return matched, err
		}
		matched, err = isValidAccessTokenWithVerifier(c, deps.users, deps.verifyAccessToken, token, deps.allowInferenceKey)
	case strings.HasPrefix(header, types.HeaderOAuthPrefix):
		matched, err = isValidOAuthToken(c, deps.users, strings.TrimPrefix(header, types.HeaderOAuthPrefix))
		if matched && err == nil {
			if cfg == nil {
				return false, errorx.ErrInvalidAuthHeader
			}
			token := httpbase.GetAccessToken(c)
			claims, parseErr := parseJWTToken(cfg.JWT.SigningKey, token)
			if parseErr != nil || claims.UUID != httpbase.GetCurrentUserUUID(c) || claims.CurrentUser != httpbase.GetCurrentUser(c) {
				return false, errorx.ErrInvalidAuthHeader
			}
			if err := checkJWTBlacklist(c.Request.Context(), deps.redis, deps.redisInitErr, token); err != nil {
				return false, err
			}
			c.Set(jwtIssuedAtKey, claims.IssuedAtUnix())
			httpbase.SetCurrentJWTSessionID(c, claims.ID)
		}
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
	case rpc.IsDependencyUnavailable(err), errors.Is(err, cache.ErrJWTRevocationUnavailable):
		httpbase.ServiceUnavailableError(c, errors.New("authentication service temporarily unavailable"))
	case errors.Is(err, errorx.ErrAccountBanned):
		httpbase.ForbiddenError(c, errorx.ErrAccountBanned)
	case errors.Is(err, errorx.ErrLicenseFeatureDisabled):
		httpbase.ForbiddenError(c, errorx.ErrLicenseFeatureDisabled)
	case errors.Is(err, errorx.ErrForbidden):
		httpbase.ForbiddenError(c, errorx.ErrForbidden)
	case errors.Is(err, errorx.ErrInvalidJWT), errors.Is(err, errorx.ErrInvalidAuthHeader), errors.Is(err, errorx.ErrUserNotFound), errors.Is(err, errorx.ErrDatabaseNoRows):
		if c.GetBool(oauthBearerChallengeCtxKey) {
			c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
		}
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
	if method == http.MethodGet && path == "/api/v4/internal/authorized_keys" {
		return true
	}
	if method == http.MethodPost {
		switch path {
		case "/api/v1/internal/allowed", "/api/v1/internal/pre_receive", "/api/v1/internal/post_receive",
			"/api/v4/internal/allowed", "/api/v4/internal/pre_receive", "/api/v4/internal/post_receive",
			"/api/v4/internal/lfs_authenticate":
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

// isValidJWTToken keeps unrelated non-JWT credentials on the access-token path.
func isValidJWTToken(c *gin.Context, cfg *config.Config, token string, rc cache.RedisClient) (bool, error) {
	if strings.Count(token, ".") != 2 {
		return false, nil
	}
	claims, err := parseJWTToken(cfg.JWT.SigningKey, token)
	if err != nil {
		if _, _, unparsed := jwt.NewParser().ParseUnverified(token, &jwt.RegisteredClaims{}); unparsed != nil && !errors.Is(err, errorx.ErrInvalidJWT) {
			return false, nil
		}
		return false, errorx.ErrInvalidAuthHeader
	}
	if err := checkJWTBlacklist(c.Request.Context(), rc, nil, token); err != nil {
		return false, err
	}
	c.Set(jwtIssuedAtKey, claims.IssuedAtUnix())
	httpbase.SetCurrentUser(c, claims.CurrentUser)
	httpbase.SetCurrentUserUUID(c, claims.UUID)
	httpbase.SetCurrentJWTSessionID(c, claims.ID)
	httpbase.SetAuthType(c, httpbase.AuthTypeJwt)
	httpbase.SetAccessToken(c, token)
	return true, nil
}

// isValidAccessToken establishes identity only for tokens accepted by the route's authentication scope.
func isValidAccessToken(c *gin.Context, userSvcClient rpc.UserSvcClient, token string, allowInferenceKey bool) (bool, error) {
	return isValidAccessTokenWithVerifier(c, userSvcClient, nil, token, allowInferenceKey)
}

func isValidAccessTokenWithVerifier(c *gin.Context, userSvcClient rpc.UserSvcClient, verify AccessTokenVerifier, token string, allowInferenceKey bool) (bool, error) {
	var (
		user *types.CheckAccessTokenResp
		err  error
	)
	if verify != nil {
		user, err = verify(c.Request.Context(), token)
	} else {
		user, err = userSvcClient.VerifyByAccessToken(c.Request.Context(), token)
	}
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "verify access token error", slog.Any("error", err))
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
			httpbase.SetCurrentTokenPermission(c, user.Permission)
			return true
		case types.AccessTokenAppMirror:
			httpbase.SetCurrentUser(c, user.Username)
			httpbase.SetCurrentUserUUID(c, user.UserUUID)
			httpbase.SetCurrentNamespaceUUID(c, user.NSUUID)
			httpbase.SetAccessToken(c, token)
			httpbase.SetAuthType(c, httpbase.AuthTypeMultiSyncToken)
			httpbase.SetCurrentTokenName(c, user.TokenName)
			httpbase.SetCurrentTokenPermission(c, user.Permission)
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
			httpbase.SetCurrentTokenPermission(c, user.Permission)
			httpbase.SetCurrentTokenID(c, user.ID)
			httpbase.SetCurrentTokenType(c, user.TokenType)
			if user.QuotasLoaded {
				httpbase.SetAPIKeyQuotas(c, user.Quotas)
			}
			return true
		}
	}
	return false
}

// parseJWTToken validates the signature and claims before requiring an immutable user identity.
func parseJWTToken(signKey, tokenString string) (*types.JWTClaims, error) {
	if strings.TrimSpace(signKey) == "" {
		return nil, errorx.ErrInvalidAuthHeader
	}
	token, err := jwt.ParseWithClaims(tokenString, &types.JWTClaims{}, func(token *jwt.Token) (interface{}, error) {
		return []byte(signKey), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithStrictDecoding())
	if err != nil {
		return nil, errorx.ErrInvalidAuthHeader
	}

	if !token.Valid {
		return nil, errorx.ErrInvalidAuthHeader
	}

	claims, ok := token.Claims.(*types.JWTClaims)
	if ok {
		if claims.UUID == "" || len(claims.Audience) != 0 {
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
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("OpenCSG"), jwt.WithAudience(types.GitReadJWTAudience), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithStrictDecoding())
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

func hasCustomUIAgentJWTAudience(tokenString string) bool {
	if strings.Count(tokenString, ".") != 2 {
		return false
	}
	claims := new(jwt.RegisteredClaims)
	if _, _, err := jwt.NewParser().ParseUnverified(tokenString, claims); err != nil {
		return false
	}
	return slices.Contains(claims.Audience, types.CustomUIAgentJWTAudience)
}

func authenticateCustomUIAgentJWT(c *gin.Context, cfg *config.Config, deps authenticatorDependencies, token string) (bool, error) {
	if cfg == nil || strings.TrimSpace(cfg.JWT.SigningKey) == "" || deps.customUIAgentTarget == nil {
		return false, errorx.ErrInvalidAuthHeader
	}
	routeAgentID, ok := deps.customUIAgentTarget(c)
	routeAgentID = strings.TrimSpace(routeAgentID)
	if !ok || routeAgentID == "" {
		return false, errorx.ErrInvalidAuthHeader
	}
	if err := checkJWTBlacklist(c.Request.Context(), deps.redis, deps.redisInitErr, token); err != nil {
		if errors.Is(err, errorx.ErrInvalidAuthHeader) {
			return false, errorx.ErrInvalidAuthHeader
		}
		return false, err
	}
	claims := new(types.CustomUIAgentJWTClaims)
	parsed, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (interface{}, error) {
		return []byte(cfg.JWT.SigningKey), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("OpenCSG"), jwt.WithAudience(types.CustomUIAgentJWTAudience), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithStrictDecoding())
	if err != nil || !parsed.Valid || strings.TrimSpace(claims.Subject) == "" || strings.TrimSpace(claims.AgentContentID) == "" {
		return false, errorx.ErrInvalidAuthHeader
	}
	if claims.AgentContentID != routeAgentID {
		return false, errorx.ErrInvalidAuthHeader
	}
	c.Set(jwtIssuedAtKey, issuedAtUnix(claims.IssuedAt))
	if claims.Username != "" {
		httpbase.SetCurrentUser(c, claims.Username)
	}
	httpbase.SetCurrentUserUUID(c, claims.Subject)
	if claims.ID != "" {
		httpbase.SetCurrentJWTSessionID(c, claims.ID)
	}
	httpbase.SetCustomUIAgentContentID(c, claims.AgentContentID)
	httpbase.SetAuthType(c, httpbase.AuthTypeCustomUIAgentJwt)
	return true, nil
}

func hasOAuthAccessJWTAudience(tokenString string) bool {
	if strings.Count(tokenString, ".") != 2 {
		return false
	}
	claims := new(jwt.RegisteredClaims)
	tok, _, err := jwt.NewParser().ParseUnverified(tokenString, claims)
	if err != nil {
		return false
	}
	if typ, _ := tok.Header["typ"].(string); typ == types.OAuthAccessJWTTyp {
		return true
	}
	return slices.Contains(claims.Audience, types.OAuthAccessJWTAudience)
}

func authenticateOAuthAccessJWT(c *gin.Context, cfg *config.Config, deps authenticatorDependencies, token string) (bool, error) {
	if cfg == nil {
		return false, errorx.ErrInvalidAuthHeader
	}
	key, err := types.DeriveOAuthSubkey(cfg.EffectiveOAuthSigningKey(), types.OAuthHKDFInfoAccessJWT, nil)
	if err != nil {
		return false, errorx.ErrInvalidAuthHeader
	}
	issuer := cfg.EffectiveOAuthIssuer()
	if issuer == "" {
		return false, errorx.ErrInvalidAuthHeader
	}
	claims := new(types.OAuthAccessJWTClaims)
	parsed, err := jwt.ParseWithClaims(token, claims, func(tok *jwt.Token) (any, error) {
		if typ, _ := tok.Header["typ"].(string); typ != types.OAuthAccessJWTTyp {
			return nil, errors.New("unexpected oauth access token typ")
		}
		return key, nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(issuer), jwt.WithAudience(types.OAuthAccessJWTAudience), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithStrictDecoding())
	if err != nil || !parsed.Valid || strings.TrimSpace(claims.Subject) == "" || strings.TrimSpace(claims.SessionID) == "" || strings.TrimSpace(claims.ID) == "" || claims.AuthTime <= 0 {
		return false, errorx.ErrInvalidAuthHeader
	}
	if err := verifyOAuthTokenRevocationAndSession(c.Request.Context(), cfg, deps, claims); err != nil {
		return false, err
	}
	// Anchor CheckTokenIdentity to session auth_time so refresh never bypasses global revocation cutoff.
	c.Set(jwtIssuedAtKey, claims.AuthTime)
	if claims.Username != "" {
		httpbase.SetCurrentUser(c, claims.Username)
	}
	httpbase.SetCurrentUserUUID(c, claims.Subject)
	httpbase.SetCurrentNamespaceUUID(c, claims.Subject)
	httpbase.SetCurrentOAuthClientID(c, claims.ClientID)
	httpbase.SetCurrentOAuthScope(c, claims.Scope)
	httpbase.SetCurrentOAuthSessionID(c, claims.SessionID)
	httpbase.SetAuthType(c, httpbase.AuthTypeOAuthAccessToken)
	httpbase.SetAccessToken(c, token)
	return true, nil
}

func verifyOAuthTokenRevocationAndSession(ctx context.Context, cfg *config.Config, deps authenticatorDependencies, claims *types.OAuthAccessJWTClaims) error {
	if deps.redisInitErr != nil || deps.redis == nil {
		return cache.ErrJWTRevocationUnavailable
	}
	atRevoked, err := deps.redis.Exists(ctx, types.OAuthATRevokedKeyPrefix+claims.ID)
	if err != nil {
		return cache.ErrJWTRevocationUnavailable
	}
	if atRevoked > 0 {
		return errorx.ErrInvalidAuthHeader
	}
	sessionKey := types.OAuthSessionActiveKeyPrefix + claims.SessionID
	cachedStatus, err := deps.redis.Get(ctx, sessionKey)
	if err == nil {
		if cachedStatus == types.OAuthSessionStatusActive {
			return nil
		}
		return errorx.ErrInvalidAuthHeader
	}
	if !errors.Is(err, redis.Nil) {
		return cache.ErrJWTRevocationUnavailable
	}
	if deps.users == nil {
		return cache.ErrJWTRevocationUnavailable
	}
	verifyResp, rpcErr := deps.users.VerifyOAuthSession(ctx, claims.SessionID)
	if rpcErr != nil {
		return rpcErr
	}
	if verifyResp == nil || !verifyResp.Active {
		_ = deps.redis.SetEx(ctx, sessionKey, types.OAuthSessionStatusRevoked, types.OAuthRevokedCacheTTL)
		return errorx.ErrInvalidAuthHeader
	}
	// Only backfill "active" when the key is still absent so a concurrent revocation tombstone is never overwritten.
	_, _ = deps.redis.SetNX(ctx, sessionKey, types.OAuthSessionStatusActive, config.OAuthSessionCacheTTL)
	return nil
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
		httpbase.SetCurrentTokenPermission(c, user.Permission)
	}
	return true, nil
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
		if authType != httpbase.AuthTypeAccessToken &&
			authType != httpbase.AuthTypeAgentAccessToken &&
			authType != httpbase.AuthTypeOAuthAccessToken {
			httpbase.UnauthorizedError(c, errorx.ErrNeedAccessToken)
			c.Abort()
			return
		}
		c.Next()
	}
}

type MiddlewareCollection struct {
	EmailVerification EmailVerificationLimiter

	Auth struct {
		// only can be accessed by api key
		NeedAPIKey gin.HandlerFunc
		// user need to login first
		NeedLogin gin.HandlerFunc
		// PlatformAdmin validates administrator access for the supplied permission requirements.
		// An empty list denies access. AdminPermissionAny preserves business authorization.
		PlatformAdmin func(...types.AdminPermission) gin.HandlerFunc
		// OptionalPlatformAdmin marks platform administrators without rejecting other callers.
		OptionalPlatformAdmin func(...types.AdminPermission) gin.HandlerFunc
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
		// Check if license is active (legacy behavior returns HTTP 200 {"data":null} on inactive license)
		Check gin.HandlerFunc
		// StrictCheck rejects inactive licenses with 403 Forbidden (Cache-Control: no-store)
		StrictCheck gin.HandlerFunc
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
