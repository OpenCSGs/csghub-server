package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/component"
)

func NewSpaceHandler(config *config.Config) (*SpaceHandler, error) {
	c, err := component.NewSpaceComponent(config)
	if err != nil {
		return nil, err
	}
	ssc, err := component.NewSensitiveComponent(config)
	if err != nil {
		return nil, fmt.Errorf("error creating sensitive component:%w", err)
	}
	repo, err := component.NewRepoComponent(config)
	if err != nil {
		return nil, fmt.Errorf("error creating repo component:%w", err)
	}
	return &SpaceHandler{
		space:                    c,
		sensitive:                ssc,
		repo:                     repo,
		spaceStatusCheckInterval: time.Duration(config.Space.StatusCheckInterval) * time.Second,
	}, nil
}

type SpaceHandler struct {
	space                    component.SpaceComponent
	sensitive                component.SensitiveComponent
	repo                     component.RepoComponent
	spaceStatusCheckInterval time.Duration
}

type spaceShareAccessChecker interface {
	AllowSharedReadAccess(ctx context.Context, namespace, name, currentUser string) (bool, error)
}

// GetAllSpaces   godoc
// @Security     ApiKey
// @Summary      Get spaces visible to current user
// @Description  get spaces visible to current user
// @Tags         Space
// @Accept       json
// @Produce      json
// @Param        current_user query string false "current user"
// @Param        search query string false "search text"
// @Param        task_tag query string false "filter by task tag"
// @Param        framework_tag query string false "filter by framework tag"
// @Param        license_tag query string false "filter by license tag"
// @Param        language_tag query string false "filter by language tag"
// @Param        sort query string false "sort by"
// @Param        source query string false "source" Enums(opencsg, huggingface, local)
// @Param        sdk query string false "filter by space sdk"
// @Param        status query string false "filter by space status" Enums(Building, BuildingFailed, Deploying, DeployFailed, Running, RuntimeError, Stopped, Sleeping, NoAppFile, NoNGINXConf)
// @Param        per query int false "per" default(20)
// @Param        page query int false "per page" default(1)
// @Success      200  {object}  types.ResponseWithTotal{data=[]types.Space,total=int} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /spaces [get]
func (h *SpaceHandler) Index(ctx *gin.Context) {
	repoFilter := new(types.RepoFilter)
	repoFilter.Tags = parseTagReqs(ctx)
	repoFilter.Username = httpbase.GetCurrentUser(ctx)
	per, page, err := common.GetPerAndPageFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	repoFilter = getFilterFromContext(ctx, repoFilter)
	if !slices.Contains(types.Sorts, repoFilter.Sort) {
		msg := fmt.Sprintf("sort parameter must be one of %v", types.Sorts)
		err := errorx.ReqParamInvalid(errors.New(msg),
			errorx.Ctx().
				Set("param", "sort").
				Set("provided", repoFilter.Sort).
				Set("allowed", types.Sorts))
		slog.ErrorContext(ctx.Request.Context(), "Bad request format,", slog.String("error", msg))
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	if repoFilter.Source != "" && !slices.Contains(types.Sources, repoFilter.Source) {
		msg := fmt.Sprintf("source parameter must be one of %v", types.Sources)
		err := errorx.ReqParamInvalid(errors.New(msg),
			errorx.Ctx().
				Set("param", "source").
				Set("provided", repoFilter.Source).
				Set("allowed", types.Sources))
		slog.ErrorContext(ctx.Request.Context(), "Bad request format,", slog.String("error", msg))
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	repoFilter.SpaceSDK = ctx.Query("sdk")
	qNeedOpWeight := ctx.Query("need_op_weight")
	needOpWeight, err := strconv.ParseBool(qNeedOpWeight)
	if err != nil {
		needOpWeight = false
	}
	spaces, total, err := h.space.Index(ctx.Request.Context(), repoFilter, per, page, needOpWeight)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Failed to get spaces", slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}
	slog.Info("Get public spaces succeed", slog.Int("count", total))
	httpbase.OKWithTotal(ctx, spaces, total)
}

// ShowSpaceDetail   godoc
// @Security     ApiKey
// @Summary      show space detail
// @Tags         Space
// @Accept       json
// @Produce      json
// @Param        namespace path string true "namespace"
// @Param        name path string true "name"
// @Param        current_user query string true "current_user"
// @Param        need_op_weight query bool false "need op weight" default(false)
// @Success      200  {object}  types.Response{data=types.Space} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      404  {object}  types.Response "Resource not found"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /spaces/{namespace}/{name} [get]
func (h *SpaceHandler) Show(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	currentUser := httpbase.GetCurrentUser(ctx)

	qNeedOpWeight := ctx.Query("need_op_weight")
	needOpWeight, err := strconv.ParseBool(qNeedOpWeight)
	if err != nil {
		needOpWeight = false
	}

	detail, err := h.space.Show(ctx.Request.Context(), namespace, name, currentUser, needOpWeight)
	if err != nil {
		if errors.Is(err, errorx.ErrRepoNotFound) {
			httpbase.NotFoundError(ctx, err)
			return
		}
		if errors.Is(err, errorx.ErrUnauthorized) {
			httpbase.UnauthorizedError(ctx, err)
			return
		}
		if errors.Is(err, errorx.ErrForbidden) || errors.Is(err, errorx.ErrInstanceShareExpiredOrRevoked) {
			httpbase.ForbiddenError(ctx, err)
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Failed to get space detail", slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}

	httpbase.OK(ctx, detail)
}

// CreateSpace   godoc
// @Security     ApiKey
// @Summary      Create a new space
// @Description  create a new space
// @Tags         Space
// @Accept       json
// @Produce      json
// @Param        current_user query string true "current_user"
// @Param        body body types.CreateSpaceReq true "body"
// @Success      200  {object}  types.Response{data=types.Space} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /spaces [post]
func (h *SpaceHandler) Create(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	var req types.CreateSpaceReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	req.Username = currentUser
	if req.Namespace == "" {
		req.Namespace = currentUser
	}

	_, err := h.sensitive.CheckRequestV2(ctx.Request.Context(), &req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to check sensitive request", slog.Any("error", err))
		httpbase.BadRequestWithExt(ctx, errorx.ErrSensitiveInfoNotAllowed)
		return
	}

	space, err := h.space.Create(ctx.Request.Context(), req)
	if err != nil {
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
		} else if errors.Is(err, errorx.ErrDatabaseDuplicateKey) {
			httpbase.BadRequestWithExt(ctx, err)
		} else {
			slog.ErrorContext(ctx.Request.Context(), "Failed to create space", slog.Any("error", err))
			httpbase.ServerError(ctx, err)
		}
		return
	}
	httpbase.OK(ctx, space)
}

// UpdateSpace   godoc
// @Security     ApiKey
// @Summary      Update a exists space
// @Description  update a exists space
// @Tags         Space
// @Accept       json
// @Produce      json
// @Param        namespace path string true "namespace"
// @Param        name path string true "name"
// @Param        current_user query string true "current_user"
// @Param        body body types.UpdateSpaceReq true "body"
// @Success      200  {object}  types.Response{data=types.Space} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /spaces/{namespace}/{name} [put]
func (h *SpaceHandler) Update(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	var req *types.UpdateSpaceReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	_, err := h.sensitive.CheckRequestV2(ctx.Request.Context(), req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to check sensitive request", slog.Any("error", err))
		httpbase.BadRequestWithExt(ctx, errorx.ErrSensitiveInfoNotAllowed)
		return
	}
	req.Username = currentUser

	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	req.Namespace = namespace
	req.Name = name

	space, err := h.space.Update(ctx.Request.Context(), req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Failed to update space", slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}

	slog.Info("Update space succeed", slog.String("space", space.Name))
	httpbase.OK(ctx, space)
}

// DeleteSpace   godoc
// @Security     ApiKey
// @Summary      Delete a exists space
// @Description  delete a exists space
// @Tags         Space
// @Accept       json
// @Produce      json
// @Param        namespace path string true "namespace"
// @Param        name path string true "name"
// @Param        current_user query string true "current_user"
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /spaces/{namespace}/{name} [delete]
func (h *SpaceHandler) Delete(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	err = h.space.Delete(ctx.Request.Context(), namespace, name, currentUser)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Failed to delete space", slog.Any("error", err))
		httpbase.ServerError(ctx, err)
		return
	}
	slog.Info("Delete space succeed", slog.String("space", name))
	httpbase.OK(ctx, nil)
}

// RunSpace   godoc
// @Security     JWT token
// @Summary      run space app
// @Tags         Space
// @Accept       json
// @Produce      json
// @Param        namespace path string true "namespace"
// @Param        name path string true "name"
// @Param        current_user query string true "current_user"
// @Success      200  {object}  string "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      403  {object}  types.APIForbidden "Space operation or release denied"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /spaces/{namespace}/{name}/run [post]
func (h *SpaceHandler) Run(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to get namespace from context", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	deployID, err := h.space.Deploy(ctx.Request.Context(), namespace, name, currentUser)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to deploy space", slog.String("namespace", namespace),
			slog.String("name", name), slog.Any("error", err))
		if errors.Is(err, errorx.ErrNoEntryFile) {
			httpbase.BadRequestWithExt(ctx, err)
		} else if errors.Is(err, errorx.ErrForbidden) || errors.Is(err, errorx.ErrSpaceSecurityAdmissionBlocked) {
			httpbase.ForbiddenError(ctx, err)
		} else {
			httpbase.ServerError(ctx, err)
		}
		return
	}

	slog.Info("space deployment created", slog.String("namespace", namespace),
		slog.String("name", name), slog.Int64("deploy_id", deployID))
	httpbase.OK(ctx, nil)
}

// WakeupSpace   godoc
// @Security     JWT token
// @Summary      wake up space app
// @Tags         Space
// @Accept       json
// @Produce      json
// @Param        namespace path string true "namespace"
// @Param        name path string true "name"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      403  {object}  types.APIForbidden "Space operation or release denied"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /spaces/{namespace}/{name}/wakeup [post]
func (h *SpaceHandler) Wakeup(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to get namespace from context", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	err = h.space.Wakeup(ctx.Request.Context(), namespace, name, currentUser)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to wakeup space", slog.String("namespace", namespace),
			slog.String("name", name), slog.Any("error", err))
		if errors.Is(err, sql.ErrNoRows) {
			httpbase.NotFoundError(ctx, err)
		} else if errors.Is(err, errorx.ErrNoEntryFile) {
			httpbase.BadRequestWithExt(ctx, err)
		} else if errors.Is(err, errorx.ErrForbidden) || errors.Is(err, errorx.ErrSpaceSecurityAdmissionBlocked) {
			httpbase.ForbiddenError(ctx, err)
		} else {
			httpbase.ServerError(ctx, err)
		}
		return
	}

	httpbase.OK(ctx, nil)
}

