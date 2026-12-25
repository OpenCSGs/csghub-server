package component

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"
	"opencsg.com/csghub-server/builder/deploy"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestSpaceComponent_GetSupportedCUDAVersions(t *testing.T) {
	// Test case 1: GPU compute type with multiple CUDA versions
	t.Run("GPUComputeType", func(t *testing.T) {
		ctx := context.TODO()
		sc := initializeTestSpaceComponent(ctx, t)
		// Mock RuntimeFrameworksStore.FindSpaceLatestCUDAVersions to return multiple frameworks
		mockFrames := []database.RuntimeFramework{
			{
				FrameName:     "space",
				FrameVersion:  "2.0.0",
				FrameImage:    "space:2.0.0-gpu-11.8",
				ComputeType:   "gpu",
				DriverVersion: "11.8",
			},
			{
				FrameName:     "space",
				FrameVersion:  "2.0.0",
				FrameImage:    "space:2.0.0-gpu-12.1",
				ComputeType:   "gpu",
				DriverVersion: "12.1",
			},
			{
				FrameName:     "space",
				FrameVersion:  "2.0.0",
				FrameImage:    "space:2.0.0-gpu-12.2",
				ComputeType:   "gpu",
				DriverVersion: "12.2",
			},
		}

		// Set up the mock expectation
		sc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindSpaceSupportedCUDAVersions(ctx, "gpu").Return(mockFrames, nil)

		// Call the method under test
		versions, err := sc.GetSupportedCUDAVersions(ctx, "gpu")

		// Verify the result
		require.Nil(t, err)
		require.NotNil(t, versions)
		require.Equal(t, 3, len(versions))

	})

	// Test case 2: CPU compute type
	t.Run("CPUComputeType", func(t *testing.T) {
		ctx := context.TODO()
		sc := initializeTestSpaceComponent(ctx, t)
		// Mock RuntimeFrameworksStore.FindSpaceLatestCUDAVersions to return CPU framework
		mockFrames := []database.RuntimeFramework{
			{
				FrameName:     "space",
				FrameVersion:  "2.0.0",
				FrameImage:    "space:2.0.0-cpu",
				ComputeType:   "cpu",
				DriverVersion: "",
			},
		}

		// Set up the mock expectation
		sc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindSpaceSupportedCUDAVersions(ctx, "cpu").Return(mockFrames, nil)

		// Call the method under test
		versions, err := sc.GetSupportedCUDAVersions(ctx, "cpu")

		// Verify the result
		require.Nil(t, err)
		require.NotNil(t, versions)
		require.Equal(t, 1, len(versions))
	})

	// Test case 3: Empty result
	t.Run("EmptyResult", func(t *testing.T) {
		ctx := context.TODO()
		sc := initializeTestSpaceComponent(ctx, t)
		// Mock RuntimeFrameworksStore.FindSpaceLatestCUDAVersions to return empty slice
		mockFrames := []database.RuntimeFramework{}

		// Set up the mock expectation
		sc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindSpaceSupportedCUDAVersions(ctx, "gpu").Return(mockFrames, nil)

		// Call the method under test
		versions, err := sc.GetSupportedCUDAVersions(ctx, "gpu")

		// Verify the result
		require.Nil(t, err)
		require.Equal(t, 0, len(versions))
	})

	// Test case 4: Error case
	t.Run("ErrorCase", func(t *testing.T) {
		ctx := context.TODO()
		sc := initializeTestSpaceComponent(ctx, t)
		// Mock RuntimeFrameworksStore.FindSpaceLatestCUDAVersions to return error
		errMsg := "database error"

		// Set up the mock expectation
		sc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindSpaceSupportedCUDAVersions(ctx, "gpu").Return(nil, errors.New(errMsg))

		// Call the method under test
		versions, err := sc.GetSupportedCUDAVersions(ctx, "gpu")

		// Verify the result
		require.Nil(t, versions)
		require.Equal(t, errMsg, err.Error())
	})
}

func TestSpacesSupperLatestDriverVersion(t *testing.T) {
	mockFrames := []database.RuntimeFramework{
		{
			FrameName:     "space",
			FrameVersion:  "2.0.0",
			FrameImage:    "space:2.0.0-gpu-11.8",
			ComputeType:   "gpu",
			DriverVersion: "11.8",
		},
		{
			FrameName:     "space",
			FrameVersion:  "2.0.0",
			FrameImage:    "space:2.0.0-gpu-12.2",
			ComputeType:   "gpu",
			DriverVersion: "12.1.0",
		},
		{
			FrameName:     "space",
			FrameVersion:  "2.0.0",
			FrameImage:    "space:2.0.0-gpu-12.2",
			ComputeType:   "gpu",
			DriverVersion: "11.8.1",
		},
		{
			FrameName:     "space",
			FrameVersion:  "2.0.0",
			FrameImage:    "space:2.0.0-gpu-12.2",
			ComputeType:   "gpu",
			DriverVersion: "10.8.1",
		},
	}
	slices.SortFunc(mockFrames, func(i, j database.RuntimeFramework) int {
		if i.DriverVersion == "" {
			return -1
		}
		if j.DriverVersion == "" {
			return 1
		}
		iDriverVersion, jDriverVersion := i.DriverVersion, j.DriverVersion
		// Pre-process: semver package requires version to start with "v", so we add it uniformly
		if !strings.HasPrefix(iDriverVersion, "v") {
			iDriverVersion = fmt.Sprintf("v%s", iDriverVersion)
		}
		if !strings.HasPrefix(jDriverVersion, "v") {
			jDriverVersion = fmt.Sprintf("v%s", jDriverVersion)
		}

		// 1: a > b
		// 0: a == b
		// -1: a < b
		return semver.Compare(iDriverVersion, jDriverVersion)
	})
	require.Equal(t, "12.1.0", mockFrames[len(mockFrames)-1].DriverVersion)
}

func TestSpaceComponent_Show(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	dbRepo := &database.Repository{ID: 123, Name: "n", Path: "foo/bar", Tags: []database.Tag{{Name: "t1"}}}
	dbSpace := &database.Space{
		ID:         1,
		Repository: dbRepo,
		HasAppFile: true,
	}

	sc.mocks.stores.SpaceMock().EXPECT().FindByPath(ctx, "ns", "n").Return(dbSpace, nil)
	sc.mocks.components.repo.EXPECT().GetUserRepoPermission(ctx, "user", dbRepo).Return(
		&types.UserRepoPermission{CanRead: true, CanWrite: true}, nil,
	)
	sc.mocks.components.repo.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&types.Namespace{Path: "ns"}, nil)

	sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeployBySpaceID(ctx, int64(1)).Return(
		&database.Deploy{
			SvcName: "svc",
		}, nil,
	)

	sc.mocks.deployer.EXPECT().GetReplica(ctx, types.DeployRequest{
		SpaceID:   1,
		Namespace: "ns",
		Name:      "n",
		SvcName:   "svc",
	}).Return(0, 0, nil, nil)

	sc.mocks.stores.UserLikesMock().EXPECT().IsExist(ctx, "user", int64(123)).Return(true, nil)

	sc.mocks.deployer.EXPECT().Status(ctx, mock.Anything, false).Return("svc", common.Stopped, nil, nil)
	space, err := sc.Show(ctx, "ns", "n", "user", false)
	require.Nil(t, err)
	require.Equal(t, &types.Space{
		ID:           1,
		Name:         "n",
		Namespace:    &types.Namespace{Path: "ns"},
		UserLikes:    true,
		RepositoryID: 123,
		Status:       "Stopped",
		CanWrite:     true,
		CanRead:      true,
		User:         &types.User{},
		Path:         "foo/bar",
		Repository: &types.Repository{
			HTTPCloneURL: "/s/foo/bar.git",
			SSHCloneURL:  ":s/foo/bar.git",
		},
		Tags:     []types.RepoTag{{Name: "t1"}},
		Endpoint: "endpoint/svc",
		SvcName:  "svc",
	}, space)
	require.Equal(t, []types.RepoTag{{Name: "t1"}}, space.Tags)
}

