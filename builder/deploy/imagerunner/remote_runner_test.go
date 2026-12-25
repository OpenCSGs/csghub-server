package imagerunner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	runnerTypes "opencsg.com/csghub-server/runner/types"
)

// mockHTTPClient for intercepting HTTP requests
type mockHTTPClient struct {
	doFunc func(req *http.Request) (*http.Response, error)
}

func (m *mockHTTPClient) Do(req *http.Request) (*http.Response, error) {
	return m.doFunc(req)
}

func TestRemoteRunnerGetSandboxDecodesResponseEnvelope(t *testing.T) {
	expected := &runnerTypes.SandboxDetail{
		ID: "agent-alloc-1", Status: 5,
		Annotations: map[string]string{"agent_allocation_id": "1"},
	}
	runner := &RemoteRunner{
		remote: &url.URL{Scheme: "http", Host: "runner.example.com"},
		config: common.DeployConfig{APIKey: "runner-token"},
		client: &mockHTTPClient{doFunc: func(req *http.Request) (*http.Response, error) {
			require.Equal(t, "/api/v1/sandboxes", req.URL.Path)
			require.Equal(t, "agent-alloc-1", req.URL.Query().Get("sandbox_name"))
			require.Equal(t, "Bearer runner-token", req.Header.Get("Authorization"))
			body, err := json.Marshal(map[string]any{"msg": "OK", "data": expected})
			require.NoError(t, err)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
		}},
	}

	actual, err := runner.GetSandbox(context.Background(), "", "agent-alloc-1")

	require.NoError(t, err)
	require.Equal(t, expected, actual)
}

