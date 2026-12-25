package component

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	prometheus_mock "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/prometheus"
	mock_rpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	deployer "opencsg.com/csghub-server/builder/deploy"
	deploycommon "opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/prometheus"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

var defaultTestMetrics = metricNames{
	cpuUsage:       "container_cpu_usage_seconds_total",
	cpuLimit:       "kube_pod_container_resource_limits",
	memoryUsage:    "container_memory_usage_bytes",
	requestCount:   "revision_request_count",
	requestLatency: "revision_app_request_latencies_bucket",
	metricKeys:     []string{"pod", "service_name", "namespace", "response_code_class", "le"},
}

// TestMonitor_DeployPermissions verifies that deployment ownership and resource checks apply to all roles.
func TestMonitor_DeployPermissions(t *testing.T) {
	const userID, repoID = 7, 8
	for _, tc := range []struct {
		name, role            string
		superAdmin            bool
		ownerID, deployRepoID int64
		instance              string
		wantError             string
		allowed               bool
	}{
		{name: "module administrator denied", role: "asset_admin", ownerID: 99, deployRepoID: repoID, instance: "service-pod"},
		{name: "legacy administrator denied", role: "admin", ownerID: 99, deployRepoID: repoID, instance: "service-pod"},
		{name: "module administrator owns deployment", role: "asset_admin", ownerID: userID, deployRepoID: repoID, instance: "service-pod", allowed: true},
		{name: "global administrator denied", role: "maintainer", superAdmin: true, ownerID: 99, deployRepoID: repoID, instance: "service-pod"},
		{name: "global administrator owns deployment", role: "maintainer", superAdmin: true, ownerID: userID, deployRepoID: repoID, instance: "service-pod", allowed: true},
		{name: "owner with wrong repository", superAdmin: true, ownerID: userID, deployRepoID: 10, instance: "service-pod", wantError: "invalid deploy id"},
		{name: "owner with wrong instance", superAdmin: true, ownerID: userID, deployRepoID: repoID, instance: "other-pod", wantError: "invalid instance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			userClient := mock_rpc.NewMockUserSvcClient(t)
			repoStore := mockdb.NewMockRepoStore(t)
			deployStore := mockdb.NewMockDeployTaskStore(t)
			userClient.EXPECT().GetUserInfo(ctx, "alice", "alice").Return(&rpc.User{
				ID: userID, Username: "alice", Roles: []string{tc.role}, SuperAdmin: tc.superAdmin,
			}, nil).Once()
			req := &types.MonitorReq{CurrentUser: "alice", RepoType: types.SpaceRepo, Namespace: "team", Name: "space", DeployID: 9, Instance: tc.instance}
			repoStore.EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(&database.Repository{ID: repoID}, nil).Once()
			deployStore.EXPECT().GetDeployByID(ctx, req.DeployID).Return(&database.Deploy{ID: 9, RepoID: tc.deployRepoID, UserID: tc.ownerID, SvcName: "service"}, nil).Once()
			monitor := &monitorComponentImpl{userSvcClient: userClient, repoStore: repoStore, deployTaskStore: deployStore, k8sNameSpace: "spaces"}
			allowed, err, namespace, container := monitor.hasPermissionForDeploy(ctx, req)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.allowed, allowed)
			if allowed {
				require.Equal(t, "spaces", namespace)
				require.NotEmpty(t, container)
			}
		})
	}
}

