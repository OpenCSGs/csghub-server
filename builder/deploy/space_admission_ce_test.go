//go:build !ee && !saas

package deploy

import (
	"testing"

	"opencsg.com/csghub-server/common/types"
)

func prepareWakeupRelease(*testing.T, *deployer, *types.DeployRequest) {}
