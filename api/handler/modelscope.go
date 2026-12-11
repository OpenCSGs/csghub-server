package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/component"
)

// ModelScopeHandler adapts the ModelScope model API to existing repository operations.
type ModelScopeHandler struct {
	repo          component.RepoComponent
	git           component.GitHTTPComponent
	publicURL     string
	modelCreate   gin.HandlerFunc
	datasetCreate gin.HandlerFunc
}

func NewModelScopeHandler(repo component.RepoComponent, git component.GitHTTPComponent) *ModelScopeHandler {
	return &ModelScopeHandler{repo: repo, git: git}
}
func NewModelScopeHandlerFromHandlers(repo *RepoHandler, git *GitHTTPHandler) *ModelScopeHandler {
	h := NewModelScopeHandler(repo.c, git.gitHttp)
	h.publicURL = strings.TrimRight(repo.config.APIServer.PublicDomain, "/")
	return h
}

// SetCreateHandlers reuses the native creation handlers and their validation.
func (h *ModelScopeHandler) SetCreateHandlers(model *ModelHandler, dataset *DatasetHandler) {
	h.modelCreate = model.Create
	h.datasetCreate = dataset.Create
}

type modelScopeCreateRequest struct {
	Path          string `json:"Path"`
	Owner         string `json:"Owner"`
	Name          string `json:"Name"`
	Visibility    int    `json:"Visibility"`
	License       string `json:"License"`
	ChineseName   string `json:"ChineseName"`
	Description   string `json:"Description"`
	ProtectedMode int    `json:"ProtectedMode"`
}

// Create translates legacy ModelScope payloads to the existing CSGHub handlers.
func (h *ModelScopeHandler) Create(c *gin.Context) {
	var req modelScopeCreateRequest
	dataset := strings.HasSuffix(c.FullPath(), "/datasets")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	if dataset {
		if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
			c.JSON(400, gin.H{"Message": "invalid request"})
			return
		}
		req.Owner, req.Name = c.PostForm("Owner"), c.PostForm("Name")
		req.License, req.ChineseName, req.Description = c.PostForm("License"), c.PostForm("ChineseName"), c.PostForm("Description")
		visibility := c.PostForm("Visibility")
		if visibility != "" {
			var err error
			req.Visibility, err = strconv.Atoi(visibility)
			if err != nil {
				c.JSON(400, gin.H{"Message": "invalid visibility"})
				return
			}
		}
		if c.PostForm("ProtectedMode") == "1" {
			req.ProtectedMode = 1
		}
	} else if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"Message": "invalid request"})
		return
	}
	if req.Visibility != 0 && req.Visibility != 1 && req.Visibility != 5 || req.ProtectedMode == 1 {
		c.JSON(400, gin.H{"Message": "unsupported visibility or protected mode"})
		return
	}
	namespace := req.Path
	if dataset {
		namespace = req.Owner
	}
	if namespace == "" || req.Name == "" {
		c.JSON(400, gin.H{"Message": "owner and name are required"})
		return
	}
	nickname := req.ChineseName
	if nickname == "" {
		nickname = req.Name
	}
	repoReq := types.CreateRepoReq{Namespace: namespace, Name: req.Name, Nickname: nickname, Description: req.Description, Private: req.Visibility == 1, License: req.License, DefaultBranch: "main"}
	var payload any = types.CreateModelReq{CreateRepoReq: repoReq}
	if dataset {
		payload = types.CreateDatasetReq{CreateRepoReq: repoReq}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		msError(c, err)
		return
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if dataset {
		h.datasetCreate(c)
	} else {
		h.modelCreate(c)
	}
}