func TestMonitorComponent_getMetrics(t *testing.T) {
	m := &monitorComponentImpl{
		metrics: defaultTestMetrics,
	}

	tests := []struct {
		name     string
		input    map[string]string
		expected map[string]string
	}{
		{
			name: "default metric keys - all present",
			input: map[string]string{
				"pod":                 "my-pod",
				"service_name":        "my-service",
				"namespace":           "my-ns",
				"response_code_class": "2xx",
				"le":                  "0.5",
			},
			expected: map[string]string{
				"pod":                 "my-pod",
				"instance":            "my-pod",
				"service_name":        "my-service",
				"namespace":           "my-ns",
				"response_code_class": "2xx",
				"le":                  "0.5",
			},
		},
		{
			name: "pod key adds instance alias",
			input: map[string]string{
				"pod":       "my-pod",
				"namespace": "my-ns",
			},
			expected: map[string]string{
				"pod":       "my-pod",
				"instance":  "my-pod",
				"namespace": "my-ns",
			},
		},
		{
			name: "missing keys are skipped",
			input: map[string]string{
				"pod":       "my-pod",
				"le":        "0.5",
				"other_key": "other_value",
			},
			expected: map[string]string{
				"pod":      "my-pod",
				"instance": "my-pod",
				"le":       "0.5",
			},
		},
		{
			name:     "empty input returns empty result",
			input:    map[string]string{},
			expected: map[string]string{},
		},
		{
			name: "extra keys not in metricKeys are ignored",
			input: map[string]string{
				"pod":       "my-pod",
				"container": "user-container",
				"unused":    "val",
			},
			expected: map[string]string{
				"pod":      "my-pod",
				"instance": "my-pod",
			},
		},
		{
			name: "no pod key - no instance alias",
			input: map[string]string{
				"namespace": "my-ns",
				"le":        "0.5",
			},
			expected: map[string]string{
				"namespace": "my-ns",
				"le":        "0.5",
			},
		},
		{
			name: "custom metricKeys - only specified keys extracted",
			input: map[string]string{
				"pod":       "my-pod",
				"namespace": "my-ns",
				"le":        "0.5",
			},
			expected: map[string]string{
				"pod":       "my-pod",
				"instance":  "my-pod",
				"namespace": "my-ns",
			},
		},
	}

	for idx, tc := range tests {
		if idx == 6 {
			m2 := &monitorComponentImpl{
				metrics: metricNames{
					metricKeys: []string{"pod", "namespace"},
				},
			}
			result := m2.getMetrics(tc.input)
			require.Equal(t, tc.expected, result, "test case: %s", tc.name)
			continue
		}
		result := m.getMetrics(tc.input)
		require.Equal(t, tc.expected, result, "test case: %s", tc.name)
	}
}

func NewTestMonitorComponent(cfg *config.Config,
	client prometheus.PrometheusClient,
	usc rpc.UserSvcClient,
	deployTaskStore database.DeployTaskStore,
	repoStore database.RepoStore,
	workflowStore database.ArgoWorkFlowStore,
	deployer deployer.Deployer,
	metrics metricNames,
) (MonitorComponent, error) {
	return &monitorComponentImpl{
		k8sNameSpace:    cfg.Cluster.SpaceNamespace,
		client:          client,
		userSvcClient:   usc,
		deployTaskStore: deployTaskStore,
		repoStore:       repoStore,
		workflowStore:   workflowStore,
		deployer:        deployer,
		metrics:         metrics,
	}, nil
}

func TestMonitor_RequestLatency(t *testing.T) {
	ctx := context.TODO()

	req := &types.MonitorReq{
		CurrentUser:  "user",
		Namespace:    "ns",
		Name:         "n",
		RepoType:     types.SpaceRepo,
		DeployID:     1,
		Instance:     "test-instance",
		LastDuration: "30m",
	}

	cfg := &config.Config{}

	usc := mock_rpc.NewMockUserSvcClient(t)
	client := prometheus_mock.NewMockPrometheusClient(t)
	deployTaskStore := mockdb.NewMockDeployTaskStore(t)
	repoStore := mockdb.NewMockRepoStore(t)

	usc.EXPECT().GetUserInfo(ctx, req.CurrentUser, req.CurrentUser).Return(&rpc.User{
		ID:       1,
		Username: req.CurrentUser,
		Roles:    []string{"person"},
	}, nil)

	repoStore.EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(&database.Repository{
		ID: 1,
	}, nil)

	deployTaskStore.EXPECT().GetDeployByID(ctx, req.DeployID).Return(&database.Deploy{
		ID:      1,
		RepoID:  1,
		SvcName: "test",
		UserID:  1,
	}, nil)

	query := fmt.Sprintf("sum by (le) (increase(%s{pod_name='%s',namespace='%s'}[%s]))",
		"revision_app_request_latencies_bucket", req.Instance, "", req.LastDuration)

	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{
			ResultType: "vector",
			Result: []types.PrometheusResult{
				{
					Metric: map[string]string{
						"le": "0.005",
					},
					Value: []any{
						1678617600.0,
						"100",
					},
				},
			},
		},
	}, nil)

	mon, err := NewTestMonitorComponent(cfg, client, usc, deployTaskStore, repoStore, nil, nil, defaultTestMetrics)
	require.Nil(t, err)

	resp, err := mon.RequestLatency(ctx, req)
	require.Nil(t, err)
	require.Equal(t, resp, &types.MonitorRequestLatencyResp{
		ResultType: "vector",
		Result: []types.MonitorData{
			{
				Metric: map[string]string{
					"le": "0.005",
				},
				Value: types.MonitorValue{
					Timestamp: 1678617600.0,
					Value:     100,
				},
			},
		},
	})
}

