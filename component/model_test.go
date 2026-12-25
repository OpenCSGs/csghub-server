package component

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/alibabacloud-go/tea/tea"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestModelComponent_Index(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	filter := &types.RepoFilter{Username: "user"}
	mc.mocks.components.repo.EXPECT().PublicToUser(ctx, types.ModelRepo, "user", filter, 10, 1).Return(
		[]*database.Repository{
			{ID: 1, Name: "r1", Tags: []database.Tag{{Name: "t1"}}},
			{ID: 2, Name: "r2", Tags: []database.Tag{{Name: "t2"}}},
		}, 100, nil,
	)

	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(ctx, []int64{1, 2}).Return([]database.Model{
		{RepositoryID: 1, ID: 11, Repository: &database.Repository{}},
		{RepositoryID: 2, ID: 12, Repository: &database.Repository{}},
	}, nil)

	data, total, err := mc.Index(ctx, filter, 10, 1, false)
	require.Nil(t, err)
	require.Equal(t, 100, total)

	require.Equal(t, []*types.Model{
		{
			ID: 11, Name: "r1", Tags: []types.RepoTag{{Name: "t1"}}, RepositoryID: 1,
			Repository: types.Repository{
				HTTPCloneURL: "https://foo.com/s/.git",
				SSHCloneURL:  "test@127.0.0.1:s/.git",
			},
		},
		{
			ID: 12, Name: "r2", Tags: []types.RepoTag{{Name: "t2"}}, RepositoryID: 2,
			Repository: types.Repository{
				HTTPCloneURL: "https://foo.com/s/.git",
				SSHCloneURL:  "test@127.0.0.1:s/.git",
			},
		},
	}, data)

}

func TestModelComponent_Index_HalfCreatedRepos(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	filter := &types.RepoFilter{Username: "user"}
	// PublicToUser returns 3 repositories, but only 2 have corresponding models
	mc.mocks.components.repo.EXPECT().PublicToUser(ctx, types.ModelRepo, "user", filter, 10, 1).Return(
		[]*database.Repository{
			{ID: 1, Name: "r1", Tags: []database.Tag{{Name: "t1"}}},
			{ID: 2, Name: "r2", Tags: []database.Tag{{Name: "t2"}}},
			{ID: 3, Name: "half-created", Tags: []database.Tag{{Name: "t3"}}}, // This is a half-created repo with no model
		}, 3, nil, // Total should be 3
	)

	// ByRepoIDs returns only 2 models (no model for repo ID 3)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(ctx, []int64{1, 2, 3}).Return([]database.Model{
		{RepositoryID: 1, ID: 11, Repository: &database.Repository{}},
		{RepositoryID: 2, ID: 12, Repository: &database.Repository{}},
	}, nil)

	data, total, err := mc.Index(ctx, filter, 10, 1, false)
	require.Nil(t, err)
	require.Equal(t, 3, total) // Total should match PublicToUser's return value
	require.Len(t, data, 2)    // But only 2 models should be returned

	require.Equal(t, []*types.Model{
		{
			ID: 11, Name: "r1", Tags: []types.RepoTag{{Name: "t1"}}, RepositoryID: 1,
			Repository: types.Repository{
				HTTPCloneURL: "https://foo.com/s/.git",
				SSHCloneURL:  "test@127.0.0.1:s/.git",
			},
		},
		{
			ID: 12, Name: "r2", Tags: []types.RepoTag{{Name: "t2"}}, RepositoryID: 2,
			Repository: types.Repository{
				HTTPCloneURL: "https://foo.com/s/.git",
				SSHCloneURL:  "test@127.0.0.1:s/.git",
			},
		},
	}, data)

}

