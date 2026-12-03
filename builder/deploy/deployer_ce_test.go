//go:build !ee && !saas

package deploy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bwmarrin/snowflake"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockbuilder "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/deploy/imagebuilder"
	mockrunner "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/deploy/imagerunner"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/types"
)

func newTestDeployer(t *testing.T) *testDepolyerWithMocks {
	mockStores := tests.NewMockStores(t)
	node, err := snowflake.NewNode(1)
	require.NoError(t, err)
	s := &testDepolyerWithMocks{
		deployer: &deployer{
			deployTaskStore:       mockStores.DeployTask,
			spaceStore:            mockStores.Space,
			spaceResourceStore:    mockStores.SpaceResource,
			runtimeFrameworkStore: mockStores.RuntimeFramework,
			userStore:             mockStores.User,
			snowflakeNode:         node,
			clusterStore:          mockStores.ClusterInfo,
			config:                &config.Config{},
		},
	}
	s.mocks.stores = mockStores
	s.mocks.builder = mockbuilder.NewMockBuilder(t)
	s.imageBuilder = s.mocks.builder
	s.mocks.runner = mockrunner.NewMockRunner(t)
	s.imageRunner = s.mocks.runner
	return s
}

func TestDeployer_Stop(t *testing.T) {
	dr := types.DeployRequest{
		SpaceID:  0,
		DeployID: 1,
		UserUUID: "1",
		Path:     "namespace/name",
		Type:     types.InferenceType,
	}

	mockRunner := mockrunner.NewMockRunner(t)
	mockRunner.EXPECT().Stop(mock.Anything, mock.Anything).Return(&types.StopResponse{}, nil)

	d := &deployer{
		imageRunner: mockRunner,
	}
	err := d.Stop(context.TODO(), dr)
	require.Nil(t, err)
}

func TestDeployer_Stop_UsesTimeoutContext(t *testing.T) {
	dr := types.DeployRequest{
		SpaceID:  0,
		DeployID: 1,
		UserUUID: "1",
		Path:     "namespace/name",
		Type:     types.InferenceType,
	}

	mockRunner := mockrunner.NewMockRunner(t)
	mockRunner.EXPECT().Stop(
		mock.MatchedBy(func(ctx context.Context) bool {
			_, ok := ctx.Deadline()
			return ok
		}),
		mock.Anything,
	).Return(&types.StopResponse{}, nil)

	d := &deployer{
		imageRunner: mockRunner,
	}
	err := d.Stop(context.TODO(), dr)
	require.Nil(t, err)
}

func TestDeployer_StartDeploy(t *testing.T) {
	DeployWorkflow = func(buildTask, runTask *database.DeployTask) {}
	dbdeploy := database.Deploy{
		ID:       1,
		UserUUID: "1",
	}

	mockTaskStore := mockdb.NewMockDeployTaskStore(t)
	mockTaskStore.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.ID == dbdeploy.ID && d.Status == common.Pending
	})).Return(nil)

	buildTask := database.DeployTask{
		DeployID: dbdeploy.ID,
		TaskType: 1,
	}
	mockTaskStore.EXPECT().CreateDeployTask(mock.Anything, &buildTask).Return(nil)

	node, _ := snowflake.NewNode(1)

	d := &deployer{
		snowflakeNode:   node,
		deployTaskStore: mockTaskStore,
	}
	err := d.StartDeploy(context.TODO(), &dbdeploy)

	//wait for scheduler to queue task
	time.Sleep(time.Second)

	require.Nil(t, err)
}

func TestDeployer_CheckResourceAvailable(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.runner.EXPECT().ListCluster(ctx).Return([]types.ClusterRes{
		{ClusterID: "c1"},
	}, nil)

	tester.mocks.stores.ClusterInfoMock().EXPECT().GetClusterResources(ctx, "c1").Return(&types.ClusterRes{
		Status:         types.ClusterStatusRunning,
		ResourceStatus: types.StatusClusterWide,
		Resources: []types.NodeResourceInfo{
			{
				NodeHardware: types.NodeHardware{AvailableMem: 100},
			},
		},
	}, nil)

	v, _, err := tester.CheckResourceAvailable(ctx, "", 0, &types.HardWare{Memory: "10Gi"})
	require.NoError(t, err)
	require.True(t, v)
}

func TestDeployer_updateEvaluationEnvHardware(t *testing.T) {

	cases := []struct {
		hardware types.HardWare
		key      string
		value    string
	}{
		{types.HardWare{
			Gpu: types.Processor{Num: "1"},
		}, "GPU_NUM", "1"},
	}

	for _, c := range cases {
		m := map[string]string{}
		common.UpdateEvaluationEnvHardware(m, c.hardware)
		require.Equal(t, c.value, m[c.key])
	}

}

