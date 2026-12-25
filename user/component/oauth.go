package component

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const (
	oauthFlowUsedKeyPrefix    = "oauth:flow:used:"
	oauthCodeKeyPrefix        = "oauth:code:"
	oauthCodeTTL              = 2 * time.Minute
	oauthVerifySessionTimeout = 3 * time.Second
	oauthRefreshTokenPrefix   = "csg_rt_"
	oauthClientIDPrefix       = "csg_cid_"
	oauthClientSecretPrefix   = "csg_cs_"
	oauthCodeConsumeLuaScript = `
local v = redis.call("GET", KEYS[1])
if not v then
	return {"missing", ""}
end
if string.sub(v, 1, 5) == "used:" then
	return {"replayed", string.sub(v, 6)}
end
local pttl = redis.call("PTTL", KEYS[1])
if pttl <= 0 then
	pttl = tonumber(ARGV[2])
end
redis.call("SET", KEYS[1], "used:" .. ARGV[1], "PX", pttl)
return {"ok", v}
`
)

// OAuthProtocolError models RFC 6749 / OAuth 2.1 structured error responses.
type OAuthProtocolError struct {
	HTTPStatus         int
	Code               string
	Description        string
	BasicAuthChallenge bool
	RedirectURL        string
}

func (e *OAuthProtocolError) Error() string {
	if e.Description != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Description)
	}
	return e.Code
}

type OAuthComponent interface {
	Metadata(ctx context.Context) (*types.OAuthMetadata, error)
	Authorize(ctx context.Context, req types.OAuthAuthorizeReq) (*types.OAuthAuthorizeResult, error)
	AuthorizeContext(ctx context.Context, flowToken string) (*types.OAuthAuthorizeContextResp, error)
	AuthorizeDecision(ctx context.Context, userUUID string, req types.OAuthAuthorizeDecisionReq) (*types.OAuthAuthorizeDecisionResp, error)
	Token(ctx context.Context, req types.OAuthTokenReq) (*types.OAuthTokenResp, error)
	Revoke(ctx context.Context, req types.OAuthRevokeReq) error
	VerifySession(ctx context.Context, sessionID string) (*types.OAuthSessionVerifyResp, error)
	RevokeSessionInternal(ctx context.Context, sessionID, reason string) error
	RevokeUserSessions(ctx context.Context, userUUID, reason string) error
	AdminListClients(ctx context.Context, keyword string, per, page int) (*types.AdminListOAuthClientsResp, error)
	AdminCreateClient(ctx context.Context, req types.AdminCreateOAuthClientReq) (*types.AdminCreateOAuthClientResp, error)
	AdminUpdateClient(ctx context.Context, clientID string, req types.AdminUpdateOAuthClientReq) (*types.OAuthClientItem, error)
	AdminRotateClientSecret(ctx context.Context, clientID string) (*types.AdminRotateOAuthClientSecretResp, error)
}

type oauthCodePayload struct {
	ClientID      string `json:"client_id"`
	RedirectURI   string `json:"redirect_uri"`
	CodeChallenge string `json:"code_challenge"`
	UserUUID      string `json:"user_uuid"`
	Scope         string `json:"scope"`
	Resource      string `json:"resource,omitempty"`
}

type oauthComponentImpl struct {
	cfg        *config.Config
	oauthStore database.OAuthStore
	userStore  database.UserStore
	rc         cache.RedisClient
	now        func() time.Time
	verifySF   singleflight.Group
}

func NewOAuthComponent(cfg *config.Config, rc cache.RedisClient) (OAuthComponent, error) {
	if cfg == nil {
		return nil, errors.New("oauth config is required")
	}
	if rc == nil && strings.TrimSpace(cfg.Redis.Endpoint) != "" {
		var err error
		rc, err = cache.NewAutoReconnectCache(context.Background(), cache.RedisConfig{
			Addr:         cfg.Redis.Endpoint,
			Username:     cfg.Redis.User,
			Password:     cfg.Redis.Password,
			MaxRetries:   cfg.Redis.MaxRetries,
			MinIdleConns: cfg.Redis.MinIdleConnections,
		})
		if err != nil {
			slog.Error("failed to initialize oauth redis cache", slog.Any("error", err))
		}
	}
	return NewOAuthComponentWithDeps(cfg, database.NewOAuthStore(), database.NewUserStore(), rc), nil
}

func NewOAuthComponentWithDeps(cfg *config.Config, oauthStore database.OAuthStore, userStore database.UserStore, rc cache.RedisClient) OAuthComponent {
	return &oauthComponentImpl{
		cfg:        cfg,
		oauthStore: oauthStore,
		userStore:  userStore,
		rc:         rc,
		now:        time.Now,
	}
}

func (c *oauthComponentImpl) currentTime() time.Time {
	if c.now != nil {
		return c.now().UTC()
	}
	return time.Now().UTC()
}

func (c *oauthComponentImpl) Metadata(_ context.Context) (*types.OAuthMetadata, error) {
	issuer := c.cfg.EffectiveOAuthIssuer()
	if issuer == "" {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "oauth issuer is not configured"}
	}
	return &types.OAuthMetadata{
		Issuer:                                     issuer,
		AuthorizationEndpoint:                      issuer + "/api/v1/oauth/authorize",
		TokenEndpoint:                              issuer + "/api/v1/oauth/token",
		RevocationEndpoint:                         issuer + "/api/v1/oauth/revoke",
		ResponseTypesSupported:                     []string{"code"},
		GrantTypesSupported:                        []string{"authorization_code", "refresh_token"},
		CodeChallengeMethodsSupported:              []string{"S256"},
		TokenEndpointAuthMethodsSupported:          []string{"none", "client_secret_basic", "client_secret_post"},
		AuthorizationResponseIssParameterSupported: true,
		ScopesSupported:                            []string{types.OAuthDefaultScope},
	}, nil
}

func (c *oauthComponentImpl) Authorize(ctx context.Context, req types.OAuthAuthorizeReq) (*types.OAuthAuthorizeResult, error) {
	client, err := c.lookupActiveClient(ctx, req.ClientID)
	if err != nil {
		return nil, err
	}
	if !matchesRegisteredRedirectURI(req.RedirectURI, client.RedirectURIs, client.ClientType == types.OAuthClientTypePublic) {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "invalid redirect_uri"}
	}
	issuer := c.cfg.EffectiveOAuthIssuer()
	if issuer == "" {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "oauth issuer is not configured"}
	}
	if req.ResponseType != "code" {
		return nil, c.redirectAuthError(oauthAuthErrorParams{
			redirectURI: req.RedirectURI,
			code:        "unsupported_response_type",
			description: "response_type must be code",
			state:       req.State,
			issuer:      issuer,
		})
	}
	if req.CodeChallengeMethod != "S256" || !isValidPKCEChallenge(req.CodeChallenge) {
		return nil, c.redirectAuthError(oauthAuthErrorParams{
			redirectURI: req.RedirectURI,
			code:        "invalid_request",
			description: "PKCE S256 code_challenge is required",
			state:       req.State,
			issuer:      issuer,
		})
	}
	scope, err := resolveRequestedScope(req.Scope, client.AllowedScopes)
	if err != nil {
		return nil, c.redirectAuthError(oauthAuthErrorParams{
			redirectURI: req.RedirectURI,
			code:        "invalid_scope",
			description: err.Error(),
			state:       req.State,
			issuer:      issuer,
		})
	}
	flowToken, err := c.signFlowToken(client, req, scope, issuer)
	if err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to initialize authorization flow"}
	}
	consentURL, err := url.Parse(c.cfg.EffectiveOAuthPortalConsentURL())
	if err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "invalid portal consent url"}
	}
	q := consentURL.Query()
	q.Set("flow_token", flowToken)
	consentURL.RawQuery = q.Encode()
	return &types.OAuthAuthorizeResult{RedirectURL: consentURL.String()}, nil
}