func TestModelComponent_Create(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	user := database.User{
		Username: "user",
		Email:    "foo@bar.com",
		UUID:     "user-uuid",
	}
	mc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(user, nil)

	dbrepo := &database.Repository{
		ID:      321,
		User:    user,
		Tags:    []database.Tag{{Name: "t1"}},
		Name:    "n",
		License: "MIT",
		Path:    "ns/n",
	}
	mc.mocks.components.repo.EXPECT().CreateRepo(ctx, types.CreateRepoReq{
		DefaultBranch: "main",
		Readme:        generateReadmeData("MIT"),
		License:       "MIT",
		Namespace:     "ns",
		Name:          "n",
		Nickname:      "n",
		RepoType:      types.ModelRepo,
		Username:      "user",
		CommitFiles: []types.CommitFile{
			{
				Content: generateReadmeData("MIT"),
				Path:    types.ReadmeFileName,
			},
			{
				Content: modelGitattributesContent,
				Path:    types.GitattributesFileName,
			},
		},
	}).Return(nil, dbrepo, &gitserver.CommitFilesReq{}, nil)

	mc.mocks.gitServer.EXPECT().CommitFiles(ctx, gitserver.CommitFilesReq{}).Return(nil)

	mc.mocks.stores.ModelMock().EXPECT().CreateAndUpdateRepoPath(ctx, database.Model{
		Repository:   dbrepo,
		RepositoryID: dbrepo.ID,
		BaseModel:    "base",
	}, "ns/n").Return(&database.Model{
		ID:         999,
		Repository: dbrepo,
	}, nil)

	var wg sync.WaitGroup
	wg.Add(1)
	mc.mocks.components.repo.EXPECT().
		SendAssetManagementMsg(mock.Anything, mock.MatchedBy(func(req types.RepoNotificationReq) bool {
			return req.RepoType == types.ModelRepo &&
				req.Operation == types.OperationCreate &&
				req.RepoPath == "ns/n" &&
				req.UserUUID == "user-uuid"
		})).
		RunAndReturn(func(ctx context.Context, req types.RepoNotificationReq) error {
			wg.Done()
			return nil
		}).Once()

	model, err := mc.Create(ctx, &types.CreateModelReq{
		BaseModel: "base",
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

	require.Equal(t, &types.Model{
		ID:      999,
		License: "MIT",
		Name:    "n",
		User: &types.User{
			Username: "user",
			Email:    "foo@bar.com",
		},
		Tags: []types.RepoTag{{Name: "t1"}},
		Repository: types.Repository{
			HTTPCloneURL: "https://foo.com/s/ns/n.git",
			SSHCloneURL:  "test@127.0.0.1:s/ns/n.git",
		},
		Path: "ns/n",
		URL:  "ns/n",
	}, model)
	wg.Wait()
}

func TestModelComponent_Update(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	req := &types.UpdateModelReq{
		BaseModel:     tea.String("base2"),
		UpdateRepoReq: types.UpdateRepoReq{RepoType: types.ModelRepo},
	}
	mc.mocks.components.repo.EXPECT().UpdateRepo(ctx, req.UpdateRepoReq).Return(&database.Repository{
		Name: "n",
		ID:   1,
	}, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoID(ctx, int64(1)).Return(&database.Model{
		ID:        2,
		BaseModel: "base",
	}, nil)

	mc.mocks.stores.ModelMock().EXPECT().Update(ctx, database.Model{
		ID:        2,
		BaseModel: "base2",
	}).Return(&database.Model{
		ID:        2,
		BaseModel: "base2",
	}, nil)

	m, err := mc.Update(ctx, req)
	require.Nil(t, err)
	require.Equal(t, &types.Model{
		ID:           2,
		BaseModel:    "base2",
		Name:         "n",
		RepositoryID: 1,
	}, m)
}

func TestModelComponent_Delete(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		ID: 1,
		Repository: &database.Repository{
			ID:   1,
			Path: "ns/n",
		},
	}, nil)
	mc.mocks.components.repo.EXPECT().DeleteRepo(ctx, types.DeleteRepoReq{
		Username:  "user",
		Namespace: "ns",
		Name:      "n",
		RepoType:  types.ModelRepo,
	}).Return(&database.Repository{
		User: database.User{
			UUID: "user-uuid",
		},
		Path: "ns/n",
	}, nil)
	mc.mocks.stores.ModelMock().EXPECT().Delete(ctx, database.Model{
		ID: 1,
		Repository: &database.Repository{
			ID:   1,
			Path: "ns/n",
		},
	}).Return(nil)

	var wg sync.WaitGroup
	wg.Add(1)
	mc.mocks.components.repo.EXPECT().
		SendAssetManagementMsg(mock.Anything, mock.MatchedBy(func(req types.RepoNotificationReq) bool {
			return req.RepoType == types.ModelRepo &&
				req.Operation == types.OperationDelete &&
				req.RepoPath == "ns/n" &&
				req.UserUUID == "user-uuid"
		})).
		RunAndReturn(func(ctx context.Context, req types.RepoNotificationReq) error {
			wg.Done()
			return nil
		}).Once()

	err := mc.Delete(ctx, "ns", "n", "user")
	require.Nil(t, err)
	wg.Wait()
}

func TestModelComponent_Show(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	m := &database.Model{
		ID:           1,
		RepositoryID: 123,
		Repository: &database.Repository{ID: 123, Name: "n", Path: "foo/bar", Metadata: database.Metadata{
			Architecture: "llama",
		}, Tags: []database.Tag{{Name: "safetensors", Category: "framework"}}, User: database.User{Username: "owner", Email: "owner@lgdg.cc"}},
	}

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(m, nil)
	mc.mocks.components.repo.EXPECT().GetUserRepoPermission(ctx, "user", &database.Repository{
		ID:   123,
		Name: "n",
		Path: "foo/bar",
		Tags: []database.Tag{{Name: "safetensors", Category: "framework"}},
		Metadata: database.Metadata{
			Architecture: "llama",
		},
		User: database.User{Username: "owner", Email: "owner@lgdg.cc"},
	}).Return(
		&types.UserRepoPermission{CanRead: true, CanWrite: true}, nil,
	)
	mc.mocks.components.repo.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&types.Namespace{Path: "ns", Type: types.OrganizationNamespaceType}, nil)

	mc.mocks.stores.UserLikesMock().EXPECT().IsExist(ctx, "user", int64(123)).Return(true, nil)
	mc.mocks.stores.InferenceArchMock().EXPECT().IsAllowed(ctx, mock.Anything).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.InferenceType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.FinetuneType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.EvaluationType,
	).Return(true, nil)
	/*mc.mocks.stores.RecomMock().EXPECT().FindByRepoIDs(ctx, []int64{123}).Return([]*database.RecomRepoScore{
		{ID: 1, RepositoryID: 123, WeightName: database.RecomWeightTotal, Score: 100},
		{ID: 2, RepositoryID: 2, WeightName: database.RecomWeightDownloads, Score: 40},
		{ID: 3, RepositoryID: 2, WeightName: database.RecomWeightFreshness, Score: 50},
		{ID: 4, RepositoryID: 2, WeightName: database.RecomWeightQuality, Score: 80},
	}, nil)*/

	mc.mocks.components.repo.EXPECT().GetMirrorTaskStatus(m.Repository).Return(
		"",
	)

	model, err := mc.Show(ctx, "ns", "n", "user", false, false)
	require.Nil(t, err)
	require.Equal(t, &types.Model{
		ID:             1,
		Name:           "n",
		Namespace:      &types.Namespace{Path: "ns", Type: types.OrganizationNamespaceType},
		UserLikes:      true,
		RepositoryID:   123,
		CanWrite:       true,
		CanRead:        true,
		IsOrganization: true,
		User:           &types.User{Username: "owner"},
		Path:           "foo/bar",
		Repository: types.Repository{
			HTTPCloneURL: "https://foo.com/s/foo/bar.git",
			SSHCloneURL:  "test@127.0.0.1:s/foo/bar.git",
		},
		Metadata: types.Metadata{
			Architecture:     "llama",
			ModelParamsValid: new(bool),
		},
		Tags:             []types.RepoTag{{Name: "safetensors", Category: "framework"}},
		EnableInference:  true,
		EnableFinetune:   true,
		EnableEvaluation: true,
		WidgetType:       types.ModelWidgetTypeGeneration,
		ArchAllowed:      true,
		/*Scores: []types.WeightScore{{
			WeightName: string(database.RecomWeightTotal),
			Score:      100,
		}, {
			WeightName: string(database.RecomWeightDownloads),
			Score:      40,
		}, {
			WeightName: string(database.RecomWeightFreshness),
			Score:      50,
		}, {
			WeightName: string(database.RecomWeightQuality),
			Score:      80,
		}},*/
	}, model)
}

