package deploy

import (
	"context"
	"fmt"

	"opencsg.com/csghub-server/common/types"
)

func (d *deployer) GetClusterSemaphore(ctx context.Context, clusterID string) (*types.ClusterSemaphoreRes, error) {
	res, err := d.imageRunner.GetClusterSemaphore(ctx, clusterID)
	if err != nil {
		return nil, fmt.Errorf("failed to get semaphore of cluster %s, error: %w", clusterID, err)
	}
	return res, nil
}

func (d *deployer) UpdateClusterSemaphore(ctx context.Context, clusterID string, limit int) error {
	err := d.imageRunner.UpdateClusterSemaphore(ctx, clusterID, limit)
	if err != nil {
		return fmt.Errorf("failed to update semaphore of cluster %s, error: %w", clusterID, err)
	}
	return nil
}

func (d *deployer) UpdateWorkflowPriority(ctx context.Context, clusterID, namespace, taskID string, priority int32) error {
	err := d.imageRunner.UpdateWorkflowPriority(ctx, clusterID, namespace, taskID, priority)
	if err != nil {
		return fmt.Errorf("failed to update priority of workflow %s, error: %w", taskID, err)
	}
	return nil
}