func (c *oauthComponentImpl) AuthorizeContext(ctx context.Context, flowToken string) (*types.OAuthAuthorizeContextResp, error) {
	claims, err := c.parseFlowToken(flowToken)
	if err != nil {
		return nil, err
	}
	if err := c.ensureFlowNotUsed(ctx, claims.ID); err != nil {
		return nil, err
	}
	client, err := c.lookupActiveClient(ctx, claims.ClientID)
	if err != nil {
		return nil, err
	}
	if !matchesRegisteredRedirectURI(claims.RedirectURI, client.RedirectURIs, client.ClientType == types.OAuthClientTypePublic) {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "invalid redirect_uri"}
	}
	origin, err := extractRedirectOrigin(claims.RedirectURI)
	if err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "invalid redirect_uri"}
	}
	expiresIn := int64(time.Until(claims.ExpiresAt.Time).Seconds())
	if c.now != nil {
		expiresIn = int64(claims.ExpiresAt.Time.Sub(c.currentTime()).Seconds())
	}
	if expiresIn < 0 {
		expiresIn = 0
	}
	clientName := client.Name
	if clientName == "" {
		clientName = claims.ClientName
	}
	return &types.OAuthAuthorizeContextResp{
		ClientID:       client.ClientID,
		ClientName:     clientName,
		RedirectOrigin: origin,
		Scopes:         strings.Fields(claims.Scope),
		ExpiresIn:      expiresIn,
	}, nil
}

func (c *oauthComponentImpl) AuthorizeDecision(ctx context.Context, userUUID string, req types.OAuthAuthorizeDecisionReq) (*types.OAuthAuthorizeDecisionResp, error) {
	claims, err := c.parseFlowToken(req.FlowToken)
	if err != nil {
		return nil, err
	}
	client, err := c.lookupActiveClient(ctx, claims.ClientID)
	if err != nil {
		return nil, err
	}
	if !matchesRegisteredRedirectURI(claims.RedirectURI, client.RedirectURIs, client.ClientType == types.OAuthClientTypePublic) {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "invalid redirect_uri"}
	}
	if _, err := c.verifyActiveUser(ctx, userUUID); err != nil {
		return nil, err
	}
	remaining := claims.ExpiresAt.Time.Sub(c.currentTime())
	if remaining <= 0 {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "authorization flow expired"}
	}
	if err := c.consumeFlowToken(ctx, claims.ID, remaining); err != nil {
		return nil, err
	}
	issuer := c.cfg.EffectiveOAuthIssuer()
	if !req.Approved {
		return &types.OAuthAuthorizeDecisionResp{
			RedirectURL: buildOAuthCallbackURL(claims.RedirectURI, url.Values{"error": {"access_denied"}}, claims.State, issuer),
		}, nil
	}
	rawCode, err := generateRandomToken(32)
	if err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to generate authorization code"}
	}
	payloadBytes, err := json.Marshal(oauthCodePayload{
		ClientID:      claims.ClientID,
		RedirectURI:   claims.RedirectURI,
		CodeChallenge: claims.CodeChallenge,
		UserUUID:      userUUID,
		Scope:         claims.Scope,
		Resource:      claims.Resource,
	})
	if err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to encode authorization code"}
	}
	if c.rc == nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusServiceUnavailable, Code: "temporarily_unavailable", Description: "oauth state store unavailable"}
	}
	if err := c.rc.SetEx(ctx, oauthCodeKeyPrefix+sha256Hex(rawCode), string(payloadBytes), oauthCodeTTL); err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusServiceUnavailable, Code: "temporarily_unavailable", Description: "oauth state store unavailable"}
	}
	return &types.OAuthAuthorizeDecisionResp{
		RedirectURL: buildOAuthCallbackURL(claims.RedirectURI, url.Values{"code": {rawCode}}, claims.State, issuer),
	}, nil
}

func (c *oauthComponentImpl) Token(ctx context.Context, req types.OAuthTokenReq) (*types.OAuthTokenResp, error) {
	client, err := c.authenticateClient(ctx, req.OAuthClientAuth)
	if err != nil {
		return nil, err
	}
	switch req.GrantType {
	case "authorization_code":
		return c.exchangeAuthorizationCode(ctx, client, req)
	case "refresh_token":
		return c.exchangeRefreshToken(ctx, client, req)
	default:
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "unsupported_grant_type", Description: "supported grant types are authorization_code and refresh_token"}
	}
}

