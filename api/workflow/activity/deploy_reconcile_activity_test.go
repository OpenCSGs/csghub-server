package activity

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	mock_deploy "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/deploy"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
	runnerTypes "opencsg.com/csghub-server/runner/types"
)

func newTestActivities(t *testing.T) *Activities {
	return &Activities{
		stores: stores{
			deployTask:   mockdb.NewMockDeployTaskStore(t),
			argoWorkFlow: mockdb.NewMockArgoWorkFlowStore(t),
		},
		deployer: mock_deploy.NewMockDeployer(t),
		deployConfig: common.DeployConfig{
			StuckTimeoutMin:       15,
			RunningReconcileHour:  2,
			UnhealthyReconcileMin: 10,
		},
	}
}

func TestStatusName(t *testing.T) {
	assert.Equal(t, "Pending", statusName(common.Pending))
	assert.Equal(t, "Running", statusName(common.Running))
	assert.Equal(t, "Unknown", statusName(999))
}

func TestMapSandboxStatusToDeployStatus(t *testing.T) {
	assert.Equal(t, common.Running, mapSandboxStatusToDeployStatus(common.Running, common.Deploying))
	assert.Equal(t, common.DeployFailed, mapSandboxStatusToDeployStatus(common.Stopped, common.Deploying))
	assert.Equal(t, common.Stopped, mapSandboxStatusToDeployStatus(common.Stopped, common.Running))
}

func TestGroupByCluster(t *testing.T) {
	deploys := []database.Deploy{
		{ID: 1, ClusterID: "a"}, {ID: 2, ClusterID: "a"}, {ID: 3, ClusterID: ""},
	}
	result := groupByCluster(deploys)
	assert.Len(t, result, 2)
}

func TestGroupWorkflowsByCluster(t *testing.T) {
	wfs := []database.ArgoWorkflow{
		{ID: 1, ClusterID: "a"}, {ID: 2, ClusterID: ""},
	}
	result := groupWorkflowsByCluster(wfs)
	assert.Len(t, result, 2)
}

func TestApplyStatusUpdate_Success(t *testing.T) {
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	deploy := &database.Deploy{ID: 1, Status: common.Deploying, SvcName: "s1"}
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).Return(&database.Deploy{ID: 1, Status: common.Deploying}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.Running && !d.StatusUpdateAt.IsZero()
	})).Return(nil).Once()
	applyStatusUpdate(context.WithValue(context.Background(), "test", "test"), a, deploy, common.Deploying, common.Running, nil, "runner_status_sync")
}

func TestApplyStatusUpdate_ConcurrentModification(t *testing.T) {
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	deploy := &database.Deploy{ID: 1, Status: common.Deploying, SvcName: "s1"}
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).Return(&database.Deploy{ID: 1, Status: common.Running}, nil).Once()
	applyStatusUpdate(context.WithValue(context.Background(), "test", "test"), a, deploy, common.Deploying, common.Running, nil, "test")
}

func TestProcessBatchResult_KsvcRunning(t *testing.T) {
	// When a Deploying deploy gets Running from runner, the informer handles
	// this transition. Reconcile should skip — not interfere.
	a := newTestActivities(t)
	deploy := &database.Deploy{ID: 1, Type: types.SpaceType, SvcName: "s1", Status: common.Deploying}
	// No DB calls expected — informer handles normal Deploying→Running flow
	processBatchResult(context.WithValue(context.Background(), "test", "test"), a, deploy, &runnerTypes.BatchStatusItemResult{Code: common.Running}, common.Deploying)
}

func TestProcessBatchResult_KsvcStopped(t *testing.T) {
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	deploy := &database.Deploy{ID: 1, Type: types.SpaceType, SvcName: "s1", Status: common.Deploying}
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).Return(&database.Deploy{ID: 1, Status: common.Deploying}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.DeployFailed && !d.StatusUpdateAt.IsZero()
	})).Return(nil).Once()
	processBatchResult(context.WithValue(context.Background(), "test", "test"), a, deploy, &runnerTypes.BatchStatusItemResult{Code: common.Stopped}, common.Deploying)
}

