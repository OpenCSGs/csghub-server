package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/component"
)

func TestModelScopeCommitNormalFile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := mockcomponent.NewMockRepoComponent(t)
	git := mockcomponent.NewMockGitHTTPComponent(t)
	h := NewModelScopeHandler(repo, git)
	r := gin.New()
	r.Use(func(c *gin.Context) { httpbase.SetCurrentUser(c, "alice"); c.Next() })
	r.POST("/repos/models/:namespace/:name/commit/:revision", h.Commit)
	repo.EXPECT().AllowWriteAccess(mock.Anything, types.ModelRepo, "alice", "model", "alice").Return(true, nil).Once()
	repo.EXPECT().Branches(mock.Anything, mock.Anything).Return([]types.Branch{{Name: "main"}}, nil).Once()
	repo.EXPECT().CommitFiles(mock.Anything, mock.MatchedBy(func(req types.CommitFilesReq) bool {
		return req.Namespace == "alice" && req.Name == "model" && req.Revision == "main" && req.CurrentUser == "alice" && len(req.Files) == 1 && req.Files[0].Content == "e30="
	})).Return(nil).Once()
	body := []byte(`{"commit_message":"test","actions":[{"action":"create","path":"config.json","type":"normal","size":2,"encoding":"base64","content":"e30="}]}`)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/repos/models/alice/model/commit/main", bytes.NewReader(body))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var response map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	require.Equal(t, true, response["Success"])
}

func TestModelScopeFileListRespectsPermissions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := mockcomponent.NewMockRepoComponent(t)
	git := mockcomponent.NewMockGitHTTPComponent(t)
	h := NewModelScopeHandler(repo, git)
	r := gin.New()
	r.GET("/models/:namespace/:name/repo/files", h.Files)
	repo.EXPECT().TreeV2(mock.Anything, mock.Anything).Return(nil, errorx.ErrForbidden).Once()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/models/alice/model/repo/files?Revision=main", nil))
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

func TestModelScopeMasterUsesRepositoryDefault(t *testing.T) {
	repo := mockcomponent.NewMockRepoComponent(t)
	git := mockcomponent.NewMockGitHTTPComponent(t)
	h := NewModelScopeHandler(repo, git)
	repo.EXPECT().Branches(mock.Anything, mock.MatchedBy(func(req *types.GetBranchesReq) bool { return req.Name == "model" && req.Namespace == "alice" })).Return([]types.Branch{{Name: "main"}}, nil).Once()
	repo.EXPECT().SDKListFiles(mock.Anything, types.ModelRepo, "alice", "model", "", "").Return(&types.SDKFiles{SHA: "main"}, nil).Once()
	got, err := h.resolveRevision(context.Background(), "alice", "model", "master", "", types.ModelRepo)
	require.NoError(t, err)
	require.Equal(t, "main", got)
}