func TestMonitor_RequestCount(t *testing.T) {
	ctx := context.TODO()

	req := &types.MonitorReq{
		CurrentUser:  "user",
		Namespace:    "ns",
		Name:         "n",
		RepoType:     types.SpaceRepo,
		DeployID:     1,
		Instance:     "test-instance",
		LastDuration: "30m",
	}

	cfg := &config.Config{}

	usc := mock_rpc.NewMockUserSvcClient(t)
	client := prometheus_mock.NewMockPrometheusClient(t)
	deployTaskStore := mockdb.NewMockDeployTaskStore(t)
	repoStore := mockdb.NewMockRepoStore(t)

	usc.EXPECT().GetUserInfo(ctx, req.CurrentUser, req.CurrentUser).Return(&rpc.User{
		ID:       1,
		Username: req.CurrentUser,
		Roles:    []string{"person"},
	}, nil)

	repoStore.EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(&database.Repository{
		ID: 1,
	}, nil)

	deployTaskStore.EXPECT().GetDeployByID(ctx, req.DeployID).Return(&database.Deploy{
		ID:      1,
		RepoID:  1,
		SvcName: "test",
		UserID:  1,
	}, nil)

	query := fmt.Sprintf("avg_over_time(revision_request_count{pod_name='%s',namespace='%s'}[%s:])[%s:%s]",
		req.Instance, "", req.LastDuration, req.LastDuration, req.TimeRange)

	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{
			ResultType: "vector",
			Result: []types.PrometheusResult{
				{
					Metric: map[string]string{
						"le": "200",
					},
					Values: [][]any{
						{
							1678617600.0,
							"100",
						},
					},
				},
			},
		},
	}, nil)

	mon, err := NewTestMonitorComponent(cfg, client, usc, deployTaskStore, repoStore, nil, nil, defaultTestMetrics)
	require.Nil(t, err)

	resp, err := mon.RequestCount(ctx, req)
	require.Nil(t, err)
	require.Equal(t, resp, &types.MonitorRequestCountResp{
		ResultType: "vector",
		Result: []types.MonitorData{
			{
				Metric: map[string]string{
					"le": "200",
				},
				Values: []types.MonitorValue{
					{
						Timestamp: 1678617600,
						Value:     0,
					},
				},
			},
		},
		TotalRequestCount: 0,
	})

}

func TestMonitor_MemoryUsage(t *testing.T) {
	ctx := context.TODO()

	req := &types.MonitorReq{
		CurrentUser:  "user",
		Namespace:    "ns",
		Name:         "n",
		RepoType:     types.SpaceRepo,
		DeployID:     1,
		Instance:     "test-instance",
		LastDuration: "30m",
	}

	cfg := &config.Config{}

	usc := mock_rpc.NewMockUserSvcClient(t)
	client := prometheus_mock.NewMockPrometheusClient(t)
	deployTaskStore := mockdb.NewMockDeployTaskStore(t)
	repoStore := mockdb.NewMockRepoStore(t)

	usc.EXPECT().GetUserInfo(ctx, req.CurrentUser, req.CurrentUser).Return(&rpc.User{
		ID:       1,
		Username: req.CurrentUser,
		Roles:    []string{"person"},
	}, nil)

	repoStore.EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(&database.Repository{
		ID: 1,
	}, nil)

	deployTaskStore.EXPECT().GetDeployByID(ctx, req.DeployID).Return(&database.Deploy{
		ID:      1,
		RepoID:  1,
		SvcName: "test",
		UserID:  1,
	}, nil)

	query := fmt.Sprintf("avg_over_time(container_memory_usage_bytes{pod='%s',namespace='%s',container='user-container'}[%s:])[%s:%s]",
		req.Instance, "", req.LastDuration, req.LastDuration, req.TimeRange)

	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{
			ResultType: "vector",
			Result: []types.PrometheusResult{
				{
					Metric: map[string]string{
						"pod": "test-instance",
					},
					Values: [][]any{
						{
							1678617600.0,
							(1024 * 1024 * 1024),
						},
					},
				},
			},
		},
	}, nil)

	mon, err := NewTestMonitorComponent(cfg, client, usc, deployTaskStore, repoStore, nil, nil, defaultTestMetrics)
	require.Nil(t, err)

	resp, err := mon.MemoryUsage(ctx, req)
	require.Nil(t, err)
	require.Equal(t, resp, &types.MonitorMemoryResp{
		ResultType: "vector",
		Result: []types.MonitorData{
			{
				Metric: map[string]string{
					"pod":      "test-instance",
					"instance": "test-instance",
				},
				Values: []types.MonitorValue{
					{
						Timestamp: 1678617600.0,
						Value:     1,
					},
				},
			},
		},
	})
}

