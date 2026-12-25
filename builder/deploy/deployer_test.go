package deploy

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	mockReporter "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component/reporter"
	mockSender "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component/reporter/sender"

	"github.com/bwmarrin/snowflake"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockacct "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/accounting"
	mockbuilder "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/deploy/imagebuilder"
	mockrunner "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/deploy/imagerunner"
	mockScheduler "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/deploy/scheduler"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/loki"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/types"

	corev1 "k8s.io/api/core/v1"
)

type testDepolyerWithMocks struct {
	*deployer
	mocks struct {
		stores    *tests.MockStores
		scheduler *mockScheduler.MockScheduler
		builder   *mockbuilder.MockBuilder
		runner    *mockrunner.MockRunner
		acctClent *mockacct.MockAccountingClient
	}
}

func TestDeployer_GenerateUniqueSvcName(t *testing.T) {
	dr := types.DeployRequest{
		Path: "namespace/name",
	}

	node, _ := snowflake.NewNode(1)
	d := &deployer{
		snowflakeNode: node,
		logReporter:   mockReporter.NewMockLogCollector(t),
	}

	dr.Type = types.SpaceType
	name := d.generateUniqueSvcName(dr)
	require.True(t, strings.HasPrefix(name, "u"))

	dr.Type = types.ServerlessType
	name = d.generateUniqueSvcName(dr)
	require.True(t, strings.HasPrefix(name, "s"))

	dr.Type = types.InferenceType
	name = d.generateUniqueSvcName(dr)
	require.False(t, strings.Contains(name, "-"))

}

func TestDeployer_serverlessDeploy(t *testing.T) {
	t.Run("deploy space", func(t *testing.T) {
		var oldDeploy database.Deploy
		oldDeploy.ID = 1

		dr := types.DeployRequest{
			SpaceID:          1,
			Type:             types.SpaceType,
			UserUUID:         "1",
			SKU:              "1",
			ImageID:          "image:1",
			Annotation:       "test annotation",
			Env:              "test env",
			RuntimeFramework: "test runtime framework",
			Secret:           "test secret",
			SecureLevel:      1,
			ContainerPort:    8000,
			Template:         "test template",
			MinReplica:       1,
			MaxReplica:       2,
			DeployExtend: types.DeployExtend{
				NodeAffinity: &corev1.NodeAffinity{
					RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
						NodeSelectorTerms: []corev1.NodeSelectorTerm{
							{
								MatchExpressions: []corev1.NodeSelectorRequirement{
									{
										Key:      "foo",
										Operator: corev1.NodeSelectorOpIn,
										Values:   []string{"bar"},
									},
								},
							},
						},
					},
				},
				Tolerations: []types.Toleration{
					{
						Key:      "foo",
						Operator: "Equal",
						Value:    "bar",
						Effect:   "NoSchedule",
					},
				},
			},
		}

		newDeploy := oldDeploy
		newDeploy.UserUUID = dr.UserUUID
		newDeploy.SKU = dr.SKU
		newDeploy.ImageID = dr.ImageID
		newDeploy.Annotation = dr.Annotation
		newDeploy.Env = dr.Env
		newDeploy.RuntimeFramework = dr.RuntimeFramework
		newDeploy.Secret = dr.Secret
		newDeploy.SecureLevel = dr.SecureLevel
		newDeploy.ContainerPort = dr.ContainerPort
		newDeploy.Template = dr.Template
		newDeploy.MinReplica = dr.MinReplica
		newDeploy.MaxReplica = dr.MaxReplica
		newDeploy.NodeAffinity = dr.NodeAffinity
		newDeploy.Tolerations = dr.Tolerations

		mockTaskStore := mockdb.NewMockDeployTaskStore(t)
		mockTaskStore.EXPECT().GetLatestDeployBySpaceID(mock.Anything, dr.SpaceID).Return(&oldDeploy, nil)
		mockTaskStore.EXPECT().UpdateDeploy(mock.Anything, &newDeploy).Return(nil)

		d := &deployer{
			deployTaskStore: mockTaskStore,
		}
		dbdeploy, err := d.serverlessDeploy(context.TODO(), dr)
		require.Nil(t, err)
		require.Equal(t, *dbdeploy, newDeploy)
	})

	t.Run("deploy model", func(t *testing.T) {
		var oldDeploy database.Deploy
		oldDeploy.ID = 1

		dr := types.DeployRequest{
			RepoID:           1,
			Type:             types.InferenceType,
			UserUUID:         "1",
			SKU:              "1",
			ImageID:          "image:1",
			Annotation:       "test annotation",
			Env:              "test env",
			RuntimeFramework: "test runtime framework",
			Secret:           "test secret",
			SecureLevel:      1,
			ContainerPort:    8000,
			Template:         "test template",
			MinReplica:       1,
			MaxReplica:       2,
			DeployExtend: types.DeployExtend{
				NodeAffinity: &corev1.NodeAffinity{
					RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
						NodeSelectorTerms: []corev1.NodeSelectorTerm{
							{
								MatchExpressions: []corev1.NodeSelectorRequirement{
									{
										Key:      "foo",
										Operator: corev1.NodeSelectorOpIn,
										Values:   []string{"bar"},
									},
								},
							},
						},
					},
				},
				Tolerations: []types.Toleration{
					{
						Key:      "foo",
						Operator: "Equal",
						Value:    "bar",
						Effect:   "NoSchedule",
					},
				},
			},
		}

		newDeploy := oldDeploy
		newDeploy.UserUUID = dr.UserUUID
		newDeploy.SKU = dr.SKU
		newDeploy.ImageID = dr.ImageID
		newDeploy.Annotation = dr.Annotation
		newDeploy.Env = dr.Env
		newDeploy.RuntimeFramework = dr.RuntimeFramework
		newDeploy.Secret = dr.Secret
		newDeploy.SecureLevel = dr.SecureLevel
		newDeploy.ContainerPort = dr.ContainerPort
		newDeploy.Template = dr.Template
		newDeploy.MinReplica = dr.MinReplica
		newDeploy.MaxReplica = dr.MaxReplica
		newDeploy.NodeAffinity = dr.NodeAffinity
		newDeploy.Tolerations = dr.Tolerations

		mockTaskStore := mockdb.NewMockDeployTaskStore(t)
		mockTaskStore.EXPECT().GetServerlessDeployByRepID(mock.Anything, dr.RepoID).Return(&oldDeploy, nil)
		mockTaskStore.EXPECT().UpdateDeploy(mock.Anything, &newDeploy).Return(nil)

		d := &deployer{
			deployTaskStore: mockTaskStore,
		}
		dbdeploy, err := d.serverlessDeploy(context.TODO(), dr)
		require.Nil(t, err)
		require.Equal(t, *dbdeploy, newDeploy)
	})
}

func TestDeployer_dedicatedDeploy(t *testing.T) {
	dr := types.DeployRequest{
		Path: "namespace/name",
		Type: types.InferenceType,
	}

	mockTaskStore := mockdb.NewMockDeployTaskStore(t)
	mockTaskStore.EXPECT().CreateDeploy(mock.Anything, mock.Anything).Return(nil)

	node, _ := snowflake.NewNode(1)
	d := &deployer{
		snowflakeNode:   node,
		deployTaskStore: mockTaskStore,
	}

	_, err := d.dedicatedDeploy(context.TODO(), dr)
	require.Nil(t, err)

}

