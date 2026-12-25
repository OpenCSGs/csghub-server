package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"opencsg.com/csghub-server/common/errorx"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/cryptox"
	apicomponent "opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/user/component"
)

func NewAccessTokenHandler(config *config.Config) (*AccessTokenHandler, error) {
	return NewAccessTokenHandlerWithComponent(config, nil)
}

// NewAccessTokenHandlerWithComponent constructs AccessTokenHandler reusing a
// pre-built AccessTokenComponent when provided.
func NewAccessTokenHandlerWithComponent(config *config.Config, ac component.AccessTokenComponent) (*AccessTokenHandler, error) {
	if ac == nil {
		var err error
		ac, err = component.NewAccessTokenComponent(config)
		if err != nil {
			return nil, err
		}
	}
	personal, ok := ac.(component.PersonalAccessTokenComponent)
	if !ok {
		return nil, fmt.Errorf("access token component %T does not implement PersonalAccessTokenComponent", ac)
	}
	namespaceKeys, ok := ac.(namespaceAPIKeyLister)
	if !ok {
		return nil, fmt.Errorf("access token component %T does not implement namespaceAPIKeyLister", ac)
	}
	sc, err := apicomponent.NewSensitiveComponent(config)
	if err != nil {
		return nil, fmt.Errorf("error creating sensitive component:%w", err)
	}
	return &AccessTokenHandler{
		c:             ac,
		personal:      personal,
		namespaceKeys: namespaceKeys,
		sc:            sc,
	}, nil
}

type namespaceAPIKeyLister interface {
	ListNamespaceAPIKeys(context.Context, *types.GetAccessTokenRequest) (*types.NamespaceAPIKeyList, error)
}

type AccessTokenHandler struct {
	namespaceKeys namespaceAPIKeyLister
	c             component.AccessTokenComponent
	personal      component.PersonalAccessTokenComponent
	sc            apicomponent.SensitiveComponent
}