func (c *oauthComponentImpl) exchangeAuthorizationCode(ctx context.Context, client *database.OAuthClient, req types.OAuthTokenReq) (*types.OAuthTokenResp, error) {
	if strings.TrimSpace(req.Code) == "" || strings.TrimSpace(req.RedirectURI) == "" || !isValidPKCEVerifier(req.CodeVerifier) {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "code, redirect_uri, and valid code_verifier are required"}
	}
	if c.rc == nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusServiceUnavailable, Code: "temporarily_unavailable", Description: "oauth state store unavailable"}
	}
	sessionID := uuid.NewString()
	status, rawVal, err := c.consumeAuthCodeAtomic(ctx, req.Code, sessionID)
	if err != nil {
		return nil, err
	}
	if status == "replayed" {
		if rawVal != "" {
			if _, revErr := c.oauthStore.RevokeSession(ctx, rawVal, "authorization_code_replay"); revErr != nil {
				slog.ErrorContext(ctx, "failed to revoke replayed oauth session", slog.String("session_id", rawVal), slog.Any("error", revErr))
			}
			c.cacheSessionStatus(ctx, rawVal, types.OAuthSessionStatusRevoked, types.OAuthRevokedCacheTTL)
		}
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "authorization code already used"}
	}
	if status != "ok" {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "invalid or expired authorization code"}
	}
	var payload oauthCodePayload
	if err := json.Unmarshal([]byte(rawVal), &payload); err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "invalid authorization code"}
	}
	if payload.ClientID != client.ClientID || payload.RedirectURI != req.RedirectURI ||
		!matchesRegisteredRedirectURI(req.RedirectURI, client.RedirectURIs, client.ClientType == types.OAuthClientTypePublic) ||
		!verifyPKCES256(req.CodeVerifier, payload.CodeChallenge) {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "authorization code validation failed"}
	}
	user, err := c.verifyActiveUser(ctx, payload.UserUUID)
	if err != nil {
		return nil, err
	}
	now := c.currentTime()
	authTime, err := c.resolveAuthTimeAfterCutoff(ctx, user, now)
	if err != nil {
		var protoErr *OAuthProtocolError
		if errors.As(err, &protoErr) {
			return nil, protoErr
		}
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to verify account credential state"}
	}
	rawRefresh, err := generateRandomToken(32)
	if err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to generate refresh token"}
	}
	refreshToken := oauthRefreshTokenPrefix + rawRefresh
	sessionExp := now.Add(config.OAuthSessionMaxTTL)
	refreshExp := now.Add(config.OAuthRefreshTokenTTL)
	if refreshExp.After(sessionExp) {
		refreshExp = sessionExp
	}
	session := &database.OAuthSession{
		ID:         sessionID,
		UserUUID:   user.UUID,
		ClientID:   client.ClientID,
		Scopes:     payload.Scope,
		Resource:   payload.Resource,
		Status:     types.OAuthSessionStatusActive,
		LastUsedAt: now,
		ExpiresAt:  sessionExp,
	}
	session.CreatedAt = authTime
	session.UpdatedAt = now
	refreshRow := &database.OAuthRefreshToken{
		TokenHash: sha256Hex(refreshToken),
		SessionID: sessionID,
		Status:    types.OAuthRefreshTokenStatusActive,
		ExpiresAt: refreshExp,
		CreatedAt: now,
	}
	if err := c.oauthStore.CreateSessionWithRefreshToken(ctx, session, refreshRow); err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to create oauth session"}
	}
	// Guard against concurrent authorization-code replay (or concurrent ban/revocation)
	// that wrote a "revoked" tombstone into Redis before this DB insert completed.
	if revoked := c.claimNewSessionActiveOrRevoke(ctx, sessionID); revoked {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "authorization code already used"}
	}
	accessToken, expiresIn, err := c.signAccessToken(user, session, payload.Scope, now)
	if err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to sign access token"}
	}
	return &types.OAuthTokenResp{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    expiresIn,
		RefreshToken: refreshToken,
		Scope:        payload.Scope,
	}, nil
}

func (c *oauthComponentImpl) exchangeRefreshToken(ctx context.Context, client *database.OAuthClient, req types.OAuthTokenReq) (*types.OAuthTokenResp, error) {
	if strings.TrimSpace(req.RefreshToken) == "" {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "refresh_token is required"}
	}
	oldHash := sha256Hex(req.RefreshToken)
	var (
		resp             *types.OAuthTokenResp
		committedErr     *OAuthProtocolError
		revokedSessionID string
		activeSessionID  string
	)

	err := c.oauthStore.RunRefreshTx(ctx, oldHash, func(txCtx context.Context, state *database.OAuthRefreshRotationState, ops database.OAuthRefreshTxOps) error {
		user, grantedScope, revErr, txErr := c.validateRefreshSession(txCtx, client, req, state, ops)
		if txErr != nil {
			return txErr
		}
		if revErr != nil {
			revokedSessionID = state.Session.ID
			committedErr = revErr
			return nil
		}

		switch state.Token.Status {
		case types.OAuthRefreshTokenStatusActive:
			rotated, rotErr := c.rotateActiveRefreshToken(txCtx, user, grantedScope, req, state, ops)
			if rotErr != nil {
				return rotErr
			}
			resp = rotated
			activeSessionID = state.Session.ID
			return nil

		case types.OAuthRefreshTokenStatusRotated:
			replayed, revErr, rotErr := c.handleRotatedRefreshToken(txCtx, req, state, ops)
			if rotErr != nil {
				return rotErr
			}
			if revErr != nil {
				revokedSessionID = state.Session.ID
				committedErr = revErr
				return nil
			}
			resp = replayed
			activeSessionID = state.Session.ID
			return nil

		default:
			return &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "refresh token is revoked"}
		}
	})
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "invalid refresh token"}
		}
		var protoErr *OAuthProtocolError
		if errors.As(err, &protoErr) {
			return nil, protoErr
		}
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to refresh token"}
	}
	if revokedSessionID != "" {
		c.cacheSessionStatus(ctx, revokedSessionID, types.OAuthSessionStatusRevoked, types.OAuthRevokedCacheTTL)
	}
	if committedErr != nil {
		return nil, committedErr
	}
	if activeSessionID != "" {
		c.cacheSessionActiveIfAbsent(ctx, activeSessionID, config.OAuthSessionCacheTTL)
	}
	return resp, nil
}

// validateRefreshSession checks client binding, session liveness, user status, and cutoff.
// A non-nil revokedErr signals that ops.RevokeSession succeeded and the transaction must commit
// before returning the error to the caller; a non-nil err aborts and rolls back the transaction.
func (c *oauthComponentImpl) validateRefreshSession(
	txCtx context.Context,
	client *database.OAuthClient,
	req types.OAuthTokenReq,
	state *database.OAuthRefreshRotationState,
	ops database.OAuthRefreshTxOps,
) (*database.User, string, *OAuthProtocolError, error) {
	session := state.Session
	if session.ClientID != client.ClientID {
		return nil, "", nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "refresh token does not belong to client"}
	}
	if session.Status != types.OAuthSessionStatusActive || !session.ExpiresAt.After(state.Now) {
		return nil, "", nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "refresh token session is expired or revoked"}
	}
	user, uErr := c.verifyActiveUser(txCtx, session.UserUUID)
	if uErr != nil {
		var protoErr *OAuthProtocolError
		if errors.As(uErr, &protoErr) && protoErr.Code == "invalid_grant" {
			if revErr := ops.RevokeSession(txCtx, "account_inactive"); revErr != nil {
				return nil, "", nil, revErr
			}
			return nil, "", &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "account is no longer active"}, nil
		}
		return nil, "", nil, uErr
	}
	if idErr := c.userStore.CheckTokenIdentity(txCtx, user.UUID, session.CreatedAt.Unix()); idErr != nil {
		if errors.Is(idErr, errorx.ErrInvalidJWT) {
			if revErr := ops.RevokeSession(txCtx, "global_revocation_cutoff"); revErr != nil {
				return nil, "", nil, revErr
			}
			return nil, "", &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "session revoked by account security cutoff"}, nil
		}
		return nil, "", nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to verify account credential state"}
	}
	grantedScope, sErr := resolveRefreshScope(req.Scope, session.Scopes)
	if sErr != nil {
		return nil, "", nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_scope", Description: sErr.Error()}
	}
	return user, grantedScope, nil, nil
}