func TestDeployer_Deploy(t *testing.T) {
	DeployWorkflow = func(buildTask, runTask *database.DeployTask) {}
	t.Run("use on-demand resource and skip build task", func(t *testing.T) {
		dr := types.DeployRequest{
			UserUUID: "1",
			Path:     "namespace/name",
			Type:     types.InferenceType,
			ImageID:  "image:1",
		}

		buildTask := database.DeployTask{
			TaskType: 0,
			Status:   common.TaskStatusBuildSkip,
			Message:  "Skip",
		}
		runTask := database.DeployTask{
			TaskType: 1,
		}

		mockTaskStore := mockdb.NewMockDeployTaskStore(t)
		mockTaskStore.EXPECT().CreateDeploy(mock.Anything, mock.Anything).Return(nil)
		mockTaskStore.EXPECT().CreateDeployTask(mock.Anything, &buildTask).Return(nil)
		// RunAndReturn(func(ctx context.Context, dt *database.DeployTask) error {
		// 	return nil
		// })
		mockTaskStore.EXPECT().CreateDeployTask(mock.Anything, &runTask).Return(nil)

		// mockSch := mockScheduler.NewMockScheduler(t)
		// mockSch.EXPECT().Queue(mock.Anything).Return(nil)

		node, _ := snowflake.NewNode(1)

		reporter := mockReporter.NewMockLogCollector(t)
		d := &deployer{
			snowflakeNode:   node,
			deployTaskStore: mockTaskStore,
			// scheduler:       mockSch,
			logReporter: reporter,
		}

		reporter.EXPECT().Report(mock.Anything)

		_, err := d.Deploy(context.TODO(), dr)
		// wait for scheduler.Queue to be called
		time.Sleep(time.Second)
		require.Nil(t, err)
	})
}

func TestDeployer_Status(t *testing.T) {
	t.Run("no deploy", func(t *testing.T) {
		dr := types.DeployRequest{
			DeployID: 1,
			UserUUID: "1",
			Path:     "namespace/name",
			Type:     types.InferenceType,
		}

		mockDeployTaskStore := mockdb.NewMockDeployTaskStore(t)
		mockDeployTaskStore.EXPECT().GetDeployByID(mock.Anything, dr.DeployID).
			Return(nil, nil)
		d := &deployer{
			deployTaskStore: mockDeployTaskStore,
		}

		svcName, deployStatus, instances, err := d.Status(context.TODO(), dr, false)
		require.NotNil(t, err)
		require.Equal(t, "", svcName)
		require.Equal(t, common.Stopped, deployStatus)
		require.Nil(t, instances)

	})
	t.Run("neither deploy_id nor svc_name", func(t *testing.T) {
		dr := types.DeployRequest{
			UserUUID: "1",
			Path:     "namespace/name",
			Type:     types.InferenceType,
		}

		mockDeployTaskStore := mockdb.NewMockDeployTaskStore(t)
		// no store expectation: the method must fail fast without querying
		d := &deployer{
			deployTaskStore: mockDeployTaskStore,
		}

		svcName, deployStatus, instances, err := d.Status(context.TODO(), dr, false)
		require.NotNil(t, err)
		require.Equal(t, "", svcName)
		require.Equal(t, common.Stopped, deployStatus)
		require.Nil(t, instances)
	})
	t.Run("cache miss and running", func(t *testing.T) {
		dr := types.DeployRequest{
			DeployID:  1,
			UserUUID:  "1",
			Path:      "namespace/name",
			Type:      types.InferenceType,
			ClusterID: "test",
		}
		deploy := &database.Deploy{
			Status:    common.Building,
			SvcName:   "svc",
			ClusterID: "test",
			Instances: nil,
		}
		mockClusterInfoStore := mockdb.NewMockClusterInfoStore(t)
		mockClusterInfoStore.EXPECT().GetClusterResources(mock.Anything, "test").
			Return(&types.ClusterRes{
				Enable:         true,
				LastUpdateTime: time.Now().Unix(),
				Status:         types.ClusterStatusRunning,
			}, nil)
		cfg := config.Config{}
		cfg.Runner.HearBeatIntervalInSec = 120
		mockDeployTaskStore := mockdb.NewMockDeployTaskStore(t)
		mockDeployTaskStore.EXPECT().GetDeployByID(mock.Anything, dr.DeployID).
			Return(deploy, nil)

		d := &deployer{
			deployTaskStore: mockDeployTaskStore,
			clusterStore:    mockClusterInfoStore,
			config:          &cfg,
		}

		svcName, deployStatus, instances, err := d.Status(context.TODO(), dr, false)
		require.Nil(t, err)
		require.Equal(t, "svc", svcName)
		require.Equal(t, common.Building, deployStatus)
		require.Nil(t, instances)

	})

	t.Run("cache miss and not running", func(t *testing.T) {
		dr := types.DeployRequest{
			DeployID:  1,
			UserUUID:  "1",
			Path:      "namespace/name",
			Type:      types.InferenceType,
			ClusterID: "test",
		}
		deploy := &database.Deploy{
			Status:    common.BuildSuccess,
			SvcName:   "svc",
			ClusterID: "test",
			Instances: nil,
		}
		mockDeployTaskStore := mockdb.NewMockDeployTaskStore(t)
		mockDeployTaskStore.EXPECT().GetDeployByID(mock.Anything, dr.DeployID).
			Return(deploy, nil)
		mockClusterInfoStore := mockdb.NewMockClusterInfoStore(t)
		mockClusterInfoStore.EXPECT().GetClusterResources(mock.Anything, "test").
			Return(&types.ClusterRes{
				Enable:         true,
				LastUpdateTime: time.Now().Unix(),
				Status:         types.ClusterStatusRunning,
			}, nil)
		cfg := config.Config{}
		cfg.Runner.HearBeatIntervalInSec = 120
		d := &deployer{
			deployTaskStore: mockDeployTaskStore,
			clusterStore:    mockClusterInfoStore,
			config:          &cfg,
		}

		svcName, deployStatus, instances, err := d.Status(context.TODO(), dr, false)
		require.Nil(t, err)
		require.Equal(t, "svc", svcName)
		require.Equal(t, common.BuildSuccess, deployStatus)
		require.Nil(t, instances)

	})

	t.Run("cache hit and running", func(t *testing.T) {
		dr := types.DeployRequest{
			DeployID:  1,
			UserUUID:  "1",
			Path:      "namespace/name",
			Type:      types.InferenceType,
			ModelID:   1,
			ClusterID: "test",
		}
		// build success status in db
		deploy := &database.Deploy{
			Status:    common.BuildSuccess,
			SvcName:   "svc",
			ClusterID: "test",
			Instances: []types.Instance{{
				Name: "instance1",
			}},
		}

		mockClusterInfoStore := mockdb.NewMockClusterInfoStore(t)
		mockClusterInfoStore.EXPECT().GetClusterResources(mock.Anything, "test").
			Return(&types.ClusterRes{
				Enable:         true,
				LastUpdateTime: time.Now().Unix(),
				Status:         types.ClusterStatusRunning,
			}, nil)
		mockDeployTaskStore := mockdb.NewMockDeployTaskStore(t)
		mockDeployTaskStore.EXPECT().GetDeployByID(mock.Anything, dr.DeployID).
			Return(deploy, nil)

		cfg := config.Config{}
		cfg.Runner.HearBeatIntervalInSec = 120
		d := &deployer{
			deployTaskStore: mockDeployTaskStore,
			clusterStore:    mockClusterInfoStore,
			config:          &cfg,
		}

		svcName, deployStatus, instances, err := d.Status(context.TODO(), dr, false)
		require.Nil(t, err)
		require.Equal(t, "svc", svcName)
		require.Equal(t, common.BuildSuccess, deployStatus)
		require.Len(t, instances, 1)

	})
}