func TestProcessBatchResult_SandboxRunning(t *testing.T) {
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	deploy := &database.Deploy{ID: 1, Type: types.SandboxType, SvcName: "s1", Status: common.Deploying}
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).Return(&database.Deploy{ID: 1, Status: common.Deploying}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.Running && !d.StatusUpdateAt.IsZero()
	})).Return(nil).Once()
	processBatchResult(context.WithValue(context.Background(), "test", "test"), a, deploy, &runnerTypes.BatchStatusItemResult{Status: common.Running}, common.Deploying)
}

func TestReconcileDeployCluster_BatchSuccess(t *testing.T) {
	// KSVC Deploying/Startup deploys are skipped (informer handles normal flow).
	// Sandbox deploys are still processed. This test verifies both paths.
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(false, nil).Once()
	md.EXPECT().BatchStatus(mock.Anything, mock.MatchedBy(func(req *runnerTypes.BatchStatusRequest) bool {
		return req.ClusterID == "c1" && len(req.Items) == 2
	})).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeKsvc, Name: "s1", Code: common.Running},      // Deploying KSVC → skipped
			{Type: runnerTypes.ResourceTypeSandbox, Name: "s2", Status: common.Running}, // Deploying Sandbox → processed
		},
	}, nil).Once()

	// Only sandbox deploy gets updated; KSVC deploy is skipped
	ds.EXPECT().GetDeployByID(mock.Anything, int64(2)).Return(&database.Deploy{ID: 2, Status: common.Deploying}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.Running && d.ID == int64(2)
	})).Return(nil).Once()

	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1", Status: common.Deploying},
		{ID: 2, Type: types.SandboxType, SvcName: "s2", ClusterID: "c1", Status: common.Deploying},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.Deploying, 30*time.Minute)
}

func TestReconcileAllStatus(t *testing.T) {
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	wfs := a.stores.argoWorkFlow.(*mockdb.MockArgoWorkFlowStore)
	ds.EXPECT().ListDeploysNeedingReconcile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, nil).Times(4)
	wfs.EXPECT().ListWorkflowsNeedingReconcile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, nil).Times(2)
	wfs.EXPECT().ListUnconfirmedPriorityReservations(mock.Anything, mock.Anything).Return(nil, nil).Once()
	require.NoError(t, a.ReconcileAllStatus(context.WithValue(context.Background(), "test", "test")))
}

// Creation reservations whose remote outcome is unknown are confirmed against
// the runner: an existing workflow confirms immediately, an absent one only
// after the grace period, and a cluster or runner error keeps the reservation.
func TestReconcilePriorityConfirmations(t *testing.T) {
	a := newTestActivities(t)
	wfs := a.stores.argoWorkFlow.(*mockdb.MockArgoWorkFlowStore)
	md := a.deployer.(*mock_deploy.MockDeployer)
	ctx := context.WithValue(context.Background(), "test", "test")
	old := time.Now().Add(-2 * time.Hour)

	wfs.EXPECT().ListUnconfirmedPriorityReservations(ctx, maxReconcilePerRun).Return([]database.UnconfirmedPriorityReservation{
		{ChangeID: "chg-found", WorkflowID: 1, TaskId: "wf-found", ClusterID: "c1", CreatedAt: time.Now()},
		{ChangeID: "chg-missing-old", WorkflowID: 2, TaskId: "wf-missing-old", ClusterID: "c1", CreatedAt: old},
		{ChangeID: "chg-missing-new", WorkflowID: 3, TaskId: "wf-missing-new", ClusterID: "c1", CreatedAt: time.Now()},
		{ChangeID: "chg-other", WorkflowID: 4, TaskId: "wf-other", ClusterID: "c2", CreatedAt: old},
	}, nil)
	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(false, nil).Once()
	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c2").Return(true, nil).Once()
	md.EXPECT().BatchStatus(mock.Anything, mock.MatchedBy(func(req *runnerTypes.BatchStatusRequest) bool {
		return req.ClusterID == "c1" && len(req.Items) == 3
	})).Return(&runnerTypes.BatchStatusResponse{Items: []runnerTypes.BatchStatusItemResult{
		{Type: runnerTypes.ResourceTypeWorkflow, Name: "wf-found", Phase: "Pending"},
		{Type: runnerTypes.ResourceTypeWorkflow, Name: "wf-missing-old", Error: runnerTypes.WorkflowNotFoundError},
		{Type: runnerTypes.ResourceTypeWorkflow, Name: "wf-missing-new", Error: runnerTypes.WorkflowNotFoundError},
	}}, nil).Once()
	wfs.EXPECT().ConfirmPriorityReservation(mock.Anything, "chg-found").Return(nil).Once()
	wfs.EXPECT().ConfirmPriorityReservation(mock.Anything, "chg-missing-old").Return(nil).Once()

	a.reconcilePriorityConfirmations(ctx)
}