// StopSpace   godoc
// @Security     JWT token
// @Summary      stop space app
// @Tags         Space
// @Accept       json
// @Produce      json
// @Param        namespace path string true "namespace"
// @Param        name path string true "name"
// @Param        current_user query string true "current_user"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /spaces/{namespace}/{name}/stop [post]
func (h *SpaceHandler) Stop(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to get namespace from context", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	err = h.space.Stop(ctx.Request.Context(), namespace, name, currentUser)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to stop space", slog.String("namespace", namespace),
			slog.String("name", name), slog.Any("error", err))
		if errors.Is(err, sql.ErrNoRows) {
			httpbase.NotFoundError(ctx, err)
		} else if errors.Is(err, errorx.ErrNoEntryFile) {
			httpbase.BadRequestWithExt(ctx, err)
		} else if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
		} else {
			httpbase.ServerError(ctx, err)
		}
		return
	}

	slog.Info("stop space success", slog.String("namespace", namespace),
		slog.String("name", name))
	httpbase.OK(ctx, nil)
}

// GetSpaceStatus   godoc
// @Security     JWT token
// @Summary      get space status
// @Tags         Space
// @Accept       json
// @Produce      json
// @Param        namespace path string true "namespace"
// @Param        name path string true "name"
// @Param        current_user query string true "current_user"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /spaces/{namespace}/{name}/status [get]
func (h *SpaceHandler) Status(ctx *gin.Context) {
	if ctx.Query("test") == "true" {
		h.status(ctx)
		return
	}

	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to get namespace from context", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}

	currentUser := httpbase.GetCurrentUser(ctx)
	allow, err := h.repo.AllowReadAccess(ctx.Request.Context(), types.SpaceRepo, namespace, name, currentUser)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to check user permission", "error", err)
		httpbase.ServerError(ctx, errors.New("failed to check user permission"))
		return
	}

	var shareChecker spaceShareAccessChecker
	if checker, ok := h.space.(spaceShareAccessChecker); ok {
		shareChecker = checker
	}
	if !allow && currentUser != "" && shareChecker != nil {
		sharedAllowed, shareErr := shareChecker.AllowSharedReadAccess(ctx.Request.Context(), namespace, name, currentUser)
		if shareErr != nil {
			if errors.Is(shareErr, errorx.ErrInstanceShareExpiredOrRevoked) {
				httpbase.ForbiddenError(ctx, shareErr)
				return
			}
			slog.WarnContext(ctx.Request.Context(), "failed to check space share permission",
				slog.String("namespace", namespace), slog.String("name", name), slog.Any("error", shareErr))
		} else if sharedAllowed {
			allow = true
		}
	}

	if !allow {
		slog.Warn("user not allowed to query space status", slog.String("namespace", namespace),
			slog.String("name", name), slog.Any("username", currentUser))
		httpbase.ForbiddenError(ctx, errors.New("user not allowed to read space status"))
		return
	}

	ctx.Writer.Header().Set("Content-Type", "text/event-stream")
	ctx.Writer.Header().Set("Cache-Control", "no-cache")
	ctx.Writer.Header().Set("Connection", "keep-alive")
	ctx.Writer.Header().Set("Transfer-Encoding", "chunked")

	ctx.Writer.WriteHeader(http.StatusOK)
	ctx.Writer.Flush()

	for {
		select {
		case <-ctx.Request.Context().Done():
			slog.Info("space handler status request context done",
				slog.String("namespace", namespace), slog.String("name", name),
				slog.Any("error", ctx.Request.Context().Err()))
			return
		default:
			time.Sleep(h.spaceStatusCheckInterval)
			switch h.recheckSpaceStatusAccess(ctx, shareChecker, namespace, name, currentUser) {
			case streamAccessDenied:
				return
			case streamAccessTransientError:
				continue
			}
			//user http request context instead of gin context, so that server knows the life cycle of the request
			_, status, err := h.space.Status(ctx.Request.Context(), namespace, name)
			if err != nil {
				if isSpaceStatusTerminalShareError(err) {
					slog.WarnContext(ctx.Request.Context(), "closing space status stream on terminal error",
						slog.String("namespace", namespace), slog.String("name", name), slog.Any("error", err))
					ctx.SSEvent("error", spaceStatusTerminalErrorMessage(err))
					ctx.Writer.Flush()
					return
				}
				if deadline, ok := ctx.Request.Context().Deadline(); ok {
					slog.ErrorContext(ctx.Request.Context(), "failed to get space status in stream", slog.Any("error", err),
						slog.String("namespace", namespace), slog.String("name", name),
						slog.Any("deadline", time.Until(deadline)))
				} else {
					slog.ErrorContext(ctx.Request.Context(), "failed to get space status in stream", slog.Any("error", err),
						slog.String("namespace", namespace), slog.String("name", name))
				}
				continue
			}
			ctx.SSEvent("status", status)
			ctx.Writer.Flush()
		}
	}
}

