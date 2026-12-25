//go:build !ee && !saas

package component

import (
	"context"
	"errors"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func (c *clusterComponentImpl) GetClusterNodes(ctx context.Context) ([]database.ClusterNodeWithRegion, error) {
	return nil, nil
}

func (c *clusterComponentImpl) GetClusterNodeByID(ctx context.Context, id int64) (*database.ClusterNodeWithRegion, error) {
	return nil, nil
}

func (c *clusterComponentImpl) QueryClusterDeploys(ctx context.Context, req types.ClusterDeployReq) ([]database.Deploy, int, error) {
	return nil, 0, nil
}

func (c *clusterComponentImpl) QueryClusterWorkflows(ctx context.Context, req types.ClusterWFReq) ([]database.ArgoWorkflow, int, error) {
	return nil, 0, nil
}

func (c *clusterComponentImpl) UpdateClusterNodeVXPU(ctx context.Context, req types.UpdateClusterNodeReq) (*database.ClusterNodeWithRegion, error) {
	return nil, nil
}

func (c *clusterComponentImpl) SetClusterNodeAccessMode(ctx context.Context, req types.SetNodeAccessModeReq) error {
	return nil
}

func (c *clusterComponentImpl) SetClusterNodeSchedulable(ctx context.Context, nodeID int64, schedulable bool) (*database.ClusterNodeWithRegion, error) {
	return nil, nil
}

func (c *clusterComponentImpl) CheckExclusiveResource(ctx context.Context, req types.CheckExclusiveReq) (*types.CheckExclusiveResp, error) {
	return &types.CheckExclusiveResp{UsedExclusive: false}, nil
}

func (c *clusterComponentImpl) GetDeploysByTimeRangeStream(ctx context.Context, req types.ClusterDeployReq) (<-chan []string, <-chan error) {
	deployCh := make(chan []string)
	errCh := make(chan error, 1)

	go func() {
		defer close(deployCh)
		defer close(errCh)
	}()

	return deployCh, errCh
}

func (c *clusterComponentImpl) GetWorkflowsByTimeRangeStream(ctx context.Context, req types.ClusterWFReq) (<-chan []string, <-chan error) {
	workflowCh := make(chan []string)
	errCh := make(chan error, 1)

	go func() {
		defer close(workflowCh)
		defer close(errCh)
	}()

	return workflowCh, errCh
}

func (c *clusterComponentImpl) StopDeploy(ctx context.Context, stopReq types.DeployActReq) error {
	return nil
}

func (c *clusterComponentImpl) StopWorkflow(ctx context.Context, stopReq types.ArgoWorkFlowDeleteReq) error {
	return nil
}

func (c *clusterComponentImpl) DeleteClusterNode(ctx context.Context, id int64) error {
	return nil
}

// StartResourceStopWorker keeps enterprise resource shutdown disabled in CE.
func StartResourceStopWorker(context.Context, *config.Config) (func(), error) {
	return func() {}, nil
}

func (c *clusterComponentImpl) GetJobPriorities(ctx context.Context, clusterID string) (*types.ClusterJobPriorityRes, error) {
	return nil, errJobPriorityNotSupported
}

func (c *clusterComponentImpl) ListJobPriorityTiers(ctx context.Context, clusterID string) ([]types.JobPriorityTierRes, error) {
	return nil, errJobPriorityNotSupported
}

func (c *clusterComponentImpl) CreateJobPriorityTier(ctx context.Context, clusterID string, req types.JobPriorityTierReq) (*types.JobPriorityTierRes, error) {
	return nil, errJobPriorityNotSupported
}

func (c *clusterComponentImpl) UpdateJobPriorityTier(ctx context.Context, clusterID string, tierID int64, req types.JobPriorityTierReq) (*types.JobPriorityTierRes, error) {
	return nil, errJobPriorityNotSupported
}

func (c *clusterComponentImpl) DeleteJobPriorityTier(ctx context.Context, clusterID string, tierID int64) error {
	return errJobPriorityNotSupported
}

func (c *clusterComponentImpl) UpdateClusterSemaphore(ctx context.Context, req types.ClusterSemaphoreUpdate) error {
	return errJobPriorityNotSupported
}

func (c *clusterComponentImpl) ChangeWorkflowPriority(ctx context.Context, req types.WorkflowPriorityChangeReq) error {
	return errJobPriorityNotSupported
}

var errJobPriorityNotSupported = errors.New("job priority is not supported in this edition")
