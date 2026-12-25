package handler

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/builder/deploy"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type SpaceTester struct {
	*testutil.GinTester
	handler *SpaceHandler
	mocks   struct {
		space     *mockcomponent.MockSpaceComponent
		sensitive *mockcomponent.MockSensitiveComponent
		repo      *mockcomponent.MockRepoComponent
	}
}

func NewSpaceTester(t *testing.T) *SpaceTester {
	tester := &SpaceTester{GinTester: testutil.NewGinTester()}
	tester.mocks.space = mockcomponent.NewMockSpaceComponent(t)
	tester.mocks.sensitive = mockcomponent.NewMockSensitiveComponent(t)
	tester.mocks.repo = mockcomponent.NewMockRepoComponent(t)

	tester.handler = &SpaceHandler{
		space:     tester.mocks.space,
		sensitive: tester.mocks.sensitive,
		repo:      tester.mocks.repo,
	}
	tester.WithParam("namespace", "u")
	tester.WithParam("name", "r")
	return tester
}

func (t *SpaceTester) WithHandleFunc(fn func(h *SpaceHandler) gin.HandlerFunc) *SpaceTester {
	t.Handler(fn(t.handler))
	return t
}

func TestSpaceHandler_Index(t *testing.T) {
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

			tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
				return h.Index
			})

			if !c.error {
				tester.mocks.space.EXPECT().Index(tester.Ctx(), &types.RepoFilter{
					Search:   "foo",
					Sort:     c.sort,
					Source:   c.source,
					SpaceSDK: "gradio",
				}, 10, 1, true).Return([]*types.Space{
					{Name: "cc"},
				}, 100, nil)

			}

			tester.AddPagination(1, 10).WithQuery("search", "foo").
				WithQuery("sort", c.sort).
				WithQuery("source", c.source).
				WithQuery("sdk", "gradio").
				WithQuery("need_op_weight", "true").Execute()

			if c.error {
				require.Equal(t, 400, tester.Response().Code)
			} else {
				tester.ResponseEqSimple(t, 200, gin.H{
					"data":  []types.Space{{Name: "cc"}},
					"total": 100,
					"msg":   "OK",
				})
			}
		})
	}

}

func TestSpaceHandler_Index_WithStatusFilter(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Index
	})

	tester.mocks.space.EXPECT().Index(tester.Ctx(), &types.RepoFilter{
		Search:   "foo",
		Sort:     "most_download",
		Source:   "local",
		SpaceSDK: "gradio",
		Status:   "Running",
	}, 10, 1, true).Return([]*types.Space{
		{Name: "running-space", Status: "Running"},
	}, 50, nil)

	tester.AddPagination(1, 10).WithQuery("search", "foo").
		WithQuery("sort", "most_download").
		WithQuery("source", "local").
		WithQuery("sdk", "gradio").
		WithQuery("status", "Running").
		WithQuery("need_op_weight", "true").Execute()

	tester.ResponseEqSimple(t, 200, gin.H{
		"data":  []types.Space{{Name: "running-space", Status: "Running"}},
		"total": 50,
		"msg":   "OK",
	})
}

func TestSpaceHandler_Show(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Show
	})

	tester.WithUser()
	tester.mocks.space.EXPECT().Show(tester.Ctx(), "u", "r", "u", false).Return(&types.Space{
		Name: "m",
	}, nil)
	tester.Execute()

	tester.ResponseEq(t, 200, tester.OKText, &types.Space{Name: "m"})

}