func TestModelComponent_Show_Syncing(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	repository := &database.Repository{
		ID:   123,
		Name: "n",
		Path: "foo/bar",
		Metadata: database.Metadata{
			Architecture: "llama",
		},
		Tags: []database.Tag{{Name: "safetensors", Category: "framework"}},
		Mirror: database.Mirror{
			ID: 1,
			CurrentTask: &database.MirrorTask{
				Status: types.MirrorRepoSyncStart,
			},
		},
		SyncStatus: types.SyncStatusInProgress,
	}

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		ID:           1,
		RepositoryID: 123,
		Repository:   repository,
	}, nil)
	mc.mocks.components.repo.EXPECT().GetUserRepoPermission(ctx, "user", repository).Return(
		&types.UserRepoPermission{CanRead: true, CanAdmin: true}, nil,
	)
	mc.mocks.components.repo.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&types.Namespace{Path: "ns", Type: types.OrganizationNamespaceType}, nil)

	mc.mocks.components.repo.EXPECT().GetMirrorTaskStatus(repository).Return(
		types.MirrorRepoSyncStart,
	)
	mc.mocks.stores.UserLikesMock().EXPECT().IsExist(ctx, "user", int64(123)).Return(true, nil)
	mc.mocks.stores.InferenceArchMock().EXPECT().IsAllowed(ctx, mock.Anything).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.InferenceType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.FinetuneType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.EvaluationType,
	).Return(true, nil)

	model, err := mc.Show(ctx, "ns", "n", "user", false, false)
	require.Nil(t, err)
	require.Equal(t, &types.Model{
		ID:                   1,
		Name:                 "n",
		Namespace:            &types.Namespace{Path: "ns", Type: types.OrganizationNamespaceType},
		UserLikes:            true,
		RepositoryID:         123,
		CanRead:              true,
		CanAdmin:             true,
		IsOrganization:       true,
		User:                 &types.User{},
		Path:                 "foo/bar",
		SensitiveCheckStatus: "Pending",
		Repository: types.Repository{
			HTTPCloneURL: "https://foo.com/s/foo/bar.git",
			SSHCloneURL:  "test@127.0.0.1:s/foo/bar.git",
		},
		Metadata: types.Metadata{
			Architecture:     "llama",
			ModelParamsValid: new(bool),
		},
		Tags:             []types.RepoTag{{Name: "safetensors", Category: "framework"}},
		EnableInference:  true,
		EnableFinetune:   true,
		EnableEvaluation: true,
		WidgetType:       types.ModelWidgetTypeGeneration,
		SyncStatus:       types.SyncStatusInProgress,
		MirrorTaskStatus: types.MirrorRepoSyncStart,
		ArchAllowed:      true,
	}, model)
}

func TestModelComponent_Show_Mirror(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	repository := &database.Repository{
		ID:   123,
		Name: "n",
		Path: "foo/bar",
		Metadata: database.Metadata{
			Architecture: "llama",
		},
		Tags: []database.Tag{{Name: "safetensors", Category: "framework"}},
		Mirror: database.Mirror{
			ID:     1,
			Status: types.MirrorRepoSyncStart,
		},
		SyncStatus: types.SyncStatusInProgress,
	}

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		ID:           1,
		RepositoryID: 123,
		Repository:   repository,
	}, nil)
	mc.mocks.components.repo.EXPECT().GetUserRepoPermission(ctx, "user", repository).Return(
		&types.UserRepoPermission{CanRead: true, CanAdmin: true}, nil,
	)
	mc.mocks.components.repo.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&types.Namespace{Path: "ns", Type: types.OrganizationNamespaceType}, nil)

	mc.mocks.components.repo.EXPECT().GetMirrorTaskStatus(repository).Return(
		"",
	)
	mc.mocks.stores.UserLikesMock().EXPECT().IsExist(ctx, "user", int64(123)).Return(true, nil)
	mc.mocks.stores.InferenceArchMock().EXPECT().IsAllowed(ctx, mock.Anything).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.InferenceType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.FinetuneType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.EvaluationType,
	).Return(true, nil)

	model, err := mc.Show(ctx, "ns", "n", "user", false, false)
	require.Nil(t, err)
	require.Equal(t, &types.Model{
		ID:                   1,
		Name:                 "n",
		Namespace:            &types.Namespace{Path: "ns", Type: types.OrganizationNamespaceType},
		UserLikes:            true,
		RepositoryID:         123,
		CanRead:              true,
		CanAdmin:             true,
		IsOrganization:       true,
		User:                 &types.User{},
		Path:                 "foo/bar",
		SensitiveCheckStatus: "Pending",
		Repository: types.Repository{
			HTTPCloneURL: "https://foo.com/s/foo/bar.git",
			SSHCloneURL:  "test@127.0.0.1:s/foo/bar.git",
		},
		Metadata: types.Metadata{
			Architecture:     "llama",
			ModelParamsValid: new(bool),
		},
		Tags:             []types.RepoTag{{Name: "safetensors", Category: "framework"}},
		EnableInference:  true,
		EnableFinetune:   true,
		EnableEvaluation: true,
		WidgetType:       types.ModelWidgetTypeGeneration,
		SyncStatus:       types.SyncStatusInProgress,
		ArchAllowed:      true,
	}, model)
}

func TestModelComponent_Show_Repository(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	repository := &database.Repository{
		ID:   123,
		Name: "n",
		Path: "foo/bar",
		Metadata: database.Metadata{
			Architecture: "llama",
		},
		Tags: []database.Tag{{Name: "safetensors", Category: "framework"}},
		Mirror: database.Mirror{
			ID: 0,
		},
		SyncStatus: types.SyncStatusPending,
	}

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		ID:           1,
		RepositoryID: 123,
		Repository:   repository,
	}, nil)
	mc.mocks.components.repo.EXPECT().GetUserRepoPermission(ctx, "user", repository).Return(
		&types.UserRepoPermission{CanRead: true, CanAdmin: true}, nil,
	)

	mc.mocks.components.repo.EXPECT().GetMirrorTaskStatus(repository).Return(
		"",
	)
	mc.mocks.components.repo.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&types.Namespace{Path: "ns", Type: types.OrganizationNamespaceType}, nil)

	mc.mocks.stores.UserLikesMock().EXPECT().IsExist(ctx, "user", int64(123)).Return(true, nil)
	mc.mocks.stores.InferenceArchMock().EXPECT().IsAllowed(ctx, mock.Anything).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.InferenceType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.FinetuneType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.EvaluationType,
	).Return(true, nil)

	model, err := mc.Show(ctx, "ns", "n", "user", false, false)
	require.Nil(t, err)
	require.Equal(t, &types.Model{
		ID:                   1,
		Name:                 "n",
		Namespace:            &types.Namespace{Path: "ns", Type: types.OrganizationNamespaceType},
		UserLikes:            true,
		RepositoryID:         123,
		CanRead:              true,
		CanAdmin:             true,
		IsOrganization:       true,
		User:                 &types.User{},
		Path:                 "foo/bar",
		SensitiveCheckStatus: "Pending",
		Repository: types.Repository{
			HTTPCloneURL: "https://foo.com/s/foo/bar.git",
			SSHCloneURL:  "test@127.0.0.1:s/foo/bar.git",
		},
		Metadata: types.Metadata{
			Architecture:     "llama",
			ModelParamsValid: new(bool),
		},
		Tags:             []types.RepoTag{{Name: "safetensors", Category: "framework"}},
		EnableInference:  true,
		EnableFinetune:   true,
		EnableEvaluation: true,
		WidgetType:       types.ModelWidgetTypeGeneration,
		SyncStatus:       types.SyncStatusPending,
		ArchAllowed:      true,
	}, model)
}

