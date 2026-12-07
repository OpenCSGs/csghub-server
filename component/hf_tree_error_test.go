package component

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestHFRepoInfoPropagatesMissingRevision(t *testing.T) {
	_, err := GetFilePathObjects(context.Background(), "owner", "repo", "", types.DatasetRepo, "missing",
		func(context.Context, types.GetTreeRequest) (*types.GetRepoFileTreeResp, error) {
			return nil, errorx.ErrGitFileNotFound
		})
	require.ErrorIs(t, err, errorx.ErrGitFileNotFound)
}