func msRepoType(c *gin.Context) types.RepositoryType {
	if strings.Contains(c.FullPath(), "/datasets/") {
		return types.DatasetRepo
	}
	return types.ModelRepo
}
func msError(c *gin.Context, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, component.ErrDatasetSnapshotUnavailable):
		status = http.StatusServiceUnavailable
	case errors.Is(err, errorx.ErrForbidden):
		status = http.StatusForbidden
	case errors.Is(err, errorx.ErrUnauthorized):
		status = http.StatusUnauthorized
	case errors.Is(err, errorx.ErrNotFound):
		status = http.StatusNotFound
	}
	c.JSON(status, gin.H{"Code": status, "Success": false, "Message": http.StatusText(status)})
}
func msOK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"Code": 200, "Success": true, "Data": data})
}
func msReq(c *gin.Context) *types.GetFileReq {
	repoType := types.ModelRepo
	if strings.Contains(c.FullPath(), "/datasets/") {
		repoType = types.DatasetRepo
	}
	return &types.GetFileReq{Namespace: c.Param("namespace"), Name: c.Param("name"), RepoType: repoType, Ref: c.Query("Revision"), Path: c.Query("FilePath")}
}

// resolveRevision preserves a real master branch and otherwise maps the ModelScope default to the repository default.
func (h *ModelScopeHandler) resolveRevision(ctx context.Context, namespace, name, revision, user string, repoType types.RepositoryType) (string, error) {
	if revision != "master" {
		return revision, nil
	}
	branches, err := h.repo.Branches(ctx, &types.GetBranchesReq{Namespace: namespace, Name: name, RepoType: repoType, CurrentUser: user, Page: 1, Per: 100})
	if err != nil {
		return "", err
	}
	for _, b := range branches {
		if b.Name == "master" {
			return revision, nil
		}
	}
	for _, b := range branches {
		if b.IsDefault {
			return b.Name, nil
		}
	}

	files, err := h.repo.SDKListFiles(ctx, repoType, namespace, name, "", user)
	if err != nil {
		return "", err
	}
	if files.SHA == "" {
		return "", fmt.Errorf("repository default branch is unknown")
	}
	return files.SHA, nil
}

func (h *ModelScopeHandler) Files(c *gin.Context) {
	req := msReq(c)
	user := httpbase.GetCurrentUser(c)
	ref, err := h.resolveRevision(c.Request.Context(), req.Namespace, req.Name, req.Ref, user, req.RepoType)
	if err != nil {
		msError(c, err)
		return
	}
	treeReq := types.GetTreeRequest{
		Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType, Ref: ref,
		Path: strings.Trim(c.Query("Root"), "/"), CurrentUser: user,
		Recursive: !strings.EqualFold(c.Query("Recursive"), "false"), Limit: 200,
	}
	var files []*types.File
	if req.RepoType == types.DatasetRepo {
		page, pageErr := strconv.Atoi(c.DefaultQuery("PageNumber", "1"))
		size, sizeErr := strconv.Atoi(c.DefaultQuery("PageSize", "200"))
		if pageErr != nil || page < 1 || sizeErr != nil || size < 1 || size > 1000 {
			c.JSON(http.StatusBadRequest, gin.H{"Message": "invalid pagination"})
			return
		}
		treeReq.Limit = size
		var tree *types.GetRepoFileTreeResp
		tree, err = h.repo.DatasetTreePage(c.Request.Context(), types.DatasetTreePageRequest{Tree: treeReq, Page: page})
		if tree != nil {
			files = tree.Files
		}
	} else {
		files, err = h.listModelFiles(c.Request.Context(), treeReq)
	}
	if err != nil {
		msError(c, err)
		return
	}
	msOK(c, gin.H{"Files": modelScopeFileEntries(files)})
}

func (h *ModelScopeHandler) listModelFiles(ctx context.Context, req types.GetTreeRequest) ([]*types.File, error) {
	var files []*types.File
	for {
		tree, err := h.repo.TreeV2(ctx, &req)
		if err != nil {
			return nil, err
		}
		if tree == nil {
			return files, nil
		}
		files = append(files, tree.Files...)
		if tree.Cursor == "" {
			return files, nil
		}
		if tree.Cursor == req.Cursor {
			return nil, errors.New("tree cursor did not advance")
		}
		req.Cursor = tree.Cursor
	}
}