func TestRemoteRunnerGetSandboxRejectsEmptyEnvelope(t *testing.T) {
	runner := &RemoteRunner{
		remote: &url.URL{Scheme: "http", Host: "runner.example.com"},
		client: &mockHTTPClient{doFunc: func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"msg":"OK"}`)),
			}, nil
		}},
	}

	_, err := runner.GetSandbox(context.Background(), "", "agent-alloc-1")

	require.ErrorContains(t, err, "empty sandbox response")
}

func TestRemoteRunner_insideCluster_Status(t *testing.T) {
	// Replace "Status" with the correct field name from types.StatusResponse, e.g., "State"

	req := &types.StatusRequest{
		OrgName:   "testOrg",
		RepoName:  "testRepo",
		ClusterID: "cluster1",
		SvcName:   "testSvc",
	}

	expectedStatus := &types.StatusResponse{
		DeployID: 1,
		Code:     200,
		Message:  "Running",
	}

	mockHTTPClient := &mockHTTPClient{
		doFunc: func(req *http.Request) (*http.Response, error) {
			resp := expectedStatus

			statusBytes, _ := json.Marshal(resp)
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(statusBytes)),
			}, nil
		},
	}

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(context.Background(), req.ClusterID).Return(database.ClusterInfo{
		ClusterID:      req.ClusterID,
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: "in-cluster-endpoint",
	}, nil)

	runner := &RemoteRunner{
		clusterStore: mockClusterStore,
		client:       mockHTTPClient,
	}

	got, err := runner.Status(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(got, expectedStatus) {
		t.Errorf("expected %v, got %v", expectedStatus, got)
	}

}

func TestRemoteRunner_outsideCluster_Status(t *testing.T) {

	req := &types.StatusRequest{
		OrgName:   "testOrg",
		RepoName:  "testRepo",
		ClusterID: "cluster1",
		SvcName:   "testSvc",
	}

	expectedStatus := &types.StatusResponse{
		DeployID: 1,
		Code:     200,
		Message:  "Running",
	}

	mockHTTPClient := &mockHTTPClient{
		doFunc: func(req *http.Request) (*http.Response, error) {
			resp := expectedStatus

			statusBytes, _ := json.Marshal(resp)
			return &http.Response{
				StatusCode: 200,
				Body:       io.NopCloser(bytes.NewReader(statusBytes)),
			}, nil
		},
	}

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(context.Background(), req.ClusterID).Return(database.ClusterInfo{
		ClusterID:      req.ClusterID,
		Mode:           types.ConnectModeKubeConfig,
		RunnerEndpoint: "kubeconfig-cluster-endpoint",
	}, nil)

	runner := &RemoteRunner{
		remote:       &url.URL{Scheme: "http", Host: "remote-endpoint"},
		clusterStore: mockClusterStore,
		client:       mockHTTPClient,
	}

	got, err := runner.Status(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(got, expectedStatus) {
		t.Errorf("expected %v, got %v", expectedStatus, got)
	}
}

func TestRemoteRunner_GetRemoteRunnerHost(t *testing.T) {
	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	defaultRemoteURL, _ := url.Parse("http://default.runner")
	runner := &RemoteRunner{
		remote:       defaultRemoteURL,
		clusterStore: mockClusterStore,
	}

	t.Run("empty clusterID", func(t *testing.T) {
		host, err := runner.GetRemoteRunnerHost(context.Background(), "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		expectedHost := "http://default.runner"
		if host != expectedHost {
			t.Errorf("expected host %s, got %s", expectedHost, host)
		}
	})

	t.Run("in-cluster mode", func(t *testing.T) {
		clusterID := "in-cluster"
		expectedHost := "http://in-cluster.endpoint"
		mockClusterStore.EXPECT().ByClusterID(context.Background(), clusterID).Return(database.ClusterInfo{
			Mode:           types.ConnectModeInCluster,
			RunnerEndpoint: expectedHost,
		}, nil).Once()

		host, err := runner.GetRemoteRunnerHost(context.Background(), clusterID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if host != expectedHost {
			t.Errorf("expected host %s, got %s", expectedHost, host)
		}
	})

	t.Run("kubeconfig mode", func(t *testing.T) {
		clusterID := "kubeconfig-cluster"
		mockClusterStore.EXPECT().ByClusterID(context.Background(), clusterID).Return(database.ClusterInfo{
			Mode: types.ConnectModeKubeConfig,
		}, nil).Once()

		host, err := runner.GetRemoteRunnerHost(context.Background(), clusterID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		expectedHost := "http://default.runner"
		if host != expectedHost {
			t.Errorf("expected host %s, got %s", expectedHost, host)
		}
	})

	t.Run("store error", func(t *testing.T) {
		clusterID := "error-cluster"
		expectedErr := errors.New("database error")
		mockClusterStore.EXPECT().ByClusterID(context.Background(), clusterID).Return(database.ClusterInfo{}, expectedErr).Once()

		_, err := runner.GetRemoteRunnerHost(context.Background(), clusterID)
		if err == nil {
			t.Fatal("expected an error, but got nil")
		}
		if !errors.Is(err, expectedErr) {
			t.Errorf("expected error %v, got %v", expectedErr, err)
		}
	})
}

func TestRemoteRunner_GetClusterById(t *testing.T) {
	clusterID := "test-cluster"
	expectedCluster := &types.ClusterRes{
		ClusterID: clusterID,
		Region:    "test-region",
		Zone:      "test-zone",
		Provider:  "test-provider",
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/cluster/"+clusterID {
			t.Errorf("expected path /api/v1/cluster/%s, got %s", clusterID, r.URL.Path)
		}
		if r.Method != http.MethodGet {
			t.Errorf("expected method GET, got %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(expectedCluster)
		require.Nil(t, err)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, clusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	got, err := runner.GetClusterById(context.Background(), clusterID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !reflect.DeepEqual(got, expectedCluster) {
		t.Errorf("expected cluster %v, got %v", expectedCluster, got)
	}
}

func TestRemoteRunner_GetClusterById_ServerError(t *testing.T) {
	clusterID := "test-cluster"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, clusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	_, err := runner.GetClusterById(context.Background(), clusterID)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
}

func TestRemoteRunner_GetClusterById_OutsideCluster(t *testing.T) {
	clusterID := "test-cluster"
	expectedCluster := &types.ClusterRes{
		ClusterID: clusterID,
		Region:    "test-region",
		Zone:      "test-zone",
		Provider:  "test-provider",
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/cluster/"+clusterID {
			t.Errorf("expected path /api/v1/cluster/%s, got %s", clusterID, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(expectedCluster)
		require.Nil(t, err)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, clusterID).Return(database.ClusterInfo{
		Mode: types.ConnectModeKubeConfig, // Not in-cluster
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	got, err := runner.GetClusterById(context.Background(), clusterID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !reflect.DeepEqual(got, expectedCluster) {
		t.Errorf("expected cluster %v, got %v", expectedCluster, got)
	}
}

func TestRemoteRunner_CreateRevisions_Success(t *testing.T) {
	req := &types.CreateRevisionReq{
		ClusterID: "test-cluster",
		SvcName:   "test-service",
		Commit:    "abc123",
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/service/test-service/versions" {
			t.Errorf("expected path /api/v1/service/test-service/versions, got %s", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Errorf("expected method POST, got %s", r.Method)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, req.ClusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	err := runner.CreateRevisions(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRemoteRunner_CreateRevisions_ClusterStoreError(t *testing.T) {
	req := &types.CreateRevisionReq{
		ClusterID: "test-cluster",
		SvcName:   "test-service",
	}

	expectedErr := errors.New("database error")
	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, req.ClusterID).Return(database.ClusterInfo{}, expectedErr).Once()

	remoteURL, _ := url.Parse("http://default.runner")
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       &http.Client{},
		clusterStore: mockClusterStore,
	}

	err := runner.CreateRevisions(context.Background(), req)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
	if !errors.Is(err, expectedErr) {
		t.Errorf("expected error %v, got %v", expectedErr, err)
	}
}

func TestRemoteRunner_CreateRevisions_HTTPError(t *testing.T) {
	req := &types.CreateRevisionReq{
		ClusterID: "test-cluster",
		SvcName:   "test-service",
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, req.ClusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	err := runner.CreateRevisions(context.Background(), req)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
}

func TestRemoteRunner_ListKsvcVersions_Success(t *testing.T) {
	clusterID := "test-cluster"
	svcName := "test-service"
	expectedVersions := []types.KsvcRevisionInfo{
		{
			RevisionName:   "test-service-00001",
			Commit:         "abc123",
			CreateTime:     time.Now().Add(-2 * time.Hour),
			IsReady:        true,
			TrafficPercent: 80,
		},
		{
			RevisionName:   "test-service-00002",
			Commit:         "def456",
			CreateTime:     time.Now().Add(-1 * time.Hour),
			IsReady:        true,
			TrafficPercent: 20,
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/service/test-service/versions" {
			t.Errorf("expected path /api/v1/service/test-service/versions, got %s", r.URL.Path)
		}
		if r.Method != http.MethodGet {
			t.Errorf("expected method GET, got %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(expectedVersions)
		require.Nil(t, err)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, clusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	_, err := runner.ListKsvcVersions(context.Background(), clusterID, svcName)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

}

func TestRemoteRunner_ListKsvcVersions_ClusterStoreError(t *testing.T) {
	clusterID := "test-cluster"
	svcName := "test-service"

	expectedErr := errors.New("database error")
	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, clusterID).Return(database.ClusterInfo{}, expectedErr).Once()

	remoteURL, _ := url.Parse("http://default.runner")
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       &http.Client{},
		clusterStore: mockClusterStore,
	}

	_, err := runner.ListKsvcVersions(context.Background(), clusterID, svcName)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
	if !errors.Is(err, expectedErr) {
		t.Errorf("expected error %v, got %v", expectedErr, err)
	}
}

func TestRemoteRunner_ListKsvcVersions_HTTPError(t *testing.T) {
	clusterID := "test-cluster"
	svcName := "test-service"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, clusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	_, err := runner.ListKsvcVersions(context.Background(), clusterID, svcName)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
	if !strings.Contains(err.Error(), "failed to get ksvc versions") {
		t.Errorf("expected error message to contain 'failed to get ksvc versions', got %v", err)
	}
}

func TestRemoteRunner_ListKsvcVersions_JSONError(t *testing.T) {
	clusterID := "test-cluster"
	svcName := "test-service"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write([]byte("invalid json"))
		require.Nil(t, err)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, clusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	_, err := runner.ListKsvcVersions(context.Background(), clusterID, svcName)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
}

func TestRemoteRunner_SetVersionsTraffic_Success(t *testing.T) {
	clusterID := "test-cluster"
	svcName := "test-service"
	trafficReqs := []types.TrafficReq{
		{
			Commit:         "abc123",
			TrafficPercent: 80,
		},
		{
			Commit:         "def456",
			TrafficPercent: 20,
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/service/test-service/versions/traffic" {
			t.Errorf("expected path /api/v1/service/test-service/versions/traffic, got %s", r.URL.Path)
		}
		if r.Method != http.MethodPut {
			t.Errorf("expected method PUT, got %s", r.Method)
		}

		var receivedReqs []types.TrafficReq
		err := json.NewDecoder(r.Body).Decode(&receivedReqs)
		require.Nil(t, err)

		if !reflect.DeepEqual(receivedReqs, trafficReqs) {
			t.Errorf("expected traffic requests %+v, got %+v", trafficReqs, receivedReqs)
		}

		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, clusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	err := runner.SetVersionsTraffic(context.Background(), clusterID, svcName, trafficReqs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRemoteRunner_SetVersionsTraffic_ClusterStoreError(t *testing.T) {
	clusterID := "test-cluster"
	svcName := "test-service"
	trafficReqs := []types.TrafficReq{
		{
			Commit:         "abc123",
			TrafficPercent: 80,
		},
	}

	expectedErr := errors.New("database error")
	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, clusterID).Return(database.ClusterInfo{}, expectedErr).Once()

	remoteURL, _ := url.Parse("http://default.runner")
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       &http.Client{},
		clusterStore: mockClusterStore,
	}

	err := runner.SetVersionsTraffic(context.Background(), clusterID, svcName, trafficReqs)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
	if !errors.Is(err, expectedErr) {
		t.Errorf("expected error %v, got %v", expectedErr, err)
	}
}

func TestRemoteRunner_SetVersionsTraffic_HTTPError(t *testing.T) {
	clusterID := "test-cluster"
	svcName := "test-service"
	trafficReqs := []types.TrafficReq{
		{
			Commit:         "abc123",
			TrafficPercent: 100,
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, clusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	err := runner.SetVersionsTraffic(context.Background(), clusterID, svcName, trafficReqs)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
	if !strings.Contains(err.Error(), "failed to update traffic") {
		t.Errorf("expected error message to contain 'failed to update traffic', got %v", err)
	}
}

func TestRemoteRunner_CreateDataflowWorkflow_Success(t *testing.T) {
	req := &types.DataflowArgoJobReq{
		ClusterID:    "test-cluster",
		ArgoTaskID:   "test-argo-task",
		ResourceName: "test-resource",
		JobID:        "test-job",
		JobName:      "test-job-name",
	}

	expectedResp := &types.DataflowArgoJobResp{
		ID:         1,
		ArgoTaskID: "test-argo-task",
		JobID:      "test-job",
		JobName:    "test-job-name",
		Status:     "Running",
		Message:    "Workflow created successfully",
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/dataflow/jobs" {
			t.Errorf("expected path /api/v1/dataflow/jobs, got %s", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Errorf("expected method POST, got %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(expectedResp)
		require.Nil(t, err)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, req.ClusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	got, err := runner.CreateDataflowWorkflow(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(got, expectedResp) {
		t.Errorf("expected response %v, got %v", expectedResp, got)
	}
}

func TestRemoteRunner_CreateDataflowWorkflow_ClusterStoreError(t *testing.T) {
	req := &types.DataflowArgoJobReq{
		ClusterID:  "test-cluster",
		ArgoTaskID: "test-argo-task",
	}

	expectedErr := errors.New("database error")
	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, req.ClusterID).Return(database.ClusterInfo{}, expectedErr).Once()

	remoteURL, _ := url.Parse("http://default.runner")
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       &http.Client{},
		clusterStore: mockClusterStore,
	}

	_, err := runner.CreateDataflowWorkflow(context.Background(), req)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
	if !errors.Is(err, expectedErr) {
		t.Errorf("expected error %v, got %v", expectedErr, err)
	}
}

func TestRemoteRunner_CreateDataflowWorkflow_HTTPError(t *testing.T) {
	req := &types.DataflowArgoJobReq{
		ClusterID:  "test-cluster",
		ArgoTaskID: "test-argo-task",
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, req.ClusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	_, err := runner.CreateDataflowWorkflow(context.Background(), req)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
	if !strings.Contains(err.Error(), "failed to create dataflow workflow") {
		t.Errorf("expected error message to contain 'failed to create dataflow workflow', got %v", err)
	}
}

// A 4xx from the runner dataflow endpoint proves the object was not created;
// a 5xx leaves the outcome unknown and must not carry the definite marker.
func TestRemoteRunnerCreateDataflowWorkflowMarksOnlyDefiniteFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		definite bool
	}{
		{name: "4xx is definite", status: http.StatusBadRequest, definite: true},
		{name: "5xx is unknown", status: http.StatusInternalServerError, definite: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"error":"failed"}`))
			}))
			defer server.Close()
			clusterStore := mockdb.NewMockClusterInfoStore(t)
			clusterStore.EXPECT().ByClusterID(mock.Anything, "c1").Return(database.ClusterInfo{
				Mode:           types.ConnectModeInCluster,
				RunnerEndpoint: server.URL,
			}, nil)
			remoteURL, _ := url.Parse(server.URL)
			runner := &RemoteRunner{remote: remoteURL, client: server.Client(), clusterStore: clusterStore}

			_, err := runner.CreateDataflowWorkflow(context.Background(), &types.DataflowArgoJobReq{ClusterID: "c1"})
			require.Error(t, err)
			if tc.definite {
				require.ErrorIs(t, err, ErrDataflowWorkflowNotCreated)
			} else {
				require.NotErrorIs(t, err, ErrDataflowWorkflowNotCreated)
			}
		})
	}
}