func TestSpaceHandler_Create(t *testing.T) {
	const currentUser = "u"

	t.Run("create for self", func(t *testing.T) {
		tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
			return h.Create
		})
		tester.WithUser()

		req := types.CreateSpaceReq{
			CreateRepoReq: types.CreateRepoReq{Namespace: currentUser, Nickname: "nickname"},
			Sdk:           "gradio",
			ResourceID:    1,
			ClusterID:     "cluster",
		}
		expect_req := types.CreateSpaceReq{
			CreateRepoReq: types.CreateRepoReq{Username: currentUser, Namespace: currentUser, Nickname: "nickname"},
			Sdk:           "gradio",
			ResourceID:    1,
			ClusterID:     "cluster",
		}

		tester.mocks.sensitive.EXPECT().CheckRequestV2(tester.Ctx(), &expect_req).Return(true, nil)
		tester.mocks.space.EXPECT().Create(tester.Ctx(), expect_req).Return(&types.Space{Name: "m"}, nil)

		tester.WithBody(t, &req).Execute()

		require.Equal(t, http.StatusOK, tester.Response().Code)
		tester.ResponseEq(t, http.StatusOK, tester.OKText, &types.Space{Name: "m"})
	})

	t.Run("create with empty namespace in req", func(t *testing.T) {
		tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
			return h.Create
		})
		tester.WithUser()

		req := types.CreateSpaceReq{
			CreateRepoReq: types.CreateRepoReq{Nickname: "nickname"},
			Sdk:           "gradio",
			ResourceID:    1,
			ClusterID:     "cluster",
		}

		expectedReq := types.CreateSpaceReq{
			CreateRepoReq: types.CreateRepoReq{Username: currentUser, Namespace: currentUser, Nickname: "nickname"},
			Sdk:           "gradio",
			ResourceID:    1,
			ClusterID:     "cluster",
		}

		tester.mocks.sensitive.EXPECT().CheckRequestV2(tester.Ctx(), &expectedReq).Return(true, nil)
		tester.mocks.space.EXPECT().Create(tester.Ctx(), expectedReq).Return(&types.Space{Name: "m"}, nil)

		tester.WithBody(t, &req).Execute()

		require.Equal(t, http.StatusOK, tester.Response().Code)
		tester.ResponseEq(t, http.StatusOK, tester.OKText, &types.Space{Name: "m"})
	})
}

func TestSpaceHandler_Update(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Update
	})
	tester.WithUser()

	req := &types.UpdateSpaceReq{UpdateRepoReq: types.UpdateRepoReq{}}
	tester.mocks.sensitive.EXPECT().CheckRequestV2(tester.Ctx(), req).Return(true, nil)
	tester.mocks.space.EXPECT().Update(tester.Ctx(), &types.UpdateSpaceReq{
		UpdateRepoReq: types.UpdateRepoReq{
			Namespace: "u",
			Name:      "r",
			Username:  "u",
		},
	}).Return(&types.Space{Name: "m"}, nil)
	tester.WithBody(t, req).Execute()

	tester.ResponseEq(t, 200, tester.OKText, &types.Space{Name: "m"})
}

func TestSpaceHandler_Delete(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Delete
	})
	tester.WithUser()

	tester.mocks.space.EXPECT().Delete(tester.Ctx(), "u", "r", "u").Return(nil)
	tester.Execute()

	tester.ResponseEq(t, 200, tester.OKText, nil)
}

func TestSpaceHandler_Run(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Run
	})
	tester.WithUser()

	tester.mocks.space.EXPECT().Deploy(tester.Ctx(), "u", "r", "u").Return(123, nil)
	tester.Execute()

	tester.ResponseEq(t, 200, tester.OKText, nil)
}

func TestSpaceHandler_Run_Forbidden(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Run
	})
	tester.WithUser()

	tester.mocks.space.EXPECT().Deploy(tester.Ctx(), "u", "r", "u").
		Return(0, errorx.ErrForbiddenMsg("only the space creator or namespace admin/writer can operate this space"))
	tester.Execute()

	tester.ResponseEqSimple(t, 403, gin.H{
		"code": "AUTH-ERR-2",
		"msg":  "AUTH-ERR-2: only the space creator or namespace admin/writer can operate this space",
	})
}

func TestSpaceHandler_Wakeup(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Wakeup
	})

	tester.mocks.space.EXPECT().Wakeup(tester.Ctx(), "u", "r", "").Return(nil)
	tester.Execute()

	tester.ResponseEq(t, 200, tester.OKText, nil)
}

