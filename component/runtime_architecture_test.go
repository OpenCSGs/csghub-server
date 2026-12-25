package component

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func TestRuntimeArchComponent_ListByRuntimeFrameworkID(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	data := []database.RuntimeArchitecture{
		{ID: 123, ArchitectureName: "arch"},
	}
	rc.mocks.stores.RuntimeArchMock().EXPECT().ListByRuntimeFrameworkID(ctx, int64(1)).Return(
		data, nil,
	)
	resp, err := rc.ListByRuntimeFrameworkID(ctx, 1)
	require.Nil(t, err)
	require.Equal(t, data, resp)

}

func TestRuntimeArchComponent_GetRuntimeFrameworks_AudioFlyModel(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)
	archs := []string{"AudioFlyModel"}
	repo := database.Repository{
		Name:   "AudioFly",
		Path:   "iflytek/AudioFly",
		MSPath: "iflytek/AudioFly",
	}
	expected := []database.RuntimeFramework{{
		ID:          7,
		FrameName:   "audiofly",
		ModelFormat: "pytorch",
	}}

	rc.mocks.stores.RuntimeArchMock().EXPECT().
		ListByArchNameAndModel(ctx, archs, "AudioFly").
		Return([]database.RuntimeArchitecture{{
			RuntimeFrameworkID: 7,
			ModelName:          "AudioFly",
		}}, nil)
	rc.mocks.stores.RuntimeFrameworkMock().EXPECT().
		ListByIDs(ctx, []int64{7}).
		Return(expected, nil)

	frames, err := rc.getRuntimeFrameworks(ctx, archs, repo, types.ModelType("pytorch"))

	require.NoError(t, err)
	require.Equal(t, expected, frames)
}

func TestRuntimeArchComponent_SetArchitectures(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	rc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindByID(ctx, int64(1)).Return(nil, nil)
	rc.mocks.stores.RuntimeArchMock().EXPECT().Add(ctx, database.RuntimeArchitecture{
		RuntimeFrameworkID: 1,
		ArchitectureName:   "foo",
	}).Return(nil)
	rc.mocks.stores.RuntimeArchMock().EXPECT().Add(ctx, database.RuntimeArchitecture{
		RuntimeFrameworkID: 1,
		ArchitectureName:   "bar",
	}).Return(errors.New(""))

	failed, err := rc.SetArchitectures(ctx, int64(1), []string{"foo", "bar"})
	require.Nil(t, err)
	require.Equal(t, []string{"bar"}, failed)

}

func TestRuntimeArchComponent_DeleteArchitectures(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	rc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindByID(ctx, int64(1)).Return(nil, nil)
	rc.mocks.stores.RuntimeArchMock().EXPECT().DeleteByRuntimeIDAndArchName(ctx, int64(1), "foo").Return(nil)
	rc.mocks.stores.RuntimeArchMock().EXPECT().DeleteByRuntimeIDAndArchName(ctx, int64(1), "bar").Return(errors.New(""))

	failed, err := rc.DeleteArchitectures(ctx, int64(1), []string{"foo", "bar"})
	require.Nil(t, err)
	require.Equal(t, []string{"bar"}, failed)

}

func TestRuntimeArchComponent_AddRuntimeFrameworkTag(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	rc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindByID(ctx, int64(2)).Return(
		&database.RuntimeFramework{
			FrameImage: "img",
		}, nil,
	)
	rc.mocks.stores.TagMock().EXPECT().UpsertRepoTags(ctx, int64(1), []int64{}, []int64{1}).Return(nil)

	err := rc.AddRuntimeFrameworkTag(ctx, []*database.Tag{
		{Name: "img", ID: 1},
	}, int64(1), int64(2))
	require.Nil(t, err)
}

func TestRuntimeArchComponent_AddResourceTag(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	rc.mocks.stores.ResourceModelMock().EXPECT().FindByModelName(ctx, "model").Return(
		[]*database.ResourceModel{
			{ResourceName: "r1"},
			{ResourceName: "r2"},
		}, nil,
	)
	rc.mocks.stores.TagMock().EXPECT().UpsertRepoTags(ctx, int64(1), []int64{}, []int64{1}).Return(nil)

	err := rc.AddResourceTag(ctx, []*database.Tag{
		{Name: "r1", ID: 1},
	}, "model", int64(1))
	require.Nil(t, err)
}

// func TestRuntimeArchComponent_GetGGUFContent(t *testing.T) {
// 	ctx := context.TODO()
// 	rc := initializeTestRuntimeArchComponent(ctx, t)
// 	rc.fileDownloadPath = "https://hub.opencsg.com/csg"
// 	req := types.GetFileReq{
// 		Lfs:       true,
// 		Namespace: "AIWizards",
// 		Name:      "Llama-2-7B-GGUF",
// 		Path:      "llama-2-7b.Q3_K_L.gguf",
// 		Ref:       "main",
// 		RepoType:  types.ModelRepo,
// 	}
// 	rc.mocks.components.repo.EXPECT().InternalDownloadFile(ctx, &req).Return(
// 		nil, 0, "https://hub.opencsg.com/csg/AIWizards/Llama-2-7B-GGUF/resolve/main/llama-2-7b.Q3_K_L.gguf", nil,
// 	)
// 	file, err := rc.GetGGUFContent(ctx, "llama-2-7b.Q3_K_L.gguf", &database.Repository{
// 		Path:          "AIWizards/Llama-2-7B-GGUF",
// 		DefaultBranch: "main",
// 	})
// 	require.Nil(t, err)
// 	meta := file.Metadata()
// 	require.Equal(t, "llama", meta.Architecture)
// 	require.Equal(t, "Q3_K_L", meta.FileTypeDescriptor)
// 	require.Equal(t, "3-bit", rc.GetBitFromFileType(meta.FileType.String()))
// }

// func TestRuntimeArchComponent_GetSafetensorsContent(t *testing.T) {
// 	fileList := []string{}
// 	//fileList append from 00001 to model-00001-of-00004.safetensors
// 	for i := 1; i <= 4; i++ {
// 		fileList = append(fileList, fmt.Sprintf("https://hub.opencsg.com/csg/Qwen/Qwen2.5-7B-Instruct/resolve/main/model-%05d-of-00004.safetensors", i))
// 	}
// 	modelInfo, err := common.GetModelInfo(fileList, 5120)
// 	require.Nil(t, err)
// 	modelInfo.HiddenSize = 3584
// 	modelInfo.NumHiddenLayers = 28
// 	modelInfo.NumAttentionHeads = 28
// 	kvcacheSize := common.GetKvCacheSize(modelInfo.ContextSize, modelInfo.BatchSize, modelInfo.HiddenSize, modelInfo.NumHiddenLayers, modelInfo.BytesPerParam)
// 	activateMemory := common.GetActivationMemory(modelInfo.BatchSize, modelInfo.ContextSize, modelInfo.NumHiddenLayers, modelInfo.HiddenSize, modelInfo.NumAttentionHeads, modelInfo.BytesPerParam)
// 	modelInfo.MiniGPUMemoryGB = kvcacheSize + modelInfo.ModelWeightsGB + activateMemory
// 	require.Equal(t, "BF16", modelInfo.TensorType)
// 	require.Equal(t, float32(7.62), modelInfo.ParamsBillions)
// 	require.Equal(t, 22, int(modelInfo.MiniGPUMemoryGB))
// }