func modelScopeFileEntries(files []*types.File) []gin.H {
	result := make([]gin.H, 0, len(files))
	for _, file := range files {
		kind := "blob"
		if file.Type == "dir" || file.Type == "tree" {
			kind = "tree"
		}
		item := gin.H{"Path": file.Path, "Name": file.Name, "Type": kind, "Size": file.Size}
		if file.Lfs {
			item["Sha256"] = file.LfsSHA256
		}
		result = append(result, item)
	}
	return result
}

func (h *ModelScopeHandler) Download(c *gin.Context) {
	req := msReq(c)
	if req.Path == "" || path.Clean(req.Path) != req.Path || strings.HasPrefix(req.Path, "/") || strings.HasPrefix(req.Path, "../") || strings.Contains(req.Path, "\\") {
		c.JSON(http.StatusBadRequest, gin.H{"Message": "invalid file path"})
		return
	}
	user := httpbase.GetCurrentUser(c)
	var err error
	req.Ref, err = h.resolveRevision(c.Request.Context(), req.Namespace, req.Name, req.Ref, user, req.RepoType)
	if err != nil {
		msError(c, err)
		return
	}
	req.CurrentUser = user
	req.MaxFileSize = 1
	file, err := h.repo.FileInfo(c.Request.Context(), req)
	if err != nil {
		msError(c, err)
		return
	}
	req.Lfs = file.Lfs
	req.SaveAs = path.Base(req.Path)
	reader, size, location, err := h.repo.SDKDownloadFile(c.Request.Context(), req, user)
	if err != nil {
		msError(c, err)
		return
	}
	if req.Lfs {
		c.Redirect(http.StatusFound, location)
		return
	}
	if reader == nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	defer reader.Close()
	serveModelScopeFile(c, reader, size)
}

func serveModelScopeFile(c *gin.Context, reader io.Reader, size int64) {
	c.Header("Accept-Ranges", "bytes")
	c.Header("Content-Type", "application/octet-stream")
	selected := httpRange{length: size}
	status := http.StatusOK
	if header := strings.Join(c.Request.Header.Values("Range"), ","); header != "" {
		var ranges []httpRange
		var err error
		// ModelScope streams a single range and does not send multipart responses.
		if !strings.Contains(header, ",") {
			ranges, err = parseRange(header, size)
		}
		if err != nil || len(ranges) != 1 || ranges[0].length <= 0 {
			c.Header("Content-Range", fmt.Sprintf("bytes */%d", size))
			c.Status(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		selected = ranges[0]
		if _, err := io.CopyN(io.Discard, reader, selected.start); err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Header("Content-Range", selected.contentRange(size))
		status = http.StatusPartialContent
	}
	c.Header("Content-Length", strconv.FormatInt(selected.length, 10))
	c.Status(status)
	if selected.length > 0 {
		_, _ = io.CopyN(c.Writer, reader, selected.length)
	}
}

func (h *ModelScopeHandler) Batch(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<20)
	var req types.BatchRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Operation != types.LFSBatchUpload {
		c.JSON(http.StatusBadRequest, gin.H{"Message": "invalid batch request"})
		return
	}
	req.Namespace = c.Param("namespace")
	req.Name = c.Param("name")
	req.RepoType = msRepoType(c)
	req.CurrentUser = httpbase.GetCurrentUser(c)
	req.Authorization = c.GetHeader("Authorization")
	// The transfer negotiation also identifies XNet repositories, which cannot
	// accept the basic Git LFS upload protocol used by ModelScope.
	req.Transfers = []string{"xet"}
	resp, err := h.git.LFSBatch(c.Request.Context(), req)
	if err != nil {
		msError(c, err)
		return
	}
	if resp.Transfer == "xet" {
		c.JSON(http.StatusNotImplemented, gin.H{"Code": 501, "Success": false, "Message": "ModelScope LFS upload to XNet repositories is not supported"})
		return
	}
	for _, obj := range resp.Objects {
		if obj.Error != nil {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"Code": 422, "Success": false, "Message": obj.Error.Message})
			return
		}
		if link := obj.Actions["upload"]; link != nil {
			if h.publicURL == "" {
				c.JSON(http.StatusInternalServerError, gin.H{"Message": "public endpoint is not configured"})
				return
			}
			link.Href = h.publicURL + "/ms/api/v1/repos/" + string(req.RepoType) + "s/" + url.PathEscape(req.Namespace) + "/" + url.PathEscape(req.Name) + "/objects/" + url.PathEscape(obj.Oid) + "/" + strconv.FormatInt(obj.Size, 10)
			link.Header = nil
		}
	}
	msOK(c, resp)
}

