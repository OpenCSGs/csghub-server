//go:build !ee && !saas

package activity

import (
	"testing"

	"github.com/stretchr/testify/mock"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func prepareSpaceActivity(t *testing.T, env *testEnv, _ *database.DeployTask, _ string) {
	t.Helper()
	env.mockGitServer.EXPECT().GetRepoLastCommit(mock.Anything, mock.Anything).Return(&types.Commit{ID: "1234567"}, nil)
}
