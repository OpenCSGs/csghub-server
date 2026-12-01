package component

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes/fake"
	knativefake "knative.dev/serving/pkg/client/clientset/versioned/fake"
	mockCluster "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/deploy/cluster"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/deploy/cluster"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func TestClusterComponent_ByClusterID_Success(t *testing.T) {
	ctx := context.TODO()
	clusterStore := mockdb.NewMockClusterInfoStore(t)
	pool := mockCluster.NewMockPool(t)

	expectedClusterInfo := database.ClusterInfo{
		ClusterID:     "test-cluster-id",
		ClusterConfig: "config",
		Region:        "us-west-1",
		Zone:          "us-west-1a",
		Provider:      "aws",
		Enable:        true,
		StorageClass:  "gp3",
	}

	clusterStore.EXPECT().ByClusterID(mock.Anything, "test-cluster-id").Return(expectedClusterInfo, nil)

	clusterComponent := &clusterComponentImpl{
		cfg:          &config.Config{},
		clusterStore: clusterStore,
		clusterPool:  pool,
	}

	result, err := clusterComponent.ByClusterID(ctx, "test-cluster-id")

	require.Nil(t, err)
	require.Equal(t, expectedClusterInfo.ClusterID, result.ClusterID)
}

func TestClusterComponent_ByClusterID_Error(t *testing.T) {
	ctx := context.TODO()
	clusterStore := mockdb.NewMockClusterInfoStore(t)
	pool := mockCluster.NewMockPool(t)

	clusterStore.EXPECT().ByClusterID(mock.Anything, "test-cluster-id").Return(database.ClusterInfo{}, fmt.Errorf("cluster not found"))

	clusterComponent := &clusterComponentImpl{
		cfg:          &config.Config{},
		clusterStore: clusterStore,
		clusterPool:  pool,
	}

	result, err := clusterComponent.ByClusterID(ctx, "test-cluster-id")

	require.Error(t, err)
	require.Equal(t, database.ClusterInfo{}, result)
}

func TestClusterComponent_GetResourceByID_Success(t *testing.T) {
	ctx := context.TODO()
	pool := mockCluster.NewMockPool(t)

	kubeClient := fake.NewClientset()
	knativeClient := knativefake.NewSimpleClientset()

	testCluster := &cluster.Cluster{
		CID:           "config",
		ID:            "test-cluster-id",
		Client:        kubeClient,
		KnativeClient: knativeClient,
		ConnectMode:   types.ConnectModeInCluster,
		Region:        "us-west-1",
		StorageClass:  "gp3",
	}

	pool.EXPECT().GetClusterByID(mock.Anything, "test-cluster-id").Return(testCluster, nil)

	clusterComponent := &clusterComponentImpl{
		cfg:          &config.Config{},
		clusterStore: mockdb.NewMockClusterInfoStore(t),
		clusterPool:  pool,
	}

	resourceStatus, nodeResources, err := clusterComponent.GetResourceByID(ctx, "test-cluster-id")

	require.Nil(t, err)
	require.NotEmpty(t, resourceStatus)
	require.NotNil(t, nodeResources)
}

func TestClusterComponent_GetResourceByID_NotFound(t *testing.T) {
	ctx := context.TODO()
	pool := mockCluster.NewMockPool(t)

	pool.EXPECT().GetClusterByID(mock.Anything, "non-existent-id").Return(nil, fmt.Errorf("cluster not found"))

	clusterComponent := &clusterComponentImpl{
		cfg:          &config.Config{},
		clusterStore: mockdb.NewMockClusterInfoStore(t),
		clusterPool:  pool,
	}

	resourceStatus, nodeResources, err := clusterComponent.GetResourceByID(ctx, "non-existent-id")

	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to find cluster")
	require.Empty(t, resourceStatus)
	require.Nil(t, nodeResources)
}