func TestSpaceComponent_Index(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	sc.mocks.components.repo.EXPECT().PublicToUser(
		ctx, types.SpaceRepo, "user", &types.RepoFilter{Sort: "z", Username: "user"}, 10, 1).Return([]*database.Repository{
		{
			ID:   123,
			Name: "r1",
			Tags: []database.Tag{{Name: "t1"}},
			User: database.User{
				ID:       1,
				Username: "user",
				NickName: "nickname",
				Avatar:   "avatar",
			},
		},
		{
			ID:   124,
			Name: "r2",
			Tags: []database.Tag{{Name: "t2"}},
			User: database.User{
				ID:       1,
				Username: "user",
				NickName: "nickname",
				Avatar:   "avatar",
			},
		},
	}, 100, nil)

	sc.mocks.stores.SpaceMock().EXPECT().ByRepoIDs(ctx, []int64{123, 124}).Return(
		[]database.Space{
			{ID: 11, RepositoryID: 123, Env: "SECRET_ENV=1", Secrets: "API_KEY=secret1", Repository: &database.Repository{
				ID:   123,
				Name: "r1",
				User: database.User{
					ID:       1,
					Username: "user",
					NickName: "nickname",
					Avatar:   "avatar",
				},
			}},
			{ID: 12, RepositoryID: 124, Env: "SECRET_ENV=2", Secrets: "API_KEY=secret2", Repository: &database.Repository{
				ID:   124,
				Name: "r2",
				User: database.User{
					ID:       1,
					Username: "user",
					NickName: "nickname",
					Avatar:   "avatar",
				},
			}},
			{ID: 12, RepositoryID: 124, Repository: &database.Repository{
				ID:   124,
				Name: "r2",
				User: database.User{
					ID:       1,
					Username: "user",
					NickName: "nickname",
					Avatar:   "avatar",
				},
			}},
		}, nil,
	)

	data, total, err := sc.Index(ctx, &types.RepoFilter{Sort: "z", Username: "user"}, 10, 1, false)
	require.Nil(t, err)
	require.Equal(t, 100, total)
	for _, sp := range data {
		require.Empty(t, sp.Secrets)
		require.Empty(t, sp.Env)
	}
	require.Equal(t, []*types.Space{
		{
			RepositoryID: 123, Name: "r1", Tags: []types.RepoTag{{Name: "t1"}},
			Status:        "NoAppFile",
			RecomOpWeight: 0,
			User: &types.User{
				Nickname: "nickname",
				Avatar:   "avatar",
			},
		},
		{
			RepositoryID: 124, Name: "r2", Tags: []types.RepoTag{{Name: "t2"}},
			Status:        "NoAppFile",
			RecomOpWeight: 0,
			User: &types.User{
				Nickname: "nickname",
				Avatar:   "avatar",
			},
		},
	}, data)

}

func TestSpaceComponent_IndexIncludesDeploymentIdentity(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)
	filter := &types.RepoFilter{SpaceSDK: types.MCPSERVER.Name, Status: SpaceStatusRunning}
	repo := &database.Repository{
		ID:   123,
		Name: "file-parser",
		Path: "luojun/file-parser",
		User: database.User{},
	}

	sc.mocks.components.repo.EXPECT().PublicToUser(
		ctx, types.SpaceRepo, "", filter, 20, 1,
	).Return([]*database.Repository{repo}, 1, nil).Once()
	sc.mocks.stores.SpaceMock().EXPECT().ByRepoIDs(ctx, []int64{123}).Return([]database.Space{{
		ID:           7,
		RepositoryID: 123,
		Repository:   repo,
		HasAppFile:   true,
		Sdk:          types.MCPSERVER.Name,
	}}, nil).Once()
	sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeploysBySpaceIDs(ctx, []int64{7}).
		Return(map[int64]*database.Deploy{
			7: {ID: 88, ClusterID: "cluster-1", SvcName: "u-luojun-file-parser", Status: 23},
		}, nil).Once()

	spaces, total, err := sc.Index(ctx, filter, 20, 1, false)

	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, spaces, 1)
	require.Equal(t, "u-luojun-file-parser", spaces[0].SvcName)
	require.Equal(t, int64(88), spaces[0].DeployID)
	require.Equal(t, "cluster-1", spaces[0].ClusterID)
}

func TestSpaceComponent_Index_HalfCreatedRepos(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	sc.mocks.components.repo.EXPECT().PublicToUser(
		ctx, types.SpaceRepo, "user", &types.RepoFilter{Sort: "z", Username: "user"}, 10, 1).Return([]*database.Repository{
		{
			ID:   123,
			Name: "r1",
			Tags: []database.Tag{{Name: "t1"}},
			User: database.User{
				ID:       1,
				Username: "user",
				NickName: "nickname",
				Avatar:   "avatar",
			},
		},
		{
			ID:   124,
			Name: "r2",
			Tags: []database.Tag{{Name: "t2"}},
			User: database.User{
				ID:       1,
				Username: "user",
				NickName: "nickname",
				Avatar:   "avatar",
			},
		},
		{
			ID:   125,
			Name: "half-created",
			Tags: []database.Tag{{Name: "t3"}},
			User: database.User{
				ID:       1,
				Username: "user",
				NickName: "nickname",
				Avatar:   "avatar",
			},
		}, // This is a half-created repo with no space
	}, 3, nil) // Total should be 3

	sc.mocks.stores.SpaceMock().EXPECT().ByRepoIDs(ctx, []int64{123, 124, 125}).Return(
		[]database.Space{
			{ID: 11, RepositoryID: 123, Repository: &database.Repository{
				ID:   123,
				Name: "r1",
				User: database.User{
					ID:       1,
					Username: "user",
					NickName: "nickname",
					Avatar:   "avatar",
				},
			}},
			{ID: 12, RepositoryID: 124, Repository: &database.Repository{
				ID:   124,
				Name: "r2",
				User: database.User{
					ID:       1,
					Username: "user",
					NickName: "nickname",
					Avatar:   "avatar",
				},
			}},
		}, nil,
	)

	data, total, err := sc.Index(ctx, &types.RepoFilter{Sort: "z", Username: "user"}, 10, 1, false)
	require.Nil(t, err)
	require.Equal(t, 3, total) // Total should match PublicToUser's return value
	require.Len(t, data, 2)    // But only 2 spaces should be returned

	require.Equal(t, []*types.Space{
		{
			RepositoryID: 123, Name: "r1", Tags: []types.RepoTag{{Name: "t1"}},
			Status:        "NoAppFile",
			RecomOpWeight: 0,
			User: &types.User{
				Nickname: "nickname",
				Avatar:   "avatar",
			},
		},
		{
			RepositoryID: 124, Name: "r2", Tags: []types.RepoTag{{Name: "t2"}},
			Status:        "NoAppFile",
			RecomOpWeight: 0,
			User: &types.User{
				Nickname: "nickname",
				Avatar:   "avatar",
			},
		},
	}, data)

}