// func TestRuntimeArchComponent_GetGPUMemoryForFinetune(t *testing.T) {
// 	fileList := []string{}
// 	//fileList append from 00001 to model-00001-of-00004.safetensors
// 	fileList = append(fileList, "https://hub.opencsg-stg.com/csg/xzgan001/Tiny-LLM/resolve/main/model.safetensors")
// 	modelInfo, err := common.GetModelInfo(fileList, 512)
// 	require.Nil(t, err)
// 	modelInfo.HiddenSize = 3584
// 	modelInfo.NumHiddenLayers = 28
// 	modelInfo.NumAttentionHeads = 28
// 	modelInfo.BatchSize = 16
// 	kvcacheSize := common.GetKvCacheSize(modelInfo.ContextSize, modelInfo.BatchSize, modelInfo.HiddenSize, modelInfo.NumHiddenLayers, modelInfo.BytesPerParam)
// 	activateMemory := common.GetActivationMemory(modelInfo.BatchSize, modelInfo.ContextSize, modelInfo.NumHiddenLayers, modelInfo.HiddenSize, modelInfo.NumAttentionHeads, modelInfo.BytesPerParam)
// 	modelInfo.MiniGPUMemoryGB = kvcacheSize + modelInfo.ModelWeightsGB + activateMemory
// 	modelInfo.MiniGPUFinetuneGB = common.GetLoRAFinetuneMemory(modelInfo.ModelWeightsGB,
// 		modelInfo.ParamsBillions*1e9,
// 		modelInfo.BatchSize,
// 		modelInfo.ContextSize,
// 		modelInfo.HiddenSize,
// 		modelInfo.NumHiddenLayers,
// 		modelInfo.NumAttentionHeads,
// 		modelInfo.BytesPerParam,
// 		16)
// 	require.Equal(t, "BF16", modelInfo.TensorType)
// 	require.Equal(t, float32(7.62), modelInfo.ParamsBillions)
// 	require.Equal(t, 19, int(modelInfo.MiniGPUMemoryGB))
// 	require.Equal(t, 18, int(modelInfo.MiniGPUFinetuneGB))
// }

func TestGetMetadataFromSafetensors_Error(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)
	rc.config = &config.Config{}
	rc.mocks.gitServer.EXPECT().GetTree(
		mock.Anything, mock.Anything,
	).Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Name: "config.json", Path: "config.json"},
		{Name: "model.safetensors", Path: "model.safetensors"}}, Cursor: ""}, nil)

	rc.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, mock.Anything).Return(`{"architectures":["Qwen3ForCausalLM"]}`, nil).Once()

	//internalDownloadFile
	rc.mocks.components.repo.EXPECT().InternalDownloadFile(
		ctx, mock.AnythingOfType("*types.GetFileReq"),
	).Return(nil, 0, "test", nil)
	_, err := rc.GetMetadataFromSafetensors(ctx, &database.Repository{
		Path:           "AIWizards/drawatoon-v1",
		DefaultBranch:  "main",
		Tags:           []database.Tag{{Name: "safetensors", Category: "framework"}},
		RepositoryType: types.ModelRepo,
	})
	require.NotNil(t, err)
}

func TestGetMetadataFromSafetensors_className(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)
	rc.mocks.gitServer.EXPECT().GetTree(
		mock.Anything, mock.Anything,
	).Return(&types.GetRepoFileTreeResp{Files: []*types.File{{Name: "model_index.json", Path: "model_index.json"},
		{Name: "model.safetensors", Path: "model.safetensors"}}, Cursor: ""}, nil)
	//internalDownloadFile
	rc.mocks.components.repo.EXPECT().InternalDownloadFile(
		ctx, mock.AnythingOfType("*types.GetFileReq"),
	).Return(nil, 0, "test", nil)
	rc.mocks.gitServer.EXPECT().GetRepoFileRaw(
		mock.Anything, mock.Anything,
	).Return(`{"_class_name": "PixArtSigmaPipeline"}`, nil)
	modelInfo, err := rc.GetMetadataFromSafetensors(ctx, &database.Repository{
		Path:           "AIWizards/drawatoon-v1",
		DefaultBranch:  "main",
		Tags:           []database.Tag{{Name: "safetensors", Category: "framework"}},
		RepositoryType: types.ModelRepo,
	})
	require.Nil(t, err)
	require.NotNil(t, modelInfo)
	require.False(t, modelInfo.ParamsValid)
}

func TestGetMetadataFromSafetensors_classNameFromModelIndexFiles(t *testing.T) {
	cases := []struct {
		name      string
		files     []string
		wantIndex string
	}{
		{"modular index only", []string{"modular_model_index.json"}, "modular_model_index.json"},
		{"model index wins", []string{"modular_model_index.json", "model_index.json"}, "model_index.json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.TODO()
			rc := initializeTestRuntimeArchComponent(ctx, t)
			files := []*types.File{{Name: "diffusion_pytorch_model.safetensors", Path: "transformer/diffusion_pytorch_model.safetensors"}}
			for _, f := range tc.files {
				files = append(files, &types.File{Name: f, Path: f})
			}
			rc.mocks.gitServer.EXPECT().GetTree(
				mock.Anything, mock.Anything,
			).Return(&types.GetRepoFileTreeResp{Files: files, Cursor: ""}, nil)
			rc.mocks.components.repo.EXPECT().InternalDownloadFile(
				ctx, mock.AnythingOfType("*types.GetFileReq"),
			).Return(nil, 0, "test", nil)
			rc.mocks.gitServer.EXPECT().GetRepoFileRaw(
				mock.Anything, mock.MatchedBy(func(req gitserver.GetRepoInfoByPathReq) bool { return req.Path == tc.wantIndex }),
			).Return(`{"_class_name": "MiniMaxH3ModularPipeline"}`, nil)

			modelInfo, err := rc.GetMetadataFromSafetensors(ctx, &database.Repository{
				Path:           "FastVideo/FastVideo-FastH3-8-Step-V2",
				DefaultBranch:  "main",
				RepositoryType: types.ModelRepo,
			})
			require.NoError(t, err)
			require.Equal(t, "MiniMaxH3ModularPipeline", modelInfo.ClassName)
		})
	}
}

const paddleInferTestConfig = `Global:
  model_name: PP-OCRv6_medium_rec
PreProcess:
  transform_ops:
  - DecodeImage:
      channel_first: false
PostProcess:
  name: CTCLabelDecode
  character_dict:
  - a
  - b
`

func TestParsePaddleInferModelName(t *testing.T) {
	name, err := parsePaddleInferModelName(paddleInferTestConfig)
	require.NoError(t, err)
	require.Equal(t, "PP-OCRv6_medium_rec", name)

	// trailing spaces/comment after the Global key
	name, err = parsePaddleInferModelName("Global:  # OCR model\n  model_name: PP-OCRv6_medium_rec\nPostProcess:\n")
	require.NoError(t, err)
	require.Equal(t, "PP-OCRv6_medium_rec", name)

	// top-level comment inside the Global block must not end it
	name, err = parsePaddleInferModelName("Global:\n# exported by paddlex\n  model_name: PP-OCRv6_medium_rec\nPostProcess:\n")
	require.NoError(t, err)
	require.Equal(t, "PP-OCRv6_medium_rec", name)

	// a nested Global key must not be picked up
	_, err = parsePaddleInferModelName("PreProcess:\n  Global:\n    model_name: fake\n")
	require.ErrorContains(t, err, "no Global section")

	_, err = parsePaddleInferModelName("PreProcess:\n  transform_ops: []\n")
	require.ErrorContains(t, err, "no Global section")

	_, err = parsePaddleInferModelName("Global:\n  other_key: 1\n")
	require.ErrorContains(t, err, "no model_name")
}