// A runner RPC failure is not an absence proof; the reservation is retried on
// the next reconciliation round.
func TestReconcilePriorityConfirmations_RunnerErrorKeepsReservation(t *testing.T) {
	a := newTestActivities(t)
	wfs := a.stores.argoWorkFlow.(*mockdb.MockArgoWorkFlowStore)
	md := a.deployer.(*mock_deploy.MockDeployer)
	ctx := context.WithValue(context.Background(), "test", "test")

	wfs.EXPECT().ListUnconfirmedPriorityReservations(ctx, maxReconcilePerRun).Return([]database.UnconfirmedPriorityReservation{
		{ChangeID: "chg-err", WorkflowID: 1, TaskId: "wf-err", ClusterID: "c1", CreatedAt: time.Now().Add(-2 * time.Hour)},
	}, nil)
	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(false, nil).Once()
	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(nil, assert.AnError).Once()

	a.reconcilePriorityConfirmations(ctx)
}

func TestReconcileDeployCluster_BatchItemError_TimeoutFallback(t *testing.T) {
	// When individual batch items have errors and are past hardTimeout,
	// the deploy is marked ResourceUnhealthy — we cannot verify its real
	// status, so we do not assert DeployFailed.
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(false, nil).Once()
	// BatchStatus returns individual item errors
	md.EXPECT().BatchStatus(mock.Anything, mock.MatchedBy(func(req *runnerTypes.BatchStatusRequest) bool {
		return req.ClusterID == "c1" && len(req.Items) == 1
	})).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeKsvc, Name: "s1", Error: "service not found in cluster"},
		},
	}, nil).Once()

	// fallback re-reads the deploy, then updates to ResourceUnhealthy
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).Return(&database.Deploy{ID: 1, Status: common.Deploying}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.ResourceUnhealthy && d.ID == int64(1)
	})).Return(nil).Once()

	// Set StatusUpdateAt far in the past so hardTimeout is exceeded
	pastTime := time.Now().Add(-2 * time.Hour)
	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1", Status: common.Deploying, StatusUpdateAt: pastTime},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.Deploying, 30*time.Minute)
}

func TestReconcileDeployCluster_BatchItemError_NotTimedOut(t *testing.T) {
	// When individual batch items have errors but are NOT past hardTimeout,
	// onBatchError should be called but the internal check should skip the update.
	a := newTestActivities(t)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(false, nil).Once()
	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeKsvc, Name: "s1", Error: "service not found in cluster"},
		},
	}, nil).Once()

	// onBatchError checks hardTimeout internally; since StatusUpdateAt is recent,
	// it should NOT call GetDeployByID or UpdateDeploy.
	// No mock expectations set → test will fail if those are called.

	recentTime := time.Now() // not past hardTimeout
	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1", Status: common.Deploying, StatusUpdateAt: recentTime},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.Deploying, 30*time.Minute)
}

