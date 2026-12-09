package handler

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"testing"

	"github.com/alibabacloud-go/tea/tea"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type CodeTester struct {
	*testutil.GinTester
	handler *CodeHandler
	mocks   struct {
		code      *mockcomponent.MockCodeComponent
		sensitive *mockcomponent.MockSensitiveComponent
		repo      *mockcomponent.MockRepoComponent
	}
}

func NewCodeTester(t *testing.T) *CodeTester {
	tester := &CodeTester{GinTester: testutil.NewGinTester()}
	tester.mocks.code = mockcomponent.NewMockCodeComponent(t)
	tester.mocks.sensitive = mockcomponent.NewMockSensitiveComponent(t)
	tester.mocks.repo = mockcomponent.NewMockRepoComponent(t)
	tester.handler = &CodeHandler{
		code:      tester.mocks.code,
		sensitive: tester.mocks.sensitive,
		repo:      tester.mocks.repo,
	}
	tester.WithParam("name", "r")
	tester.WithParam("namespace", "u")
	return tester

}

func (ct *CodeTester) WithHandleFunc(fn func(cp *CodeHandler) gin.HandlerFunc) *CodeTester {
	ct.Handler(fn(ct.handler))
	return ct
}

func TestCodeHandler_Create(t *testing.T) {
	t.Run("create with empty namespace", func(t *testing.T) {
		tester := NewCodeTester(t).WithHandleFunc(func(h *CodeHandler) gin.HandlerFunc {
			return h.Create
		})
		tester.WithUser()

		req := &types.CreateCodeReq{CreateRepoReq: types.CreateRepoReq{Username: "u"}}
		expect_req := &types.CreateCodeReq{CreateRepoReq: types.CreateRepoReq{Username: "u", Namespace: "u"}}
		tester.mocks.sensitive.EXPECT().CheckRequestV2(tester.Ctx(), expect_req).Return(true, nil)
		tester.mocks.code.EXPECT().Create(tester.Ctx(), expect_req).Return(&types.Code{Name: "c"}, nil)
		tester.WithBody(t, req).Execute()

		tester.ResponseEq(t, 200, tester.OKText, &types.Code{Name: "c"})
	})
	t.Run("create for self", func(t *testing.T) {
		tester := NewCodeTester(t).WithHandleFunc(func(h *CodeHandler) gin.HandlerFunc {
			return h.Create
		})
		tester.WithUser()

		req := &types.CreateCodeReq{CreateRepoReq: types.CreateRepoReq{Username: "u", Namespace: "u"}}
		tester.mocks.sensitive.EXPECT().CheckRequestV2(tester.Ctx(), req).Return(true, nil)
		tester.mocks.code.EXPECT().Create(tester.Ctx(), req).Return(&types.Code{Name: "c"}, nil)
		tester.WithBody(t, req).Execute()

		tester.ResponseEq(t, 200, tester.OKText, &types.Code{Name: "c"})
	})
}

// TestCodeHandler_CreateMirrorAuthInvalid verifies invalid mirror credentials return a bad request.
func TestCodeHandler_CreateMirrorAuthInvalid(t *testing.T) {
	tester := NewCodeTester(t).WithHandleFunc(func(h *CodeHandler) gin.HandlerFunc {
		return h.Create
	})
	tester.WithUser()

	req := &types.CreateCodeReq{CreateRepoReq: types.CreateRepoReq{Username: "u", Namespace: "u"}}
	authErr := errorx.MirrorSourceRepoAuthInvalid(fmt.Errorf("credentials are incomplete"), errorx.Ctx())
	tester.mocks.sensitive.EXPECT().CheckRequestV2(tester.Ctx(), req).Return(true, nil)
	tester.mocks.code.EXPECT().Create(tester.Ctx(), req).Return(nil, authErr)
	tester.WithBody(t, req).Execute()

	tester.ResponseEqSimple(t, 400, httpbase.R{
		Code: "MIRROR-ERR-5",
		Msg:  "MIRROR-ERR-5: credentials are incomplete",
	})
}