func TestDeployer_Logs(t *testing.T) {
	t.Run("no deploy", func(t *testing.T) {
		dr := types.DeployRequest{
			UserUUID: "1",
			Path:     "namespace/name",
			Type:     types.InferenceType,
			SpaceID:  1,
		}

		mockDeployTaskStore := mockdb.NewMockDeployTaskStore(t)
		mockDeployTaskStore.EXPECT().GetLatestDeployBySpaceID(mock.Anything, dr.SpaceID).
			Return(nil, sql.ErrNoRows)

		d := &deployer{
			deployTaskStore: mockDeployTaskStore,
		}

		lreader, err := d.Logs(context.TODO(), dr)
		require.NotNil(t, err)
		require.Nil(t, lreader)

	})
	t.Run("get log reader", func(t *testing.T) {
		dr := types.DeployRequest{
			SpaceID:  1,
			DeployID: 1,
			UserUUID: "1",
			Path:     "namespace/name",
			Type:     types.InferenceType,
		}
		deploy := &database.Deploy{
			Status:    common.Running,
			SvcName:   "svc",
			ClusterID: "111",
		}

		mockDeployTaskStore := mockdb.NewMockDeployTaskStore(t)
		mockDeployTaskStore.EXPECT().GetLatestDeployBySpaceID(mock.Anything, dr.SpaceID).
			Return(deploy, nil)

		mockBuilder := mockbuilder.NewMockBuilder(t)
		logReporter := mockReporter.NewMockLogCollector(t)
		sender := mockSender.NewMockLogSender(t)

		mockDeployTaskStore.EXPECT().GetLatestDeployBySpaceID(mock.Anything, dr.DeployID).
			Return(deploy, nil)

		buildTask := &database.DeployTask{
			ID: 1,
		}
		runTask := &database.DeployTask{
			ID: 2,
		}
		tasks := []*database.DeployTask{
			buildTask,
			runTask,
		}
		mockDeployTaskStore.EXPECT().GetDeployTasksOfDeploy(mock.Anything, deploy.ID).
			Return(tasks, nil)

		ch := make(chan string)
		sender.EXPECT().StreamAllLogs(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, loki.MaxLimit).Return(ch, nil)
		d := &deployer{
			deployTaskStore: mockDeployTaskStore,
			imageBuilder:    mockBuilder,
			logReporter:     logReporter,
			lokiClient:      sender,
		}

		lreader, err := d.Logs(context.TODO(), dr)
		require.Nil(t, err)
		require.NotNil(t, lreader)
	})
}

func TestDeployer_Purge(t *testing.T) {
	dr := types.DeployRequest{
		SpaceID:  0,
		DeployID: 1,
		UserUUID: "1",
		Path:     "namespace/name",
		Type:     types.InferenceType,
	}

	mockRunner := mockrunner.NewMockRunner(t)
	mockRunner.EXPECT().Purge(mock.Anything, mock.Anything).Return(&types.PurgeResponse{}, nil)

	d := &deployer{
		imageRunner: mockRunner,
	}
	err := d.Purge(context.TODO(), dr)
	require.Nil(t, err)
}

func TestDeployer_Exists(t *testing.T) {
	dr := types.DeployRequest{
		SpaceID:  0,
		DeployID: 1,
		UserUUID: "1",
		Path:     "namespace/name",
		Type:     types.InferenceType,
	}

	t.Run("fail to check", func(t *testing.T) {
		mockRunner := mockrunner.NewMockRunner(t)
		mockRunner.EXPECT().Exist(mock.Anything, mock.Anything).
			Return(&types.StatusResponse{
				Code: -1,
			}, nil)

		d := &deployer{
			imageRunner: mockRunner,
		}
		resp, err := d.Exist(context.TODO(), dr)
		require.NotNil(t, err)
		require.True(t, resp)
	})
	t.Run("success to check", func(t *testing.T) {
		mockRunner := mockrunner.NewMockRunner(t)
		mockRunner.EXPECT().Exist(mock.Anything, mock.Anything).
			Return(&types.StatusResponse{
				Code: 1,
			}, nil)

		d := &deployer{
			imageRunner: mockRunner,
		}
		resp, err := d.Exist(context.TODO(), dr)
		require.Nil(t, err)
		require.True(t, resp)
	})

	t.Run("service not exist", func(t *testing.T) {
		mockRunner := mockrunner.NewMockRunner(t)
		mockRunner.EXPECT().Exist(mock.Anything, mock.Anything).
			Return(&types.StatusResponse{
				Code: common.Stopped,
			}, nil)

		d := &deployer{
			imageRunner: mockRunner,
		}
		resp, err := d.Exist(context.TODO(), dr)
		require.Nil(t, err)
		require.False(t, resp)
	})
}

func TestDeployer_GetReplica(t *testing.T) {
	dr := types.DeployRequest{
		SpaceID:  0,
		DeployID: 1,
		UserUUID: "1",
		Path:     "namespace/name",
		Type:     types.InferenceType,
	}

	t.Run("fail to check", func(t *testing.T) {
		mockRunner := mockrunner.NewMockRunner(t)
		mockRunner.EXPECT().GetReplica(mock.Anything, mock.Anything).
			Return(nil, errors.New("error"))

		d := &deployer{
			imageRunner: mockRunner,
		}
		actualReplica, desiredReplica, instances, err := d.GetReplica(context.TODO(), dr)
		require.NotNil(t, err)
		require.Equal(t, 0, actualReplica)
		require.Equal(t, 0, desiredReplica)
		require.Equal(t, 0, len(instances))
	})

	t.Run("success", func(t *testing.T) {
		mockRunner := mockrunner.NewMockRunner(t)
		mockRunner.EXPECT().GetReplica(mock.Anything, mock.Anything).
			Return(&types.ReplicaResponse{
				DeployID:       1,
				Code:           1,
				Message:        "",
				ActualReplica:  1,
				DesiredReplica: 1,
				Instances: []types.Instance{
					{
						Name:   "name1",
						Status: "running",
					},
				},
			}, nil)

		d := &deployer{
			imageRunner: mockRunner,
		}
		actualReplica, desiredReplica, instances, err := d.GetReplica(context.TODO(), dr)
		require.Nil(t, err)
		require.Equal(t, 1, actualReplica)
		require.Equal(t, 1, desiredReplica)
		require.Equal(t, 1, len(instances))
	})
}

func TestDeployer_InstanceLogs(t *testing.T) {
	dr := types.DeployRequest{
		SpaceID:   0,
		DeployID:  1,
		UserUUID:  "1",
		Path:      "namespace/name",
		Type:      types.InferenceType,
		ClusterID: "test",
	}

	deploy := &database.Deploy{
		Status:    common.Running,
		SvcName:   "svc",
		ClusterID: "test",
	}

	mockDeployTaskStore := mockdb.NewMockDeployTaskStore(t)
	mockDeployTaskStore.EXPECT().GetDeployByID(mock.Anything, dr.DeployID).
		Return(deploy, nil)

	sender := mockSender.NewMockLogSender(t)

	ch := make(chan string)
	sender.EXPECT().StreamAllLogs(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, loki.MaxLimit).Return(ch, nil)
	d := &deployer{
		deployTaskStore: mockDeployTaskStore,
		lokiClient:      sender,
	}
	lreader, err := d.InstanceLogs(context.TODO(), dr)
	require.Nil(t, err)
	require.Nil(t, lreader.buildLogs)
	require.NotNil(t, lreader.RunLog())
}

func TestDeployer_ListCluster(t *testing.T) {

	clusterResp := []types.ClusterRes{
		{
			ClusterID: "cluster1",
			Region:    "us-east-1",
			Zone:      "us-east-1a",
			Provider:  "aws",
			Enable:    false,
			Resources: []types.NodeResourceInfo{
				{

					NodeName: "node1",
					NodeHardware: types.NodeHardware{
						XPUModel:         "",
						TotalCPU:         1,
						AvailableCPU:     1,
						TotalXPU:         0,
						AvailableXPU:     0,
						GPUVendor:        "nvidia",
						TotalMem:         0,
						AvailableMem:     128,
						XPUCapacityLabel: "",
					},
				},
			},
		},
	}
	mockRunner := mockrunner.NewMockRunner(t)
	mockRunner.EXPECT().ListCluster(mock.Anything).
		Return(clusterResp, nil)

	d := &deployer{
		imageRunner: mockRunner,
	}
	clusterResources, err := d.ListCluster(context.TODO())
	require.Nil(t, err)
	require.Len(t, clusterResources, 1)
	require.Len(t, clusterResources[0].Resources, 1)
}

