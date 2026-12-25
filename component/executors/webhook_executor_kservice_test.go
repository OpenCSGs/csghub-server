package executors

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func NewTestKServiceExecutor(config *config.Config, dts database.DeployTaskStore) KServiceExecutor {
	executor := &kserviceExecutorImpl{
		cfg:             config,
		deployTaskStore: dts,
	}
	return executor
}

func TestWebHookExecutorKService_ProcessEvent(t *testing.T) {
	ctx := context.TODO()

	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svcn",
		Status:      common.Deploying,
		Message:     "msg",
		Reason:      "test",
		ClusterNode: "node1",
		Instances: []types.Instance{
			{
				Name:   "instance1",
				Status: "running",
			},
		},
	}

	dts := mockdb.NewMockDeployTaskStore(t)
	dts.EXPECT().GetLastTaskByType(ctx, mock.Anything, mock.Anything).Return(&database.DeployTask{
		ID: int64(1),
	}, nil)

	dts.EXPECT().GetDeployTask(ctx, mock.Anything).Return(&database.DeployTask{
		ID: int64(1),
	}, nil)
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:      int64(1),
		SvcName: event.ServiceName,
	}, nil)

	// oldStatus is common.Pending: the mocked deploy record carries no status.
	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.ID == int64(1) &&
			d.Status == event.Status &&
			d.SvcName == event.ServiceName &&
			d.Message == event.Message &&
			d.Reason == event.Reason &&
			d.ClusterNode == event.ClusterNode &&
			!d.StatusUpdateAt.IsZero()
	}), common.Pending).Return(true, nil)

	exec := NewTestKServiceExecutor(cfg, dts)

	err = exec.updateDeployStatus(ctx, event)
	require.Nil(t, err)
}

func TestKServiceExecutor_updateDeployStatus_success(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Deploying,
		Message:     "deploying",
		Reason:      "triggered",
		TaskID:      100,
		Endpoint:    "http://svc-test.example.com",
		QueueName:   "queue-1",
		ClusterNode: "node1",
		Instances: []types.Instance{
			{Name: "inst1", Status: "running"},
		},
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:          int64(1),
		SvcName:     event.ServiceName,
		Status:      common.Deploying,
		ClusterNode: "",
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.ID == int64(1) &&
			d.Status == event.Status &&
			d.Message == event.Message &&
			d.Reason == event.Reason &&
			d.Endpoint == event.Endpoint &&
			d.QueueName == event.QueueName &&
			len(d.Instances) == 1 &&
			d.Instances[0].Name == "inst1" &&
			!d.StatusUpdateAt.IsZero()
	}), common.Deploying).Return(true, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

func TestKServiceExecutor_updateDeployStatus_skipWhenLastTaskDiffers(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Running,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	// Last task has a different ID, so update should be skipped
	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(999),
	}, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

func TestKServiceExecutor_updateDeployStatus_skipWhenDeployStoppedAndEventFailed(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.DeployFailed,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	// Deploy is already stopped, event says DeployFailed -> should be skipped
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:      int64(1),
		Status:  common.Stopped,
		SvcName: event.ServiceName,
	}, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

func TestKServiceExecutor_updateDeployStatus_skipWhenDeployDeleted(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Running,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	// Deploy is deleted -> should be skipped
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:      int64(1),
		Status:  common.Deleted,
		SvcName: event.ServiceName,
	}, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

func TestKServiceExecutor_updateDeployStatus_skipWhenNoDeployFound(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-nonexistent",
		Status:      common.Running,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	// No deploy found by svc name (sql.ErrNoRows)
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(nil, sql.ErrNoRows)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

func TestKServiceExecutor_updateDeployStatus_clearInstancesOnStopped(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Stopped,
		TaskID:      100,
		Instances: []types.Instance{
			{Name: "inst1", Status: "running"},
		},
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:      int64(1),
		Status:  common.Running,
		SvcName: event.ServiceName,
		Instances: []types.Instance{
			{Name: "old-inst", Status: "running"},
		},
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.ID == int64(1) &&
			d.Status == common.Stopped &&
			len(d.Instances) == 0 // instances should be cleared on Stopped
	}), common.Running).Return(true, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

func TestKServiceExecutor_updateDeployStatus_updateEndpointAndQueueName(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Deploying,
		TaskID:      100,
		Endpoint:    "http://new-endpoint.example.com",
		QueueName:   "new-queue",
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:      int64(1),
		Status:  common.Deploying,
		SvcName: event.ServiceName,
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.ID == int64(1) &&
			d.Endpoint == "http://new-endpoint.example.com" &&
			d.QueueName == "new-queue"
	}), common.Deploying).Return(true, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

func TestKServiceExecutor_updateDeployStatus_getDeployTaskError(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Running,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(nil, errors.New("db error"))

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to get deploy task by task id")
}

func TestKServiceExecutor_updateDeployStatus_getLastTaskError(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Running,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(nil, errors.New("db error"))

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to get last deploy task")
}

func TestKServiceExecutor_updateDeployStatus_getDeployBySvcNameError(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Running,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	// Return a non-sql.ErrNoRows error
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(nil, errors.New("db error"))

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to get deploy by service name")
}

func TestKServiceExecutor_updateDeployStatus_updateDeployError(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Running,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:      int64(1),
		Status:  common.Deploying,
		SvcName: event.ServiceName,
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.Anything, common.Deploying).Return(false, errors.New("update error"))

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to update deploy")
}

