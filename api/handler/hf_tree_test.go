package handler

import (
	"errors"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

// NewModelTester and ModelHandler.SDKModelTree have one implementation per edition, so
// this file is untagged on purpose: it covers ce, ee and saas with the same cases.
func TestModelHandler_SDKModelTreeNotFound(t *testing.T) {
	tester := NewModelTester(t).WithHandleFunc(func(h *ModelHandler) gin.HandlerFunc {
		return h.SDKModelTree
	})
	tester.WithParam("ref", "main").
		WithParam("path_in_repo", "/data").
		WithQuery("recursive", "true")

	tester.mocks.model.EXPECT().SDKModelTree(tester.Ctx(), types.GetTreeRequest{
		Namespace: "u", Name: "r", Ref: "main", Path: "data", Recursive: true, Limit: types.MaxFileTreeSize,
	}).
		Return(nil, gitFileNotFoundError())

	tester.Execute()

	require.Equal(t, http.StatusNotFound, tester.Response().Code)
	require.Equal(t, "EntryNotFound", tester.Response().Header().Get("X-Error-Code"))
	require.Equal(t, `data does not exist on "main"`, tester.Response().Header().Get("X-Error-Message"))
}

func TestModelHandler_SDKModelTreeInternalError(t *testing.T) {
	tester := NewModelTester(t).WithHandleFunc(func(h *ModelHandler) gin.HandlerFunc {
		return h.SDKModelTree
	})
	tester.WithParam("ref", "main").
		WithParam("path_in_repo", "/data").
		WithQuery("recursive", "true")

	tester.mocks.model.EXPECT().SDKModelTree(tester.Ctx(), types.GetTreeRequest{
		Namespace: "u", Name: "r", Ref: "main", Path: "data", Recursive: true, Limit: types.MaxFileTreeSize,
	}).
		Return(nil, errors.New("boom"))

	tester.Execute()

	require.Equal(t, http.StatusInternalServerError, tester.Response().Code)
	require.Empty(t, tester.Response().Header().Get("X-Error-Code"))
}

func TestHFModelTreePageLinkAndLFS(t *testing.T) {
	tester := NewModelTester(t).WithHandleFunc(func(h *ModelHandler) gin.HandlerFunc {
		return h.SDKModelTree
	})
	tester.WithParam("ref", "main").WithParam("path_in_repo", "/data").
		WithQuery("recursive", "true").WithQuery("limit", "1").
		WithQuery("cursor", "current").WithQuery("expand", "false")
	tester.Gctx().Request.URL.Path = "/hf/api/models/u/r/tree/main/data"
	tester.Gctx().Request.Host = "hub.example"
	tester.WithHeader("X-Forwarded-Proto", "https")
	tester.mocks.model.EXPECT().SDKModelTree(tester.Ctx(), types.GetTreeRequest{
		Namespace: "u", Name: "r", Ref: "main", Path: "data", Recursive: true, Limit: 1, Cursor: "current",
	}).Return(&types.GetRepoFileTreeResp{
		Files: []*types.File{
			{Type: "file", Path: "data/a.bin", SHA: "blob", Size: 200, Lfs: true, LfsSHA256: "lfs-sha", LfsPointerSize: 100},
			{Type: "dir", Path: "data/sub", SHA: "dir"},
		},
		Cursor: "next/+=",
	}, nil)
	tester.Execute()

	require.Equal(t, http.StatusOK, tester.Response().Code)
	require.Equal(t, `<https://hub.example/hf/api/models/u/r/tree/main/data?cursor=next%2F%2B%3D&expand=false&limit=1&recursive=true>; rel="next"`, tester.Response().Header().Get("Link"))
	require.JSONEq(t, `[{"type":"file","path":"data/a.bin","size":200,"oid":"blob","lfs":{"oid":"lfs-sha","size":200,"pointerSize":100}}]`, tester.Response().Body.String())
}