func TestModelComponent_Show_NonLocalRepo_WithSuccessfulMirrorTask(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	repository := &database.Repository{
		ID:     123,
		Name:   "n",
		Path:   "foo/bar",
		Source: types.OpenCSGSource,
		Metadata: database.Metadata{
			Architecture: "llama",
		},
		Tags: []database.Tag{{Name: "safetensors", Category: "framework"}},
	}

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		ID:           1,
		RepositoryID: 123,
		Repository:   repository,
	}, nil)
	mc.mocks.components.repo.EXPECT().GetUserRepoPermission(ctx, "user", repository).Return(
		&types.UserRepoPermission{CanRead: true, CanAdmin: true}, nil,
	)
	mc.mocks.components.repo.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&types.Namespace{Path: "ns"}, nil)
	mc.mocks.components.repo.EXPECT().GetMirrorTaskStatus(repository).Return("")

	mc.mocks.stores.UserLikesMock().EXPECT().IsExist(ctx, "user", int64(123)).Return(true, nil)
	mc.mocks.stores.InferenceArchMock().EXPECT().IsAllowed(ctx, mock.Anything).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.InferenceType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.FinetuneType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.EvaluationType,
	).Return(true, nil)

	mc.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, int64(123)).Return(&database.Mirror{
		ID:           1,
		RepositoryID: 123,
		MirrorTasks: []*database.MirrorTask{
			{ID: 1, Status: types.MirrorRepoSyncFinished},
		},
	}, nil)

	model, err := mc.Show(ctx, "ns", "n", "user", false, false)
	require.Nil(t, err)
	require.True(t, model.EnableFinetune)
	require.Empty(t, model.DisableFinetuneReason)
}

func TestModelComponent_Show_NonLocalRepo_WithoutSuccessfulMirrorTask(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	repository := &database.Repository{
		ID:     123,
		Name:   "n",
		Path:   "foo/bar",
		Source: types.OpenCSGSource,
		Metadata: database.Metadata{
			Architecture: "llama",
		},
		Tags: []database.Tag{{Name: "safetensors", Category: "framework"}},
	}

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		ID:           1,
		RepositoryID: 123,
		Repository:   repository,
	}, nil)
	mc.mocks.components.repo.EXPECT().GetUserRepoPermission(ctx, "user", repository).Return(
		&types.UserRepoPermission{CanRead: true, CanAdmin: true}, nil,
	)
	mc.mocks.components.repo.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&types.Namespace{Path: "ns"}, nil)
	mc.mocks.components.repo.EXPECT().GetMirrorTaskStatus(repository).Return("")

	mc.mocks.stores.UserLikesMock().EXPECT().IsExist(ctx, "user", int64(123)).Return(true, nil)
	mc.mocks.stores.InferenceArchMock().EXPECT().IsAllowed(ctx, mock.Anything).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.InferenceType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.FinetuneType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.EvaluationType,
	).Return(true, nil)

	mc.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, int64(123)).Return(&database.Mirror{
		ID:           1,
		RepositoryID: 123,
		MirrorTasks: []*database.MirrorTask{
			{ID: 1, Status: types.MirrorRepoSyncStart},
			{ID: 2, Status: types.MirrorRepoSyncFailed},
		},
	}, nil)

	model, err := mc.Show(ctx, "ns", "n", "user", false, false)
	require.Nil(t, err)
	require.False(t, model.EnableFinetune)
	require.Equal(t, "no_successful_mirror_task", model.DisableFinetuneReason)
}

func TestModelComponent_Show_NonLocalRepo_MirrorNotFound(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	repository := &database.Repository{
		ID:     123,
		Name:   "n",
		Path:   "foo/bar",
		Source: types.OpenCSGSource,
		Metadata: database.Metadata{
			Architecture: "llama",
		},
		Tags: []database.Tag{{Name: "safetensors", Category: "framework"}},
	}

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		ID:           1,
		RepositoryID: 123,
		Repository:   repository,
	}, nil)
	mc.mocks.components.repo.EXPECT().GetUserRepoPermission(ctx, "user", repository).Return(
		&types.UserRepoPermission{CanRead: true, CanAdmin: true}, nil,
	)
	mc.mocks.components.repo.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&types.Namespace{Path: "ns"}, nil)
	mc.mocks.components.repo.EXPECT().GetMirrorTaskStatus(repository).Return("")

	mc.mocks.stores.UserLikesMock().EXPECT().IsExist(ctx, "user", int64(123)).Return(true, nil)
	mc.mocks.stores.InferenceArchMock().EXPECT().IsAllowed(ctx, mock.Anything).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.InferenceType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.FinetuneType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.EvaluationType,
	).Return(true, nil)

	mc.mocks.stores.MirrorMock().EXPECT().FindByRepoID(ctx, int64(123)).Return(nil, errorx.ErrNotFound)

	model, err := mc.Show(ctx, "ns", "n", "user", false, false)
	require.Nil(t, err)
	require.False(t, model.EnableFinetune)
	require.Equal(t, "failed_to_check_mirror_task", model.DisableFinetuneReason)
}

func TestModelComponent_Show_LocalRepo_SkipMirrorCheck(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	repository := &database.Repository{
		ID:     123,
		Name:   "n",
		Path:   "foo/bar",
		Source: types.LocalSource,
		Metadata: database.Metadata{
			Architecture: "llama",
		},
		Tags: []database.Tag{{Name: "safetensors", Category: "framework"}},
	}

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		ID:           1,
		RepositoryID: 123,
		Repository:   repository,
	}, nil)
	mc.mocks.components.repo.EXPECT().GetUserRepoPermission(ctx, "user", repository).Return(
		&types.UserRepoPermission{CanRead: true, CanAdmin: true}, nil,
	)
	mc.mocks.components.repo.EXPECT().GetNameSpaceInfo(ctx, "ns").Return(&types.Namespace{Path: "ns"}, nil)
	mc.mocks.components.repo.EXPECT().GetMirrorTaskStatus(repository).Return("")

	mc.mocks.stores.UserLikesMock().EXPECT().IsExist(ctx, "user", int64(123)).Return(true, nil)
	mc.mocks.stores.InferenceArchMock().EXPECT().IsAllowed(ctx, mock.Anything).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.InferenceType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.FinetuneType,
	).Return(true, nil)
	mc.mocks.stores.RuntimeArchMock().EXPECT().CheckEngineByArchModelNameAndType(
		ctx, mock.Anything, "n", "safetensors", types.EvaluationType,
	).Return(true, nil)

	model, err := mc.Show(ctx, "ns", "n", "user", false, false)
	require.Nil(t, err)
	require.True(t, model.EnableFinetune)
	require.Empty(t, model.DisableFinetuneReason)
}

