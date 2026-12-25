package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/user/component"
)

func NewJWTHandler(config *config.Config) (*JWTHandler, error) {
	rc, err := cache.NewCache(context.Background(), cache.RedisConfig{
		Addr:     config.Redis.Endpoint,
		Username: config.Redis.User,
		Password: config.Redis.Password,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create redis cache for jwt handler: %w", err)
	}
	return &JWTHandler{
		c: component.NewJwtComponentWithConfig(config, rc),
	}, nil
}

type JWTHandler struct {
	c component.JwtComponent
}

// CreateJWTToken   godoc
// @Security     ApiKey
// @Summary      Refresh a verified JWT for the same user and revoke the original token
// @Tags         JWT
// @Accept       json
// @Produce      json
// @Param        body body types.CreateJWTReq true "body"
// @Success      200  {object}  types.CreateJWTResp "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Failure      403  {object}  types.APIForbidden "Account banned"
// @Failure      401  {object}  types.APIUnauthorized "Invalid JWT"
// @Router       /jwt/token [post]
func (h *JWTHandler) Create(ctx *gin.Context) {
	var req types.CreateJWTReq
	if err := ctx.ShouldBind(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequestWithExt(ctx, err)
		return
	}

	req.AuthType = string(httpbase.GetAuthType(ctx))
	req.IPAddress = ctx.RemoteIP()
	claims, signed, err := h.c.GenerateToken(ctx.Request.Context(), req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to generate JWT token", slog.Any("error", err))
		if errors.Is(err, errorx.ErrInvalidJWT) || errors.Is(err, errorx.ErrNeedOldToken) {
			httpbase.UnauthorizedError(ctx, err)
			return
		}
		writeJWTError(ctx, err)
		return
	}

	expireTime := claims.ExpiresAt
	resp := &types.CreateJWTResp{
		Token:    signed,
		ExpireAt: expireTime.Time,
	}

	httpbase.OK(ctx, resp)
}

func writeJWTError(ctx *gin.Context, err error) {
	if errors.Is(err, cache.ErrJWTRevocationUnavailable) {
		httpbase.ServiceUnavailableError(ctx, cache.ErrJWTRevocationUnavailable)
		return
	}
	httpbase.ServerError(ctx, err)
}

// VerifyJWTToken   godoc
// @Security     ApiKey
// @Summary      verify jwt token and return user info
// @Tags         JWT
// @Accept       json
// @Produce      json
// @Param        token path string true "token"
// @Success      200  {object}  types.User "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Failure      403  {object}  types.APIForbidden "Account banned"
// @Failure      401  {object}  types.APIUnauthorized "Invalid JWT or user no longer exists"
// @Router       /jwt/{token} [get]
func (h *JWTHandler) Verify(ctx *gin.Context) {
	token := ctx.Param("token")
	h.verifyToken(ctx, token)
}

// VerifyInternal verifies a JWT token supplied in the JSON request body so raw
// credentials never appear in URL paths or trace spans.
func (h *JWTHandler) VerifyInternal(ctx *gin.Context) {
	var req types.VerifyJWTReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	h.verifyToken(ctx, req.Token)
}

func (h *JWTHandler) verifyToken(ctx *gin.Context, token string) {
	user, err := h.c.ParseToken(ctx.Request.Context(), token)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to verify JWT token", slog.Any("error", err))
		// A valid signature cannot authenticate a deleted user; lookup failures remain server errors.
		if errors.Is(err, errorx.ErrDatabaseNoRows) || errors.Is(err, errorx.ErrUserNotFound) {
			err = errorx.ErrInvalidJWT
		}
		if errors.Is(err, errorx.ErrInvalidJWT) {
			httpbase.UnauthorizedError(ctx, err)
			return
		}
		writeJWTError(ctx, err)
		return
	}

	httpbase.OK(ctx, user)
}

// RefreshAdmin refreshes only the authenticated administrator's current JWT session.
// @Security ApiKey
// @Summary Refresh the current administrator JWT
// @Description Independently requires administrator membership. UUID and old_token must match the authenticated caller; the existing edition-specific expiry policy is preserved.
// @Tags Admin Common
// @Accept json
// @Produce json
// @Param body body types.RefreshJWTReq true "Current user UUID and existing JWT"
// @Success 200 {object} types.Response{data=types.CreateJWTResp}
// @Failure 400 {object} types.APIBadRequest
// @Failure 401 {object} types.APIUnauthorized
// @Failure 403 {object} types.APIForbidden
// @Failure 500 {object} types.APIInternalServerError
// @Router /admin/common/jwt/token [post]
func (h *JWTHandler) RefreshAdmin(ctx *gin.Context) {
	uuid := httpbase.GetCurrentUserUUID(ctx)
	authorization := ctx.GetHeader("Authorization")
	if uuid == "" || httpbase.GetAuthType(ctx) != httpbase.AuthTypeJwt || !strings.HasPrefix(authorization, "Bearer ") {
		httpbase.UnauthorizedError(ctx, errorx.ErrInvalidJWT)
		return
	}
	var req types.RefreshJWTReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	if req.UUID != uuid || req.OldToken != strings.TrimPrefix(authorization, "Bearer ") {
		httpbase.ForbiddenError(ctx, errorx.ErrInvalidJWT)
		return
	}
	claims, signed, err := h.c.RefreshToken(ctx.Request.Context(), req)
	if err != nil {
		if errors.Is(err, errorx.ErrInvalidJWT) || errors.Is(err, errorx.ErrNeedOldToken) {
			httpbase.UnauthorizedError(ctx, err)
			return
		}
		writeJWTError(ctx, err)
		return
	}
	httpbase.OK(ctx, &types.CreateJWTResp{Token: signed, ExpireAt: claims.ExpiresAt.Time})
}