func TestClusterComponent_collectResourceByID_Success(t *testing.T) {
	ctx := context.TODO()
	clusterStore := mockdb.NewMockClusterInfoStore(t)
	pool := mockCluster.NewMockPool(t)

	clusterInfo := database.ClusterInfo{
		ClusterID:     "test-cluster-id",
		ClusterConfig: "config",
		Region:        "us-west-1",
		Zone:          "us-west-1a",
		Provider:      "aws",
		Enable:        true,
		StorageClass:  "gp3",
	}

	kubeClient := fake.NewClientset()
	knativeClient := knativefake.NewSimpleClientset()

	testCluster := &cluster.Cluster{
		CID:           "config",
		ID:            "test-cluster-id",
		Client:        kubeClient,
		KnativeClient: knativeClient,
		ConnectMode:   types.ConnectModeInCluster,
		Region:        "us-west-1",
		StorageClass:  "gp3",
	}

	clusterStore.EXPECT().ByClusterID(mock.Anything, "test-cluster-id").Return(clusterInfo, nil)
	pool.EXPECT().GetClusterByID(mock.Anything, "test-cluster-id").Return(testCluster, nil)

	clusterComponent := &clusterComponentImpl{
		cfg:          &config.Config{},
		clusterStore: clusterStore,
		clusterPool:  pool,
	}

	result, err := clusterComponent.collectResourceByID(ctx, "test-cluster-id")

	require.Nil(t, err)
	require.NotNil(t, result)
	require.Equal(t, "test-cluster-id", result.ClusterID)
	require.Equal(t, "us-west-1", result.Region)
	require.Equal(t, "us-west-1a", result.Zone)
	require.Equal(t, "aws", result.Provider)
	require.Equal(t, "gp3", result.StorageClass)
	require.True(t, result.Enable)
	// Substrate is off in the default config, and the key is always sent
	// so a disabled runner overwrites a stale "true".
	require.Equal(t, "false", result.VXPUConfig[types.ClusterCFGSubstrateEnabledKey])
}

func TestClusterComponent_collectResourceByID_GetClusterInfoError(t *testing.T) {
	ctx := context.TODO()
	clusterStore := mockdb.NewMockClusterInfoStore(t)
	pool := mockCluster.NewMockPool(t)

	clusterStore.EXPECT().ByClusterID(mock.Anything, "test-cluster-id").Return(database.ClusterInfo{}, fmt.Errorf("database error"))

	clusterComponent := &clusterComponentImpl{
		cfg:          &config.Config{},
		clusterStore: clusterStore,
		clusterPool:  pool,
	}

	result, err := clusterComponent.collectResourceByID(ctx, "test-cluster-id")

	require.Error(t, err)
	require.Nil(t, result)
	require.Contains(t, err.Error(), "failed to get cluster by clusterId")
}

func TestClusterComponent_collectResourceByID_GetResourceError(t *testing.T) {
	ctx := context.TODO()
	clusterStore := mockdb.NewMockClusterInfoStore(t)
	pool := mockCluster.NewMockPool(t)

	clusterInfo := database.ClusterInfo{
		ClusterID:     "test-cluster-id",
		ClusterConfig: "config",
		Region:        "us-west-1",
		Zone:          "us-west-1a",
		Provider:      "aws",
		Enable:        true,
		StorageClass:  "gp3",
	}

	clusterStore.EXPECT().ByClusterID(mock.Anything, "test-cluster-id").Return(clusterInfo, nil)
	pool.EXPECT().GetClusterByID(mock.Anything, "test-cluster-id").Return(nil, fmt.Errorf("cluster not found"))

	clusterComponent := &clusterComponentImpl{
		cfg:          &config.Config{},
		clusterStore: clusterStore,
		clusterPool:  pool,
	}

	result, err := clusterComponent.collectResourceByID(ctx, "test-cluster-id")

	require.Error(t, err)
	require.Nil(t, result)
	require.Contains(t, err.Error(), "failed to collect cluster physical resource")
}