func TestDeployer_UpdateDeploy(t *testing.T) {
	var runtimeFrameworkID int64 = 1
	var ResourceID int64 = 1
	var deployName = "deploy1"
	var env = "{}"
	var MinReplica = 1
	var MaxReplica = 1
	var Revision = "1"
	var SecureLevel = 1
	var ClusterID = "cluster1"
	dur := &types.DeployUpdateReq{
		RuntimeFrameworkID: &runtimeFrameworkID,
		ResourceID:         &ResourceID,
		DeployName:         &deployName,
		Env:                &env,
		MinReplica:         &MinReplica,
		MaxReplica:         &MaxReplica,
		Revision:           &Revision,
		SecureLevel:        &SecureLevel,
		ClusterID:          &ClusterID,
	}

	dbdeploy := &database.Deploy{}

	mockRTFM := mockdb.NewMockRuntimeFrameworksStore(t)
	mockRTFM.EXPECT().FindEnabledByID(mock.Anything, runtimeFrameworkID).
		Return(&database.RuntimeFramework{
			FrameImage:    "gpu_image",
			FrameName:     "gpu",
			ContainerPort: 8000,
		}, nil)
	mockSpaceResourceStore := mockdb.NewMockSpaceResourceStore(t)
	mockSpaceResourceStore.EXPECT().FindByID(mock.Anything, ResourceID).
		Return(&database.SpaceResource{
			ID:        ResourceID,
			Resources: `{ "gpu": { "type": "A10", "num": "1", "resource_name": "nvidia.com/gpu", "labels": { "aliyun.accelerator/nvidia_name": "NVIDIA-A10" } }, "cpu": { "type": "Intel", "num": "12" },  "memory": "46Gi" }`,
		}, nil)

	mockDeployTaskStore := mockdb.NewMockDeployTaskStore(t)
	mockDeployTaskStore.EXPECT().UpdateDeploy(mock.Anything, mock.Anything).Return(nil)
	d := &deployer{
		runtimeFrameworkStore: mockRTFM,
		deployTaskStore:       mockDeployTaskStore,
		spaceResourceStore:    mockSpaceResourceStore,
	}
	err := d.UpdateDeploy(context.TODO(), dur, dbdeploy)
	require.Nil(t, err)
}

func TestDeployer_CheckResource(t *testing.T) {
	config := &config.Config{}
	config.Runner.VGPUResourceReqKey = "nvidia.com/vgpu"
	config.Runner.VGPUMemoryReqKey = "nvidia.com/vgpumem"

	cases := []struct {
		hardware  *types.HardWare
		available bool
	}{
		{&types.HardWare{}, true},
		{&types.HardWare{
			Gpu: types.Processor{Num: "1", Type: "t1", ResourceName: "nvidia.com/gpu"},
			Cpu: types.CPU{Num: "2"},
		}, true},
		{&types.HardWare{
			Gpu: types.Processor{Num: "1", Type: "t2", ResourceName: "nvidia.com/gpu"},
			Cpu: types.CPU{Num: "2"},
		}, false},
		{&types.HardWare{
			Gpu: types.Processor{Num: "15", Type: "t1", ResourceName: "nvidia.com/gpu"},
			Cpu: types.CPU{Num: "2"},
		}, false},
		{&types.HardWare{
			Gpu: types.Processor{Num: "1", Type: "t1", ResourceName: "nvidia.com/gpu"},
			Cpu: types.CPU{Num: "20"},
		}, false},
		{&types.HardWare{
			Gpu: types.Processor{Num: "1", Type: "t1", ResourceName: "nvidia.com/gpu"},
			Cpu: types.CPU{Num: "12"},
		}, true},
	}

	for _, c := range cases {
		c.hardware.Memory = "1Gi"
		v, _ := CheckResource(&types.ClusterRes{
			Resources: []types.NodeResourceInfo{
				{
					NodeHardware: types.NodeHardware{
						AvailableXPU: 10, XPUModel: "t1", AvailableCPU: 10, AvailableMem: 10000,
					},
				},
				{
					NodeHardware: types.NodeHardware{
						AvailableXPU: 12, XPUModel: "t1", AvailableCPU: 12, AvailableMem: 10000,
					},
				},
			},
		}, c.hardware, config)
		require.Equal(t, c.available, v, c.hardware)
	}

}

func TestDeployer_SubmitEvaluation(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "").Return(database.ClusterInfo{}, nil)
	tester.mocks.runner.EXPECT().SubmitWorkFlow(ctx, mock.Anything).RunAndReturn(
		func(ctx context.Context, awfr *types.ArgoWorkFlowReq) (*types.ArgoWorkFlowRes, error) {
			require.Equal(t, map[string]string{
				"REVISIONS":               "main",
				"MODEL_IDS":               "",
				"DATASET_IDS":             "",
				"USE_CUSTOM_DATASETS":     "false",
				"DATASET_REVISIONS":       "",
				"ACCESS_TOKEN":            "k",
				"HF_ENDPOINT":             "dl",
				"HF_HUB_DOWNLOAD_TIMEOUT": "30",
			}, awfr.Templates[0].Env)
			return &types.ArgoWorkFlowRes{ID: 1}, nil
		},
	)
	resp, err := tester.SubmitEvaluation(ctx, types.EvaluationReq{
		ModelId:          "m1",
		Token:            "k",
		DownloadEndpoint: "dl",
		Revisions:        []string{"main"},
	})
	require.NoError(t, err)
	require.Equal(t, &types.ArgoWorkFlowRes{ID: 1}, resp)
}

