//go:build !ee && !saas

package activity

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// modelCacheSpec is a no-op in CE builds: the shared model cache is an
// enterprise feature, so deployments always download into the user's volume.
func (a *DeployActivity) modelCacheSpec(_ context.Context, _ *database.Deploy, _ string, _ map[string]string) *types.ModelCacheSpec {
	return nil
}