func TestModelScopeRealClientRoundTrip(t *testing.T) {
	clientPath := os.Getenv("MODELSCOPE_CLIENT_PATH")
	if clientPath == "" {
		t.Skip("set MODELSCOPE_CLIENT_PATH to a modelscope_hub source checkout")
	}
	gin.SetMode(gin.TestMode)
	repo := mockcomponent.NewMockRepoComponent(t)
	git := mockcomponent.NewMockGitHTTPComponent(t)
	h := NewModelScopeHandler(repo, git)
	r := gin.New()
	r.Use(func(c *gin.Context) { httpbase.SetCurrentUser(c, "alice"); c.Next() })
	group := r.Group("/ms/api/v1")
	group.GET("/models/:namespace/:name/repo/files", h.Files)
	group.GET("/models/:namespace/:name/repo", h.Download)
	group.POST("/repos/models/:namespace/:name/commit/:revision", h.Commit)
	group.POST("/repos/models/:namespace/:name/info/lfs/objects/batch", h.Batch)
	group.PUT("/repos/models/:namespace/:name/objects/:oid/:size", h.Upload)
	repo.EXPECT().Branches(mock.Anything, mock.Anything).Return([]types.Branch{{Name: "main"}}, nil).Maybe()
	repo.EXPECT().SDKListFiles(mock.Anything, types.ModelRepo, "alice", "model", "", "alice").Return(&types.SDKFiles{SHA: "main"}, nil).Maybe()
	repo.EXPECT().TreeV2(mock.Anything, mock.Anything).Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Name: "config.json", Path: "config.json", Size: 2, Type: "file"}}}, nil).Maybe()
	repo.EXPECT().FileInfo(mock.Anything, mock.Anything).Return(&types.File{Size: 2}, nil).Maybe()
	repo.EXPECT().SDKDownloadFile(mock.Anything, mock.Anything, "alice").RunAndReturn(func(context.Context, *types.GetFileReq, string) (io.ReadCloser, int64, string, error) {
		return io.NopCloser(strings.NewReader("{}")), 2, "", nil
	}).Maybe()
	repo.EXPECT().AllowWriteAccess(mock.Anything, types.ModelRepo, "alice", "model", "alice").Return(true, nil).Maybe()
	repo.EXPECT().CommitFiles(mock.Anything, mock.MatchedBy(func(req types.CommitFilesReq) bool {
		return len(req.Files) == 1 && req.Files[0].Path == "config.json" && req.Files[0].Content == "e30="
	})).Return(nil).Once()
	git.EXPECT().LFSBatch(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, req types.BatchRequest) (*types.BatchResponse, error) {
		return &types.BatchResponse{Objects: []*types.ObjectResponse{{Pointer: req.Objects[0], Actions: map[string]*types.Link{"upload": {Href: "unused"}}}}}, nil
	}).Once()
	git.EXPECT().LfsUpload(mock.Anything, mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, body io.ReadCloser, req types.UploadRequest) error {
		defer body.Close()
		b, err := io.ReadAll(body)
		if err != nil {
			return err
		}
		if string(b) != "weights" {
			return fmt.Errorf("unexpected weights")
		}
		return nil
	}).Once()
	git.EXPECT().LfsVerify(mock.Anything, mock.Anything, mock.Anything).Return(nil).Once()
	repo.EXPECT().CommitFiles(mock.Anything, mock.MatchedBy(func(req types.CommitFilesReq) bool {
		if len(req.Files) != 1 || req.Files[0].Path != "weights.safetensors" {
			return false
		}
		b, _ := base64.StdEncoding.DecodeString(req.Files[0].Content)
		return strings.Contains(string(b), "size 7\n")
	})).Return(nil).Once()
	srv := httptest.NewServer(r)
	h.publicURL = srv.URL
	defer srv.Close()
	local := t.TempDir()
	script := `import os, sys, subprocess
endpoint=sys.argv[1]+"/ms"
def run(*args): subprocess.check_call(["modelscope", "--endpoint", endpoint, "--token", "test-token", *args])
run("download", "alice/model", "--revision", "main", "--local-dir", sys.argv[2])
assert open(os.path.join(sys.argv[2],"config.json"),"rb").read()==b"{}"
run("upload", "alice/model", os.path.join(sys.argv[2],"config.json"), "config.json", "--revision", "main", "--disable-tqdm")
weights=os.path.join(sys.argv[2],"weights.safetensors")
open(weights,"wb").write(b"weights")
run("upload", "alice/model", weights, "weights.safetensors", "--revision", "main", "--disable-tqdm")
`
	cmd := exec.Command("python3", "-c", script, srv.URL, local)
	cmd.Env = append(os.Environ(), "PYTHONPATH="+clientPath+"/src")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestModelScopeDownloadRange(t *testing.T) {
	for _, tc := range []struct {
		name         string
		content      string
		ranges       []string
		status       int
		body         string
		contentRange string
	}{
		{name: "full file", content: "abcdef", status: http.StatusOK, body: "abcdef"},
		{name: "closed", content: "abcdef", ranges: []string{"bytes=1-3"}, status: http.StatusPartialContent, body: "bcd", contentRange: "bytes 1-3/6"},
		{name: "open ended", content: "abcdef", ranges: []string{"bytes=4-"}, status: http.StatusPartialContent, body: "ef", contentRange: "bytes 4-5/6"},
		{name: "suffix", content: "abcdef", ranges: []string{"bytes=-2"}, status: http.StatusPartialContent, body: "ef", contentRange: "bytes 4-5/6"},
		{name: "out of bounds", content: "abcdef", ranges: []string{"bytes=6-"}, status: http.StatusRequestedRangeNotSatisfiable, contentRange: "bytes */6"},
		{name: "zero length suffix", content: "abcdef", ranges: []string{"bytes=-0"}, status: http.StatusRequestedRangeNotSatisfiable, contentRange: "bytes */6"},
		{name: "empty file", ranges: []string{"bytes=-1"}, status: http.StatusRequestedRangeNotSatisfiable, contentRange: "bytes */0"},
		{name: "multiple ranges", content: "abcdef", ranges: []string{"bytes=0-1,3-4"}, status: http.StatusRequestedRangeNotSatisfiable, contentRange: "bytes */6"},
		{name: "multiple ranges with one unsatisfiable", content: "abcdef", ranges: []string{"bytes=0-1,9-"}, status: http.StatusRequestedRangeNotSatisfiable, contentRange: "bytes */6"},
		{name: "repeated range headers", content: "abcdef", ranges: []string{"bytes=0-1", "bytes=3-4"}, status: http.StatusRequestedRangeNotSatisfiable, contentRange: "bytes */6"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := mockcomponent.NewMockRepoComponent(t)
			h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
			r := gin.New()
			r.GET("/models/:namespace/:name/repo", h.Download)
			size := int64(len(tc.content))
			repo.EXPECT().FileInfo(mock.Anything, mock.Anything).Return(&types.File{Size: size}, nil).Once()
			repo.EXPECT().SDKDownloadFile(mock.Anything, mock.Anything, "").Return(io.NopCloser(strings.NewReader(tc.content)), size, "", nil).Once()
			req := httptest.NewRequest(http.MethodGet, "/models/a/b/repo?Revision=main&FilePath=config.json", nil)
			for _, value := range tc.ranges {
				req.Header.Add("Range", value)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, tc.body, w.Body.String())
			require.Equal(t, tc.contentRange, w.Header().Get("Content-Range"))
			if tc.status == http.StatusOK || tc.status == http.StatusPartialContent {
				require.Equal(t, strconv.Itoa(len(tc.body)), w.Header().Get("Content-Length"))
			}
		})
	}
}

