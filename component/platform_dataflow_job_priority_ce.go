//go:build !ee && !saas

package component

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
)

// resolveJobPriority rejects a priority tier in CE, where job priority is not offered.
func resolveJobPriority(ctx context.Context, store database.ClusterWorkflowPriorityStore, clusterID string, tierID int64) (int32, error) {
	if tierID != 0 {
		return 0, errorx.InvalidJobPriority(errJobPriorityNotSupported, nil)
	}
	return 0, nil
}
