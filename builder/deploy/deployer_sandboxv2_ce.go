//go:build !ee && !saas

package deploy

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func (*deployer) prepareSandboxImage(context.Context, *types.DeployRequest) (string, error) {
	return "", nil
}

func (*deployer) restartSandboxImage(context.Context, *database.Deploy) (string, error) {
	return "", nil
}

// SandboxV2Deployer is empty in CE builds: sandbox-v2 is ee/saas only.
type SandboxV2Deployer interface {
}
