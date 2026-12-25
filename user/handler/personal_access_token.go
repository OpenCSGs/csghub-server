package handler

import (
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// ListPersonalAccessTokens returns the authenticated user's masked token inventory.
// @Security ApiKey
// @Summary List personal access tokens
// @Tags Access token
// @Produce json
// @Param username path string true "Username"
// @Success 200 {object} types.Response{data=[]types.PersonalAccessToken}
// @Router /user/{username}/access-tokens [get]
func (h *AccessTokenHandler) ListPersonalAccessTokens(ctx *gin.Context) {
	tokens, err := h.personal.ListPersonal(ctx.Request.Context(), httpbase.GetCurrentUser(ctx))
	if err != nil {
		writePersonalTokenError(ctx, err)
		return
	}
	ctx.Header("Cache-Control", "no-store")
	httpbase.OK(ctx, tokens)
}

// CreatePersonalAccessToken issues a personal access token and discloses its value once.
// @Security ApiKey
// @Summary Create a personal access token
// @Tags Access token
// @Accept json
// @Produce json
// @Param username path string true "Username"
// @Param body body types.PersonalAccessTokenSettings true "Token settings"
// @Success 200 {object} types.Response{data=types.PersonalAccessTokenSecret}
// @Failure 400 {object} types.APIBadRequest
// @Router /user/{username}/access-tokens [post]
func (h *AccessTokenHandler) CreatePersonalAccessToken(ctx *gin.Context) {
	settings, ok := h.bindPersonalTokenSettings(ctx)
	if !ok {
		return
	}
	result, err := h.personal.CreatePersonal(ctx.Request.Context(), httpbase.GetCurrentUser(ctx), settings)
	if err != nil {
		writePersonalTokenError(ctx, err)
		return
	}
	ctx.Header("Cache-Control", "no-store")
	httpbase.OK(ctx, result)
}

// EditPersonalAccessToken updates the supplied name or expiration fields.
// @Security ApiKey
// @Summary Edit a personal access token
// @Tags Access token
// @Accept json
// @Param username path string true "Username"
// @Param token_id path int true "Token ID"
// @Param body body types.PersonalAccessTokenEdit true "Fields to update, expired_at accepts a future timestamp or null for no expiry"
// @Success 200 {object} types.Response
// @Failure 400 {object} types.APIBadRequest
// @Failure 404 {object} types.Response
// @Router /user/{username}/access-tokens/{token_id} [put]
func (h *AccessTokenHandler) EditPersonalAccessToken(ctx *gin.Context) {
	id, ok := bindPersonalTokenID(ctx)
	if !ok {
		return
	}
	var edit types.PersonalAccessTokenEdit
	if err := ctx.ShouldBindJSON(&edit); err != nil {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, nil))
		return
	}
	if edit.Name != nil && !h.checkPersonalTokenName(ctx, &types.PersonalAccessTokenSettings{Name: *edit.Name}) {
		return
	}
	err := h.personal.EditPersonal(ctx.Request.Context(), httpbase.GetCurrentUser(ctx), id, edit)
	writePersonalTokenMutation(ctx, err)
}

// SetPersonalAccessTokenStatus enables or disables a personal access token.
// @Security ApiKey
// @Summary Set a personal access token's status
// @Tags Access token
// @Accept json
// @Param username path string true "Username"
// @Param token_id path int true "Token ID"
// @Param body body types.PersonalAccessTokenStatus true "Enabled state"
// @Success 200 {object} types.Response
// @Failure 400 {object} types.APIBadRequest
// @Failure 404 {object} types.Response
// @Router /user/{username}/access-tokens/{token_id}/status [patch]
func (h *AccessTokenHandler) SetPersonalAccessTokenStatus(ctx *gin.Context) {
	id, ok := bindPersonalTokenID(ctx)
	if !ok {
		return
	}
	var status types.PersonalAccessTokenStatus
	if err := ctx.ShouldBindJSON(&status); err != nil {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, nil))
		return
	}
	err := h.personal.SetPersonalActive(ctx.Request.Context(), httpbase.GetCurrentUser(ctx), id, *status.Active)
	writePersonalTokenMutation(ctx, err)
}