// CreateAccessToken godoc
// @Security     ApiKey
// @Summary      [Deprecated: use POST:/token/{app}/{username} instead]
// @Description  create access token for a user
// @Tags         Access token
// @Accept       json
// @Produce      json
// @Param        username path string true "username"
// @Param        current_user query string true "current user, the owner"
// @Param        body body types.CreateUserTokenRequest true "body"
// @Success      200  {object}  types.Response{data=database.AccessToken} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      409  {object}  error "Organization API key name already in use"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /user/{username}/tokens [post]
func (h *AccessTokenHandler) Create(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	if currentUser == "" {
		httpbase.UnauthorizedError(ctx, component.ErrUserNotFound)
		return
	}
	var req types.CreateUserTokenRequest
	if err := ctx.ShouldBindJSON(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	var err error
	_, err = h.sc.CheckRequestV2(ctx, &req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to check sensitive request", slog.Any("error", err))
		httpbase.BadRequestWithExt(ctx, errorx.ErrSensitiveInfoNotAllowed)
		return
	}
	if req.Application == "" {
		req.Application = types.AccessTokenAppGit
	}

	req.Username = ctx.Param("username")
	if currentUser != req.Username {
		slog.ErrorContext(ctx.Request.Context(), "user can only create its own access token", slog.String("current_user", currentUser), slog.String("username", req.Username))
		httpbase.UnauthorizedError(ctx, errors.New("user can only create its own access token"))
		return
	}
	token, err := h.c.Create(ctx, &req)
	if err != nil {
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
			return
		}
		if errors.Is(err, errorx.ErrAPIKeyNameConflict) {
			httpbase.ConflictError(ctx, errorx.ErrAPIKeyNameConflict)
			return
		}
		if errors.Is(err, errorx.ErrReqParamInvalid) || errors.Is(err, errorx.ErrAPIKeyLimitReached) || errors.Is(err, errorx.ErrAccessTokenLimitReached) || errors.Is(err, errorx.ErrAccessTokenNameExists) {
			httpbase.BadRequestWithExt(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to create user access token", slog.String("user_name", req.Username), slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}

	httpbase.OK(ctx, token)
}

// CreateAppToken godoc
// @Security     ApiKey
// @Summary      Create access token for an special application
// @Tags         Access token
// @Accept       json
// @Produce      json
// @Param        token_name path string true "token name"
// @Param        app path string true "application" Enums(git,starship)
// @Param        current_user query string true "current user, the owner"
// @Param        body body types.CreateUserTokenRequest true "body"
// @Success      200  {object}  types.Response{data=database.AccessToken} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      409  {object}  error "Organization API key name already in use"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /token/{app}/{token_name} [post]
func (h *AccessTokenHandler) CreateAppToken(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	if currentUser == "" {
		httpbase.UnauthorizedError(ctx, component.ErrUserNotFound)
		return
	}
	var req types.CreateUserTokenRequest
	if err := ctx.ShouldBindJSON(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	var err error
	_, err = h.sc.CheckRequestV2(ctx, &req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to check sensitive request", slog.Any("error", err))
		httpbase.BadRequestWithExt(ctx, errorx.ErrSensitiveInfoNotAllowed)
		return
	}

	req.Application = types.AccessTokenApp(ctx.Param("app"))
	req.Username = currentUser
	req.TokenName = ctx.Param("token_name")
	token, err := h.c.Create(ctx, &req)
	if err != nil {
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
			return
		}
		if errors.Is(err, errorx.ErrAPIKeyNameConflict) {
			httpbase.ConflictError(ctx, errorx.ErrAPIKeyNameConflict)
			return
		}
		if errors.Is(err, errorx.ErrReqParamInvalid) || errors.Is(err, errorx.ErrAPIKeyLimitReached) || errors.Is(err, errorx.ErrAccessTokenLimitReached) || errors.Is(err, errorx.ErrAccessTokenNameExists) {
			httpbase.BadRequestWithExt(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to create user access token", slog.String("user_name", req.Username), slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}

	httpbase.OK(ctx, token)
}

// Deprecated: use DeleteAppToken instead
// DeleteAccessToken godoc
// @Security     ApiKey
// @Summary      [Deprecated: use DELETE:/token/{app}/{token_name} instead]
// @Tags         Access token
// @Accept       json
// @Produce      json
// @Param        username path string true "username"
// @Param        token_name path string true "token_name"
// @Param        current_user query string true "current user, the owner"
// @Param        body body types.DeleteUserTokenRequest true "body"
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      404  {object}  error "User or access token not found"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /user/{username}/tokens/{token_name} [delete]
func (h *AccessTokenHandler) Delete(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	if currentUser == "" {
		httpbase.UnauthorizedError(ctx, component.ErrUserNotFound)
		return
	}
	var req types.DeleteUserTokenRequest
	req.Username = ctx.Param("username")
	if currentUser != req.Username {
		slog.ErrorContext(ctx.Request.Context(), "user can only delete its own access token", slog.String("current_user", currentUser), slog.String("username", req.Username))
		httpbase.UnauthorizedError(ctx, errors.New("user can only delete its own access token"))
		return
	}
	req.TokenName = ctx.Param("token_name")
	err := h.c.Delete(ctx, &req)
	if err != nil {
		if errors.Is(err, errorx.ErrNotFound) {
			httpbase.NotFoundError(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to delete user access token", slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}

	slog.InfoContext(ctx.Request.Context(), "Delete user access token succeed")
	httpbase.OK(ctx, nil)
}

// DeleteAppToken godoc
// @Security     ApiKey
// @Summary      Delete access token of a app
// @Tags         Access token
// @Accept       json
// @Produce      json
// @Param        app path string true "application" Enums(git,starship)
// @Param        token_name path string true "token_name"
// @Param        current_user query string true "current user, the owner"
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      404  {object}  error "Access token not found"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /token/{app}/{token_name} [delete]
func (h *AccessTokenHandler) DeleteAppToken(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	if currentUser == "" {
		httpbase.UnauthorizedError(ctx, component.ErrUserNotFound)
		return
	}
	app := ctx.Param("app")
	tokenName := ctx.Param("token_name")
	req := types.DeleteUserTokenRequest{
		Username:    currentUser,
		TokenName:   tokenName,
		Application: types.AccessTokenApp(app),
	}
	err := h.c.Delete(ctx, &req)
	if err != nil {
		if errors.Is(err, errorx.ErrNotFound) {
			httpbase.NotFoundError(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to delete user access token", slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}

	slog.InfoContext(ctx.Request.Context(), "Delete user access token succeed")
	httpbase.OK(ctx, nil)
}

// RefreshToken godoc
// @Security     ApiKey
// @Summary      Refresh a access token for a user
// @Tags         Access token
// @Accept       json
// @Produce      json
// @Param        app path string true "application" Enums(git,starship)
// @Param        token_name path string true "token_name"
// @Param        current_user query string true "current user, the owner"
// @Param        expired_at query string false "new expire time, in format RFC3339, like 2006-01-02T15:04:05Z07:00"
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      404  {object}  error "Access token not found"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /token/{app}/{token_name} [put]
func (h *AccessTokenHandler) Refresh(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	if currentUser == "" {
		httpbase.UnauthorizedError(ctx, component.ErrUserNotFound)
		return
	}
	app := ctx.Param("app")
	tokenName := ctx.Param("token_name")
	expiredAt, clear, err := refreshExpiration(ctx)
	if err != nil {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, nil))
		return
	}

	refreshReq := types.RefreshTokenReq{
		Username:        currentUser,
		TokenName:       tokenName,
		App:             app,
		NewExpiredAt:    expiredAt,
		ClearExpiration: clear,
	}

	resp, err := h.c.RefreshToken(ctx, &refreshReq)
	if err != nil {
		if errors.Is(err, errorx.ErrReqParamInvalid) {
			httpbase.BadRequestWithExt(ctx, err)
			return
		}
		if errors.Is(err, errorx.ErrNotFound) {
			httpbase.NotFoundError(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to refresh user access token", slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}

	slog.InfoContext(ctx.Request.Context(), "refresh user access token succeed", slog.String("current_user", currentUser),
		slog.String("app", app), slog.String("token_name", tokenName))
	httpbase.OK(ctx, resp)
}

// GetAccessToken godoc
// @Security     ApiKey
// @Summary      Get token and owner's detail by the token value
// @Tags         Access token
// @Accept       json
// @Produce      json
// @Param        token_value path string true "token_value"
// @Param        app query string false "application" Enums(git,starship)
// @Param        include_quotas query bool false "include quota definitions for the token"
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      401  {object}  types.APIUnauthorized "Invalid token or banned account"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /token/{token_value} [get]
func (h *AccessTokenHandler) Get(ctx *gin.Context) {
	// The platform key authenticates the caller. The token identifies its owner.
	var req types.CheckAccessTokenReq
	req.Token = ctx.Param("token_value")
	req.Application = ctx.Query("app")
	includeQuotas := ctx.Query("include_quotas")
	req.IncludeQuotas = includeQuotas == "true" || includeQuotas == "1"
	h.checkAccessToken(ctx, &req)
}

// VerifyInternal verifies an access token or API key from a JSON request body
// so raw credentials never appear in URL paths or trace spans.
func (h *AccessTokenHandler) VerifyInternal(ctx *gin.Context) {
	var req types.CheckAccessTokenReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	h.checkAccessToken(ctx, &req)
}

func (h *AccessTokenHandler) checkAccessToken(ctx *gin.Context, req *types.CheckAccessTokenReq) {
	resp, err := h.c.Check(ctx.Request.Context(), req)
	if err != nil {
		if errors.Is(err, errorx.ErrNotFound) || errors.Is(err, errorx.ErrAccountBanned) ||
			errors.Is(err, errorx.ErrInvalidAuthHeader) || errors.Is(err, errorx.ErrUserNotFound) {
			httpbase.UnauthorizedError(ctx, errorx.ErrInvalidAuthHeader)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to check user access token", slog.Any("error", err), slog.String("application", req.Application))
		writeTokenLookupError(ctx, err)
		return
	}

	httpbase.OK(ctx, resp)
}

func writeTokenLookupError(c *gin.Context, err error) {
	if errorx.IsDependencyTimeout(err) {
		httpbase.ServiceUnavailableError(c, errors.New("API key lookup temporarily unavailable"))
		return
	}
	httpbase.ServerError(c, err)
}

// GetUserTokens godoc
// @Security     ApiKey
// @Summary      Get all access tokens for a user
// @Tags         Access token
// @Accept       json
// @Produce      json
// @Param        username path string true "username"
// @Param        current_user query string false "current user name"
// @Param        app query string false "application" Enums(git,starship)
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /user/{username}/tokens [get]
func (h *AccessTokenHandler) GetUserTokens(ctx *gin.Context) {
	h.GetUserTokensDisplay(ctx)
}

// GetUserTokensDisplay godoc
// @Security     ApiKey
// @Summary      Get masked access tokens for display without creating credentials
// @Tags         Access token
// @Accept       json
// @Produce      json
// @Param        username path string true "username"
// @Param        current_user query string false "current user name"
// @Param        app query string false "application" Enums(git,starship,mirror)
// @Success      200  {object}  types.Response{data=[]types.CheckAccessTokenResp} "OK"
// @Failure      401  {object}  types.APIUnauthorized "Unauthorized"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /user/{username}/tokens/display [get]
func (h *AccessTokenHandler) GetUserTokensDisplay(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	if currentUser == "" {
		httpbase.UnauthorizedError(ctx, component.ErrUserNotFound)
		return
	}
	app := ctx.Query("app")
	req := &types.GetAccessTokenRequest{
		Username:    currentUser,
		Application: types.AccessTokenApp(app),
	}
	resp, err := h.c.GetTokens(ctx, req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Failed to get user access tokens", slog.Any("error", err), slog.Any("application", app), slog.String("current_user", currentUser))
		httpbase.ServerError(ctx, err)
		return
	}

	for i := range resp {
		resp[i].Token = cryptox.MaskCredential(resp[i].Token)
	}
	httpbase.OK(ctx, resp)
}

// GetUserFirstToken godoc
// @Security     ApiKey
// @Summary      Get or create first available access token for a user
// @Tags         Access token
// @Accept       json
// @Produce      json
// @Param        username path string true "username"
// @Param        current_user query string false "current user name"
// @Param        app query string false "application" Enums(git,starship)
// @Param        token_name query string false "token name"
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  types.APIBadRequest "Invalid request or personal access token limit reached"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /user/{username}/tokens/first [get]
func (h *AccessTokenHandler) GetOrCreateFirstAvaiTokens(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	if currentUser == "" {
		httpbase.UnauthorizedError(ctx, component.ErrUserNotFound)
		return
	}
	app := ctx.Query("app")
	tokenName := ctx.Query("token_name")
	if app == "" || tokenName == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("app and tokenName query parameters are required"), nil))
		return
	}
	resp, err := h.c.GetOrCreateFirstAvaiToken(ctx, currentUser, app, tokenName)
	if err != nil {
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
			return
		}
		if errors.Is(err, errorx.ErrAccessTokenLimitReached) {
			httpbase.BadRequestWithExt(ctx, errorx.ErrAccessTokenLimitReached)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to get user access tokens", slog.Any("error", err), slog.Any("application", app), slog.String("current_user", currentUser))
		httpbase.ServerError(ctx, err)
		return
	}

	httpbase.OK(ctx, resp)
}

// CreateAPIKey godoc
// @Security     ApiKey
// @Summary      Create an API key for an organization or user
// @Tags         API Key
// @Accept       json
// @Produce      json
// @Param        uuid path string true "organization or user namespace uuid"
// @Param        body body types.CreateAPIKeyRequest true "body"
// @Success      200  {object}  types.Response{data=database.AccessToken} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      403  {object}  error "Forbidden - user is not org admin"
// @Failure      409  {object}  error "Organization API key name already in use"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /namespaces/{uuid}/apikeys [post]
func (h *AccessTokenHandler) CreateAPIKey(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	userUUID := httpbase.GetCurrentUserUUID(ctx)
	nsUUID := ctx.Param("uuid")
	if nsUUID == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("namespace uuid is required"), nil))
		return
	}

	var req types.CreateAPIKeyRequest
	if err := ctx.ShouldBindJSON(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequestWithExt(ctx, err)
		return
	}

	boundUserUUID := strings.TrimSpace(req.BoundUserUUID)
	if req.BoundUserUUID != "" && boundUserUUID == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("bound_user_uuid must identify an organization member"), nil))
		return
	}

	for i, q := range req.Quotas {
		if !types.IsValidQuotaType(q.QuotaType) || !types.IsValidQuotaValueType(q.ValueType) {
			httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(fmt.Errorf("quotas[%d].quota_type or value_type is invalid", i), nil))
			return
		}
		if q.Quota < 0 {
			httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(fmt.Errorf("quotas[%d].quota must be non-negative", i), nil))
			return
		}
		if q.ValueType == types.AccountingQuotaValueTypePriority &&
			q.QuotaType == types.AccountingQuotaTypeScope &&
			!types.IsValidRequestPriority(q.Allocation) {
			httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(fmt.Errorf("quotas[%d].priority is invalid", i), nil))
			return
		}
	}

	// Rejects quota_type × value_type combinations the system would accept
	// but never enforce, plus set-level value type cardinality.
	if err := types.CheckQuotaItems(req.Quotas, true); err != nil {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, nil))
		return
	}

	apikeyReq := types.CreateUserTokenRequest{
		Username:      currentUser,
		OpUUID:        userUUID,
		NSUUID:        nsUUID,
		TokenName:     req.KeyName,
		Application:   types.AccessTokenAppAIGateway,
		Quotas:        req.Quotas,
		BoundUserUUID: boundUserUUID,
	}

	if req.ExpiredAt != nil {
		apikeyReq.ExpiredAt = *req.ExpiredAt
	}

	key, err := h.c.Create(ctx, &apikeyReq)
	if err != nil {
		if errors.Is(err, errorx.ErrAPIKeyNameConflict) {
			httpbase.ConflictError(ctx, errorx.ErrAPIKeyNameConflict)
			return
		}
		if errors.Is(err, errorx.ErrReqParamInvalid) {
			httpbase.BadRequestWithExt(ctx, err)
			return
		}
		if errors.Is(err, errorx.ErrAPIKeyLimitReached) {
			httpbase.BadRequestWithExt(ctx, errorx.ErrAPIKeyLimitReached)
			return
		}
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to create org API key", slog.Any("req", req), slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}

	httpbase.OK(ctx, key)
}

// GetAPIKeys godoc
// @Security     ApiKey
// @Summary      Get all API keys for an organization or user
// @Tags         API Key
// @Accept       json
// @Produce      json
// @Param        uuid path string true "organization or user namespace uuid"
// @Success      200  {object}  types.ResponseWithLimit{data=[]types.CheckAccessTokenResp} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /namespaces/{uuid}/apikeys [get]
func (h *AccessTokenHandler) GetAPIKeys(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	userUUID := httpbase.GetCurrentUserUUID(ctx)

	uuid := ctx.Param("uuid")
	if uuid == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("organization uuid is required"), nil))
		return
	}

	req := &types.GetAccessTokenRequest{
		Username:    currentUser,
		OpUUID:      userUUID,
		NSUUID:      uuid,
		Application: types.AccessTokenAppAIGateway,
	}

	apikeys, err := h.namespaceKeys.ListNamespaceAPIKeys(ctx, req)
	if err != nil {
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to get org API keys", slog.Any("req", req), slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}

	httpbase.OKWithLimit(ctx, apikeys.Tokens, apikeys.Limit)
}