type modelScopeCountingBody struct {
	io.Reader
	reads int
}

func (b *modelScopeCountingBody) Read(p []byte) (int, error) {
	b.reads++
	return b.Reader.Read(p)
}

func TestModelScopeCommitAuthorizesBeforeReadingBody(t *testing.T) {
	for _, tc := range []struct {
		name   string
		user   string
		allow  bool
		status int
	}{
		{name: "anonymous", status: http.StatusUnauthorized},
		{name: "no write permission", user: "alice", status: http.StatusForbidden},
		{name: "authorized malformed body", user: "alice", allow: true, status: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := mockcomponent.NewMockRepoComponent(t)
			h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
			r := gin.New()
			if tc.user != "" {
				r.Use(func(c *gin.Context) { httpbase.SetCurrentUser(c, tc.user); c.Next() })
				repo.EXPECT().AllowWriteAccess(mock.Anything, types.DatasetRepo, "alice", "demo", tc.user).Return(tc.allow, nil).Once()
			}
			r.POST("/repos/datasets/:namespace/:name/commit/*revision", h.Commit)

			body := &modelScopeCountingBody{Reader: strings.NewReader("{invalid")}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/repos/datasets/alice/demo/commit/release", body))
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.allow {
				require.Positive(t, body.reads)
			} else {
				require.Zero(t, body.reads)
			}
		})
	}
}

func TestModelScopeFilesNonRecursiveListsDirectories(t *testing.T) {
	repo := mockcomponent.NewMockRepoComponent(t)
	git := mockcomponent.NewMockGitHTTPComponent(t)
	h := NewModelScopeHandler(repo, git)
	r := gin.New()
	r.GET("/models/:namespace/:name/repo/files", h.Files)
	repo.EXPECT().TreeV2(mock.Anything, mock.MatchedBy(func(req *types.GetTreeRequest) bool { return !req.Recursive })).Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Name: "nested", Path: "nested", Type: "dir"}, {Name: "root.txt", Path: "root.txt", Type: "file", Size: 1}}}, nil).Once()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/models/a/b/repo/files?Revision=main&Recursive=False", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"Path":"nested"`)
	require.Contains(t, w.Body.String(), `"Type":"tree"`)
}