func TestReconcileWorkflowCluster_BatchItemError_TimeoutFallback(t *testing.T) {
	// When workflow batch items have errors and are past hardTimeout,
	// onBatchError should mark them as WorkflowFailed.
	a := newTestActivities(t)
	wfs := a.stores.argoWorkFlow.(*mockdb.MockArgoWorkFlowStore)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(false, nil).Once()
	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeWorkflow, Name: "wf-task-1", Error: "workflow not found in cluster"},
		},
	}, nil).Once()

	// onBatchError will check hardTimeout, then mark the workflow failed through
	// the store method that defers to in-flight priority reservations.
	wfs.EXPECT().MarkWorkflowFailed(mock.Anything, mock.MatchedBy(func(wf database.ArgoWorkflow) bool {
		return string(wf.Status) == "Failed" && wf.ID == int64(1)
	})).Return(true, nil).Once()

	pastTime := time.Now().Add(-2 * time.Hour)
	wfsList := []database.ArgoWorkflow{
		{ID: 1, TaskId: "wf-task-1", ClusterID: "c1", Status: "Running", StatusUpdateAt: pastTime},
	}
	reconcileWorkflowCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", wfsList, 30*time.Minute)
}

func TestReconcileWorkflowCluster_BatchItemError_NotTimedOut(t *testing.T) {
	// When workflow batch items have errors but are NOT past hardTimeout,
	// onBatchError should be called but skip the update.
	a := newTestActivities(t)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(false, nil).Once()
	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeWorkflow, Name: "wf-task-1", Error: "workflow not found in cluster"},
		},
	}, nil).Once()

	// No DB calls expected — onBatchError checks hardTimeout internally and skips

	recentTime := time.Now()
	wfsList := []database.ArgoWorkflow{
		{ID: 1, TaskId: "wf-task-1", ClusterID: "c1", Status: "Running", StatusUpdateAt: recentTime},
	}
	reconcileWorkflowCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", wfsList, 30*time.Minute)
}

func TestReconcileWorkflowCluster_BatchSuccess(t *testing.T) {
	// Normal path: status synced from runner
	a := newTestActivities(t)
	wfs := a.stores.argoWorkFlow.(*mockdb.MockArgoWorkFlowStore)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(false, nil).Once()
	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeWorkflow, Name: "wf-task-1", Phase: "Succeeded"},
		},
	}, nil).Once()

	wfs.EXPECT().UpdateWorkFlow(mock.Anything, mock.MatchedBy(func(wf database.ArgoWorkflow) bool {
		return string(wf.Status) == "Succeeded" && wf.ID == int64(1)
	})).Return(&database.ArgoWorkflow{ID: 1, Status: "Succeeded"}, nil).Once()

	wfsList := []database.ArgoWorkflow{
		{ID: 1, TaskId: "wf-task-1", ClusterID: "c1", Status: "Running"},
	}
	reconcileWorkflowCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", wfsList, 30*time.Minute)
}

func TestProcessBatchResult_RunningNotDowngraded(t *testing.T) {
	// When a KSVC deploy is Running and the runner returns Startup (e.g. scale-to-zero),
	// the status should NOT be downgraded.
	a := newTestActivities(t)
	deploy := &database.Deploy{ID: 1, Type: types.SpaceType, SvcName: "s1", Status: common.Running}
	// No DB calls expected — processBatchResult should return early
	processBatchResult(context.WithValue(context.Background(), "test", "test"), a, deploy,
		&runnerTypes.BatchStatusItemResult{Code: common.Startup}, common.Running)
}

