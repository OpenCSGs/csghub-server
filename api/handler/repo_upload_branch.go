package handler

import (
	"encoding/base64"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

const (
	maxBranchUploadFiles = 5
	maxBranchUploadSize  = 5000 * 1024
)

// A separate endpoint keeps older servers from silently writing to the base branch.
func (h *RepoHandler) UploadFilesOnNewBranch(ctx *gin.Context) {
	namespace, name, err := common.GetNamespaceAndNameFromContext(ctx)
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, maxBranchUploadFiles*maxBranchUploadSize+1<<20)
	form, err := ctx.MultipartForm()
	if err != nil {
		httpbase.BadRequest(ctx, "invalid or oversized multipart upload")
		return
	}
	values := url.Values(form.Value)
	base, branch := values.Get("branch"), values.Get("new_branch")
	if strings.TrimSpace(base) == "" || strings.TrimSpace(branch) == "" || base == branch {
		httpbase.BadRequest(ctx, "a new branch distinct from the base branch is required")
		return
	}
	files, err := branchUploadFiles(form.File["file"], values["file_path"])
	if err != nil {
		httpbase.BadRequest(ctx, err.Error())
		return
	}
	err = h.c.CommitFiles(ctx.Request.Context(), types.CommitFilesReq{
		Namespace: namespace, Name: name, RepoType: common.RepoTypeFromContext(ctx), CurrentUser: httpbase.GetCurrentUser(ctx),
		Revision: base, NewBranch: branch, Message: values.Get("message"), Files: files,
	})
	if err != nil {
		writeFileChangeError(ctx, err)
		return
	}
	httpbase.OK(ctx, nil)
}

func branchUploadFiles(headers []*multipart.FileHeader, paths []string) ([]types.CommitFileReq, error) {
	if len(headers) == 0 || len(headers) > maxBranchUploadFiles || len(headers) != len(paths) {
		return nil, errors.New("expected one to five files with matching paths")
	}
	files := make([]types.CommitFileReq, 0, len(headers))
	seen := make(map[string]bool, len(paths))
	for i, header := range headers {
		name := paths[i]
		if seen[name] || path.Clean(name) != name || name == "." || name == ".." || strings.HasPrefix(name, "../") || path.IsAbs(name) || strings.ContainsAny(name, "\\\x00") {
			return nil, errors.New("invalid or duplicate upload path")
		}
		seen[name] = true
		if header.Size > maxBranchUploadSize {
			return nil, errors.New("file exceeds 5000 KiB")
		}
		f, err := header.Open()
		if err != nil {
			return nil, errors.New("cannot open uploaded file")
		}
		data, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			return nil, errors.New("cannot read uploaded file")
		}
		files = append(files, types.CommitFileReq{Action: types.CommitActionCreate, Path: name, Content: base64.StdEncoding.EncodeToString(data)})
	}
	return files, nil
}
