package handler

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type HFDatasetTester struct {
	*testutil.GinTester
	handler *HFDatasetHandler
	dc      *mockcomponent.MockHFDatasetComponent
}

func NewHFDatasetTester(t *testing.T) *HFDatasetTester {
	tester := &HFDatasetTester{GinTester: testutil.NewGinTester()}
	tester.dc = mockcomponent.NewMockHFDatasetComponent(t)
	tester.handler = &HFDatasetHandler{dc: tester.dc}
	tester.WithParam("namespace", "ns")
	tester.WithParam("name", "n")
	return tester
}

func gitFileNotFoundError() error {
	gitErr := errorx.GitFileNotFound(errors.New("rpc error: code = NotFound desc = invalid revision or path"), errorx.Ctx())
	return fmt.Errorf("failed to get dataset repo file tree, error: %w", gitErr)
}

func gitCommitNotFoundError() error {
	return fmt.Errorf("failed to get dataset repo file tree, error: %w", errorx.ErrGitCommitNotFound)
}

func TestHFDatasetHandler_DatasetTree(t *testing.T) {
	cases := []struct {
		name         string
		path         string
		ref          string
		recursive    bool
		err          error
		code         int
		errorCode    string
		errorMessage string
	}{
		{
			name: "missing path recursive", path: "/data", recursive: true, err: gitFileNotFoundError(),
			code: http.StatusNotFound, errorCode: "EntryNotFound", errorMessage: `data does not exist on "main"`,
		},
		{
			name: "missing path non-recursive", path: "/data", recursive: false, err: gitFileNotFoundError(),
			code: http.StatusNotFound, errorCode: "EntryNotFound", errorMessage: `data does not exist on "main"`,
		},
		{
			name: "missing revision non-recursive", path: "/", ref: "dev", recursive: false, err: gitCommitNotFoundError(),
			code: http.StatusNotFound, errorCode: "RevisionNotFound", errorMessage: "Invalid rev id: dev",
		},
		{
			name: "missing revision non-recursive with path", path: "/data", recursive: false, err: gitCommitNotFoundError(),
			code: http.StatusNotFound, errorCode: "EntryNotFound", errorMessage: `data does not exist on "main"`,
		},
		{
			name: "missing revision", path: "/", ref: "dev", recursive: true, err: gitFileNotFoundError(),
			code: http.StatusNotFound, errorCode: "RevisionNotFound", errorMessage: "Invalid rev id: dev",
		},
		{name: "unauthorized", path: "/data", recursive: true, err: errorx.ErrUnauthorized, code: http.StatusForbidden},
		{name: "internal error", path: "/data", recursive: true, err: errors.New("boom"), code: http.StatusInternalServerError},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ref := c.ref
			if ref == "" {
				ref = "main"
			}

			tester := NewHFDatasetTester(t)
			tester.Handler(tester.handler.DatasetTree)
			tester.WithParam("ref", ref).
				WithParam("path_in_repo", c.path).
				WithQuery("recursive", strconv.FormatBool(c.recursive))

			tester.dc.EXPECT().GetDatasetTree(tester.Ctx(), types.GetTreeRequest{
				Namespace: "ns",
				Name:      "n",
				Ref:       ref,
				Path:      strings.TrimLeft(c.path, "/"),
				Recursive: c.recursive,
				Limit:     types.MaxFileTreeSize,
			}).Return(nil, c.err)

			tester.Execute()

			require.Equal(t, c.code, tester.Response().Code)
			require.Equal(t, c.errorCode, tester.Response().Header().Get("X-Error-Code"))
			if c.errorMessage != "" {
				require.Equal(t, c.errorMessage, tester.Response().Header().Get("X-Error-Message"))
				tester.ResponseEqSimple(t, c.code, types.HFErrorRes{Error: c.errorMessage})
			}
		})
	}
}