// UpdateAPIKey godoc
// @Security     ApiKey
// @Summary      Update an API key for an organization or user
// @Tags         API Key
// @Accept       json
// @Produce      json
// @Param        uuid path string true "organization or user namespace uuid"
// @Param        id path string true "API key id"
// @Param        body body types.UpdateAPIKeyRequest true "body"
// @Success      200  {object}  types.Response{data=database.AccessToken} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      403  {object}  error "Forbidden - user is not org admin"
// @Failure      404  {object}  error "API key not found or revoked"
// @Failure      409  {object}  error "Organization API key name already in use or key state changed"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /namespaces/{uuid}/apikeys/{id} [put]
func (h *AccessTokenHandler) UpdateAPIKey(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	userUUID := httpbase.GetCurrentUserUUID(ctx)

	nsUUID := ctx.Param("uuid")
	if nsUUID == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("uuid is required"), nil))
		return
	}
	id := ctx.Param("id")
	if id == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("id is required"), nil))
		return
	}
	idInt, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, nil))
		return
	}

	var req types.UpdateAPIKeyRequest
	if err := ctx.ShouldBindJSON(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequestWithExt(ctx, err)
		return
	}

	for i, q := range req.Quotas {
		if !types.IsValidQuotaType(q.QuotaType) || !types.IsValidQuotaValueType(q.ValueType) {
			httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(fmt.Errorf("quotas[%d].quota_type or value_type is invalid", i), nil))
			return
		}
		if q.Quota < 0 || q.ID < 0 {
			httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(fmt.Errorf("quotas[%d].quota must be non-negative and id must be non-negative (0 creates a new quota)", i), nil))
			return
		}
		if q.ValueType == types.AccountingQuotaValueTypePriority &&
			q.QuotaType == types.AccountingQuotaTypeScope &&
			!types.IsValidRequestPriority(q.Allocation) {
			httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(fmt.Errorf("quotas[%d].priority is invalid", i), nil))
			return
		}
	}

	// Rejects quota_type × value_type combinations the system would accept
	// but never enforce, plus set-level value type cardinality.
	if err := types.CheckQuotaItems(req.Quotas, false); err != nil {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, nil))
		return
	}

	req.ID = idInt
	req.CurrentUser = currentUser
	req.OpUUID = userUUID
	req.NSUUID = nsUUID

	token, err := h.c.Update(ctx, &req)
	if err != nil {
		switch {
		case errors.Is(err, errorx.ErrReqParamInvalid):
			httpbase.BadRequestWithExt(ctx, err)
		case errors.Is(err, errorx.ErrForbidden):
			httpbase.ForbiddenError(ctx, err)
		case errors.Is(err, errorx.ErrNotFound):
			httpbase.NotFoundError(ctx, err)
		case errors.Is(err, errorx.ErrAPIKeyNameConflict):
			httpbase.ConflictError(ctx, errorx.ErrAPIKeyNameConflict)
		case errors.Is(err, errorx.ErrAPIKeyEditConflict):
			httpbase.ConflictError(ctx, errorx.ErrAPIKeyEditConflict)
		default:
			slog.ErrorContext(ctx.Request.Context(), "Failed to update API key", slog.Any("req", req), slog.Any("error", err))
			httpbase.ServerError(ctx, err)
		}
		return
	}

	httpbase.OK(ctx, token)
}

