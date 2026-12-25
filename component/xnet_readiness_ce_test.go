//go:build !ee && !saas

package component

import (
	"testing"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func expectModelXnetEnableReadiness(_ *testing.T, _ *testRepoWithMocks, _ *database.Repository) *types.ModelXnetEnableOptions {
	return nil
}
