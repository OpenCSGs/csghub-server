package handler

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	commonlog "opencsg.com/csghub-server/common/log"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/user/component"
)

const (
	oauthRateLimitKeyPrefix = "oauth:rl:ip:"
	oauthRateLimitWindowSec = 60
	oauthRateLimitMaxPerMin = 120
	oauthRateLimitLuaScript = `local c = redis.call("INCR", KEYS[1]); if c == 1 then redis.call("EXPIRE", KEYS[1], ARGV[1]) end; return c`
)

type OAuthHandler struct {
	c   component.OAuthComponent
	cfg *config.Config
	rc  cache.RedisClient
}

func NewOAuthHandler(cfg *config.Config, rc cache.RedisClient) (*OAuthHandler, error) {
	if rc == nil && cfg != nil && strings.TrimSpace(cfg.Redis.Endpoint) != "" {
		var err error
		rc, err = cache.NewAutoReconnectCache(context.Background(), cache.RedisConfig{
			Addr:         cfg.Redis.Endpoint,
			Username:     cfg.Redis.User,
			Password:     cfg.Redis.Password,
			MaxRetries:   cfg.Redis.MaxRetries,
			MinIdleConns: cfg.Redis.MinIdleConnections,
		})
		if err != nil {
			slog.Error("failed to initialize oauth handler redis cache", slog.Any("error", err))
		}
	}
	c, err := component.NewOAuthComponent(cfg, rc)
	if err != nil {
		return nil, err
	}
	return NewOAuthHandlerWithComponent(cfg, c, rc), nil
}

func NewOAuthHandlerWithComponent(cfg *config.Config, c component.OAuthComponent, rc cache.RedisClient) *OAuthHandler {
	return &OAuthHandler{c: c, cfg: cfg, rc: rc}
}

// Metadata returns RFC 8414 authorization server metadata as raw top-level JSON.
func (h *OAuthHandler) Metadata(ctx *gin.Context) {
	meta, err := h.c.Metadata(ctx.Request.Context())
	if err != nil {
		writeOAuthProtocolError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, meta)
}

// Authorize validates OAuth 2.1 parameters and redirects to the Portal consent page
// with a stateless signed flow_token. Invalid client_id/redirect_uri never redirect to the client.
func (h *OAuthHandler) Authorize(ctx *gin.Context) {
	if !h.allowIPRateLimit(ctx, "authorize") {
		ctx.JSON(http.StatusTooManyRequests, types.OAuthErrorResp{
			Error:            "temporarily_unavailable",
			ErrorDescription: "too many authorization requests",
		})
		return
	}
	req := types.OAuthAuthorizeReq{
		ResponseType:        ctx.Query("response_type"),
		ClientID:            ctx.Query("client_id"),
		RedirectURI:         ctx.Query("redirect_uri"),
		CodeChallenge:       ctx.Query("code_challenge"),
		CodeChallengeMethod: ctx.Query("code_challenge_method"),
		State:               ctx.Query("state"),
		Scope:               ctx.Query("scope"),
		Resource:            ctx.Query("resource"),
	}
	res, err := h.c.Authorize(ctx.Request.Context(), req)
	if err != nil {
		var protoErr *component.OAuthProtocolError
		if errors.As(err, &protoErr) && protoErr.RedirectURL != "" {
			redirectWithoutBody(ctx, http.StatusFound, protoErr.RedirectURL)
			return
		}
		slog.WarnContext(ctx.Request.Context(), "oauth authorize rejected",
			slog.String("client_id", req.ClientID),
			slog.String("redirect_uri", commonlog.SafeURLString(req.RedirectURI)),
			slog.Any("error", commonlog.SafeError(err)),
		)
		if h.cfg != nil && strings.TrimSpace(h.cfg.EffectiveOAuthPortalErrorURL()) != "" {
			redirectWithoutBody(ctx, http.StatusFound, buildOAuthPortalErrorURL(h.cfg.EffectiveOAuthPortalErrorURL(), err))
			return
		}
		writeOAuthProtocolError(ctx, err)
		return
	}
	redirectWithoutBody(ctx, http.StatusFound, res.RedirectURL)
}