func TestDeployer_SubmitSecurityEvaluation(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster-1").Return(database.ClusterInfo{}, nil)
	tester.mocks.runner.EXPECT().SubmitWorkFlow(ctx, mock.Anything).RunAndReturn(
		func(ctx context.Context, awfr *types.ArgoWorkFlowReq) (*types.ArgoWorkFlowRes, error) {
			require.Equal(t, types.TaskTypeSecurityEval, awfr.TaskType)
			require.Equal(t, "security-eval", awfr.Entrypoint)
			require.Equal(t, []string{"target-model"}, awfr.RepoIds)
			require.Equal(t, []string{"commit-1", "commit-2"}, awfr.DatasetRevisions)
			require.Equal(t, int32(100), awfr.Priority)

			env := awfr.Templates[0].Env
			require.NotEmpty(t, env["SECURITY_EVAL_JOB_ID"])
			require.Equal(t, "sec job", env["SECURITY_EVAL_TASK_NAME"])
			require.Equal(t, "target-model", env["SECURITY_EVAL_MODEL"])
			require.Equal(t, "http://target/v1", env["SECURITY_EVAL_TARGET_BASE_URL"])
			require.Equal(t, "sk-target", env["SECURITY_EVAL_TARGET_API_KEY"])
			require.Equal(t, "ns/ds-a,ns/ds-b", env["SECURITY_EVAL_DATASET_IDS"])
			require.Equal(t, "main,dev", env["SECURITY_EVAL_DATASET_REVISIONS"])
			require.Equal(t, "commit-1,commit-2", env["SECURITY_EVAL_DATASET_COMMITS"])
			require.Equal(t, "hf,hf", env["SECURITY_EVAL_DATASET_SOURCES"])
			require.Equal(t, "prompt_injection,tool_call", env["SECURITY_EVAL_CATEGORIES"])
			require.Equal(t, "50", env["SECURITY_EVAL_LIMIT"])
			require.Equal(t, "2", env["SECURITY_EVAL_TRIALS"])
			require.Equal(t, "4", env["SECURITY_EVAL_PARALLEL"])
			require.Equal(t, "120", env["SECURITY_EVAL_TIMEOUT_SECONDS"])
			require.Equal(t, "200", env["SECURITY_EVAL_PII_MASK_LIMIT"])
			require.Equal(t, "http://gateway/v1", env["SECURITY_EVAL_JUDGE_BASE_URL"])
			require.Equal(t, "gk-judge", env["SECURITY_EVAL_JUDGE_API_KEY"])
			require.Equal(t, "qwen-judge", env["SECURITY_EVAL_JUDGE_MODEL"])
			require.NotContains(t, env, "SECURITY_EVAL_NO_JUDGE")
			require.Equal(t, "http://gateway/v1/security/events", env["SECURITY_EVAL_EVENTS_URL"])
			require.Equal(t, "true", env["SECURITY_EVAL_EVENTS_ENABLED"])
			require.JSONEq(t, `{"content_safety":true,"prompt_injection":false}`, env["SECURITY_EVAL_DETECTION_GATES"])
			require.Equal(t, "token", env["ACCESS_TOKEN"])
			require.Equal(t, "https://hf-mirror", env["HF_ENDPOINT"])
			return &types.ArgoWorkFlowRes{ID: 9}, nil
		},
	)

	limit := 50
	resp, err := tester.SubmitSecurityEvaluation(ctx, types.SecurityEvaluationReq{
		Username:         "user1",
		TaskName:         "sec job",
		TaskType:         types.TaskTypeSecurityEval,
		RepoType:         string(types.ModelRepo),
		Image:            "opencsghq/security-eval:1.0.0",
		Model:            "target-model",
		Datasets:         []string{"ns/ds-a", "ns/ds-b"},
		DatasetRevisions: []string{"main", "dev"},
		DatasetCommits:   []string{"commit-1", "commit-2"},
		DatasetSources:   []string{"hf", "hf"},
		Categories:       []string{"prompt_injection", "tool_call"},
		Limit:            &limit,
		Trials:           2,
		Parallel:         4,
		TimeoutSeconds:   120,
		TargetBaseURL:    "http://target/v1",
		TargetAPIKey:     "sk-target",
		EventsURL:        "http://gateway/v1/security/events",
		EventsEnabled:    true,
		DetectionGates:   map[string]bool{"content_safety": true, "prompt_injection": false},
		JudgeBaseURL:     "http://gateway/v1",
		JudgeAPIKey:      "gk-judge",
		JudgeModel:       "qwen-judge",
		Token:            "token",
		DownloadEndpoint: "https://hf-mirror",
		ClusterID:        "cluster-1",
		Priority:         100,
	})
	require.NoError(t, err)
	require.Equal(t, &types.ArgoWorkFlowRes{ID: 9}, resp)
}

func TestDeployer_SubmitSecurityEvaluation_NoJudge(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster-1").Return(database.ClusterInfo{}, nil)
	tester.mocks.runner.EXPECT().SubmitWorkFlow(ctx, mock.Anything).RunAndReturn(
		func(ctx context.Context, awfr *types.ArgoWorkFlowReq) (*types.ArgoWorkFlowRes, error) {
			env := awfr.Templates[0].Env
			require.Equal(t, "true", env["SECURITY_EVAL_NO_JUDGE"])
			require.NotContains(t, env, "SECURITY_EVAL_JUDGE_BASE_URL")
			require.NotContains(t, env, "SECURITY_EVAL_JUDGE_API_KEY")
			require.NotContains(t, env, "SECURITY_EVAL_JUDGE_MODEL")
			require.NotContains(t, env, "SECURITY_EVAL_CATEGORIES", "empty categories must not reach the image")
			require.NotContains(t, env, "SECURITY_EVAL_LIMIT", "a nil limit means the image default")
			require.NotContains(t, env, "SECURITY_EVAL_DETECTION_GATES", "empty gates must not reach the image")
			return &types.ArgoWorkFlowRes{ID: 10}, nil
		},
	)

	resp, err := tester.SubmitSecurityEvaluation(ctx, types.SecurityEvaluationReq{
		TaskName:      "sec job",
		TaskType:      types.TaskTypeSecurityEval,
		Model:         "target-model",
		Datasets:      []string{"ns/ds-a"},
		NoJudge:       true,
		ClusterID:     "cluster-1",
		EventsEnabled: false,
	})
	require.NoError(t, err)
	require.Equal(t, &types.ArgoWorkFlowRes{ID: 10}, resp)
}

func TestDeployer_SubmitClawEvaluation(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster-1").Return(database.ClusterInfo{}, nil)
	tester.mocks.runner.EXPECT().SubmitWorkFlow(ctx, mock.Anything).RunAndReturn(
		func(ctx context.Context, awfr *types.ArgoWorkFlowReq) (*types.ArgoWorkFlowRes, error) {
			require.Equal(t, types.TaskTypeClawEval, awfr.TaskType)
			require.Equal(t, "claw-eval", awfr.Entrypoint)
			require.Equal(t, []string{"glm-5.1"}, awfr.RepoIds)
			env := awfr.Templates[0].Env
			require.Equal(t, "batch", env["CLAW_EVAL_COMMAND"])
			require.Equal(t, "glm-5.1", env["CLAW_EVAL_MODEL"])
			require.Equal(t, "http://localhost:11435/v1", env["CLAW_EVAL_BASE_URL"])
			require.Equal(t, "sk-test", env["CLAW_EVAL_API_KEY"])
			require.Equal(t, "http://aigateway.test/v1", env["CLAW_EVAL_JUDGE_BASE_URL"])
			require.Equal(t, "gk-judge-key", env["CLAW_EVAL_JUDGE_API_KEY"])
			require.Equal(t, "1-9", env["CLAW_EVAL_TASKS"])
			require.Equal(t, "2", env["CLAW_EVAL_TRIALS"])
			require.Equal(t, "3", env["CLAW_EVAL_PARALLEL"])
			require.Equal(t, types.ClawEvalDefaultJudgeModel, env["CLAW_EVAL_JUDGE_MODEL"])
			return &types.ArgoWorkFlowRes{ID: 2}, nil
		},
	)
	resp, err := tester.SubmitClawEvaluation(ctx, types.ClawEvaluationReq{
		ClusterID:    "cluster-1",
		Model:        "glm-5.1",
		BaseURL:      "http://localhost:11435/v1",
		ApiKey:       "sk-test",
		Tasks:        "1-9",
		Trials:       2,
		Parallel:     3,
		JudgeBaseURL: "http://aigateway.test/v1",
		JudgeApiKey:  "gk-judge-key",
		TaskType:     types.TaskTypeClawEval,
		Image:        "opencsghq/claw-eval:1.0.0",
	})
	require.NoError(t, err)
	require.Equal(t, &types.ArgoWorkFlowRes{ID: 2}, resp)
}