func TestSpaceHandler_Stop(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Stop
	})
	tester.WithUser()

	tester.mocks.space.EXPECT().Stop(tester.Ctx(), "u", "r", "u").Return(nil)
	tester.Execute()

	tester.ResponseEq(t, 200, tester.OKText, nil)
}

func TestSpaceHandler_Stop_Forbidden(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Stop
	})
	tester.WithUser()

	tester.mocks.space.EXPECT().Stop(tester.Ctx(), "u", "r", "u").
		Return(errorx.ErrForbiddenMsg("only the space creator or namespace admin/writer can operate this space"))
	tester.Execute()

	tester.ResponseEqSimple(t, 403, gin.H{
		"code": "AUTH-ERR-2",
		"msg":  "AUTH-ERR-2: only the space creator or namespace admin/writer can operate this space",
	})
}

func TestSpaceHandler_Status(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Status
	})
	tester.handler.spaceStatusCheckInterval = 0

	cc, cancel := context.WithCancel(tester.Gctx().Request.Context())
	tester.Gctx().Request = tester.Gctx().Request.WithContext(cc)
	tester.mocks.repo.EXPECT().AllowReadAccess(
		tester.Gctx().Request.Context(), types.SpaceRepo, "u", "r", "u",
	).Return(true, nil)
	tester.mocks.space.EXPECT().Status(
		mock.Anything, "u", "r",
	).Return("", "s1", nil).Once()
	tester.mocks.space.EXPECT().Status(
		mock.Anything, "u", "r",
	).RunAndReturn(func(ctx context.Context, s1, s2 string) (string, string, error) {
		cancel()
		return "", "s3", nil
	}).Once()

	tester.WithUser().Execute()
	require.Equal(t, 200, tester.Response().Code)
	headers := tester.Response().Header()
	require.Equal(t, "text/event-stream", headers.Get("Content-Type"))
	require.Equal(t, "no-cache", headers.Get("Cache-Control"))
	require.Equal(t, "keep-alive", headers.Get("Connection"))
	require.Equal(t, "chunked", headers.Get("Transfer-Encoding"))
	require.Equal(
		t, "event:status\ndata:s1\n\nevent:status\ndata:s3\n\n",
		tester.Response().Body.String(),
	)

}

type stubSharedSpaceComponent struct {
	*mockcomponent.MockSpaceComponent
	checkFn func(ctx context.Context, namespace, name, currentUser string) (bool, error)
}

func (s *stubSharedSpaceComponent) AllowSharedReadAccess(ctx context.Context, namespace, name, currentUser string) (bool, error) {
	return s.checkFn(ctx, namespace, name, currentUser)
}

func TestSpaceHandler_Status_SharedAccessStopsOnRevoke(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Status
	})
	tester.handler.spaceStatusCheckInterval = 0

	calls := 0
	tester.handler.space = &stubSharedSpaceComponent{
		MockSpaceComponent: tester.mocks.space,
		checkFn: func(ctx context.Context, namespace, name, currentUser string) (bool, error) {
			calls++
			if calls <= 2 {
				return true, nil
			}
			return false, errorx.ErrInstanceShareExpiredOrRevoked
		},
	}

	tester.mocks.repo.EXPECT().AllowReadAccess(
		mock.Anything, types.SpaceRepo, "u", "r", "u",
	).Return(false, nil).Times(3)
	// Show must NOT be called; Status runs once while still shared, then stream closes on revoke.
	tester.mocks.space.EXPECT().Status(mock.Anything, "u", "r").Return("", "Running", nil).Once()

	tester.WithUser().Execute()
	require.Equal(t, 200, tester.Response().Code)
	body := tester.Response().Body.String()
	require.Contains(t, body, "event:status\ndata:Running")
	require.Contains(t, body, "event:error")
	require.Contains(t, body, errorx.ErrInstanceShareExpiredOrRevoked.Error())
}