func TestMonitor_MemoryUsage_Evaluation(t *testing.T) {
	ctx := context.TODO()

	req := &types.MonitorReq{
		CurrentUser:  "user",
		Namespace:    "ns",
		Name:         "n",
		RepoType:     types.SpaceRepo,
		DeployType:   "evaluation",
		DeployID:     1,
		Instance:     "test-instance",
		LastDuration: "30m",
	}

	cfg := &config.Config{}

	usc := mock_rpc.NewMockUserSvcClient(t)
	client := prometheus_mock.NewMockPrometheusClient(t)
	deployTaskStore := mockdb.NewMockDeployTaskStore(t)
	repoStore := mockdb.NewMockRepoStore(t)
	mockWorkflowStore := mockdb.NewMockArgoWorkFlowStore(t)

	usc.EXPECT().GetUserByName(ctx, req.CurrentUser).Return(&types.User{
		ID:       1,
		Username: req.CurrentUser,
		UUID:     "user-uuid-1",
		Roles:    []string{"person"},
	}, nil)
	mockWorkflowStore.EXPECT().FindByID(ctx, req.DeployID).Return(database.ArgoWorkflow{
		ID:        1,
		Username:  "user",
		UserUUID:  "user-uuid-1",
		TaskId:    "test-instance",
		Namespace: "",
	}, nil)
	usc.EXPECT().GetNameSpaceInfoByUUID(ctx, "user-uuid-1").Return(&rpc.Namespace{
		Path:   "user",
		NSType: "user",
		User:   rpc.User{ID: 1},
	}, nil)

	query := fmt.Sprintf("avg_over_time(container_memory_usage_bytes{pod='%s',namespace='%s',container='main'}[%s:])[%s:%s]",
		req.Instance, "", req.LastDuration, req.LastDuration, req.TimeRange)

	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{
			ResultType: "vector",
			Result: []types.PrometheusResult{
				{
					Metric: map[string]string{
						"pod": "test-instance",
					},
					Values: [][]any{
						{
							1678617600.0,
							(1024 * 1024 * 1024),
						},
					},
				},
			},
		},
	}, nil)

	mon, err := NewTestMonitorComponent(cfg, client, usc, deployTaskStore, repoStore, mockWorkflowStore, nil, defaultTestMetrics)
	require.Nil(t, err)

	resp, err := mon.MemoryUsage(ctx, req)
	require.Nil(t, err)
	require.Equal(t, resp, &types.MonitorMemoryResp{
		ResultType: "vector",
		Result: []types.MonitorData{
			{
				Metric: map[string]string{
					"pod":      "test-instance",
					"instance": "test-instance",
				},
				Values: []types.MonitorValue{
					{
						Timestamp: 1678617600.0,
						Value:     1,
					},
				},
			},
		},
	})
}

