package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/component"
)

type PullRequestHandler struct {
	pr component.PullRequestComponent
}

func NewPullRequestHandler(config *config.Config) (*PullRequestHandler, error) {
	pr, err := component.NewPullRequestComponent(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create pull request component: %w", err)
	}
	return &PullRequestHandler{pr: pr}, nil
}

// CreatePullRequest godoc
// @Summary      Create a pull request
// @Tags         Repository
// @Accept       json
// @Produce      json
// @Param        repo_type path string true "models,datasets,codes or spaces" Enums(models,datasets,codes,spaces)
// @Param        namespace path string true "namespace"
// @Param        name path string true "repository name"
// @Param        body body types.CreatePullRequestReq true "body"
// @Success      200 {object} types.Response{data=types.PullRequest} "OK"
// @Router       /{repo_type}/{namespace}/{name}/pulls [post]
func (h *PullRequestHandler) CreatePullRequest(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	var req types.CreatePullRequestReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	req.RepoType = common.RepoTypeFromContext(ctx)
	req.Namespace = namespace
	req.Name = name
	req.CurrentUser = httpbase.GetCurrentUser(ctx)
	pr, err := h.pr.CreatePullRequest(ctx.Request.Context(), req)
	if err != nil {
		h.writeError(ctx, err)
		return
	}
	httpbase.OK(ctx, pr)
}

// ListPullRequests godoc
// @Summary      List pull requests
// @Tags         Repository
// @Produce      json
// @Param        repo_type path string true "models,datasets,codes or spaces" Enums(models,datasets,codes,spaces)
// @Param        namespace path string true "namespace"
// @Param        name path string true "repository name"
// @Param        status query string false "open or merged"
// @Success      200 {object} types.ResponseWithTotal{data=[]types.PullRequest} "OK"
// @Router       /{repo_type}/{namespace}/{name}/pulls [get]
func (h *PullRequestHandler) ListPullRequests(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	per, page, err := common.GetPerAndPageFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	prs, total, err := h.pr.ListPullRequests(ctx.Request.Context(), types.ListPullRequestsReq{
		RepoType: common.RepoTypeFromContext(ctx), Namespace: namespace, Name: name,
		CurrentUser: httpbase.GetCurrentUser(ctx), Status: types.PullRequestStatus(ctx.Query("status")),
		Per: per, Page: page,
	})
	if err != nil {
		h.writeError(ctx, err)
		return
	}
	httpbase.OKWithTotal(ctx, prs, total)
}

// ShowPullRequest godoc
// @Summary      Show a pull request
// @Tags         Repository
// @Produce      json
// @Param        repo_type path string true "models,datasets,codes or spaces" Enums(models,datasets,codes,spaces)
// @Param        namespace path string true "namespace"
// @Param        name path string true "repository name"
// @Param        number path int true "pull request number"
// @Success      200 {object} types.Response{data=types.PullRequest} "OK"
// @Router       /{repo_type}/{namespace}/{name}/pulls/{number} [get]
func (h *PullRequestHandler) ShowPullRequest(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	number, err := parsePullRequestNumber(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	pr, err := h.pr.GetPullRequest(ctx.Request.Context(), types.GetPullRequestReq{
		RepoType: common.RepoTypeFromContext(ctx), Namespace: namespace, Name: name,
		CurrentUser: httpbase.GetCurrentUser(ctx), Number: number,
	})
	if err != nil {
		h.writeError(ctx, err)
		return
	}
	httpbase.OK(ctx, pr)
}

// ListPullRequestFiles godoc
// @Summary      List changed files of a pull request
// @Tags         Repository
// @Produce      json
// @Param        repo_type path string true "models,datasets,codes or spaces" Enums(models,datasets,codes,spaces)
// @Param        namespace path string true "namespace"
// @Param        name path string true "repository name"
// @Param        number path int true "pull request number"
// @Param        include_patch query bool false "include per-file patches"
// @Success      200 {object} types.Response{data=types.PullRequestFilesResp} "OK"
// @Router       /{repo_type}/{namespace}/{name}/pulls/{number}/files [get]
func (h *PullRequestHandler) ListPullRequestFiles(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	number, err := parsePullRequestNumber(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	per, page, err := common.GetPerAndPageFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	resp, err := h.pr.ListPullRequestFiles(ctx.Request.Context(), types.ListPullRequestFilesReq{
		RepoType: common.RepoTypeFromContext(ctx), Namespace: namespace, Name: name,
		CurrentUser: httpbase.GetCurrentUser(ctx), Number: number, Per: per, Page: page,
		IncludePatch: ctx.Query("include_patch") == "true",
	})
	if err != nil {
		h.writeError(ctx, err)
		return
	}
	httpbase.OK(ctx, resp)
}

// MergePullRequest godoc
// @Summary      Merge a pull request
// @Tags         Repository
// @Accept       json
// @Produce      json
// @Param        repo_type path string true "models,datasets,codes or spaces" Enums(models,datasets,codes,spaces)
// @Param        namespace path string true "namespace"
// @Param        name path string true "repository name"
// @Param        number path int true "pull request number"
// @Param        body body types.MergePullRequestReq true "body"
// @Success      200 {object} types.Response{data=types.MergePullRequestResp} "OK"
// @Router       /{repo_type}/{namespace}/{name}/pulls/{number}/merge [post]
func (h *PullRequestHandler) MergePullRequest(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	number, err := parsePullRequestNumber(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	var req types.MergePullRequestReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	req.RepoType = common.RepoTypeFromContext(ctx)
	req.Namespace = namespace
	req.Name = name
	req.CurrentUser = httpbase.GetCurrentUser(ctx)
	req.Number = number
	resp, err := h.pr.MergePullRequest(ctx.Request.Context(), req)
	if err != nil {
		h.writeError(ctx, err)
		return
	}
	httpbase.OK(ctx, resp)
}

func (h *PullRequestHandler) writeError(ctx *gin.Context, err error) {
	slog.ErrorContext(ctx.Request.Context(), "pull request request failed", slog.Any("error", err))
	switch {
	case errors.Is(err, component.ErrPullRequestVersionChanged):
		httpbase.ConflictError(ctx, errorx.PullRequestVersionChanged(err))
	case errors.Is(err, component.ErrPullRequestAlreadyOpen),
		errors.Is(err, component.ErrPullRequestMergeInProgress),
		errors.Is(err, component.ErrPullRequestMergeUnconfirmed),
		errors.Is(err, component.ErrPullRequestTargetAdvanced),
		errors.Is(err, component.ErrPullRequestMergeConflict),
		errors.Is(err, component.ErrPullRequestReviewAnchorStale):
		httpbase.ConflictError(ctx, err)
	case errors.Is(err, component.ErrPullRequestNoChanges),
		errors.Is(err, component.ErrPullRequestBranchNotFound),
		errors.Is(err, errorx.ErrBadRequest),
		errors.Is(err, errorx.ErrAlreadyExists):
		httpbase.BadRequest(ctx, err.Error())
	case errors.Is(err, errorx.ErrForbidden):
		httpbase.ForbiddenError(ctx, err)
	case errors.Is(err, errorx.ErrNotFound):
		httpbase.NotFoundError(ctx, err)
	default:
		httpbase.ServerError(ctx, err)
	}
}

func parsePullRequestNumber(ctx *gin.Context) (int64, error) {
	number, err := strconv.ParseInt(ctx.Param("number"), 10, 64)
	if err != nil || number <= 0 {
		return 0, fmt.Errorf("invalid pull request number")
	}
	return number, nil
}