// UpdateAPIKeyStatus godoc
// @Security     ApiKey
// @Summary      Enable or disable an API key for an organization or user
// @Description  Disabling a revoked key succeeds; enabling it returns 404.
// @Tags         API Key
// @Accept       json
// @Produce      json
// @Param        uuid path string true "organization or user namespace uuid"
// @Param        id path string true "API key id"
// @Param        body body types.UpdateAPIKeyStatusRequest true "body"
// @Success      200  {object}  types.Response{data=types.CheckAccessTokenResp} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      401  {object}  error "Unauthorized - builtin key cannot be disabled"
// @Failure      403  {object}  error "Forbidden - user is not org admin"
// @Failure      404  {object}  error "API key not found"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /namespaces/{uuid}/apikeys/{id}/status [put]
func (h *AccessTokenHandler) UpdateAPIKeyStatus(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	userUUID := httpbase.GetCurrentUserUUID(ctx)

	nsUUID := ctx.Param("uuid")
	if nsUUID == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("uuid is required"), nil))
		return
	}
	id := ctx.Param("id")
	if id == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("id is required"), nil))
		return
	}
	idInt, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, nil))
		return
	}

	var req types.UpdateAPIKeyStatusRequest
	if err := ctx.ShouldBindJSON(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequestWithExt(ctx, err)
		return
	}

	req.ID = idInt
	req.CurrentUser = currentUser
	req.OpUUID = userUUID
	req.NSUUID = nsUUID

	token, err := h.c.SetActive(ctx, &req)
	if err != nil {
		switch {
		case errors.Is(err, errorx.ErrForbidden):
			httpbase.ForbiddenError(ctx, err)
		case errors.Is(err, errorx.ErrNotFound):
			httpbase.NotFoundError(ctx, err)
		case errors.Is(err, errorx.ErrUnauthorized):
			httpbase.UnauthorizedError(ctx, err)
		default:
			slog.ErrorContext(ctx.Request.Context(), "Failed to update API key status", slog.Any("req", req), slog.Any("error", err))
			httpbase.ServerError(ctx, err)
		}
		return
	}

	httpbase.OK(ctx, token)
}