func (c *oauthComponentImpl) rotateActiveRefreshToken(
	txCtx context.Context,
	user *database.User,
	grantedScope string,
	req types.OAuthTokenReq,
	state *database.OAuthRefreshRotationState,
	ops database.OAuthRefreshTxOps,
) (*types.OAuthTokenResp, error) {
	session := state.Session
	if !state.Token.ExpiresAt.After(state.Now) {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "refresh token expired"}
	}
	newRaw, genErr := generateRandomToken(32)
	if genErr != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to generate refresh token"}
	}
	newRefresh := oauthRefreshTokenPrefix + newRaw
	accessToken, expiresIn, signErr := c.signAccessToken(user, session, grantedScope, state.Now)
	if signErr != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to sign access token"}
	}
	candidate := &types.OAuthTokenResp{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    expiresIn,
		RefreshToken: newRefresh,
		Scope:        grantedScope,
	}
	idempCipher, encErr := c.encryptIdempPayload(req.RefreshToken, candidate)
	if encErr != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to persist rotation state"}
	}
	newExp := state.Now.Add(config.OAuthRefreshTokenTTL)
	if newExp.After(session.ExpiresAt) {
		newExp = session.ExpiresAt
	}
	if commitErr := ops.CommitRotation(txCtx, database.OAuthRefreshCommitParams{
		NewTokenHash:   sha256Hex(newRefresh),
		NewExpiresAt:   newExp,
		IdempPayload:   idempCipher,
		IdempExpiresAt: state.Now.Add(config.OAuthRefreshGraceWindow),
	}); commitErr != nil {
		return nil, commitErr
	}
	return candidate, nil
}

func (c *oauthComponentImpl) handleRotatedRefreshToken(
	txCtx context.Context,
	req types.OAuthTokenReq,
	state *database.OAuthRefreshRotationState,
	ops database.OAuthRefreshTxOps,
) (*types.OAuthTokenResp, *OAuthProtocolError, error) {
	token := state.Token
	withinGrace := state.LatestActiveTokenID > 0 &&
		!state.ChildUsed &&
		len(token.IdempPayload) > 0 &&
		!state.Now.After(token.IdempExpiresAt)
	if withinGrace {
		cached, decErr := c.decryptIdempPayload(req.RefreshToken, token.IdempPayload)
		if decErr == nil {
			return cached, nil, nil
		}
	}
	if revErr := ops.RevokeSession(txCtx, "refresh_token_reuse"); revErr != nil {
		return nil, nil, revErr
	}
	return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "refresh token reuse detected"}, nil
}

func (c *oauthComponentImpl) Revoke(ctx context.Context, req types.OAuthRevokeReq) error {
	client, err := c.authenticateClient(ctx, req.OAuthClientAuth)
	if err != nil {
		return err
	}
	rawToken := strings.TrimSpace(req.Token)
	if rawToken == "" {
		return nil
	}
	if req.TokenTypeHint != "access_token" {
		if revoked, err := c.tryRevokeRefreshToken(ctx, client.ClientID, rawToken); err != nil {
			return err
		} else if revoked {
			return nil
		}
	}
	if revoked, err := c.tryRevokeAccessToken(ctx, client.ClientID, rawToken); err != nil {
		return err
	} else if revoked {
		return nil
	}
	if req.TokenTypeHint == "access_token" {
		if _, err := c.tryRevokeRefreshToken(ctx, client.ClientID, rawToken); err != nil {
			return err
		}
	}
	return nil
}

func (c *oauthComponentImpl) VerifySession(ctx context.Context, sessionID string) (*types.OAuthSessionVerifyResp, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return &types.OAuthSessionVerifyResp{Active: false}, nil
	}
	v, err, _ := c.verifySF.Do(sessionID, func() (any, error) {
		// Detach from the first caller's cancellation so one client abort never fails coalesced callers.
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), oauthVerifySessionTimeout)
		defer cancel()
		session, err := c.oauthStore.FindSessionByID(sfCtx, sessionID)
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			c.cacheSessionStatus(sfCtx, sessionID, types.OAuthSessionStatusRevoked, types.OAuthRevokedCacheTTL)
			return &types.OAuthSessionVerifyResp{Active: false, SessionID: sessionID}, nil
		}
		if err != nil {
			return nil, err
		}
		active := session.Status == types.OAuthSessionStatusActive && session.ExpiresAt.After(c.currentTime())
		if active && c.userStore != nil {
			if idErr := c.userStore.CheckTokenIdentity(sfCtx, session.UserUUID, session.CreatedAt.Unix()); idErr != nil {
				if !errors.Is(idErr, errorx.ErrInvalidJWT) {
					return nil, idErr
				}
				if _, revErr := c.oauthStore.RevokeSession(sfCtx, sessionID, "account_credential_revoked"); revErr != nil {
					slog.WarnContext(sfCtx, "failed to lazily revoke stale oauth session", slog.String("session_id", sessionID), slog.Any("error", revErr))
				}
				active = false
			}
		}
		if active {
			c.cacheSessionActiveIfAbsent(sfCtx, sessionID, config.OAuthSessionCacheTTL)
		} else {
			c.cacheSessionStatus(sfCtx, sessionID, types.OAuthSessionStatusRevoked, types.OAuthRevokedCacheTTL)
		}
		return &types.OAuthSessionVerifyResp{Active: active, SessionID: session.ID, UserUUID: session.UserUUID}, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*types.OAuthSessionVerifyResp), nil
}

func (c *oauthComponentImpl) RevokeSessionInternal(ctx context.Context, sessionID, reason string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return errorx.ReqParamInvalid(errors.New("session_id is required"), nil)
	}
	if strings.TrimSpace(reason) == "" {
		reason = "admin_revoke"
	}
	if _, err := c.oauthStore.RevokeSession(ctx, sessionID, reason); err != nil {
		return err
	}
	c.cacheSessionStatus(ctx, sessionID, types.OAuthSessionStatusRevoked, types.OAuthRevokedCacheTTL)
	return nil
}

func (c *oauthComponentImpl) RevokeUserSessions(ctx context.Context, userUUID, reason string) error {
	sessionIDs, err := c.oauthStore.RevokeUserSessions(ctx, userUUID, reason)
	if err != nil {
		return err
	}
	cacheRevokedOAuthSessions(ctx, c.rc, sessionIDs)
	return nil
}

func cacheRevokedOAuthSessions(ctx context.Context, rc cache.RedisClient, sessionIDs []string) {
	if rc == nil {
		return
	}
	for _, sid := range sessionIDs {
		if sid == "" {
			continue
		}
		if err := rc.SetEx(ctx, types.OAuthSessionActiveKeyPrefix+sid, types.OAuthSessionStatusRevoked, types.OAuthRevokedCacheTTL); err != nil {
			slog.WarnContext(ctx, "failed to write revoked oauth session tombstone", slog.String("session_id", sid), slog.Any("error", err))
		}
	}
}

func (c *userComponentImpl) revokeDeletedUserOAuthSessions(ctx context.Context, userUUID, reason string) {
	if c.oauthStore == nil || userUUID == "" {
		return
	}
	sids, err := c.oauthStore.RevokeUserSessions(ctx, userUUID, reason)
	if err != nil {
		slog.WarnContext(ctx, "failed to revoke oauth sessions after user deletion",
			slog.String("user_uuid", userUUID), slog.String("reason", reason), slog.Any("error", err))
		return
	}
	cacheRevokedOAuthSessions(ctx, c.cache, sids)
}

func (c *oauthComponentImpl) AdminListClients(ctx context.Context, keyword string, per, page int) (*types.AdminListOAuthClientsResp, error) {
	rows, total, err := c.oauthStore.ListClients(ctx, keyword, per, page)
	if err != nil {
		return nil, err
	}
	items := make([]types.OAuthClientItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, toOAuthClientItem(row))
	}
	return &types.AdminListOAuthClientsResp{
		Items: items,
		Total: total,
	}, nil
}