func Test_CheckNodeResource(t *testing.T) {

	baseNode := types.NodeResourceInfo{
		NodeHardware: types.NodeHardware{
			AvailableCPU:     16,
			AvailableMem:     8, // 8 GiB
			AvailableXPU:     2,
			XPUModel:         "NVIDIA-A100",
			XPUCapacityLabel: "nvidia.com/gpu",
		},
	}

	testCases := []struct {
		name     string
		node     types.NodeResourceInfo
		hardware *types.HardWare
		want     bool
	}{
		{
			name: "Success - All resources sufficient, including storage",
			node: baseNode,
			hardware: &types.HardWare{
				Cpu:    types.CPU{Num: "8"},
				Memory: "4Gi",
				Gpu:    types.Processor{Num: "1", Type: "NVIDIA-A100"},
			},
			want: true,
		},
		{
			name: "Success for millivalue - All resources sufficient, including storage",
			node: baseNode,
			hardware: &types.HardWare{
				Cpu:    types.CPU{Num: "800m"},
				Memory: "4Gi",
				Gpu:    types.Processor{Num: "1", Type: "NVIDIA-A100"},
			},
			want: true,
		},
		{
			name: "Failure - Insufficient Memory",
			node: baseNode,
			hardware: &types.HardWare{
				Memory: "10Gi",
			},
			want: false,
		},
		{
			name: "Failure - Mismatched XPU Type",
			node: baseNode,
			hardware: &types.HardWare{
				Gpu: types.Processor{Num: "1", Type: "NVIDIA-V100"},
			},
			want: false,
		},
		{
			name: "Failure - Invalid memory format",
			node: baseNode,
			hardware: &types.HardWare{
				Memory: "lots-of-memory",
			},
			want: false,
		},
		{
			name: "Failure - Node is offline",
			node: types.NodeResourceInfo{
				NodeStatus: string(types.NodeStatusOffline),
				NodeHardware: types.NodeHardware{
					AvailableCPU:     16,
					AvailableMem:     8,
					AvailableXPU:     2,
					XPUModel:         "NVIDIA-A100",
					XPUCapacityLabel: "nvidia.com/gpu",
				},
			},
			hardware: &types.HardWare{
				Cpu:    types.CPU{Num: "8"},
				Memory: "4Gi",
				Gpu:    types.Processor{Num: "1", Type: "NVIDIA-A100"},
			},
			want: false,
		},
		{
			name: "Failure - Node is unschedulable",
			node: types.NodeResourceInfo{
				NodeStatus:    "Ready",
				Unschedulable: true,
				NodeHardware: types.NodeHardware{
					AvailableCPU:     16,
					AvailableMem:     8,
					AvailableXPU:     2,
					XPUModel:         "NVIDIA-A100",
					XPUCapacityLabel: "nvidia.com/gpu",
				},
			},
			hardware: &types.HardWare{
				Cpu:    types.CPU{Num: "8"},
				Memory: "4Gi",
				Gpu:    types.Processor{Num: "1", Type: "NVIDIA-A100"},
			},
			want: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkNodeResource(tc.node, tc.hardware, map[string]string{})
			if got.Available != tc.want {
				t.Errorf("checkNodeResource() = %v, want %v", got.Available, tc.want)
			}
			// Check that offline nodes have the correct reason
			if tc.node.NodeStatus == string(types.NodeStatusOffline) {
				require.Equal(t, types.UnAvailableTypeNodeOffline, got.Reason)
			}
			// Check that admin-disabled nodes have the correct reason
			if tc.node.Unschedulable {
				require.Equal(t, types.UnAvailableTypeNodeUnschedulable, got.Reason)
			}
		})
	}
}

func Test_CheckNodeResource_AllowCPUScheduleToGPUNode(t *testing.T) {
	baseNode := types.NodeResourceInfo{
		NodeHardware: types.NodeHardware{
			AvailableCPU:     16,
			AvailableMem:     8,
			AvailableXPU:     2,
			XPUModel:         "NVIDIA-A100",
			XPUCapacityLabel: "nvidia.com/gpu",
		},
	}

	t.Run("AllowCPUScheduleToGPUNode=true allows CPU-only workload on GPU node", func(t *testing.T) {

		hardware := &types.HardWare{
			Cpu:    types.CPU{Num: "8"},
			Memory: "4Gi",
		}

		vxpuConfig := map[string]string{types.ClusterCFGAllowCPUResScheduleToGPUNode: "true"}
		got := checkNodeResource(baseNode, hardware, vxpuConfig)
		require.True(t, got.Available, "Expected CPU-only workload to be allowed on GPU node when flag is enabled")
	})

	t.Run("AllowCPUScheduleToGPUNode=false (default) blocks CPU-only workload on GPU node", func(t *testing.T) {

		hardware := &types.HardWare{
			Cpu:    types.CPU{Num: "8"},
			Memory: "4Gi",
		}

		got := checkNodeResource(baseNode, hardware, map[string]string{})
		require.False(t, got.Available, "Expected CPU-only workload to be blocked on GPU node when flag is disabled")
	})
}