func TestProcessBatchResult_DeployingStillStartup(t *testing.T) {
	// When a Deploying deploy gets Startup from runner, the informer handles
	// the normal transition. Reconcile should skip — not interfere.
	a := newTestActivities(t)
	deploy := &database.Deploy{ID: 1, Type: types.SpaceType, SvcName: "s1", Status: common.Deploying}
	// No DB calls expected — informer handles normal Deploying→Startup flow
	processBatchResult(context.WithValue(context.Background(), "test", "test"), a, deploy,
		&runnerTypes.BatchStatusItemResult{Code: common.Startup}, common.Deploying)
}

func TestHasPendingInstance(t *testing.T) {
	// No instances → not pending
	assert.False(t, hasPendingInstance(&database.Deploy{}))
	// Only Running pod → not pending
	assert.False(t, hasPendingInstance(&database.Deploy{
		Instances: []types.Instance{{Name: "p1", Status: "Running"}},
	}))
	// Contains a Pending pod → pending
	assert.True(t, hasPendingInstance(&database.Deploy{
		Instances: []types.Instance{
			{Name: "p1", Status: "Running"},
			{Name: "p2", Status: string(corev1.PodPending)},
		},
	}))
	// Pending string literal also matches
	assert.True(t, hasPendingInstance(&database.Deploy{
		Instances: []types.Instance{{Name: "p1", Status: "Pending"}},
	}))
}

func TestReconcileDeployCluster_BatchItemError_PendingSkipsFallback(t *testing.T) {
	// When a Deploying deploy has a Pending pod, "service not found" is a
	// transient scheduling state. onBatchError must NOT mark it DeployFailed,
	// even when past hardTimeout. This is the 7/9 false-positive scenario.
	a := newTestActivities(t)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(false, nil).Once()
	md.EXPECT().BatchStatus(mock.Anything, mock.MatchedBy(func(req *runnerTypes.BatchStatusRequest) bool {
		return req.ClusterID == "c1" && len(req.Items) == 1
	})).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeKsvc, Name: "s1", Error: "service not found in cluster"},
		},
	}, nil).Once()

	// No GetDeployByID/UpdateDeploy expected — Pending guard skips the fallback.
	pastTime := time.Now().Add(-2 * time.Hour) // well past hardTimeout
	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1",
			Status: common.Deploying, StatusUpdateAt: pastTime,
			Instances: []types.Instance{{Name: "s1-00001-pod", Status: string(corev1.PodPending)}}},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.Deploying, 30*time.Minute)
}

func TestReconcileDeployCluster_RunningFallbackToResourceUnhealthy(t *testing.T) {
	// When a Running deploy has a batch error past hardTimeout,
	// onBatchError should mark it as ResourceUnhealthy (not Stopped).
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(false, nil).Once()
	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeKsvc, Name: "s1", Error: "service not found in cluster"},
		},
	}, nil).Once()

	// onBatchError checks hardTimeout and updates to ResourceUnhealthy
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).Return(&database.Deploy{ID: 1, Status: common.Running}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.ResourceUnhealthy && d.ID == int64(1)
	})).Return(nil).Once()

	pastTime := time.Now().Add(-2 * time.Hour)
	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1", Status: common.Running, StatusUpdateAt: pastTime},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.Running, 30*time.Minute)
}

func TestReconcileDeployCluster_HeartbeatTimeout_RunningToResourceUnhealthy(t *testing.T) {
	// When the cluster heartbeat times out (markFailed path) for a Running deploy,
	// it should be marked as ResourceUnhealthy.
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	md := a.deployer.(*mock_deploy.MockDeployer)

	// Heartbeat timed out → clusterBatchDo takes the markFailed path
	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(true, nil).Once()

	// markFailed calls applyStatusUpdate which re-reads and updates
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).Return(&database.Deploy{ID: 1, Status: common.Running}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.ResourceUnhealthy && d.ID == int64(1)
	})).Return(nil).Once()

	pastTime := time.Now().Add(-2 * time.Hour)
	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1", Status: common.Running, StatusUpdateAt: pastTime},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.Running, 30*time.Minute)
}