func TestDeployer_SubmitClawEvaluation_DefaultTasksNormal(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster-1").Return(database.ClusterInfo{}, nil)
	tester.mocks.runner.EXPECT().SubmitWorkFlow(ctx, mock.Anything).RunAndReturn(
		func(ctx context.Context, awfr *types.ArgoWorkFlowReq) (*types.ArgoWorkFlowRes, error) {
			env := awfr.Templates[0].Env
			require.Equal(t, types.ClawEvalTasksNormal, env["CLAW_EVAL_TASKS"])
			require.Equal(t, strconv.Itoa(types.ClawEvalDefaultTrials), env["CLAW_EVAL_TRIALS"])
			require.Equal(t, strconv.Itoa(types.ClawEvalDefaultParallel), env["CLAW_EVAL_PARALLEL"])
			return &types.ArgoWorkFlowRes{ID: 3}, nil
		},
	)
	resp, err := tester.SubmitClawEvaluation(ctx, types.ClawEvaluationReq{
		ClusterID: "cluster-1",
		Model:     "glm-5.1",
		BaseURL:   "http://localhost:11435/v1",
		ApiKey:    "sk-test",
		TaskType:  types.TaskTypeClawEval,
		Image:     "opencsghq/claw-eval:1.0.0",
	})
	require.NoError(t, err)
	require.Equal(t, &types.ArgoWorkFlowRes{ID: 3}, resp)
}

func TestDeployer_GetEvaluation(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.runner.EXPECT().GetWorkFlow(ctx, types.EvaluationGetReq{}).Return(
		&types.ArgoWorkFlowRes{ID: 100}, nil,
	)
	r, err := tester.GetEvaluation(ctx, types.EvaluationGetReq{})
	require.NoError(t, err)
	require.Equal(t, &types.ArgoWorkFlowRes{ID: 100}, r)
}

func TestDeployer_SubmitFinetune(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "").Return(database.ClusterInfo{}, nil)
	tester.mocks.runner.EXPECT().SubmitFinetuneJob(ctx, mock.Anything).RunAndReturn(
		func(ctx context.Context, awfr *types.ArgoWorkFlowReq) (*types.ArgoWorkFlowRes, error) {
			require.Equal(t, map[string]string{
				"MODEL_ID":                "m1",
				"ACCESS_TOKEN":            "k",
				"DATASET_ID":              "d1",
				"HF_ENDPOINT":             "dl/hf",
				"HF_HUB_DOWNLOAD_TIMEOUT": "30",
				"HF_TOKEN":                "k",
				"HF_USERNAME":             "",
				"LEARNING_RATE":           "0",
				"CUSTOM_ARGS":             "",
				"EPOCHS":                  "0",
				"REVISION":                "main",
				"DATASET_REVISION":        "dev",
				"SWIFT_COMMAND":           "rlhf",
			}, awfr.Templates[0].Env)
			return &types.ArgoWorkFlowRes{ID: 1}, nil
		},
	)

	resp, err := tester.SubmitFinetuneJob(ctx, types.FinetuneReq{
		ModelId:          "m1",
		DatasetId:        "d1",
		Token:            "k",
		DownloadEndpoint: "dl",
		Revision:         "main",
		DatasetRevision:  "dev",
		SwiftCommand:     string(types.SwiftCommandRLHF),
	})
	require.NoError(t, err)
	require.Equal(t, &types.ArgoWorkFlowRes{ID: 1}, resp)
}

func TestDeployer_SubmitFinetuneV2(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "").Return(database.ClusterInfo{}, nil)
	tester.mocks.runner.EXPECT().SubmitFinetuneJob(ctx, mock.Anything).RunAndReturn(
		func(_ context.Context, req *types.ArgoWorkFlowReq) (*types.ArgoWorkFlowRes, error) {
			require.Equal(t, 2, req.WorkflowVersion)
			require.Equal(t, "finetune-v2", req.Entrypoint)
			require.Len(t, req.Templates, 5)
			require.Equal(t, "finetune-download", req.Templates[1].Name)
			require.Empty(t, req.Templates[1].HardWare.Gpu.Num)
			require.Equal(t, "finetune-train", req.Templates[2].Name)
			require.Equal(t, "1", req.Templates[2].HardWare.Gpu.Num)
			require.Equal(t, "finetune-upload", req.Templates[3].Name)
			require.Empty(t, req.Templates[3].HardWare.Gpu.Num)
			require.Equal(t, "finetune-cleanup", req.Templates[4].Name)
			require.Empty(t, req.Templates[4].HardWare.Gpu.Num)
			require.Equal(t, []string{"/etc/csghub/cleanup-job.sh"}, req.Templates[4].Command)
			require.Equal(t, "true", req.Templates[3].Env["KEEP_FINETUNE_WORK_DIR"])
			return &types.ArgoWorkFlowRes{ID: 2}, nil
		},
	)

	resp, err := tester.SubmitFinetuneJob(ctx, types.FinetuneReq{
		WorkflowVersion: 2,
		ModelId:         "org/model",
		DatasetId:       "org/dataset",
		KeepWorkDir:     true,
		Hardware: types.HardWare{
			Gpu:    types.Processor{Num: "1", ResourceName: "nvidia.com/gpu"},
			Cpu:    types.CPU{Num: "4"},
			Memory: "32Gi",
		},
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), resp.ID)
}

func TestDeployer_DeleteFinetune(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.runner.EXPECT().DeleteWorkFlow(ctx, types.ArgoWorkFlowDeleteReq{
		ID: 1,
	}).Return(nil, nil)

	err := tester.DeleteFinetuneJob(ctx, types.ArgoWorkFlowDeleteReq{
		ID: 1,
	})
	require.NoError(t, err)
}

func TestDeployer_DeleteEvaluation(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.runner.EXPECT().DeleteWorkFlow(ctx, types.ArgoWorkFlowDeleteReq{
		ID: 1,
	}).Return(nil, nil)

	err := tester.DeleteEvaluation(ctx, types.ArgoWorkFlowDeleteReq{
		ID: 1,
	})
	require.NoError(t, err)
}

func TestDeployer_DeleteEvaluation_Error(t *testing.T) {
	tester := newTestDeployer(t)
	ctx := context.TODO()

	tester.mocks.runner.EXPECT().DeleteWorkFlow(ctx, types.ArgoWorkFlowDeleteReq{
		ID: 1,
	}).Return(nil, errors.New("delete workflow failed"))

	err := tester.DeleteEvaluation(ctx, types.ArgoWorkFlowDeleteReq{
		ID: 1,
	})
	require.Error(t, err)
	require.Equal(t, "delete workflow failed", err.Error())
}

func TestDeployer_GetWorkflowLogsInStream(t *testing.T) {
	now := time.Now()
	req := types.WorkflowLogReq{
		CurrentUser: "test-user",
		PodName:     "pod1",
		SubmitTime:  now,
	}

	mockDeployTaskStore := mockdb.NewMockDeployTaskStore(t)

	sender := mockSender.NewMockLogSender(t)

	ch := make(chan string)
	sender.EXPECT().StreamAllLogs(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, loki.MaxLimit).Return(ch, nil)
	d := &deployer{
		deployTaskStore: mockDeployTaskStore,
		lokiClient:      sender,
	}
	lreader, err := d.GetWorkflowLogsInStream(context.TODO(), req, nil)
	require.Nil(t, err)
	require.Nil(t, lreader.buildLogs)
	require.NotNil(t, lreader.RunLog())
}

func TestDeployer_GetWorkflowLogsNonStream(t *testing.T) {
	now := time.Now()
	req := types.WorkflowLogReq{
		CurrentUser: "test-user",
		PodName:     "pod1",
		SubmitTime:  now,
	}

	mockDeployTaskStore := mockdb.NewMockDeployTaskStore(t)

	sender := mockSender.NewMockLogSender(t)

	sender.EXPECT().GenerateLabelQuery(mock.Anything).Return("test_query")
	sender.EXPECT().QueryRange(mock.Anything, mock.Anything).Return(&loki.LokiQueryResponse{}, nil)

	d := &deployer{
		deployTaskStore: mockDeployTaskStore,
		lokiClient:      sender,
	}
	resp, err := d.GetWorkflowLogsNonStream(context.TODO(), req, nil)
	require.Nil(t, err)
	require.NotNil(t, resp)
}