func TestSpaceComponent_OrgSpaces(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	sc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "user", "ns", rebac.NamespaceCanRead).Return(true, nil)
	sc.mocks.stores.SpaceMock().EXPECT().ByOrgPath(ctx, "ns", 10, 1, false).Return(
		[]database.Space{
			{ID: 1, Repository: &database.Repository{ID: 11, Name: "r1"}},
			{ID: 2, Repository: &database.Repository{ID: 12, Name: "r2"}},
		}, 100, nil,
	)

	data, total, err := sc.OrgSpaces(ctx, &types.OrgDatasetsReq{
		Namespace:   "ns",
		CurrentUser: "user",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 100, total)
	require.Equal(t, []types.Space{
		{ID: 1, Name: "r1", RepositoryID: 11, Status: "NoAppFile"},
		{ID: 2, Name: "r2", RepositoryID: 12, Status: "NoAppFile"},
	}, data)

}

func TestSpaceComponent_UserSpaces(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	sc.mocks.stores.SpaceMock().EXPECT().ByUsername(ctx, &types.UserSpacesReq{
		Owner:       "owner",
		CurrentUser: "user",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	}, true).Return(
		[]database.Space{
			{ID: 1, RepositoryID: 11, Repository: &database.Repository{ID: 11, Name: "r1"}},
			{ID: 2, RepositoryID: 12, Repository: &database.Repository{ID: 12, Name: "r2"}},
		}, 100, nil,
	)

	data, total, err := sc.UserSpaces(ctx, &types.UserSpacesReq{
		Owner:       "owner",
		CurrentUser: "user",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 100, total)
	require.Equal(t, []types.Space{
		{ID: 1, Name: "r1", RepositoryID: 11, Status: "NoAppFile"},
		{ID: 2, Name: "r2", RepositoryID: 12, Status: "NoAppFile"},
	}, data)

}

func TestSpaceComponent_UserLikeSpaces(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	sc.mocks.stores.SpaceMock().EXPECT().ByUserLikes(ctx, int64(111), 10, 1).Return(
		[]database.Space{
			{ID: 1, RepositoryID: 11, Repository: &database.Repository{ID: 11, Name: "r1"}},
			{ID: 2, RepositoryID: 12, Repository: &database.Repository{ID: 12, Name: "r2"}},
		}, 100, nil,
	)

	data, total, err := sc.UserLikesSpaces(ctx, &types.UserCollectionReq{
		Owner:       "owner",
		CurrentUser: "user",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	}, 111)
	require.Nil(t, err)
	require.Equal(t, 100, total)
	require.Equal(t, []types.Space{
		{ID: 1, Name: "r1", Status: "NoAppFile"},
		{ID: 2, Name: "r2", Status: "NoAppFile"},
	}, data)

}

func TestSpaceComponent_ListByPath(t *testing.T) {
	ctx := context.TODO()

	t.Run("empty paths returns nil without store call", func(t *testing.T) {
		sc := initializeTestSpaceComponent(ctx, t)
		data, err := sc.ListByPath(ctx, nil, "")
		require.NoError(t, err)
		require.Nil(t, data)
	})

	t.Run("anonymous user sees only public spaces without secrets or env", func(t *testing.T) {
		sc := initializeTestSpaceComponent(ctx, t)
		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"pub/s1", "priv/s2"}, true).Return(
			[]database.Space{
				{
					ID: 1, RepositoryID: 11, Env: `{"TOKEN":"secret-env"}`, Secrets: `{"KEY":"secret-val"}`,
					Repository: &database.Repository{ID: 11, Name: "s1", Path: "pub/s1", Private: false},
				},
				// Defense-in-depth: even if store returned a private row, anonymous must still drop it.
				{
					ID: 2, RepositoryID: 12, Env: `{"TOKEN":"priv-env"}`, Secrets: `{"KEY":"priv-val"}`,
					Repository: &database.Repository{ID: 12, Name: "s2", Path: "priv/s2", Private: true},
				},
			}, nil,
		).Once()

		data, err := sc.ListByPath(ctx, []string{"pub/s1", "priv/s2"}, "")
		require.NoError(t, err)
		require.Equal(t, []*types.Space{
			{Name: "s1", Path: "pub/s1", Status: "NoAppFile", RepositoryID: 11},
		}, data)
		require.Empty(t, data[0].Secrets)
		require.Empty(t, data[0].Env)
	})

	t.Run("authenticated user filters private spaces via AllowReadAccessRepo and strips secrets and env", func(t *testing.T) {
		sc := initializeTestSpaceComponent(ctx, t)
		privAllowedRepo := &database.Repository{ID: 12, Name: "s2", Path: "alice/priv", Private: true}
		privDeniedRepo := &database.Repository{ID: 13, Name: "s3", Path: "bob/priv", Private: true}

		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"pub/s1", "alice/priv", "bob/priv"}, false).Return(
			[]database.Space{
				{
					ID: 1, RepositoryID: 11, Env: `{"E":"1"}`, Secrets: `{"S":"1"}`,
					Repository: &database.Repository{ID: 11, Name: "s1", Path: "pub/s1", Private: false},
				},
				{
					ID: 2, RepositoryID: 12, Env: `{"E":"2"}`, Secrets: `{"S":"2"}`,
					Repository: privAllowedRepo,
				},
				{
					ID: 3, RepositoryID: 13, Env: `{"E":"3"}`, Secrets: `{"S":"3"}`,
					Repository: privDeniedRepo,
				},
			}, nil,
		).Once()
		sc.mocks.components.repo.EXPECT().AllowReadAccessRepo(ctx, privAllowedRepo, "alice").Return(true, nil).Once()
		sc.mocks.components.repo.EXPECT().AllowReadAccessRepo(ctx, privDeniedRepo, "alice").Return(false, nil).Once()

		data, err := sc.ListByPath(ctx, []string{"pub/s1", "alice/priv", "bob/priv"}, "alice")
		require.NoError(t, err)
		require.Equal(t, []*types.Space{
			{Name: "s1", Path: "pub/s1", Private: false, Status: "NoAppFile", RepositoryID: 11},
			{Name: "s2", Path: "alice/priv", Private: true, Status: "NoAppFile", RepositoryID: 12},
		}, data)
		for _, sp := range data {
			require.Empty(t, sp.Secrets)
			require.Empty(t, sp.Env)
		}
	})

	t.Run("permission check error fails closed", func(t *testing.T) {
		sc := initializeTestSpaceComponent(ctx, t)
		privRepo := &database.Repository{ID: 12, Name: "s2", Path: "bob/priv", Private: true}
		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"bob/priv"}, false).Return(
			[]database.Space{{ID: 2, RepositoryID: 12, Repository: privRepo}}, nil,
		).Once()
		sc.mocks.components.repo.EXPECT().AllowReadAccessRepo(ctx, privRepo, "alice").Return(false, errors.New("rebac error")).Once()

		data, err := sc.ListByPath(ctx, []string{"bob/priv"}, "alice")
		require.Error(t, err)
		require.Nil(t, data)
	})
}

func TestSpaceComponent_AllowCallApi(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	sc.mocks.stores.SpaceMock().EXPECT().ByID(ctx, int64(123)).Return(&database.Space{
		Repository: &database.Repository{Path: "foo/bar", RepositoryType: types.ModelRepo},
	}, nil)

	sc.mocks.components.repo.EXPECT().AllowReadAccess(ctx, types.ModelRepo, "foo", "bar", "user").Return(true, nil)
	allow, err := sc.AllowCallApi(ctx, 123, "user")
	require.Nil(t, err)
	require.True(t, allow)

}