func TestKServiceExecutor_updateDeployStatus_triggerHandleDeployRunning(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Running,
		TaskID:      100,
	}

	mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)
	var wg sync.WaitGroup
	wg.Add(1)
	mockNotificationRpc.EXPECT().Send(mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, req *types.MessageRequest) error {
		defer wg.Done()
		return nil
	})

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:         int64(1),
		Status:     common.Deploying, // old status is Deploying, event status is Running -> should trigger
		SvcName:    event.ServiceName,
		UserID:     10,
		User:       &database.User{ID: 10, UUID: "user1"},
		UserUUID:   "user1",
		DeployName: "deploy1",
		Type:       types.InferenceType,
		GitPath:    "ns/n",
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.Anything, common.Deploying).Return(true, nil)

	// handleDeployRunning runs in a goroutine and calls GetDeployByIDWithRelations
	// to build the upstream sync payload. The deploy has no Repository, so
	// BuildDeployUpstreamInfoWithDeploy returns nil and no publish call is made.
	var goroutineDone sync.WaitGroup
	goroutineDone.Add(1)
	dts.EXPECT().GetDeployByIDWithRelations(mock.Anything, int64(1)).Return(&database.Deploy{
		ID:      int64(1),
		SvcName: event.ServiceName,
		Type:    types.InferenceType,
	}, nil).Run(func(ctx context.Context, id int64) {
		goroutineDone.Done()
	})

	executor := &kserviceExecutorImpl{
		cfg:                   cfg,
		deployTaskStore:       dts,
		notificationSvcClient: mockNotificationRpc,
	}

	err = executor.updateDeployStatus(ctx, event)
	require.NoError(t, err)
	// Wait for the notification goroutine to complete
	wg.Wait()
	// Wait for the handleDeployRunning goroutine to finish the GetDeployByIDWithRelations call
	goroutineDone.Wait()
}

func TestKServiceExecutor_updateDeployStatus_triggerHandleDeployRunningOnSleeping(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Sleeping,
		TaskID:      100,
	}

	mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)
	var wg sync.WaitGroup
	wg.Add(1)
	mockNotificationRpc.EXPECT().Send(mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, req *types.MessageRequest) error {
		defer wg.Done()
		return nil
	})

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:         int64(1),
		Status:     common.Deploying, // old status is Deploying, event status is Sleeping -> should trigger
		SvcName:    event.ServiceName,
		UserID:     10,
		User:       &database.User{ID: 10, UUID: "user1"},
		UserUUID:   "user1",
		DeployName: "deploy1",
		Type:       types.InferenceType,
		GitPath:    "ns/n",
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.Anything, common.Deploying).Return(true, nil)

	orchestratorStore := mockdb.NewMockAgentOrchestratorStore(t)
	orchestratorStore.EXPECT().RecordAllocationSuspended(mock.Anything, types.AgentAllocationRuntime{DeployID: 1}).Return(nil)

	// handleDeployRunning runs in a goroutine and calls GetDeployByIDWithRelations
	var goroutineDone sync.WaitGroup
	goroutineDone.Add(1)
	dts.EXPECT().GetDeployByIDWithRelations(mock.Anything, int64(1)).Return(&database.Deploy{
		ID:      int64(1),
		SvcName: event.ServiceName,
		Type:    types.InferenceType,
	}, nil).Run(func(ctx context.Context, id int64) {
		goroutineDone.Done()
	})

	executor := &kserviceExecutorImpl{
		cfg:                   cfg,
		deployTaskStore:       dts,
		orchestratorStore:     orchestratorStore,
		notificationSvcClient: mockNotificationRpc,
	}

	err = executor.updateDeployStatus(ctx, event)
	require.NoError(t, err)
	wg.Wait()
	goroutineDone.Wait()
}

func TestKServiceExecutor_updateDeployStatus_noHandleDeployRunningWhenAlreadySleeping(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Sleeping,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	// Deploy is already Sleeping, event is also Sleeping -> should NOT trigger handleDeployRunning
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:      int64(1),
		Status:  common.Sleeping, // already sleeping
		SvcName: event.ServiceName,
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.Anything, common.Sleeping).Return(true, nil)

	orchestratorStore := mockdb.NewMockAgentOrchestratorStore(t)
	orchestratorStore.EXPECT().RecordAllocationSuspended(mock.Anything, types.AgentAllocationRuntime{DeployID: 1}).Return(nil)

	exec := &kserviceExecutorImpl{cfg: cfg, deployTaskStore: dts, orchestratorStore: orchestratorStore}
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

