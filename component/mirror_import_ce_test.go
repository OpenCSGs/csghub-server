//go:build !ee && !saas

package component

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

func TestMirrorImportUnavailableInCE(t *testing.T) {
	// No dependencies are configured: CE must reject both calls before any work.
	m := &mirrorComponentImpl{}
	tasks, err := m.CreateMirrorRepos(context.Background(), "admin", []types.CreateMirrorRepoReq{{RepoType: types.CodeRepo}})
	require.ErrorContains(t, err, "not implemented in CE version")
	require.Nil(t, tasks)
	tasks, err = m.GitlabTaskStatus(context.Background(), "admin", []int64{1})
	require.ErrorContains(t, err, "not implemented in CE version")
	require.Nil(t, tasks)
}