func (h *SpaceHandler) status(ctx *gin.Context) {
	ctx.Writer.Header().Set("Content-Type", "text/event-stream")
	ctx.Writer.Header().Set("Cache-Control", "no-cache")
	ctx.Writer.Header().Set("Connection", "keep-alive")
	ctx.Writer.Header().Set("Transfer-Encoding", "chunked")

	ctx.Writer.WriteHeader(http.StatusOK)
	ctx.Writer.Flush()

	for {
		select {
		case <-ctx.Request.Context().Done():
			slog.Info("space handler status request context done", slog.Any("error", ctx.Request.Context().Err()))
			return
		default:
			time.Sleep(time.Second * 5)
			ctx.SSEvent("status", "Building")
			ctx.Writer.Flush()
			time.Sleep(time.Second * 5)
			ctx.SSEvent("status", "Running")
			ctx.Writer.Flush()
			time.Sleep(time.Second * 5)
			ctx.SSEvent("status", "Sleeping")
			ctx.Writer.Flush()
			time.Sleep(time.Second * 5)
			ctx.SSEvent("status", "Stopped")
			ctx.Writer.Flush()
		}
	}
}

func (h *SpaceHandler) recheckSpaceStatusAccess(
	ctx *gin.Context,
	shareChecker spaceShareAccessChecker,
	namespace, name, currentUser string,
) streamAccessState {
	publicAllowed, readErr := h.repo.AllowReadAccess(ctx.Request.Context(), types.SpaceRepo, namespace, name, currentUser)
	if readErr == nil && publicAllowed {
		return streamAccessAllowed
	}
	if readErr != nil && !isSpaceStatusTerminalShareError(readErr) {
		slog.WarnContext(ctx.Request.Context(), "transient error rechecking space read access; pausing stream delivery",
			slog.String("namespace", namespace), slog.String("name", name), slog.Any("error", readErr))
		return streamAccessTransientError
	}
	if currentUser != "" && shareChecker != nil {
		stillAllowed, shareErr := shareChecker.AllowSharedReadAccess(ctx.Request.Context(), namespace, name, currentUser)
		if shareErr == nil && stillAllowed {
			return streamAccessAllowed
		}
		if shareErr != nil && !isSpaceStatusTerminalShareError(shareErr) {
			slog.WarnContext(ctx.Request.Context(), "transient error checking space share status; pausing stream delivery",
				slog.String("namespace", namespace), slog.String("name", name), slog.Any("error", shareErr))
			return streamAccessTransientError
		}
		if shareErr != nil {
			ctx.SSEvent("error", spaceStatusTerminalErrorMessage(shareErr))
			ctx.Writer.Flush()
			return streamAccessDenied
		}
	}
	errMsg := errorx.ErrForbidden.Error()
	if readErr != nil {
		errMsg = spaceStatusTerminalErrorMessage(readErr)
	}
	ctx.SSEvent("error", errMsg)
	ctx.Writer.Flush()
	return streamAccessDenied
}