func TestKServiceExecutor_updateDeployStatus_noHandleDeployRunningWhenAlreadyRunning(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Running,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	// Deploy is already Running, event is also Running -> should NOT trigger handleDeployRunning
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:      int64(1),
		Status:  common.Running, // already running
		SvcName: event.ServiceName,
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.Anything, common.Running).Return(true, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

func TestKServiceExecutor_updateDeployStatus_appendClusterNode(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Deploying,
		TaskID:      100,
		ClusterNode: "node2",
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:          int64(1),
		Status:      common.Deploying,
		SvcName:     event.ServiceName,
		Type:        types.InferenceType,
		ClusterNode: "node1",
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.ID == int64(1) &&
			d.ClusterNode != "" &&
			containsClusterNode(d.ClusterNode, "node1") &&
			containsClusterNode(d.ClusterNode, "node2")
	}), common.Deploying).Return(true, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

func TestKServiceExecutor_updateDeployStatus_skipDuplicateClusterNode(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Deploying,
		TaskID:      100,
		ClusterNode: "node1",
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:          int64(1),
		Status:      common.Deploying,
		SvcName:     event.ServiceName,
		Type:        types.InferenceType,
		ClusterNode: "node1",
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.ID == int64(1) && d.ClusterNode == "node1"
	}), common.Deploying).Return(true, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

// Non-inference deploy types overwrite the ClusterNode instead of appending.
func TestKServiceExecutor_updateDeployStatus_overwriteClusterNodeForNonInference(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Deploying,
		TaskID:      100,
		ClusterNode: "node2",
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:          int64(1),
		Status:      common.Deploying,
		SvcName:     event.ServiceName,
		Type:        types.SpaceType,
		ClusterNode: "node1",
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.ID == int64(1) && d.ClusterNode == "node2"
	}), common.Deploying).Return(true, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

func TestKServiceExecutor_updateDeployStatus_emptyClusterNodeNotAppended(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Deploying,
		TaskID:      100,
		ClusterNode: "",
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:          int64(1),
		Status:      common.Deploying,
		SvcName:     event.ServiceName,
		ClusterNode: "node1",
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.ID == int64(1) && d.ClusterNode == "node1"
	}), common.Deploying).Return(true, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
}

// containsClusterNode checks if a node exists in a comma-separated cluster_node string
func containsClusterNode(clusterNode string, node string) bool {
	for _, n := range strings.Split(clusterNode, ",") {
		if n == node {
			return true
		}
	}
	return false
}

