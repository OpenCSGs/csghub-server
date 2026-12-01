package handler

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"opencsg.com/csghub-server/common/utils/common"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/golang/gddo/httputil"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/analytics"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/component"
)

func NewGitHTTPHandler(config *config.Config) (*GitHTTPHandler, error) {
	uc, err := component.NewGitHTTPComponent(config)
	if err != nil {
		return nil, err
	}
	return &GitHTTPHandler{
		gitHttp:   uc,
		analytics: analytics.Default(),
	}, nil
}

type GitHTTPHandler struct {
	gitHttp   component.GitHTTPComponent
	analytics analytics.Publisher
}

func (h *GitHTTPHandler) InfoRefs(ctx *gin.Context) {
	rpc := ctx.Query("service")
	if !(rpc == "git-upload-pack" || rpc == "git-receive-pack") {
		httpbase.NotFoundError(ctx, errors.New("service not found"))
	}
	ctx.Header("Content-Type", fmt.Sprintf("application/x-%s-advertisement", rpc))
	ctx.Header("Cache-Control", "no-cache")

	gitProtocol := ctx.GetHeader("Git-Protocol")

	offers := []string{"gzip", "identity"}
	encoding := httputil.NegotiateContentEncoding(ctx.Request, offers)
	req := types.InfoRefsReq{
		Namespace:   ctx.GetString("namespace"),
		Name:        ctx.GetString("name"),
		RepoType:    types.RepositoryType(ctx.GetString("repo_type")),
		Rpc:         rpc,
		GitProtocol: gitProtocol,
		CurrentUser: httpbase.GetCurrentUser(ctx),
	}
	reader, err := h.gitHttp.InfoRefs(ctx.Request.Context(), req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "git http info refs", slog.Any("error", err))
		if errors.Is(err, errorx.ErrUnauthorized) {
			ctx.Header("WWW-Authenticate", "Basic realm=opencsg-git")
			ctx.PureJSON(http.StatusUnauthorized, nil)
			return
		}

		var msg string
		if errors.Is(err, errorx.ErrForbidden) {
			msg = "You do not have permission to access this repository."
		} else if errors.Is(err, errorx.ErrServiceUnavaliable) {
			msg = "Mirror repository is currently syncing. Please try again later."
		} else if errors.Is(err, errorx.ErrUsingGitInXnetRepository) {
			msg = "Git operations are not supported in Xnet-enabled repositories. For an improved experience and better results, consider using the SDK/CLI."
		} else {
			httpbase.ServerError(ctx, err)
			return
		}

		body := pktLine("# service="+rpc+"\n") + "0000" + pktLine("ERR "+msg+"\n")

		ctx.Header("Content-Type", "application/x-"+rpc+"-advertisement")
		ctx.Writer.WriteHeader(http.StatusOK)
		_, _ = ctx.Writer.Write([]byte(body))

		return
	}

	if encoding == "gzip" {
		gzWriter := gzip.NewWriter(ctx.Writer)
		defer gzWriter.Close()

		gzRespWriter := &gzipResponseWriter{
			ResponseWriter: ctx.Writer,
			writer:         gzWriter,
		}
		ctx.Writer = gzRespWriter
		ctx.Header("Content-Encoding", "gzip")
	}

	if _, err = io.Copy(ctx.Writer, reader); err != nil {
		httpbase.ServerError(ctx, err)
		return
	}
}

// func (h *GitHTTPHandler) HEAD(ctx *gin.Context) {
// 	httpbase.OK(ctx, nil)
// }

func (h *GitHTTPHandler) GitUploadPack(ctx *gin.Context) {
	gitProtocol := ctx.GetHeader("Git-Protocol")
	req := types.GitUploadPackReq{
		Namespace:   ctx.GetString("namespace"),
		Name:        ctx.GetString("name"),
		RepoType:    types.RepositoryType(ctx.GetString("repo_type")),
		GitProtocol: gitProtocol,
		Request:     ctx.Request,
		Writer:      ctx.Writer,
		CurrentUser: httpbase.GetCurrentUser(ctx),
	}
	action := getService(ctx.Request)

	ctx.Header("Content-Type", fmt.Sprintf("application/x-%s-result", action))
	ctx.Header("Cache-Control", "no-cache")

	err := h.gitHttp.GitUploadPack(ctx.Request.Context(), req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "git http upload pack error", slog.Any("error", err))
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.ForbiddenError(ctx, err)
			return
		}
		httpbase.ServerError(ctx, err)
		return
	}
	if req.RepoType == types.ModelRepo {
		captureStandaloneModelDownload(ctx, h.analytics, modelDownloadEvent{
			Name:         modelGitClonePackServed,
			Namespace:    req.Namespace,
			RepoName:     req.Name,
			Channel:      downloadChannelHTTPSGit,
			DeliveryType: deliveryTypeGitPack,
		})
	}
}

