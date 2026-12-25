package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/mcuadros/go-defaults"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type clusterTester struct {
	*testutil.GinTester
	handler *ClusterHandler
	mocks   struct {
		clusterComponent *mockcomponent.MockClusterComponent
	}
}

func newClusterTester(t *testing.T) *clusterTester {
	tester := &clusterTester{GinTester: testutil.NewGinTester()}
	tester.mocks.clusterComponent = mockcomponent.NewMockClusterComponent(t)
	cfg := &config.Config{}
	defaults.SetDefaults(cfg)
	shanghaiLoc, err := time.LoadLocation(cfg.TimeZone)
	require.NoError(t, err)
	config.SetGlobalTimeZone(shanghaiLoc)
	t.Cleanup(func() { config.SetGlobalTimeZone(nil) })
	tester.handler = &ClusterHandler{
		c:      tester.mocks.clusterComponent,
		config: cfg,
	}
	return tester
}

func (ct *clusterTester) withHandlerFunc(fn func(clusterHandler *ClusterHandler) gin.HandlerFunc) *clusterTester {
	ct.Handler(fn(ct.handler))
	return ct
}

func Test_ListClusters(t *testing.T) {
	expected := []types.ClusterRes{
		{ClusterID: "c1", Region: "region-a", Status: "Running"},
		{ClusterID: "c2", Region: "region-b", Status: "Unavailable"},
	}
	enabled := true
	disabled := false

	t.Run("success without filter", func(t *testing.T) {
		tester := newClusterTester(t).withHandlerFunc(func(clusterHandler *ClusterHandler) gin.HandlerFunc {
			return clusterHandler.ListClusters
		})

		tester.mocks.clusterComponent.EXPECT().
			ListClusters(context.Background(), (*bool)(nil)).
			Once().
			Return(expected, nil)

		tester.Execute()
		tester.ResponseEqSimple(t, http.StatusOK, httpbase.R{
			Msg:  "OK",
			Data: expected,
		})
	})

	t.Run("filters by enable", func(t *testing.T) {
		for _, tc := range []struct {
			query string
			value *bool
		}{
			{query: "true", value: &enabled},
			{query: "false", value: &disabled},
		} {
			tester := newClusterTester(t).withHandlerFunc(func(clusterHandler *ClusterHandler) gin.HandlerFunc {
				return clusterHandler.ListClusters
			})
			tester.mocks.clusterComponent.EXPECT().
				ListClusters(context.Background(), tc.value).
				Once().
				Return(expected, nil)

			tester.WithQuery("enable", tc.query).Execute()
			tester.ResponseEqSimple(t, http.StatusOK, httpbase.R{
				Msg:  "OK",
				Data: expected,
			})
		}
	})

	t.Run("invalid enable", func(t *testing.T) {
		tester := newClusterTester(t).withHandlerFunc(func(clusterHandler *ClusterHandler) gin.HandlerFunc {
			return clusterHandler.ListClusters
		})

		tester.WithQuery("enable", "maybe").Execute()
		tester.ResponseEqSimple(t, http.StatusBadRequest, httpbase.R{
			Msg: "enable must be a boolean",
		})
	})

	t.Run("error", func(t *testing.T) {
		tester := newClusterTester(t).withHandlerFunc(func(clusterHandler *ClusterHandler) gin.HandlerFunc {
			return clusterHandler.ListClusters
		})

		tester.mocks.clusterComponent.EXPECT().
			ListClusters(context.Background(), (*bool)(nil)).
			Once().
			Return(nil, errorx.ErrInternalServerError)

		tester.Execute()
		tester.ResponseEqSimple(t, http.StatusInternalServerError, httpbase.R{
			Msg:  errorx.ErrInternalServerError.Error(),
			Code: errorx.ErrInternalServerError.(errorx.CustomError).Code(),
		})
	})
}

func Test_GetClusterByID(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		tester := newClusterTester(t).withHandlerFunc(func(clusterHandler *ClusterHandler) gin.HandlerFunc {
			return clusterHandler.GetClusterById
		})
		tester.mocks.clusterComponent.EXPECT().
			GetClusterWithResourceByID(context.Background(), "1").
			Once().
			Return(&types.ClusterRes{
				ResourceStatus: types.StatusUncertain,
			}, nil)
		tester.WithParam("id", "1").Execute()
		tester.ResponseEqSimple(t, 200, httpbase.R{
			Msg: "OK",
			Data: &types.ClusterRes{
				ResourceStatus: types.StatusUncertain,
			}})
	})
	t.Run("5xx failed", func(t *testing.T) {
		tester := newClusterTester(t).withHandlerFunc(func(clusterHandler *ClusterHandler) gin.HandlerFunc {
			return clusterHandler.GetClusterById
		})
		tester.mocks.clusterComponent.EXPECT().
			GetClusterWithResourceByID(context.Background(), "1").
			Once().
			Return(nil, errorx.ErrInternalServerError)
		tester.WithParam("id", "1").Execute()
		tester.ResponseEqSimple(t, http.StatusInternalServerError, httpbase.R{
			Msg:  errorx.ErrInternalServerError.Error(),
			Code: errorx.ErrInternalServerError.(errorx.CustomError).Code()})
	})
}