func TestKServiceExecutor_sendNotification(t *testing.T) {
	t.Run("resolves active org member trigger user via userStore and verifies membership", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:         1,
			UserID:     42,
			UserUUID:   "org-ns-uuid",
			DeployName: "deploy1",
			Type:       types.SpaceType,
			GitPath:    "org/space1",
			Status:     common.Running,
		}
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByID(mock.Anything, int64(42)).Return(database.User{
			ID:   42,
			UUID: "trigger-user-uuid",
		}, nil).Once()
		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNamespaceStore.EXPECT().FindByUUID(mock.Anything, "org-ns-uuid").Return(database.Namespace{
			ID:            20,
			UUID:          "org-ns-uuid",
			NamespaceType: database.OrgNamespace,
		}, nil).Once()
		mockOrgStore := mockdb.NewMockOrgStore(t)
		mockOrgStore.EXPECT().FindByNamespaceID(mock.Anything, int64(20)).Return(&database.Organization{
			ID:          200,
			NamespaceID: 20,
		}, nil).Once()
		mockMemberStore := mockdb.NewMockMemberStore(t)
		mockMemberStore.EXPECT().IsActiveMemberByUserUUID(mock.Anything, int64(200), "trigger-user-uuid").Return(true, nil).Once()

		mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)
		var wg sync.WaitGroup
		wg.Add(1)
		mockNotificationRpc.EXPECT().Send(mock.Anything, mock.MatchedBy(func(req *types.MessageRequest) bool {
			defer wg.Done()
			if req.Scenario != types.MessageScenarioDeployment {
				return false
			}
			var msg types.NotificationMessage
			if err := json.Unmarshal([]byte(req.Parameters), &msg); err != nil {
				return false
			}
			return msg.MsgUUID != "" &&
				len(msg.UserUUIDs) == 1 &&
				msg.UserUUIDs[0] == "trigger-user-uuid" &&
				msg.NotificationType == types.NotificationDeploymentManagement &&
				msg.ClickActionURL == fmt.Sprintf("/spaces/%s", deploy.GitPath) &&
				msg.Template == string(types.MessageScenarioDeployment)
		})).Return(nil).Once()

		cfg := &config.Config{}
		cfg.Notification.NotificationRetryCount = 0 // verify zero retry count still sends once
		d := &kserviceExecutorImpl{
			cfg:                   cfg,
			namespaceStore:        mockNamespaceStore,
			userStore:             mockUserStore,
			orgStore:              mockOrgStore,
			memberStore:           mockMemberStore,
			notificationSvcClient: mockNotificationRpc,
		}
		err := d.sendNotification(context.TODO(), deploy)
		require.NoError(t, err)
		wg.Wait()
	})

	t.Run("skips deploy notification when trigger user left organization, is frozen, banned, or soft-deleted", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByID(mock.Anything, int64(42)).Return(database.User{
			ID:   42,
			UUID: "ex-member-uuid",
		}, nil).Once()
		mockUserStore.EXPECT().FindByID(mock.Anything, int64(43)).Return(database.User{
			ID:          43,
			UUID:        "frozen-user-uuid",
			LoginFrozen: true,
		}, nil).Once()
		mockUserStore.EXPECT().FindByID(mock.Anything, int64(44)).Return(database.User{
			ID:            44,
			UUID:          "banned-user-uuid",
			AccountStatus: types.AccountStatusBanned,
		}, nil).Once()
		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNamespaceStore.EXPECT().FindByUUID(mock.Anything, "org-ns-uuid").Return(database.Namespace{
			ID:            20,
			UUID:          "org-ns-uuid",
			NamespaceType: database.OrgNamespace,
		}, nil).Once()
		mockOrgStore := mockdb.NewMockOrgStore(t)
		mockOrgStore.EXPECT().FindByNamespaceID(mock.Anything, int64(20)).Return(&database.Organization{
			ID:          200,
			NamespaceID: 20,
		}, nil).Once()
		mockMemberStore := mockdb.NewMockMemberStore(t)
		mockMemberStore.EXPECT().IsActiveMemberByUserUUID(mock.Anything, int64(200), "ex-member-uuid").Return(false, nil).Once()

		mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)
		cfg := &config.Config{}
		cfg.Notification.NotificationRetryCount = 1
		d := &kserviceExecutorImpl{
			cfg:                   cfg,
			namespaceStore:        mockNamespaceStore,
			userStore:             mockUserStore,
			orgStore:              mockOrgStore,
			memberStore:           mockMemberStore,
			notificationSvcClient: mockNotificationRpc,
		}

		require.NoError(t, d.sendNotification(context.TODO(), &database.Deploy{
			ID:       10,
			UserID:   42,
			UserUUID: "org-ns-uuid",
			Type:     types.InferenceType,
		}))
		require.NoError(t, d.sendNotification(context.TODO(), &database.Deploy{
			ID:       11,
			UserID:   43,
			UserUUID: "personal-ns-uuid",
			Type:     types.InferenceType,
		}))
		require.NoError(t, d.sendNotification(context.TODO(), &database.Deploy{
			ID:       12,
			UserID:   44,
			UserUUID: "personal-ns-uuid",
			Type:     types.InferenceType,
		}))
		require.NoError(t, d.sendNotification(context.TODO(), &database.Deploy{
			ID:     13,
			UserID: 45,
			User: &database.User{
				ID:        45,
				UUID:      "deleted-preloaded-uuid",
				DeletedAt: time.Now(),
			},
			UserUUID: "personal-ns-uuid",
			Type:     types.InferenceType,
		}))
		mockNotificationRpc.AssertNotCalled(t, "Send", mock.Anything, mock.Anything)
	})

	t.Run("skips sending without broadcast when trigger user is missing or deleted", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByID(mock.Anything, int64(99)).Return(database.User{}, sql.ErrNoRows).Once()
		mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)

		cfg := &config.Config{}
		cfg.Notification.NotificationRetryCount = 1
		d := &kserviceExecutorImpl{
			cfg:                   cfg,
			userStore:             mockUserStore,
			notificationSvcClient: mockNotificationRpc,
		}
		require.NoError(t, d.sendNotification(context.TODO(), &database.Deploy{
			ID:       2,
			UserID:   99,
			UserUUID: "org-ns-uuid",
			Type:     types.InferenceType,
		}))
		require.NoError(t, d.sendNotification(context.TODO(), &database.Deploy{
			ID:       3,
			UserID:   0,
			UserUUID: "org-ns-uuid",
			Type:     types.InferenceType,
		}))
		mockNotificationRpc.AssertNotCalled(t, "Send", mock.Anything, mock.Anything)
	})

	t.Run("returns error when user lookup fails", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByID(mock.Anything, int64(43)).Return(database.User{}, errors.New("db error")).Once()
		mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)

		cfg := &config.Config{}
		cfg.Notification.NotificationRetryCount = 1
		d := &kserviceExecutorImpl{
			cfg:                   cfg,
			userStore:             mockUserStore,
			notificationSvcClient: mockNotificationRpc,
		}
		err := d.sendNotification(context.TODO(), &database.Deploy{
			ID:       4,
			UserID:   43,
			UserUUID: "org-ns-uuid",
		})
		require.Error(t, err)
		mockNotificationRpc.AssertNotCalled(t, "Send", mock.Anything, mock.Anything)
	})

	t.Run("preserves identical MsgUUID across retry attempts", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:         5,
			UserID:     44,
			User:       &database.User{ID: 44, UUID: "trigger-retry-uuid"},
			UserUUID:   "personal-ns-uuid",
			DeployName: "deploy-retry",
			Type:       types.InferenceType,
			GitPath:    "user/model",
		}
		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNamespaceStore.EXPECT().FindByUUID(mock.Anything, "personal-ns-uuid").Return(database.Namespace{
			ID:            30,
			UUID:          "personal-ns-uuid",
			NamespaceType: database.UserNamespace,
		}, nil).Once()

		var seenMsgUUIDs []string
		matchMsg := func(req *types.MessageRequest) bool {
			var msg types.NotificationMessage
			if err := json.Unmarshal([]byte(req.Parameters), &msg); err != nil || msg.MsgUUID == "" {
				return false
			}
			return len(msg.UserUUIDs) == 1 && msg.UserUUIDs[0] == "trigger-retry-uuid"
		}
		recordMsgUUID := func(_ context.Context, req *types.MessageRequest) {
			var msg types.NotificationMessage
			require.NoError(t, json.Unmarshal([]byte(req.Parameters), &msg))
			seenMsgUUIDs = append(seenMsgUUIDs, msg.MsgUUID)
		}
		mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)
		mockNotificationRpc.EXPECT().Send(mock.Anything, mock.MatchedBy(matchMsg)).Run(recordMsgUUID).Return(errors.New("transient")).Once()
		mockNotificationRpc.EXPECT().Send(mock.Anything, mock.MatchedBy(matchMsg)).Run(recordMsgUUID).Return(nil).Once()

		cfg := &config.Config{}
		cfg.Notification.NotificationRetryCount = 2
		d := &kserviceExecutorImpl{
			cfg:                   cfg,
			namespaceStore:        mockNamespaceStore,
			notificationSvcClient: mockNotificationRpc,
		}
		require.NoError(t, d.sendNotification(context.Background(), deploy))
		require.Len(t, seenMsgUUIDs, 2)
		require.Equal(t, seenMsgUUIDs[0], seenMsgUUIDs[1])
	})

	t.Run("preserves notification for legacy personal sandbox when deploy UserUUID stores user UUID and U!=N", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:             6,
			UserID:         50,
			UserUUID:       "sandbox-user-uuid",
			OwnerNamespace: "",
			DeployName:     "sandbox-1",
			Type:           types.SandboxType,
			Status:         common.Running,
		}
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByID(mock.Anything, int64(50)).Return(database.User{
			ID:       50,
			UUID:     "sandbox-user-uuid",
			Username: "alice",
		}, nil).Once()
		// Strict mock: must not query namespaceStore with trigger user UUID.
		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)
		mockNotificationRpc.EXPECT().Send(mock.Anything, mock.MatchedBy(func(req *types.MessageRequest) bool {
			var msg types.NotificationMessage
			if err := json.Unmarshal([]byte(req.Parameters), &msg); err != nil {
				return false
			}
			return msg.MsgUUID != "" && len(msg.UserUUIDs) == 1 && msg.UserUUIDs[0] == "sandbox-user-uuid"
		})).Return(nil).Once()

		cfg := &config.Config{}
		cfg.Notification.NotificationRetryCount = 1
		d := &kserviceExecutorImpl{
			cfg:                   cfg,
			namespaceStore:        mockNamespaceStore,
			userStore:             mockUserStore,
			notificationSvcClient: mockNotificationRpc,
		}
		require.NoError(t, d.sendNotification(context.Background(), deploy))
	})

	t.Run("preserves notification for personal notebook when deploy UserUUID stores user UUID and OwnerNamespace matches username", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:             7,
			UserID:         51,
			UserUUID:       "nb-user-uuid",
			OwnerNamespace: "bob",
			DeployName:     "nb-1",
			Type:           types.NotebookType,
			Status:         common.Running,
		}
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByID(mock.Anything, int64(51)).Return(database.User{
			ID:       51,
			UUID:     "nb-user-uuid",
			Username: "bob",
		}, nil).Once()
		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)
		mockNotificationRpc.EXPECT().Send(mock.Anything, mock.MatchedBy(func(req *types.MessageRequest) bool {
			var msg types.NotificationMessage
			if err := json.Unmarshal([]byte(req.Parameters), &msg); err != nil {
				return false
			}
			return msg.MsgUUID != "" && len(msg.UserUUIDs) == 1 && msg.UserUUIDs[0] == "nb-user-uuid"
		})).Return(nil).Once()

		cfg := &config.Config{}
		cfg.Notification.NotificationRetryCount = 1
		d := &kserviceExecutorImpl{
			cfg:                   cfg,
			namespaceStore:        mockNamespaceStore,
			userStore:             mockUserStore,
			notificationSvcClient: mockNotificationRpc,
		}
		require.NoError(t, d.sendNotification(context.Background(), deploy))
	})

	t.Run("verifies org membership via OwnerNamespace when deploy UserUUID equals trigger user UUID", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:             8,
			UserID:         52,
			UserUUID:       "user-52-uuid",
			OwnerNamespace: "org-alpha",
			DeployName:     "space-1",
			Type:           types.SpaceType,
			Status:         common.Running,
		}
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByID(mock.Anything, int64(52)).Return(database.User{
			ID:       52,
			UUID:     "user-52-uuid",
			Username: "carol",
		}, nil).Once()
		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNamespaceStore.EXPECT().FindByPath(mock.Anything, "org-alpha").Return(database.Namespace{
			ID:            30,
			Path:          "org-alpha",
			NamespaceType: database.OrgNamespace,
		}, nil).Once()
		mockOrgStore := mockdb.NewMockOrgStore(t)
		mockOrgStore.EXPECT().FindByNamespaceID(mock.Anything, int64(30)).Return(&database.Organization{
			ID:          300,
			NamespaceID: 30,
		}, nil).Once()
		mockMemberStore := mockdb.NewMockMemberStore(t)
		mockMemberStore.EXPECT().IsActiveMemberByUserUUID(mock.Anything, int64(300), "user-52-uuid").Return(false, nil).Once()
		mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)

		cfg := &config.Config{}
		cfg.Notification.NotificationRetryCount = 1
		d := &kserviceExecutorImpl{
			cfg:                   cfg,
			namespaceStore:        mockNamespaceStore,
			userStore:             mockUserStore,
			orgStore:              mockOrgStore,
			memberStore:           mockMemberStore,
			notificationSvcClient: mockNotificationRpc,
		}
		require.NoError(t, d.sendNotification(context.Background(), deploy))
		mockNotificationRpc.AssertNotCalled(t, "Send", mock.Anything, mock.Anything)
	})

	t.Run("skips notification when external namespace UUID no longer exists", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:             9,
			UserID:         53,
			UserUUID:       "deleted-org-ns-uuid",
			OwnerNamespace: "deleted-org",
			DeployName:     "space-deleted",
			Type:           types.SpaceType,
			Status:         common.Running,
		}
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByID(mock.Anything, int64(53)).Return(database.User{
			ID:       53,
			UUID:     "user-53-uuid",
			Username: "dave",
		}, nil).Once()
		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNamespaceStore.EXPECT().FindByUUID(mock.Anything, "deleted-org-ns-uuid").Return(database.Namespace{}, sql.ErrNoRows).Once()
		mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)

		cfg := &config.Config{}
		cfg.Notification.NotificationRetryCount = 1
		d := &kserviceExecutorImpl{
			cfg:                   cfg,
			namespaceStore:        mockNamespaceStore,
			userStore:             mockUserStore,
			notificationSvcClient: mockNotificationRpc,
		}
		require.NoError(t, d.sendNotification(context.Background(), deploy))
		mockNotificationRpc.AssertNotCalled(t, "Send", mock.Anything, mock.Anything)
	})
}

