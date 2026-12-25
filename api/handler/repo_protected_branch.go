package handler

import (
	"errors"
	"log/slog"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

// GetBranchWritePermission godoc
// @Summary      Check whether the current user can commit directly to a branch
// @Tags         Repository
// @Produce      json
// @Param        repo_type path string true "repository type"
// @Param        namespace path string true "namespace"
// @Param        name path string true "repository name"
// @Param        branch query string true "branch name"
// @Success      200 {object} types.Response{data=types.BranchWritePermission} "OK"
// @Failure      400 {object} types.APIBadRequest "Bad request"
// @Failure      403 {object} types.APIForbidden "Forbidden"
// @Router       /{repo_type}/{namespace}/{name}/branch_write_permission [get]
func (h *RepoHandler) GetBranchWritePermission(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	branch := ctx.Query("branch")
	if branch == "" || strings.TrimSpace(branch) != branch {
		httpbase.BadRequest(ctx, "branch is required")
		return
	}
	permission, err := h.c.GetBranchWritePermission(ctx.Request.Context(), types.GetBranchWritePermissionReq{
		RepoType: common.RepoTypeFromContext(ctx), Namespace: namespace, Name: name,
		CurrentUser: httpbase.GetCurrentUser(ctx), Branch: branch,
	})
	if err != nil {
		h.writeProtectedBranchError(ctx, err)
		return
	}
	ctx.Header("Cache-Control", "private, no-store")
	httpbase.OK(ctx, permission)
}

// ListProtectedBranches godoc
// @Summary      List protected branches
// @Description  List the protected-branch rules of a repository
// @Tags         Repository
// @Produce      json
// @Param        repo_type path string true "models,datasets,codes or spaces" Enums(models,datasets,codes,spaces)
// @Param        namespace path string true "namespace"
// @Param        name path string true "repository name"
// @Success      200 {object} types.Response{data=[]types.ProtectedBranch} "OK"
// @Failure      403 {object} types.APIForbidden "Forbidden"
// @Failure      500 {object} types.APIInternalServerError "Internal server error"
// @Router       /{repo_type}/{namespace}/{name}/protected_branches [get]
func (h *RepoHandler) ListProtectedBranches(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	rules, err := h.c.ListProtectedBranches(ctx.Request.Context(), types.ListProtectedBranchesReq{
		RepoType: common.RepoTypeFromContext(ctx), Namespace: namespace, Name: name,
		CurrentUser: httpbase.GetCurrentUser(ctx),
	})
	if err != nil {
		h.writeProtectedBranchError(ctx, err)
		return
	}
	httpbase.OK(ctx, rules)
}

// CreateProtectedBranch godoc
// @Summary      Create a protected branch rule
// @Description  Create a branch or wildcard pattern whose direct pushes are restricted
// @Tags         Repository
// @Accept       json
// @Produce      json
// @Param        repo_type path string true "models,datasets,codes or spaces" Enums(models,datasets,codes,spaces)
// @Param        namespace path string true "namespace"
// @Param        name path string true "repository name"
// @Param        body body types.CreateProtectedBranchReq true "body"
// @Success      200 {object} types.Response{data=types.ProtectedBranch} "OK"
// @Failure      400 {object} types.APIBadRequest "Bad request"
// @Failure      403 {object} types.APIForbidden "Forbidden"
// @Failure      500 {object} types.APIInternalServerError "Internal server error"
// @Router       /{repo_type}/{namespace}/{name}/protected_branches [post]
func (h *RepoHandler) CreateProtectedBranch(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	var req types.CreateProtectedBranchReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	req.RepoType = common.RepoTypeFromContext(ctx)
	req.Namespace = namespace
	req.Name = name
	req.CurrentUser = httpbase.GetCurrentUser(ctx)
	rule, err := h.c.CreateProtectedBranch(ctx.Request.Context(), req)
	if err != nil {
		h.writeProtectedBranchError(ctx, err)
		return
	}
	httpbase.OK(ctx, rule)
}

// UpdateProtectedBranch godoc
// @Summary      Update a protected branch rule
// @Description  Replace the pattern and owner-push switch of a protected-branch rule
// @Tags         Repository
// @Accept       json
// @Produce      json
// @Param        repo_type path string true "models,datasets,codes or spaces" Enums(models,datasets,codes,spaces)
// @Param        namespace path string true "namespace"
// @Param        name path string true "repository name"
// @Param        id path int true "rule id"
// @Param        body body types.UpdateProtectedBranchReq true "body"
// @Success      200 {object} types.Response{data=types.ProtectedBranch} "OK"
// @Failure      400 {object} types.APIBadRequest "Bad request"
// @Failure      403 {object} types.APIForbidden "Forbidden"
// @Failure      404 {object} types.APINotFound "Not found"
// @Failure      500 {object} types.APIInternalServerError "Internal server error"
// @Router       /{repo_type}/{namespace}/{name}/protected_branches/{id} [put]
func (h *RepoHandler) UpdateProtectedBranch(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	id, err := strconv.ParseInt(ctx.Param("id"), 10, 64)
	if err != nil {
		httpbase.BadRequest(ctx, "invalid protected branch id")
		return
	}
	var req types.UpdateProtectedBranchReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	req.ID = id
	req.RepoType = common.RepoTypeFromContext(ctx)
	req.Namespace = namespace
	req.Name = name
	req.CurrentUser = httpbase.GetCurrentUser(ctx)
	rule, err := h.c.UpdateProtectedBranch(ctx.Request.Context(), req)
	if err != nil {
		h.writeProtectedBranchError(ctx, err)
		return
	}
	httpbase.OK(ctx, rule)
}

// DeleteProtectedBranch godoc
// @Summary      Delete a protected branch rule
// @Description  Remove a protected-branch rule from a repository
// @Tags         Repository
// @Produce      json
// @Param        repo_type path string true "models,datasets,codes or spaces" Enums(models,datasets,codes,spaces)
// @Param        namespace path string true "namespace"
// @Param        name path string true "repository name"
// @Param        id path int true "rule id"
// @Success      200 {object} types.Response{} "OK"
// @Failure      403 {object} types.APIForbidden "Forbidden"
// @Failure      404 {object} types.APINotFound "Not found"
// @Failure      500 {object} types.APIInternalServerError "Internal server error"
// @Router       /{repo_type}/{namespace}/{name}/protected_branches/{id} [delete]
func (h *RepoHandler) DeleteProtectedBranch(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	id, err := strconv.ParseInt(ctx.Param("id"), 10, 64)
	if err != nil {
		httpbase.BadRequest(ctx, "invalid protected branch id")
		return
	}
	err = h.c.DeleteProtectedBranch(ctx.Request.Context(), types.DeleteProtectedBranchReq{
		ID: id, RepoType: common.RepoTypeFromContext(ctx), Namespace: namespace, Name: name,
		CurrentUser: httpbase.GetCurrentUser(ctx),
	})
	if err != nil {
		h.writeProtectedBranchError(ctx, err)
		return
	}
	httpbase.OK(ctx, nil)
}

func (h *RepoHandler) writeProtectedBranchError(ctx *gin.Context, err error) {
	slog.ErrorContext(ctx.Request.Context(), "protected branch request failed", slog.Any("error", err))
	switch {
	case errors.Is(err, errorx.ErrForbidden):
		httpbase.ForbiddenError(ctx, err)
	case errors.Is(err, errorx.ErrNotFound):
		httpbase.NotFoundError(ctx, err)
	case errors.Is(err, errorx.ErrBadRequest), errors.Is(err, errorx.ErrAlreadyExists):
		httpbase.BadRequest(ctx, err.Error())
	default:
		httpbase.ServerError(ctx, err)
	}
}