func TestReconcileDeployCluster_HeartbeatTimeout_DeployingToResourceUnhealthy(t *testing.T) {
	// When the cluster heartbeat times out, even a Deploying deploy should be
	// marked ResourceUnhealthy (not DeployFailed) — the cluster is unreachable,
	// so we cannot verify whether the deployment actually failed.
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(true, nil).Once()
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).Return(&database.Deploy{ID: 1, Status: common.Deploying}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.ResourceUnhealthy && d.ID == int64(1)
	})).Return(nil).Once()

	pastTime := time.Now().Add(-2 * time.Hour)
	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1", Status: common.Deploying, StatusUpdateAt: pastTime},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.Deploying, 30*time.Minute)
}

func TestReconcileDeployCluster_HeartbeatTimeout_PendingSkipsFallback(t *testing.T) {
	// When the cluster heartbeat times out (markFailed path), a deploy with a
	// Pending pod must still be skipped — the pod may schedule once the cluster
	// recovers.
	a := newTestActivities(t)
	md := a.deployer.(*mock_deploy.MockDeployer)

	// Heartbeat timed out → clusterBatchDo takes the markFailed path and returns
	// before calling BatchStatus.
	md.EXPECT().CheckHeartbeatTimeout(mock.Anything, "c1").Return(true, nil).Once()

	// No GetDeployByID/UpdateDeploy expected — Pending guard skips the fallback.
	pastTime := time.Now().Add(-2 * time.Hour)
	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1",
			Status: common.Deploying, StatusUpdateAt: pastTime,
			Instances: []types.Instance{{Name: "s1-00001-pod", Status: "Pending"}}},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.Deploying, 30*time.Minute)
}

// ==================== Unhealthy Recovery Tests ====================

func TestReconcileUnhealthy_RecoveredToRunning(t *testing.T) {
	// A ResourceUnhealthy ksvc deploy whose runner reports Running should
	// recover to Running.
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	md := a.deployer.(*mock_deploy.MockDeployer)

	// ResourceUnhealthy skips heartbeat check — no CheckHeartbeatTimeout call.
	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeKsvc, Name: "s1", Code: common.Running},
		},
	}, nil).Once()
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).
		Return(&database.Deploy{ID: 1, Status: common.ResourceUnhealthy}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.Running && d.ID == int64(1)
	})).Return(nil).Once()

	pastTime := time.Now().Add(-2 * time.Hour)
	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1", Status: common.ResourceUnhealthy, StatusUpdateAt: pastTime},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.ResourceUnhealthy, 40*time.Minute)
}

func TestReconcileUnhealthy_RecoveredToStopped(t *testing.T) {
	// A ResourceUnhealthy ksvc deploy whose runner reports Stopped should
	// recover to Stopped. The real runner contract (BatchKsvcStatus) returns
	// Code: Stopped WITH Error: "service not found in cluster" when the
	// Knative service is gone from the cluster — that Error is informational,
	// the Code is the definitive status. The callback must distinguish a
	// per-item Error (r != nil, runner reachable) from a real RPC failure
	// (r == nil, runner unreachable) so this recovery is not skipped.
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeKsvc, Name: "s1", Code: common.Stopped, Error: "service not found in cluster"},
		},
	}, nil).Once()
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).
		Return(&database.Deploy{ID: 1, Status: common.ResourceUnhealthy}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.Stopped && d.ID == int64(1)
	})).Return(nil).Once()

	pastTime := time.Now().Add(-2 * time.Hour)
	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1", Status: common.ResourceUnhealthy, StatusUpdateAt: pastTime},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.ResourceUnhealthy, 40*time.Minute)
}

func TestReconcileUnhealthy_RecoveredToStartup(t *testing.T) {
	// A ResourceUnhealthy ksvc deploy whose runner reports Startup should
	// recover to Startup.
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeKsvc, Name: "s1", Code: common.Startup},
		},
	}, nil).Once()
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).
		Return(&database.Deploy{ID: 1, Status: common.ResourceUnhealthy}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.Startup && d.ID == int64(1)
	})).Return(nil).Once()

	pastTime := time.Now().Add(-2 * time.Hour)
	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1", Status: common.ResourceUnhealthy, StatusUpdateAt: pastTime},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.ResourceUnhealthy, 40*time.Minute)
}