// DeleteAPIKey godoc
// @Security     ApiKey
// @Summary      Revoke an API key for an organization or user
// @Description  Repeated revocation of the same key succeeds.
// @Tags         API Key
// @Accept       json
// @Produce      json
// @Param        id path string true "API key id"
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      403  {object}  error "Forbidden - user is not org admin"
// @Failure      401  {object}  error "Builtin key cannot be revoked"
// @Failure      404  {object}  error "API key not found"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /namespaces/{uuid}/apikeys/{id} [delete]
func (h *AccessTokenHandler) DeleteAPIKey(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	userUUID := httpbase.GetCurrentUserUUID(ctx)

	nsUUID := ctx.Param("uuid")
	if nsUUID == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("organization uuid is required"), nil))
		return
	}
	id := ctx.Param("id")
	if id == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("api_key_id is required"), nil))
		return
	}
	idInt, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, nil))
		return
	}

	req := &types.DeleteUserTokenRequest{
		Username:    currentUser,
		OpUUID:      userUUID,
		NSUUID:      nsUUID,
		ID:          idInt,
		Application: types.AccessTokenAppAIGateway,
	}

	err = h.c.Delete(ctx, req)
	if err != nil {
		switch {
		case errors.Is(err, errorx.ErrForbidden):
			httpbase.ForbiddenError(ctx, err)
		case errors.Is(err, errorx.ErrNotFound):
			httpbase.NotFoundError(ctx, err)
		case errors.Is(err, errorx.ErrUnauthorized):
			httpbase.UnauthorizedError(ctx, err)
		default:
			slog.ErrorContext(ctx.Request.Context(), "Failed to delete API key", slog.String("org_uuid", nsUUID), slog.Any("error", err))
			httpbase.ServerError(ctx, err)
		}
		return
	}

	httpbase.OK(ctx, nil)
}