func TestMonitor_CPUUsage(t *testing.T) {
	ctx := context.TODO()

	req := &types.MonitorReq{
		CurrentUser:  "user",
		Namespace:    "ns",
		Name:         "n",
		RepoType:     types.SpaceRepo,
		DeployID:     1,
		Instance:     "test-instance",
		LastDuration: "30m",
	}

	cfg := &config.Config{}

	usc := mock_rpc.NewMockUserSvcClient(t)
	client := prometheus_mock.NewMockPrometheusClient(t)
	deployTaskStore := mockdb.NewMockDeployTaskStore(t)
	repoStore := mockdb.NewMockRepoStore(t)

	usc.EXPECT().GetUserInfo(ctx, req.CurrentUser, req.CurrentUser).Return(&rpc.User{
		ID:       1,
		Username: req.CurrentUser,
		Roles:    []string{"person"},
	}, nil)

	repoStore.EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(&database.Repository{
		ID: 1,
	}, nil)

	deployTaskStore.EXPECT().GetDeployByID(ctx, req.DeployID).Return(&database.Deploy{
		ID:      1,
		RepoID:  1,
		SvcName: "test",
		UserID:  1,
	}, nil)

	query := fmt.Sprintf("kube_pod_container_resource_limits{pod='%s',namespace='%s',resource='cpu'}", req.Instance, "")

	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{
			ResultType: "vector",
			Result: []types.PrometheusResult{
				{
					Metric: map[string]string{
						"pod": "test-instance",
					},
					Value: []any{
						1678617600.0,
						"1",
					},
				},
			},
		},
	}, nil)

	query = fmt.Sprintf("avg_over_time(rate(container_cpu_usage_seconds_total{pod='%s',namespace='%s',container='user-container'}[1m])[%s:])[%s:%s]", req.Instance, "", req.LastDuration, req.LastDuration, req.TimeRange)

	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{
			ResultType: "vector",
			Result: []types.PrometheusResult{
				{
					Metric: map[string]string{
						"pod": "test-instance",
					},
					Values: [][]any{
						{
							1678617600.0,
							"1",
						},
					},
				},
			},
		},
	}, nil)

	mon, err := NewTestMonitorComponent(cfg, client, usc, deployTaskStore, repoStore, nil, nil, defaultTestMetrics)
	require.Nil(t, err)

	resp, err := mon.CPUUsage(ctx, req)
	require.Nil(t, err)
	require.Equal(t, resp, &types.MonitorCPUResp{
		ResultType: "vector",
		Result: []types.MonitorData{
			{
				Metric: map[string]string{
					"pod":      "test-instance",
					"instance": "test-instance",
				},
				Values: []types.MonitorValue{
					{
						Timestamp: 1678617600.0,
						Value:     100,
					},
				},
			},
		},
	})
}

func TestMonitor_CPUUsage_NoLimit(t *testing.T) {
	ctx := context.TODO()

	req := &types.MonitorReq{
		CurrentUser:  "user",
		Namespace:    "ns",
		Name:         "n",
		RepoType:     types.SpaceRepo,
		DeployID:     1,
		Instance:     "test-instance",
		LastDuration: "30m",
	}

	cfg := &config.Config{}

	usc := mock_rpc.NewMockUserSvcClient(t)
	client := prometheus_mock.NewMockPrometheusClient(t)
	deployTaskStore := mockdb.NewMockDeployTaskStore(t)
	repoStore := mockdb.NewMockRepoStore(t)

	usc.EXPECT().GetUserInfo(ctx, req.CurrentUser, req.CurrentUser).Return(&rpc.User{
		ID:       1,
		Username: req.CurrentUser,
		Roles:    []string{"person"},
	}, nil)
	repoStore.EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(&database.Repository{
		ID: 1,
	}, nil)
	deployTaskStore.EXPECT().GetDeployByID(ctx, req.DeployID).Return(&database.Deploy{
		ID:      1,
		RepoID:  1,
		SvcName: "test",
		UserID:  1,
	}, nil)

	// the limit query finds nothing
	query := fmt.Sprintf("kube_pod_container_resource_limits{pod='%s',namespace='%s',resource='cpu'}", req.Instance, "")
	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{ResultType: "vector"},
	}, nil)

	query = fmt.Sprintf("avg_over_time(rate(container_cpu_usage_seconds_total{pod='%s',namespace='%s',container='user-container'}[1m])[%s:])[%s:%s]", req.Instance, "", req.LastDuration, req.LastDuration, req.TimeRange)
	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{
			ResultType: "vector",
			Result: []types.PrometheusResult{
				{
					Metric: map[string]string{"pod": "test-instance"},
					Values: [][]any{{1678617600.0, "0.5"}},
				},
			},
		},
	}, nil)

	mon, err := NewTestMonitorComponent(cfg, client, usc, deployTaskStore, repoStore, nil, nil, defaultTestMetrics)
	require.Nil(t, err)

	resp, err := mon.CPUUsage(ctx, req)
	require.Nil(t, err)
	require.Len(t, resp.Result, 1)
	require.Len(t, resp.Result[0].Values, 1)
	v := resp.Result[0].Values[0].Value
	require.False(t, math.IsInf(v, 0) || math.IsNaN(v))
	require.GreaterOrEqual(t, v, 0.0)
	require.LessOrEqual(t, v, 100.0)
}