func TestSpaceComponent_Wakeup(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)
	t.Run("Wakeup", func(t *testing.T) {
		sc.mocks.stores.SpaceMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Space{
			ID:         1,
			HasAppFile: true,
			Repository: &database.Repository{User: database.User{Username: "user"}},
		}, nil)

		sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeployBySpaceID(ctx, int64(1)).Return(
			&database.Deploy{SvcName: "svc"}, nil,
		)

		want := types.DeployRequest{
			SpaceID: 1, Namespace: "ns", Name: "n", SvcName: "svc",
		}
		if spaceAdmissionEnabled {
			want.Annotation = `{"hub-deploy-user":"user","hub-res-name":"ns/n","hub-res-type":"space"}`
		}
		sc.mocks.deployer.EXPECT().Wakeup(ctx, want).Return(nil)

		err := sc.Wakeup(ctx, "ns", "n", "user")
		require.Nil(t, err)
	})
	t.Run("WakeupWithoutAppFile", func(t *testing.T) {
		sc.mocks.stores.SpaceMock().EXPECT().FindByPath(ctx, "ns2", "n2").Return(&database.Space{
			ID:         1,
			HasAppFile: false,
			Repository: &database.Repository{User: database.User{Username: "user"}},
		}, nil)

		err := sc.Wakeup(ctx, "ns2", "n2", "user")
		require.Equal(t, true, errors.Is(err, errorx.ErrNoEntryFile))
	})

}

func TestSpaceComponent_Stop(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	t.Run("Stop", func(t *testing.T) {
		sc.mocks.stores.SpaceMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Space{
			ID:         1,
			HasAppFile: true,
			Repository: &database.Repository{User: database.User{Username: "user"}},
		}, nil)

		sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeployBySpaceID(ctx, int64(1)).Return(
			&database.Deploy{SvcName: "svc", RepoID: 1, UserID: 2, ID: 3}, nil,
		)

		sc.mocks.deployer.EXPECT().Stop(ctx, types.DeployRequest{
			SpaceID:   1,
			Namespace: "ns",
			Name:      "n",
			SvcName:   "svc",
		}).Return(nil)
		sc.mocks.stores.DeployTaskMock().EXPECT().StopDeploy(
			ctx, types.SpaceRepo, int64(1), int64(3),
		).Return(nil)

		err := sc.Stop(ctx, "ns", "n", "user")
		require.Nil(t, err)
	})
	t.Run("StopByNonCreator", func(t *testing.T) {
		sc.mocks.stores.SpaceMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Space{
			ID:         1,
			HasAppFile: true,
			Repository: &database.Repository{User: database.User{Username: "creator"}},
		}, nil)
		sc.mocks.userSvcClient.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&rpc.Namespace{
			Path:   "ns",
			NSType: types.UserNamespaceType,
		}, nil)

		err := sc.Stop(ctx, "ns", "n", "operator")
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})
}

func TestSpaceComponent_DeployRejectsActorResource(t *testing.T) {
	for name, mask := range map[string]types.ScenarioType{
		"actor only":       types.ScenarioSubstrateActor,
		"mixed with space": types.ScenarioSubstrateActor | types.ScenarioSpace,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			sc := initializeTestSpaceComponent(ctx, t)
			sc.mocks.stores.SpaceMock().EXPECT().FindByPath(ctx, "owner", "demo").Return(&database.Space{
				ID: 1, SKU: "42", HasAppFile: true,
				Repository: &database.Repository{Path: "owner/demo", User: database.User{Username: "owner"}},
			}, nil).Once()
			sc.mocks.components.repo.EXPECT().GetNamespaceBillingUUID(ctx, "owner").Return("billing", nil).Once()
			sc.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, int64(42)).Return(&database.SpaceResource{
				ID: 42, Scenarios: int64(mask),
			}, nil).Once()

			id, err := sc.Deploy(ctx, "owner", "demo", "owner")
			require.ErrorIs(t, err, errorx.ErrResourceScenarioMismatch)
			require.Equal(t, int64(-1), id)
			sc.mocks.components.repo.AssertNumberOfCalls(t, "CheckAccountAndResource", 0)
			sc.mocks.deployer.AssertNumberOfCalls(t, "Deploy", 0)
		})
	}
}

func TestSpaceComponent_DeployByNonCreator(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	sc.mocks.userSvcClient.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&rpc.Namespace{
		Path:   "ns",
		NSType: types.UserNamespaceType,
	}, nil)
	sc.mocks.stores.SpaceMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Space{
		ID:         1,
		HasAppFile: true,
		Repository: &database.Repository{User: database.User{Username: "creator"}},
	}, nil)

	_, err := sc.Deploy(ctx, "ns", "n", "operator")
	require.ErrorIs(t, err, errorx.ErrForbidden)
}

func TestSpaceComponent_StopByOrgAdminOrWriter(t *testing.T) {
	ctx := context.TODO()
	tests := []struct {
		name       string
		operator   string
		writeAllow bool
	}{
		{name: "OrgAdmin", operator: "admin", writeAllow: true},
		{name: "OrgWriter", operator: "writer", writeAllow: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sc := initializeTestSpaceComponent(ctx, t)
			sc.mocks.userSvcClient.EXPECT().GetNameSpaceInfo(ctx, "org1").Return(&rpc.Namespace{
				Path:   "org1",
				NSType: types.OrganizationNamespaceType,
			}, nil)
			sc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, tt.operator, "org1", rebac.NamespaceCanWrite).
				Return(tt.writeAllow, nil)
			sc.mocks.stores.SpaceMock().EXPECT().FindByPath(ctx, "org1", "n").Return(&database.Space{
				ID:         1,
				HasAppFile: true,
				Repository: &database.Repository{User: database.User{Username: "creator"}},
			}, nil)
			sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeployBySpaceID(ctx, int64(1)).Return(
				&database.Deploy{SvcName: "svc", RepoID: 1, UserID: 2, ID: 3}, nil,
			)
			sc.mocks.deployer.EXPECT().Stop(ctx, types.DeployRequest{
				SpaceID:   1,
				Namespace: "org1",
				Name:      "n",
				SvcName:   "svc",
			}).Return(nil)
			sc.mocks.stores.DeployTaskMock().EXPECT().StopDeploy(
				ctx, types.SpaceRepo, int64(1), int64(3),
			).Return(nil)

			require.Nil(t, sc.Stop(ctx, "org1", "n", tt.operator))
		})
	}
}

func TestSpaceComponent_StopByOrgUserWithoutPermission(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	sc.mocks.userSvcClient.EXPECT().GetNameSpaceInfo(ctx, "org1").Return(&rpc.Namespace{
		Path:   "org1",
		NSType: types.OrganizationNamespaceType,
	}, nil)
	sc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "member", "org1", rebac.NamespaceCanWrite).
		Return(false, nil)
	sc.mocks.stores.SpaceMock().EXPECT().FindByPath(ctx, "org1", "n").Return(&database.Space{
		ID:         1,
		HasAppFile: true,
		Repository: &database.Repository{User: database.User{Username: "creator"}},
	}, nil)

	err := sc.Stop(ctx, "org1", "n", "member")
	require.ErrorIs(t, err, errorx.ErrForbidden)
}

