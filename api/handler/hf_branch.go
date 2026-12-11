package handler

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/component"
)

type hfBranchBody struct {
	StartingPoint string `json:"startingPoint"`
}

// HFCreateBranch godoc
// @Security     ApiKey
// @Summary      Create a Hugging Face model or dataset branch
// @Tags         Repository
// @Accept       json
// @Produce      json
// @Param        repo_type path string true "Repository type" Enums(models,datasets)
// @Param        namespace path string true "Repository owner"
// @Param        name path string true "Repository name"
// @Param        branch path string true "New branch name"
// @Param        body body hfBranchBody true "Starting revision, defaults to the repository default branch"
// @Success      200 {object} map[string]string
// @Failure      400 {object} types.HFErrorRes
// @Failure      403 {object} types.HFErrorRes
// @Failure      404 {object} types.HFErrorRes
// @Failure      409 {object} types.HFErrorRes
// @Router       /hf/api/{repo_type}/{namespace}/{name}/branch/{branch} [post]
// @Router       /csg/api/{repo_type}/{namespace}/{name}/branch/{branch} [post]
func (h *RepoHandler) HFCreateBranch(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, types.HFErrorRes{Error: "Invalid repository"})
		return
	}
	var body hfBranchBody
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 1<<20)
	if err := ctx.ShouldBindJSON(&body); err != nil {
		ctx.JSON(http.StatusBadRequest, types.HFErrorRes{Error: "Invalid branch request"})
		return
	}

	branch := strings.TrimPrefix(ctx.Param("branchName"), "/")
	err = h.c.CreateHFBranch(ctx.Request.Context(), types.HFCreateBranchReq{
		RepoType: common.RepoTypeFromContext(ctx), Namespace: namespace, Name: name,
		CurrentUser: httpbase.GetCurrentUser(ctx), Branch: branch, StartingPoint: body.StartingPoint,
	})
	switch {
	case err == nil:
		ctx.JSON(http.StatusOK, gin.H{"ref": "refs/heads/" + branch})
	case errors.Is(err, component.ErrInvalidHFBranch):
		ctx.JSON(http.StatusBadRequest, types.HFErrorRes{Error: "Invalid branch name"})
	case errors.Is(err, errorx.ErrForbidden):
		ctx.JSON(http.StatusForbidden, types.HFErrorRes{Error: "Write access required"})
	case errors.Is(err, errorx.ErrAlreadyExists):
		ctx.JSON(http.StatusConflict, types.HFErrorRes{Error: "Branch already exists"})
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, errorx.ErrNotFound):
		hfNotFound(ctx, "RepoNotFound", "Repository not found")
	case errors.Is(err, errorx.ErrGitCommitNotFound):
		hfNotFound(ctx, "RevisionNotFound", "Starting revision not found")
	default:
		httpbase.ServerError(ctx, err)
	}
}