func TestRemoteRunner_DeleteDataflowWorkflow_Success(t *testing.T) {
	req := &types.DataflowArgoReq{
		ClusterID:  "test-cluster",
		ArgoTaskID: "test-argo-task",
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expectedPath := "/api/v1/dataflow/jobs/test-argo-task"
		if r.URL.Path != expectedPath {
			t.Errorf("expected path %s, got %s", expectedPath, r.URL.Path)
		}
		if r.Method != http.MethodDelete {
			t.Errorf("expected method DELETE, got %s", r.Method)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, req.ClusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	err := runner.DeleteDataflowWorkflow(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRemoteRunner_DeleteDataflowWorkflow_ClusterStoreError(t *testing.T) {
	req := &types.DataflowArgoReq{
		ClusterID:  "test-cluster",
		ArgoTaskID: "test-argo-task",
	}

	expectedErr := errors.New("database error")
	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, req.ClusterID).Return(database.ClusterInfo{}, expectedErr).Once()

	remoteURL, _ := url.Parse("http://default.runner")
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       &http.Client{},
		clusterStore: mockClusterStore,
	}

	err := runner.DeleteDataflowWorkflow(context.Background(), req)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
	if !errors.Is(err, expectedErr) {
		t.Errorf("expected error %v, got %v", expectedErr, err)
	}
}

func TestRemoteRunner_DeleteDataflowWorkflow_HTTPError(t *testing.T) {
	req := &types.DataflowArgoReq{
		ClusterID:  "test-cluster",
		ArgoTaskID: "test-argo-task",
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	mockClusterStore := mockdb.NewMockClusterInfoStore(t)
	mockClusterStore.EXPECT().ByClusterID(mock.Anything, req.ClusterID).Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil).Once()

	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{
		remote:       remoteURL,
		client:       server.Client(),
		clusterStore: mockClusterStore,
	}

	err := runner.DeleteDataflowWorkflow(context.Background(), req)
	if err == nil {
		t.Fatal("expected an error, but got nil")
	}
	if !strings.Contains(err.Error(), "failed to delete dataflow workflow") {
		t.Errorf("expected error message to contain 'failed to delete dataflow workflow', got %v", err)
	}
}

func TestRemoteRunner_BatchStatus(t *testing.T) {
	req := &runnerTypes.BatchStatusRequest{
		ClusterID: "c1",
		Items: []runnerTypes.BatchStatusItem{
			{Type: runnerTypes.ResourceTypeKsvc, Name: "svc-1"},
			{Type: runnerTypes.ResourceTypeSandbox, Name: "sandbox-1"},
		},
	}

	expectedResp := &runnerTypes.BatchStatusResponse{
		Items: []runnerTypes.BatchStatusItemResult{
			{Type: runnerTypes.ResourceTypeKsvc, Name: "svc-1", Code: 23},
			{Type: runnerTypes.ResourceTypeSandbox, Name: "sandbox-1", Status: 23},
		},
	}

	mockHTTP := &mockHTTPClient{
		doFunc: func(req *http.Request) (*http.Response, error) {
			b, _ := json.Marshal(expectedResp)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}, nil
		},
	}

	mockStore := mockdb.NewMockClusterInfoStore(t)
	mockStore.EXPECT().ByClusterID(context.Background(), "c1").Return(database.ClusterInfo{
		ClusterID: "c1", RunnerEndpoint: "http://runner:8080", Mode: types.ConnectModeInCluster,
	}, nil)

	runner := &RemoteRunner{clusterStore: mockStore, client: mockHTTP}
	got, err := runner.BatchStatus(context.Background(), req)

	require.NoError(t, err)
	require.Len(t, got.Items, 2)
	require.Equal(t, "svc-1", got.Items[0].Name)
	require.Equal(t, 23, got.Items[0].Code)
}

// A tier deleted between resolution and assignment is a client error, so the
// runner's 400 must stay recognizable through the transport.
func TestRemoteRunnerSubmitWorkFlowTierRemoved(t *testing.T) {
	newRunner := func(status int, body string) *RemoteRunner {
		return &RemoteRunner{
			remote: &url.URL{Scheme: "http", Host: "runner.example.com"},
			config: common.DeployConfig{APIKey: "runner-token"},
			client: &mockHTTPClient{doFunc: func(req *http.Request) (*http.Response, error) {
				require.Equal(t, "/api/v1/workflows", req.URL.Path)
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			}},
		}
	}

	t.Run("maps a removed tier to a rejected job", func(t *testing.T) {
		runner := newRunner(http.StatusBadRequest, `{"error":"priority tier no longer exists"}`)

		_, err := runner.SubmitWorkFlow(context.Background(), &types.ArgoWorkFlowReq{})
		require.ErrorIs(t, err, errorx.ErrInvalidJobPriority)
	})

	t.Run("keeps other failures as server errors", func(t *testing.T) {
		runner := newRunner(http.StatusInternalServerError, `{"error":"argo down"}`)

		_, err := runner.SubmitWorkFlow(context.Background(), &types.ArgoWorkFlowReq{})
		require.Error(t, err)
		require.NotErrorIs(t, err, errorx.ErrInvalidJobPriority)
	})
}

// A workflow that left Pending is refused by the runner with 409 before it
// patches Argo. The caller must see a client error, not a server failure, or it
// keeps a reservation for a change that never applied.
func TestRemoteRunnerUpdateWorkflowPriorityMapsConflict(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/cluster/c1/workflows/df-1/priority", r.URL.Path)
		require.Equal(t, http.MethodPut, r.Method)
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"workflow is no longer pending"}`))
	}))
	defer server.Close()

	clusterStore := mockdb.NewMockClusterInfoStore(t)
	clusterStore.EXPECT().ByClusterID(mock.Anything, "c1").Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil)
	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{remote: remoteURL, client: server.Client(), clusterStore: clusterStore}

	err := runner.UpdateWorkflowPriority(context.Background(), "c1", "user-ns", "df-1", 50)

	require.ErrorIs(t, err, errorx.ErrInvalidJobPriority)
	require.ErrorContains(t, err, "no longer pending")
}

// Any other runner failure may still have applied the patch, so it stays a
// server failure and the caller keeps its reservation.
func TestRemoteRunnerUpdateWorkflowPriorityKeepsUnknownOutcome(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"runner is restarting"}`))
	}))
	defer server.Close()

	clusterStore := mockdb.NewMockClusterInfoStore(t)
	clusterStore.EXPECT().ByClusterID(mock.Anything, "c1").Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil)
	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{remote: remoteURL, client: server.Client(), clusterStore: clusterStore}

	err := runner.UpdateWorkflowPriority(context.Background(), "c1", "user-ns", "df-1", 50)

	require.Error(t, err)
	require.NotErrorIs(t, err, errorx.ErrInvalidJobPriority)
	require.ErrorContains(t, err, "unexpected http status: 502")
}