func TestSpaceComponent_FixHasEntryFile(t *testing.T) {

	cases := []struct {
		nginx bool
		name  string
		tp    string
		exist bool
	}{
		{false, "app.py", "file", true},
		{false, "app.py", "foo", false},
		{false, "z.py", "file", false},
		{true, "app.py", "file", false},
		{true, "nginx.conf", "file", true},
	}

	for _, c := range cases {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {

			ctx := context.TODO()
			sc := initializeTestSpaceComponent(ctx, t)

			sc.mocks.gitServer.EXPECT().GetRepoFileTree(ctx, gitserver.GetRepoInfoByPathReq{
				Namespace: "foo",
				Name:      "bar",
				RepoType:  types.SpaceRepo,
			}).Return([]*types.File{
				{Type: c.tp, Path: c.name},
			}, nil)
			sdk := ""
			if c.nginx {
				sdk = types.NGINX.Name
			}
			exist := sc.HasEntryFile(ctx, &database.Space{
				Repository: &database.Repository{Path: "foo/bar"},
				Sdk:        sdk,
			})
			require.Equal(t, c.exist, exist)
		})
	}
}

func TestSpaceComponent_Logs(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)
	sc.mocks.stores.SpaceMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Space{
		ID: 1,
	}, nil)

	sc.mocks.deployer.EXPECT().Logs(ctx, types.DeployRequest{
		SpaceID:   1,
		Namespace: "ns",
		Name:      "n",
	}).Return(&deploy.MultiLogReader{}, nil)

	r, err := sc.Logs(ctx, "ns", "n", "", "")

	require.Nil(t, err)
	require.Equal(t, &deploy.MultiLogReader{}, r)

}

func TestSpaceComponent_GetByID(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)
	sc.mocks.stores.SpaceMock().EXPECT().ByID(ctx, int64(1)).Return(&database.Space{
		ID: 1,
	}, nil)

	r, err := sc.GetByID(ctx, int64(1))

	require.Nil(t, err)
	require.Equal(t, &database.Space{
		ID: 1,
	}, r)
}

func TestSpaceComponent_MCPIndex(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	sc.mocks.components.repo.EXPECT().PublicToUser(
		ctx, types.SpaceRepo, "user", &types.RepoFilter{Sort: "z", Username: "user"}, 10, 1).Return([]*database.Repository{
		{ID: 123, Name: "r1", Tags: []database.Tag{{Name: "t1"}}},
		{ID: 124, Name: "r2", Tags: []database.Tag{{Name: "t2"}}},
	}, 100, nil)

	sc.mocks.stores.SpaceMock().EXPECT().ByRepoIDs(ctx, []int64{123, 124}).Return(
		[]database.Space{
			{ID: 11, RepositoryID: 123, Repository: &database.Repository{
				ID:   123,
				Name: "r1",
			}},
			{ID: 12, RepositoryID: 124, Repository: &database.Repository{
				ID:   124,
				Name: "r2",
			}},
		}, nil,
	)

	data, total, err := sc.MCPIndex(ctx, &types.RepoFilter{Sort: "z", Username: "user"}, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 100, total)
	require.Equal(t, []*types.MCPService{
		{ID: 11, RepositoryID: 123, Name: "r1", Status: "NoAppFile"},
		{ID: 12, RepositoryID: 124, Name: "r2", Status: "NoAppFile"},
	}, data)

}