func isSpaceStatusTerminalShareError(err error) bool {
	return errors.Is(err, errorx.ErrInstanceShareExpiredOrRevoked) ||
		errors.Is(err, errorx.ErrForbidden) ||
		errors.Is(err, errorx.ErrUnauthorized) ||
		errors.Is(err, errorx.ErrUserNotFound) ||
		errors.Is(err, errorx.ErrDatabaseNoRows) ||
		errors.Is(err, sql.ErrNoRows)
}

func spaceStatusTerminalErrorMessage(err error) string {
	switch {
	case errors.Is(err, errorx.ErrInstanceShareExpiredOrRevoked):
		return errorx.ErrInstanceShareExpiredOrRevoked.Error()
	case errors.Is(err, errorx.ErrUnauthorized):
		return errorx.ErrUnauthorized.Error()
	case errors.Is(err, errorx.ErrDatabaseNoRows), errors.Is(err, sql.ErrNoRows):
		return errorx.ErrDatabaseNoRows.Error()
	default:
		return errorx.ErrForbidden.Error()
	}
}

// GetSpaceLogs   godoc
// @Security     JWT token
// @Summary      get space logs
// @Tags         Space
// @Accept       json
// @Produce      json
// @Param        namespace path string true "namespace"
// @Param        name path string true "name"
// @Param        current_user query string true "current_user"
// @Param        since query string false "since time. Optional values: 10mins, 30mins, 1hour, 6hours, 1day, 2days, 1week"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /spaces/{namespace}/{name}/logs [get]
func (h *SpaceHandler) Logs(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	if currentUser == "" {
		httpbase.UnauthorizedError(ctx, errorx.ErrUserNotFound)
		return
	}

	since := ctx.Query("since")
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to get namespace from context", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}

	instance := ctx.Query("instance")
	if instance != "" && !isValidLogLabelValue(instance) {
		httpbase.BadRequest(ctx, "invalid instance format")
		return
	}

	allow, err := h.repo.AllowWriteAccess(ctx.Request.Context(), types.SpaceRepo, namespace, name, currentUser)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to check user permission", "error", err)
		httpbase.ServerError(ctx, errors.New("failed to check user permission"))
		return
	}

	if !allow {
		slog.Warn("user not allowed to read space logs", slog.String("namespace", namespace),
			slog.String("name", name), slog.Any("username", currentUser))
		httpbase.ForbiddenError(ctx, errors.New("user not allowed to read space logs"))
		return
	}

	if ctx.Query("test") == "true" {
		h.testLogs(ctx)
		return
	}

	ctx.Writer.Header().Set("Content-Type", "text/event-stream")
	ctx.Writer.Header().Set("Cache-Control", "no-cache")
	ctx.Writer.Header().Set("Connection", "keep-alive")
	ctx.Writer.Header().Set("Transfer-Encoding", "chunked")

	//user http request context instead of gin context, so that server knows the life cycle of the request
	logReader, err := h.space.Logs(ctx.Request.Context(), namespace, name, since, instance)
	if err != nil {
		if deadline, ok := ctx.Request.Context().Deadline(); ok {
			slog.ErrorContext(ctx.Request.Context(), "failed to get space logs",
				slog.Any("error", err),
				slog.String("namespace", namespace), slog.String("name", name),
				slog.Any("deadline", time.Until(deadline)), slog.Bool("ok", ok),
			)
		} else {
			slog.ErrorContext(ctx.Request.Context(), "failed to get space logs",
				slog.Any("error", err),
				slog.String("namespace", namespace), slog.String("name", name),
			)
		}

		httpbase.ServerError(ctx, err)
		return
	}

	if logReader.RunLog() == nil && logReader.BuildLog() == nil {
		httpbase.ServerError(ctx, errors.New("don't find any space deploy log"))
		return
	}

	//to quickly respond the http request
	ctx.Writer.WriteHeader(http.StatusOK)
	ctx.Writer.Flush()

	heartbeatTicker := time.NewTicker(30 * time.Second)
	defer heartbeatTicker.Stop()
	for {
		select {
		case <-ctx.Request.Context().Done():
			slog.Info("space handler logs request context done",
				slog.String("namespace", namespace), slog.String("name", name),
				slog.Any("error", ctx.Request.Context().Err()))
			return
		case data, ok := <-logReader.BuildLog():
			if ok {
				ctx.SSEvent("Build", string(data))
				ctx.Writer.Flush()
			}
		case data, ok := <-logReader.RunLog():
			if ok {
				ctx.SSEvent("Container", string(data))
				ctx.Writer.Flush()
			}
		case <-heartbeatTicker.C:
			// Send a heartbeat event to keep the connection alive
			ctx.SSEvent("Heartbeat", "keep-alive")
			ctx.Writer.Flush()
		default:
			// Add a small sleep to prevent CPU spinning when no data is available
			time.Sleep(time.Second)
		}
	}
}