func buildOAuthPortalErrorURL(baseURL string, err error) string {
	parsed, parseErr := url.Parse(strings.TrimSpace(baseURL))
	if parseErr != nil {
		return baseURL
	}
	q := parsed.Query()
	q.Set("error_code", oauthPortalErrorCode(err))
	parsed.RawQuery = q.Encode()
	return parsed.String()
}

func oauthPortalErrorCode(err error) string {
	var protoErr *component.OAuthProtocolError
	if !errors.As(err, &protoErr) {
		return "server_error"
	}
	switch protoErr.Code {
	case "invalid_client":
		return "invalid_client"
	case "invalid_request":
		if strings.Contains(strings.ToLower(protoErr.Description), "redirect_uri") {
			return "invalid_redirect_uri"
		}
		return "invalid_request"
	default:
		return "server_error"
	}
}

func isWebJWTSession(ctx *gin.Context) bool {
	if httpbase.GetAuthType(ctx) != httpbase.AuthTypeJwt {
		return false
	}
	// Direct OAuth credentials (Authorization: OAuth ...) also carry AuthTypeJwt in SaaS.
	return !strings.HasPrefix(ctx.GetHeader(types.HeaderAuthorization), types.HeaderOAuthPrefix)
}

// AuthorizeContext returns client metadata for the Portal consent page.
// It requires an existing Web login JWT (AuthTypeJwt) and rejects OAuth access tokens
// as well as legacy direct OAuth credentials.
func (h *OAuthHandler) AuthorizeContext(ctx *gin.Context) {
	if !isWebJWTSession(ctx) || strings.TrimSpace(httpbase.GetCurrentUserUUID(ctx)) == "" {
		httpbase.ForbiddenError(ctx, errorx.ErrForbidden)
		return
	}
	resp, err := h.c.AuthorizeContext(ctx.Request.Context(), ctx.Query("flow_token"))
	if err != nil {
		var protoErr *component.OAuthProtocolError
		if errors.As(err, &protoErr) && protoErr.HTTPStatus == http.StatusServiceUnavailable {
			httpbase.ServiceUnavailableError(ctx, err)
			return
		}
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	httpbase.OK(ctx, resp)
}

// AuthorizeDecision processes the user's approve/deny click on the Portal consent page.
// It requires an existing Web login JWT (AuthTypeJwt) to prevent OAuth-to-OAuth nesting.
func (h *OAuthHandler) AuthorizeDecision(ctx *gin.Context) {
	if !isWebJWTSession(ctx) {
		httpbase.ForbiddenError(ctx, errorx.ErrForbidden)
		return
	}
	userUUID := strings.TrimSpace(httpbase.GetCurrentUserUUID(ctx))
	if userUUID == "" {
		httpbase.UnauthorizedError(ctx, errorx.ErrUnauthorized)
		return
	}
	var req types.OAuthAuthorizeDecisionReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	resp, err := h.c.AuthorizeDecision(ctx.Request.Context(), userUUID, req)
	if err != nil {
		var protoErr *component.OAuthProtocolError
		if errors.As(err, &protoErr) && protoErr.HTTPStatus == http.StatusServiceUnavailable {
			httpbase.ServiceUnavailableError(ctx, err)
			return
		}
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	httpbase.OK(ctx, resp)
}

// Token implements RFC 6749 / OAuth 2.1 token exchange and refresh token rotation.
// It MUST emit raw top-level RFC JSON (never httpbase.OK / errorx wrappers).
func (h *OAuthHandler) Token(ctx *gin.Context) {
	if !h.allowIPRateLimit(ctx, "token") {
		ctx.JSON(http.StatusTooManyRequests, types.OAuthErrorResp{
			Error:            "temporarily_unavailable",
			ErrorDescription: "too many token requests",
		})
		return
	}
	auth := extractClientAuth(ctx)
	req := types.OAuthTokenReq{
		GrantType:       ctx.PostForm("grant_type"),
		Code:            ctx.PostForm("code"),
		RedirectURI:     ctx.PostForm("redirect_uri"),
		CodeVerifier:    ctx.PostForm("code_verifier"),
		RefreshToken:    ctx.PostForm("refresh_token"),
		Scope:           ctx.PostForm("scope"),
		OAuthClientAuth: auth,
	}
	resp, err := h.c.Token(ctx.Request.Context(), req)
	if err != nil {
		slog.WarnContext(ctx.Request.Context(), "oauth token request rejected",
			slog.String("grant_type", req.GrantType),
			slog.String("client_id", firstNonEmpty(auth.BasicAuthClientID, req.ClientID)),
			slog.String("code_fingerprint", commonlog.CredentialFingerprint("oauth_code", req.Code)),
			slog.Any("error", commonlog.SafeError(err)),
		)
		writeOAuthProtocolError(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, resp)
}

// Revoke implements RFC 7009 token revocation.
func (h *OAuthHandler) Revoke(ctx *gin.Context) {
	req := types.OAuthRevokeReq{
		Token:           ctx.PostForm("token"),
		TokenTypeHint:   ctx.PostForm("token_type_hint"),
		OAuthClientAuth: extractClientAuth(ctx),
	}
	if err := h.c.Revoke(ctx.Request.Context(), req); err != nil {
		writeOAuthProtocolError(ctx, err)
		return
	}
	ctx.Status(http.StatusOK)
}

func extractClientAuth(ctx *gin.Context) types.OAuthClientAuth {
	basicUsed, basicInvalid, basicID, basicSecret := parseClientBasicAuth(ctx.GetHeader("Authorization"))
	bodySecret := ctx.PostForm("client_secret")
	return types.OAuthClientAuth{
		ClientID:              ctx.PostForm("client_id"),
		ClientSecret:          bodySecret,
		UsedBasicAuth:         basicUsed,
		UsedBodyAuth:          bodySecret != "",
		BasicAuthInvalid:      basicInvalid,
		BasicAuthClientID:     basicID,
		BasicAuthClientSecret: basicSecret,
	}
}

// VerifySessionInternal handles service-to-service session state backfill on Redis cache miss.
func (h *OAuthHandler) VerifySessionInternal(ctx *gin.Context) {
	var req types.OAuthSessionVerifyReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	resp, err := h.c.VerifySession(ctx.Request.Context(), req.SessionID)
	if err != nil {
		httpbase.ServerError(ctx, err)
		return
	}
	httpbase.OK(ctx, resp)
}

// RevokeSessionInternal provides an internal operations endpoint to revoke a single OAuth session.
func (h *OAuthHandler) RevokeSessionInternal(ctx *gin.Context) {
	sessionID := ctx.Param("session_id")
	var req struct {
		Reason string `json:"reason"`
	}
	_ = ctx.ShouldBindJSON(&req)
	if err := h.c.RevokeSessionInternal(ctx.Request.Context(), sessionID, req.Reason); err != nil {
		httpbase.ServerError(ctx, err)
		return
	}
	httpbase.OK(ctx, nil)
}

// AdminListClients returns registered OAuth 2.1 clients for platform administrators.
func (h *OAuthHandler) AdminListClients(ctx *gin.Context) {
	per, _ := strconv.Atoi(ctx.DefaultQuery("per", "20"))
	page, _ := strconv.Atoi(ctx.DefaultQuery("page", "1"))
	resp, err := h.c.AdminListClients(ctx.Request.Context(), ctx.Query("search"), per, page)
	if err != nil {
		writeOAuthAdminError(ctx, err)
		return
	}
	httpbase.OK(ctx, resp)
}

// AdminCreateClient registers a new OAuth 2.1 client and returns any generated secret once.
func (h *OAuthHandler) AdminCreateClient(ctx *gin.Context) {
	var req types.AdminCreateOAuthClientReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	resp, err := h.c.AdminCreateClient(ctx.Request.Context(), req)
	if err != nil {
		writeOAuthAdminError(ctx, err)
		return
	}
	httpbase.OK(ctx, resp)
}

// AdminUpdateClient updates mutable metadata and active status for an OAuth 2.1 client.
func (h *OAuthHandler) AdminUpdateClient(ctx *gin.Context) {
	var req types.AdminUpdateOAuthClientReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	resp, err := h.c.AdminUpdateClient(ctx.Request.Context(), ctx.Param("client_id"), req)
	if err != nil {
		writeOAuthAdminError(ctx, err)
		return
	}
	httpbase.OK(ctx, resp)
}

// AdminRotateClientSecret rotates the client_secret for a confidential OAuth 2.1 client.
func (h *OAuthHandler) AdminRotateClientSecret(ctx *gin.Context) {
	resp, err := h.c.AdminRotateClientSecret(ctx.Request.Context(), ctx.Param("client_id"))
	if err != nil {
		writeOAuthAdminError(ctx, err)
		return
	}
	httpbase.OK(ctx, resp)
}

func writeOAuthAdminError(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, errorx.ErrDatabaseNoRows):
		httpbase.NotFoundError(ctx, errorx.ErrNotFound)
	case errors.Is(err, errorx.ErrReqParamInvalid):
		httpbase.BadRequestWithExt(ctx, err)
	default:
		httpbase.ServerError(ctx, err)
	}
}

func (h *OAuthHandler) allowIPRateLimit(ctx *gin.Context, bucket string) bool {
	if h.rc == nil {
		return true
	}
	key := fmt.Sprintf("%s%s:%s", oauthRateLimitKeyPrefix, bucket, ctx.ClientIP())
	res, err := h.rc.RunScript(ctx.Request.Context(), oauthRateLimitLuaScript, []string{key}, oauthRateLimitWindowSec)
	if err != nil {
		slog.WarnContext(ctx.Request.Context(), "oauth rate limit check skipped due to redis error", slog.Any("error", err))
		return true
	}
	count, ok := res.(int64)
	if !ok {
		return true
	}
	return count <= oauthRateLimitMaxPerMin
}

func parseClientBasicAuth(header string) (used, invalid bool, clientID, clientSecret string) {
	if !strings.HasPrefix(header, types.HeaderBasicPrefix) {
		return false, false, "", ""
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(header, types.HeaderBasicPrefix)))
	if err != nil {
		return true, true, "", ""
	}
	rawID, rawSecret, ok := strings.Cut(string(raw), ":")
	if !ok || rawID == "" {
		return true, true, "", ""
	}
	// RFC 6749 section 2.3.1: client_id and client_secret in HTTP Basic are application/x-www-form-urlencoded.
	id, err := url.QueryUnescape(rawID)
	if err != nil || id == "" {
		return true, true, "", ""
	}
	secret, err := url.QueryUnescape(rawSecret)
	if err != nil {
		return true, true, "", ""
	}
	return true, false, id, secret
}

func writeOAuthProtocolError(ctx *gin.Context, err error) {
	var protoErr *component.OAuthProtocolError
	if errors.As(err, &protoErr) {
		if protoErr.BasicAuthChallenge {
			ctx.Header("WWW-Authenticate", `Basic realm="oauth"`)
		}
		status := protoErr.HTTPStatus
		if status == 0 {
			status = http.StatusBadRequest
		}
		ctx.JSON(status, types.OAuthErrorResp{
			Error:            protoErr.Code,
			ErrorDescription: protoErr.Description,
		})
		return
	}
	ctx.JSON(http.StatusInternalServerError, types.OAuthErrorResp{
		Error:            "server_error",
		ErrorDescription: "internal oauth error",
	})
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