// GetAPIKeyQuotas godoc
// @Security     ApiKey
// @Summary      Get all quotas for an API key
// @Tags         Access token
// @Accept       json
// @Produce      json
// @Param        token_value path string true "API key"
// @Success      200  {object}  types.Response{data=[]database.AccountAccessTokenQuota} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /token/{token_value}/quotas [get]
func (h *AccessTokenHandler) GetAPIKeyQuotas(ctx *gin.Context) {
	apiKey := ctx.Param("token_value")
	if apiKey == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("api key is required"), nil))
		return
	}
	h.getAPIKeyQuotas(ctx, apiKey)
}

// GetAPIKeyQuotasInternal fetches quotas for an API key passed in a JSON request body.
func (h *AccessTokenHandler) GetAPIKeyQuotasInternal(ctx *gin.Context) {
	var req types.GetTokenQuotasReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	h.getAPIKeyQuotas(ctx, req.Token)
}

func (h *AccessTokenHandler) getAPIKeyQuotas(ctx *gin.Context, apiKey string) {
	quotas, err := h.c.GetAPIKeyQuotas(ctx.Request.Context(), apiKey)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Failed to get API key quotas", slog.Any("error", err))
		writeTokenLookupError(ctx, err)
		return
	}

	httpbase.OK(ctx, quotas)
}