func TestModelComponent_GetServerless(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		ID:           1,
		RepositoryID: 123,
		Repository:   &database.Repository{ID: 123, Name: "n"},
	}, nil)

	mc.mocks.components.repo.EXPECT().AllowReadAccessRepo(
		ctx, &database.Repository{ID: 123, Name: "n"}, "user",
	).Return(true, nil)

	deploy := &database.Deploy{ID: 1, ImageID: "vllm:1.6"}
	mc.mocks.stores.DeployTaskMock().EXPECT().GetServerlessDeployByRepID(ctx, int64(123)).Return(
		deploy, nil,
	)

	mc.mocks.components.repo.EXPECT().GenerateEndpoint(ctx, deploy).Return("ep", "")

	dr, err := mc.GetServerless(ctx, "ns", "n", "user")
	require.Nil(t, err)
	require.Equal(t, &types.DeployRequest{
		DeployID:      1,
		ProxyEndpoint: "ep",
		Status:        "Pending",
	}, dr)

}

func TestModelComponent_SDKModelInfo(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	repo := &database.Repository{
		ID: 123, Name: "n", Path: "p/p",
		User: database.User{Username: "user"},
		Tags: []database.Tag{{Name: "t1"}},
	}
	repo.CreatedAt = time.Date(2024, time.November, 6, 13, 19, 10, 1, time.UTC)
	repo.UpdatedAt = time.Date(2024, time.November, 6, 13, 19, 10, 1, time.UTC)

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		ID:           1,
		RepositoryID: 123,
		Repository:   repo}, nil)
	mc.mocks.components.repo.EXPECT().AllowReadAccessRepo(
		ctx, repo, "user",
	).Return(true, nil)
	mc.mocks.gitServer.EXPECT().GetRepoLastCommit(ctx, gitserver.GetRepoLastCommitReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		RepoType:  types.ModelRepo,
	}).Return(&types.Commit{ID: "zzz"}, nil)
	file := types.File{Path: "file1.txt", Type: "file", Size: 100, SHA: "sha1"}
	repoFiles := []*types.File{&file}
	mc.mocks.gitServer.EXPECT().GetTree(
		mock.Anything, mock.Anything,
	).Return(&types.GetRepoFileTreeResp{Files: repoFiles, Cursor: ""}, nil)
	mc.mocks.components.repo.EXPECT().RelatedRepos(ctx, int64(123), "user").Return(
		map[types.RepositoryType][]*database.Repository{
			types.SpaceRepo: {
				{Name: "sp"},
			},
		}, nil,
	)

	info, err := mc.SDKModelInfo(ctx, "ns", "n", "main", "user", false)
	require.Nil(t, err)
	require.Equal(t, &types.SDKModelInfo{
		ID:           "p/p",
		Spaces:       []string{"sp"},
		Author:       "user",
		Sha:          "zzz",
		Siblings:     []types.SDKFile{{Filename: "file1.txt"}},
		Tags:         []string{"t1"},
		CreatedAt:    time.Date(2024, time.November, 6, 13, 19, 10, 1, time.UTC),
		LastModified: time.Date(2024, time.November, 6, 13, 19, 10, 1, time.UTC),
	}, info)

}

func TestModelComponent_Relations(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	repo := &database.Repository{}
	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		RepositoryID: 123,
		Repository:   repo,
	}, nil)
	mc.mocks.components.repo.EXPECT().AllowReadAccessRepo(ctx, repo, "user").Return(true, nil)
	mc.mocks.components.repo.EXPECT().RelatedRepos(ctx, int64(123), "user").Return(
		map[types.RepositoryType][]*database.Repository{
			types.DatasetRepo: {{Name: "d1"}},
			types.CodeRepo:    {{Name: "c1"}},
			types.PromptRepo:  {{Name: "p1"}},
			types.SpaceRepo:   {{Path: "sp"}},
		}, nil,
	)
	mc.mocks.components.space.EXPECT().ListByPath(ctx, []string{"sp"}, "user").Return([]*types.Space{
		{Name: "s1"},
	}, nil)

	rels, err := mc.Relations(ctx, "ns", "n", "user")
	require.Nil(t, err)
	require.Equal(t, &types.Relations{
		Datasets: []*types.Dataset{{Name: "d1"}},
		Codes:    []*types.Code{{Name: "c1"}},
		Prompts:  []*types.PromptRes{{Name: "p1"}},
		Spaces:   []*types.Space{{Name: "s1"}},
	}, rels)
}

func TestModelComponent_Relations_RelatedSpacesOmitSecretsAndEnv(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	sc := initializeTestSpaceComponent(ctx, t)
	mc.spaceComponent = sc.spaceComponentImpl

	repo := &database.Repository{ID: 123, Path: "ns/n"}
	pubSpaceRepo := &database.Repository{ID: 11, Name: "s1", Path: "pub/s1", Private: false}
	privAllowedRepo := &database.Repository{ID: 12, Name: "s2", Path: "user/priv", Private: true}
	privDeniedRepo := &database.Repository{ID: 13, Name: "s3", Path: "other/priv", Private: true}

	mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
		RepositoryID: 123,
		Repository:   repo,
	}, nil).Once()
	mc.mocks.components.repo.EXPECT().AllowReadAccessRepo(ctx, repo, "user").Return(true, nil).Once()
	mc.mocks.components.repo.EXPECT().RelatedRepos(ctx, int64(123), "user").Return(
		map[types.RepositoryType][]*database.Repository{
			types.SpaceRepo: {pubSpaceRepo, privAllowedRepo, privDeniedRepo},
		}, nil,
	).Once()

	sc.mocks.stores.SpaceMock().EXPECT().ListByPath(ctx, []string{"pub/s1", "user/priv", "other/priv"}, false).Return(
		[]database.Space{
			{
				ID: 1, RepositoryID: 11, Env: `{"ENV_TOKEN":"pub-env"}`, Secrets: `{"SECRET_KEY":"pub-secret"}`,
				Repository: pubSpaceRepo,
			},
			{
				ID: 2, RepositoryID: 12, Env: `{"ENV_TOKEN":"priv-env"}`, Secrets: `{"SECRET_KEY":"priv-secret"}`,
				Repository: privAllowedRepo,
			},
			{
				ID: 3, RepositoryID: 13, Env: `{"ENV_TOKEN":"denied-env"}`, Secrets: `{"SECRET_KEY":"denied-secret"}`,
				Repository: privDeniedRepo,
			},
		}, nil,
	).Once()
	sc.mocks.components.repo.EXPECT().AllowReadAccessRepo(ctx, privAllowedRepo, "user").Return(true, nil).Once()
	sc.mocks.components.repo.EXPECT().AllowReadAccessRepo(ctx, privDeniedRepo, "user").Return(false, nil).Once()

	rels, err := mc.Relations(ctx, "ns", "n", "user")
	require.NoError(t, err)
	require.Len(t, rels.Spaces, 2)
	for _, sp := range rels.Spaces {
		require.Empty(t, sp.Env)
		require.Empty(t, sp.Secrets)
	}

	encoded, err := json.Marshal(rels)
	require.NoError(t, err)
	body := string(encoded)
	require.NotContains(t, body, `"secrets"`)
	require.NotContains(t, body, `"env"`)
	require.NotContains(t, body, "pub-secret")
	require.NotContains(t, body, "priv-secret")
	require.NotContains(t, body, "denied-secret")
}