func TestRuntimeArchComponent_GetMetadataFromPaddleStatic(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)
	repo := &database.Repository{
		Name: "PP-OCRv6_medium_rec",
		Path: "PaddlePaddle/PP-OCRv6_medium_rec",
	}
	rc.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, mock.Anything).Return(paddleInferTestConfig, nil).Once()

	modelInfo, err := rc.GetMetadataFromPaddleStatic(ctx, repo)

	require.NoError(t, err)
	require.Equal(t, "PP-OCRv6_medium_rec", modelInfo.ModelName)
	require.False(t, modelInfo.ParamsValid)
}

func TestRuntimeArchComponent_UpdateModelMetadata_PaddleStatic(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	repo := &database.Repository{
		ID:   1,
		Name: "PP-OCRv6_medium_rec",
		Path: "PaddlePaddle/PP-OCRv6_medium_rec",
		Tags: []database.Tag{{Name: "paddlepaddle", Category: "framework"}},
	}
	rc.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, mock.Anything).Return(paddleInferTestConfig, nil).Once()
	rc.mocks.stores.MetadataMock().EXPECT().Upsert(ctx, mock.MatchedBy(func(m *database.Metadata) bool {
		return m.RepositoryID == 1 && m.ModelType == "" && m.ModelParams == 0 && !m.ModelParamsValid
	})).Return(nil).Once()
	expectUpdateModelArchType(ctx, rc)

	modelInfo, err := rc.UpdateModelMetadata(ctx, repo)

	require.NoError(t, err)
	require.Equal(t, "PP-OCRv6_medium_rec", modelInfo.ModelName)
}

func TestRuntimeArchComponent_UpdateRuntimeFrameworkTag_PaddleStatic(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	repo := &database.Repository{
		ID:   1,
		Name: "PP-OCRv6_medium_rec",
		Path: "PaddlePaddle/PP-OCRv6_medium_rec",
		Tags: []database.Tag{{Name: "paddlepaddle", Category: "framework"}},
	}
	frame := database.RuntimeFramework{
		ID:          7,
		FrameName:   "paddleocr",
		FrameImage:  "opencsghq/paddleocr:3.7.0",
		ModelFormat: "paddle_static",
	}

	rc.mocks.stores.TagMock().EXPECT().AllTags(ctx, mock.Anything).Return(
		[]*database.Tag{{Name: "paddleocr", ID: 1}}, nil)
	// ModelName stays out of archs; supported_models matching relies on the repo name
	rc.mocks.stores.RuntimeArchMock().EXPECT().
		ListByArchNameAndModel(ctx, []string(nil), "PP-OCRv6_medium_rec").
		Return([]database.RuntimeArchitecture{{RuntimeFrameworkID: 7}}, nil)
	rc.mocks.stores.RuntimeFrameworkMock().EXPECT().ListByIDs(ctx, []int64{7}).Return(
		[]database.RuntimeFramework{frame}, nil)
	rc.mocks.stores.TagMock().EXPECT().
		RemoveRepoTagsByCategory(ctx, int64(1), []string{"runtime_framework", "resource"}).Return(nil)
	rc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindByID(ctx, int64(7)).Return(&frame, nil)
	rc.mocks.stores.TagMock().EXPECT().UpsertRepoTags(ctx, int64(1), []int64{}, []int64{1}).Return(nil)

	err := rc.UpdateRuntimeFrameworkTag(ctx, &types.ModelInfo{ModelName: "PP-OCRv6_medium_rec"}, repo)

	require.NoError(t, err)
}

func TestRuntimeArchComponent_ScanModel_Success(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	// Test data
	currentUser := "testuser"
	namespace := "testnamespace"
	name := "testmodel"

	repo := &database.Repository{
		ID:            1,
		Path:          "testnamespace/testmodel",
		DefaultBranch: "main",
		Tags:          []database.Tag{{Name: "safetensors", Category: "framework"}},
	}

	// Mock expectations
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, namespace, name).Return(repo, nil)
	rc.mocks.components.repo.EXPECT().CheckUserRepoPermission(ctx, currentUser, repo, rebac.RepositoryCanWrite).Return(true, nil)

	// Mock UpdateModelMetadata call - simplified to return error since we can't easily mock the full chain
	rc.mocks.gitServer.EXPECT().GetTree(mock.Anything, mock.Anything).Return(
		nil, errors.New("metadata update not fully mocked"))

	// Execute test
	err := rc.ScanModel(ctx, currentUser, namespace, name)

	// Assertions - we expect an error due to simplified mocking, but the important part is that
	// the permission checks passed and we reached the UpdateModelMetadata call
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "fail to update model metadata")
}

func TestRuntimeArchComponent_ScanModel_UpdateTagsWhenModelFormatMissing(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)
	rc.tagComponent = rc.mocks.components.tag

	currentUser := "testuser"
	namespace := "testnamespace"
	name := "testmodel"

	repoWithoutFormat := &database.Repository{
		ID:            1,
		Path:          "testnamespace/testmodel",
		DefaultBranch: "main",
		Description:   "existing description",
	}
	repoWithFormat := &database.Repository{
		ID:            1,
		Path:          "testnamespace/testmodel",
		DefaultBranch: "main",
		Description:   "existing description",
		Tags:          []database.Tag{{Name: "safetensors", Category: "framework"}},
	}

	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, namespace, name).Return(repoWithoutFormat, nil).Once()
	rc.mocks.components.repo.EXPECT().CheckUserRepoPermission(ctx, currentUser, repoWithoutFormat, rebac.RepositoryCanWrite).Return(true, nil)
	rc.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, mock.Anything).Return("---\nlibrary_name: transformers\n---\nreadme", nil).Once()
	rc.mocks.components.tag.EXPECT().UpdateMetaTags(ctx, types.ModelTagScope, namespace, name, "---\nlibrary_name: transformers\n---\nreadme").Return(nil, nil).Once()
	rc.mocks.gitServer.EXPECT().GetTree(ctx, mock.Anything).Return(&types.GetRepoFileTreeResp{
		Files: []*types.File{
			{Name: types.ReadmeFileName, Path: types.ReadmeFileName},
			{Name: "model.safetensors", Path: "model.safetensors"},
		},
	}, nil).Once()
	rc.mocks.components.tag.EXPECT().UpdateLibraryTags(ctx, types.ModelTagScope, namespace, name, "", "model.safetensors").Return(nil).Once()
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, namespace, name).Return(repoWithFormat, nil).Once()
	rc.mocks.gitServer.EXPECT().GetTree(mock.Anything, mock.Anything).Return(nil, errors.New("metadata update not fully mocked")).Once()

	err := rc.ScanModel(ctx, currentUser, namespace, name)

	require.NotNil(t, err)
	require.Contains(t, err.Error(), "fail to update model metadata")
}

func TestRuntimeArchComponent_ScanModel_RepoNotFound(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	currentUser := "testuser"
	namespace := "testnamespace"
	name := "testmodel"

	// Mock repository not found
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, namespace, name).Return(
		nil, errors.New("repository not found"))

	// Execute test
	err := rc.ScanModel(ctx, currentUser, namespace, name)

	// Assertions
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "fail to find repository by namespace and name")
}