func TestHFDatasetHandler_DatasetTreeSuccess(t *testing.T) {
	tester := NewHFDatasetTester(t)
	tester.Handler(tester.handler.DatasetTree)
	tester.WithParam("ref", "main").WithParam("path_in_repo", "/data").
		WithKV("branch_mapped", "master").WithQuery("limit", "99999")
	tester.dc.EXPECT().GetDatasetTree(tester.Ctx(), types.GetTreeRequest{
		Namespace: "ns", Name: "n", Ref: "master", Path: "data", Limit: types.MaxFileTreeSize,
	}).Return(&types.GetRepoFileTreeResp{Files: []*types.File{
		{Type: "file", Path: "data/a.jsonl", Size: 3, SHA: "sha"},
		{Type: "dir", Path: "data/sub", SHA: "tree"},
	}}, nil)

	tester.Execute()
	require.Equal(t, http.StatusOK, tester.Response().Code)
	require.Empty(t, tester.Response().Header().Get("Link"))
	require.JSONEq(t, `[
		{"type":"file","path":"data/a.jsonl","size":3,"oid":"sha"},
		{"type":"directory","path":"data/sub","size":0,"oid":"tree"}
	]`, tester.Response().Body.String())
}

func TestHFDatasetHandler_DatasetTreeInvalidLimit(t *testing.T) {
	tester := NewHFDatasetTester(t)
	tester.Handler(tester.handler.DatasetTree)
	tester.WithParam("ref", "main").WithQuery("limit", "0")
	tester.Execute()
	require.Equal(t, http.StatusBadRequest, tester.Response().Code)
}

func TestHFDatasetHandler_DatasetTreeEmptyPage(t *testing.T) {
	tester := NewHFDatasetTester(t)
	tester.Handler(tester.handler.DatasetTree)
	tester.WithParam("ref", "main")
	tester.dc.EXPECT().GetDatasetTree(tester.Ctx(), types.GetTreeRequest{
		Namespace: "ns", Name: "n", Ref: "main", Limit: types.MaxFileTreeSize,
	}).Return(&types.GetRepoFileTreeResp{}, nil)
	tester.Execute()
	require.Equal(t, http.StatusOK, tester.Response().Code)
	require.JSONEq(t, `[]`, tester.Response().Body.String())
}

func TestHFTreeNotFound(t *testing.T) {
	cases := []struct {
		name      string
		path      string
		ref       string
		errorCode string
		errorMsg  string
	}{
		{name: "missing path", path: "/data", ref: "main", errorCode: "EntryNotFound", errorMsg: `data does not exist on "main"`},
		{name: "repeated leading slash", path: "//data", ref: "main", errorCode: "EntryNotFound", errorMsg: `data does not exist on "main"`},
		{name: "missing revision", path: "/", ref: "dev", errorCode: "RevisionNotFound", errorMsg: "Invalid rev id: dev"},
		{name: "missing revision without path", path: "", ref: "dev", errorCode: "RevisionNotFound", errorMsg: "Invalid rev id: dev"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tester := testutil.NewGinTester()
			tester.Handler(func(ctx *gin.Context) {
				hfTreeNotFound(ctx, c.path, c.ref)
			})
			tester.Execute()

			require.Equal(t, http.StatusNotFound, tester.Response().Code)
			require.Equal(t, c.errorCode, tester.Response().Header().Get("X-Error-Code"))
			require.Equal(t, c.errorMsg, tester.Response().Header().Get("X-Error-Message"))
			tester.ResponseEqSimple(t, http.StatusNotFound, types.HFErrorRes{Error: c.errorMsg})
		})
	}
}

func TestHFDatasetHandler_DatasetPathsInfoError(t *testing.T) {
	tester := NewHFDatasetTester(t)
	tester.Handler(tester.handler.DatasetPathsInfo)
	tester.WithParam("ref", "main")
	tester.Gctx().Request.Body = io.NopCloser(strings.NewReader("paths=a.jsonl&expand=True"))

	tester.dc.EXPECT().GetPathsInfo(tester.Ctx(), types.PathReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      "a.jsonl",
		Expand:    true,
	}).Return(nil, errors.New("boom"))

	tester.Execute()

	// The handler must not fall through and write a second 200 response after the error.
	require.Equal(t, http.StatusInternalServerError, tester.Response().Code)
	require.Equal(t, `{"msg":"boom"}`, strings.TrimSpace(tester.Response().Body.String()))
}
