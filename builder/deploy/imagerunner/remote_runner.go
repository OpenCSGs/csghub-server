package imagerunner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	runnerTypes "opencsg.com/csghub-server/runner/types"
)

var _ Runner = (*RemoteRunner)(nil)

type RemoteRunner struct {
	remote       *url.URL
	client       rpc.HttpDoer
	clusterStore database.ClusterInfoStore
	config       common.DeployConfig
}

func NewRemoteRunner(remoteURL string, c common.DeployConfig) (Runner, error) {
	parsedURL, err := url.Parse(remoteURL)
	if err != nil {
		return nil, err
	}
	// init cluster store
	clusterStore := database.NewClusterInfoStore()

	return &RemoteRunner{
		remote:       parsedURL,
		client:       rpc.NewHttpClient("").WithRetry(2).WithDelay(time.Second * 1),
		config:       c,
		clusterStore: clusterStore,
	}, nil
}

func (h *RemoteRunner) Run(ctx context.Context, req *types.RunRequest) (*types.RunResponse, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	slog.DebugContext(ctx, "request service start", "task_id", req.TaskId, "deploy_id", req.DeployID)
	svcName := req.SvcName
	u := fmt.Sprintf("%s/api/v1/service/%s/run", remote, svcName)
	response, err := h.doRequest(ctx, http.MethodPost, u, req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	var resp types.RunResponse
	if err := json.NewDecoder(response.Body).Decode(&resp); err != nil {
		return nil, errorx.InternalServerError(err,
			errorx.Ctx().
				Set("svc_name", svcName),
		)
	}
	resp.Message = svcName
	slog.Debug("call image run", slog.Any("response", resp))
	return &resp, nil
}

func (h *RemoteRunner) Stop(ctx context.Context, req *types.StopRequest) (*types.StopResponse, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	svcName := req.SvcName
	u := fmt.Sprintf("%s/api/v1/service/%s/stop", remote, svcName)
	response, err := h.doRequest(ctx, http.MethodPost, u, req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	var StopResponse types.StopResponse
	if err := json.NewDecoder(response.Body).Decode(&StopResponse); err != nil {
		return nil, errorx.InternalServerError(err,
			errorx.Ctx().
				Set("svc_name", svcName),
		)
	}

	return &StopResponse, nil
}

func (h *RemoteRunner) Purge(ctx context.Context, req *types.PurgeRequest) (*types.PurgeResponse, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	svcName := req.SvcName
	u := fmt.Sprintf("%s/api/v1/service/%s/purge", remote, svcName)
	response, err := h.doRequest(ctx, http.MethodDelete, u, req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	var purgeResponse types.PurgeResponse
	if err := json.NewDecoder(response.Body).Decode(&purgeResponse); err != nil {
		return nil, errorx.InternalServerError(err,
			errorx.Ctx().
				Set("svc_name", svcName),
		)
	}

	return &purgeResponse, nil
}

func (h *RemoteRunner) Status(ctx context.Context, req *types.StatusRequest) (*types.StatusResponse, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	svcName := req.SvcName
	u := fmt.Sprintf("%s/api/v1/service/%s/status", remote, svcName)

	response, err := h.doRequest(ctx, http.MethodGet, u, req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	var statusResponse types.StatusResponse
	if err := json.NewDecoder(response.Body).Decode(&statusResponse); err != nil {
		return nil, errorx.InternalServerError(err,
			errorx.Ctx().
				Set("svc_name", svcName),
		)
	}

	return &statusResponse, nil
}

func (h *RemoteRunner) Logs(ctx context.Context, req *types.LogsRequest) (<-chan string, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	svcName := req.SvcName
	u := fmt.Sprintf("%s/api/v1/service/%s/logs", remote, svcName)
	slog.Debug("logs request", slog.String("url", u), slog.String("appname", svcName))
	rc, err := h.doSteamRequest(ctx, http.MethodGet, u, req)
	if err != nil {
		return nil, err
	}

	return h.readToChannel(rc), nil
}

func (h *RemoteRunner) Exist(ctx context.Context, req *types.CheckRequest) (*types.StatusResponse, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	svcName := req.SvcName
	u := fmt.Sprintf("%s/api/v1/service/%s/get", remote, svcName)
	response, err := h.doRequest(ctx, http.MethodGet, u, req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	var statusResponse types.StatusResponse
	if err := json.NewDecoder(response.Body).Decode(&statusResponse); err != nil {
		return nil, errorx.InternalServerError(err,
			errorx.Ctx().
				Set("svc_name", svcName),
		)
	}

	return &statusResponse, nil
}

func (h *RemoteRunner) GetReplica(ctx context.Context, req *types.StatusRequest) (*types.ReplicaResponse, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	svcName := req.SvcName
	u := fmt.Sprintf("%s/api/v1/service/%s/replica", remote, svcName)
	response, err := h.doRequest(ctx, http.MethodGet, u, req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	var resp types.ReplicaResponse
	if err := json.NewDecoder(response.Body).Decode(&resp); err != nil {
		return nil, errorx.InternalServerError(err,
			errorx.Ctx().
				Set("svc_name", svcName),
		)
	}

	return &resp, nil
}

func (h *RemoteRunner) readToChannel(rc io.ReadCloser) <-chan string {
	output := make(chan string, 2)

	buf := make([]byte, 256)
	br := bufio.NewReader(rc)

	go func() {
		for {
			n, err := br.Read(buf)
			if err != nil {
				slog.Error("remot runner log reader aborted", slog.Any("error", err))
				rc.Close()
				close(output)
				break
			}

			if n > 0 {
				output <- string(buf[:n])
			} else {
				time.Sleep(2 * time.Second)
			}
		}
	}()

	return output
}

// Helper method to execute the actual HTTP request and read the response.
// ErrDataflowWorkflowNotCreated reports that the runner answered with a 4xx
// status for a dataflow job, which proves the Argo object was not created. A
// transport error or a 5xx reply leaves the outcome unknown.
var ErrDataflowWorkflowNotCreated = errors.New("dataflow workflow was not created")

// runnerHTTPStatusError carries the status of a non-2xx runner reply, so a
// caller can react to a specific status instead of matching the message text.
// Its message keeps the format the transport always produced.
type runnerHTTPStatusError struct {
	StatusCode int
	message    string
}

func (e *runnerHTTPStatusError) Error() string { return e.message }

// NewRunnerHTTPStatusError returns an error carrying a runner HTTP status code.
func NewRunnerHTTPStatusError(statusCode int, message string) error {
	return &runnerHTTPStatusError{StatusCode: statusCode, message: message}
}

// RunnerHTTPStatus returns the HTTP status of a non-2xx runner reply, or 0
// when err did not come from one.
func RunnerHTTPStatus(err error) int {
	var status *runnerHTTPStatusError
	if errors.As(err, &status) {
		return status.StatusCode
	}
	return 0
}

// runnerStatus returns the status of a non-2xx runner reply, or 0 when err did
// not come from one.
func runnerStatus(err error) int {
	return RunnerHTTPStatus(err)
}

func (h *RemoteRunner) doRequest(ctx context.Context, method, url string, data interface{}) (*http.Response, error) {
	var buf io.Reader
	if data != nil {
		jsonData, err := json.Marshal(data)
		if err != nil {
			return nil, errorx.InternalServerError(err, nil)
		}
		buf = bytes.NewBuffer(jsonData)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, buf)
	if err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+h.config.APIKey)

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, errorx.RemoteSvcFail(err, nil)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var result struct {
			Msg   string `json:"msg"`
			Error string `json:"error"`
		}
		err := json.NewDecoder(resp.Body).Decode(&result)
		if err != nil {
			return nil, errorx.RemoteSvcFail(&runnerHTTPStatusError{
				StatusCode: resp.StatusCode,
				message:    fmt.Sprintf("unexpected http status: %d, error: %v", resp.StatusCode, err),
			}, nil)
		}
		message := result.Msg
		if message == "" {
			message = result.Error
		}
		slog.WarnContext(ctx, "remote runner response with", slog.Any("StatusCode", resp.StatusCode), slog.Any("error", message))
		return nil, errorx.RemoteSvcFail(&runnerHTTPStatusError{
			StatusCode: resp.StatusCode,
			message:    fmt.Sprintf("unexpected http status: %d, upstream error: %s", resp.StatusCode, message),
		}, nil)
	}

	return resp, nil
}

func (h *RemoteRunner) doSteamRequest(ctx context.Context, method, url string, data interface{}) (io.ReadCloser, error) {
	var buf io.Reader
	if data != nil {
		jsonData, err := json.Marshal(data)
		if err != nil {
			return nil, errorx.InternalServerError(err, nil)
		}
		buf = bytes.NewBuffer(jsonData)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, buf)
	if err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "keep-alive")
	req.Header.Set("Authorization", "Bearer "+h.config.APIKey)

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, errorx.RemoteSvcFail(err, nil)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("unexpected http status code:%d", resp.StatusCode)
		return nil, errorx.RemoteSvcFail(err, nil)
	}

	return resp.Body, nil
}

// InstanceLogs implements Runner.
func (h *RemoteRunner) InstanceLogs(ctx context.Context, req *types.InstanceLogsRequest) (<-chan string, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	u := fmt.Sprintf("%s/api/v1/service/%s/logs/%s", remote, req.SvcName, req.InstanceName)
	slog.Info("Instance logs request", slog.String("url", u), slog.String("svcname", req.SvcName))
	rc, err := h.doSteamRequest(ctx, http.MethodGet, u, req)
	if err != nil {
		return nil, err
	}

	return h.readToChannel(rc), nil
}

func (h *RemoteRunner) ListCluster(ctx context.Context) ([]types.ClusterRes, error) {
	clusters, err := h.clusterStore.List(ctx)
	if err != nil {
		slog.Error("failed to list clusters from db", slog.Any("error", err))
		return nil, err
	}
	var resp []types.ClusterRes
	for _, cluster := range clusters {
		if !cluster.Enable {
			continue
		}
		resp = append(resp, types.ClusterRes{
			ClusterID:      cluster.ClusterID,
			Region:         cluster.Region,
			Zone:           cluster.Zone,
			Provider:       cluster.Provider,
			LastUpdateTime: cluster.UpdatedAt.Unix(),
		})
	}
	return resp, nil
}

func (h *RemoteRunner) GetClusterById(ctx context.Context, clusterId string) (*types.ClusterRes, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	remote, err := h.GetRemoteRunnerHost(ctx, clusterId)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/cluster/%s", remote, clusterId)
	// Send a GET request to resources runner
	response, err := h.doRequest(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var resp types.ClusterRes
	if err := json.NewDecoder(response.Body).Decode(&resp); err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	return &resp, nil
}

func (h *RemoteRunner) UpdateCluster(ctx context.Context, data *types.ClusterRequest) (*types.UpdateClusterResponse, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, data.ClusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/cluster/%s", remote, data.ClusterID)
	// Create a new HTTP client with a timeout
	response, err := h.doRequest(ctx, http.MethodPut, url, data)
	if err != nil {
		fmt.Printf("Error sending request to k8s cluster: %s\n", err)
		return nil, fmt.Errorf("failed to update cluster info, %w", err)
	}
	defer response.Body.Close()
	var resp types.UpdateClusterResponse
	if err := json.NewDecoder(response.Body).Decode(&resp); err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}

	return &resp, nil
}

// submit argo workflow
func (h *RemoteRunner) SubmitWorkFlow(ctx context.Context, req *types.ArgoWorkFlowReq) (*types.ArgoWorkFlowRes, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/workflows", remote)
	// Create a new HTTP client with a timeout
	response, err := h.doRequest(ctx, http.MethodPost, url, req)
	if err != nil {
		if mapped := workflowSubmitClientError(err); mapped != nil {
			return nil, mapped
		}
		return nil, fmt.Errorf("failed to submit evaluation job, %w", err)
	}
	defer response.Body.Close()

	var res types.ArgoWorkFlowRes
	if err := json.NewDecoder(response.Body).Decode(&res); err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	return &res, nil
}

// errPriorityTierNotFoundMsg is the runner's message for a tier deleted
// between resolution and assignment. The transport carries no error type for
// it, so the message is the marker.
const errPriorityTierNotFoundMsg = "priority tier no longer exists"

// workflowSubmitClientError maps a runner reply that the client itself caused
// to a client error. Every job type posts to the same runner endpoint, so the
// mapping is shared; a nil result means the error is not one of them.
func workflowSubmitClientError(err error) error {
	if strings.Contains(err.Error(), errPriorityTierNotFoundMsg) {
		return errorx.InvalidJobPriority(errors.New(errPriorityTierNotFoundMsg), nil)
	}
	return nil
}

// delete workflow
func (h *RemoteRunner) DeleteWorkFlow(ctx context.Context, req types.ArgoWorkFlowDeleteReq) (*httpbase.R, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/workflows/%d", remote, req.ID)
	// Create a new HTTP client with a timeout
	response, err := h.doRequest(ctx, http.MethodDelete, url, req)
	if err != nil {
		return nil, fmt.Errorf("failed to delete evaluation job, %w", err)
	}
	defer response.Body.Close()
	var res httpbase.R
	err = json.NewDecoder(response.Body).Decode(&res)
	if err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	return &res, nil
}

func (h *RemoteRunner) GetWorkFlow(ctx context.Context, req types.ArgoWorkFlowDeleteReq) (*types.ArgoWorkFlowRes, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/workflows/%d", remote, req.ID)
	response, err := h.doRequest(ctx, http.MethodGet, url, req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	var res types.ArgoWorkFlowRes
	if err := json.NewDecoder(response.Body).Decode(&res); err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	return &res, nil
}

// get remote runner host
func (h *RemoteRunner) GetRemoteRunnerHost(ctx context.Context, clusterID string) (string, error) {
	if clusterID == "" {
		// use default remote
		return h.remote.Scheme + "://" + h.remote.Host, nil
	}
	cluster, err := h.clusterStore.ByClusterID(ctx, clusterID)
	if err != nil {
		slog.Error("failed to get cluster info from db in image runner", slog.String("cluster_id", clusterID), slog.Any("error", err))
		return "", err
	}
	if cluster.Mode == types.ConnectModeInCluster {
		return cluster.RunnerEndpoint, nil
	}
	return h.remote.Scheme + "://" + h.remote.Host, nil
}

func (h *RemoteRunner) SubmitFinetuneJob(ctx context.Context, req *types.ArgoWorkFlowReq) (*types.ArgoWorkFlowRes, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/workflows", remote)
	// Create a new HTTP client with a timeout
	response, err := h.doRequest(ctx, http.MethodPost, url, req)
	if err != nil {
		if mapped := workflowSubmitClientError(err); mapped != nil {
			return nil, mapped
		}
		return nil, fmt.Errorf("failed to submit finetune job from deployer, %w", err)
	}
	defer response.Body.Close()

	var res types.ArgoWorkFlowRes
	if err := json.NewDecoder(response.Body).Decode(&res); err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	return &res, nil
}

func (h *RemoteRunner) CreateRevisions(ctx context.Context, req *types.CreateRevisionReq) error {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/api/v1/service/%s/versions", remote, req.SvcName)
	response, err := h.doRequest(ctx, http.MethodPost, url, req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return nil
}

func (h *RemoteRunner) ListKsvcVersions(ctx context.Context, clusterID, svcName string) ([]types.KsvcRevisionInfo, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/service/%s/versions?cluster_id=%s", remote, svcName, clusterID)
	response, err := h.doRequest(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get ksvc versions, %w", err)
	}
	defer response.Body.Close()

	var versions []types.KsvcRevisionInfo
	if err := json.NewDecoder(response.Body).Decode(&versions); err != nil {
		slog.ErrorContext(ctx, "failed to decode ksvc versions", slog.String("svcName", svcName), slog.String("clusterID", clusterID), slog.Any("error", err))
		return nil, errorx.InternalServerError(err, nil)
	}

	return versions, nil
}

func (h *RemoteRunner) SetVersionsTraffic(ctx context.Context, clusterID, svcName string, req []types.TrafficReq) error {
	remote, err := h.GetRemoteRunnerHost(ctx, clusterID)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/api/v1/service/%s/versions/traffic?cluster_id=%s", remote, svcName, clusterID)
	response, err := h.doRequest(ctx, http.MethodPut, url, req)
	if err != nil {
		return fmt.Errorf("failed to update traffic, %w", err)
	}
	defer response.Body.Close()
	return nil
}

func (h *RemoteRunner) DeleteKsvcVersion(ctx context.Context, clusterID, svcName, commitID string) error {
	remote, err := h.GetRemoteRunnerHost(ctx, clusterID)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/api/v1/service/%s/versions/%s?cluster_id=%s", remote, svcName, commitID, clusterID)
	response, err := h.doRequest(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("failed to delete ksvc version, %w", err)
	}
	defer response.Body.Close()
	return nil
}

func (h *RemoteRunner) CreateSandbox(ctx context.Context, req *runnerTypes.SandboxRequest) (*runnerTypes.Sandbox, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/sandboxes", remote)
	response, err := h.doRequest(ctx, http.MethodPost, url, req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	var res runnerTypes.Sandbox
	if err := json.NewDecoder(response.Body).Decode(&res); err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	return &res, nil
}

func (h *RemoteRunner) DeleteSandbox(ctx context.Context, req *runnerTypes.SandboxDeleteRequest) error {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/api/v1/sandboxes", remote)
	response, err := h.doRequest(ctx, http.MethodDelete, url, req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return nil
}

func (h *RemoteRunner) GetSandbox(ctx context.Context, clusterID, sandboxName string) (*runnerTypes.SandboxDetail, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/sandboxes?cluster_id=%s&sandbox_name=%s", remote, clusterID, sandboxName)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	req.Header.Set("Authorization", "Bearer "+h.config.APIKey)

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, errorx.RemoteSvcFail(err, nil)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unexpected http status: %d", resp.StatusCode)
	}

	var res struct {
		Data *runnerTypes.SandboxDetail `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	if res.Data == nil || res.Data.ID == "" {
		return nil, fmt.Errorf("runner returned an empty sandbox response")
	}
	return res.Data, nil
}

func (h *RemoteRunner) CreateDataflowWorkflow(ctx context.Context, req *types.DataflowArgoJobReq) (*types.DataflowArgoJobResp, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/dataflow/jobs", remote)
	response, err := h.doRequest(ctx, http.MethodPost, url, req)
	if err != nil {
		if status := runnerStatus(err); status >= 400 && status < 500 {
			return nil, fmt.Errorf("%w: failed to create dataflow workflow: %w", ErrDataflowWorkflowNotCreated, err)
		}
		return nil, fmt.Errorf("failed to create dataflow workflow, %w", err)
	}
	defer response.Body.Close()

	var res types.DataflowArgoJobResp
	if err := json.NewDecoder(response.Body).Decode(&res); err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	return &res, nil
}

func (h *RemoteRunner) DeleteDataflowWorkflow(ctx context.Context, req *types.DataflowArgoReq) error {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/api/v1/dataflow/jobs/%s?cluster_id=%s", remote, req.ArgoTaskID, req.ClusterID)
	response, err := h.doRequest(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("failed to delete dataflow workflow, %w", err)
	}
	defer response.Body.Close()
	return nil
}

func (h *RemoteRunner) GetClusterSemaphore(ctx context.Context, clusterID string) (*types.ClusterSemaphoreRes, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/cluster/%s/semaphore", remote, clusterID)
	response, err := h.doRequest(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get cluster semaphore, %w", err)
	}
	defer response.Body.Close()
	if err := checkRunnerResponse(response); err != nil {
		return nil, fmt.Errorf("failed to get cluster semaphore, %w", err)
	}
	var res types.ClusterSemaphoreRes
	if err := json.NewDecoder(response.Body).Decode(&res); err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	return &res, nil
}

func (h *RemoteRunner) GetWorkflowPriorities(ctx context.Context, clusterID string) (*types.RunnerWorkflowPrioritiesRes, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/cluster/%s/workflow-priorities", remote, clusterID)
	response, err := h.doRequest(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get workflow priorities, %w", err)
	}
	defer response.Body.Close()
	if err := checkRunnerResponse(response); err != nil {
		return nil, fmt.Errorf("failed to get workflow priorities, %w", err)
	}
	// The list decides whether a tier is still in use, so an absent or null
	// field must not read as "nothing is in use": the caller would then let a
	// delete through. An explicitly empty array is a valid answer.
	var res struct {
		Workflows *[]types.RunnerWorkflowPriority `json:"workflows"`
	}
	if err := json.NewDecoder(response.Body).Decode(&res); err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	if res.Workflows == nil {
		return nil, errorx.RemoteSvcFail(errors.New("runner returned no workflow list"), nil)
	}
	return &types.RunnerWorkflowPrioritiesRes{Workflows: *res.Workflows}, nil
}

func (h *RemoteRunner) UpdateClusterSemaphore(ctx context.Context, clusterID string, limit int) error {
	remote, err := h.GetRemoteRunnerHost(ctx, clusterID)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/api/v1/cluster/%s/semaphore", remote, clusterID)
	response, err := h.doRequest(ctx, http.MethodPut, url, types.ClusterSemaphoreReq{Limit: limit})
	if err != nil {
		return fmt.Errorf("failed to update cluster semaphore, %w", err)
	}
	defer response.Body.Close()
	if err := checkRunnerResponse(response); err != nil {
		return fmt.Errorf("failed to update cluster semaphore, %w", err)
	}
	return nil
}

func (h *RemoteRunner) UpdateWorkflowPriority(ctx context.Context, clusterID, namespace, taskID string, priority int32) error {
	remote, err := h.GetRemoteRunnerHost(ctx, clusterID)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/api/v1/cluster/%s/workflows/%s/priority", remote, clusterID, taskID)
	body := types.RunnerWorkflowPriorityReq{Namespace: namespace, Priority: priority}
	response, err := h.doRequest(ctx, http.MethodPut, url, body)
	if err != nil {
		// The runner refuses a workflow that already left Pending with 409
		// before it patches Argo, so the caller knows nothing was applied.
		if runnerStatus(err) == http.StatusConflict {
			return errorx.InvalidJobPriority(errors.New("job is no longer pending"), nil)
		}
		return fmt.Errorf("failed to update workflow priority, %w", err)
	}
	defer response.Body.Close()
	if err := checkRunnerResponse(response); err != nil {
		return fmt.Errorf("failed to update workflow priority, %w", err)
	}
	return nil
}

// checkRunnerResponse turns a non-2xx runner reply into an error that carries
// the runner's message.
func checkRunnerResponse(response *http.Response) error {
	if response.StatusCode >= http.StatusMultipleChoices {
		body, _ := io.ReadAll(response.Body)
		return fmt.Errorf("runner responded %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (h *RemoteRunner) BatchStatus(ctx context.Context, req *runnerTypes.BatchStatusRequest) (*runnerTypes.BatchStatusResponse, error) {
	remote, err := h.GetRemoteRunnerHost(ctx, req.ClusterID)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/v1/batch-status", remote)
	response, err := h.doRequest(ctx, http.MethodPost, url, req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var res runnerTypes.BatchStatusResponse
	if err := json.NewDecoder(response.Body).Decode(&res); err != nil {
		return nil, errorx.InternalServerError(err, nil)
	}
	return &res, nil
}