// GetBuiltinKeys is a direct User RPC for trusted platform callers. After
// namespace authorization it may create or rotate the key and return its raw
// value. The public API routes the same path to GetBuiltinKeysDisplay.
func (h *AccessTokenHandler) GetBuiltinKeys(ctx *gin.Context) {
	h.getBuiltinKeys(ctx, false)
}

// GetBuiltinKeysDisplay godoc
// @Security     ApiKey
// @Summary      Get an existing masked builtin API key
// @Description  Both public paths are read-only aliases. Neither creates nor rotates credentials.
// @Tags         API Key
// @Accept       json
// @Produce      json
// @Param        uuid path string true "organization or user namespace uuid"
// @Success      200  {object}  types.Response{data=types.CheckAccessTokenResp} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      401  {object}  types.APIUnauthorized "Authentication required"
// @Failure      403  {object}  types.APIForbidden "Namespace access denied"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /namespaces/{uuid}/apikeys/builtin [get]
// @Router       /namespaces/{uuid}/apikeys/builtin/display [get]
func (h *AccessTokenHandler) GetBuiltinKeysDisplay(ctx *gin.Context) {
	h.getBuiltinKeys(ctx, true)
}

// GetPlaygroundBuiltinKey godoc
// @Security     ApiKey
// @Summary      Resolve the builtin AI Gateway key for a playground request (internal)
// @Tags         API Key
// @Accept       json
// @Produce      json
// @Param        namespace_type  query string false "user or organization"
// @Param        namespace_uuid  query string false "organization namespace uuid"
// @Param        current_user    query string true "authenticated user name (set by the API service)"
// @Description  Internal server-to-server entry used by the model playground proxy. The raw key is returned only to the API service; membership is checked on every request.
// @Success      200  {object}  types.Response{data=types.CheckAccessTokenResp} "OK"
// @Failure      401  {object}  error "Unauthorized"
// @Failure      403  {object}  error "Forbidden - user cannot use the selected namespace"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /internal/playground/builtin-key [get]
func (h *AccessTokenHandler) GetPlaygroundBuiltinKey(ctx *gin.Context) {
	req := &types.GetAccessTokenRequest{
		Username:      httpbase.GetCurrentUser(ctx),
		OpUUID:        httpbase.GetCurrentUserUUID(ctx),
		NamespaceType: ctx.Query("namespace_type"),
		NSUUID:        ctx.Query("namespace_uuid"),
		Application:   types.AccessTokenAppAIGateway,
	}
	if req.Username == "" {
		httpbase.UnauthorizedError(ctx, errors.New("current_user is required"))
		return
	}

	key, err := h.c.GetPlaygroundBuiltinKey(ctx.Request.Context(), req)
	if err != nil {
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to get playground builtin API key",
			slog.String("namespace_type", req.NamespaceType),
			slog.String("ns_uuid", req.NSUUID),
			slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}

	httpbase.OK(ctx, key)
}

