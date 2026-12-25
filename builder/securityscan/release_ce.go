//go:build !ee && !saas

package securityscan

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

const Enforced = false

type Gate struct{}

func NewGate(*config.Config) *Gate { return &Gate{} }
func (*Gate) Prepare(context.Context, types.DeployRequest) (*database.SpaceDeployRelease, error) {
	return nil, nil
}
func (*Gate) Save(context.Context, *database.SpaceDeployRelease, *database.DeployTask, *database.DeployTask) error {
	return nil
}
func (*Gate) Resume(context.Context, *database.Deploy, string, *types.ServingSpaceRelease) (*database.SpaceDeployRelease, error) {
	return nil, nil
}
func (*Gate) AuthorizeBuild(context.Context, *database.DeployTask, *types.ImageBuilderRequest) error {
	return nil
}
func (*Gate) AuthorizeRun(context.Context, *database.DeployTask, *types.RunRequest) error { return nil }

func NewPolicyGateWithStore(config.SecurityScanConfig, *database.SecurityScanStore) *Gate {
	return &Gate{}
}
