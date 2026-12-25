//go:build !ee && !saas

package component

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func (c *spaceComponentImpl) spaceReleaseCommit(context.Context, *database.Repository) string {
	return ""
}

func setSpaceRestartOperator(*database.Deploy, string) error {
	return nil
}

func (c *spaceComponentImpl) requireSpaceWakeupAccess(context.Context, *database.Space, string) error {
	return nil
}

func bindSpaceWakeup(*types.DeployRequest, *database.Space, *database.Deploy, string) error {
	return nil
}
