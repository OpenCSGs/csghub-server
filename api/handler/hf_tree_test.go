package handler

import (
	"errors"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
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

	tester.mocks.model.EXPECT().SDKModelTree(tester.Ctx(), "u", "r", "main", "", "/data", true).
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

	tester.mocks.model.EXPECT().SDKModelTree(tester.Ctx(), "u", "r", "main", "", "/data", true).
		Return(nil, errors.New("boom"))

	tester.Execute()

	require.Equal(t, http.StatusInternalServerError, tester.Response().Code)
	require.Empty(t, tester.Response().Header().Get("X-Error-Code"))
}
