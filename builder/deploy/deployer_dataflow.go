package deploy

import (
	"context"
	"errors"
	"fmt"

	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/deploy/imagerunner"
	"opencsg.com/csghub-server/common/types"
)

// IsDefiniteDataflowCreateFailure reports whether a dataflow job creation
// failure proves the Argo object was not created. Unknown outcomes (transport
// errors, timeouts, 5xx) return false.
func IsDefiniteDataflowCreateFailure(err error) bool {
	return errors.Is(err, imagerunner.ErrDataflowWorkflowNotCreated)
}

func (d *deployer) CreateDataflowJob(ctx context.Context, req *types.DataflowCreateReq) (*types.DataflowArgoJobResp, error) {
	cluster, err := d.clusterStore.ByClusterID(ctx, req.ClusterID)
	if err != nil {
		// Nothing was sent to the runner, so the Argo object was certainly not
		// created.
		return nil, fmt.Errorf("%w: failed to get cluster %s for dataflow job, error: %w",
			imagerunner.ErrDataflowWorkflowNotCreated, req.ClusterID, err)
	}

	runnerReq := &types.DataflowArgoJobReq{
		ID:           req.ID,
		ClusterID:    req.ClusterID,
		ArgoTaskID:   req.ArgoTaskID,
		ResourceName: req.ResourceName,
		OpUserUUID:   req.OpUserUUID,
		Username:     req.Username,
		NSUUID:       req.NSUUID,
		// dataflow specific
		RepoIds:     req.RepoIds,
		ResourceId:  req.ResourceId,
		JobID:       req.JobID,
		JobName:     req.JobName,
		JobDesc:     req.JobDesc,
		StorageSize: req.StorageSize,
		Entrypoint:  req.Entrypoint,
		Template:    req.Template,
		DagTasks:    req.DagTasks,
		AccessToken: req.AccessToken,
		Priority:    req.Priority,
		// extra
		Nodes:     req.Nodes,
		Scheduler: common.GenerateScheduler(cluster.VXPUConfig),
		DeployExtend: types.DeployExtend{
			NodeAffinity: req.NodeAffinity,
			Tolerations:  req.Tolerations,
		},
	}

	resp, err := d.imageRunner.CreateDataflowWorkflow(ctx, runnerReq)
	if err != nil {
		return nil, fmt.Errorf("failed to create dataflow job %s workflow error: %w", req.JobID, err)
	}
	return resp, nil
}

func (d *deployer) DeleteDataflowJob(ctx context.Context, req *types.DataflowArgoReq) error {
	err := d.imageRunner.DeleteDataflowWorkflow(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to delete dataflow %s workflow error: %w", req.ArgoTaskID, err)
	}
	return nil
}