func (c *oauthComponentImpl) AdminCreateClient(ctx context.Context, req types.AdminCreateOAuthClientReq) (*types.AdminCreateOAuthClientResp, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 128 {
		return nil, errorx.ReqParamInvalid(errors.New("name must be between 1 and 128 characters"), nil)
	}
	clientType := strings.TrimSpace(req.ClientType)
	if clientType != types.OAuthClientTypePublic && clientType != types.OAuthClientTypeConfidential {
		return nil, errorx.ReqParamInvalid(errors.New("client_type must be public or confidential"), nil)
	}
	clientID := strings.TrimSpace(req.ClientID)
	if clientID == "" {
		rawID, err := generateRandomToken(12)
		if err != nil {
			return nil, fmt.Errorf("generate oauth client_id: %w", err)
		}
		clientID = oauthClientIDPrefix + rawID
	} else if !isValidOAuthClientID(clientID) {
		return nil, errorx.ReqParamInvalid(errors.New("client_id must be 3-64 characters of letters, digits, '.', '_', or '-'"), nil)
	}
	if _, findErr := c.oauthStore.FindClientByClientID(ctx, clientID); findErr == nil {
		return nil, errorx.ReqParamInvalid(errors.New("client_id already exists"), nil)
	} else if !errors.Is(findErr, errorx.ErrDatabaseNoRows) {
		return nil, findErr
	}
	redirectURIs, err := sanitizeAdminRedirectURIs(req.RedirectURIs)
	if err != nil {
		return nil, errorx.ReqParamInvalid(err, nil)
	}
	allowedScopes := normalizeAdminAllowedScopes(req.AllowedScopes)
	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}

	var plainSecret, secretHash string
	if clientType == types.OAuthClientTypeConfidential {
		rawSecret, genErr := generateRandomToken(32)
		if genErr != nil {
			return nil, fmt.Errorf("generate oauth client_secret: %w", genErr)
		}
		plainSecret = oauthClientSecretPrefix + rawSecret
		secretHash = sha256Hex(plainSecret)
	}

	now := c.currentTime()
	row := &database.OAuthClient{
		ClientID:         clientID,
		Name:             name,
		ClientType:       clientType,
		ClientSecretHash: secretHash,
		RedirectURIs:     redirectURIs,
		AllowedScopes:    allowedScopes,
		IsActive:         isActive,
	}
	row.CreatedAt = now
	row.UpdatedAt = now
	if err := c.oauthStore.CreateClient(ctx, row); err != nil {
		if errors.Is(err, errorx.ErrDatabaseDuplicateKey) {
			return nil, errorx.ReqParamInvalid(errors.New("client_id already exists"), nil)
		}
		return nil, err
	}
	return &types.AdminCreateOAuthClientResp{
		Client:       toOAuthClientItem(*row),
		ClientSecret: plainSecret,
	}, nil
}

func (c *oauthComponentImpl) AdminUpdateClient(ctx context.Context, clientID string, req types.AdminUpdateOAuthClientReq) (*types.OAuthClientItem, error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return nil, errorx.ReqParamInvalid(errors.New("client_id is required"), nil)
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 128 {
		return nil, errorx.ReqParamInvalid(errors.New("name must be between 1 and 128 characters"), nil)
	}
	redirectURIs, err := sanitizeAdminRedirectURIs(req.RedirectURIs)
	if err != nil {
		return nil, errorx.ReqParamInvalid(err, nil)
	}
	existing, err := c.oauthStore.FindClientByClientID(ctx, clientID)
	if err != nil {
		return nil, err
	}
	existing.Name = name
	existing.RedirectURIs = redirectURIs
	if len(req.AllowedScopes) > 0 {
		existing.AllowedScopes = normalizeAdminAllowedScopes(req.AllowedScopes)
	} else if len(existing.AllowedScopes) == 0 {
		existing.AllowedScopes = []string{types.OAuthDefaultScope}
	}
	existing.IsActive = req.IsActive
	if err := c.oauthStore.UpdateClient(ctx, existing); err != nil {
		return nil, err
	}
	item := toOAuthClientItem(*existing)
	return &item, nil
}

func (c *oauthComponentImpl) AdminRotateClientSecret(ctx context.Context, clientID string) (*types.AdminRotateOAuthClientSecretResp, error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return nil, errorx.ReqParamInvalid(errors.New("client_id is required"), nil)
	}
	existing, err := c.oauthStore.FindClientByClientID(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if existing.ClientType != types.OAuthClientTypeConfidential {
		return nil, errorx.ReqParamInvalid(errors.New("only confidential clients have a client_secret"), nil)
	}
	rawSecret, err := generateRandomToken(32)
	if err != nil {
		return nil, fmt.Errorf("generate oauth client_secret: %w", err)
	}
	plainSecret := oauthClientSecretPrefix + rawSecret
	if err := c.oauthStore.UpdateClientSecretHash(ctx, clientID, sha256Hex(plainSecret)); err != nil {
		return nil, err
	}
	return &types.AdminRotateOAuthClientSecretResp{
		ClientID:     clientID,
		ClientSecret: plainSecret,
	}, nil
}

func toOAuthClientItem(row database.OAuthClient) types.OAuthClientItem {
	scopes := row.AllowedScopes
	if len(scopes) == 0 {
		scopes = []string{types.OAuthDefaultScope}
	}
	redirects := row.RedirectURIs
	if redirects == nil {
		redirects = []string{}
	}
	return types.OAuthClientItem{
		ID:            row.ID,
		ClientID:      row.ClientID,
		Name:          row.Name,
		ClientType:    row.ClientType,
		RedirectURIs:  redirects,
		AllowedScopes: scopes,
		IsActive:      row.IsActive,
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
	}
}

func isValidOAuthClientID(s string) bool {
	if len(s) < 3 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-') {
			return false
		}
	}
	return true
}

func sanitizeAdminRedirectURIs(rawList []string) ([]string, error) {
	cleaned := make([]string, 0, len(rawList))
	seen := make(map[string]struct{}, len(rawList))
	for _, raw := range rawList {
		uri := strings.TrimSpace(raw)
		if uri == "" {
			continue
		}
		if _, ok := parseSafeRedirectURI(uri); !ok {
			return nil, fmt.Errorf("invalid redirect_uri %q: must be https or loopback http without fragments or path traversal", uri)
		}
		if _, dup := seen[uri]; dup {
			continue
		}
		seen[uri] = struct{}{}
		cleaned = append(cleaned, uri)
	}
	if len(cleaned) == 0 {
		return nil, errors.New("at least one valid redirect_uri is required")
	}
	return cleaned, nil
}

func normalizeAdminAllowedScopes(rawList []string) []string {
	scopes := make([]string, 0, len(rawList))
	seen := make(map[string]struct{}, len(rawList))
	for _, raw := range rawList {
		for _, field := range strings.Fields(raw) {
			if _, dup := seen[field]; dup {
				continue
			}
			seen[field] = struct{}{}
			scopes = append(scopes, field)
		}
	}
	if len(scopes) == 0 {
		return []string{types.OAuthDefaultScope}
	}
	return scopes
}