func (h *GitHTTPHandler) GitReceivePack(ctx *gin.Context) {
	var (
		contentLength int64
		err           error
	)
	gitProtocol := ctx.GetHeader("Git-Protocol")
	contentLengthStr := ctx.GetHeader("Content-Length")
	if contentLengthStr != "" {
		contentLength, err = strconv.ParseInt(contentLengthStr, 10, 64)
		if err != nil {
			ctx.PureJSON(http.StatusBadRequest, gin.H{
				"error": "invalid Content-Length",
			})
			return
		}
	}

	req := types.GitUploadPackReq{
		Namespace:     ctx.GetString("namespace"),
		Name:          ctx.GetString("name"),
		RepoType:      types.RepositoryType(ctx.GetString("repo_type")),
		GitProtocol:   gitProtocol,
		Request:       ctx.Request,
		Writer:        ctx.Writer,
		CurrentUser:   httpbase.GetCurrentUser(ctx),
		ContentLength: contentLength,
	}
	action := getService(ctx.Request)

	ctx.Header("Content-Type", fmt.Sprintf("application/x-%s-result", action))
	ctx.Header("Cache-Control", "no-cache")

	err = h.gitHttp.GitReceivePack(ctx.Request.Context(), req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "git http upload pack failed", slog.Any("error", err))
		if errors.Is(err, errorx.ErrContentLengthTooLarge) {
			ctx.PureJSON(http.StatusBadRequest, gin.H{
				"error": "File too large. Please track it using Git LFS.",
			})
		}
		if errors.Is(err, errorx.ErrUnauthorized) {
			ctx.Header("WWW-Authenticate", "Basic realm=opencsg-git")
			ctx.PureJSON(http.StatusUnauthorized, nil)
			return
		}

		if errors.Is(err, errorx.ErrForbidden) {
			ctx.PureJSON(http.StatusForbidden, gin.H{
				"error": "You do not have permission to access this repository.",
			})
			return
		}
		httpbase.ServerError(ctx, err)
		return
	}
}

func (h *GitHTTPHandler) LfsBatch(ctx *gin.Context) {
	var batchRequest types.BatchRequest
	if err := ctx.ShouldBindJSON(&batchRequest); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}

	batchRequest.CurrentUser = httpbase.GetCurrentUser(ctx)
	batchRequest.Authorization = ctx.Request.Header.Get("Authorization")
	batchRequest.Namespace = ctx.GetString("namespace")
	batchRequest.Name = ctx.GetString("name")
	batchRequest.RepoType = types.RepositoryType(ctx.GetString("repo_type"))

	objectResponse, err := h.gitHttp.LFSBatch(ctx.Request.Context(), batchRequest)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "git http lfs batch error", slog.Any("error", err))
		httpErr := &errorx.HTTPError{}
		switch {
		case errors.Is(err, errorx.ErrUnauthorized):
			ctx.Header("WWW-Authenticate", "Basic realm=opencsg-git")
			ctx.PureJSON(http.StatusUnauthorized, nil)
			return
		case errors.Is(err, errorx.ErrForbidden):
			ctx.PureJSON(http.StatusForbidden, gin.H{
				"error": "You do not have permission to access this repository.",
			})
			return
		case errors.As(err, &httpErr):
			ctx.PureJSON(httpErr.StatusCode, httpErr.Message)
			return
		}
		httpbase.ServerError(ctx, err)
		return
	}
	ctx.Header("Content-Type", types.LfsMediaType)
	ctx.PureJSON(http.StatusOK, objectResponse)
}

func (h *GitHTTPHandler) LfsBatchHF(ctx *gin.Context) {
	var batchRequest types.BatchRequest
	if err := ctx.ShouldBindJSON(&batchRequest); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}

	batchRequest.CurrentUser = httpbase.GetCurrentUser(ctx)
	batchRequest.Authorization = ctx.Request.Header.Get("Authorization")
	batchRequest.Namespace = ctx.Param("namespace")
	batchRequest.Name = ctx.Param("name")
	batchRequest.Name = strings.ReplaceAll(batchRequest.Name, ".git", "")

	batchRequest.RepoType = common.RepoTypeFromContext(ctx)
	if batchRequest.RepoType == "" {
		batchRequest.RepoType = types.ModelRepo
	}

	objectResponse, err := h.gitHttp.LFSBatch(ctx.Request.Context(), batchRequest)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "git http lfs batch hf error", slog.Any("error", err))
		httpErr := &errorx.HTTPError{}
		switch {
		case errors.Is(err, errorx.ErrUnauthorized):
			ctx.Header("WWW-Authenticate", "Basic realm=opencsg-git")
			ctx.PureJSON(http.StatusUnauthorized, nil)
			return
		case errors.Is(err, errorx.ErrForbidden):
			ctx.PureJSON(http.StatusForbidden, gin.H{
				"error": "You do not have permission to access this repository.",
			})
			return
		case errors.As(err, &httpErr):
			ctx.PureJSON(httpErr.StatusCode, httpErr.Message)
			return
		}
		httpbase.ServerError(ctx, err)
		return
	}
	ctx.Header("Content-Type", types.LfsMediaType)
	ctx.PureJSON(http.StatusOK, objectResponse)
}