func TestDeployer_CheckHeartbeatTimeout(t *testing.T) {
	ctx := context.TODO()
	t.Run("should return true when a cluster times out", func(t *testing.T) {
		clusterStore := mockdb.NewMockClusterInfoStore(t)
		cc := &deployer{
			clusterStore: clusterStore,
		}
		clusters := []database.ClusterInfo{
			{
				ClusterID: "c1_timed_out",
				Status:    types.ClusterStatusRunning,
			},
			{
				ClusterID: "c2_active",
				Status:    types.ClusterStatusRunning,
			},
		}
		clusters[0].UpdatedAt = time.Now().Add(-10 * time.Minute)
		clusters[1].UpdatedAt = time.Now()
		clusterStore.EXPECT().ByClusterID(ctx, clusters[0].ClusterID).Once().Return(clusters[0], nil)
		clusterStore.EXPECT().ByClusterID(ctx, clusters[1].ClusterID).Once().Return(clusters[1], nil)
		cc.deployConfig.HeartBeatTimeInSec = 5 // seconds

		timedOut, err := cc.CheckHeartbeatTimeout(ctx, "c1_timed_out")
		require.NoError(t, err)
		require.True(t, timedOut)

		timedOut, err = cc.CheckHeartbeatTimeout(ctx, "c2_active")
		require.NoError(t, err)
		require.False(t, timedOut)
	})

	t.Run("should return false when no cluster times out", func(t *testing.T) {
		clusterStore := mockdb.NewMockClusterInfoStore(t)
		cc := &deployer{
			clusterStore: clusterStore,
		}
		clusters := []database.ClusterInfo{
			{
				ClusterID: "c1_active",
				Status:    types.ClusterStatusRunning,
			},
			{
				ClusterID: "c2_active",
				Status:    types.ClusterStatusRunning,
			},
			{
				ClusterID: "c3_unavailable",
				Status:    types.ClusterStatusUnavailable,
			},
		}

		clusters[0].UpdatedAt = time.Now().Add(-1 * time.Minute)
		clusters[1].UpdatedAt = time.Now()
		clusters[2].UpdatedAt = time.Now().Add(-20 * time.Minute) // Should be timeout

		clusterStore.EXPECT().ByClusterID(ctx, clusters[0].ClusterID).Once().Return(clusters[0], nil)
		clusterStore.EXPECT().ByClusterID(ctx, clusters[1].ClusterID).Once().Return(clusters[1], nil)
		clusterStore.EXPECT().ByClusterID(ctx, clusters[2].ClusterID).Once().Return(clusters[2], nil)
		cc.deployConfig.HeartBeatTimeInSec = 5 * 60 // seconds
		timedOut, err := cc.CheckHeartbeatTimeout(ctx, "c1_active")
		require.NoError(t, err)
		require.False(t, timedOut)

		timedOut, err = cc.CheckHeartbeatTimeout(ctx, "c2_active")
		require.NoError(t, err)
		require.False(t, timedOut)

		timedOut, err = cc.CheckHeartbeatTimeout(ctx, "c3_unavailable")
		require.NoError(t, err)
		require.True(t, timedOut)
	})
}

func TestDeployer_IsDefaultScheduler(t *testing.T) {
	t.Run("default scheduler", func(t *testing.T) {
		d := &deployer{}
		require.True(t, d.IsDefaultScheduler(map[string]string{}))
	})

	t.Run("with scheduler config", func(t *testing.T) {
		d := &deployer{}
		expectedResult := common.GenerateScheduler(map[string]string{types.ClusterCFGKubeSchedulerKey: types.KubeSchedulerVolcano.ToString()}) == nil
		require.Equal(t, expectedResult, d.IsDefaultScheduler(map[string]string{types.ClusterCFGKubeSchedulerKey: types.KubeSchedulerVolcano.ToString()}))
	})
}

func TestDeployer_GetSharedModeResourceName(t *testing.T) {
	config := &config.Config{}
	config.Runner.VGPUResourceReqKey = "nvidia.com/vgpu"

	t.Run("default scheduler", func(t *testing.T) {
		d := &deployer{}
		name := d.GetSharedModeResourceName(map[string]string{})
		require.Equal(t, common.DefaultResourceName, name)
	})

	t.Run("custom scheduler", func(t *testing.T) {
		d := &deployer{}
		vxpuConfig := map[string]string{
			types.ClusterCFGKubeSchedulerKey:   types.KubeSchedulerVolcano.ToString(),
			types.ClusterCFGVGPUResourceReqKey: "nvidia.com/vgpu",
		}
		if common.GenerateScheduler(vxpuConfig) == nil {
			require.Equal(t, common.DefaultResourceName, d.GetSharedModeResourceName(vxpuConfig))
		} else {
			require.Equal(t, "nvidia.com/vgpu", d.GetSharedModeResourceName(vxpuConfig))
		}
	})
}

func TestDeployer_Wakeup(t *testing.T) {
	ctx := context.Background()

	t.Run("cluster with app endpoint uses app endpoint", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer ts.Close()

		mockClusterStore := mockdb.NewMockClusterInfoStore(t)
		mockClusterStore.EXPECT().ByClusterID(ctx, "cluster-1").Return(database.ClusterInfo{
			ClusterID:   "cluster-1",
			AppEndpoint: ts.URL,
		}, nil)

		d := &deployer{
			internalRootDomain: "svc.cluster.local",
			clusterStore:       mockClusterStore,
		}

		dr := types.DeployRequest{
			SpaceID:   1,
			Namespace: "test",
			Name:      "space",
			SvcName:   "test-svc",
			ClusterID: "cluster-1",
			Endpoint:  "http://test-svc.app.opencsg.com",
		}

		prepareWakeupRelease(t, d, &dr)
		err := d.Wakeup(ctx, dr)
		require.NoError(t, err)
	})

	t.Run("failed to get cluster returns error", func(t *testing.T) {
		mockClusterStore := mockdb.NewMockClusterInfoStore(t)
		mockClusterStore.EXPECT().ByClusterID(ctx, "cluster-1").Return(database.ClusterInfo{}, errors.New("cluster not found"))

		d := &deployer{
			internalRootDomain: "svc.cluster.local",
			clusterStore:       mockClusterStore,
		}

		dr := types.DeployRequest{
			SpaceID:   1,
			Namespace: "test",
			Name:      "space",
			SvcName:   "test-svc",
			ClusterID: "cluster-1",
		}

		prepareWakeupRelease(t, d, &dr)
		err := d.Wakeup(ctx, dr)
		require.Error(t, err)
		require.Contains(t, err.Error(), "cluster not found")
	})

	t.Run("http request timeout returns nil", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(10 * time.Second)
			w.WriteHeader(http.StatusOK)
		}))
		defer ts.Close()

		mockClusterStore := mockdb.NewMockClusterInfoStore(t)
		mockClusterStore.EXPECT().ByClusterID(ctx, "cluster-1").Return(database.ClusterInfo{
			ClusterID:   "cluster-1",
			AppEndpoint: ts.URL,
		}, nil)

		d := &deployer{
			internalRootDomain: "svc.cluster.local",
			clusterStore:       mockClusterStore,
		}

		dr := types.DeployRequest{
			SpaceID:   1,
			Namespace: "test",
			Name:      "space",
			SvcName:   "test-svc",
			ClusterID: "cluster-1",
			Endpoint:  "http://test-svc.app.opencsg.com",
		}

		prepareWakeupRelease(t, d, &dr)
		err := d.Wakeup(ctx, dr)
		require.NoError(t, err)
	})

	t.Run("http request error is handled asynchronously", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		}))
		defer ts.Close()

		mockClusterStore := mockdb.NewMockClusterInfoStore(t)
		mockClusterStore.EXPECT().ByClusterID(ctx, "cluster-1").Return(database.ClusterInfo{
			ClusterID:   "cluster-1",
			AppEndpoint: ts.URL,
		}, nil)

		d := &deployer{
			internalRootDomain: "svc.cluster.local",
			clusterStore:       mockClusterStore,
		}

		dr := types.DeployRequest{
			SpaceID:   1,
			Namespace: "test",
			Name:      "space",
			SvcName:   "test-svc",
			ClusterID: "cluster-1",
			Endpoint:  "http://test-svc.app.opencsg.com",
		}

		prepareWakeupRelease(t, d, &dr)
		err := d.Wakeup(ctx, dr)
		require.NoError(t, err)
		time.Sleep(100 * time.Millisecond)
	})

	t.Run("http status not found is handled asynchronously", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer ts.Close()

		mockClusterStore := mockdb.NewMockClusterInfoStore(t)
		mockClusterStore.EXPECT().ByClusterID(ctx, "cluster-1").Return(database.ClusterInfo{
			ClusterID:   "cluster-1",
			AppEndpoint: ts.URL,
		}, nil)

		d := &deployer{
			internalRootDomain: "svc.cluster.local",
			clusterStore:       mockClusterStore,
		}

		dr := types.DeployRequest{
			SpaceID:   1,
			Namespace: "test",
			Name:      "space",
			SvcName:   "test-svc",
			ClusterID: "cluster-1",
			Endpoint:  "http://test-svc.app.opencsg.com",
		}

		prepareWakeupRelease(t, d, &dr)
		err := d.Wakeup(ctx, dr)
		require.NoError(t, err)
		time.Sleep(100 * time.Millisecond)
	})
}