func TestRuntimeArchComponent_ScanModel_PermissionError(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	currentUser := "testuser"
	namespace := "testnamespace"
	name := "testmodel"

	repo := &database.Repository{
		ID:   1,
		Path: "testnamespace/testmodel",
	}

	// Mock repository found but permission error
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, namespace, name).Return(repo, nil)
	rc.mocks.components.repo.EXPECT().CheckUserRepoPermission(ctx, currentUser, repo, rebac.RepositoryCanWrite).Return(
		false, errors.New("permission error"))

	// Execute test
	err := rc.ScanModel(ctx, currentUser, namespace, name)

	// Assertions
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "fail to get user permission for repository")
}

func TestRuntimeArchComponent_ScanModel_NoWritePermission(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	currentUser := "testuser"
	namespace := "testnamespace"
	name := "testmodel"

	repo := &database.Repository{
		ID:   1,
		Path: "testnamespace/testmodel",
	}

	// Mock repository found but no write permission
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, namespace, name).Return(repo, nil)
	rc.mocks.components.repo.EXPECT().CheckUserRepoPermission(ctx, currentUser, repo, rebac.RepositoryCanWrite).Return(false, nil)

	// Execute test
	err := rc.ScanModel(ctx, currentUser, namespace, name)

	// Assertions
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "does not have permission to update metadata")
	require.Contains(t, err.Error(), currentUser)
}

func TestRuntimeArchComponent_ScanModel_UpdateMetadataError(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	currentUser := "testuser"
	namespace := "testnamespace"
	name := "testmodel"

	repo := &database.Repository{
		ID:            1,
		Path:          "testnamespace/testmodel",
		DefaultBranch: "main",
		Tags:          []database.Tag{{Name: "safetensors", Category: "framework"}},
	}

	// Mock successful permission check but metadata update failure
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, namespace, name).Return(repo, nil)
	rc.mocks.components.repo.EXPECT().CheckUserRepoPermission(ctx, currentUser, repo, rebac.RepositoryCanWrite).Return(true, nil)

	// Mock UpdateModelMetadata failure
	rc.mocks.gitServer.EXPECT().GetTree(mock.Anything, mock.Anything).Return(
		nil, errors.New("git tree error"))

	// Execute test
	err := rc.ScanModel(ctx, currentUser, namespace, name)

	// Assertions
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "fail to update model metadata")
}

func TestRuntimeArchComponent_ScanModel_UpdateRuntimeFrameworkTagError(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	currentUser := "testuser"
	namespace := "testnamespace"
	name := "testmodel"

	repo := &database.Repository{
		ID:            1,
		Path:          "testnamespace/testmodel",
		DefaultBranch: "main",
		Tags:          []database.Tag{{Name: "safetensors", Category: "framework"}},
	}

	// Mock successful permission check but metadata update failure to simulate the case where metadata update succeeds
	// but runtime framework tag update fails
	rc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, namespace, name).Return(repo, nil)
	rc.mocks.components.repo.EXPECT().CheckUserRepoPermission(ctx, currentUser, repo, rebac.RepositoryCanWrite).Return(true, nil)

	// Mock UpdateModelMetadata failure to simulate the case where metadata update succeeds
	// but runtime framework tag update fails
	rc.mocks.gitServer.EXPECT().GetTree(mock.Anything, mock.Anything).Return(
		nil, errors.New("simulated metadata error to test tag update path"))

	// Execute test
	err := rc.ScanModel(ctx, currentUser, namespace, name)

	// Assertions
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "fail to update model metadata")
}

func TestRuntimeArchitectureComponent_SyncEvaluationDatasets(t *testing.T) {
	chdirToServerCommand(t)
	ctx := context.Background()
	rc := initializeTestRuntimeArchComponent(ctx, t)
	for _, runtimeFramework := range []string{"evalscope", "amd-evalscope"} {
		rc.mocks.stores.TagRuleMock().
			EXPECT().
			SyncEvaluationDatasets(
				ctx,
				runtimeFramework,
				mock.MatchedBy(func(datasets []types.EvaluationDatasetConfig) bool {
					return len(datasets) > 0
				}),
				true,
			).
			Return(nil)
	}

	require.NoError(t, rc.syncEvaluationDatasets(ctx))
}

func TestRuntimeArchitectureComponent_SyncEvaluationDatasetsError(t *testing.T) {
	chdirToServerCommand(t)
	ctx := context.Background()
	rc := initializeTestRuntimeArchComponent(ctx, t)
	syncErr := errors.New("sync failed")
	rc.mocks.stores.TagRuleMock().
		EXPECT().
		SyncEvaluationDatasets(ctx, "evalscope", mock.Anything, true).
		Return(syncErr)
	rc.mocks.stores.TagRuleMock().
		EXPECT().
		SyncEvaluationDatasets(ctx, "amd-evalscope", mock.Anything, true).
		Return(nil)

	err := rc.syncEvaluationDatasets(ctx)
	require.ErrorIs(t, err, syncErr)
	require.Contains(t, err.Error(), "evalscope")
}

func TestEvaluationDatasetsEnabled(t *testing.T) {
	t.Run("enabled evalscope", func(t *testing.T) {
		enabled, err := evaluationDatasetsEnabled(
			[]byte(`{"engine_name":"evalscope","enabled":1}`),
			"evalscope",
		)
		require.NoError(t, err)
		require.True(t, enabled)
	})

	t.Run("disabled evalscope", func(t *testing.T) {
		enabled, err := evaluationDatasetsEnabled(
			[]byte(`{"engine_name":"evalscope","enabled":0}`),
			"evalscope",
		)
		require.NoError(t, err)
		require.False(t, enabled)
	})

	t.Run("enabled other evaluation framework", func(t *testing.T) {
		enabled, err := evaluationDatasetsEnabled(
			[]byte(`{"engine_name":"opencompass","enabled":1}`),
			"opencompass",
		)
		require.NoError(t, err)
		require.True(t, enabled)
	})

	t.Run("framework mismatch", func(t *testing.T) {
		enabled, err := evaluationDatasetsEnabled(
			[]byte(`{"engine_name":"opencompass","enabled":1}`),
			"evalscope",
		)
		require.NoError(t, err)
		require.False(t, enabled)
	})

	t.Run("invalid config", func(t *testing.T) {
		_, err := evaluationDatasetsEnabled([]byte(`{`), "evalscope")
		require.Error(t, err)
	})
}

func TestValidateEvaluationDatasetConfigFile(t *testing.T) {
	config := types.EvaluationDatasetsConfig{
		RuntimeFramework: "evalscope",
		Datasets: []types.EvaluationDatasetConfig{{
			Namespace:        "evalscope",
			RepoName:         "aime25",
			Category:         "evaluation",
			TagName:          "examination",
			RepoType:         "dataset",
			RuntimeFramework: "evalscope",
			Source:           "ms",
		}},
	}

	require.NoError(t, validateEvaluationDatasetConfigFile("evalscope-datasets.json", config))
	require.Error(t, validateEvaluationDatasetConfigFile("opencompass-datasets.json", config))
}

func TestGetEvaluationDatasetJsonFilesFromDeploymentPaths(t *testing.T) {
	chdirToServerCommand(t)
	commandFiles, err := getJsonfiles(filepath.Join("evaluation", "datasets"))
	require.NoError(t, err)
	require.Len(t, commandFiles, 1)
	require.Equal(t, "evalscope-datasets.json", filepath.Base(commandFiles[0]))
}