// TestCodeHandler_CreateRepoAlreadyExists verifies duplicate repository paths return a bad request.
func TestCodeHandler_CreateRepoAlreadyExists(t *testing.T) {
	tester := NewCodeTester(t).WithHandleFunc(func(h *CodeHandler) gin.HandlerFunc {
		return h.Create
	})
	tester.WithUser()

	req := &types.CreateCodeReq{CreateRepoReq: types.CreateRepoReq{Username: "u", Namespace: "u"}}
	tester.mocks.sensitive.EXPECT().CheckRequestV2(tester.Ctx(), req).Return(true, nil)
	tester.mocks.code.EXPECT().Create(tester.Ctx(), req).Return(nil, errorx.ErrRepoAlreadyExist)
	tester.WithBody(t, req).Execute()

	tester.ResponseEqSimple(t, 400, httpbase.R{
		Code: "REPO-ERR-0",
		Msg:  "REPO-ERR-0",
	})
}

// TestCodeHandler_CreateMirrorSourceBadRequest verifies both generic and dedicated source URL errors return HTTP 400.
func TestCodeHandler_CreateMirrorSourceBadRequest(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code string
	}{
		{"generic request error", errorx.BadRequest(fmt.Errorf("invalid source git clone url"), errorx.Ctx()), "REQ-ERR-0"},
		{"source URL error", errorx.MirrorSourceURLInvalid(fmt.Errorf("invalid source git clone url"), errorx.Ctx()), "MIRROR-ERR-8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := NewCodeTester(t).WithHandleFunc(func(h *CodeHandler) gin.HandlerFunc {
				return h.Create
			})
			tester.WithUser()

			req := &types.CreateCodeReq{CreateRepoReq: types.CreateRepoReq{Username: "u", Namespace: "u"}}
			tester.mocks.sensitive.EXPECT().CheckRequestV2(tester.Ctx(), req).Return(true, nil)
			tester.mocks.code.EXPECT().Create(tester.Ctx(), req).Return(nil, tc.err)
			tester.WithBody(t, req).Execute()

			tester.ResponseEqSimple(t, 400, httpbase.R{
				Code: tc.code,
				Msg:  tc.code + ": invalid source git clone url",
			})
		})
	}
}

func TestCodeHandler_Index(t *testing.T) {

	cases := []struct {
		sort   string
		source string
		error  bool
	}{
		{"most_download", "local", false},
		{"foo", "local", true},
		{"most_download", "bar", true},
	}

	for _, c := range cases {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {

			tester := NewCodeTester(t).WithHandleFunc(func(cp *CodeHandler) gin.HandlerFunc {
				return cp.Index
			})

			if !c.error {
				tester.mocks.code.EXPECT().Index(tester.Ctx(), &types.RepoFilter{
					Search: "foo",
					Sort:   c.sort,
					Source: c.source,
				}, 10, 1, true).Return([]*types.Code{
					{Name: "cc"},
				}, 100, nil)
			}

			tester.AddPagination(1, 10).WithQuery("search", "foo").
				WithQuery("sort", c.sort).
				WithQuery("source", c.source).
				WithQuery("need_op_weight", "true").Execute()

			if c.error {
				require.Equal(t, 400, tester.Response().Code)
			} else {
				tester.ResponseEqSimple(t, 200, gin.H{
					"data":  []types.Code{{Name: "cc"}},
					"total": 100,
					"msg":   "OK",
				})
			}
		})
	}
}

func TestCodeHandler_Update(t *testing.T) {
	tester := NewCodeTester(t).WithHandleFunc(func(cp *CodeHandler) gin.HandlerFunc {
		return cp.Update
	})
	tester.WithUser()

	req := &types.UpdateCodeReq{UpdateRepoReq: types.UpdateRepoReq{Nickname: tea.String("nc")}}
	tester.mocks.sensitive.EXPECT().CheckRequestV2(tester.Ctx(), req).Return(true, nil)
	reqn := *req
	reqn.Username = "u"
	reqn.Name = "r"
	reqn.Namespace = "u"
	tester.mocks.code.EXPECT().Update(tester.Ctx(), &reqn).Return(&types.Code{Name: "c"}, nil)
	tester.WithBody(t, req).Execute()

	tester.ResponseEq(t, 200, tester.OKText, &types.Code{Name: "c"})

}