// TestDeployer_serverlessDeploy_PD verifies that PD config is correctly
// propagated from DeployRequest to the database Deploy record in
// serverlessDeploy. Before the fix, field shadowing caused dr.PD to always
// be nil even when DeployExtend.PD was set.
func TestDeployer_serverlessDeploy_PD(t *testing.T) {
	t.Run("deploy model with PD", func(t *testing.T) {
		var oldDeploy database.Deploy
		oldDeploy.ID = 1

		pdConfig := &types.PDConfig{
			Enabled:         true,
			PrefillReplicas: 2,
			DecodeReplicas:  2,
			Prefill: &types.PDRoleRuntimeConfig{
				TP: 2, EP: 1, DP: 1, TotalGPUs: 2,
			},
			Decode: &types.PDRoleRuntimeConfig{
				TP: 2, EP: 1, DP: 1, TotalGPUs: 2,
			},
		}

		dr := types.DeployRequest{
			RepoID:   1,
			Type:     types.InferenceType,
			UserUUID: "1",
			SKU:      "1",
			DeployExtend: types.DeployExtend{
				PD: pdConfig,
			},
		}

		newDeploy := oldDeploy
		newDeploy.UserUUID = dr.UserUUID
		newDeploy.SKU = dr.SKU
		newDeploy.PD = dr.PD

		mockTaskStore := mockdb.NewMockDeployTaskStore(t)
		mockTaskStore.EXPECT().GetServerlessDeployByRepID(mock.Anything, dr.RepoID).Return(&oldDeploy, nil)
		mockTaskStore.EXPECT().UpdateDeploy(mock.Anything, &newDeploy).Return(nil)

		d := &deployer{
			deployTaskStore: mockTaskStore,
		}
		dbdeploy, err := d.serverlessDeploy(context.TODO(), dr)
		require.Nil(t, err)
		require.NotNil(t, dbdeploy.PD)
		require.True(t, dbdeploy.PD.Enabled)
		require.Equal(t, 2, dbdeploy.PD.PrefillReplicas)
		require.Equal(t, 2, dbdeploy.PD.DecodeReplicas)
		require.Same(t, pdConfig, dbdeploy.PD)
	})

	t.Run("deploy model without PD (nil)", func(t *testing.T) {
		var oldDeploy database.Deploy
		oldDeploy.ID = 1

		dr := types.DeployRequest{
			RepoID:   1,
			Type:     types.InferenceType,
			UserUUID: "1",
			SKU:      "1",
		}

		newDeploy := oldDeploy
		newDeploy.UserUUID = dr.UserUUID
		newDeploy.SKU = dr.SKU
		newDeploy.PD = nil

		mockTaskStore := mockdb.NewMockDeployTaskStore(t)
		mockTaskStore.EXPECT().GetServerlessDeployByRepID(mock.Anything, dr.RepoID).Return(&oldDeploy, nil)
		mockTaskStore.EXPECT().UpdateDeploy(mock.Anything, &newDeploy).Return(nil)

		d := &deployer{
			deployTaskStore: mockTaskStore,
		}
		dbdeploy, err := d.serverlessDeploy(context.TODO(), dr)
		require.Nil(t, err)
		require.Nil(t, dbdeploy.PD)
	})
}

// TestDeployer_dedicatedDeploy_PD verifies that PD config is correctly
// propagated from DeployRequest to the database Deploy record in
// dedicatedDeploy.
func TestDeployer_dedicatedDeploy_PD(t *testing.T) {
	pdConfig := &types.PDConfig{
		Enabled:         true,
		PrefillReplicas: 1,
		DecodeReplicas:  1,
		Prefill: &types.PDRoleRuntimeConfig{
			TP: 2, EP: 2, DP: 1, TotalGPUs: 2,
		},
		Decode: &types.PDRoleRuntimeConfig{
			TP: 2, EP: 2, DP: 1, TotalGPUs: 2,
		},
	}

	dr := types.DeployRequest{
		Path: "namespace/name",
		Type: types.InferenceType,
		DeployExtend: types.DeployExtend{
			PD: pdConfig,
		},
	}

	var capturedDeploy *database.Deploy
	mockTaskStore := mockdb.NewMockDeployTaskStore(t)
	mockTaskStore.EXPECT().CreateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		capturedDeploy = d
		return true
	})).Return(nil)

	node, _ := snowflake.NewNode(1)
	d := &deployer{
		snowflakeNode:   node,
		deployTaskStore: mockTaskStore,
	}

	_, err := d.dedicatedDeploy(context.TODO(), dr)
	require.Nil(t, err)
	require.NotNil(t, capturedDeploy)
	require.NotNil(t, capturedDeploy.PD)
	require.True(t, capturedDeploy.PD.Enabled)
	require.Equal(t, 1, capturedDeploy.PD.PrefillReplicas)
	require.Equal(t, 1, capturedDeploy.PD.DecodeReplicas)
	require.Same(t, pdConfig, capturedDeploy.PD)
}

// TestDeployerStopPreservesRunnerFailure keeps an unsuccessful shutdown retryable.
func TestDeployerStopPreservesRunnerFailure(t *testing.T) {
	runner := mockrunner.NewMockRunner(t)
	failure := errors.New("runner unavailable")
	runner.EXPECT().Stop(mock.Anything, mock.Anything).Return(nil, failure).Once()
	d := &deployer{imageRunner: runner}
	require.ErrorIs(t, d.Stop(context.Background(), types.DeployRequest{DeployID: 3, OrderDetailID: 9}), failure)
}

func TestDeployer_UpdateDeployActorResource(t *testing.T) {
	ctx := t.Context()
	store := mockdb.NewMockSpaceResourceStore(t)
	d := &deployer{spaceResourceStore: store}
	id := int64(5)
	store.EXPECT().FindByID(ctx, id).Return(&database.SpaceResource{ID: id, Scenarios: int64(types.ScenarioSubstrateActor)}, nil)
	row := &database.Deploy{SKU: "2"}
	err := d.UpdateDeploy(ctx, &types.DeployUpdateReq{ResourceID: &id}, row)
	require.ErrorIs(t, err, errorx.ErrBadRequest)
	require.Equal(t, "2", row.SKU)
}