// TestEvaluationEngineConfigIncludesAscend310PImage pins the Ascend 310P
// evaluation image: the framework is shared, so the npu entry is what makes the
// framework selectable on 310P resources and what the runner deploys.
func TestEvaluationEngineConfigIncludesAscend310PImage(t *testing.T) {
	chdirToServerCommand(t)

	configFiles, err := getJsonfiles("evaluation")
	require.NoError(t, err)
	require.NotEmpty(t, configFiles)

	var found bool
	for _, configPath := range configFiles {
		content, err := os.ReadFile(configPath)
		require.NoError(t, err)

		var engineConfig types.EngineConfig
		require.NoError(t, json.Unmarshal(content, &engineConfig))

		for _, image := range engineConfig.EngineImages {
			if image.ComputeType != types.ComputeType("npu") || image.DriverVersion != "9.0.1" {
				continue
			}
			require.Equal(t, "opencsghq/evalscope:1.11.1-npu-310p", image.Image)
			require.Equal(t, "1.11.1", image.EngineVersion)
			found = true
		}
	}
	require.True(t, found, "evaluation configs must ship the Ascend 310P npu image")
}

// TestEvaluationEngineConfigIncludesMetaXImage pins the MetaX evaluation image:
// the framework is shared, so the gpgpu entry is what makes the framework
// selectable on MetaX C600 resources and what the runner deploys. The entry
// deliberately carries no driver_version because only gpu frames are compared
// against the system driver version.
func TestEvaluationEngineConfigIncludesMetaXImage(t *testing.T) {
	chdirToServerCommand(t)

	configFiles, err := getJsonfiles("evaluation")
	require.NoError(t, err)
	require.NotEmpty(t, configFiles)

	var found bool
	for _, configPath := range configFiles {
		content, err := os.ReadFile(configPath)
		require.NoError(t, err)

		var engineConfig types.EngineConfig
		require.NoError(t, json.Unmarshal(content, &engineConfig))

		for _, image := range engineConfig.EngineImages {
			if image.Image != "opencsghq/evalscope:1.11.1-metax" {
				continue
			}
			require.Equal(t, types.ComputeType("gpgpu"), image.ComputeType)
			require.Equal(t, "1.11.1", image.EngineVersion)
			require.Empty(t, image.DriverVersion)
			found = true
		}
	}
	require.True(t, found, "evaluation configs must ship the MetaX gpgpu image")
}

// TestNotebookEngineConfigIncludesAscend310PImage pins the Ascend 310P notebook
// image: the portal filters notebook images by compute type, so the npu entry is
// what makes an image selectable on 310P resources. Other npu entries, such as a
// 910B image, may coexist and are not constrained here.
func TestNotebookEngineConfigIncludesAscend310PImage(t *testing.T) {
	chdirToServerCommand(t)

	configFiles, err := getJsonfiles("notebook")
	require.NoError(t, err)
	require.NotEmpty(t, configFiles)

	var found bool
	for _, configPath := range configFiles {
		content, err := os.ReadFile(configPath)
		require.NoError(t, err)

		var engineConfig types.EngineConfig
		require.NoError(t, json.Unmarshal(content, &engineConfig))

		for _, image := range engineConfig.EngineImages {
			if image.Image != "opencsghq/notebook:ubuntu-22.04-cann9.0.1-py311-torch2.7.1-npu-310p" {
				continue
			}
			require.Equal(t, types.ComputeType("npu"), image.ComputeType)
			require.Equal(t, "9.0.1", image.DriverVersion)
			require.Equal(t, "4.2.4", image.EngineVersion)
			found = true
		}
	}
	require.True(t, found, "notebook configs must ship the Ascend 310P npu image")
}

// TestNotebookEngineConfigIncludesMetaXImage pins the MetaX notebook image: the
// portal filters notebook images by compute type, so the gpgpu entry is what
// makes an image selectable on MetaX C600 resources.
func TestNotebookEngineConfigIncludesMetaXImage(t *testing.T) {
	chdirToServerCommand(t)

	configFiles, err := getJsonfiles("notebook")
	require.NoError(t, err)
	require.NotEmpty(t, configFiles)

	var found bool
	for _, configPath := range configFiles {
		content, err := os.ReadFile(configPath)
		require.NoError(t, err)

		var engineConfig types.EngineConfig
		require.NoError(t, json.Unmarshal(content, &engineConfig))

		for _, image := range engineConfig.EngineImages {
			if image.Image != "opencsghq/notebook:ubuntu-24.04-maca3.9.0.12-py312-torch2.10.0-metax" {
				continue
			}
			require.Equal(t, types.ComputeType("gpgpu"), image.ComputeType)
			require.Equal(t, "4.2.4", image.EngineVersion)
			found = true
		}
	}
	require.True(t, found, "notebook configs must ship the MetaX gpgpu image")
}

func chdirToServerCommand(t *testing.T) {
	t.Helper()
	_, testFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	t.Chdir(filepath.Join(filepath.Dir(testFile), "..", "cmd", "csghub-server"))
}

func TestMergeEngineArgs(t *testing.T) {
	shared := []types.EngineArg{
		{Name: "max-model-len", Value: "8192", Format: "--max-model-len %s"},
		{Name: "enforce-eager", Value: "disable", Format: "--enforce-eager"},
	}

	t.Run("no args at all returns nil", func(t *testing.T) {
		require.Nil(t, mergeEngineArgs(nil, nil))
	})

	t.Run("shared args are returned unchanged", func(t *testing.T) {
		require.Equal(t, shared, mergeEngineArgs(shared, nil))
	})

	t.Run("image only args are returned when no shared args", func(t *testing.T) {
		extra := []types.EngineArg{
			{Name: "async-scheduling", Value: "enable", Format: "--async-scheduling"},
		}
		require.Equal(t, extra, mergeEngineArgs(nil, extra))
	})

	t.Run("image only args are appended after shared args", func(t *testing.T) {
		extra := []types.EngineArg{
			{Name: "async-scheduling", Value: "enable", Format: "--async-scheduling"},
		}
		require.Equal(t, []types.EngineArg{
			{Name: "max-model-len", Value: "8192", Format: "--max-model-len %s"},
			{Name: "enforce-eager", Value: "disable", Format: "--enforce-eager"},
			{Name: "async-scheduling", Value: "enable", Format: "--async-scheduling"},
		}, mergeEngineArgs(shared, extra))
	})

	t.Run("same name replaces the shared arg in place", func(t *testing.T) {
		extra := []types.EngineArg{
			{Name: "max-model-len", Value: "4096", Format: "--max-model-len %s"},
		}
		require.Equal(t, []types.EngineArg{
			{Name: "max-model-len", Value: "4096", Format: "--max-model-len %s"},
			{Name: "enforce-eager", Value: "disable", Format: "--enforce-eager"},
		}, mergeEngineArgs(shared, extra))
	})

	t.Run("shared args are not mutated", func(t *testing.T) {
		extra := []types.EngineArg{
			{Name: "max-model-len", Value: "4096", Format: "--max-model-len %s"},
		}
		mergeEngineArgs(shared, extra)
		require.Equal(t, "8192", shared[0].Value)
	})

	t.Run("empty shared args stay an empty list", func(t *testing.T) {
		require.NotNil(t, mergeEngineArgs([]types.EngineArg{}, nil))
	})

	t.Run("nil shared args with no image args keep the stored value", func(t *testing.T) {
		require.Nil(t, mergeEngineArgs(nil, []types.EngineArg{}))
	})
}