func (h *GitHTTPHandler) LfsUpload(ctx *gin.Context) {
	var err error
	var uploadRequest types.UploadRequest
	uploadRequest.Oid = ctx.Param("oid")
	uploadRequest.Size, err = strconv.ParseInt(ctx.Param("size"), 10, 64)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Invalid lfs file size", slog.String("size", ctx.Param("size")))
		httpbase.BadRequest(ctx, fmt.Sprintf("Invalid lfs file size: %s", ctx.Param("size")))
		return
	}
	uploadRequest.Namespace = ctx.GetString("namespace")
	uploadRequest.Name = ctx.GetString("name")
	uploadRequest.RepoType = types.RepositoryType(ctx.GetString("repo_type"))
	uploadRequest.CurrentUser = httpbase.GetCurrentUser(ctx)

	if uploadRequest.CurrentUser == "" {
		httpbase.UnauthorizedError(ctx, errorx.ErrUnauthorized)
		return
	}

	err = h.gitHttp.LfsUpload(ctx.Request.Context(), ctx.Request.Body, uploadRequest)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Failed to upload lfs file", slog.Any("error", err), slog.String("namespace", uploadRequest.Namespace), slog.String("name", uploadRequest.Name), slog.String("oid", uploadRequest.Oid))
		if errors.Is(err, errorx.ErrForbidden) {
			httpbase.UnauthorizedError(ctx, err)
		}
		httpbase.ServerError(ctx, err)
		return
	}
	ctx.Header("Content-Type", types.LfsMediaType)
}

func (h *GitHTTPHandler) LfsDownload(ctx *gin.Context) {
	var err error
	var downloadRequest types.DownloadRequest
	downloadRequest.Oid = ctx.Param("oid")
	downloadRequest.Size, err = strconv.ParseInt(ctx.Param("size"), 10, 64)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Invalid lfs file size", slog.String("size", ctx.Param("size")))
		httpbase.BadRequest(ctx, fmt.Sprintf("Invalid lfs file size: %s", ctx.Param("size")))
		return
	}
	downloadRequest.Namespace = ctx.GetString("namespace")
	downloadRequest.Name = ctx.GetString("name")
	downloadRequest.RepoType = types.RepositoryType(ctx.GetString("repo_type"))
	downloadRequest.CurrentUser = httpbase.GetCurrentUser(ctx)
	downloadRequest.SaveAs = ctx.Query("save_as")

	url, err := h.gitHttp.LfsDownload(ctx.Request.Context(), downloadRequest)
	if err != nil {
		if errors.Is(err, errorx.ErrNotFound) {
			httpbase.NotFoundError(ctx, err)
			return
		}
		httpbase.ServerError(ctx, err)
		return
	}
	ctx.Redirect(http.StatusFound, url.String())
	if downloadRequest.RepoType == types.ModelRepo {
		captureStandaloneModelDownload(ctx, h.analytics, modelDownloadEvent{
			Name:         modelFileDownloadURLIssued,
			Namespace:    downloadRequest.Namespace,
			RepoName:     downloadRequest.Name,
			FileSize:     downloadRequest.Size,
			LFSOID:       downloadRequest.Oid,
			Channel:      downloadChannelHTTPSGit,
			DeliveryType: deliveryTypeLFSURL,
		})
	}
}

