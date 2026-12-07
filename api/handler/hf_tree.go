package handler

import (
	"context"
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

type hfTreeEntry struct {
	Type string     `json:"type"`
	Path string     `json:"path"`
	Size int64      `json:"size"`
	OID  string     `json:"oid"`
	LFS  *hfTreeLFS `json:"lfs,omitempty"`
}

type hfTreeLFS struct {
	OID         string `json:"oid"`
	Size        int64  `json:"size"`
	PointerSize int    `json:"pointerSize"`
}

func serveHFTree(ctx *gin.Context, loadPage func(context.Context, types.GetTreeRequest) (*types.GetRepoFileTreeResp, error)) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequestWithExt(ctx, err)
		return
	}

	limit, err := strconv.Atoi(ctx.DefaultQuery("limit", strconv.Itoa(types.MaxFileTreeSize)))
	if err != nil || limit <= 0 {
		httpbase.BadRequest(ctx, "limit must be a positive integer")
		return
	}
	ref := ctx.GetString("branch_mapped")
	if ref == "" {
		ref = ctx.Param("ref")
	}
	req := types.GetTreeRequest{
		Namespace: namespace, Name: name, Ref: ref,
		Path: convertFilePathFromRoute(ctx.Param("path_in_repo")), CurrentUser: httpbase.GetCurrentUser(ctx),
		Recursive: ctx.Query("recursive") == "true", Limit: min(limit, types.MaxFileTreeSize), Cursor: ctx.Query("cursor"),
	}
	page, err := loadPage(ctx.Request.Context(), req)
	if err != nil {
		switch {
		case errors.Is(err, errorx.ErrForbidden), errors.Is(err, errorx.ErrUnauthorized):
			httpbase.ForbiddenError(ctx, err)
		case isHFTreeNotFound(err):
			hfTreeNotFound(ctx, req.Path, req.Ref)
		default:
			slog.ErrorContext(ctx.Request.Context(), "failed to get HF repository tree", "error", err)
			httpbase.ServerError(ctx, err)
		}
		return
	}

	if page == nil {
		page = &types.GetRepoFileTreeResp{}
	}
	if page.Cursor != "" {
		setHFTreeNextLink(ctx, page.Cursor)
	}
	ctx.PureJSON(http.StatusOK, hfTreeEntries(page.Files, req.Recursive))
}

func hfTreeEntries(files []*types.File, recursive bool) []hfTreeEntry {
	entries := make([]hfTreeEntry, 0, len(files))
	for _, file := range files {
		if file == nil {
			continue
		}
		entry := hfTreeEntry{Type: "file", Path: file.Path, Size: file.Size, OID: file.SHA}
		if file.Type == "dir" || file.Type == "tree" {
			if recursive {
				continue
			}
			entry.Type = "directory"
		} else if file.Lfs {
			entry.LFS = &hfTreeLFS{OID: file.LfsSHA256, Size: file.Size, PointerSize: file.LfsPointerSize}
		}
		entries = append(entries, entry)
	}
	return entries
}

func setHFTreeNextLink(ctx *gin.Context, cursor string) {
	request := ctx.Request
	next := *request.URL
	next.Scheme = "http"
	if request.TLS != nil || strings.EqualFold(request.Header.Get("X-Forwarded-Proto"), "https") {
		next.Scheme = "https"
	}
	next.Host = request.Host
	query := next.Query()
	query.Set("cursor", cursor)
	next.RawQuery = query.Encode()
	ctx.Header("Link", fmt.Sprintf(`<%s>; rel="next"`, next.String()))
}