func TestKServiceExecutor_buildDeployNotification(t *testing.T) {
	t.Run("space", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:         1,
			UserUUID:   "user1",
			DeployName: "deploy1",
			Type:       types.SpaceType,
			GitPath:    "ns/n",
		}
		payload, url := buildDeployNotification(deploy)
		require.Equal(t, payload["deploy_name"], deploy.DeployName)
		require.Equal(t, payload["deploy_id"], deploy.ID)
		require.Equal(t, payload["git_path"], deploy.GitPath)
		require.Equal(t, url, fmt.Sprintf("/spaces/%s", deploy.GitPath))
	})
	t.Run("inference", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:         1,
			UserUUID:   "user1",
			DeployName: "deploy1",
			Type:       types.InferenceType,
			GitPath:    "ns/n",
		}
		payload, url := buildDeployNotification(deploy)
		require.Equal(t, payload["deploy_name"], deploy.DeployName)
		require.Equal(t, payload["deploy_id"], deploy.ID)
		require.Equal(t, payload["git_path"], deploy.GitPath)
		require.Equal(t, url, fmt.Sprintf("/endpoints/%s/%d", deploy.GitPath, deploy.ID))
	})
	t.Run("finetune", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:         1,
			UserUUID:   "user1",
			DeployName: "deploy1",
			Type:       types.FinetuneType,
			GitPath:    "ns/n",
		}
		payload, url := buildDeployNotification(deploy)
		require.Equal(t, payload["deploy_name"], deploy.DeployName)
		require.Equal(t, payload["deploy_id"], deploy.ID)
		require.Equal(t, payload["git_path"], deploy.GitPath)
		require.Equal(t, url, fmt.Sprintf("/finetune/%s/%s/%d", deploy.GitPath, deploy.DeployName, deploy.ID))
	})
	t.Run("evaluation", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:         1,
			UserUUID:   "user1",
			DeployName: "deploy1",
			Type:       types.EvaluationType,
			GitPath:    "ns/n",
		}
		payload, url := buildDeployNotification(deploy)
		require.Equal(t, payload["deploy_name"], deploy.DeployName)
		require.Equal(t, payload["deploy_id"], deploy.ID)
		require.Equal(t, payload["git_path"], deploy.GitPath)
		require.Equal(t, url, "")
	})
	t.Run("serverless", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:         1,
			UserUUID:   "user1",
			DeployName: "deploy1",
			Type:       types.ServerlessType,
			GitPath:    "ns/n",
			Status:     common.Running,
		}
		payload, url := buildDeployNotification(deploy)
		require.Equal(t, payload["deploy_name"], deploy.DeployName)
		require.Equal(t, payload["deploy_id"], deploy.ID)
		require.Equal(t, payload["git_path"], deploy.GitPath)
		require.Equal(t, url, "")
	})
	t.Run("unknown", func(t *testing.T) {
		deploy := &database.Deploy{
			ID:         1,
			UserUUID:   "user1",
			DeployName: "deploy1",
			Type:       types.UnknownType,
			GitPath:    "ns/n",
		}
		payload, url := buildDeployNotification(deploy)
		require.Equal(t, payload, map[string]any{})
		require.Equal(t, url, "")
	})
}