func TestModelScopeBatchRejectsXNetBeforeUpload(t *testing.T) {
	repo := mockcomponent.NewMockRepoComponent(t)
	git := mockcomponent.NewMockGitHTTPComponent(t)
	h := NewModelScopeHandler(repo, git)
	r := gin.New()
	r.POST("/repos/models/:namespace/:name/info/lfs/objects/batch", h.Batch)
	git.EXPECT().LFSBatch(mock.Anything, mock.MatchedBy(func(req types.BatchRequest) bool { return len(req.Transfers) == 1 && req.Transfers[0] == "xet" })).Return(&types.BatchResponse{Transfer: "xet"}, nil).Once()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/repos/models/a/b/info/lfs/objects/batch", strings.NewReader(`{"operation":"upload","objects":[]}`)))
	require.Equal(t, http.StatusNotImplemented, w.Code)
	require.Contains(t, w.Body.String(), "XNet")
}

func TestModelScopeBatchUsesExistingMSPrefix(t *testing.T) {
	repo := mockcomponent.NewMockRepoComponent(t)
	git := mockcomponent.NewMockGitHTTPComponent(t)
	h := NewModelScopeHandler(repo, git)
	h.publicURL = "https://hub.example"
	r := gin.New()
	r.POST("/ms/api/v1/repos/models/:namespace/:name/info/lfs/objects/batch", h.Batch)
	oid := strings.Repeat("a", 64)
	git.EXPECT().LFSBatch(mock.Anything, mock.Anything).Return(&types.BatchResponse{Transfer: "basic", Objects: []*types.ObjectResponse{{Pointer: types.Pointer{Oid: oid, Size: 1}, Actions: map[string]*types.Link{"upload": {Href: "unused"}}}}}, nil).Once()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/ms/api/v1/repos/models/a/b/info/lfs/objects/batch", strings.NewReader(`{"operation":"upload","objects":[]}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "https://hub.example/ms/api/v1/repos/models/a/b/objects/")
}

func TestModelScopeDatasetTreePagination(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := mockcomponent.NewMockRepoComponent(t)
	h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
	r := gin.New()
	r.GET("/ms/api/v1/datasets/:namespace/:name/repo/tree", h.Files)
	repo.EXPECT().DatasetTreePage(mock.Anything, mock.MatchedBy(func(req types.DatasetTreePageRequest) bool {
		return req.Page == 2 && req.Tree.Limit == 1 && req.Tree.Ref == "main" && req.Tree.Recursive && req.Tree.RepoType == types.DatasetRepo
	})).Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Name: "b.txt", Path: "b.txt", Type: "file", Size: 1}}}, nil).Once()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ms/api/v1/datasets/root/data/repo/tree?Revision=main&PageNumber=2&PageSize=1", nil))
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "b.txt")
	require.NotContains(t, w.Body.String(), "a.txt")
}

func TestModelScopeCreateTranslatesRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, path, contentType, body string
		private                       bool
	}{
		{"model", "/ms/api/v1/models", "application/json", `{"Path":"alice","Name":"model","Visibility":1,"License":"Apache-2.0"}`, true},
		{"dataset", "/ms/api/v1/datasets", "multipart/form-data; boundary=test", "--test\r\nContent-Disposition: form-data; name=\"Owner\"\r\n\r\nalice\r\n--test\r\nContent-Disposition: form-data; name=\"Name\"\r\n\r\ndata\r\n--test\r\nContent-Disposition: form-data; name=\"Visibility\"\r\n\r\n5\r\n--test--\r\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &ModelScopeHandler{}
			create := func(c *gin.Context) {
				var req types.CreateRepoReq
				if tc.name == "dataset" {
					var ds types.CreateDatasetReq
					require.NoError(t, c.ShouldBindJSON(&ds))
					req = ds.CreateRepoReq
				} else {
					require.NoError(t, c.ShouldBindJSON(&req))
				}
				require.Equal(t, "alice", req.Namespace)
				require.Equal(t, tc.private, req.Private)
				require.Equal(t, "main", req.DefaultBranch)
				c.Status(200)
			}
			h.modelCreate, h.datasetCreate = create, create
			r := gin.New()
			r.POST(tc.path, h.Create)
			w := httptest.NewRecorder()
			request := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
			request.Header.Set("Content-Type", tc.contentType)
			r.ServeHTTP(w, request)
			require.Equal(t, 200, w.Code, w.Body.String())
		})
	}
}

