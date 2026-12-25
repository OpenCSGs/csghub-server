package handler

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

// ListPullRequestActivities godoc
// @Summary List comments and reviews on a pull request
// @Tags Repository
// @Produce json
// @Param repo_type path string true "repository type"
// @Param namespace path string true "namespace"
// @Param name path string true "repository name"
// @Param number path int true "pull request number"
// @Success 200 {object} types.ResponseWithTotal{data=[]types.PullRequestActivity} "OK"
// @Router /{repo_type}/{namespace}/{name}/pulls/{number}/activities [get]
func (h *PullRequestHandler) ListPullRequestActivities(ctx *gin.Context) {
	pr, err := pullRequestActivityTarget(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	per, page, err := common.GetPerAndPageFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	entries, total, err := h.pr.ListPullRequestActivities(ctx.Request.Context(), types.ListPullRequestActivitiesReq{
		GetPullRequestReq: pr, Per: per, Page: page,
	})
	if err != nil {
		h.writeError(ctx, err)
		return
	}
	httpbase.OKWithTotal(ctx, entries, total)
}

// CreatePullRequestActivity godoc
// @Summary Comment on or review a pull request
// @Tags Repository
// @Accept json
// @Produce json
// @Param repo_type path string true "repository type"
// @Param namespace path string true "namespace"
// @Param name path string true "repository name"
// @Param number path int true "pull request number"
// @Param body body types.CreatePullRequestActivityReq true "activity"
// @Success 200 {object} types.Response{data=types.PullRequestActivity} "OK"
// @Router /{repo_type}/{namespace}/{name}/pulls/{number}/activities [post]
func (h *PullRequestHandler) CreatePullRequestActivity(ctx *gin.Context) {
	pr, err := pullRequestActivityTarget(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	var req types.CreatePullRequestActivityReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	req.GetPullRequestReq = pr
	entry, err := h.pr.CreatePullRequestActivity(ctx.Request.Context(), req)
	if err != nil {
		h.writeError(ctx, err)
		return
	}
	httpbase.OK(ctx, entry)
}

func pullRequestActivityTarget(ctx *gin.Context) (types.GetPullRequestReq, error) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		return types.GetPullRequestReq{}, err
	}
	number, err := parsePullRequestNumber(ctx)
	if err != nil {
		return types.GetPullRequestReq{}, err
	}
	return types.GetPullRequestReq{
		RepoType: common.RepoTypeFromContext(ctx), Namespace: namespace, Name: name,
		CurrentUser: httpbase.GetCurrentUser(ctx), Number: number,
	}, nil
}