func TestKServiceExecutor_updateDeployStatus_triggerHandleDeployDeleted(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Deleted,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:      int64(1),
		Status:  common.Running, // old status is Running, event is Deleted -> should trigger handleDeployDeleted
		SvcName: event.ServiceName,
	}, nil)

	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.ID == int64(1) && d.Status == common.Deleted
	}), common.Running).Return(true, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	require.NoError(t, err)
	// handleDeployDeleted runs in a goroutine but only calls
	// PublishDeployUpstreamSyncEvent which is a no-op when MQ is nil
	// (test environment). No panic means success.
}

func TestKServiceExecutor_updateDeployStatus_noHandleDeployDeletedWhenAlreadyDeleted(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Deleted,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)

	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID:       int64(100),
		DeployID: int64(1),
		TaskType: common.TaskTypeDeploy,
	}, nil)

	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)

	// Deploy is already Deleted, event is also Deleted -> should NOT trigger handleDeployDeleted
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID:      int64(1),
		Status:  common.Deleted, // already deleted
		SvcName: event.ServiceName,
	}, nil)

	exec := NewTestKServiceExecutor(cfg, dts)
	err = exec.updateDeployStatus(ctx, event)
	// Should be skipped early because deploy is already deleted
	require.NoError(t, err)
}

