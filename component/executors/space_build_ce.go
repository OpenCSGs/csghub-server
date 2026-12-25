//go:build !ee && !saas

package executors

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func (*imagebuilderExecutorImpl) spaceBuildEvent(context.Context, *database.DeployTask, types.ImageBuilderEvent) error {
	return nil
}