// getBuiltinKeys shares request parsing while keeping raw resolution and display reads separate.
func (h *AccessTokenHandler) getBuiltinKeys(ctx *gin.Context, masked bool) {
	currentUser := httpbase.GetCurrentUser(ctx)
	userUUID := httpbase.GetCurrentUserUUID(ctx)

	nsUUID := ctx.Param("uuid")
	if nsUUID == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("namespace uuid is required"), nil))
		return
	}

	req := &types.GetAccessTokenRequest{
		Username:    currentUser,
		OpUUID:      userUUID,
		NSUUID:      nsUUID,
		Application: types.AccessTokenAppAIGateway,
	}

	var key *types.CheckAccessTokenResp
	var err error
	if masked {
		key, err = h.c.GetBuiltinAPIKeyDisplay(ctx.Request.Context(), req)
	} else {
		key, err = h.c.GetOrCreateBuiltinAPIKey(ctx.Request.Context(), req)
	}
	if err != nil {
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to get or create builtin API key", slog.Any("req", req), slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}

	httpbase.OK(ctx, key)
}

// RefreshBuiltinKey godoc
// @Security     ApiKey
// @Summary      Refresh builtin API key for an organization or user namespace
// @Tags         API Key
// @Accept       json
// @Produce      json
// @Param        uuid path string true "organization or user namespace uuid"
// @Success      200  {object}  types.Response{data=types.CheckAccessTokenResp} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      403  {object}  error "Forbidden - user is not org admin"
// @Failure      404  {object}  error "Builtin API key not found"
// @Failure      409  {object}  error "Builtin API key state changed concurrently"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /namespaces/{uuid}/apikeys/builtin/refresh [put]
func (h *AccessTokenHandler) RefreshBuiltinKey(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	userUUID := httpbase.GetCurrentUserUUID(ctx)

	nsUUID := ctx.Param("uuid")
	if nsUUID == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("namespace uuid is required"), nil))
		return
	}

	expiry, clear, err := refreshExpiration(ctx)
	if err != nil {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, nil))
		return
	}
	req := &types.RefreshTokenReq{
		NewExpiredAt:    expiry,
		ClearExpiration: clear,
		NSUUID:          nsUUID,
		OpUUID:          userUUID,
		Username:        currentUser,
		TokenName:       string(types.AccessTokenTypeBuiltIn),
		App:             string(types.AccessTokenAppAIGateway),
	}

	token, err := h.c.RefreshToken(ctx.Request.Context(), req)
	if err != nil {
		switch {
		case errors.Is(err, errorx.ErrReqParamInvalid):
			httpbase.BadRequestWithExt(ctx, err)
		case errors.Is(err, errorx.ErrForbidden):
			httpbase.ForbiddenError(ctx, err)
		case errors.Is(err, errorx.ErrNotFound):
			httpbase.NotFoundError(ctx, err)
		case errors.Is(err, errorx.ErrAPIKeyEditConflict):
			httpbase.ConflictError(ctx, errorx.ErrAPIKeyEditConflict)
		default:
			slog.ErrorContext(ctx.Request.Context(), "Failed to refresh builtin API key", slog.Any("req", req), slog.Any("error", err))
			httpbase.ServerError(ctx, err)
		}
		return
	}

	httpbase.OK(ctx, token)
}