func (c *oauthComponentImpl) authenticateClient(ctx context.Context, in types.OAuthClientAuth) (*database.OAuthClient, error) {
	if in.BasicAuthInvalid {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusUnauthorized, Code: "invalid_client", Description: "malformed basic authorization header", BasicAuthChallenge: true}
	}
	if in.UsedBasicAuth && in.UsedBodyAuth {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "multiple client authentication methods are not allowed"}
	}
	bodyClientID := strings.TrimSpace(in.ClientID)
	basicClientID := strings.TrimSpace(in.BasicAuthClientID)
	if in.UsedBasicAuth && bodyClientID != "" && bodyClientID != basicClientID {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "conflicting client_id between Authorization header and request body"}
	}
	clientID := bodyClientID
	clientSecret := in.ClientSecret
	if in.UsedBasicAuth {
		clientID = basicClientID
		clientSecret = in.BasicAuthClientSecret
	}
	if clientID == "" {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusUnauthorized, Code: "invalid_client", Description: "client_id is required", BasicAuthChallenge: in.UsedBasicAuth}
	}
	client, err := c.lookupActiveClient(ctx, clientID)
	if err != nil {
		var protoErr *OAuthProtocolError
		if errors.As(err, &protoErr) && protoErr.Code == "invalid_client" {
			return nil, &OAuthProtocolError{HTTPStatus: http.StatusUnauthorized, Code: "invalid_client", Description: protoErr.Description, BasicAuthChallenge: in.UsedBasicAuth}
		}
		return nil, err
	}
	if client.ClientType == types.OAuthClientTypeConfidential {
		expectedHash := strings.TrimSpace(client.ClientSecretHash)
		actualHash := sha256Hex(clientSecret)
		if expectedHash == "" || clientSecret == "" || subtle.ConstantTimeCompare([]byte(actualHash), []byte(expectedHash)) != 1 {
			return nil, &OAuthProtocolError{HTTPStatus: http.StatusUnauthorized, Code: "invalid_client", Description: "invalid client credentials", BasicAuthChallenge: in.UsedBasicAuth}
		}
		return client, nil
	}
	if clientSecret != "" {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusUnauthorized, Code: "invalid_client", Description: "public client must not provide client_secret", BasicAuthChallenge: in.UsedBasicAuth}
	}
	return client, nil
}

func (c *oauthComponentImpl) lookupActiveClient(ctx context.Context, clientID string) (*database.OAuthClient, error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_client", Description: "client_id is required"}
	}
	client, err := c.oauthStore.FindClientByClientID(ctx, clientID)
	if errors.Is(err, errorx.ErrDatabaseNoRows) {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_client", Description: "unknown client_id"}
	}
	if err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to load oauth client"}
	}
	if !client.IsActive {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_client", Description: "client is disabled"}
	}
	return client, nil
}

func (c *oauthComponentImpl) verifyActiveUser(ctx context.Context, userUUID string) (*database.User, error) {
	u, err := c.userStore.FindByUUID(ctx, userUUID)
	if errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, sql.ErrNoRows) {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "user account not found"}
	}
	if err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to load user account"}
	}
	if u == nil || u.UUID != userUUID {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "user account not found"}
	}
	if u.LoginFrozen {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "user login is frozen"}
	}
	if err := u.CheckAccountStatus(); err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "user account is not active"}
	}
	return u, nil
}

func (c *oauthComponentImpl) resolveAuthTimeAfterCutoff(ctx context.Context, user *database.User, now time.Time) (time.Time, error) {
	err := c.userStore.CheckTokenIdentity(ctx, user.UUID, now.Unix())
	if err == nil {
		return now, nil
	}
	if !errors.Is(err, errorx.ErrInvalidJWT) {
		return time.Time{}, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to verify account credential state"}
	}
	// CheckTokenIdentity rejects issuedAt <= tokens_valid_after in the same Unix second.
	// Advancing by 1 second handles immediate re-authentication after password reset or revocation.
	next := now.Add(time.Second)
	err = c.userStore.CheckTokenIdentity(ctx, user.UUID, next.Unix())
	if err == nil {
		return next, nil
	}
	if errors.Is(err, errorx.ErrInvalidJWT) {
		return time.Time{}, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_grant", Description: "account credentials are not eligible"}
	}
	return time.Time{}, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to verify account credential state"}
}

func (c *oauthComponentImpl) signFlowToken(client *database.OAuthClient, req types.OAuthAuthorizeReq, scope, issuer string) (string, error) {
	key, err := types.DeriveOAuthSubkey(c.cfg.EffectiveOAuthSigningKey(), types.OAuthHKDFInfoFlowToken, nil)
	if err != nil {
		return "", err
	}
	now := c.currentTime()
	claims := types.OAuthFlowJWTClaims{
		ClientID:            client.ClientID,
		ClientName:          client.Name,
		RedirectURI:         req.RedirectURI,
		CodeChallenge:       req.CodeChallenge,
		CodeChallengeMethod: req.CodeChallengeMethod,
		State:               req.State,
		Scope:               scope,
		Resource:            req.Resource,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Audience:  jwt.ClaimStrings{types.OAuthFlowJWTAudience},
			ID:        uuid.NewString(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(config.OAuthFlowTokenTTL)),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tok.Header["typ"] = types.OAuthFlowJWTTyp
	return tok.SignedString(key)
}

func (c *oauthComponentImpl) parseFlowToken(raw string) (*types.OAuthFlowJWTClaims, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "flow_token is required"}
	}
	key, err := types.DeriveOAuthSubkey(c.cfg.EffectiveOAuthSigningKey(), types.OAuthHKDFInfoFlowToken, nil)
	if err != nil {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "oauth signing key is not configured"}
	}
	claims := new(types.OAuthFlowJWTClaims)
	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{"HS256"}),
		jwt.WithIssuer(c.cfg.EffectiveOAuthIssuer()),
		jwt.WithAudience(types.OAuthFlowJWTAudience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithStrictDecoding(),
	}
	if c.now != nil {
		opts = append(opts, jwt.WithTimeFunc(c.currentTime))
	}
	parsed, err := jwt.ParseWithClaims(raw, claims, func(tok *jwt.Token) (any, error) {
		if typ, _ := tok.Header["typ"].(string); typ != types.OAuthFlowJWTTyp {
			return nil, errors.New("unexpected flow token typ")
		}
		return key, nil
	}, opts...)
	if err != nil || !parsed.Valid || claims.ID == "" || claims.ClientID == "" || claims.RedirectURI == "" {
		return nil, &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "invalid or expired flow_token"}
	}
	return claims, nil
}