func TestSpaceComponent_GetMCPServiceBySvcName(t *testing.T) {
	ctx := context.Background()
	sc := initializeTestSpaceComponent(ctx, t)
	svcName := "test-svc"
	currentUser := "testuser"

	deploy := &database.Deploy{
		ID:      1,
		SpaceID: 1,
		SvcName: svcName,
		Status:  23, // Corresponds to Running
		RepoID:  1,
	}

	repo := database.Repository{
		ID:          1,
		Name:        "test-space",
		Path:        "test/test-space",
		Description: "test description",
		License:     "mit",
		Private:     false,
		User:        database.User{},
	}

	space := &database.Space{
		ID:           1,
		RepositoryID: 1,
		Repository:   &repo,
		HasAppFile:   true,
		Env:          "{}",
	}

	t.Run("success with deploy endpoint", func(t *testing.T) {
		deployWithEndpoint := *deploy
		deployWithEndpoint.Endpoint = "http://test-svc.spaces.stg.internal"
		sc.mocks.stores.DeployTaskMock().EXPECT().GetDeployBySvcName(ctx, svcName).Return(&deployWithEndpoint, nil).Once()
		sc.mocks.stores.SpaceMock().EXPECT().ByID(ctx, deployWithEndpoint.SpaceID).Return(space, nil).Once()
		sc.mocks.components.repo.EXPECT().AllowAccessEndpoint(ctx, currentUser, &deployWithEndpoint).Return(true, nil).Once()

		mcpService, err := sc.GetMCPServiceBySvcName(ctx, svcName, currentUser)

		require.NoError(t, err)
		require.NotNil(t, mcpService)
		require.Equal(t, space.ID, mcpService.ID)
		require.Equal(t, "test-space", mcpService.Name)
		require.Equal(t, "test/test-space", mcpService.Path)
		require.Equal(t, "test-svc", mcpService.SvcName)
		require.Equal(t, "Running", mcpService.Status)
		require.Equal(t, "http://test-svc.spaces.stg.internal", mcpService.Endpoint)
		require.Empty(t, mcpService.ProxyHost)
	})

	t.Run("success with cluster AppEndpoint rewrite", func(t *testing.T) {
		deployWithEndpoint := *deploy
		deployWithEndpoint.Endpoint = "http://test-svc.spaces.remote.internal"
		deployWithEndpoint.ClusterID = "cluster-remote"
		sc.mocks.stores.DeployTaskMock().EXPECT().GetDeployBySvcName(ctx, svcName).Return(&deployWithEndpoint, nil).Once()
		sc.mocks.stores.SpaceMock().EXPECT().ByID(ctx, deployWithEndpoint.SpaceID).Return(space, nil).Once()
		sc.mocks.components.repo.EXPECT().AllowAccessEndpoint(ctx, currentUser, &deployWithEndpoint).Return(true, nil).Once()
		sc.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster-remote").Return(database.ClusterInfo{
			ClusterID:   "cluster-remote",
			AppEndpoint: "http://remote-app.example.com",
		}, nil).Once()

		mcpService, err := sc.GetMCPServiceBySvcName(ctx, svcName, currentUser)

		require.NoError(t, err)
		require.NotNil(t, mcpService)
		require.Equal(t, "http://remote-app.example.com", mcpService.Endpoint)
		require.Equal(t, "test-svc.spaces.remote.internal", mcpService.ProxyHost)
	})

	t.Run("success with empty AppEndpoint keeps deploy endpoint", func(t *testing.T) {
		deployWithEndpoint := *deploy
		deployWithEndpoint.Endpoint = "http://test-svc.spaces.stg.internal"
		deployWithEndpoint.ClusterID = "cluster-local"
		sc.mocks.stores.DeployTaskMock().EXPECT().GetDeployBySvcName(ctx, svcName).Return(&deployWithEndpoint, nil).Once()
		sc.mocks.stores.SpaceMock().EXPECT().ByID(ctx, deployWithEndpoint.SpaceID).Return(space, nil).Once()
		sc.mocks.components.repo.EXPECT().AllowAccessEndpoint(ctx, currentUser, &deployWithEndpoint).Return(true, nil).Once()
		sc.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster-local").Return(database.ClusterInfo{
			ClusterID:   "cluster-local",
			AppEndpoint: "",
		}, nil).Once()

		mcpService, err := sc.GetMCPServiceBySvcName(ctx, svcName, currentUser)

		require.NoError(t, err)
		require.NotNil(t, mcpService)
		require.Equal(t, "http://test-svc.spaces.stg.internal", mcpService.Endpoint)
		require.Empty(t, mcpService.ProxyHost)
	})

	t.Run("cluster lookup error", func(t *testing.T) {
		deployWithEndpoint := *deploy
		deployWithEndpoint.Endpoint = "http://test-svc.spaces.remote.internal"
		deployWithEndpoint.ClusterID = "cluster-missing"
		sc.mocks.stores.DeployTaskMock().EXPECT().GetDeployBySvcName(ctx, svcName).Return(&deployWithEndpoint, nil).Once()
		sc.mocks.stores.SpaceMock().EXPECT().ByID(ctx, deployWithEndpoint.SpaceID).Return(space, nil).Once()
		sc.mocks.components.repo.EXPECT().AllowAccessEndpoint(ctx, currentUser, &deployWithEndpoint).Return(true, nil).Once()
		sc.mocks.stores.ClusterInfoMock().EXPECT().ByClusterID(ctx, "cluster-missing").Return(database.ClusterInfo{}, errors.New("cluster not found")).Once()

		_, err := sc.GetMCPServiceBySvcName(ctx, svcName, currentUser)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get cluster by id")
	})

	t.Run("success falls back to public endpoint", func(t *testing.T) {
		sc.mocks.stores.DeployTaskMock().EXPECT().GetDeployBySvcName(ctx, svcName).Return(deploy, nil).Once()
		sc.mocks.stores.SpaceMock().EXPECT().ByID(ctx, deploy.SpaceID).Return(space, nil).Once()
		sc.mocks.components.repo.EXPECT().AllowAccessEndpoint(ctx, currentUser, deploy).Return(true, nil).Once()

		mcpService, err := sc.GetMCPServiceBySvcName(ctx, svcName, currentUser)

		require.NoError(t, err)
		require.NotNil(t, mcpService)
		require.Equal(t, space.ID, mcpService.ID)
		require.Equal(t, "test-space", mcpService.Name)
		require.Equal(t, "test/test-space", mcpService.Path)
		require.Equal(t, "test-svc", mcpService.SvcName)
		require.Equal(t, "Running", mcpService.Status)
		require.Equal(t, "endpoint/test-svc", mcpService.Endpoint)
		require.Empty(t, mcpService.ProxyHost)
	})

	t.Run("anonymous user denied", func(t *testing.T) {
		deployWithEndpoint := *deploy
		deployWithEndpoint.Endpoint = "http://test-svc.spaces.stg.internal"
		deployWithEndpoint.SecureLevel = types.EndpointPublic
		sc.mocks.stores.DeployTaskMock().EXPECT().GetDeployBySvcName(ctx, svcName).Return(&deployWithEndpoint, nil).Once()
		sc.mocks.stores.SpaceMock().EXPECT().ByID(ctx, deployWithEndpoint.SpaceID).Return(space, nil).Once()
		sc.mocks.components.repo.EXPECT().AllowAccessEndpoint(ctx, "", &deployWithEndpoint).Return(false, nil).Once()

		_, err := sc.GetMCPServiceBySvcName(ctx, svcName, "")
		require.Error(t, err)
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("private endpoint denied for non-member", func(t *testing.T) {
		deployWithEndpoint := *deploy
		deployWithEndpoint.Endpoint = "http://test-svc.spaces.stg.internal"
		deployWithEndpoint.SecureLevel = types.EndpointPrivate
		sc.mocks.stores.DeployTaskMock().EXPECT().GetDeployBySvcName(ctx, svcName).Return(&deployWithEndpoint, nil).Once()
		sc.mocks.stores.SpaceMock().EXPECT().ByID(ctx, deployWithEndpoint.SpaceID).Return(space, nil).Once()
		sc.mocks.components.repo.EXPECT().AllowAccessEndpoint(ctx, "outsider", &deployWithEndpoint).Return(false, nil).Once()

		_, err := sc.GetMCPServiceBySvcName(ctx, svcName, "outsider")
		require.Error(t, err)
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("private endpoint allowed for owner", func(t *testing.T) {
		deployWithEndpoint := *deploy
		deployWithEndpoint.Endpoint = "http://test-svc.spaces.stg.internal"
		deployWithEndpoint.SecureLevel = types.EndpointPrivate
		sc.mocks.stores.DeployTaskMock().EXPECT().GetDeployBySvcName(ctx, svcName).Return(&deployWithEndpoint, nil).Once()
		sc.mocks.stores.SpaceMock().EXPECT().ByID(ctx, deployWithEndpoint.SpaceID).Return(space, nil).Once()
		sc.mocks.components.repo.EXPECT().AllowAccessEndpoint(ctx, "owner", &deployWithEndpoint).Return(true, nil).Once()

		mcpService, err := sc.GetMCPServiceBySvcName(ctx, svcName, "owner")
		require.NoError(t, err)
		require.Equal(t, "http://test-svc.spaces.stg.internal", mcpService.Endpoint)
	})

	t.Run("deploy not found", func(t *testing.T) {
		sc.mocks.stores.DeployTaskMock().EXPECT().GetDeployBySvcName(ctx, svcName).Return(nil, errors.New("not found")).Once()

		_, err := sc.GetMCPServiceBySvcName(ctx, svcName, currentUser)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get deploy by svcName")
	})

	t.Run("space not found", func(t *testing.T) {
		sc.mocks.stores.DeployTaskMock().EXPECT().GetDeployBySvcName(ctx, svcName).Return(deploy, nil).Once()
		sc.mocks.stores.SpaceMock().EXPECT().ByID(ctx, deploy.SpaceID).Return(nil, errors.New("not found")).Once()

		_, err := sc.GetMCPServiceBySvcName(ctx, svcName, currentUser)
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get space by id")
	})
}

func TestSpaceComponent_StatusByPaths(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	t.Run("empty paths", func(t *testing.T) {
		result, err := sc.StatusByPaths(ctx, []string{})
		require.Nil(t, err)
		require.NotNil(t, result)
		require.Equal(t, 0, len(result))
	})

	t.Run("space not found", func(t *testing.T) {
		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"nonexistent/space"}, false).
			Return([]database.Space{}, nil).Once()

		// When no spaces are found, spaceIDs will be empty, but GetLatestDeploysBySpaceIDs is still called
		sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeploysBySpaceIDs(ctx, []int64{}).
			Return(map[int64]*database.Deploy{}, nil).Once()

		result, err := sc.StatusByPaths(ctx, []string{"nonexistent/space"})
		require.Nil(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, len(result))
		require.Equal(t, SpaceStatusEmpty, result["nonexistent/space"])
	})

	t.Run("space without HasAppFile - NGINX", func(t *testing.T) {
		dbRepo := &database.Repository{ID: 1, Path: "ns1/space1"}
		dbSpace := &database.Space{
			ID:         1,
			Repository: dbRepo,
			HasAppFile: false,
			Sdk:        types.NGINX.Name,
		}

		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"ns1/space1"}, false).
			Return([]database.Space{*dbSpace}, nil).Once()

		// GetLatestDeploysBySpaceIDs is called with all found space IDs, even if they don't have HasAppFile
		sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeploysBySpaceIDs(ctx, []int64{1}).
			Return(map[int64]*database.Deploy{}, nil).Once()

		result, err := sc.StatusByPaths(ctx, []string{"ns1/space1"})
		require.Nil(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, len(result))
		require.Equal(t, SpaceStatusNoNGINXConf, result["ns1/space1"])
	})

	t.Run("space without HasAppFile - non-NGINX", func(t *testing.T) {
		dbRepo := &database.Repository{ID: 2, Path: "ns2/space2"}
		dbSpace := &database.Space{
			ID:         2,
			Repository: dbRepo,
			HasAppFile: false,
			Sdk:        "streamlit",
		}

		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"ns2/space2"}, false).
			Return([]database.Space{*dbSpace}, nil).Once()

		// GetLatestDeploysBySpaceIDs is called with all found space IDs, even if they don't have HasAppFile
		sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeploysBySpaceIDs(ctx, []int64{2}).
			Return(map[int64]*database.Deploy{}, nil).Once()

		result, err := sc.StatusByPaths(ctx, []string{"ns2/space2"})
		require.Nil(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, len(result))
		require.Equal(t, SpaceStatusNoAppFile, result["ns2/space2"])
	})

	t.Run("space with HasAppFile but no deploy", func(t *testing.T) {
		dbRepo := &database.Repository{ID: 3, Path: "ns3/space3"}
		dbSpace := &database.Space{
			ID:         3,
			Repository: dbRepo,
			HasAppFile: true,
		}

		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"ns3/space3"}, false).
			Return([]database.Space{*dbSpace}, nil).Once()

		sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeploysBySpaceIDs(ctx, []int64{3}).
			Return(map[int64]*database.Deploy{}, nil).Once()

		result, err := sc.StatusByPaths(ctx, []string{"ns3/space3"})
		require.Nil(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, len(result))
		require.Equal(t, SpaceStatusStopped, result["ns3/space3"])
	})

	t.Run("space with HasAppFile and deploy - Running", func(t *testing.T) {
		dbRepo := &database.Repository{ID: 4, Path: "ns4/space4"}
		dbSpace := &database.Space{
			ID:         4,
			Repository: dbRepo,
			HasAppFile: true,
		}

		deploy := &database.Deploy{
			ID:     1,
			Status: 23, // Running
		}

		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"ns4/space4"}, false).
			Return([]database.Space{*dbSpace}, nil).Once()

		sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeploysBySpaceIDs(ctx, []int64{4}).
			Return(map[int64]*database.Deploy{4: deploy}, nil).Once()

		result, err := sc.StatusByPaths(ctx, []string{"ns4/space4"})
		require.Nil(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, len(result))
		require.Equal(t, SpaceStatusRunning, result["ns4/space4"])
	})

	t.Run("space with HasAppFile and deploy - Stopped", func(t *testing.T) {
		dbRepo := &database.Repository{ID: 5, Path: "ns5/space5"}
		dbSpace := &database.Space{
			ID:         5,
			Repository: dbRepo,
			HasAppFile: true,
		}

		deploy := &database.Deploy{
			ID:     2,
			Status: 26, // Stopped
		}

		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"ns5/space5"}, false).
			Return([]database.Space{*dbSpace}, nil).Once()

		sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeploysBySpaceIDs(ctx, []int64{5}).
			Return(map[int64]*database.Deploy{5: deploy}, nil).Once()

		result, err := sc.StatusByPaths(ctx, []string{"ns5/space5"})
		require.Nil(t, err)
		require.NotNil(t, result)
		require.Equal(t, 1, len(result))
		require.Equal(t, SpaceStatusStopped, result["ns5/space5"])
	})

	t.Run("multiple spaces with different scenarios", func(t *testing.T) {
		paths := []string{"ns6/space6", "ns7/space7", "ns8/space8", "ns9/space9"}

		dbRepo6 := &database.Repository{ID: 6, Path: "ns6/space6"}
		dbSpace6 := &database.Space{
			ID:         6,
			Repository: dbRepo6,
			HasAppFile: false,
			Sdk:        types.NGINX.Name,
		}

		dbRepo7 := &database.Repository{ID: 7, Path: "ns7/space7"}
		dbSpace7 := &database.Space{
			ID:         7,
			Repository: dbRepo7,
			HasAppFile: true,
		}

		dbRepo8 := &database.Repository{ID: 8, Path: "ns8/space8"}
		dbSpace8 := &database.Space{
			ID:         8,
			Repository: dbRepo8,
			HasAppFile: true,
		}

		deploy8 := &database.Deploy{
			ID:     3,
			Status: 23, // Running
		}

		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, paths, false).
			Return([]database.Space{*dbSpace6, *dbSpace7, *dbSpace8}, nil).Once()

		sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeploysBySpaceIDs(ctx, []int64{6, 7, 8}).
			Return(map[int64]*database.Deploy{8: deploy8}, nil).Once()

		result, err := sc.StatusByPaths(ctx, paths)
		require.Nil(t, err)
		require.NotNil(t, result)
		require.Equal(t, 4, len(result))

		// Space 6: no app file, NGINX
		require.Equal(t, SpaceStatusNoNGINXConf, result["ns6/space6"])

		// Space 7: has app file but no deploy
		require.Equal(t, SpaceStatusStopped, result["ns7/space7"])

		// Space 8: has app file and running deploy
		require.Equal(t, SpaceStatusRunning, result["ns8/space8"])

		// Space 9: not found
		require.Equal(t, SpaceStatusEmpty, result["ns9/space9"])
	})

	t.Run("ListByPath error", func(t *testing.T) {
		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"error/space"}, false).
			Return(nil, errors.New("database error")).Once()

		result, err := sc.StatusByPaths(ctx, []string{"error/space"})
		require.NotNil(t, err)
		require.Nil(t, result)
		require.Contains(t, err.Error(), "failed to find spaces by paths")
	})

	t.Run("GetLatestDeploysBySpaceIDs error", func(t *testing.T) {
		dbRepo := &database.Repository{ID: 10, Path: "ns10/space10"}
		dbSpace := &database.Space{
			ID:         10,
			Repository: dbRepo,
			HasAppFile: true,
		}

		sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"ns10/space10"}, false).
			Return([]database.Space{*dbSpace}, nil).Once()

		sc.mocks.stores.DeployTaskMock().EXPECT().GetLatestDeploysBySpaceIDs(ctx, []int64{10}).
			Return(nil, errors.New("deploy query error")).Once()

		result, err := sc.StatusByPaths(ctx, []string{"ns10/space10"})
		require.NotNil(t, err)
		require.Nil(t, result)
	})
}

