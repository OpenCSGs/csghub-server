//go:build !ee && !saas

package component

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// CE has no XNet update validation; keep the shared update entry point unchanged.
func (c *repoComponentImpl) validateModelXnetEnable(_ context.Context, _ *database.Repository, _ string) (string, *types.ModelXnetEnableOptions, error) {
	return "", nil, nil
}

func (c *repoComponentImpl) verifyModelXnetReadinessRevision(_ context.Context, _ *database.Repository, _, _ string) error {
	return nil
}
