package imagerunner

import (
	"context"
	"errors"

	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/common/types"
	runnerTypes "opencsg.com/csghub-server/runner/types"
)

var _ Runner = (*LocalRunner)(nil)

// Typically this is for local test only
type LocalRunner struct{}

// InstanceLogs implements Runner.
func (r *LocalRunner) InstanceLogs(context.Context, *types.InstanceLogsRequest) (<-chan string, error) {
	output := make(chan string, 1)
	output <- "test build log"
	return output, nil
}

// GetReplica implements Runner.
func (r *LocalRunner) GetReplica(context.Context, *types.StatusRequest) (*types.ReplicaResponse, error) {
	return &types.ReplicaResponse{
		Code:           1,
		Message:        "success",
		ActualReplica:  0,
		DesiredReplica: 0,
		Instances:      []types.Instance{},
	}, nil
}

// Exist implements Runner.
func (r *LocalRunner) Exist(context.Context, *types.CheckRequest) (*types.StatusResponse, error) {
	return &types.StatusResponse{
		Code:    1,
		Message: "deploy exist",
	}, nil
}

func NewLocalRunner() Runner {
	return &LocalRunner{}
}

func (r *LocalRunner) Run(ctx context.Context, req *types.RunRequest) (*types.RunResponse, error) {
	return &types.RunResponse{
		Code:    0,
		Message: "deploy scheduled",
	}, nil
}

func (r *LocalRunner) Status(ctx context.Context, req *types.StatusRequest) (*types.StatusResponse, error) {
	return &types.StatusResponse{
		Code:    common.Running,
		Message: "deploy success",
	}, nil
}

func (r *LocalRunner) Logs(ctx context.Context, req *types.LogsRequest) (<-chan string, error) {
	output := make(chan string, 1)
	output <- "test build log"
	return output, nil
}

func (r *LocalRunner) Stop(ctx context.Context, req *types.StopRequest) (*types.StopResponse, error) {
	return &types.StopResponse{}, nil
}

func (r *LocalRunner) Purge(ctx context.Context, req *types.PurgeRequest) (*types.PurgeResponse, error) {
	return nil, nil
}

func (h *LocalRunner) ListCluster(ctx context.Context) ([]types.ClusterRes, error) {
	return nil, nil
}

func (h *LocalRunner) GetClusterById(ctx context.Context, clusterId string) (*types.ClusterRes, error) {
	return nil, nil
}

func (h *LocalRunner) UpdateCluster(ctx context.Context, data *types.ClusterRequest) (*types.UpdateClusterResponse, error) {
	return nil, nil
}

func (h *LocalRunner) SubmitWorkFlow(ctx context.Context, req *types.ArgoWorkFlowReq) (*types.ArgoWorkFlowRes, error) {
	return nil, nil
}

func (h *LocalRunner) ListWorkFlows(ctx context.Context, username string, per, page int) (*types.ArgoWorkFlowListRes, error) {
	return nil, nil
}

func (h *LocalRunner) DeleteWorkFlow(ctx context.Context, req types.ArgoWorkFlowDeleteReq) (*httpbase.R, error) {
	return nil, nil
}

func (h *LocalRunner) GetWorkFlow(ctx context.Context, req types.EvaluationGetReq) (*types.ArgoWorkFlowRes, error) {
	return nil, nil
}

func (h *LocalRunner) SubmitFinetuneJob(ctx context.Context, req *types.ArgoWorkFlowReq) (*types.ArgoWorkFlowRes, error) {
	return nil, nil
}

func (h *LocalRunner) SetVersionsTraffic(ctx context.Context, clusterID, svcName string, req []types.TrafficReq) error {
	return nil
}

func (h *LocalRunner) CreateRevisions(ctx context.Context, req *types.CreateRevisionReq) error {
	return nil
}

func (h *LocalRunner) ListKsvcVersions(ctx context.Context, clusterID, svcName string) ([]types.KsvcRevisionInfo, error) {
	return nil, nil
}

func (h *LocalRunner) DeleteKsvcVersion(ctx context.Context, clusterID, svcName, commitID string) error {
	return nil
}

func (h *LocalRunner) CreateSandbox(ctx context.Context, req *runnerTypes.SandboxRequest) (*runnerTypes.Sandbox, error) {
	return nil, nil
}

func (h *LocalRunner) DeleteSandbox(ctx context.Context, req *runnerTypes.SandboxDeleteRequest) error {
	return nil
}

func (h *LocalRunner) GetSandbox(ctx context.Context, clusterID, sandboxName string) (*runnerTypes.SandboxDetail, error) {
	return nil, nil
}

func (h *LocalRunner) CreateDataflowWorkflow(ctx context.Context, req *types.DataflowArgoJobReq) (*types.DataflowArgoJobResp, error) {
	return nil, nil
}

func (h *LocalRunner) DeleteDataflowWorkflow(ctx context.Context, req *types.DataflowArgoReq) error {
	return nil
}

func (h *LocalRunner) GetClusterSemaphore(ctx context.Context, clusterID string) (*types.ClusterSemaphoreRes, error) {
	return nil, errJobPriorityUnsupported
}

func (h *LocalRunner) GetWorkflowPriorities(ctx context.Context, clusterID string) (*types.RunnerWorkflowPrioritiesRes, error) {
	return nil, errJobPriorityUnsupported
}

func (h *LocalRunner) UpdateClusterSemaphore(ctx context.Context, clusterID string, limit int) error {
	return errJobPriorityUnsupported
}

func (h *LocalRunner) UpdateWorkflowPriority(ctx context.Context, clusterID, namespace, taskID string, priority int32) error {
	return errJobPriorityUnsupported
}

func (h *LocalRunner) BatchStatus(ctx context.Context, req *runnerTypes.BatchStatusRequest) (*runnerTypes.BatchStatusResponse, error) {
	return &runnerTypes.BatchStatusResponse{}, nil
}

var errJobPriorityUnsupported = errors.New("job priority is not supported by the local runner")
