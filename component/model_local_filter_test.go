package component

import (
	"context"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func localModelFilterTestRequest() *types.LocalModelFilterRequest {
	enabled := true
	allowEmpty := true
	return &types.LocalModelFilterRequest{
		Hardware: types.LocalModelFilterHardware{
			FreeDiskBytes: 200 * types.LocalModelFilterGiB,
			RAMBytes:      32 * types.LocalModelFilterGiB,
			GPUs: []types.LocalModelFilterGPU{
				{Vendor: "nvidia", VRAMBytes: 16 * types.LocalModelFilterGiB},
				{Vendor: "nvidia", VRAMBytes: 8 * types.LocalModelFilterGiB, SharedMemory: true},
			},
		},
		Capabilities: types.LocalModelFilterCapabilities{
			Formats:              []string{"gguf", "safetensors"},
			Tasks:                []string{"text-generation"},
			Convert:              types.LocalModelFilterConvert{Enabled: &enabled, Architectures: []string{"LlamaForCausalLM"}, DiskMultiplier: 2},
			AllowEmptyImageClass: &allowEmpty,
		},
		Filters: types.LocalModelFilterOptions{Sort: "recently_update"},
		Page:    1,
		Per:     2,
	}
}

func TestBuildLocalModelFilterCriteria(t *testing.T) {
	req := localModelFilterTestRequest()
	criteria := buildLocalModelFilterCriteria(req)

	require.True(t, criteria.HardwareApplied)
	require.Equal(t, int64(200*types.LocalModelFilterGiB), criteria.DiskFreeBytes)
	require.Equal(t, int64(100*types.LocalModelFilterGiB), criteria.MaxDownloadBytes)
	require.Equal(t, int64(48*types.LocalModelFilterGiB), criteria.MaxMemoryBytes)
	require.Equal(t, 2, criteria.DiskMultiplier)
	require.InDelta(t, float64(48*types.LocalModelFilterGiB)/types.LocalModelFilterParamsBytesPerBillion, criteria.ParamsCap, 1e-9)

	applied := localModelFilterApplied(criteria, req)
	require.Equal(t, criteria.ParamsCap, applied.ParamsMaxEffective)
	require.True(t, applied.HardwareApplied)

	max := 10.0
	req.Filters.ModelParamsMax = &max
	applied = localModelFilterApplied(criteria, req)
	require.Equal(t, max, applied.ParamsMaxEffective)
}

func TestBuildLocalModelFilterCriteria_ClusterSkip(t *testing.T) {
	req := localModelFilterTestRequest()
	req.ClusterSkipHardware = true
	criteria := buildLocalModelFilterCriteria(req)

	require.False(t, criteria.HardwareApplied)
	require.Zero(t, criteria.DiskFreeBytes)
	require.Zero(t, criteria.MaxMemoryBytes)
	require.Zero(t, criteria.MaxDownloadBytes)
	require.Zero(t, criteria.ParamsCap)
	require.Equal(t, 2, criteria.DiskMultiplier)

	max := 10.0
	req.Filters.ModelParamsMax = &max
	applied := localModelFilterApplied(criteria, req)
	require.Equal(t, max, applied.ParamsMaxEffective)
	require.False(t, applied.HardwareApplied)
}

func TestBuildLocalModelFilterCriteria_ConvertDisabledUsesSingleDiskMultiplier(t *testing.T) {
	req := localModelFilterTestRequest()
	disabled := false
	req.Capabilities.Convert.Enabled = &disabled
	req.Capabilities.Convert.DiskMultiplier = 4
	criteria := buildLocalModelFilterCriteria(req)
	require.Equal(t, 1, criteria.DiskMultiplier)
	require.Equal(t, int64(200*types.LocalModelFilterGiB), criteria.MaxDownloadBytes)
}

func TestModelComponent_ListLocalModelFilter_SkipsCandidatesWhenDataIsFull(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Per = 2

	mc.mocks.components.repo.EXPECT().PublicToUser(mock.Anything, types.ModelRepo, "tester", mock.Anything, 2, 1).
		Return([]*database.Repository{
			{ID: 1, Name: "r1", DefaultBranch: "main"},
			{ID: 2, Name: "r2", DefaultBranch: "main"},
		}, 10, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(mock.Anything, []int64{1, 2}).Return([]database.Model{
		{ID: 11, RepositoryID: 1, Repository: &database.Repository{}},
		{ID: 12, RepositoryID: 2, Repository: &database.Repository{}},
	}, nil)
	mc.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(mock.Anything, []int64{1, 2}).
		Return([]*database.RepositoryStatistics{
			{RepositoryID: 1, Branch: "main", TotalSize: 1024},
		}, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.Len(t, resp.Data, 2)
	require.Equal(t, int64(1024), resp.Data[0].RepoSize)
	require.Equal(t, 10, resp.TotalConfirmed)
	require.True(t, resp.TotalExact)
	require.False(t, resp.CandidatesQueried)
	require.Empty(t, resp.LocalCheck)
	require.True(t, resp.HasMore)
}

func TestModelComponent_ListLocalModelFilter_CandidatesTimeout(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Per = 5

	mc.mocks.components.repo.EXPECT().PublicToUser(mock.Anything, types.ModelRepo, "tester", mock.Anything, 5, 1).
		Return([]*database.Repository{{ID: 1, Name: "r1", DefaultBranch: "main"}}, 1, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(mock.Anything, []int64{1}).Return([]database.Model{
		{ID: 11, RepositoryID: 1, Repository: &database.Repository{}},
	}, nil)
	mc.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(mock.Anything, []int64{1}).Return(nil, nil)
	mc.mocks.components.repo.EXPECT().LocalModelFilterCandidates(mock.Anything, "tester", mock.Anything, []string(nil)).
		Return(&types.LocalModelFilterCandidateResult{TimedOut: true}, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.True(t, resp.LocalCheckTimeout)
	require.False(t, resp.CandidatesQueried)
	require.False(t, resp.HasMore)
	require.Len(t, resp.Data, 1)
}

func TestModelComponent_ListLocalModelFilter_PartialCandidatesKeepHasMore(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Per = 5

	mc.mocks.components.repo.EXPECT().PublicToUser(mock.Anything, types.ModelRepo, "tester", mock.Anything, 5, 1).
		Return([]*database.Repository{{ID: 1, Name: "r1", DefaultBranch: "main"}}, 1, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(mock.Anything, []int64{1}).Return([]database.Model{
		{ID: 11, RepositoryID: 1, Repository: &database.Repository{}},
	}, nil)
	mc.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(mock.Anything, []int64{1}).Return(nil, nil)
	mc.mocks.components.repo.EXPECT().LocalModelFilterCandidates(mock.Anything, "tester", mock.Anything, []string(nil)).
		Return(&types.LocalModelFilterCandidateResult{
			Candidates: []types.LocalModelFilterCandidateRepo{{
				ID:            2,
				Name:          "r2",
				Path:          "org/r2",
				DefaultBranch: "main",
				Reason:        types.LocalModelFilterReasonMissingArchitecture,
			}},
			Truncated: true,
		}, nil)

	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDsBasic(mock.Anything, []int64{2}).Return([]database.Model{
		{ID: 22, RepositoryID: 2, Repository: &database.Repository{}},
	}, nil)
	valid := true
	mc.mocks.stores.MetadataMock().EXPECT().FindByRepoIDs(mock.Anything, []int64{2}).Return([]database.Metadata{
		{RepositoryID: 2, Architecture: "LlamaForCausalLM", ModelParams: 7, ModelParamsValid: valid},
	}, nil)
	mc.mocks.stores.TagMock().EXPECT().ByRepoIDs(mock.Anything, []int64{2}).Return(map[int64][]database.Tag{
		2: {{Name: "mlx", Category: "runtime_framework"}},
	}, nil)
	mc.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(mock.Anything, []int64{2}).Return(nil, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.True(t, resp.CandidatesQueried)
	require.True(t, resp.LocalCheckTruncated)
	require.False(t, resp.LocalCheckExhausted)
	require.True(t, resp.HasMore)
	require.Len(t, resp.LocalCheck, 1)
	candidate := resp.LocalCheck[0]
	require.Equal(t, types.LocalModelFilterReasonMissingArchitecture, candidate.Reason)
	require.Equal(t, int64(22), candidate.Model.ID)
	require.Equal(t, "mlx", candidate.Model.LibraryName)
	require.NotNil(t, candidate.Model.Metadata)
	require.True(t, *candidate.Model.Metadata.ModelParamsValid)
}

func TestModelComponent_ListLocalModelFilter_EnrichmentTimeoutKeepsPage(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Per = 5

	mc.mocks.components.repo.EXPECT().PublicToUser(mock.Anything, types.ModelRepo, "tester", mock.Anything, 5, 1).
		Return([]*database.Repository{{ID: 1, Name: "r1", DefaultBranch: "main"}}, 1, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(mock.Anything, []int64{1}).Return([]database.Model{
		{ID: 11, RepositoryID: 1, Repository: &database.Repository{}},
	}, nil)
	mc.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(mock.Anything, []int64{1}).Return(nil, nil)
	mc.mocks.components.repo.EXPECT().LocalModelFilterCandidates(mock.Anything, "tester", mock.Anything, []string(nil)).
		Return(&types.LocalModelFilterCandidateResult{
			Candidates: []types.LocalModelFilterCandidateRepo{{
				ID:            2,
				Name:          "r2",
				Path:          "org/r2",
				DefaultBranch: "main",
				Reason:        types.LocalModelFilterReasonMissingArchitecture,
			}},
		}, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDsBasic(mock.Anything, []int64{2}).Return(nil, context.DeadlineExceeded)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.True(t, resp.CandidatesQueried)
	require.True(t, resp.LocalCheckTruncated)
	require.False(t, resp.LocalCheckTimeout)
	require.False(t, resp.LocalCheckExhausted)
	require.True(t, resp.HasMore)
	require.Empty(t, resp.LocalCheck)
	require.Len(t, resp.Data, 1)
}

func TestModelComponent_ListLocalModelFilter_QueryTimeout(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()

	mc.mocks.components.repo.EXPECT().PublicToUser(mock.Anything, types.ModelRepo, "tester", mock.Anything, 2, 1).
		Return(nil, 0, context.DeadlineExceeded)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.True(t, resp.QueryTimeout)
	require.False(t, resp.TotalExact)
	require.False(t, resp.HasMore)
	require.Empty(t, resp.Data)
}

func TestModelComponent_ListLocalModelFilter_PageLimitExceeded(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Page = 50
	req.Per = 50

	mc.mocks.components.repo.EXPECT().PublicToUser(mock.Anything, types.ModelRepo, "tester", mock.Anything, 1, 1).
		Return([]*database.Repository{{ID: 1, Name: "r1", DefaultBranch: "main"}}, 5000, nil)
	mc.mocks.components.repo.EXPECT().LocalModelFilterCandidates(mock.Anything, "tester", mock.Anything, []string(nil)).
		Return(&types.LocalModelFilterCandidateResult{}, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.True(t, resp.PageLimitExceeded)
	require.Empty(t, resp.Data)
	require.Equal(t, 5000, resp.TotalConfirmed)
	require.True(t, resp.CandidatesQueried)
	require.True(t, resp.LocalCheckExhausted)
	require.False(t, resp.HasMore)
}

func TestLocalModelFilterResponseCacheStoresCopy(t *testing.T) {
	cache := &localModelFilterResponseCache{entries: make(map[string]*localModelFilterCacheEntry)}
	resp := &types.LocalModelFilterResponse{
		Data:       []*types.Model{{Path: "acme/model"}},
		LocalCheck: []types.LocalModelFilterCandidate{},
	}
	cache.set("key", resp)
	resp.Data[0].Path = "mutated"
	got := cache.get("key")
	require.NotNil(t, got)
	require.Len(t, got.Data, 1)
	require.Equal(t, "acme/model", got.Data[0].Path)
}

func TestModelComponent_ListLocalModelFilter_EmptyDataIsSlice(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()

	mc.mocks.components.repo.EXPECT().PublicToUser(mock.Anything, types.ModelRepo, "tester", mock.Anything, 2, 1).
		Return(nil, 0, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(mock.Anything, mock.Anything).Return(nil, nil)
	mc.mocks.components.repo.EXPECT().LocalModelFilterCandidates(mock.Anything, "tester", mock.Anything, []string(nil)).
		Return(&types.LocalModelFilterCandidateResult{}, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.NotNil(t, resp.Data)
	require.Empty(t, resp.Data)
}
