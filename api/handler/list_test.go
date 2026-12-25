package handler

import (
	"errors"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/types"
)

type ListTester struct {
	*testutil.GinTester
	handler *ListHandler
	mocks   struct {
		list  *mockcomponent.MockListComponent
		space *mockcomponent.MockSpaceComponent
	}
}

func NewListTester(t *testing.T) *ListTester {
	tester := &ListTester{GinTester: testutil.NewGinTester()}
	tester.mocks.list = mockcomponent.NewMockListComponent(t)
	tester.mocks.space = mockcomponent.NewMockSpaceComponent(t)
	tester.handler = &ListHandler{
		c:  tester.mocks.list,
		sc: tester.mocks.space,
	}
	return tester
}

func (t *ListTester) WithHandleFunc(fn func(h *ListHandler) gin.HandlerFunc) *ListTester {
	t.Handler(fn(t.handler))
	return t
}

func TestListHandler_ListSpacesByPath(t *testing.T) {
	t.Run("anonymous caller passes empty currentUser", func(t *testing.T) {
		tester := NewListTester(t).WithHandleFunc(func(h *ListHandler) gin.HandlerFunc {
			return h.ListSpacesByPath
		})

		tester.mocks.space.EXPECT().ListByPath(tester.Ctx(), []string{"pub/s1", "priv/s2"}, "").Return(
			[]*types.Space{
				{Name: "s1", Path: "pub/s1", Private: false, Status: "Stopped"},
			}, nil,
		).Once()

		tester.WithBody(t, &types.ListByPathReq{Paths: []string{"pub/s1", "priv/s2"}}).Execute()
		tester.ResponseEq(t, http.StatusOK, tester.OKText, []*types.Space{
			{Name: "s1", Path: "pub/s1", Private: false, Status: "Stopped"},
		})
		require.NotContains(t, tester.Response().Body.String(), `"secrets"`)
		require.NotContains(t, tester.Response().Body.String(), `"env"`)
	})

	t.Run("authenticated caller passes currentUser", func(t *testing.T) {
		tester := NewListTester(t).WithHandleFunc(func(h *ListHandler) gin.HandlerFunc {
			return h.ListSpacesByPath
		})

		tester.mocks.space.EXPECT().ListByPath(tester.Ctx(), []string{"pub/s1", "u/priv"}, "u").Return(
			[]*types.Space{
				{Name: "s1", Path: "pub/s1", Private: false, Status: "Stopped"},
				{Name: "priv", Path: "u/priv", Private: true, Status: "Running"},
			}, nil,
		).Once()

		tester.WithUser().WithBody(t, &types.ListByPathReq{Paths: []string{"pub/s1", "u/priv"}}).Execute()
		tester.ResponseEq(t, http.StatusOK, tester.OKText, []*types.Space{
			{Name: "s1", Path: "pub/s1", Private: false, Status: "Stopped"},
			{Name: "priv", Path: "u/priv", Private: true, Status: "Running"},
		})
	})

	t.Run("invalid json returns 400", func(t *testing.T) {
		tester := NewListTester(t).WithHandleFunc(func(h *ListHandler) gin.HandlerFunc {
			return h.ListSpacesByPath
		})
		tester.Execute()
		require.Equal(t, http.StatusBadRequest, tester.Response().Code)
	})

	t.Run("component error returns 500", func(t *testing.T) {
		tester := NewListTester(t).WithHandleFunc(func(h *ListHandler) gin.HandlerFunc {
			return h.ListSpacesByPath
		})
		tester.mocks.space.EXPECT().ListByPath(tester.Ctx(), []string{"pub/s1"}, "").Return(
			nil, errors.New("boom"),
		).Once()
		tester.WithBody(t, &types.ListByPathReq{Paths: []string{"pub/s1"}}).Execute()
		require.Equal(t, http.StatusInternalServerError, tester.Response().Code)
	})
}