func TestModelScope061ClientAutoCreatesAndUploads(t *testing.T) {
	python := os.Getenv("MODELSCOPE_061_PYTHON")
	if python == "" {
		t.Skip("set MODELSCOPE_061_PYTHON to a Python environment with modelscope-hub 0.6.1")
	}
	gin.SetMode(gin.TestMode)
	repo := mockcomponent.NewMockRepoComponent(t)
	h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
	create := func(c *gin.Context) {
		var req types.CreateRepoReq
		if strings.HasSuffix(c.FullPath(), "/datasets") {
			var ds types.CreateDatasetReq
			require.NoError(t, c.ShouldBindJSON(&ds))
			req = ds.CreateRepoReq
		} else {
			require.NoError(t, c.ShouldBindJSON(&req))
		}
		require.Equal(t, "alice", req.Namespace)
		require.Equal(t, "main", req.DefaultBranch)
		httpbase.OK(c, gin.H{"name": req.Name})
	}
	h.modelCreate = create
	ds := mockcomponent.NewMockDatasetComponent(t)
	sensitive := mockcomponent.NewMockSensitiveComponent(t)
	cfg := &config.Config{}
	cfg.Dataset.AllowCreatePublicDataset = true
	native := &DatasetHandler{dataset: ds, sensitive: sensitive, config: cfg}
	h.datasetCreate = native.Create
	sensitive.EXPECT().CheckRequestV2(mock.Anything, mock.MatchedBy(func(req types.SensitiveRequestV2) bool {
		r, ok := req.(*types.CreateDatasetReq)
		return ok && r.Namespace == "alice" && r.Name == "dataset" && r.Username == "alice" && r.DefaultBranch == "main"
	})).Return(true, nil).Once()
	ds.EXPECT().Create(mock.Anything, mock.MatchedBy(func(req *types.CreateDatasetReq) bool {
		return req.Namespace == "alice" && req.Name == "dataset" && req.Username == "alice" && req.DefaultBranch == "main"
	})).Return(&types.Dataset{Name: "dataset"}, nil).Once()
	r := gin.New()
	r.Use(func(c *gin.Context) { httpbase.SetCurrentUser(c, "alice"); c.Next() })
	r.POST("/ms/api/v1/models", h.Create)
	r.POST("/ms/api/v1/datasets", h.Create)
	r.POST("/ms/api/v1/repos/models/:namespace/:name/commit/*revision", h.Commit)
	r.POST("/ms/api/v1/repos/datasets/:namespace/:name/commit/*revision", h.Commit)
	for _, rt := range []types.RepositoryType{types.ModelRepo, types.DatasetRepo} {
		repo.EXPECT().Branches(mock.Anything, mock.MatchedBy(func(req *types.GetBranchesReq) bool { return req.RepoType == rt })).Return([]types.Branch{{Name: "main"}}, nil).Once()
		repo.On("CreateBranch", mock.Anything, mock.MatchedBy(func(req *types.CreateBranchReq) bool { return req.RepoType == rt && req.BranchName == "feature/test" })).Return(nil).Once()
		repo.EXPECT().AllowWriteAccess(mock.Anything, rt, "alice", mock.Anything, "alice").Return(true, nil).Once()
		repo.EXPECT().CommitFiles(mock.Anything, mock.MatchedBy(func(req types.CommitFilesReq) bool {
			return req.RepoType == rt && req.Revision == "feature/test" && len(req.Files) == 1 && req.Files[0].Path == "test.txt"
		})).Return(nil).Once()
	}
	srv := httptest.NewServer(r)
	defer srv.Close()
	script := `import sys
from modelscope_hub import HubApi
api=HubApi(endpoint=sys.argv[1]+"/ms",token="test-token")
for kind in ("model", "dataset"):
 api.upload_file(repo_id="alice/"+kind, repo_type=kind, path_or_fileobj=b"hello", path_in_repo="test.txt", revision="feature/test")
`
	cmd := exec.Command(python, "-c", script, srv.URL)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestModelScopeDatasetBatchUsesDatasetRepository(t *testing.T) {
	repo := mockcomponent.NewMockRepoComponent(t)
	git := mockcomponent.NewMockGitHTTPComponent(t)
	h := NewModelScopeHandler(repo, git)
	h.publicURL = "https://example.test"
	r := gin.New()
	r.POST("/ms/api/v1/repos/datasets/:namespace/:name/info/lfs/objects/batch", h.Batch)
	git.EXPECT().LFSBatch(mock.Anything, mock.MatchedBy(func(req types.BatchRequest) bool {
		return req.RepoType == types.DatasetRepo && req.Namespace == "alice" && req.Name == "data"
	})).RunAndReturn(func(_ context.Context, req types.BatchRequest) (*types.BatchResponse, error) {
		return &types.BatchResponse{Objects: []*types.ObjectResponse{{Pointer: req.Objects[0], Actions: map[string]*types.Link{"upload": {Href: "unused"}}}}}, nil
	}).Once()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/ms/api/v1/repos/datasets/alice/data/info/lfs/objects/batch", strings.NewReader(`{"operation":"upload","objects":[{"oid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","size":4}]}`)))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "/ms/api/v1/repos/datasets/alice/data/objects/")
}

func TestModelScopeCommitCreatesMissingBranch(t *testing.T) {
	for _, rt := range []types.RepositoryType{types.ModelRepo, types.DatasetRepo} {
		t.Run(string(rt), func(t *testing.T) {
			repo := mockcomponent.NewMockRepoComponent(t)
			h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
			r := gin.New()
			r.Use(func(c *gin.Context) { httpbase.SetCurrentUser(c, "alice"); c.Next() })
			r.POST("/repos/"+string(rt)+"s/:namespace/:name/commit/:revision", h.Commit)
			repo.EXPECT().AllowWriteAccess(mock.Anything, rt, "alice", "demo", "alice").Return(true, nil).Once()
			repo.EXPECT().Branches(mock.Anything, mock.MatchedBy(func(r *types.GetBranchesReq) bool { return r.RepoType == rt && r.Page == 1 })).Return([]types.Branch{{Name: "main"}}, nil).Once()
			repo.On("CreateBranch", mock.Anything, mock.MatchedBy(func(r *types.CreateBranchReq) bool {
				return r.RepoType == rt && r.BranchName == "release" && r.CommitID == "" && r.CurrentUser == "alice"
			})).Return(nil).Once()
			repo.EXPECT().CommitFiles(mock.Anything, mock.MatchedBy(func(r types.CommitFilesReq) bool { return r.Revision == "release" && r.RepoType == rt })).Return(nil).Once()
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("POST", "/repos/"+string(rt)+"s/alice/demo/commit/release", strings.NewReader(`{"actions":[{"action":"create","path":"a.txt","type":"normal","encoding":"base64","size":1,"content":"eA=="}]}`)))
			require.Equal(t, 200, w.Code, w.Body.String())
		})
	}
}