func (h *GitHTTPHandler) LfsVerify(ctx *gin.Context) {
	var (
		pointer       types.Pointer
		verifyRequest types.VerifyRequest
	)
	if err := ctx.ShouldBindJSON(&pointer); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequest(ctx, err.Error())
		return
	}

	verifyRequest.Namespace = ctx.GetString("namespace")
	verifyRequest.Name = ctx.GetString("name")
	verifyRequest.RepoType = types.RepositoryType(ctx.GetString("repo_type"))
	verifyRequest.CurrentUser = httpbase.GetCurrentUser(ctx)

	err := h.gitHttp.LfsVerify(ctx.Request.Context(), verifyRequest, pointer)
	if err != nil {
		switch {
		case errors.Is(err, errorx.ErrUnauthorized):
			httpbase.UnauthorizedError(ctx, err)
		case errors.Is(err, errorx.ErrForbidden):
			httpbase.ForbiddenError(ctx, err)
		case errors.Is(err, errorx.ErrNotFound):
			httpbase.NotFoundError(ctx, err)
		default:
			httpbase.BadRequest(ctx, err.Error())
		}
		return
	}
	ctx.PureJSON(http.StatusOK, nil)
}

func (h *GitHTTPHandler) ListLocks(ctx *gin.Context) {
	var (
		req types.ListLFSLockReq
		err error
	)

	req.Namespace = ctx.GetString("namespace")
	req.Name = ctx.GetString("name")
	req.RepoType = types.RepositoryType(ctx.GetString("repo_type"))
	req.CurrentUser = httpbase.GetCurrentUser(ctx)
	req.Path = ctx.Query("path")
	id := ctx.Query("id")
	if id != "" {
		req.ID, err = strconv.ParseInt(id, 10, 64)
		if err != nil {
			slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
			ctx.PureJSON(http.StatusBadRequest, types.LFSLockError{
				Message: "unable to delete lock : Invalid request",
			})
			return
		}
	}
	cursor, _ := strconv.Atoi(ctx.Query("cursor"))
	if cursor < 0 {
		cursor = 0
	}
	req.Cursor = cursor

	limit, _ := strconv.Atoi(ctx.Query("limit"))
	if limit < 0 {
		limit = 0
	}
	req.Limit = limit

	res, err := h.gitHttp.ListLocks(ctx.Request.Context(), req)
	if err != nil {
		if errors.Is(err, errorx.ErrUnauthorized) {
			ctx.Header("WWW-Authenticate", "Basic realm=opencsg-git")
			ctx.PureJSON(http.StatusUnauthorized, types.LFSLockError{
				Message: "You must have access to read locks",
			})
			return
		}
		ctx.JSON(http.StatusInternalServerError, types.LFSLockError{
			Message: "unable to list locks : Internal Server Error",
		})
		return
	}
	ctx.PureJSON(http.StatusOK, res)
}

func (h *GitHTTPHandler) CreateLock(ctx *gin.Context) {
	var req types.LfsLockReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		ctx.PureJSON(http.StatusBadRequest, types.LFSLockError{
			Message: "unable to delete lock : Invalid request",
		})
		return
	}

	req.Namespace = ctx.GetString("namespace")
	req.Name = ctx.GetString("name")
	req.RepoType = types.RepositoryType(ctx.GetString("repo_type"))
	req.CurrentUser = httpbase.GetCurrentUser(ctx)

	lock, err := h.gitHttp.CreateLock(ctx.Request.Context(), req)
	if err != nil {
		if errors.Is(err, errorx.ErrAlreadyExists) {
			ctx.PureJSON(http.StatusConflict, types.LFSLockError{
				Lock: &types.LFSLock{
					ID:       strconv.FormatInt(lock.ID, 10),
					Path:     lock.Path,
					LockedAt: lock.CreatedAt,
					Owner: &types.LFSLockOwner{
						Name: lock.User.Username,
					},
				},
				Message: "already created lock",
			})
			return
		}

		if errors.Is(err, errorx.ErrUnauthorized) {
			ctx.Header("WWW-Authenticate", "Basic realm=opencsg-git")
			ctx.PureJSON(http.StatusUnauthorized, types.LFSLockError{
				Message: "You must have push access to create locks",
			})
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		ctx.PureJSON(http.StatusInternalServerError, types.LFSLockError{
			Message: "unable to delete lock : Internal Server Error",
		})
		return
	}
	ctx.PureJSON(http.StatusOK, &types.LFSLockResponse{
		Lock: &types.LFSLock{
			ID:       strconv.FormatInt(lock.ID, 10),
			Path:     lock.Path,
			LockedAt: lock.CreatedAt,
			Owner: &types.LFSLockOwner{
				Name: lock.User.Username,
			},
		},
	})
}