func TestModelComponent_SetRelationDatasets(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
		ID:              123,
		RoleAssignments: superAdminRoleAssignments(),
	}, nil)
	mc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		&database.Repository{}, nil,
	)
	mc.mocks.gitServer.EXPECT().GetRepoFileContents(mock.Anything, gitserver.GetRepoInfoByPathReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      types.REPOCARD_FILENAME,
		RepoType:  types.ModelRepo,
	}).Return(&types.File{}, nil)
	mc.mocks.gitServer.EXPECT().UpdateRepoFile(&types.UpdateFileReq{
		UserId:    123,
		Username:  "user",
		Message:   "update dataset tags",
		Branch:    "main",
		Content:   "LS0tCmRhdGFzZXRzOgogICAgLSBkMQoKLS0tCg==",
		Namespace: "ns",
		Name:      "n",
		FilePath:  "README.md",
		RepoType:  types.ModelRepo,
	}).Return(nil)
	err := mc.SetRelationDatasets(ctx, types.RelationDatasets{
		Datasets:    []string{"d1"},
		Namespace:   "ns",
		Name:        "n",
		CurrentUser: "user",
	})
	require.Nil(t, err)
}

func TestModelComponent_AddRelationDataset(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
		ID:              123,
		RoleAssignments: superAdminRoleAssignments(),
	}, nil)
	mc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		&database.Repository{}, nil,
	)
	mc.mocks.gitServer.EXPECT().GetRepoFileContents(mock.Anything, gitserver.GetRepoInfoByPathReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      types.REPOCARD_FILENAME,
		RepoType:  types.ModelRepo,
	}).Return(&types.File{}, nil)
	mc.mocks.gitServer.EXPECT().UpdateRepoFile(&types.UpdateFileReq{
		UserId:    123,
		Username:  "user",
		Message:   "add relation dataset",
		Branch:    "main",
		Content:   "LS0tCmRhdGFzZXRzOgogICAgLSBkMQoKLS0tCg==",
		Namespace: "ns",
		Name:      "n",
		FilePath:  "README.md",
		RepoType:  types.ModelRepo,
	}).Return(nil)
	err := mc.AddRelationDataset(ctx, types.RelationDataset{
		Dataset:     "d1",
		Namespace:   "ns",
		Name:        "n",
		CurrentUser: "user",
	})
	require.Nil(t, err)
}

func TestModelComponent_DeleteRelationDataset(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
		ID:              123,
		RoleAssignments: superAdminRoleAssignments(),
	}, nil)
	mc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(
		&database.Repository{}, nil,
	)
	mc.mocks.gitServer.EXPECT().GetRepoFileContents(mock.Anything, gitserver.GetRepoInfoByPathReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      types.REPOCARD_FILENAME,
		RepoType:  types.ModelRepo,
	}).Return(&types.File{
		Content: "LS0tCiBkYXRhc2V0czoKICAgLSBkczE=",
	}, nil)
	mc.mocks.gitServer.EXPECT().UpdateRepoFile(&types.UpdateFileReq{
		UserId:    123,
		Username:  "user",
		Message:   "delete relation dataset",
		Branch:    "main",
		Content:   "LS0tCmRhdGFzZXRzOgogICAgLSBkczEKCi0tLQ==",
		Namespace: "ns",
		Name:      "n",
		FilePath:  "README.md",
		RepoType:  types.ModelRepo,
	}).Return(nil)
	err := mc.DelRelationDataset(ctx, types.RelationDataset{
		Dataset:     "d1",
		Namespace:   "ns",
		Name:        "n",
		CurrentUser: "user",
	})
	require.Nil(t, err)
}

func TestModelComponent_ListModelsByRuntimeFrameworkID(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{ID: 1}, nil)
	mc.mocks.stores.RepoMock().EXPECT().ListRepoByDeployType(ctx, types.ModelRepo, int64(1), "", "", 1, 10, 1).Return([]*database.Repository{
		{ID: 1, Name: "r1"},
	}, 100, nil)

	models, total, err := mc.ListModelsByRuntimeFrameworkID(ctx, "user", 10, 1, 123, 1)
	require.Nil(t, err)
	require.Equal(t, 100, total)
	require.Equal(t, []types.Model{
		{Name: "r1", RepositoryID: 1},
	}, models)

}

func TestModelComponent_SetRuntimeFrameworkModes(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.stores.ModelMock().EXPECT().ListByPath(ctx, []string{"a", "b"}).Return(
		[]database.Model{
			{RepositoryID: 1, Repository: &database.Repository{ID: 1, Path: "m1/foo"}},
			{RepositoryID: 2, Repository: &database.Repository{ID: 2, Path: "m2/foo"}},
		}, nil,
	)
	rftags := []*database.Tag{{Name: "t1"}, {Name: "t2"}}
	filter := &types.TagFilter{
		Categories: []string{"runtime_framework", "resource"},
		Scopes:     []types.TagScope{types.ModelTagScope},
	}
	mc.mocks.stores.TagMock().EXPECT().AllTags(
		ctx, filter,
	).Return(rftags, nil)

	mc.mocks.stores.RepoRuntimeFrameworkMock().EXPECT().GetByIDsAndType(
		ctx, int64(1), int64(1), 1,
	).Return([]database.RepositoriesRuntimeFramework{}, nil)
	mc.mocks.stores.RepoRuntimeFrameworkMock().EXPECT().GetByIDsAndType(
		ctx, int64(1), int64(2), 1,
	).Return([]database.RepositoriesRuntimeFramework{{}}, nil)
	mc.mocks.stores.RepoRuntimeFrameworkMock().EXPECT().Add(ctx, int64(1), int64(1), 1).Return(nil)
	mc.mocks.components.runtimeArchitecture.EXPECT().AddRuntimeFrameworkTag(
		ctx, rftags, int64(1), int64(1),
	).Return(nil)
	mc.mocks.components.runtimeArchitecture.EXPECT().AddResourceTag(ctx, rftags, "foo", int64(1)).Return(nil)
	f, err := mc.SetRuntimeFrameworkModes(ctx, 1, 1, []string{"a", "b"})
	require.Nil(t, err)
	require.Empty(t, f)

}

