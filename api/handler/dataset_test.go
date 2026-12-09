package handler

import (
	"errors"
	"fmt"
	"github.com/stretchr/testify/mock"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type DatasetTester struct {
	*testutil.GinTester
	handler *DatasetHandler
	mocks   struct {
		dataset   *mockcomponent.MockDatasetComponent
		sensitive *mockcomponent.MockSensitiveComponent
		repo      *mockcomponent.MockRepoComponent
	}
}

func NewDatasetTester(t *testing.T) *DatasetTester {
	tester := &DatasetTester{GinTester: testutil.NewGinTester()}
	tester.mocks.dataset = mockcomponent.NewMockDatasetComponent(t)
	tester.mocks.sensitive = mockcomponent.NewMockSensitiveComponent(t)
	tester.mocks.repo = mockcomponent.NewMockRepoComponent(t)

	tester.handler = &DatasetHandler{
		dataset:   tester.mocks.dataset,
		sensitive: tester.mocks.sensitive,
		repo:      tester.mocks.repo,
		config:    &config.Config{},
	}
	tester.WithParam("namespace", "u")
	tester.WithParam("name", "r")
	return tester
}

func (t *DatasetTester) WithHandleFunc(fn func(h *DatasetHandler) gin.HandlerFunc) *DatasetTester {
	t.Handler(fn(t.handler))
	return t
}

func TestDatasetHandler_Index(t *testing.T) {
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
			complianceStatus := types.ComplianceStatusPendingReview

			tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc {
				return h.Index
			})

			if !c.error {
				tester.mocks.dataset.EXPECT().Index(tester.Ctx(), &types.RepoFilter{
					Search:           "foo",
					Sort:             c.sort,
					Source:           c.source,
					ComplianceStatus: &complianceStatus,
				}, 10, 1, true).Return([]*types.Dataset{{
					Name: "cc",
					Scores: []types.WeightScore{{
						WeightName: string(database.RecomWeightOp),
						Score:      100},
					}},
				}, 100, nil)

			}

			tester.AddPagination(1, 10).WithQuery("search", "foo").
				WithQuery("sort", c.sort).
				WithQuery("source", c.source).
				WithQuery("compliance_status", string(complianceStatus)).
				WithQuery("need_op_weight", "true").Execute()

			if c.error {
				require.Equal(t, 400, tester.Response().Code)
			} else {
				tester.ResponseEqSimple(t, 200, gin.H{
					"data": []types.Dataset{{Name: "cc", Scores: []types.WeightScore{{
						WeightName: string(database.RecomWeightOp),
						Score:      100},
					}}},
					"total": 100,
					"msg":   "OK",
				})
			}
		})
	}
}

func TestDatasetHandler_IndexRepoSizeRange(t *testing.T) {
	tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc {
		return h.Index
	})
	repoSizeMin := int64(1_048_576)
	repoSizeMax := int64(10_485_760)
	tester.mocks.dataset.EXPECT().Index(tester.Ctx(), &types.RepoFilter{
		Sort:        "recently_update",
		RepoSizeMin: &repoSizeMin,
		RepoSizeMax: &repoSizeMax,
	}, 10, 1, false).Return([]*types.Dataset{{Name: "cc"}}, 1, nil)

	tester.AddPagination(1, 10).
		WithQuery("repo_size_min", "1048576").
		WithQuery("repo_size_max", "10485760").
		Execute()

	tester.ResponseEqSimple(t, 200, gin.H{
		"data":  []*types.Dataset{{Name: "cc"}},
		"total": 1,
		"msg":   "OK",
	})
}

func TestDatasetHandler_IndexRepoSizeRangeInvalid(t *testing.T) {
	tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc {
		return h.Index
	})

	tester.AddPagination(1, 10).
		WithQuery("repo_size_min", "10485760").
		WithQuery("repo_size_max", "1048576").
		Execute()

	require.Equal(t, 400, tester.Response().Code)
}