func TestCodeHandler_Delete(t *testing.T) {
	tester := NewCodeTester(t).WithHandleFunc(func(cp *CodeHandler) gin.HandlerFunc {
		return cp.Delete
	})
	tester.WithUser()

	tester.mocks.code.EXPECT().Delete(tester.Ctx(), "u", "r", "u").Return(nil)
	tester.Execute()
	tester.ResponseEq(t, 200, tester.OKText, nil)
}

func TestCodeHandler_Show(t *testing.T) {
	tester := NewCodeTester(t).WithHandleFunc(func(cp *CodeHandler) gin.HandlerFunc {
		return cp.Show
	})

	tester.mocks.code.EXPECT().Show(tester.Ctx(), "u", "r", "u", false, false).Return(&types.Code{Name: "c"}, nil)
	tester.WithUser().Execute()
	tester.ResponseEq(t, 200, tester.OKText, &types.Code{Name: "c"})
}

// captureSlog redirects the default slog logger into a buffer and restores the
// original logger when the test finishes.
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })
	return &logs
}

func TestCodeHandler_ShowNeedMultiSync(t *testing.T) {
	t.Run("absent param defaults to false without error log", func(t *testing.T) {
		logs := captureSlog(t)
		tester := NewCodeTester(t).WithHandleFunc(func(cp *CodeHandler) gin.HandlerFunc {
			return cp.Show
		})
		tester.mocks.code.EXPECT().Show(tester.Ctx(), "u", "r", "", false, false).Return(&types.Code{Name: "c"}, nil)
		tester.Execute()
		tester.ResponseEqCode(t, http.StatusOK)
		require.NotContains(t, logs.String(), "bad need_multi_sync params")
	})

	t.Run("empty param defaults to false without error log", func(t *testing.T) {
		logs := captureSlog(t)
		tester := NewCodeTester(t).WithHandleFunc(func(cp *CodeHandler) gin.HandlerFunc {
			return cp.Show
		})
		tester.WithQuery("need_multi_sync", "")
		tester.mocks.code.EXPECT().Show(tester.Ctx(), "u", "r", "", false, false).Return(&types.Code{Name: "c"}, nil)
		tester.Execute()
		tester.ResponseEqCode(t, http.StatusOK)
		require.NotContains(t, logs.String(), "bad need_multi_sync params")
	})

	t.Run("valid param is passed through without error log", func(t *testing.T) {
		logs := captureSlog(t)
		tester := NewCodeTester(t).WithHandleFunc(func(cp *CodeHandler) gin.HandlerFunc {
			return cp.Show
		})
		tester.WithQuery("need_multi_sync", "true")
		tester.mocks.code.EXPECT().Show(tester.Ctx(), "u", "r", "", false, true).Return(&types.Code{Name: "c"}, nil)
		tester.Execute()
		tester.ResponseEqCode(t, http.StatusOK)
		require.NotContains(t, logs.String(), "bad need_multi_sync params")
	})

	t.Run("invalid param defaults to false and logs error", func(t *testing.T) {
		logs := captureSlog(t)
		tester := NewCodeTester(t).WithHandleFunc(func(cp *CodeHandler) gin.HandlerFunc {
			return cp.Show
		})
		tester.WithQuery("need_multi_sync", "abc")
		tester.mocks.code.EXPECT().Show(tester.Ctx(), "u", "r", "", false, false).Return(&types.Code{Name: "c"}, nil)
		tester.Execute()
		tester.ResponseEqCode(t, http.StatusOK)
		require.Contains(t, logs.String(), "bad need_multi_sync params")
	})
}

func TestCodeHandler_Relations(t *testing.T) {
	tester := NewCodeTester(t).WithHandleFunc(func(cp *CodeHandler) gin.HandlerFunc {
		return cp.Relations
	})

	tester.mocks.code.EXPECT().Relations(tester.Ctx(), "u", "r", "u").Return(&types.Relations{}, nil)
	tester.WithUser().Execute()
	tester.ResponseEq(t, 200, tester.OKText, &types.Relations{})
}
