package handler

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

// ListPullRequestReviewComments godoc
// @Summary List line-level review comments on a pull request
// @Tags Repository
// @Produce json
// @Param repo_type path string true "repository type"
// @Param namespace path string true "namespace"
// @Param name path string true "repository name"
// @Param number path int true "pull request number"
// @Success 200 {object} types.ResponseWithTotal{data=[]types.PullRequestReviewComment} "OK"
// @Router /{repo_type}/{namespace}/{name}/pulls/{number}/review-comments [get]
func (h *PullRequestHandler) ListPullRequestReviewComments(ctx *gin.Context) {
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
	comments, total, err := h.pr.ListPullRequestReviewComments(ctx.Request.Context(), types.ListPullRequestReviewCommentsReq{
		GetPullRequestReq: pr, Per: per, Page: page,
	})
	if err != nil {
		h.writeError(ctx, err)
		return
	}
	httpbase.OKWithTotal(ctx, comments, total)
}

// CreatePullRequestReview godoc
// @Summary Submit line-level review comments on a pull request
// @Tags Repository
// @Accept json
// @Produce json
// @Param repo_type path string true "repository type"
// @Param namespace path string true "namespace"
// @Param name path string true "repository name"
// @Param number path int true "pull request number"
// @Param body body types.CreatePullRequestReviewReq true "review"
// @Success 200 {object} types.Response{data=types.PullRequestReview} "OK"
// @Router /{repo_type}/{namespace}/{name}/pulls/{number}/reviews [post]
func (h *PullRequestHandler) CreatePullRequestReview(ctx *gin.Context) {
	pr, err := pullRequestActivityTarget(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	var req types.CreatePullRequestReviewReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	req.GetPullRequestReq = pr
	review, err := h.pr.CreatePullRequestReview(ctx.Request.Context(), req)
	if err != nil {
		h.writeError(ctx, err)
		return
	}
	httpbase.OK(ctx, review)
}