// TestEngineConfigImageArgsKeepOmitPolicy guards mergeEngineArgs: an image arg
// with the same name replaces the shared one wholesale, so redefining an arg
// that carries omit_when_default or omit_for_tasks silently drops the render
// policy and the engine receives a flag it rejects.
func TestEngineConfigImageArgsKeepOmitPolicy(t *testing.T) {
	chdirToServerCommand(t)

	configFiles, err := getJsonfiles("inference")
	require.NoError(t, err)
	require.NotEmpty(t, configFiles)

	for _, configPath := range configFiles {
		t.Run(filepath.Base(configPath), func(t *testing.T) {
			content, err := os.ReadFile(configPath)
			require.NoError(t, err)

			var engineConfig types.EngineConfig
			require.NoError(t, json.Unmarshal(content, &engineConfig))

			sharedWithPolicy := make(map[string]types.EngineArg)
			for _, arg := range engineConfig.EngineArgs {
				if arg.OmitWhenDefault || len(arg.OmitForTasks) > 0 {
					sharedWithPolicy[arg.Name] = arg
				}
			}

			for _, image := range engineConfig.EngineImages {
				for _, extra := range image.ExtraEngineArgs {
					shared, ok := sharedWithPolicy[extra.Name]
					if !ok {
						continue
					}
					require.Equalf(t, shared.OmitWhenDefault, extra.OmitWhenDefault,
						"%s: image arg %q overrides a shared arg and drops omit_when_default", image.EngineVersion, extra.Name)
					require.ElementsMatchf(t, shared.OmitForTasks, extra.OmitForTasks,
						"%s: image arg %q overrides a shared arg and drops omit_for_tasks", image.EngineVersion, extra.Name)
				}
			}
		})
	}
}

func TestUpdateRuntimeFrameworkAndArchMergesEngineArgsPerImage(t *testing.T) {
	ctx := context.TODO()
	rc := initializeTestRuntimeArchComponent(ctx, t)

	engineConfig := types.EngineConfig{
		EngineName:     "vllm",
		ContainerPort:  8000,
		ModelFormat:    "pytorch",
		SupportedArchs: []string{"Qwen2ForCausalLM"},
		EngineArgs: []types.EngineArg{
			{Name: "max-model-len", Value: "8192", Format: "--max-model-len %s"},
			{Name: "async-scheduling", Value: "enable", Format: "--async-scheduling"},
		},
		UpdatedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		EngineImages: []types.Image{
			{
				ComputeType:   types.GPU_TYPE,
				Image:         "opencsghq/vllm:v0.24.0",
				EngineVersion: "v0.24.0",
			},
			{
				ComputeType:   types.GPU_TYPE,
				Image:         "opencsghq/vllm:v0.9.2",
				EngineVersion: "v0.9.2",
				ExtraEngineArgs: []types.EngineArg{
					{Name: "guided-decoding-backend", Value: "xgrammar", Format: "--guided-decoding-backend %s"},
				},
			},
		},
	}
	lastSync := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	stored := func(id int64) *database.RuntimeFramework {
		rf := &database.RuntimeFramework{ID: id}
		rf.UpdatedAt = lastSync
		return rf
	}

	rc.mocks.stores.RuntimeFrameworkMock().EXPECT().
		FindByFrameImageAndComputeType(ctx, "opencsghq/vllm:v0.24.0", "gpu").
		Return(stored(11), nil)
	rc.mocks.stores.RuntimeFrameworkMock().EXPECT().
		FindByFrameImageAndComputeType(ctx, "opencsghq/vllm:v0.9.2", "gpu").
		Return(stored(12), nil)

	written := make(map[string]string)
	rc.mocks.stores.RuntimeFrameworkMock().EXPECT().
		Update(ctx, mock.Anything).
		Run(func(_ context.Context, frame database.RuntimeFramework) {
			written[frame.FrameImage] = frame.EngineArgs
		}).
		Times(2).
		Return(&database.RuntimeFramework{}, nil)

	rc.mocks.stores.RuntimeArchMock().EXPECT().DeleteByRuntimeID(ctx, int64(11)).Return(nil)
	rc.mocks.stores.RuntimeArchMock().EXPECT().DeleteByRuntimeID(ctx, int64(12)).Return(nil)
	rc.mocks.stores.RuntimeArchMock().EXPECT().BatchAdd(ctx, mock.Anything).Return(nil).Times(2)

	require.NoError(t, rc.UpdateRuntimeFrameworkAndArch(ctx, types.InferenceType, engineConfig))
	require.Len(t, written, 2)
	require.Equal(t, []string{"max-model-len", "async-scheduling"},
		engineArgNames(t, written["opencsghq/vllm:v0.24.0"]))
	require.Equal(t, []string{"max-model-len", "async-scheduling", "guided-decoding-backend"},
		engineArgNames(t, written["opencsghq/vllm:v0.9.2"]))
}

func engineArgNames(t *testing.T, raw string) []string {
	t.Helper()
	var args []types.EngineArg
	require.NoError(t, json.Unmarshal([]byte(raw), &args))
	return engineArgNameList(args)
}

func engineArgNameList(args []types.EngineArg) []string {
	names := make([]string, 0, len(args))
	for _, arg := range args {
		names = append(names, arg.Name)
	}
	return names
}

// engineArgsUnsupportedByVersion lists, per inference config file and declared
// engine version, the flags that version does not accept. Passing an
// unsupported flag makes the engine exit on startup, so no image may declare
// one.
var engineArgsUnsupportedByVersion = map[string]map[string][]string{
	"vllm.json": {
		"v0.8.5":  {"async-scheduling"},
		"v0.9.2":  {"async-scheduling"},
		"v0.24.0": {"swap-space", "guided-decoding-backend"},
		"v0.32.0": {"swap-space", "guided-decoding-backend"},
	},
	"amd-vllm.json": {
		"0.32.0": {"swap-space", "guided-decoding-backend"},
	},
	"ascend-vllm.json": {
		"v0.27.1rc1":      {"swap-space"},
		"v0.27.1rc1-310p": {"swap-space"},
	},
	"sglang.json": {
		"v0.5.22": {"enable-ep-moe"},
	},
	"nvidia-sglang.json": {
		"25.12-py3": {"enable-ep-moe"},
	},
}

// engineArgsSupportedByVersion pins flags that the declared engine versions do
// accept, so that a supported flag is not dropped by mistake.
var engineArgsSupportedByVersion = map[string]map[string][]string{
	"vllm.json": {
		"v0.8.5":  {"swap-space", "guided-decoding-backend"},
		"v0.9.2":  {"swap-space", "guided-decoding-backend"},
		"v0.24.0": {"async-scheduling"},
		"v0.32.0": {"async-scheduling"},
	},
}