func TestSpaceHandler_Status_SharedAccessTransientErrorAndPublicFallback(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Status
	})
	tester.handler.spaceStatusCheckInterval = 0

	calls := 0
	tester.handler.space = &stubSharedSpaceComponent{
		MockSpaceComponent: tester.mocks.space,
		checkFn: func(ctx context.Context, namespace, name, currentUser string) (bool, error) {
			calls++
			switch calls {
			case 1:
				return true, nil // initial connect
			case 2:
				return false, fmt.Errorf("transient db timeout") // transient error must NOT leak or terminate
			default:
				return false, errorx.ErrInstanceShareExpiredOrRevoked // share revoked
			}
		},
	}

	// 1. Initial connect: private (false), falls back to shared access.
	tester.mocks.repo.EXPECT().AllowReadAccess(
		mock.Anything, types.SpaceRepo, "u", "r", "u",
	).Return(false, nil).Once()
	// 2. Tick 1: transient AllowReadAccess DB error -> pause delivery (do NOT query Status).
	tester.mocks.repo.EXPECT().AllowReadAccess(
		mock.Anything, types.SpaceRepo, "u", "r", "u",
	).Return(false, fmt.Errorf("transient read db timeout")).Once()
	// 3. Tick 2: consecutive transient share check DB error -> remain paused (still do NOT query Status).
	tester.mocks.repo.EXPECT().AllowReadAccess(
		mock.Anything, types.SpaceRepo, "u", "r", "u",
	).Return(false, nil).Once()
	// 4. Tick 3: Space toggled public -> AllowReadAccess recovers and resumes Status delivery.
	tester.mocks.repo.EXPECT().AllowReadAccess(
		mock.Anything, types.SpaceRepo, "u", "r", "u",
	).Return(true, nil).Once()
	// 5. Tick 4: Space toggled back to private -> AllowReadAccess denies, share check returns revoked and closes stream.
	tester.mocks.repo.EXPECT().AllowReadAccess(
		mock.Anything, types.SpaceRepo, "u", "r", "u",
	).Return(false, nil).Once()

	// Status must be queried ONLY once (on tick 3 after auth recovers), never during ticks 1-2.
	tester.mocks.space.EXPECT().Status(mock.Anything, "u", "r").Return("", "Running", nil).Once()

	tester.WithUser().Execute()
	require.Equal(t, 200, tester.Response().Code)
	body := tester.Response().Body.String()
	require.NotContains(t, body, "transient read db timeout")
	require.NotContains(t, body, "transient db timeout")
	require.Contains(t, body, "event:status\ndata:Running")
	require.Contains(t, body, "event:error")
	require.Contains(t, body, errorx.ErrInstanceShareExpiredOrRevoked.Error())
}

func TestSpaceHandler_Status_PublicToPrivateAndTransientStatusError(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Status
	})
	tester.handler.spaceStatusCheckInterval = 0

	tester.handler.space = &stubSharedSpaceComponent{
		MockSpaceComponent: tester.mocks.space,
		checkFn: func(ctx context.Context, namespace, name, currentUser string) (bool, error) {
			return false, nil
		},
	}

	// Connect while Space is public, stay public for 2 ticks, then toggle private -> stream must close.
	tester.mocks.repo.EXPECT().AllowReadAccess(
		mock.Anything, types.SpaceRepo, "u", "r", "u",
	).Return(true, nil).Times(3)
	tester.mocks.repo.EXPECT().AllowReadAccess(
		mock.Anything, types.SpaceRepo, "u", "r", "u",
	).Return(false, nil).Once()

	// Tick 1: transient status DB error must NOT leak raw error string or terminate stream.
	tester.mocks.space.EXPECT().Status(mock.Anything, "u", "r").Return("", "", fmt.Errorf("pq: status db timeout")).Once()
	// Tick 2: normal status succeeds.
	tester.mocks.space.EXPECT().Status(mock.Anything, "u", "r").Return("", "Running", nil).Once()

	tester.WithUser().Execute()
	require.Equal(t, 200, tester.Response().Code)
	body := tester.Response().Body.String()
	require.NotContains(t, body, "pq: status db timeout")
	require.Contains(t, body, "event:status\ndata:Running")
	require.Contains(t, body, "event:error\ndata:"+errorx.ErrForbidden.Error())
}