func TestDeployer_GetClusterById(t *testing.T) {

	t.Run("success", func(t *testing.T) {
		tester := newTestDeployer(t)
		ctx := context.TODO()

		tester.mocks.stores.ClusterInfoMock().EXPECT().GetClusterResources(ctx, "1").Return(&types.ClusterRes{
			ClusterID: "1",
			Region:    "test-region",
			Zone:      "test-zone",
			Enable:    true,
			Resources: []types.NodeResourceInfo{
				{
					NodeHardware: types.NodeHardware{
						AvailableCPU: 1,
						AvailableMem: 3,
					},
				},
				{
					NodeHardware: types.NodeHardware{
						AvailableCPU: 2,
						AvailableMem: 5,
						AvailableXPU: 4,
					},
				},
			},
		}, nil)

		clusterRes, err := tester.GetClusterById(ctx, "1")
		require.Nil(t, err)
		require.Equal(t, float64(3), clusterRes.AvailableCPU)
		require.Equal(t, float64(8), clusterRes.AvailableMem)
		require.Equal(t, int64(4), clusterRes.AvailableGPU)
	})

	t.Run("disabled nodes excluded from totals", func(t *testing.T) {
		tester := newTestDeployer(t)
		ctx := context.TODO()
		tester.config.Runner.HearBeatIntervalInSec = 30

		now := time.Now().Unix()
		stale := now - 120 // beyond the 2*30s offline cutoff

		tester.mocks.stores.ClusterInfoMock().EXPECT().GetClusterResources(ctx, "1").Return(&types.ClusterRes{
			ClusterID: "1",
			Resources: []types.NodeResourceInfo{
				{
					// schedulable, fresh heartbeat
					UpdateAt: now,
					NodeHardware: types.NodeHardware{
						AvailableCPU: 1,
						AvailableMem: 3,
					},
				},
				{
					// admin-disabled, fresh heartbeat
					Unschedulable: true,
					UpdateAt:      now,
					NodeHardware: types.NodeHardware{
						AvailableCPU: 2,
						AvailableMem: 5,
						AvailableXPU: 4,
					},
				},
				{
					// admin-disabled and stale: counted by both counters
					Unschedulable: true,
					UpdateAt:      stale,
				},
				{
					// schedulable but stale: still contributes to totals
					UpdateAt: stale,
					NodeHardware: types.NodeHardware{
						AvailableCPU: 4,
					},
				},
			},
		}, nil)

		clusterRes, err := tester.GetClusterById(ctx, "1")
		require.Nil(t, err)
		// totals exclude disabled nodes but keep stale schedulable ones
		require.Equal(t, float64(5), clusterRes.AvailableCPU)
		require.Equal(t, float64(3), clusterRes.AvailableMem)
		require.Equal(t, int64(0), clusterRes.AvailableGPU)
		require.Equal(t, 4, clusterRes.NodeNumber)
		// counters use the same rules as the usage endpoint (getClusterUsageById)
		require.Equal(t, 2, clusterRes.NodeDisabled)
		require.Equal(t, 2, clusterRes.NodeOfflines)
	})

	t.Run("empty nodes", func(t *testing.T) {
		tester := newTestDeployer(t)
		ctx := context.TODO()
		tester.mocks.stores.ClusterInfoMock().EXPECT().GetClusterResources(ctx, "1").Once().Return(&types.ClusterRes{
			ClusterID: "1",
			Resources: nil,
		}, nil)
		clusterRes, err := tester.GetClusterById(ctx, "1")
		require.Nil(t, err)
		require.Equal(t, types.ClusterStatusRunning, clusterRes.Status)
	})

	t.Run("get cluster failed", func(t *testing.T) {
		tester := newTestDeployer(t)
		ctx := context.TODO()
		tester.mocks.stores.ClusterInfoMock().EXPECT().GetClusterResources(ctx, "1").Return(nil, errors.New("some error"))
		clusterRes, err := tester.GetClusterById(ctx, "1")
		require.Nil(t, err)
		require.Equal(t, types.ClusterStatusUnavailable, clusterRes.Status)
	})
}