func (c *oauthComponentImpl) signAccessToken(user *database.User, session *database.OAuthSession, scope string, now time.Time) (string, int64, error) {
	key, err := types.DeriveOAuthSubkey(c.cfg.EffectiveOAuthSigningKey(), types.OAuthHKDFInfoAccessJWT, nil)
	if err != nil {
		return "", 0, err
	}
	ttl := config.OAuthAccessTokenTTL
	exp := now.Add(ttl)
	claims := types.OAuthAccessJWTClaims{
		SessionID: session.ID,
		ClientID:  session.ClientID,
		Username:  user.Username,
		Scope:     scope,
		AuthTime:  session.CreatedAt.Unix(),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    c.cfg.EffectiveOAuthIssuer(),
			Subject:   user.UUID,
			Audience:  jwt.ClaimStrings{types.OAuthAccessJWTAudience},
			ID:        uuid.NewString(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tok.Header["typ"] = types.OAuthAccessJWTTyp
	signed, err := tok.SignedString(key)
	if err != nil {
		return "", 0, err
	}
	return signed, int64(ttl.Seconds()), nil
}

func (c *oauthComponentImpl) tryRevokeRefreshToken(ctx context.Context, clientID, rawToken string) (bool, error) {
	tokenRow, err := c.oauthStore.FindRefreshTokenByHash(ctx, sha256Hex(rawToken))
	if errors.Is(err, errorx.ErrDatabaseNoRows) {
		return false, nil
	}
	if err != nil {
		return false, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to inspect token"}
	}
	session, err := c.oauthStore.FindSessionByID(ctx, tokenRow.SessionID)
	if errors.Is(err, errorx.ErrDatabaseNoRows) {
		return true, nil
	}
	if err != nil {
		return false, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to inspect session"}
	}
	if session.ClientID != clientID {
		return true, nil
	}
	if _, err := c.oauthStore.RevokeSession(ctx, session.ID, "client_revoke"); err != nil {
		return false, &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "failed to revoke session"}
	}
	c.cacheSessionStatus(ctx, session.ID, types.OAuthSessionStatusRevoked, types.OAuthRevokedCacheTTL)
	return true, nil
}

func (c *oauthComponentImpl) tryRevokeAccessToken(ctx context.Context, clientID, rawToken string) (bool, error) {
	if strings.Count(rawToken, ".") != 2 {
		return false, nil
	}
	key, err := types.DeriveOAuthSubkey(c.cfg.EffectiveOAuthSigningKey(), types.OAuthHKDFInfoAccessJWT, nil)
	if err != nil {
		return false, nil
	}
	claims := new(types.OAuthAccessJWTClaims)
	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{"HS256"}),
		jwt.WithIssuer(c.cfg.EffectiveOAuthIssuer()),
		jwt.WithAudience(types.OAuthAccessJWTAudience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithStrictDecoding(),
	}
	if c.now != nil {
		opts = append(opts, jwt.WithTimeFunc(c.currentTime))
	}
	parsed, err := jwt.ParseWithClaims(rawToken, claims, func(tok *jwt.Token) (any, error) {
		if typ, _ := tok.Header["typ"].(string); typ != types.OAuthAccessJWTTyp {
			return nil, errors.New("unexpected access token typ")
		}
		return key, nil
	}, opts...)
	// Expired or invalid access tokens must never revoke active refresh sessions.
	if err != nil || !parsed.Valid || claims.ID == "" || claims.ClientID != clientID {
		return false, nil
	}
	remaining := claims.ExpiresAt.Time.Sub(c.currentTime())
	if remaining <= 0 {
		return true, nil
	}
	if c.rc == nil {
		return false, &OAuthProtocolError{HTTPStatus: http.StatusServiceUnavailable, Code: "temporarily_unavailable", Description: "oauth revocation store unavailable"}
	}
	if err := c.rc.SetEx(ctx, types.OAuthATRevokedKeyPrefix+claims.ID, "1", remaining); err != nil {
		return false, &OAuthProtocolError{HTTPStatus: http.StatusServiceUnavailable, Code: "temporarily_unavailable", Description: "oauth revocation store unavailable"}
	}
	return true, nil
}

func (c *oauthComponentImpl) ensureFlowNotUsed(ctx context.Context, jti string) error {
	if c.rc == nil {
		return &OAuthProtocolError{HTTPStatus: http.StatusServiceUnavailable, Code: "temporarily_unavailable", Description: "oauth state store unavailable"}
	}
	exists, err := c.rc.Exists(ctx, oauthFlowUsedKeyPrefix+jti)
	if err != nil {
		return &OAuthProtocolError{HTTPStatus: http.StatusServiceUnavailable, Code: "temporarily_unavailable", Description: "oauth state store unavailable"}
	}
	if exists > 0 {
		return &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "authorization flow already consumed"}
	}
	return nil
}

func (c *oauthComponentImpl) consumeFlowToken(ctx context.Context, jti string, ttl time.Duration) error {
	if c.rc == nil {
		return &OAuthProtocolError{HTTPStatus: http.StatusServiceUnavailable, Code: "temporarily_unavailable", Description: "oauth state store unavailable"}
	}
	ok, err := c.rc.SetNX(ctx, oauthFlowUsedKeyPrefix+jti, "1", ttl)
	if err != nil {
		return &OAuthProtocolError{HTTPStatus: http.StatusServiceUnavailable, Code: "temporarily_unavailable", Description: "oauth state store unavailable"}
	}
	if !ok {
		return &OAuthProtocolError{HTTPStatus: http.StatusBadRequest, Code: "invalid_request", Description: "authorization flow already consumed"}
	}
	return nil
}

func (c *oauthComponentImpl) consumeAuthCodeAtomic(ctx context.Context, rawCode, sessionID string) (string, string, error) {
	res, err := c.rc.RunScript(ctx, oauthCodeConsumeLuaScript, []string{oauthCodeKeyPrefix + sha256Hex(rawCode)}, sessionID, oauthCodeTTL.Milliseconds())
	if err != nil {
		return "", "", &OAuthProtocolError{HTTPStatus: http.StatusServiceUnavailable, Code: "temporarily_unavailable", Description: "oauth state store unavailable"}
	}
	arr, ok := res.([]any)
	if !ok || len(arr) != 2 {
		return "", "", &OAuthProtocolError{HTTPStatus: http.StatusInternalServerError, Code: "server_error", Description: "unexpected authorization code state"}
	}
	status, _ := arr[0].(string)
	val, _ := arr[1].(string)
	return status, val, nil
}

func (c *oauthComponentImpl) cacheSessionStatus(ctx context.Context, sessionID, status string, ttl time.Duration) {
	if c.rc == nil || sessionID == "" {
		return
	}
	if err := c.rc.SetEx(ctx, types.OAuthSessionActiveKeyPrefix+sessionID, status, ttl); err != nil {
		slog.WarnContext(ctx, "failed to update oauth session cache", slog.String("session_id", sessionID), slog.Any("error", err))
	}
}

func (c *oauthComponentImpl) cacheSessionActiveIfAbsent(ctx context.Context, sessionID string, ttl time.Duration) {
	if c.rc == nil || sessionID == "" {
		return
	}
	if _, err := c.rc.SetNX(ctx, types.OAuthSessionActiveKeyPrefix+sessionID, types.OAuthSessionStatusActive, ttl); err != nil {
		slog.WarnContext(ctx, "failed to backfill oauth session cache", slog.String("session_id", sessionID), slog.Any("error", err))
	}
}