func TestKServiceExecutor_syncDeployUpstream_skipsWhenRepositoryNil(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	dts := mockdb.NewMockDeployTaskStore(t)

	// Deploy loaded with relations but no Repository -> BuildDeployUpstreamInfoWithDeploy returns nil
	dts.EXPECT().GetDeployByIDWithRelations(mock.Anything, int64(1)).Return(&database.Deploy{
		ID:      int64(1),
		SvcName: "svc-test",
		Type:    types.InferenceType,
		// Repository is nil
	}, nil)

	executor := &kserviceExecutorImpl{
		cfg:             cfg,
		deployTaskStore: dts,
	}

	// Should not panic and should return without publishing
	executor.syncDeployUpstream(ctx, 1)
}

// =====================================================================
// handleDeployRunning → upstream sync type filter
// =====================================================================

// Only serverless and inference deploys are synced to the AIGateway upstream
// store; other deploy types (spaces, finetunes, evaluations, notebooks) must
// not trigger the upstream sync at all.
func TestKServiceExecutor_handleDeployRunning_skipsUpstreamSyncForNonSyncableTypes(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	for _, deployType := range []int{types.SpaceType, types.FinetuneType, types.EvaluationType, types.NotebookType} {
		t.Run(types2Name(deployType), func(t *testing.T) {
			mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)
			mockNotificationRpc.EXPECT().Send(mock.Anything, mock.Anything).Return(nil).Once()

			dts := mockdb.NewMockDeployTaskStore(t)
			// Zero expectations: with the strict mock, any GetDeployByIDWithRelations
			// call (i.e. a wrongly triggered upstream sync) fails the test.

			executor := &kserviceExecutorImpl{
				cfg:                   cfg,
				deployTaskStore:       dts,
				notificationSvcClient: mockNotificationRpc,
			}

			executor.handleDeployRunning(ctx, 1, &database.Deploy{
				ID:         1,
				Type:       deployType,
				Status:     common.Running,
				SvcName:    "svc-test",
				DeployName: "deploy1",
				UserID:     10,
				User:       &database.User{ID: 10, UUID: "user1"},
				UserUUID:   "user1",
				GitPath:    "ns/n",
			})
		})
	}
}

// Serverless and inference deploys still load the deploy with relations for
// the upstream sync.
func TestKServiceExecutor_handleDeployRunning_syncsUpstreamForSyncableTypes(t *testing.T) {
	ctx := context.TODO()
	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	for _, deployType := range []int{types.ServerlessType, types.InferenceType} {
		t.Run(types2Name(deployType), func(t *testing.T) {
			mockNotificationRpc := mockrpc.NewMockNotificationSvcClient(t)
			mockNotificationRpc.EXPECT().Send(mock.Anything, mock.Anything).Return(nil).Once()

			dts := mockdb.NewMockDeployTaskStore(t)
			dts.EXPECT().GetDeployByIDWithRelations(mock.Anything, int64(1)).Return(&database.Deploy{
				ID:      int64(1),
				SvcName: "svc-test",
				Type:    deployType,
				// Repository is nil — info build is skipped, publish no-op.
			}, nil).Once()

			executor := &kserviceExecutorImpl{
				cfg:                   cfg,
				deployTaskStore:       dts,
				notificationSvcClient: mockNotificationRpc,
			}

			executor.handleDeployRunning(ctx, 1, &database.Deploy{
				ID:         1,
				Type:       deployType,
				Status:     common.Running,
				SvcName:    "svc-test",
				DeployName: "deploy1",
				UserID:     10,
				User:       &database.User{ID: 10, UUID: "user1"},
				UserUUID:   "user1",
				GitPath:    "ns/n",
			})

			dts.AssertExpectations(t)
		})
	}
}

// types2Name maps a deploy type constant to a readable subtest name.
func types2Name(deployType int) string {
	switch deployType {
	case types.SpaceType:
		return "space"
	case types.InferenceType:
		return "inference"
	case types.FinetuneType:
		return "finetune"
	case types.ServerlessType:
		return "serverless"
	case types.EvaluationType:
		return "evaluation"
	case types.NotebookType:
		return "notebook"
	default:
		return "other"
	}
}