func Test_GetDeploysReport(t *testing.T) {
	tester := newClusterTester(t).withHandlerFunc(func(clusterHandler *ClusterHandler) gin.HandlerFunc {
		return clusterHandler.GetDeploysReport
	})

	rows := []types.DeployRes{
		{
			ClusterID:       "c1",
			ClusterRegion:   "us-west-1",
			DeployName:      "d1",
			User:            types.User{Username: "alice"},
			Resource:        "cpu=2",
			Status:          "Running",
			TotalTimeInMin:  30,
			TotalFeeInCents: 100,
		},
		{
			ClusterID:       "c2",
			ClusterRegion:   "us-east-1",
			DeployName:      "d2",
			User:            types.User{Username: "bob"},
			Resource:        "cpu=4",
			Status:          "Stopped",
			TotalTimeInMin:  10,
			TotalFeeInCents: 50,
		},
	}

	start := "2024-01-01 00:00:00"
	end := "2024-01-31"
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)

	endDate, err := time.ParseInLocation("2006-01-02", end, loc)
	require.NoError(t, err)
	expectedEnd := endDate.Add(24*time.Hour - time.Nanosecond)
	tester.mocks.clusterComponent.EXPECT().
		GetDeploys(context.Background(), mock.Anything).
		Run(func(_ context.Context, req types.DeployReq) {
			require.NotNil(t, req.StartTime)
			require.NotNil(t, req.EndTime)
			require.True(t, req.EndTime.Equal(expectedEnd))
		}).
		Once().
		Return(rows, len(rows), nil)

	tester.WithQuery("start_time", start).WithQuery("end_time", end).Execute()

	// assert response headers and body
	resp := tester.Response()
	require.Equal(t, http.StatusOK, resp.Code)
	require.Contains(t, resp.Header().Get("Content-Type"), "text/csv")
	require.Contains(t, resp.Header().Get("Content-Disposition"), "deploys_report.csv")
	require.Contains(t, resp.Header().Get("Cache-Control"), "no-cache")
	require.Contains(t, resp.Header().Get("Connection"), "keep-alive")
	body := resp.Body.String()
	require.Contains(t, body, "ClusterID,ClusterRegion,DeployName,Username,Resource,CreateTime,Status,TotalTimeInMin,TotalFeeInCents")
	require.Contains(t, body, "alice")
	require.Contains(t, body, "bob")
}

func Test_GetDeploysReport_InvalidDateRange(t *testing.T) {
	tester := newClusterTester(t).withHandlerFunc(func(clusterHandler *ClusterHandler) gin.HandlerFunc {
		return clusterHandler.GetDeploysReport
	})

	tester.WithQuery("start_time", "2024-01-01").Execute()
	tester.ResponseEqSimple(t, http.StatusBadRequest, httpbase.R{Msg: "start_time and end_time must be provided together"})
}

func Test_GetDeploysReport_InvalidFormat(t *testing.T) {
	tester := newClusterTester(t).withHandlerFunc(func(clusterHandler *ClusterHandler) gin.HandlerFunc {
		return clusterHandler.GetDeploysReport
	})

	tester.WithQuery("start_time", "invalid").WithQuery("end_time", "2024-01-01").Execute()
	tester.ResponseEqSimple(t, http.StatusBadRequest, httpbase.R{Msg: "invalid datetime format, use '2006-01-02 15:04:05' or '2006-01-02'"})
}

func Test_GetClusterPublic(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		tester := newClusterTester(t).withHandlerFunc(func(clusterHandler *ClusterHandler) gin.HandlerFunc {
			return clusterHandler.GetClusterPublic
		})

		expectedResult := types.PublicClusterRes{
			Hardware: []types.HardwareInfo{
				{GPUVendor: "NVIDIA", XPUModel: "A100", XPUMem: 40, Region: "us-west-1"},
			},
			Regions:    []string{"us-west-1"},
			GPUVendors: []string{"NVIDIA"},
		}

		tester.mocks.clusterComponent.EXPECT().
			IndexPublic(context.Background(), types.ClusterIndexReq{}).
			Once().
			Return(expectedResult, nil)

		tester.Execute()
		tester.ResponseEqSimple(t, 200, httpbase.R{
			Msg:  "OK",
			Data: expectedResult,
		})
	})

	t.Run("error", func(t *testing.T) {
		tester := newClusterTester(t).withHandlerFunc(func(clusterHandler *ClusterHandler) gin.HandlerFunc {
			return clusterHandler.GetClusterPublic
		})

		tester.mocks.clusterComponent.EXPECT().
			IndexPublic(context.Background(), types.ClusterIndexReq{}).
			Once().
			Return(types.PublicClusterRes{}, errorx.ErrInternalServerError)

		tester.Execute()
		tester.ResponseEqSimple(t, http.StatusInternalServerError, httpbase.R{
			Msg:  errorx.ErrInternalServerError.Error(),
			Code: errorx.ErrInternalServerError.(errorx.CustomError).Code(),
		})
	})
}
