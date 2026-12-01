package handler

import (
	"encoding/hex"
	"log/slog"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/temporal"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
	dvCom "opencsg.com/csghub-server/dataviewer/common"
	"opencsg.com/csghub-server/dataviewer/component"
)

type CallbackHandler struct {
	callbackComp component.CallbackComponent
}

func NewCallBackHandler(cfg *config.Config, tc temporal.Client, gs gitserver.GitServer) (*CallbackHandler, error) {
	callbackComp, err := component.NewCallbackComponent(cfg, tc, gs)
	if err != nil {
		return nil, err
	}
	return &CallbackHandler{
		callbackComp: callbackComp,
	}, nil
}

func (h *CallbackHandler) Callback(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		slog.Error("Bad repo request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	branch := ctx.Param("branch")

	req := types.UpdateViewerReq{
		Namespace:   namespace,
		Name:        name,
		Branch:      branch,
		CurrentUser: currentUser,
		RepoType:    types.DatasetRepo,
	}

	if branch == "" {
		var publication types.UpdateViewerReq
		if err := ctx.ShouldBindJSON(&publication); err != nil {
			httpbase.BadRequest(ctx, err.Error())
			return
		}
		digest, err := hex.DecodeString(publication.PublicationSHA)
		if err != nil || (len(digest) != 20 && len(digest) != 32) || publication.RepoID <= 0 || publication.Branch == "" {
			httpbase.BadRequest(ctx, "invalid publication receipt")
			return
		}
		req.Branch, req.RepoID, req.PublicationSHA = publication.Branch, publication.RepoID, publication.PublicationSHA
	}
	if req.Branch == dvCom.ParquetBranch || req.Branch == dvCom.DuckdbBranch {
		httpbase.OK(ctx, nil)
		return
	}

	resp, err := h.callbackComp.TriggerDataviewUpdateWorkflow(ctx.Request.Context(), req)
	if err != nil {
		slog.Error("fail to trigger workflow", slog.Any("req", req), slog.Any("error", err))
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	httpbase.OK(ctx, resp)
}