// Finetune posts to the same runner endpoint as the other job types, so a tier
// deleted between resolution and assignment is a client error there too.
func TestRemoteRunnerSubmitFinetuneJobMapsDeletedTier(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/workflows", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"priority tier no longer exists"}`))
	}))
	defer server.Close()

	clusterStore := mockdb.NewMockClusterInfoStore(t)
	clusterStore.EXPECT().ByClusterID(mock.Anything, "c1").Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil)
	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{remote: remoteURL, client: server.Client(), clusterStore: clusterStore}

	_, err := runner.SubmitFinetuneJob(context.Background(), &types.ArgoWorkFlowReq{ClusterID: "c1", TaskName: "ft-1"})

	require.ErrorIs(t, err, errorx.ErrInvalidJobPriority)
	require.ErrorContains(t, err, "priority tier no longer exists")
}

// The tier delete guard trusts this list as the source of truth. A reply that
// carries no workflows field, or a null one, must be an error rather than an
// empty list, or a delete would be allowed while a job still uses the tier. An
// explicitly empty array is a valid answer.
func TestRemoteRunnerGetWorkflowPrioritiesRejectsMissingList(t *testing.T) {
	body := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/cluster/c1/workflow-priorities", r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	clusterStore := mockdb.NewMockClusterInfoStore(t)
	clusterStore.EXPECT().ByClusterID(mock.Anything, "c1").Return(database.ClusterInfo{
		Mode:           types.ConnectModeInCluster,
		RunnerEndpoint: server.URL,
	}, nil)
	remoteURL, _ := url.Parse(server.URL)
	runner := &RemoteRunner{remote: remoteURL, client: server.Client(), clusterStore: clusterStore}

	for name, payload := range map[string]string{
		"missing field": `{}`,
		"null":          `{"workflows":null}`,
		"null body":     `null`,
	} {
		t.Run(name, func(t *testing.T) {
			body = payload
			_, err := runner.GetWorkflowPriorities(context.Background(), "c1")
			require.Error(t, err)
		})
	}

	t.Run("explicit empty array is valid", func(t *testing.T) {
		body = `{"workflows":[]}`
		res, err := runner.GetWorkflowPriorities(context.Background(), "c1")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Empty(t, res.Workflows)
	})
}