func TestSpaceHandler_Status_AnonymousPublicToPrivateStopsOnUserNotFound(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Status
	})
	tester.handler.spaceStatusCheckInterval = 0

	// Anonymous user connects while Space is public, then Space turns private -> AllowReadAccess returns ErrUserNotFound.
	tester.mocks.repo.EXPECT().AllowReadAccess(
		mock.Anything, types.SpaceRepo, "u", "r", "",
	).Return(true, nil).Twice()
	tester.mocks.repo.EXPECT().AllowReadAccess(
		mock.Anything, types.SpaceRepo, "u", "r", "",
	).Return(false, errorx.ErrUserNotFound).Once()
	tester.mocks.space.EXPECT().Status(mock.Anything, "u", "r").Return("", "Running", nil).Once()

	tester.Execute()
	require.Equal(t, 200, tester.Response().Code)
	body := tester.Response().Body.String()
	require.Contains(t, body, "event:status\ndata:Running")
	require.Contains(t, body, "event:error\ndata:"+errorx.ErrForbidden.Error())
}

func TestSpaceHandler_Logs(t *testing.T) {
	tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
		return h.Logs
	})

	cc, cancel := context.WithCancel(tester.Gctx().Request.Context())
	tester.Gctx().Request = tester.Gctx().Request.WithContext(cc)
	tester.mocks.repo.EXPECT().AllowWriteAccess(
		tester.Gctx().Request.Context(), types.SpaceRepo, "u", "r", "u",
	).Return(true, nil)
	runlogChan := make(chan string)
	tester.mocks.space.EXPECT().Logs(
		mock.Anything, "u", "r", "", "",
	).Return(deploy.NewMultiLogReader(nil, runlogChan), nil)
	go func() {
		runlogChan <- "foo"
		runlogChan <- "bar"
		close(runlogChan)
		cancel()
	}()

	tester.WithUser().Execute()
	require.Equal(t, 200, tester.Response().Code)
	headers := tester.Response().Header()
	require.Equal(t, "text/event-stream", headers.Get("Content-Type"))
	require.Equal(t, "no-cache", headers.Get("Cache-Control"))
	require.Equal(t, "keep-alive", headers.Get("Connection"))
	require.Equal(t, "chunked", headers.Get("Transfer-Encoding"))
	require.Equal(
		t, "event:Container\ndata:foo\n\nevent:Container\ndata:bar\n\n",
		tester.Response().Body.String(),
	)
}

func TestSpaceHandler_Logs_AuthAndValidation(t *testing.T) {
	t.Run("anonymous user returns 401", func(t *testing.T) {
		tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
			return h.Logs
		})
		tester.Execute()
		require.Equal(t, http.StatusUnauthorized, tester.Response().Code)
	})

	t.Run("anonymous user with test=true returns 401", func(t *testing.T) {
		tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
			return h.Logs
		})
		tester.WithQuery("test", "true").Execute()
		require.Equal(t, http.StatusUnauthorized, tester.Response().Code)
	})

	t.Run("non-collaborator returns 403", func(t *testing.T) {
		tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
			return h.Logs
		})
		tester.mocks.repo.EXPECT().AllowWriteAccess(
			tester.Gctx().Request.Context(), types.SpaceRepo, "u", "r", "u",
		).Return(false, nil)

		tester.WithUser().Execute()
		require.Equal(t, http.StatusForbidden, tester.Response().Code)
	})

	t.Run("invalid instance format returns 400", func(t *testing.T) {
		for _, payload := range []string{`pod"} or {app=~".*`, "bad value", "-leading", "a\nb"} {
			tester := NewSpaceTester(t).WithHandleFunc(func(h *SpaceHandler) gin.HandlerFunc {
				return h.Logs
			})
			tester.WithUser().WithQuery("instance", payload).Execute()
			require.Equal(t, http.StatusBadRequest, tester.Response().Code)
		}
	})
}