func TestModelScopeBranchConcurrentCreation(t *testing.T) {
	repo := mockcomponent.NewMockRepoComponent(t)
	h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
	repo.EXPECT().Branches(mock.Anything, mock.Anything).Return([]types.Branch{{Name: "main"}}, nil).Once()
	repo.On("CreateBranch", mock.Anything, mock.Anything).Return(fmt.Errorf("already exists")).Once()
	repo.EXPECT().Branches(mock.Anything, mock.Anything).Return([]types.Branch{{Name: "main"}, {Name: "release"}}, nil).Once()
	err := h.ensureUploadBranch(context.Background(), types.CommitFilesReq{Namespace: "alice", Name: "repo", RepoType: types.ModelRepo, Revision: "release", CurrentUser: "alice"})
	require.NoError(t, err)
}

func TestModelScopeBranchListFailureDoesNotCreate(t *testing.T) {
	repo := mockcomponent.NewMockRepoComponent(t)
	h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
	repo.EXPECT().Branches(mock.Anything, mock.Anything).Return(nil, fmt.Errorf("backend unavailable")).Once()
	err := h.ensureUploadBranch(context.Background(), types.CommitFilesReq{Namespace: "alice", Name: "repo", RepoType: types.ModelRepo, Revision: "release", CurrentUser: "alice"})
	require.ErrorContains(t, err, "backend unavailable")
}