func TestClusterComponent_collectAllClusters_Success(t *testing.T) {
	ctx := context.TODO()
	clusterStore := mockdb.NewMockClusterInfoStore(t)
	pool := mockCluster.NewMockPool(t)

	clusterInfo1 := database.ClusterInfo{
		ClusterID:     "cluster-1",
		ClusterConfig: "config1",
		Region:        "us-west-1",
		Zone:          "us-west-1a",
		Provider:      "aws",
		Enable:        true,
		StorageClass:  "gp3",
	}

	clusterInfo2 := database.ClusterInfo{
		ClusterID:     "cluster-2",
		ClusterConfig: "config2",
		Region:        "us-east-1",
		Zone:          "us-east-1a",
		Provider:      "gcp",
		Enable:        true,
		StorageClass:  "standard",
	}

	kubeClient := fake.NewClientset()
	knativeClient := knativefake.NewSimpleClientset()

	testCluster1 := &cluster.Cluster{
		CID:           "config1",
		ID:            "cluster-1",
		Client:        kubeClient,
		KnativeClient: knativeClient,
		ConnectMode:   types.ConnectModeInCluster,
		Region:        "us-west-1",
		StorageClass:  "gp3",
	}

	testCluster2 := &cluster.Cluster{
		CID:           "config2",
		ID:            "cluster-2",
		Client:        kubeClient,
		KnativeClient: knativeClient,
		ConnectMode:   types.ConnectModeInCluster,
		Region:        "us-east-1",
		StorageClass:  "standard",
	}

	pool.EXPECT().GetAllCluster().Return([]*cluster.Cluster{testCluster1, testCluster2})
	clusterStore.EXPECT().ByClusterID(mock.Anything, "cluster-1").Return(clusterInfo1, nil)
	clusterStore.EXPECT().ByClusterID(mock.Anything, "cluster-2").Return(clusterInfo2, nil)
	pool.EXPECT().GetClusterByID(mock.Anything, "cluster-1").Return(testCluster1, nil)
	pool.EXPECT().GetClusterByID(mock.Anything, "cluster-2").Return(testCluster2, nil)

	clusterComponent := &clusterComponentImpl{
		cfg:          &config.Config{},
		clusterStore: clusterStore,
		clusterPool:  pool,
	}

	result := clusterComponent.collectAllClusters(ctx)

	require.NotNil(t, result)
	require.Len(t, result, 2)
	require.Equal(t, "cluster-1", result[0].ClusterID)
	require.Equal(t, "cluster-2", result[1].ClusterID)
}

func TestClusterComponent_collectAllClusters_ErrorContinue(t *testing.T) {
	ctx := context.TODO()
	clusterStore := mockdb.NewMockClusterInfoStore(t)
	pool := mockCluster.NewMockPool(t)

	clusterInfo1 := database.ClusterInfo{
		ClusterID:     "cluster-1",
		ClusterConfig: "config1",
		Region:        "us-west-1",
		Zone:          "us-west-1a",
		Provider:      "aws",
		Enable:        true,
		StorageClass:  "gp3",
	}

	kubeClient := fake.NewClientset()
	knativeClient := knativefake.NewSimpleClientset()

	testCluster1 := &cluster.Cluster{
		CID:           "config1",
		ID:            "cluster-1",
		Client:        kubeClient,
		KnativeClient: knativeClient,
		ConnectMode:   types.ConnectModeInCluster,
		Region:        "us-west-1",
		StorageClass:  "gp3",
	}

	testCluster2 := &cluster.Cluster{
		CID:           "config2",
		ID:            "cluster-2",
		Client:        kubeClient,
		KnativeClient: knativeClient,
		ConnectMode:   types.ConnectModeInCluster,
		Region:        "us-east-1",
		StorageClass:  "standard",
	}

	pool.EXPECT().GetAllCluster().Return([]*cluster.Cluster{testCluster1, testCluster2})
	clusterStore.EXPECT().ByClusterID(mock.Anything, "cluster-1").Return(clusterInfo1, nil)
	clusterStore.EXPECT().ByClusterID(mock.Anything, "cluster-2").Return(database.ClusterInfo{}, fmt.Errorf("not found"))
	pool.EXPECT().GetClusterByID(mock.Anything, "cluster-1").Return(testCluster1, nil)
	// pool.EXPECT().GetClusterByID(mock.Anything, "cluster-2").Return(nil, fmt.Errorf("not found"))

	clusterComponent := &clusterComponentImpl{
		cfg:          &config.Config{},
		clusterStore: clusterStore,
		clusterPool:  pool,
	}

	result := clusterComponent.collectAllClusters(ctx)

	require.NotNil(t, result)
	require.Len(t, result, 1)
	require.Equal(t, "cluster-1", result[0].ClusterID)
}

// webhookEventRecorder captures heartbeat events pushed by the component so
// tests can assert the report reason chain.
type webhookEventRecorder struct {
	mu      sync.Mutex
	reasons []string
}

func (r *webhookEventRecorder) handler(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	event := types.WebHookRecvEvent{}
	if err := json.Unmarshal(body, &event); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	r.mu.Lock()
	r.reasons = append(r.reasons, event.Reason)
	r.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (r *webhookEventRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.reasons...)
}

func newFastReportTestComponent(t *testing.T, clusterStore database.ClusterInfoStore, pool cluster.Pool, endpoint string) *clusterComponentImpl {
	t.Helper()
	cfg := &config.Config{}
	cfg.Runner.WebHookEndpoint = endpoint
	return &clusterComponentImpl{
		cfg:          cfg,
		clusterStore: clusterStore,
		clusterPool:  pool,
		reportStates: make(map[string]*fastReportState),
	}
}