func (h *GitHTTPHandler) VerifyLock(ctx *gin.Context) {
	var req types.VerifyLFSLockReq
	if err := ctx.ShouldBindJSON(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		ctx.PureJSON(http.StatusBadRequest, types.LFSLockError{
			Message: "unable to delete lock : Invalid request",
		})
		return
	}

	req.Namespace = ctx.GetString("namespace")
	req.Name = ctx.GetString("name")
	req.RepoType = types.RepositoryType(ctx.GetString("repo_type"))
	req.CurrentUser = httpbase.GetCurrentUser(ctx)

	cursor, _ := strconv.Atoi(ctx.PostForm("cursor"))
	if cursor < 0 {
		cursor = 0
	}
	req.Cursor = cursor

	limit, _ := strconv.Atoi(ctx.PostForm("limit"))
	if limit < 0 {
		limit = 0
	}
	req.Limit = limit

	res, err := h.gitHttp.VerifyLock(ctx.Request.Context(), req)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		ctx.PureJSON(http.StatusInternalServerError, types.LFSLockError{
			Message: "unable to delete lock : Internal Server Error",
		})
		return
	}
	ctx.PureJSON(http.StatusOK, res)
}

func (h *GitHTTPHandler) UnLock(ctx *gin.Context) {
	var (
		req  types.UnlockLFSReq
		err  error
		lock *database.LfsLock
	)

	if err := ctx.ShouldBindJSON(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		ctx.PureJSON(http.StatusInternalServerError, types.LFSLockError{
			Message: "unable to delete lock : Bad request format",
		})
		return
	}
	req.ID, err = strconv.ParseInt(ctx.Param("lid"), 10, 64)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		ctx.PureJSON(http.StatusBadRequest, types.LFSLockError{
			Message: "unable to delete lock : Invalid id",
		})
		return
	}

	req.Namespace = ctx.GetString("namespace")
	req.Name = ctx.GetString("name")
	req.RepoType = types.RepositoryType(ctx.GetString("repo_type"))
	req.CurrentUser = httpbase.GetCurrentUser(ctx)

	lock, err = h.gitHttp.UnLock(ctx.Request.Context(), req)
	if err != nil {
		if errors.Is(err, errorx.ErrUnauthorized) {
			ctx.Header("WWW-Authenticate", "Basic realm=opencsg-git")
			ctx.PureJSON(http.StatusUnauthorized, types.LFSLockError{
				Message: "You must have push access to create locks",
			})
			return
		}
		if errors.Is(err, errorx.ErrNotFound) {
			ctx.PureJSON(http.StatusNotFound, types.LFSLockError{
				Message: "unable to delete lock : not found",
			})
			return
		}
		if errors.Is(err, errorx.ErrForbidden) {
			ctx.PureJSON(http.StatusMethodNotAllowed, types.LFSLockError{
				Message: "unable to delete lock : this lock is not created by you, try --force if you still want unlock it",
			})
			return
		}
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		ctx.PureJSON(http.StatusInternalServerError, types.LFSLockError{
			Message: "unable to delete lock : Internal Server Error",
		})
		return
	}
	ctx.PureJSON(http.StatusOK, types.LFSLockResponse{
		Lock: &types.LFSLock{
			ID:       strconv.FormatInt(lock.ID, 10),
			Path:     lock.Path,
			LockedAt: lock.CreatedAt,
			Owner: &types.LFSLockOwner{
				Name: lock.User.Username,
			},
		},
	})
}

func (h *GitHTTPHandler) CompleteMultipartUpload(ctx *gin.Context) {
	var (
		req     types.CompleteMultipartUploadReq
		bodyReq types.CompleteMultipartUploadBody
	)
	if err := ctx.ShouldBindQuery(&req); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "invalid request body", slog.Any("error", err))
		httpbase.BadRequest(ctx, err.Error())
		return
	}

	if err := ctx.ShouldBindJSON(&bodyReq); err != nil {
		slog.ErrorContext(ctx.Request.Context(), "invalid json body", slog.Any("error", err))
		httpbase.BadRequest(ctx, err.Error())
		return
	}

	code, err := h.gitHttp.CompleteMultipartUpload(ctx.Request.Context(), req, bodyReq)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to complete multipart upload", slog.Any("req", req), slog.Any("bodyReq", bodyReq), slog.Any("error", err))
		ctx.PureJSON(code, gin.H{
			"msg": err.Error(),
		})
		return
	}
}

func getService(r *http.Request) string {
	if r.Method == "GET" {
		return r.URL.Query().Get("service")
	}
	return filepath.Base(r.URL.Path)
}

type gzipResponseWriter struct {
	gin.ResponseWriter
	writer *gzip.Writer
}

func (g *gzipResponseWriter) Write(data []byte) (int, error) {
	return g.writer.Write(data)
}

func (g *gzipResponseWriter) WriteString(s string) (int, error) {
	return g.writer.Write([]byte(s))
}

func pktLine(s string) string {
	return fmt.Sprintf("%04x%s", len(s)+4, s)
}