func TestMonitor_CPUUsage_Evaluation_WorkflowNamespace(t *testing.T) {
	ctx := context.TODO()

	req := &types.MonitorReq{
		CurrentUser:  "user",
		Namespace:    "ns",
		Name:         "n",
		RepoType:     types.SpaceRepo,
		DeployType:   "evaluation",
		DeployID:     1,
		Instance:     "test-instance",
		LastDuration: "30m",
	}

	// the space namespace differs from the workflow namespace
	cfg := &config.Config{}
	cfg.Cluster.SpaceNamespace = "spaces"

	usc := mock_rpc.NewMockUserSvcClient(t)
	client := prometheus_mock.NewMockPrometheusClient(t)
	deployTaskStore := mockdb.NewMockDeployTaskStore(t)
	repoStore := mockdb.NewMockRepoStore(t)
	mockWorkflowStore := mockdb.NewMockArgoWorkFlowStore(t)

	usc.EXPECT().GetUserByName(ctx, req.CurrentUser).Return(&types.User{
		ID:       1,
		Username: req.CurrentUser,
		UUID:     "user-uuid-1",
		Roles:    []string{"person"},
	}, nil)
	mockWorkflowStore.EXPECT().FindByID(ctx, req.DeployID).Return(database.ArgoWorkflow{
		ID:        1,
		Username:  "user",
		UserUUID:  "user-uuid-1",
		TaskId:    "test-instance",
		Namespace: "workflows",
	}, nil)
	usc.EXPECT().GetNameSpaceInfoByUUID(ctx, "user-uuid-1").Return(&rpc.Namespace{
		Path:   "user",
		NSType: "user",
		User:   rpc.User{ID: 1},
	}, nil)

	// limit query must use the workflow namespace, not the space namespace
	query := fmt.Sprintf("kube_pod_container_resource_limits{pod='%s',namespace='%s',resource='cpu'}", req.Instance, "workflows")
	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{
			ResultType: "vector",
			Result: []types.PrometheusResult{
				{
					Metric: map[string]string{"pod": "test-instance"},
					Value:  []any{1678617600.0, "2"},
				},
			},
		},
	}, nil)

	query = fmt.Sprintf("avg_over_time(rate(container_cpu_usage_seconds_total{pod='%s',namespace='%s',container='main'}[1m])[%s:])[%s:%s]", req.Instance, "workflows", req.LastDuration, req.LastDuration, req.TimeRange)
	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{
			ResultType: "vector",
			Result: []types.PrometheusResult{
				{
					Metric: map[string]string{"pod": "test-instance"},
					Values: [][]any{{1678617600.0, "0.5"}},
				},
			},
		},
	}, nil)

	mon, err := NewTestMonitorComponent(cfg, client, usc, deployTaskStore, repoStore, mockWorkflowStore, nil, defaultTestMetrics)
	require.Nil(t, err)

	resp, err := mon.CPUUsage(ctx, req)
	require.Nil(t, err)
	require.Len(t, resp.Result, 1)
	require.Len(t, resp.Result[0].Values, 1)
	require.InDelta(t, 25.0, resp.Result[0].Values[0].Value, 1e-9)
}

