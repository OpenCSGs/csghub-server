//go:build !ee && !saas

package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

// MirrorFromSaas godoc
// @Security     ApiKey
// @Summary      Mirror repo from OpenCSG Saas(only on-premises)
// @Tags         Repository
// @Accept       json
// @Produce      json
// @Param        repo_type path string true "models,datasets,codes or spaces" Enums(models,datasets,codes,spaces)
// @Param        namespace path string true "repo owner name"
// @Param        name path string true "repo name"
// @Success      202  {object}  types.Response{data=types.MirrorFromSaasResponse} "Accepted"
// @Failure      403  {object}  types.APIForbidden "Forbidden"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /{repo_type}/{namespace}/{name}/mirror_from_saas [post]
func (h *RepoHandler) MirrorFromSaas(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	repoType := common.RepoTypeFromContext(ctx)
	if !strings.HasPrefix(namespace, types.OpenCSGPrefix) {
		httpbase.BadRequest(ctx, "Repo could not be mirrored")
		return
	}
	result, err := h.mirror.MirrorFromSaas(ctx.Request.Context(), types.MirrorFromSaasReq{
		Namespace:   namespace,
		Name:        name,
		RepoType:    repoType,
		CurrentUser: httpbase.GetCurrentUser(ctx),
	})
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Failed to create mirror for", slog.String("repo_type", string(repoType)), slog.String("path", fmt.Sprintf("%s/%s", namespace, name)), "error", err)
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
			return
		}
		httpbase.ServerError(ctx, err)
		return
	}
	httpbase.Accepted(ctx, result)
}

// MirrorFromSaasStatus godoc
// @Security     ApiKey
// @Summary      Get the current OpenCSG SaaS mirror synchronization status
// @Tags         Repository
// @Produce      json
// @Param        repo_type path string true "models,datasets,codes,spaces,prompts,mcp or skills"
// @Param        namespace path string true "repo owner name"
// @Param        name path string true "repo name"
// @Param        task_id query int false "task observed by the caller"
// @Success      200  {object}  types.Response{data=types.MirrorSyncStatusResponse} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      403  {object}  types.APIForbidden "Forbidden"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /{repo_type}/{namespace}/{name}/mirror_from_saas/status [get]
func (h *RepoHandler) MirrorFromSaasStatus(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil || !strings.HasPrefix(namespace, types.OpenCSGPrefix) {
		httpbase.BadRequest(ctx, "Repo could not be mirrored")
		return
	}
	var requestedTaskID int64
	if value := ctx.Query("task_id"); value != "" {
		requestedTaskID, err = strconv.ParseInt(value, 10, 64)
		if err != nil || requestedTaskID <= 0 {
			httpbase.BadRequest(ctx, "Invalid task_id")
			return
		}
	}
	repoType := common.RepoTypeFromContext(ctx)
	result, err := h.mirror.MirrorFromSaasStatus(ctx.Request.Context(), types.MirrorFromSaasStatusReq{
		Namespace:       namespace,
		Name:            name,
		RepoType:        repoType,
		CurrentUser:     httpbase.GetCurrentUser(ctx),
		RequestedTaskID: requestedTaskID,
	})
	if err != nil {
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to get SaaS mirror status", "error", err)
		httpbase.ServerError(ctx, err)
		return
	}
	httpbase.OK(ctx, result)
}

func (h *RepoHandler) SDKListFiles(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	ref := ctx.Param("ref")
	mappedBranch := ctx.Param("branch_mapped")
	if mappedBranch != "" {
		ref = mappedBranch
	}
	repoType := common.RepoTypeFromContext(ctx)

	files, err := h.c.SDKListFiles(ctx.Request.Context(), repoType, namespace, name, ref, currentUser)
	if err != nil {
		if ref != "" && isHFTreeNotFound(err) {
			hfTreeNotFound(ctx, "", ref)
			return
		}

		if errors.Is(err, errorx.ErrUnauthorized) {
			slog.ErrorContext(ctx.Request.Context(), "permission denied when accessing repo", slog.String("repo_type", string(repoType)), slog.Any("path", fmt.Sprintf("%s/%s", namespace, name)))
			httpbase.UnauthorizedError(ctx, err)
			return
		}
		if errors.Is(err, errorx.ErrNotFound) {
			slog.ErrorContext(ctx.Request.Context(), "repo not found", slog.String("repo_type", string(repoType)), slog.Any("path", fmt.Sprintf("%s/%s", namespace, name)))
			httpbase.NotFoundError(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Error listing repo files", "error", err)
		httpbase.ServerError(ctx, err)
		return
	}

	ctx.JSON(http.StatusOK, files)
}