func TestDatasetHandler_Update(t *testing.T) {
	t.Run("forbidden", func(t *testing.T) {
		tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc {
			return h.Update
		})
		tester.WithUser()

		tester.mocks.sensitive.EXPECT().CheckRequestV2(tester.Ctx(), &types.UpdateDatasetReq{}).Return(true, nil)
		tester.mocks.dataset.EXPECT().Update(tester.Ctx(), &types.UpdateDatasetReq{
			UpdateRepoReq: types.UpdateRepoReq{
				Username:  "u",
				Namespace: "u-other",
				Name:      "r",
			},
		}).Return(nil, errorx.ErrForbiddenMsg("user not allowed to update dataset"))
		tester.WithParam("namespace", "u-other").WithParam("name", "r").
			WithBody(t, &types.UpdateDatasetReq{
				UpdateRepoReq: types.UpdateRepoReq{Name: "r"},
			}).
			WithUser().
			Execute()

		require.Equal(t, 403, tester.Response().Code)
	})

	t.Run("normal", func(t *testing.T) {
		tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc {
			return h.Update
		})
		tester.WithUser()

		tester.mocks.sensitive.EXPECT().CheckRequestV2(tester.Ctx(), &types.UpdateDatasetReq{}).Return(true, nil)
		tester.mocks.dataset.EXPECT().Update(tester.Ctx(), &types.UpdateDatasetReq{
			UpdateRepoReq: types.UpdateRepoReq{
				Username:  "u",
				Namespace: "u",
				Name:      "r",
			},
		}).Return(&types.Dataset{Name: "foo"}, nil)
		tester.WithBody(t, &types.UpdateDatasetReq{
			UpdateRepoReq: types.UpdateRepoReq{Name: "r"},
		}).Execute()

		tester.ResponseEq(t, 200, tester.OKText, &types.Dataset{Name: "foo"})
	})
}

func TestDatasetHandler_Delete(t *testing.T) {
	t.Run("forbidden", func(t *testing.T) {
		tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc {
			return h.Delete
		})
		tester.WithUser()

		tester.mocks.dataset.EXPECT().Delete(tester.Ctx(), "u-other", "r", "u").Return(errorx.ErrForbidden)
		tester.WithParam("namespace", "u-other").WithParam("name", "r")
		tester.WithUser().Execute()

		require.Equal(t, 403, tester.Response().Code)
	})

	t.Run("normal", func(t *testing.T) {
		tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc {
			return h.Delete
		})
		tester.WithUser()

		tester.mocks.dataset.EXPECT().Delete(tester.Ctx(), "u", "r", "u").Return(nil)
		tester.Execute()

		tester.ResponseEq(t, 200, tester.OKText, nil)
	})
}

func TestDatasetHandler_Show(t *testing.T) {
	t.Run("forbidden", func(t *testing.T) {
		tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc {
			return h.Show
		})

		tester.mocks.dataset.EXPECT().Show(tester.Ctx(), "u-other", "r", "u", false, false).Return(nil, errorx.ErrForbidden)
		tester.WithParam("namespace", "u-other").WithParam("name", "r")
		tester.WithUser().Execute()

		require.Equal(t, 403, tester.Response().Code)
	})

	t.Run("normal", func(t *testing.T) {
		tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc {
			return h.Show
		})

		tester.mocks.dataset.EXPECT().Show(tester.Ctx(), "u", "r", "u", false, false).Return(&types.Dataset{
			Name: "d",
		}, nil)
		tester.WithUser().Execute()

		tester.ResponseEq(t, 200, tester.OKText, &types.Dataset{Name: "d"})
	})
}

func TestDatasetHandler_Relations(t *testing.T) {
	t.Run("forbidden", func(t *testing.T) {
		tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc {
			return h.Relations
		})

		tester.mocks.dataset.EXPECT().Relations(tester.Ctx(), "u-other", "r", "u").Return(nil, errorx.ErrForbidden)
		tester.WithParam("namespace", "u-other").WithParam("name", "r")
		tester.WithUser().Execute()

		require.Equal(t, 403, tester.Response().Code)

	})

	t.Run("normal", func(t *testing.T) {
		tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc {
			return h.Relations
		})

		tester.mocks.dataset.EXPECT().Relations(tester.Ctx(), "u", "r", "u").Return(&types.Relations{
			Models: []*types.Model{{Name: "m"}},
		}, nil)
		tester.WithUser().Execute()

		tester.ResponseEq(t, 200, tester.OKText, &types.Relations{
			Models: []*types.Model{{Name: "m"}},
		})
	})
}

func TestDatasetHandler_CreateInitializationErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code int
	}{
		{"git unavailable", errors.New("commit initial dataset files: git unavailable"), 500},
		{"LFS pointer", errorx.BadRequest(errors.New("initial dataset file is an LFS pointer"), nil), 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := NewDatasetTester(t).WithHandleFunc(func(h *DatasetHandler) gin.HandlerFunc { return h.Create })
			tester.mocks.sensitive.EXPECT().CheckRequestV2(mock.Anything, mock.Anything).Return(false, nil)
			tester.mocks.dataset.EXPECT().Create(mock.Anything, mock.Anything).Return(nil, tc.err)
			tester.WithUser().WithBody(t, &types.CreateDatasetReq{CreateRepoReq: types.CreateRepoReq{Name: "data", Private: true, CommitFiles: []types.CommitFile{{Path: "data.txt", Content: "hello"}}}}).Execute()
			tester.ResponseEqCode(t, tc.code)
		})
	}
}