// @Summary      Get supported CUDA versions
// @Description  Get supported CUDA versions for a space
// @Tags         Space
// @Security     ApiKey
// @Accept       json
// @Produce      json
// @Param        resource_type query string true "resource_type"
// @Success      200  {object}  types.Response{data=[]string} "Success"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /spaces/cuda-versions [get]
func (h *SpaceHandler) GetSupportedCUDAVersions(ctx *gin.Context) {
	resourceType := ctx.Query("resource_type")
	if resourceType == "" {
		resourceType = "gpu"
	}

	versions, err := h.space.GetSupportedCUDAVersions(ctx.Request.Context(), resourceType)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to get supported cuda versions", "error", err)
		httpbase.ServerError(ctx, err)
		return
	}

	httpbase.OK(ctx, versions)
}

func (h *SpaceHandler) testLogs(ctx *gin.Context) {
	ctx.Writer.Header().Set("Content-Type", "text/event-stream")
	ctx.Writer.Header().Set("Cache-Control", "no-cache")
	ctx.Writer.Header().Set("Connection", "keep-alive")
	ctx.Writer.Header().Set("Transfer-Encoding", "chunked")

	for {
		select {
		case <-ctx.Request.Context().Done():
			return
		default:
			ctx.SSEvent("Build", "test build log message")
			ctx.SSEvent("Container", "test run log message")
			ctx.Writer.Flush()
		}
		time.Sleep(time.Second * 5)
	}
}