func TestClusterComponent_TriggerReport_DelayedRescan(t *testing.T) {
	recorder := &webhookEventRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(recorder.handler))
	defer srv.Close()

	clusterStore := mockdb.NewMockClusterInfoStore(t)
	pool := mockCluster.NewMockPool(t)
	testCluster := &cluster.Cluster{
		CID:           "config",
		ID:            "test-cluster-id",
		Client:        fake.NewClientset(),
		KnativeClient: knativefake.NewSimpleClientset(),
	}
	clusterStore.EXPECT().ByClusterID(mock.Anything, "test-cluster-id").Return(database.ClusterInfo{
		ClusterID: "test-cluster-id",
		Enable:    true,
	}, nil).Times(2)
	pool.EXPECT().GetClusterByID(mock.Anything, "test-cluster-id").Return(testCluster, nil).Times(2)

	c := newFastReportTestComponent(t, clusterStore, pool, srv.URL)

	oldDelay := fastReportRescanDelay
	fastReportRescanDelay = 50 * time.Millisecond
	t.Cleanup(func() { fastReportRescanDelay = oldDelay })

	c.TriggerReport("test-cluster-id", types.HeartbeatReasonStopService)

	// the initial report plus exactly one delayed rescan must be pushed, and
	// the rescan must not schedule another one (chain stays finite)
	require.Eventually(t, func() bool {
		reasons := recorder.snapshot()
		return len(reasons) >= 2 &&
			reasons[0] == types.HeartbeatReasonStopService &&
			reasons[1] == types.HeartbeatReasonStopService+"_rescan"
	}, 5*time.Second, 20*time.Millisecond)

	require.Never(t, func() bool {
		return len(recorder.snapshot()) > 2
	}, 300*time.Millisecond, 50*time.Millisecond)

	// report slot must be released after the chain finishes
	require.Eventually(t, func() bool {
		c.reportMu.Lock()
		defer c.reportMu.Unlock()
		state := c.reportStates["test-cluster-id"]
		return state != nil && !state.inflight && !state.pending
	}, 5*time.Second, 20*time.Millisecond)
}

func TestClusterComponent_TriggerReport_BlockedCollection_ReleasesSlot(t *testing.T) {
	clusterStore := mockdb.NewMockClusterInfoStore(t)
	pool := mockCluster.NewMockPool(t)
	c := newFastReportTestComponent(t, clusterStore, pool, "http://127.0.0.1:0")

	oldTimeout := fastReportTimeout
	fastReportTimeout = 100 * time.Millisecond
	t.Cleanup(func() { fastReportTimeout = oldTimeout })

	// the first collection blocks until its context deadline fires, which
	// verifies the report budget propagates into the collection requests
	blocked := make(chan struct{})
	clusterStore.EXPECT().ByClusterID(mock.Anything, "test-cluster-id").
		RunAndReturn(func(ctx context.Context, id string) (database.ClusterInfo, error) {
			close(blocked)
			<-ctx.Done()
			return database.ClusterInfo{}, ctx.Err()
		}).Times(1)

	c.TriggerReport("test-cluster-id", types.HeartbeatReasonStopService)

	// wait until the blocked call started, then for the slot to be released
	// by the deadline instead of staying inflight forever
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("collection was never started")
	}
	require.Eventually(t, func() bool {
		c.reportMu.Lock()
		defer c.reportMu.Unlock()
		state := c.reportStates["test-cluster-id"]
		return state != nil && !state.inflight
	}, 5*time.Second, 20*time.Millisecond)

	// a follow-up trigger must start a fresh report instead of queueing
	// forever behind the stuck slot
	secondCall := make(chan struct{})
	clusterStore.EXPECT().ByClusterID(mock.Anything, "test-cluster-id").
		Return(database.ClusterInfo{}, fmt.Errorf("stop here")).
		Times(1).
		Run(func(args mock.Arguments) { close(secondCall) })
	c.TriggerReport("test-cluster-id", types.HeartbeatReasonPurgeService)

	select {
	case <-secondCall:
	case <-time.After(5 * time.Second):
		t.Fatal("follow-up report never started after the slot was released")
	}
	// wait until the follow-up report finishes so mock expectations settle
	require.Eventually(t, func() bool {
		c.reportMu.Lock()
		defer c.reportMu.Unlock()
		state := c.reportStates["test-cluster-id"]
		return state != nil && !state.inflight
	}, 5*time.Second, 10*time.Millisecond)
}