func (h *ModelScopeHandler) Upload(c *gin.Context) {
	size, err := strconv.ParseInt(c.Param("size"), 10, 64)
	p := types.Pointer{Oid: c.Param("oid"), Size: size}
	if err != nil || !p.Valid() {
		c.JSON(http.StatusBadRequest, gin.H{"Message": "invalid object"})
		return
	}
	req := types.UploadRequest{Oid: p.Oid, Size: p.Size, Namespace: c.Param("namespace"), Name: c.Param("name"), RepoType: msRepoType(c), CurrentUser: httpbase.GetCurrentUser(c)}
	if err = h.git.LfsUpload(c.Request.Context(), c.Request.Body, req); err != nil {
		msError(c, err)
		return
	}
	msOK(c, gin.H{})
}

func (h *ModelScopeHandler) Commit(c *gin.Context) {
	user := httpbase.GetCurrentUser(c)
	if user == "" {
		msError(c, errorx.ErrUnauthorized)
		return
	}
	ctx := c.Request.Context()
	namespace, name := c.Param("namespace"), c.Param("name")
	repoType := msRepoType(c)
	allowed, err := h.repo.AllowWriteAccess(ctx, repoType, namespace, name, user)
	if err != nil {
		msError(c, err)
		return
	}
	if !allowed {
		msError(c, errorx.ErrForbidden)
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<20)
	var body modelScopeCommitRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"Message": "invalid request"})
		return
	}
	req, err := convertModelScopeCommit(body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"Message": err.Error()})
		return
	}
	req.Namespace, req.Name, req.RepoType, req.CurrentUser = namespace, name, repoType, user
	req.Revision = strings.TrimPrefix(c.Param("revision"), "/")
	for _, a := range body.Actions {
		if a.Type == "lfs" && a.Action != "delete" {
			verify := types.VerifyRequest{Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType, CurrentUser: req.CurrentUser}
			if err = h.git.LfsVerify(ctx, verify, types.Pointer{Oid: a.SHA256, Size: a.Size}); err != nil {
				msError(c, err)
				return
			}
		}
	}
	if req.Revision == "master" {
		req.Revision, err = h.resolveRevision(ctx, req.Namespace, req.Name, req.Revision, req.CurrentUser, req.RepoType)
		if err != nil {
			msError(c, err)
			return
		}
	}
	if err = h.ensureUploadBranch(ctx, req); err != nil {
		msError(c, err)
		return
	}
	if err = h.repo.CommitFiles(ctx, req); err != nil {
		msError(c, err)
		return
	}
	msOK(c, gin.H{})
}

// ensureUploadBranch creates a missing target from the repository default branch.
// CreateBranch repeats the permission check in the component layer.
func (h *ModelScopeHandler) ensureUploadBranch(ctx context.Context, req types.CommitFilesReq) error {
	exists := func() (bool, error) {
		branches, err := h.repo.Branches(ctx, &types.GetBranchesReq{Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType, CurrentUser: req.CurrentUser, Page: 1, Per: 100})
		if err != nil {
			return false, err
		}
		for _, branch := range branches {
			if branch.Name == req.Revision {
				return true, nil
			}
		}
		return false, nil
	}
	found, err := exists()
	if err != nil || found {
		return err
	}
	err = h.repo.CreateBranch(ctx, &types.CreateBranchReq{Namespace: req.Namespace, Name: req.Name, RepoType: req.RepoType, CurrentUser: req.CurrentUser, BranchName: req.Revision})
	if err == nil {
		return nil
	}
	// Concurrent uploads may have created the same branch in the meantime.
	found, checkErr := exists()
	if checkErr == nil && found {
		return nil
	}
	return err
}
