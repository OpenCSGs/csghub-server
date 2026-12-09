package handler

import (
	"errors"
	"log/slog"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

// SimReadyAssets godoc
// @Security     ApiKey
// @Summary      List SimReady 3D asset packages of a dataset
// @Description  Returns the package count and up to 15 preview entries (root USD file and thumbnail path) of the SimReady packages found in the repository.
// @Tags         Repository
// @Accept       json
// @Produce      json
// @Param        namespace path string true "Repository namespace"
// @Param        name path string true "Repository name"
// @Param        ref query string false "Branch or tag, defaults to the default branch"
// @Success      200 {object} types.SimReadyAssetsResp
// @Failure      400 {object} httpbase.R
// @Failure      403 {object} httpbase.R
// @Failure      404 {object} httpbase.R
// @Failure      500 {object} httpbase.R
// @Router       /datasets/{namespace}/{name}/simready_assets [get]
func (h *RepoHandler) SimReadyAssets(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}

	req := &types.SimReadyAssetsReq{
		Namespace:   namespace,
		Name:        name,
		Ref:         ctx.Query("ref"),
		RepoType:    common.RepoTypeFromContext(ctx),
		CurrentUser: httpbase.GetCurrentUser(ctx),
	}

	resp, err := h.c.SimReadyAssets(ctx.Request.Context(), req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Failed to get simready assets",
			"repo_type", string(req.RepoType), "namespace", namespace, "name", name, "error", err)
		switch {
		case errors.Is(err, errorx.ErrForbidden):
			httpbase.ForbiddenError(ctx, err)
		case errors.Is(err, errorx.ErrNotFound):
			httpbase.NotFoundError(ctx, err)
		default:
			httpbase.ServerError(ctx, err)
		}
		return
	}

	httpbase.OK(ctx, resp)
}
