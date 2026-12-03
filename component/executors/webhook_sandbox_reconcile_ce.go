//go:build !ee && !saas

package executors

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
)

func (k *kserviceExecutorImpl) reconcileDeletedSandbox(context.Context, *database.Deploy) (bool, error) {
	return false, nil
}