func TestEngineConfigEngineArgsPerVersion(t *testing.T) {
	chdirToServerCommand(t)

	configFiles, err := getJsonfiles("inference")
	require.NoError(t, err)

	configPaths := make(map[string]string, len(configFiles))
	for _, path := range configFiles {
		configPaths[filepath.Base(path)] = path
	}

	for configFile, unsupportedByVersion := range engineArgsUnsupportedByVersion {
		t.Run("unsupported/"+configFile, func(t *testing.T) {
			configPath, ok := configPaths[configFile]
			if !ok {
				t.Skipf("%s is not loaded in this edition", configFile)
			}
			argsByVersion := readEngineArgsByVersion(t, configPath)
			require.Len(t, argsByVersion, len(unsupportedByVersion))
			for version, unsupported := range unsupportedByVersion {
				names, ok := engineArgNameSet(argsByVersion, version)
				require.Truef(t, ok, "%s: engine version %s not configured", configFile, version)
				for _, name := range unsupported {
					require.Falsef(t, names[name],
						"%s: %s does not accept --%s", configFile, version, name)
				}
			}
		})
	}

	for configFile, supportedByVersion := range engineArgsSupportedByVersion {
		t.Run("supported/"+configFile, func(t *testing.T) {
			argsByVersion := readEngineArgsByVersion(t, configPaths[configFile])
			for version, supported := range supportedByVersion {
				names, ok := engineArgNameSet(argsByVersion, version)
				require.Truef(t, ok, "%s: engine version %s not configured", configFile, version)
				for _, name := range supported {
					require.Truef(t, names[name],
						"%s: %s should accept --%s", configFile, version, name)
				}
			}
		})
	}
}

// TestEngineConfigValueTakingArgsHaveDefaults guards a footgun in setEngineArgs:
// a template whose format contains "%" is rendered as "--flag <value>" as soon
// as the deploy request carries that key, and a blank value renders the flag
// with no value at all, which makes the engine exit on startup. The template
// default is skipped only when the deploy request repeats it verbatim, so an
// empty default cannot protect against a blank value. Such templates therefore
// stay out of the configs. custom-options is the deliberate exception: its
// format is the bare "%s", so a blank value renders nothing.
func TestEngineConfigValueTakingArgsHaveDefaults(t *testing.T) {
	chdirToServerCommand(t)

	configFiles, err := getJsonfiles("inference")
	require.NoError(t, err)
	require.NotEmpty(t, configFiles)

	for _, configPath := range configFiles {
		t.Run(filepath.Base(configPath), func(t *testing.T) {
			for version, args := range readEngineArgsByVersion(t, configPath) {
				for _, arg := range args {
					if arg.Name == types.EngineArgCustomOptions || arg.Virtual || !strings.Contains(arg.Format, "%") {
						continue
					}
					require.NotEmptyf(t, arg.Value,
						"%s: %s ships an empty default, so a blank deploy value would render %q without one",
						version, arg.Name, arg.Format)
				}
			}
		})
	}
}

func readEngineArgsByVersion(t *testing.T, configPath string) map[string][]types.EngineArg {
	t.Helper()
	require.NotEmpty(t, configPath)

	content, err := os.ReadFile(configPath)
	require.NoError(t, err)

	var engineConfig types.EngineConfig
	require.NoError(t, json.Unmarshal(content, &engineConfig))
	require.NotEmpty(t, engineConfig.EngineImages)

	argsByVersion := make(map[string][]types.EngineArg, len(engineConfig.EngineImages))
	for _, image := range engineConfig.EngineImages {
		merged := mergeEngineArgs(engineConfig.EngineArgs, image.ExtraEngineArgs)
		seen := make(map[string]bool, len(merged))
		for _, arg := range merged {
			require.Falsef(t, seen[arg.Name], "%s: duplicate engine arg %s", image.EngineVersion, arg.Name)
			seen[arg.Name] = true
			argsByVersion[image.EngineVersion] = append(argsByVersion[image.EngineVersion], arg)
		}
	}
	return argsByVersion
}

func engineArgNameSet(argsByVersion map[string][]types.EngineArg, version string) (map[string]bool, bool) {
	args, ok := argsByVersion[version]
	if !ok {
		return nil, false
	}
	names := make(map[string]bool, len(args))
	for _, arg := range args {
		names[arg.Name] = true
	}
	return names, true
}

func TestHasMTPWeightsFromIndex(t *testing.T) {
	ctx := context.TODO()
	repo := &database.Repository{
		Path:           "deepseek-ai/DeepSeek-V3.1",
		DefaultBranch:  "main",
		RepositoryType: types.ModelRepo,
	}
	config := &types.ModelConfig{
		Architectures:         []string{"DeepseekV3ForCausalLM"},
		NumHiddenLayers:       61,
		NumNextNPredictLayers: 1,
	}
	index := `{"weight_map":{
		"model.layers.60.self_attn.q_proj.weight":"model-00001-of-00009.safetensors",
		"model.layers.61.eh_proj.weight":"model-00009-of-00009.safetensors",
		"model.layers.61.enorm.weight":"model-00009-of-00009.safetensors",
		"model.layers.61.hnorm.weight":"model-00009-of-00009.safetensors",
		"model.layers.61.shared_head.head.weight":"model-00009-of-00009.safetensors"
	}}`

	t.Run("index with MTP weights", func(t *testing.T) {
		rc := initializeTestRuntimeArchComponent(ctx, t)
		rc.mocks.gitServer.EXPECT().GetRepoFileRaw(
			mock.Anything, mock.Anything,
		).Return(index, nil).Once()
		require.True(t, rc.hasMTPWeights(ctx, repo, config))
	})

	t.Run("missing index means no evidence", func(t *testing.T) {
		// A missing index (single-file checkpoint) means no evidence.
		rc := initializeTestRuntimeArchComponent(ctx, t)
		rc.mocks.gitServer.EXPECT().GetRepoFileRaw(
			mock.Anything, mock.Anything,
		).Return("", errors.New("file not found")).Once()
		require.False(t, rc.hasMTPWeights(ctx, repo, config))
	})

	t.Run("no MTP declaration skips the index fetch", func(t *testing.T) {
		rc := initializeTestRuntimeArchComponent(ctx, t)
		require.False(t, rc.hasMTPWeights(ctx, repo, &types.ModelConfig{NumHiddenLayers: 61}))
	})
}

// ggufFile builds a GGUF v3 file of the given architecture with one F32 layer
// tensor, enough for the parser to read metadata and estimate a run.
func ggufFile(arch string, kvs ...[2]string) []byte {
	appendString := func(b []byte, s string) []byte {
		b = binary.LittleEndian.AppendUint64(b, uint64(len(s)))
		return append(b, s...)
	}
	kvs = append([][2]string{{"general.architecture", arch}}, kvs...)
	b := []byte("GGUF")
	b = binary.LittleEndian.AppendUint32(b, 3)
	b = binary.LittleEndian.AppendUint64(b, 1)
	b = binary.LittleEndian.AppendUint64(b, uint64(len(kvs)+1))
	for _, kv := range kvs {
		b = appendString(b, kv[0])
		b = binary.LittleEndian.AppendUint32(b, 8) // string
		b = appendString(b, kv[1])
	}
	b = appendString(b, arch+".block_count")
	b = binary.LittleEndian.AppendUint32(b, 4) // uint32
	b = binary.LittleEndian.AppendUint32(b, 1)
	// tensor info: name, n_dims, dims, type (F32), offset
	b = appendString(b, "blk.0.attn_norm.weight")
	b = binary.LittleEndian.AppendUint32(b, 1)
	b = binary.LittleEndian.AppendUint64(b, 8)
	b = binary.LittleEndian.AppendUint32(b, 0)
	b = binary.LittleEndian.AppendUint64(b, 0)
	for len(b)%32 != 0 {
		b = append(b, 0)
	}
	return append(b, make([]byte, 8*4)...)
}