// RefreshPersonalAccessToken rotates the selected token and discloses its new value once.
// @Security ApiKey
// @Summary Refresh a personal access token
// @Tags Access token
// @Produce json
// @Param username path string true "Username"
// @Param token_id path int true "Token ID"
// @Success 200 {object} types.Response{data=types.PersonalAccessTokenSecret}
// @Failure 404 {object} types.Response
// @Router /user/{username}/access-tokens/{token_id}/refresh [post]
func (h *AccessTokenHandler) RefreshPersonalAccessToken(ctx *gin.Context) {
	id, ok := bindPersonalTokenID(ctx)
	if !ok {
		return
	}
	result, err := h.personal.RotatePersonal(ctx.Request.Context(), httpbase.GetCurrentUser(ctx), id)
	if err != nil {
		writePersonalTokenError(ctx, err)
		return
	}
	ctx.Header("Cache-Control", "no-store")
	httpbase.OK(ctx, result)
}

// DeletePersonalAccessToken removes a single personal access token.
// @Security ApiKey
// @Summary Delete a personal access token
// @Tags Access token
// @Param username path string true "Username"
// @Param token_id path int true "Token ID"
// @Success 200 {object} types.Response
// @Failure 404 {object} types.Response
// @Router /user/{username}/access-tokens/{token_id} [delete]
func (h *AccessTokenHandler) DeletePersonalAccessToken(ctx *gin.Context) {
	id, ok := bindPersonalTokenID(ctx)
	if !ok {
		return
	}
	err := h.personal.DeletePersonal(ctx.Request.Context(), httpbase.GetCurrentUser(ctx), id)
	writePersonalTokenMutation(ctx, err)
}

// bindPersonalTokenSettings parses creation fields and checks sensitive text.
func (h *AccessTokenHandler) bindPersonalTokenSettings(ctx *gin.Context) (types.PersonalAccessTokenSettings, bool) {
	var settings types.PersonalAccessTokenSettings
	if err := ctx.ShouldBindJSON(&settings); err != nil {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(err, nil))
		return settings, false
	}
	return settings, h.checkPersonalTokenName(ctx, &settings)
}

// checkPersonalTokenName applies the existing moderation policy to supplied names.
func (h *AccessTokenHandler) checkPersonalTokenName(ctx *gin.Context, settings *types.PersonalAccessTokenSettings) bool {
	if _, err := h.sc.CheckRequestV2(ctx, settings); err != nil {
		httpbase.BadRequestWithExt(ctx, errorx.ErrSensitiveInfoNotAllowed)
		return false
	}
	return true
}

// bindPersonalTokenID rejects invalid IDs before consulting the token store.
func bindPersonalTokenID(ctx *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(ctx.Param("token_id"), 10, 64)
	if err != nil || id <= 0 {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("invalid token ID"), nil))
		return 0, false
	}
	return id, true
}

// writePersonalTokenMutation acknowledges non-secret mutations with the standard response.
func writePersonalTokenMutation(ctx *gin.Context, err error) {
	if err != nil {
		writePersonalTokenError(ctx, err)
		return
	}
	httpbase.OK(ctx, nil)
}

// writePersonalTokenError maps owner-scoped and validation failures to their HTTP statuses.
func writePersonalTokenError(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, errorx.ErrForbidden):
		httpbase.ForbiddenError(ctx, err)
	case errors.Is(err, errorx.ErrNotFound):
		httpbase.NotFoundError(ctx, err)
	case errors.Is(err, errorx.ErrReqParamInvalid), errors.Is(err, errorx.ErrAccessTokenLimitReached), errors.Is(err, errorx.ErrAccessTokenNameExists):
		httpbase.BadRequestWithExt(ctx, err)
	default:
		httpbase.ServerError(ctx, err)
	}
}