func TestReconcileUnhealthy_RunnerUnreachable(t *testing.T) {
	// A ResourceUnhealthy sandbox deploy whose runner reports "sandbox not
	// found in cluster" (Status=0, no definitive status) should stay
	// unhealthy — the runner was reachable but has no status to recover to.
	// The real runner contract (BatchSandboxStatus) returns Error with
	// Status unset for a missing sandbox.
	a := newTestActivities(t)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeSandbox, Name: "s1", Error: "sandbox not found in cluster"},
		},
	}, nil).Once()
	// No GetDeployByID/UpdateDeploy expected — stay unhealthy.

	pastTime := time.Now().Add(-2 * time.Hour)
	deploys := []database.Deploy{
		{ID: 1, Type: types.SandboxType, SvcName: "s1", ClusterID: "c1", Status: common.ResourceUnhealthy, StatusUpdateAt: pastTime},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.ResourceUnhealthy, 40*time.Minute)
}

func TestReconcileUnhealthy_BatchStatusFails(t *testing.T) {
	// A ResourceUnhealthy deploy whose BatchStatus RPC fails should stay
	// unhealthy — no DB write.
	a := newTestActivities(t)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(nil, assert.AnError).Once()
	// No GetDeployByID/UpdateDeploy expected — stay unhealthy.

	pastTime := time.Now().Add(-2 * time.Hour)
	deploys := []database.Deploy{
		{ID: 1, Type: types.SpaceType, SvcName: "s1", ClusterID: "c1", Status: common.ResourceUnhealthy, StatusUpdateAt: pastTime},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.ResourceUnhealthy, 40*time.Minute)
}

func TestReconcileUnhealthy_SandboxRecovered(t *testing.T) {
	// A ResourceUnhealthy sandbox deploy whose runner reports Running should
	// recover to Running.
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)
	md := a.deployer.(*mock_deploy.MockDeployer)

	md.EXPECT().BatchStatus(mock.Anything, mock.Anything).Return(&runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeSandbox, Name: "s1", Status: common.Running},
		},
	}, nil).Once()
	ds.EXPECT().GetDeployByID(mock.Anything, int64(1)).
		Return(&database.Deploy{ID: 1, Status: common.ResourceUnhealthy}, nil).Once()
	ds.EXPECT().UpdateDeploy(mock.Anything, mock.MatchedBy(func(d *database.Deploy) bool {
		return d.Status == common.Running && d.ID == int64(1)
	})).Return(nil).Once()

	pastTime := time.Now().Add(-2 * time.Hour)
	deploys := []database.Deploy{
		{ID: 1, Type: types.SandboxType, SvcName: "s1", ClusterID: "c1", Status: common.ResourceUnhealthy, StatusUpdateAt: pastTime},
	}
	reconcileDeployCluster(context.WithValue(context.Background(), "test", "test"), a, "c1", deploys, common.ResourceUnhealthy, 40*time.Minute)
}

func TestReconcileUnhealthy_NoUnhealthyDeploys(t *testing.T) {
	// When there are no ResourceUnhealthy deploys, no BatchStatus call.
	a := newTestActivities(t)
	ds := a.stores.deployTask.(*mockdb.MockDeployTaskStore)

	ds.EXPECT().ListDeploysNeedingReconcile(mock.Anything, []int{common.ResourceUnhealthy}, 10, 100).
		Return(nil, nil).Once()
	// No BatchStatus, GetDeployByID, or UpdateDeploy expected.

	reconcileByStatus(context.WithValue(context.Background(), "test", "test"), a, common.ResourceUnhealthy, 10)
}