func TestMonitor_CPUUsage_Evaluation_InstanceMismatch(t *testing.T) {
	ctx := context.TODO()

	req := &types.MonitorReq{
		CurrentUser:  "user",
		Namespace:    "ns",
		Name:         "n",
		RepoType:     types.SpaceRepo,
		DeployType:   "evaluation",
		DeployID:     1,
		Instance:     "other-tenant-pod",
		LastDuration: "30m",
	}

	cfg := &config.Config{}

	usc := mock_rpc.NewMockUserSvcClient(t)
	client := prometheus_mock.NewMockPrometheusClient(t)
	deployTaskStore := mockdb.NewMockDeployTaskStore(t)
	repoStore := mockdb.NewMockRepoStore(t)
	mockWorkflowStore := mockdb.NewMockArgoWorkFlowStore(t)

	usc.EXPECT().GetUserByName(ctx, req.CurrentUser).Return(&types.User{
		ID:       1,
		Username: req.CurrentUser,
		UUID:     "user-uuid-1",
		Roles:    []string{"person"},
	}, nil)
	// The authorized workflow owns pod "test-instance"; the request targets a
	// pod of another workflow sharing the same namespace.
	mockWorkflowStore.EXPECT().FindByID(ctx, req.DeployID).Return(database.ArgoWorkflow{
		ID:        1,
		Username:  "user",
		UserUUID:  "user-uuid-1",
		TaskId:    "test-instance",
		Namespace: "workflows",
	}, nil)
	usc.EXPECT().GetNameSpaceInfoByUUID(ctx, "user-uuid-1").Return(&rpc.Namespace{
		Path:   "user",
		NSType: "user",
		User:   rpc.User{ID: 1},
	}, nil)

	mon, err := NewTestMonitorComponent(cfg, client, usc, deployTaskStore, repoStore, mockWorkflowStore, nil, defaultTestMetrics)
	require.Nil(t, err)

	_, err = mon.CPUUsage(ctx, req)
	require.ErrorContains(t, err, "does not belong to workflow")
	_, err = mon.MemoryUsage(ctx, req)
	require.ErrorContains(t, err, "does not belong to workflow")
}

func TestMonitor_CPUUsage_NonFiniteLimit(t *testing.T) {
	ctx := context.TODO()

	req := &types.MonitorReq{
		CurrentUser:  "user",
		Namespace:    "ns",
		Name:         "n",
		RepoType:     types.SpaceRepo,
		DeployID:     1,
		Instance:     "test-instance",
		LastDuration: "30m",
	}

	cfg := &config.Config{}

	usc := mock_rpc.NewMockUserSvcClient(t)
	client := prometheus_mock.NewMockPrometheusClient(t)
	deployTaskStore := mockdb.NewMockDeployTaskStore(t)
	repoStore := mockdb.NewMockRepoStore(t)

	usc.EXPECT().GetUserInfo(ctx, req.CurrentUser, req.CurrentUser).Return(&rpc.User{
		ID:       1,
		Username: req.CurrentUser,
		Roles:    []string{"person"},
	}, nil)
	repoStore.EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(&database.Repository{
		ID: 1,
	}, nil)
	deployTaskStore.EXPECT().GetDeployByID(ctx, req.DeployID).Return(&database.Deploy{
		ID:      1,
		RepoID:  1,
		SvcName: "test",
		UserID:  1,
	}, nil)

	// Prometheus can hand back non-finite numbers as strings; the limit is
	// unusable and the usage percent must fall back to a limit of 1.
	query := fmt.Sprintf("kube_pod_container_resource_limits{pod='%s',namespace='%s',resource='cpu'}", req.Instance, "")
	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{
			ResultType: "vector",
			Result: []types.PrometheusResult{
				{
					Metric: map[string]string{"pod": "test-instance"},
					Value:  []any{1678617600.0, "+Inf"},
				},
			},
		},
	}, nil)

	query = fmt.Sprintf("avg_over_time(rate(container_cpu_usage_seconds_total{pod='%s',namespace='%s',container='user-container'}[1m])[%s:])[%s:%s]", req.Instance, "", req.LastDuration, req.LastDuration, req.TimeRange)
	client.EXPECT().SerialData(url.QueryEscape(query), "").Return(&types.PrometheusResponse{
		Data: types.PrometheusData{
			ResultType: "vector",
			Result: []types.PrometheusResult{
				{
					Metric: map[string]string{"pod": "test-instance"},
					Values: [][]any{{1678617600.0, "0.5"}},
				},
			},
		},
	}, nil)

	mon, err := NewTestMonitorComponent(cfg, client, usc, deployTaskStore, repoStore, nil, nil, defaultTestMetrics)
	require.Nil(t, err)

	resp, err := mon.CPUUsage(ctx, req)
	require.Nil(t, err)
	require.Len(t, resp.Result, 1)
	require.Len(t, resp.Result[0].Values, 1)
	// 0.5 usage against the fallback limit of 1, not the +Inf limit.
	require.InDelta(t, 50.0, resp.Result[0].Values[0].Value, 1e-9)
}