func TestSpaceComponent_CreateGradio(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)

	sc.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, int64(1)).Return(&database.SpaceResource{
		ID:        1,
		Name:      "sp",
		Resources: `{"memory": "foo"}`,
	}, nil)

	sc.mocks.components.repo.EXPECT().CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "user", ClusterID: "cluster", OrderDetailID: 0, CurrentUser: "user"}, mock.Anything).Return(&types.CheckExclusiveResp{}, nil)

	sc.mocks.components.repo.EXPECT().CreateRepo(ctx, types.CreateRepoReq{
		DefaultBranch: "main",
		Readme:        generateReadmeData("MIT"),
		License:       "MIT",
		Namespace:     "ns",
		Name:          "n",
		Nickname:      "n",
		RepoType:      types.SpaceRepo,
		Username:      "user",
	}).Return(nil, &database.Repository{
		ID: 321,
		User: database.User{
			Username: "user",
			Email:    "foo@bar.com",
			UUID:     "user-uuid",
		},
		Path: "ns/n",
	}, &gitserver.CommitFilesReq{}, nil)

	sc.mocks.stores.SpaceMock().EXPECT().CreateAndUpdateRepoPath(ctx, database.Space{
		RepositoryID: 321,
		Sdk:          types.GRADIO.Name,
		SdkVersion:   "6.2.0",
		Env:          "env",
		Hardware:     `{"memory": "foo"}`,
		Secrets:      "sss",
		SKU:          "1",
		ClusterID:    "cluster",
	}, "ns/n").Return(&database.Space{
		RepositoryID: 321,
		Repository:   &database.Repository{ID: 321, Path: "ns/n"},
	}, nil)

	sc.mocks.gitServer.EXPECT().CommitFiles(ctx, gitserver.CommitFilesReq{}).Return(nil).Once()

	sc.mocks.gitServer.EXPECT().CommitFiles(mock.Anything, mock.Anything).Return(nil)

	var wg sync.WaitGroup
	wg.Add(1)
	sc.mocks.components.repo.EXPECT().SendAssetManagementMsg(mock.Anything, mock.MatchedBy(func(req types.RepoNotificationReq) bool {
		return req.RepoType == types.SpaceRepo &&
			req.Operation == types.OperationCreate &&
			req.RepoPath == "ns/n" &&
			req.UserUUID == "user-uuid"
	})).RunAndReturn(func(ctx context.Context, req types.RepoNotificationReq) error {
		wg.Done()
		return nil
	}).Once()

	space, err := sc.Create(ctx, types.CreateSpaceReq{
		Sdk:        types.GRADIO.Name,
		SdkVersion: "",
		Env:        "env",
		Secrets:    "sss",
		ResourceID: 1,
		ClusterID:  "cluster",
		CreateRepoReq: types.CreateRepoReq{
			DefaultBranch: "main",
			Readme:        "readme",
			Namespace:     "ns",
			Name:          "n",
			License:       "MIT",
			Username:      "user",
		},
	})
	require.Nil(t, err)

	require.Equal(t, &types.Space{
		License:    "MIT",
		Name:       "n",
		Sdk:        "gradio",
		SdkVersion: "6.2.0",
		Env:        "env",
		Secrets:    "sss",
		Hardware:   `{"memory": "foo"}`,
		Creator:    "user",
		Path:       "ns/n",
	}, space)
	wg.Wait()
}