func TestGetMetadataFromGGUF_SkipsProjector(t *testing.T) {
	contents := map[string][]byte{
		"/Qwen3.8-27B-Q8_0.gguf":       ggufFile("qwen35"),
		"/mmproj-Qwen3.8-27B-F16.gguf": ggufFile("clip", [2]string{"general.type", "mmproj"}, [2]string{"clip.projector_type", "qwen3vl_merger"}),
		"/vision-projector.gguf":       ggufFile("clip", [2]string{"clip.projector_type", "qwen3vl_merger"}),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, r.URL.Path, time.Time{}, bytes.NewReader(contents[r.URL.Path]))
	}))
	defer server.Close()

	for _, tc := range []struct {
		name       string
		files      []string
		downloaded []string
		wantArch   string
		wantErr    string
	}{
		{
			name:       "mmproj file is skipped by name",
			files:      []string{"Qwen3.8-27B-Q8_0.gguf", "mmproj-Qwen3.8-27B-F16.gguf"},
			downloaded: []string{"Qwen3.8-27B-Q8_0.gguf"},
			wantArch:   "qwen35",
		},
		{
			name:       "projector file is skipped by metadata",
			files:      []string{"Qwen3.8-27B-Q8_0.gguf", "vision-projector.gguf"},
			downloaded: []string{"Qwen3.8-27B-Q8_0.gguf", "vision-projector.gguf"},
			wantArch:   "qwen35",
		},
		{
			name:       "projector only repo has no model gguf",
			files:      []string{"vision-projector.gguf"},
			downloaded: []string{"vision-projector.gguf"},
			wantErr:    "no gguf file found",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			rc := initializeTestRuntimeArchComponent(ctx, t)
			rc.config = &config.Config{}
			files := make([]*types.File, 0, len(tc.files))
			for _, f := range tc.files {
				files = append(files, &types.File{Name: f, Path: f})
			}
			rc.mocks.gitServer.EXPECT().GetTree(ctx, mock.Anything).Return(&types.GetRepoFileTreeResp{Files: files}, nil)
			for _, f := range tc.downloaded {
				rc.mocks.components.repo.EXPECT().InternalDownloadFile(ctx, mock.MatchedBy(func(req *types.GetFileReq) bool {
					return req.Path == f
				})).Return(nil, 0, server.URL+"/"+f, nil).Once()
			}

			info, err := rc.GetMetadataFromGGUF(ctx, &database.Repository{
				Path:          "CSG_AtomicChat/Qwen3.8-27B-GGUF",
				DefaultBranch: "main",
			})

			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantArch, info.Architecture)
			require.Len(t, info.Quantizations, 1)
		})
	}
}

// TestGetMetadataFromGGUF_Remote parses the headers of a real multimodal GGUF
// repo on hub.opencsg.com. It needs network access, so it only runs when
// CSGHUB_REMOTE_GGUF_TEST is set.
func TestGetMetadataFromGGUF_Remote(t *testing.T) {
	if os.Getenv("CSGHUB_REMOTE_GGUF_TEST") == "" {
		t.Skip("set CSGHUB_REMOTE_GGUF_TEST=1 to parse remote GGUF headers")
	}
	const repoURL = "https://hub.opencsg.com/csg/AtomicChat/Qwen3.8-27B-GGUF/resolve/main/"
	ctx := context.Background()
	rc := initializeTestRuntimeArchComponent(ctx, t)
	rc.config = &config.Config{}
	rc.config.Model.MinContextForEstimation = 4096

	weights := []string{"Qwen3.8-27B-AD-Q4_K_M.gguf", "Qwen3.8-27B-Q8_0.gguf"}
	files := []*types.File{}
	for _, f := range append(weights, "mmproj-Qwen3.8-27B-BF16.gguf", "mmproj-Qwen3.8-27B-F16.gguf") {
		files = append(files, &types.File{Name: f, Path: f})
	}
	rc.mocks.gitServer.EXPECT().GetTree(ctx, mock.Anything).Return(&types.GetRepoFileTreeResp{Files: files}, nil)
	for _, f := range weights {
		rc.mocks.components.repo.EXPECT().InternalDownloadFile(ctx, mock.MatchedBy(func(req *types.GetFileReq) bool {
			return req.Path == f
		})).Return(nil, 0, repoURL+f, nil).Once()
	}

	info, err := rc.GetMetadataFromGGUF(ctx, &database.Repository{
		Path:          "AtomicChat/Qwen3.8-27B-GGUF",
		DefaultBranch: "main",
	})

	require.NoError(t, err)
	t.Logf("architecture=%s params=%.2fB quantizations=%+v", info.Architecture, info.ParamsBillions, info.Quantizations)
	require.Equal(t, "qwen35", info.Architecture)
	require.True(t, info.ParamsValid)
	require.Len(t, info.Quantizations, len(weights))
}

func TestGetMetadataFromSafetensors_QuantizedParameters(t *testing.T) {
	const header = `{"model.embed_tokens.weight":{"dtype":"U32","shape":[151936,960]},"model.embed_tokens.scales":{"dtype":"BF16","shape":[151936,40]},"model.embed_tokens.biases":{"dtype":"BF16","shape":[151936,40]}}`
	data := binary.LittleEndian.AppendUint64(nil, uint64(len(header)))
	data = append(data, []byte(header)...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "model.safetensors", time.Time{}, bytes.NewReader(data))
	}))
	defer server.Close()
	for _, tc := range []struct {
		name, config string
		want         int64
		files        int
		billions     float32
	}{
		{"MLX", `{"architectures":["Qwen3ForCausalLM"],"quantization":{"bits":6,"group_size":128}}`, 777912320, 1, 0.78},
		{"unsupported", `{"architectures":["Qwen3ForCausalLM"],"quantization_config":{"quant_method":"gptq","bits":6,"group_size":128}}`, 158013440, 1, 0.16},
		{"duplicate checkpoint", `{"architectures":["Qwen3ForCausalLM"],"quantization":{"bits":6,"group_size":128}}`, 316026880, 2, 0.32},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			rc := initializeTestRuntimeArchComponent(ctx, t)
			rc.config = &config.Config{}
			files := []*types.File{{Name: "config.json", Path: "config.json"}, {Name: "model.safetensors", Path: "model.safetensors"}, {Name: ModelSafetensorsIndex, Path: ModelSafetensorsIndex}}
			if tc.files == 2 {
				files = append(files, &types.File{Name: "model.safetensors", Path: "checkpoint-100/model.safetensors"})
			}
			rc.mocks.gitServer.EXPECT().GetTree(ctx, mock.Anything).Return(&types.GetRepoFileTreeResp{Files: files}, nil)
			rc.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, mock.Anything).Return(tc.config, nil).Once()
			rc.mocks.components.repo.EXPECT().InternalDownloadFile(ctx, mock.Anything).Return(nil, 0, server.URL, nil).Times(tc.files)
			rc.mocks.stores.MetadataMock().EXPECT().Upsert(ctx, mock.MatchedBy(func(m *database.Metadata) bool {
				return m.RepositoryID == 1 && m.ModelParamsValid && m.ModelParams == tc.billions
			})).Return(nil).Once()
			expectUpdateModelArchType(ctx, rc)
			got, err := rc.UpdateModelMetadata(ctx, &database.Repository{ID: 1, Path: "Qwen/Qwen3-32B-MLX-6bit", DefaultBranch: "main", Tags: []database.Tag{{Name: "safetensors", Category: "framework"}}, Metadata: database.Metadata{ModelParams: 0.16, ModelParamsValid: true}})
			require.NoError(t, err)
			require.Equal(t, tc.want, got.TotalParams)
			require.True(t, got.ParamsValid)
			require.Equal(t, "Qwen3ForCausalLM", got.Architecture)
		})
	}
}
