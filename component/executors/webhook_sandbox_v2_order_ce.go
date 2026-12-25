//go:build !ee && !saas

package executors

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func newSandboxV2StatusLookup() sandboxV2StatusLookup {
	return nil
}

func (k *kserviceExecutorImpl) staleSandboxV2Event(context.Context, *database.Deploy, *types.ServiceEvent) (live int, stale bool) {
	return 0, false
}