func TestSpaceComponent_CreateWithFiles(t *testing.T) {
	newCreateReq := func() types.CreateSpaceReq {
		return types.CreateSpaceReq{
			Sdk:        types.GRADIO.Name,
			ResourceID: 1,
			ClusterID:  "cluster",
			CreateRepoReq: types.CreateRepoReq{
				DefaultBranch: "main",
				Namespace:     "ns",
				Name:          "n",
				License:       "MIT",
				Username:      "user",
			},
		}
	}

	setupMocks := func(sc *testSpaceWithMocks, commitMatcher any) *sync.WaitGroup {
		ctx := context.TODO()
		sc.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, int64(1)).Return(&database.SpaceResource{
			ID:        1,
			Name:      "sp",
			Resources: `{"memory": "foo"}`,
		}, nil)
		sc.mocks.components.repo.EXPECT().CheckAccountAndResource(ctx, mock.Anything, mock.Anything).Return(&types.CheckExclusiveResp{}, nil)
		sc.mocks.components.repo.EXPECT().CreateRepo(ctx, mock.Anything).Return(nil, &database.Repository{
			ID:   321,
			User: database.User{Username: "user", Email: "foo@bar.com", UUID: "user-uuid"},
			Path: "ns/n",
		}, nil, nil)
		sc.mocks.stores.SpaceMock().EXPECT().CreateAndUpdateRepoPath(ctx, mock.Anything, "ns/n").Return(&database.Space{
			RepositoryID: 321,
			Repository:   &database.Repository{ID: 321, Path: "ns/n"},
		}, nil)
		sc.mocks.gitServer.EXPECT().CommitFiles(mock.Anything, commitMatcher).Return(nil)
		var wg sync.WaitGroup
		wg.Add(1)
		sc.mocks.components.repo.EXPECT().SendAssetManagementMsg(mock.Anything, mock.Anything).
			RunAndReturn(func(ctx context.Context, req types.RepoNotificationReq) error {
				wg.Done()
				return nil
			})
		return &wg
	}

	t.Run("extra files are committed with defaults", func(t *testing.T) {
		ctx := context.TODO()
		sc := initializeTestSpaceComponent(ctx, t)
		wg := setupMocks(sc, mock.MatchedBy(func(req gitserver.CommitFilesReq) bool {
			paths := make(map[string]string)
			for _, f := range req.Files {
				paths[f.Path] = f.Content
			}
			_, hasReadme := paths[types.ReadmeFileName]
			_, hasGitattributes := paths[types.GitattributesFileName]
			appContent, hasApp := paths["app.py"]
			return hasReadme && hasGitattributes && hasApp &&
				appContent == base64.StdEncoding.EncodeToString([]byte("import gradio"))
		}))
		_, err := sc.CreateWithFiles(ctx, newCreateReq(), []types.SpaceSeedFile{
			{Path: "app.py", Content: []byte("import gradio")},
		})
		require.NoError(t, err)
		wg.Wait()
	})

	t.Run("framework README replaces synthesized readme", func(t *testing.T) {
		ctx := context.TODO()
		sc := initializeTestSpaceComponent(ctx, t)
		wg := setupMocks(sc, mock.MatchedBy(func(req gitserver.CommitFilesReq) bool {
			readmeCount := 0
			var readmeContent string
			for _, f := range req.Files {
				if f.Path == types.ReadmeFileName {
					readmeCount++
					readmeContent = f.Content
				}
			}
			return readmeCount == 1 &&
				readmeContent == base64.StdEncoding.EncodeToString([]byte("# framework readme"))
		}))
		_, err := sc.CreateWithFiles(ctx, newCreateReq(), []types.SpaceSeedFile{
			{Path: types.ReadmeFileName, Content: []byte("# framework readme")},
			{Path: "app.py", Content: []byte("import gradio")},
		})
		require.NoError(t, err)
		wg.Wait()
	})

	t.Run("extra files never duplicate a default file path", func(t *testing.T) {
		ctx := context.TODO()
		sc := initializeTestSpaceComponent(ctx, t)
		wg := setupMocks(sc, mock.MatchedBy(func(req gitserver.CommitFilesReq) bool {
			counts := make(map[string]int)
			contents := make(map[string]string)
			for _, f := range req.Files {
				counts[f.Path]++
				contents[f.Path] = f.Content
			}
			// each path committed exactly once, extra file content wins
			return counts[types.GitattributesFileName] == 1 &&
				contents[types.GitattributesFileName] == base64.StdEncoding.EncodeToString([]byte("* binary")) &&
				counts[types.ReadmeFileName] == 1
		}))
		_, err := sc.CreateWithFiles(ctx, newCreateReq(), []types.SpaceSeedFile{
			{Path: types.GitattributesFileName, Content: []byte("* binary")},
			{Path: "app.py", Content: []byte("import gradio")},
		})
		require.NoError(t, err)
		wg.Wait()
	})
}

func TestSpaceComponent_IndexWithStatusUsesFilteredRepositoryQuery(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestSpaceComponent(ctx, t)
	filter := &types.RepoFilter{Sort: "z", Username: "user", Status: SpaceStatusNoAppFile}
	repos := []*database.Repository{
		{ID: 123, Name: "r1", User: database.User{Username: "user"}},
		{ID: 124, Name: "r2", User: database.User{Username: "user"}},
	}
	spaces := []database.Space{
		{ID: 11, RepositoryID: 123},
		{ID: 12, RepositoryID: 124},
	}

	sc.mocks.components.repo.EXPECT().
		PublicToUser(ctx, types.SpaceRepo, "user", filter, 10, 1).
		Return(repos, 2, nil)
	sc.mocks.stores.SpaceMock().EXPECT().
		ByRepoIDs(ctx, []int64{123, 124}).
		Return(spaces, nil)

	data, total, err := sc.Index(ctx, filter, 10, 1, false)
	require.NoError(t, err)
	require.Len(t, data, 2)
	require.Equal(t, 2, total)
}