func TestModelScopeCreateDatasetUsesNativeHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dataset := mockcomponent.NewMockDatasetComponent(t)
	sensitive := mockcomponent.NewMockSensitiveComponent(t)
	native := &DatasetHandler{dataset: dataset, sensitive: sensitive, config: &config.Config{}}
	h := &ModelScopeHandler{datasetCreate: native.Create}
	r := gin.New()
	r.Use(func(c *gin.Context) { httpbase.SetCurrentUser(c, "alice"); c.Next() })
	r.POST("/ms/api/v1/datasets", h.Create)
	sensitive.EXPECT().CheckRequestV2(mock.Anything, mock.MatchedBy(func(req types.SensitiveRequestV2) bool {
		r, ok := req.(*types.CreateDatasetReq)
		return ok && r.Namespace == "alice" && r.Name == "demo" && r.Username == "alice" && r.Private && r.DefaultBranch == "main"
	})).Return(true, nil).Once()
	dataset.EXPECT().Create(mock.Anything, mock.MatchedBy(func(req *types.CreateDatasetReq) bool {
		return req.Namespace == "alice" && req.Name == "demo" && req.Username == "alice" && req.Private && req.DefaultBranch == "main"
	})).Return(&types.Dataset{Name: "demo"}, nil).Once()
	body := "--test\r\nContent-Disposition: form-data; name=\"Owner\"\r\n\r\nalice\r\n--test\r\nContent-Disposition: form-data; name=\"Name\"\r\n\r\ndemo\r\n--test\r\nContent-Disposition: form-data; name=\"Visibility\"\r\n\r\n1\r\n--test--\r\n"
	request := httptest.NewRequest("POST", "/ms/api/v1/datasets", strings.NewReader(body))
	request.Header.Set("Content-Type", "multipart/form-data; boundary=test")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, request)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestModelScope061DatasetDownloadRevision(t *testing.T) {
	python := os.Getenv("MODELSCOPE_061_PYTHON")
	if python == "" {
		t.Skip("set MODELSCOPE_061_PYTHON to a Python environment with modelscope-hub 0.6.1")
	}
	gin.SetMode(gin.TestMode)
	repo := mockcomponent.NewMockRepoComponent(t)
	h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
	r := gin.New()
	r.Use(func(c *gin.Context) { httpbase.SetCurrentUser(c, "alice"); c.Next() })
	r.GET("/ms/api/v1/datasets/:namespace/:name/repo/tree", h.Files)
	r.GET("/ms/api/v1/datasets/:namespace/:name/repo", h.Download)
	repo.EXPECT().DatasetTreePage(mock.Anything, mock.MatchedBy(func(req types.DatasetTreePageRequest) bool {
		return req.Tree.Ref == "feature" && req.Tree.RepoType == types.DatasetRepo
	})).Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Name: "data.txt", Path: "data.txt", Type: "file", Size: 7}}}, nil).Once()
	repo.EXPECT().FileInfo(mock.Anything, mock.MatchedBy(func(req *types.GetFileReq) bool {
		return req.RepoType == types.DatasetRepo && req.Ref == "feature" && req.Path == "data.txt" && req.CurrentUser == "alice"
	})).Return(&types.File{Size: 7}, nil).Once()
	repo.EXPECT().SDKDownloadFile(mock.Anything, mock.MatchedBy(func(req *types.GetFileReq) bool {
		return req.RepoType == types.DatasetRepo && req.Ref == "feature" && req.Path == "data.txt"
	}), "alice").RunAndReturn(func(context.Context, *types.GetFileReq, string) (io.ReadCloser, int64, string, error) {
		return io.NopCloser(strings.NewReader("dataset")), 7, "", nil
	}).Once()
	srv := httptest.NewServer(r)
	defer srv.Close()
	script := `import os, sys
from modelscope_hub import HubApi
HubApi(endpoint=sys.argv[1]+"/ms", token="test-token").download_repo(repo_id="alice/dataset", repo_type="dataset", revision="feature", local_dir=sys.argv[2])
assert open(os.path.join(sys.argv[2], "data.txt"), "rb").read() == b"dataset"
`
	cmd := exec.Command(python, "-c", script, srv.URL, t.TempDir())
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestModelScopeMissingBranchWithManyBranches(t *testing.T) {
	repo := mockcomponent.NewMockRepoComponent(t)
	h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
	branches := make([]types.Branch, 101)
	for i := range branches {
		branches[i].Name = fmt.Sprintf("branch-%d", i)
	}
	repo.EXPECT().Branches(mock.Anything, mock.Anything).Return(branches, nil).Once()
	repo.On("CreateBranch", mock.Anything, mock.MatchedBy(func(r *types.CreateBranchReq) bool { return r.BranchName == "new" })).Return(nil).Once()
	err := h.ensureUploadBranch(context.Background(), types.CommitFilesReq{Namespace: "alice", Name: "model", RepoType: types.ModelRepo, CurrentUser: "alice", Revision: "new"})
	require.NoError(t, err)
}

func TestModelScopeListUsesTreeMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := mockcomponent.NewMockRepoComponent(t)
	h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
	r := gin.New()
	r.GET("/ms/api/v1/datasets/:namespace/:name/repo/tree", h.Files)
	repo.EXPECT().DatasetTreePage(mock.Anything, mock.MatchedBy(func(req types.DatasetTreePageRequest) bool {
		return req.Tree.Ref == "main" && req.Tree.RepoType == types.DatasetRepo && req.Tree.Limit == 1
	})).Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Name: "large.bin", Path: "large.bin", Size: 1 << 33, Type: "file"}}}, nil).Once()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ms/api/v1/datasets/alice/data/repo/tree?Revision=main&PageSize=1", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "8589934592")
}

func TestModelScopeDefaultMasterUploadUsesRepositoryDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := mockcomponent.NewMockRepoComponent(t)
	h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
	r := gin.New()
	r.Use(func(c *gin.Context) { httpbase.SetCurrentUser(c, "alice"); c.Next() })
	r.POST("/repos/models/:namespace/:name/commit/:revision", h.Commit)
	repo.EXPECT().AllowWriteAccess(mock.Anything, types.ModelRepo, "alice", "model", "alice").Return(true, nil).Once()
	repo.EXPECT().Branches(mock.Anything, mock.Anything).Return([]types.Branch{{Name: "main", IsDefault: true}}, nil).Twice()
	repo.EXPECT().CommitFiles(mock.Anything, mock.MatchedBy(func(req types.CommitFilesReq) bool { return req.Revision == "main" })).Return(nil).Once()
	body := `{"commit_message":"upload","actions":[{"action":"create","path":"config.json","type":"normal","size":2,"encoding":"base64","content":"e30="}]}`
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/repos/models/alice/model/commit/master", strings.NewReader(body)))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestModelScopeDatasetSnapshotUnavailable(t *testing.T) {
	repo := mockcomponent.NewMockRepoComponent(t)
	h := NewModelScopeHandler(repo, mockcomponent.NewMockGitHTTPComponent(t))
	r := gin.New()
	r.GET("/ms/api/v1/datasets/:namespace/:name/repo/tree", h.Files)
	repo.EXPECT().DatasetTreePage(mock.Anything, mock.Anything).Return(nil, component.ErrDatasetSnapshotUnavailable).Once()

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ms/api/v1/datasets/root/data/repo/tree?Revision=main", nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}