func TestModelComponent_DeleteRuntimeFrameworkModes(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.stores.ModelMock().EXPECT().ListByPath(ctx, []string{"a", "b"}).Return(
		[]database.Model{
			{RepositoryID: 1, Repository: &database.Repository{ID: 1, Path: "m1/foo"}},
			{RepositoryID: 2, Repository: &database.Repository{ID: 2, Path: "m2/foo"}},
		}, nil,
	)

	mc.mocks.stores.RepoRuntimeFrameworkMock().EXPECT().Delete(ctx, int64(123), int64(1), 1).Return(nil)
	mc.mocks.stores.RepoRuntimeFrameworkMock().EXPECT().Delete(ctx, int64(123), int64(2), 1).Return(nil)

	f, err := mc.DeleteRuntimeFrameworkModes(ctx, 1, 123, []string{"a", "b"})
	require.Nil(t, err)
	require.Empty(t, f)
}

func TestModelComponent_ListModelsOfRuntimeFrameworks(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{ID: 1}, nil)
	mc.mocks.stores.RepoMock().EXPECT().ListRepoByDeployType(ctx, types.ModelRepo, int64(1), "s", "ss", 1, 10, 1).Return([]*database.Repository{
		{Name: "r1", Path: "foo"},
	}, 100, nil)
	data, total, err := mc.ListModelsOfRuntimeFrameworks(ctx, "user", "s", "ss", 10, 1, 1)
	require.Nil(t, err)
	require.Equal(t, 100, total)
	require.Equal(t, []types.Model{
		{
			Name:            "r1",
			Path:            "foo",
			EnableInference: true,
		},
	}, data)

}

func TestModelComponent_OrgModels(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "user", "ns", rebac.NamespaceCanRead).Return(true, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByOrgPath(ctx, "ns", 10, 1, false).Return([]database.Model{
		{RepositoryID: 1, Repository: &database.Repository{ID: 1, Path: "foo", Name: "r1"}},
	}, 100, nil)
	data, total, err := mc.OrgModels(ctx, &types.OrgModelsReq{
		Namespace:   "ns",
		CurrentUser: "user",
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	})
	require.Nil(t, err)
	require.Equal(t, 100, total)
	require.Equal(t, []types.Model{
		{
			Name:         "r1",
			Path:         "foo",
			RepositoryID: 1,
		},
	}, data)

}

func TestModelComponent_Wakeup(t *testing.T) {
	ctx := context.TODO()
	sc := initializeTestModelComponent(ctx, t)
	sc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(nil, nil)

	sc.mocks.components.repo.EXPECT().CheckDeployOperateAccess(ctx, types.DeployActReq{
		CurrentUser: "u",
		Namespace:   "ns",
		Name:        "n",
		DeployID:    1,
		DeployType:  types.InferenceType,
	}).Return(&database.User{}, &database.Deploy{}, nil)

	sc.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, int64(1)).Return(
		&database.Deploy{SvcName: "svc"}, nil,
	)

	sc.mocks.deployer.EXPECT().Wakeup(ctx, types.DeployRequest{
		DeployID:  1,
		Namespace: "ns",
		Name:      "n",
		SvcName:   "svc",
	}).Return(nil)

	err := sc.Wakeup(ctx, "ns", "n", 1, "u")
	require.Nil(t, err)

}

func TestModelComponent_ListRuntimeFrameworkByType(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.stores.RuntimeFrameworkMock().EXPECT().List(ctx, 1).Return([]database.RuntimeFramework{
		{
			ID: 1, FrameName: "foo", FrameVersion: "v1", FrameImage: "i:v1",
			Enabled: 1, ContainerPort: 321, Type: 1,
		},
	}, nil)

	runs, err := mc.ListAllByRuntimeFramework(ctx, "", 1)
	require.Nil(t, err)
	require.Equal(t, 1, len(runs))

}

func TestModelComponent_ListALLRuntimeFramework(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	mc.mocks.stores.RuntimeFrameworkMock().EXPECT().ListAll(ctx).Return([]database.RuntimeFramework{
		{
			ID: 1, FrameName: "foo", FrameVersion: "v1", FrameImage: "i",
			Enabled: 1, ContainerPort: 321, Type: 1,
		},
		{
			ID: 2, FrameName: "foo1", FrameVersion: "v1", FrameImage: "i",
			Enabled: 1, ContainerPort: 321, Type: 2,
		},
	}, nil)

	runs, err := mc.ListAllByRuntimeFramework(ctx, "", 0)
	require.Nil(t, err)
	require.Equal(t, 2, len(runs))
}

func TestModelComponent_IndexV2(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	filter := &types.RepoFilter{Username: "user"}
	mc.mocks.components.repo.EXPECT().PublicToUserV2(ctx, types.ModelRepo, "user", filter, 10, 1).Return(
		[]*database.Repository{
			{ID: 10, Name: "model1", Nickname: "Model 1", Description: "desc1", Likes: 10, DownloadCount: 100, Path: "u/model1", Private: false, Source: "local", SyncStatus: "completed", License: "MIT", HFPath: "hf/model1", MSPath: "ms/model1", CSGPath: "csg/model1"},
			{ID: 20, Name: "model2", Nickname: "Model 2", Description: "desc2", Likes: 20, DownloadCount: 200, Path: "u/model2", Private: true, Source: "opencsg", SyncStatus: "completed", License: "Apache-2.0", HFPath: "hf/model2", MSPath: "ms/model2", CSGPath: "csg/model2"},
		}, 200, nil,
	)

	// model.ID ≠ repo.ID to lock contract
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDsBasic(ctx, []int64{10, 20}).Return([]database.Model{
		{ID: 110, RepositoryID: 10},
		{ID: 220, RepositoryID: 20},
	}, nil)

	data, total, err := mc.IndexV2(ctx, filter, 10, 1, false)
	require.Nil(t, err)
	require.Equal(t, 200, total)
	require.Len(t, data, 2)

	require.Equal(t, []*types.Model{
		{
			ID: 110, Name: "model1", Nickname: "Model 1", Description: "desc1",
			Likes: 10, Downloads: 100, Path: "u/model1", RepositoryID: 10,
			Private: false, Source: "local", SyncStatus: "completed", License: "MIT",
			MultiSource: expectedIndexMultiSource(types.MultiSource{HFPath: "hf/model1", MSPath: "ms/model1", CSGPath: "csg/model1"}),
		},
		{
			ID: 220, Name: "model2", Nickname: "Model 2", Description: "desc2",
			Likes: 20, Downloads: 200, Path: "u/model2", RepositoryID: 20,
			Private: true, Source: "opencsg", SyncStatus: "completed", License: "Apache-2.0",
			MultiSource: expectedIndexMultiSource(types.MultiSource{HFPath: "hf/model2", MSPath: "ms/model2", CSGPath: "csg/model2"}),
		},
	}, data)
}