// claimNewSessionActiveOrRevoke writes "active" via SetNX so it never overwrites a
// concurrent "revoked" tombstone. If the key already exists and is not "active", it
// immediately revokes the newly inserted DB session and returns true.
func (c *oauthComponentImpl) claimNewSessionActiveOrRevoke(ctx context.Context, sessionID string) bool {
	if c.rc == nil || sessionID == "" {
		return false
	}
	key := types.OAuthSessionActiveKeyPrefix + sessionID
	ok, err := c.rc.SetNX(ctx, key, types.OAuthSessionStatusActive, config.OAuthSessionCacheTTL)
	if err != nil {
		slog.WarnContext(ctx, "failed to claim oauth session cache", slog.String("session_id", sessionID), slog.Any("error", err))
		return false
	}
	if ok {
		return false
	}
	existing, getErr := c.rc.Get(ctx, key)
	if getErr == nil && existing == types.OAuthSessionStatusActive {
		return false
	}
	if _, revErr := c.oauthStore.RevokeSession(ctx, sessionID, "authorization_code_replay"); revErr != nil {
		slog.ErrorContext(ctx, "failed to revoke concurrently replayed oauth session", slog.String("session_id", sessionID), slog.Any("error", revErr))
	}
	c.cacheSessionStatus(ctx, sessionID, types.OAuthSessionStatusRevoked, types.OAuthRevokedCacheTTL)
	return true
}

func (c *oauthComponentImpl) encryptIdempPayload(oldRefreshToken string, resp *types.OAuthTokenResp) ([]byte, error) {
	salt := sha256.Sum256([]byte(oldRefreshToken))
	key, err := types.DeriveOAuthSubkey(c.cfg.EffectiveOAuthSigningKey(), types.OAuthHKDFInfoIdempKey, salt[:])
	if err != nil {
		return nil, err
	}
	plaintext, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, nil), nil
}

func (c *oauthComponentImpl) decryptIdempPayload(oldRefreshToken string, ciphertext []byte) (*types.OAuthTokenResp, error) {
	salt := sha256.Sum256([]byte(oldRefreshToken))
	key, err := types.DeriveOAuthSubkey(c.cfg.EffectiveOAuthSigningKey(), types.OAuthHKDFInfoIdempKey, salt[:])
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonceSize := gcm.NonceSize()
	if len(ciphertext) <= nonceSize {
		return nil, errors.New("invalid ciphertext")
	}
	plaintext, err := gcm.Open(nil, ciphertext[:nonceSize], ciphertext[nonceSize:], nil)
	if err != nil {
		return nil, err
	}
	var resp types.OAuthTokenResp
	if err := json.Unmarshal(plaintext, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

type oauthAuthErrorParams struct {
	redirectURI string
	code        string
	description string
	state       string
	issuer      string
}

func (c *oauthComponentImpl) redirectAuthError(p oauthAuthErrorParams) error {
	params := url.Values{
		"error":             {p.code},
		"error_description": {p.description},
	}
	return &OAuthProtocolError{
		HTTPStatus:  http.StatusFound,
		Code:        p.code,
		Description: p.description,
		RedirectURL: buildOAuthCallbackURL(p.redirectURI, params, p.state, p.issuer),
	}
}

func buildOAuthCallbackURL(rawRedirectURI string, params url.Values, state, issuer string) string {
	u, err := url.Parse(rawRedirectURI)
	if err != nil {
		return rawRedirectURI
	}
	q := u.Query()
	for k, vals := range params {
		for _, v := range vals {
			q.Set(k, v)
		}
	}
	if state != "" {
		q.Set("state", state)
	}
	if issuer != "" {
		q.Set("iss", issuer)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func matchesRegisteredRedirectURI(rawCandidate string, registered []string, allowDynamicLoopbackPort bool) bool {
	cand, ok := parseSafeRedirectURI(rawCandidate)
	if !ok {
		return false
	}
	candPath := cand.EscapedPath()
	for _, entry := range registered {
		reg, ok := parseSafeRedirectURI(entry)
		if !ok {
			continue
		}
		if cand.Scheme != reg.Scheme || candPath != reg.EscapedPath() || cand.RawQuery != reg.RawQuery {
			continue
		}
		if allowDynamicLoopbackPort && isLoopbackHost(reg.Hostname()) && reg.Scheme == "http" {
			if strings.EqualFold(cand.Hostname(), reg.Hostname()) {
				if reg.Port() == "" || cand.Port() == reg.Port() {
					return true
				}
			}
			continue
		}
		if cand.Host == reg.Host {
			return true
		}
	}
	return false
}

func parseSafeRedirectURI(raw string) (*url.URL, bool) {
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.Host == "" || strings.HasSuffix(u.Host, ":") {
		return nil, false
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return nil, false
	}
	if u.RawPath != "" {
		// Reject percent-encoded path separators or non-canonical escaped paths (e.g. /a%2fb).
		return nil, false
	}
	if u.Path != "" {
		if strings.Contains(u.Path, "\\") || strings.Contains(u.Path, "//") {
			return nil, false
		}
		cleaned := path.Clean(u.Path)
		if cleaned != u.Path && cleaned+"/" != u.Path {
			return nil, false
		}
	}
	return u, true
}

func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")
}

func extractRedirectOrigin(raw string) (string, error) {
	u, ok := parseSafeRedirectURI(raw)
	if !ok {
		return "", errors.New("invalid redirect_uri")
	}
	return u.Scheme + "://" + u.Host, nil
}

func resolveRequestedScope(requested string, allowed []string) (string, error) {
	if len(allowed) == 0 {
		allowed = []string{types.OAuthDefaultScope}
	}
	reqFields := strings.Fields(strings.TrimSpace(requested))
	if len(reqFields) == 0 {
		return strings.Join(allowed, " "), nil
	}
	allowAll := slices.Contains(allowed, types.OAuthDefaultScope)
	for _, s := range reqFields {
		if !allowAll && !slices.Contains(allowed, s) {
			return "", fmt.Errorf("scope %q is not permitted for client", s)
		}
	}
	return strings.Join(reqFields, " "), nil
}

func resolveRefreshScope(requested, granted string) (string, error) {
	reqFields := strings.Fields(strings.TrimSpace(requested))
	if len(reqFields) == 0 {
		return granted, nil
	}
	grantedFields := strings.Fields(granted)
	grantedAll := slices.Contains(grantedFields, types.OAuthDefaultScope)
	for _, s := range reqFields {
		if !grantedAll && !slices.Contains(grantedFields, s) {
			return "", fmt.Errorf("requested scope %q exceeds originally granted scope", s)
		}
	}
	return strings.Join(reqFields, " "), nil
}

func isValidPKCEChallenge(s string) bool {
	if len(s) != 43 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_') {
			return false
		}
	}
	return true
}

func isValidPKCEVerifier(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '.' || ch == '_' || ch == '~') {
			return false
		}
	}
	return true
}

func verifyPKCES256(verifier, expectedChallenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(computed), []byte(expectedChallenge)) == 1
}

func generateRandomToken(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