func TestKServiceExecutor_updateDeployStatus_recordsSuspensionOnEverySleepingEvent(t *testing.T) {
	ctx := context.TODO()
	cfg := &config.Config{}

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Sleeping,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)
	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID: int64(100), DeployID: int64(1), TaskType: common.TaskTypeDeploy,
	}, nil)
	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)
	// The deploy is already Sleeping: this is a repeated event after a
	// previous recording failure, and the recording must still be attempted.
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID: int64(1), SvcName: event.ServiceName, Status: common.Sleeping,
	}, nil)
	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.Anything, common.Sleeping).Return(true, nil)

	orchestratorStore := mockdb.NewMockAgentOrchestratorStore(t)
	orchestratorStore.EXPECT().RecordAllocationSuspended(mock.Anything, types.AgentAllocationRuntime{DeployID: 1}).Return(nil)

	exec := &kserviceExecutorImpl{cfg: cfg, deployTaskStore: dts, orchestratorStore: orchestratorStore}
	require.NoError(t, exec.updateDeployStatus(ctx, event))
}

func TestKServiceExecutor_updateDeployStatus_doesNotPersistSleepingWhenSuspensionRecordingFails(t *testing.T) {
	ctx := context.TODO()
	cfg := &config.Config{}
	event := &types.ServiceEvent{ServiceName: "svc-test", Status: common.Sleeping, TaskID: 100}

	dts := mockdb.NewMockDeployTaskStore(t)
	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID: int64(100), DeployID: int64(1), TaskType: common.TaskTypeDeploy,
	}, nil)
	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{ID: int64(100)}, nil)
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID: int64(1), SvcName: event.ServiceName, Status: common.Running,
	}, nil)

	recordErr := errors.New("record suspension")
	orchestratorStore := mockdb.NewMockAgentOrchestratorStore(t)
	orchestratorStore.EXPECT().RecordAllocationSuspended(mock.Anything, types.AgentAllocationRuntime{DeployID: 1}).Return(recordErr)

	exec := &kserviceExecutorImpl{cfg: cfg, deployTaskStore: dts, orchestratorStore: orchestratorStore}
	err := exec.updateDeployStatus(ctx, event)
	require.ErrorIs(t, err, recordErr)
}

func TestKServiceExecutor_updateDeployStatus_retriesSleepingAfterDeployUpdateFailure(t *testing.T) {
	ctx := context.TODO()
	cfg := &config.Config{}
	event := &types.ServiceEvent{ServiceName: "svc-test", Status: common.Sleeping, TaskID: 100}

	dts := mockdb.NewMockDeployTaskStore(t)
	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID: int64(100), DeployID: int64(1), TaskType: common.TaskTypeDeploy,
	}, nil).Twice()
	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{ID: int64(100)}, nil).Twice()
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID: int64(1), SvcName: event.ServiceName, Status: common.Sleeping,
	}, nil).Twice()
	updateErr := errors.New("update deploy")
	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.Anything, common.Sleeping).Return(false, updateErr).Once()
	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.Anything, common.Sleeping).Return(true, nil).Once()

	orchestratorStore := mockdb.NewMockAgentOrchestratorStore(t)
	orchestratorStore.EXPECT().RecordAllocationSuspended(mock.Anything, types.AgentAllocationRuntime{DeployID: 1}).Return(nil).Twice()

	exec := &kserviceExecutorImpl{cfg: cfg, deployTaskStore: dts, orchestratorStore: orchestratorStore}
	err := exec.updateDeployStatus(ctx, event)
	require.ErrorIs(t, err, updateErr)
	require.NoError(t, exec.updateDeployStatus(ctx, event))
}

// =====================================================================
// stale-event CAS drop
// =====================================================================

// When another writer advanced the deploy row between the executor's read and
// its write, the CAS affects zero rows and the stale event must be dropped
// without side effects — in particular it must not overwrite a terminal status
// (e.g. resurrect Deleted(27) back to Stopped(26)) nor trigger
// handleDeployRunning/handleDeployStopped.
func TestKServiceExecutor_updateDeployStatus_dropsStaleEventWhenCasLosesRace(t *testing.T) {
	ctx := context.TODO()
	cfg := &config.Config{}

	event := &types.ServiceEvent{
		ServiceName: "svc-test",
		Status:      common.Running,
		TaskID:      100,
	}

	dts := mockdb.NewMockDeployTaskStore(t)
	dts.EXPECT().GetDeployTask(ctx, event.TaskID).Return(&database.DeployTask{
		ID: int64(100), DeployID: int64(1), TaskType: common.TaskTypeDeploy,
	}, nil)
	dts.EXPECT().GetLastTaskByType(ctx, int64(1), common.TaskTypeDeploy).Return(&database.DeployTask{
		ID: int64(100),
	}, nil)
	dts.EXPECT().GetDeployBySvcName(ctx, event.ServiceName).Return(&database.Deploy{
		ID: int64(1), SvcName: event.ServiceName, Status: common.Deploying,
	}, nil)
	// The row moved on after the read (e.g. the deployer marked it Deleted):
	// the CAS on the read-time status matches zero rows.
	dts.EXPECT().UpdateDeployStatusCAS(ctx, mock.Anything, common.Deploying).Return(false, nil)

	// Strict mock: no GetDeployByIDWithRelations and no notification
	// expectations — a wrongly triggered handleDeployRunning would fail the
	// test on missing mock calls (and panic on the nil notification client).

	exec := NewTestKServiceExecutor(cfg, dts)
	require.NoError(t, exec.updateDeployStatus(ctx, event))
}