func TestModelComponent_IndexV2_Empty(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)

	filter := &types.RepoFilter{Username: "user", Sort: "trending"}
	mc.mocks.components.repo.EXPECT().PublicToUserV2(ctx, types.ModelRepo, "user", filter, 10, 1).Return(
		[]*database.Repository{}, 0, nil,
	)

	data, total, err := mc.IndexV2(ctx, filter, 10, 1, false)
	require.Nil(t, err)
	require.Equal(t, 0, total)
	require.Len(t, data, 0)
}

func TestModelComponent_Deploy_TypedDecisionsTask(t *testing.T) {
	tests := []struct {
		name         string
		frameName    string
		frameVersion string
		tags         []database.Tag
		wantTask     string
	}{
		{
			name:         "laya model tags on the laya engine",
			frameName:    "laya",
			frameVersion: "0.3.22",
			tags:         []database.Tag{{Name: "system-one"}, {Name: "laya"}},
			wantTask:     string(types.TypedDecisions),
		},
		{
			name:         "decision model tag on llama.cpp",
			frameName:    "llama.cpp",
			frameVersion: "b6123",
			tags:         []database.Tag{{Name: "decision-model"}},
			wantTask:     string(types.TypedDecisions),
		},
		{
			name:         "decision model tag on vllm",
			frameName:    "vllm",
			frameVersion: "v0.32.0",
			tags:         []database.Tag{{Name: "decision-model"}},
			wantTask:     string(types.TypedDecisions),
		},
		{
			name:         "decision model tag on an engine without SystemOne",
			frameName:    "sglang",
			frameVersion: "v0.5.22",
			tags:         []database.Tag{{Name: "decision-model"}},
			wantTask:     string(types.TextGeneration),
		},
		{
			name:         "plain model on an old vllm image keeps built-in task",
			frameName:    "vllm",
			frameVersion: "v0.24.0",
			tags:         []database.Tag{{Name: string(types.TextGeneration)}},
			wantTask:     string(types.TextGeneration),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.TODO()
			mc := initializeTestModelComponent(ctx, t)

			mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
				RepositoryID: int64(123),
				Repository: &database.Repository{
					ID:   1,
					Path: "foo",
					Tags: tt.tags,
				},
			}, nil)
			mc.mocks.stores.DeployTaskMock().EXPECT().GetServerlessDeployByRepID(ctx, int64(1)).Return(nil, nil)
			mc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
				RoleAssignments: superAdminRoleAssignments(),
				UUID:            "user-uuid",
			}, nil)
			mc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindEnabledByID(ctx, int64(11)).Return(
				&database.RuntimeFramework{FrameName: tt.frameName, FrameVersion: tt.frameVersion}, nil,
			)
			mc.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, int64(123)).Return(
				&database.SpaceResource{
					ID:        123,
					Resources: `{"memory": "foo"}`,
					ClusterID: "cluster",
				}, nil,
			)
			mc.mocks.components.repo.EXPECT().GetNamespaceBillingUUID(ctx, "ns").Return("ns-billing-uuid", nil)
			mc.mocks.components.repo.EXPECT().CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "ns", ClusterID: "cluster", OrderDetailID: 0, CurrentUser: "user"}, &database.SpaceResource{
				ID:        123,
				Resources: `{"memory": "foo"}`,
				ClusterID: "cluster",
			}).Return(&types.CheckExclusiveResp{}, nil)

			mc.mocks.deployer.EXPECT().Deploy(ctx, mock.MatchedBy(func(dp types.DeployRequest) bool {
				return dp.Task == tt.wantTask && dp.RuntimeFramework == tt.frameName
			})).Return(333, nil)

			id, err := mc.Deploy(ctx, types.DeployActReq{
				Namespace:   "ns",
				Name:        "n",
				CurrentUser: "user",
				DeployType:  types.ServerlessType,
			}, types.ModelRunReq{
				RuntimeFrameworkID: 11,
				ResourceID:         123,
				ClusterID:          "cluster",
				DeployName:         "dp",
				OwnerNamespace:     "ns",
				// llama.cpp frames require an entrypoint; ignored by the others.
				Entrypoint: "model.gguf",
			})
			require.Nil(t, err)
			require.Equal(t, int64(333), id)
		})
	}
}

// A decision model must not be deployed on an engine image that the deploy
// would label typed-decisions while the image predates the SystemOne API.
func TestModelComponent_Deploy_RejectsOldVLLMForTypedDecisions(t *testing.T) {
	tests := []struct {
		name    string
		frame   database.RuntimeFramework
		wantMsg string
	}{
		{
			name:    "vllm image before the minimum version",
			frame:   database.RuntimeFramework{ID: 11, FrameName: "vllm", FrameVersion: "v0.24.0", FrameImage: "opencsghq/vllm:v0.24.0"},
			wantMsg: "opencsghq/vllm:v0.24.0 does not serve typed decisions",
		},
		{
			// Vendor builds such as metax-vllm register under the vllm engine
			// name, so they are gated by the same version rule.
			name:    "vendor vllm image before the minimum version",
			frame:   database.RuntimeFramework{ID: 11, FrameName: "vllm", FrameVersion: "v0.25.0", FrameImage: "opencsghq/metax-vllm:0.25.0"},
			wantMsg: "opencsghq/metax-vllm:0.25.0 does not serve typed decisions",
		},
		{
			name:    "vllm image without a version fails closed",
			frame:   database.RuntimeFramework{ID: 11, FrameName: "vllm", FrameVersion: ""},
			wantMsg: "vllm does not serve typed decisions",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.TODO()
			mc := initializeTestModelComponent(ctx, t)

			mc.mocks.stores.ModelMock().EXPECT().FindByPath(ctx, "ns", "n").Return(&database.Model{
				RepositoryID: int64(123),
				Repository: &database.Repository{
					ID:   1,
					Path: "foo",
					Tags: []database.Tag{{Name: "decision-model"}},
				},
			}, nil)
			mc.mocks.stores.DeployTaskMock().EXPECT().GetServerlessDeployByRepID(ctx, int64(1)).Return(nil, nil)
			mc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "user").Return(database.User{
				RoleAssignments: superAdminRoleAssignments(),
				UUID:            "user-uuid",
			}, nil)
			frame := tt.frame
			mc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindEnabledByID(ctx, int64(11)).Return(&frame, nil)

			id, err := mc.Deploy(ctx, types.DeployActReq{
				Namespace:   "ns",
				Name:        "n",
				CurrentUser: "user",
				DeployType:  types.ServerlessType,
			}, types.ModelRunReq{
				RuntimeFrameworkID: 11,
				ResourceID:         123,
				ClusterID:          "cluster",
				DeployName:         "dp",
				OwnerNamespace:     "ns",
			})
			require.Error(t, err)
			require.Equal(t, int64(-1), id)
			require.Contains(t, err.Error(), tt.wantMsg)
			require.Contains(t, err.Error(), "use v"+types.MinVLLMSystemOneVersion+" or later")
		})
	}
}