func TestMonitor_DeployPermissions_SharedFinetune(t *testing.T) {
	ctx := context.Background()
	const granteeID, ownerID, repoID, deployID = int64(2), int64(1), int64(10), int64(21)

	setup := func(t *testing.T, deployType, status int) (*monitorComponentImpl, *mockcomp.MockInstanceShareComponent, *types.MonitorReq) {
		t.Helper()
		userClient := mock_rpc.NewMockUserSvcClient(t)
		repoStore := mockdb.NewMockRepoStore(t)
		deployStore := mockdb.NewMockDeployTaskStore(t)
		shareComp := mockcomp.NewMockInstanceShareComponent(t)

		req := &types.MonitorReq{
			CurrentUser: "chenxi",
			RepoType:    types.ModelRepo,
			Namespace:   "linzhou",
			Name:        "qwen",
			DeployID:    deployID,
			Instance:    "ft-svc-pod-0",
		}
		userClient.EXPECT().GetUserInfo(ctx, "chenxi", "chenxi").Return(&rpc.User{ID: granteeID, Username: "chenxi"}, nil).Once()
		repoStore.EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(&database.Repository{ID: repoID}, nil).Once()
		deployStore.EXPECT().GetDeployByID(ctx, deployID).Return(&database.Deploy{
			ID: deployID, RepoID: repoID, UserID: ownerID, Type: deployType, Status: status, SvcName: "ft-svc",
		}, nil).Once()

		mon := &monitorComponentImpl{
			userSvcClient:   userClient,
			repoStore:       repoStore,
			deployTaskStore: deployStore,
			instanceShare:   shareComp,
			k8sNameSpace:    "spaces",
		}
		return mon, shareComp, req
	}

	t.Run("active finetune share allowed", func(t *testing.T) {
		mon, shareComp, req := setup(t, types.FinetuneType, deploycommon.Running)
		shareComp.EXPECT().ResolveAccess(ctx, types.InstanceShareTypeFinetune, deployID, "chenxi").Return(types.InstanceShareResolveResult{
			Allowed: true,
			Access:  &types.InstanceShareAccess{IsShared: true, Permission: types.InstanceSharePermViewFinetune},
		}, nil).Once()

		allowed, err, ns, container := mon.hasPermissionForDeploy(ctx, req)
		require.NoError(t, err)
		require.True(t, allowed)
		require.Equal(t, "spaces", ns)
		require.NotEmpty(t, container)
	})

	t.Run("expired or revoked finetune share returns ErrInstanceShareExpiredOrRevoked", func(t *testing.T) {
		mon, shareComp, req := setup(t, types.FinetuneType, deploycommon.Running)
		shareComp.EXPECT().ResolveAccess(ctx, types.InstanceShareTypeFinetune, deployID, "chenxi").Return(types.InstanceShareResolveResult{
			Allowed:          false,
			ExpiredOrRevoked: true,
		}, nil).Once()

		_, err := mon.CPUUsage(ctx, req)
		require.ErrorIs(t, err, errorx.ErrInstanceShareExpiredOrRevoked)
	})

	t.Run("unshared finetune returns ErrForbidden", func(t *testing.T) {
		mon, shareComp, req := setup(t, types.FinetuneType, deploycommon.Running)
		shareComp.EXPECT().ResolveAccess(ctx, types.InstanceShareTypeFinetune, deployID, "chenxi").Return(types.InstanceShareResolveResult{}, nil).Once()

		_, err := mon.CPUUsage(ctx, req)
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("deleted finetune never falls back to share", func(t *testing.T) {
		mon, _, req := setup(t, types.FinetuneType, deploycommon.Deleted)
		allowed, err, _, _ := mon.hasPermissionForDeploy(ctx, req)
		require.NoError(t, err)
		require.False(t, allowed)
	})

	t.Run("endpoint and space metrics never fall back to share", func(t *testing.T) {
		for _, deployType := range []int{types.InferenceType, types.SpaceType} {
			mon, _, req := setup(t, deployType, deploycommon.Running)
			allowed, err, _, _ := mon.hasPermissionForDeploy(ctx, req)
			require.NoError(t, err)
			require.False(t, allowed)
		}
	})
}
