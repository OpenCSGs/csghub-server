package component

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestHFDataset_GetPathsInfo(t *testing.T) {
	ctx := context.TODO()
	hc := initializeTestHFDatasetComponent(ctx, t)

	dataset := &database.Dataset{}
	hc.mocks.stores.DatasetMock().EXPECT().FindByPath(ctx, "ns", "n").Return(dataset, nil)
	hc.mocks.components.repo.EXPECT().AllowReadAccessRepo(ctx, dataset.Repository, "user").Return(true, nil)
	hc.mocks.gitServer.EXPECT().GetRepoFileContents(ctx, gitserver.GetRepoInfoByPathReq{
		Namespace: "ns",
		Name:      "n",
		Path:      "a/b",
		Ref:       "main",
		RepoType:  types.DatasetRepo,
	}).Return(&types.File{
		Type: "go", SHA: "sha", Size: 5, Path: "foo",
	}, nil)

	data, err := hc.GetPathsInfo(ctx, types.PathReq{
		Namespace:   "ns",
		Name:        "n",
		Ref:         "main",
		Path:        "a/b",
		CurrentUser: "user",
	})
	require.Nil(t, err)
	require.Equal(t, []types.HFDSPathInfo{
		{Type: "file", Path: "foo", Size: 5, OID: "sha"},
	}, data)

}

func TestHFDataset_GetDatasetTree(t *testing.T) {
	ctx := context.TODO()
	hc := initializeTestHFDatasetComponent(ctx, t)

	dataset := &database.Dataset{}
	hc.mocks.stores.DatasetMock().EXPECT().FindByPath(ctx, "ns", "n").Return(dataset, nil).Once()
	hc.mocks.components.repo.EXPECT().AllowReadAccessRepo(ctx, dataset.Repository, "user").Return(true, nil).Once()
	req := types.GetTreeRequest{
		Namespace: "ns", Name: "n", Ref: "main", Path: "a/b",
		CurrentUser: "user", Cursor: "previous", Limit: 10,
	}
	gitReq := req
	gitReq.RepoType = types.DatasetRepo
	page := &types.GetRepoFileTreeResp{
		Files: []*types.File{{Type: "file", SHA: "sha", Size: 5, Path: "foo"}}, Cursor: "next",
	}
	hc.mocks.gitServer.EXPECT().GetTree(ctx, gitReq).Return(page, nil).Once()

	got, err := hc.GetDatasetTree(ctx, req)
	require.NoError(t, err)
	require.Equal(t, page, got)
}

func TestHFDataset_GetDatasetTreeGitFileNotFound(t *testing.T) {
	ctx := context.TODO()
	hc := initializeTestHFDatasetComponent(ctx, t)

	dataset := &database.Dataset{}
	hc.mocks.stores.DatasetMock().EXPECT().FindByPath(ctx, "ns", "n").Return(dataset, nil)
	hc.mocks.components.repo.EXPECT().AllowReadAccessRepo(ctx, dataset.Repository, "user").Return(true, nil)
	gitErr := errorx.GitFileNotFound(errors.New("rpc error: code = NotFound desc = invalid revision or path"), errorx.Ctx())
	hc.mocks.gitServer.EXPECT().GetTree(ctx, types.GetTreeRequest{
		Namespace:   "ns",
		Name:        "n",
		Ref:         "main",
		Path:        "data",
		RepoType:    types.DatasetRepo,
		Recursive:   true,
		CurrentUser: "user",
		Limit:       types.MaxFileTreeSize,
		Cursor:      "",
	}).Return(nil, gitErr)

	_, err := hc.GetDatasetTree(ctx, types.GetTreeRequest{
		Namespace:   "ns",
		Name:        "n",
		Ref:         "main",
		Path:        "data",
		Limit:       types.MaxFileTreeSize,
		Recursive:   true,
		CurrentUser: "user",
	})
	require.Error(t, err)
	// The handler turns this into an HF 404 by checking errors.Is, so the component
	// must keep wrapping the git error with %w.
	require.True(t, errors.Is(err, errorx.ErrGitFileNotFound))
}
