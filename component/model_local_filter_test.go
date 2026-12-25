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

	mc.mocks.components.repo.EXPECT().PublicToUserPage(mock.Anything, types.ModelRepo, "tester",
		mock.MatchedBy(func(f *types.RepoFilter) bool { return f != nil && f.SkipCount }), 2, 1).
		Return([]*database.Repository{
			{ID: 1, Name: "r1", DefaultBranch: "main"},
			{ID: 2, Name: "r2", DefaultBranch: "main"},
			{ID: 3, Name: "r3", DefaultBranch: "main"},
		}, &types.RepoPageMeta{Total: 2, HasMore: true}, nil)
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
	require.Equal(t, 2, resp.TotalConfirmed)
	require.False(t, resp.TotalExact)
	require.False(t, resp.CandidatesQueried)
	require.Empty(t, resp.LocalCheck)
	require.True(t, resp.HasMore)
}

func TestModelComponent_ListLocalModelFilter_CandidatesTimeout(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Per = 5

	mc.mocks.components.repo.EXPECT().PublicToUserPage(mock.Anything, types.ModelRepo, "tester", mock.Anything, 5, 1).
		Return([]*database.Repository{{ID: 1, Name: "r1", DefaultBranch: "main"}}, &types.RepoPageMeta{Total: 1}, nil)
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

	mc.mocks.components.repo.EXPECT().PublicToUserPage(mock.Anything, types.ModelRepo, "tester", mock.Anything, 5, 1).
		Return([]*database.Repository{{ID: 1, Name: "r1", DefaultBranch: "main"}}, &types.RepoPageMeta{Total: 1}, nil)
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

	mc.mocks.components.repo.EXPECT().PublicToUserPage(mock.Anything, types.ModelRepo, "tester", mock.Anything, 5, 1).
		Return([]*database.Repository{{ID: 1, Name: "r1", DefaultBranch: "main"}}, &types.RepoPageMeta{Total: 1}, nil)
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

	mc.mocks.components.repo.EXPECT().PublicToUserPage(mock.Anything, types.ModelRepo, "tester", mock.Anything, 2, 1).
		Return(nil, nil, context.DeadlineExceeded)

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

	mc.mocks.components.repo.EXPECT().PublicToUser(mock.Anything, types.ModelRepo, "tester",
		mock.MatchedBy(func(f *types.RepoFilter) bool { return f != nil && !f.SkipCount }), 1, 1).
		Return([]*database.Repository{{ID: 1, Name: "r1", DefaultBranch: "main"}}, 5000, nil)
	mc.mocks.components.repo.EXPECT().LocalModelFilterCandidates(mock.Anything, "tester", mock.Anything, []string(nil)).
		Return(&types.LocalModelFilterCandidateResult{}, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.True(t, resp.PageLimitExceeded)
	require.Empty(t, resp.Data)
	require.Equal(t, 5000, resp.TotalConfirmed)
	require.True(t, resp.TotalExact)
	require.True(t, resp.CandidatesQueried)
	require.True(t, resp.LocalCheckExhausted)
	require.False(t, resp.HasMore)
}

func TestModelComponent_ListLocalModelFilter_SearchKeepsExactCount(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Per = 2
	req.Filters.Search = "llama"

	mc.mocks.components.repo.EXPECT().PublicToUser(mock.Anything, types.ModelRepo, "tester",
		mock.MatchedBy(func(f *types.RepoFilter) bool { return f != nil && !f.SkipCount }), 2, 1).
		Return([]*database.Repository{{ID: 1, Name: "r1", DefaultBranch: "main"}}, 3, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(mock.Anything, []int64{1}).Return([]database.Model{
		{ID: 11, RepositoryID: 1, Repository: &database.Repository{}},
	}, nil)
	mc.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(mock.Anything, []int64{1}).Return(nil, nil)
	mc.mocks.components.repo.EXPECT().LocalModelFilterCandidates(mock.Anything, "tester", mock.Anything, []string(nil)).
		Return(&types.LocalModelFilterCandidateResult{}, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.Len(t, resp.Data, 1)
	require.Equal(t, 3, resp.TotalConfirmed)
	require.False(t, resp.TotalExact)
	require.True(t, resp.HasMore)
}

func TestModelComponent_ListLocalModelFilter_SecondPageKeepsOffset(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Per = 2
	req.Page = 2

	mc.mocks.components.repo.EXPECT().PublicToUserPage(mock.Anything, types.ModelRepo, "tester",
		mock.MatchedBy(func(f *types.RepoFilter) bool { return f != nil && f.SkipCount }), 2, 2).
		Return([]*database.Repository{
			{ID: 3, Name: "r3", DefaultBranch: "main"},
			{ID: 4, Name: "r4", DefaultBranch: "main"},
			{ID: 5, Name: "r5", DefaultBranch: "main"},
		}, &types.RepoPageMeta{Total: 4, HasMore: true}, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(mock.Anything, []int64{3, 4}).Return([]database.Model{
		{ID: 13, RepositoryID: 3, Repository: &database.Repository{}},
		{ID: 14, RepositoryID: 4, Repository: &database.Repository{}},
	}, nil)
	mc.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(mock.Anything, []int64{3, 4}).Return(nil, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.Len(t, resp.Data, 2)
	// The lower bound is the page offset plus the trimmed page size.
	require.Equal(t, 4, resp.TotalConfirmed)
	require.False(t, resp.TotalExact)
	require.True(t, resp.HasMore)
	require.False(t, resp.CandidatesQueried)
}

func TestModelComponent_ListLocalModelFilter_TrimsExtraRepoBeforeLoadingModels(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Per = 2

	mc.mocks.components.repo.EXPECT().PublicToUserPage(mock.Anything, types.ModelRepo, "tester",
		mock.MatchedBy(func(f *types.RepoFilter) bool { return f != nil && f.SkipCount }), 2, 1).
		Return([]*database.Repository{
			{ID: 1, Name: "r1", DefaultBranch: "main"},
			{ID: 2, Name: "r2", DefaultBranch: "main"},
			{ID: 3, Name: "r3", DefaultBranch: "main"},
		}, &types.RepoPageMeta{Total: 2, HasMore: true}, nil)
	// Repo 2 has no model row, so the extra repo 3 must not be loaded to fill
	// the page; the page keeps only the repos it asked for.
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(mock.Anything, []int64{1, 2}).Return([]database.Model{
		{ID: 11, RepositoryID: 1, Repository: &database.Repository{}},
	}, nil)
	mc.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(mock.Anything, []int64{1, 2}).Return(nil, nil)
	mc.mocks.components.repo.EXPECT().LocalModelFilterCandidates(mock.Anything, "tester", mock.Anything, []string(nil)).
		Return(&types.LocalModelFilterCandidateResult{}, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.Len(t, resp.Data, 1)
	require.Equal(t, int64(1), resp.Data[0].RepositoryID)
	require.Equal(t, 2, resp.TotalConfirmed)
	require.False(t, resp.TotalExact)
	require.True(t, resp.HasMore)
	require.True(t, resp.CandidatesQueried)
}

func TestModelComponent_ListLocalModelFilter_OutOfRangePageCountsExactly(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Per = 2
	req.Page = 4

	mc.mocks.components.repo.EXPECT().PublicToUserPage(mock.Anything, types.ModelRepo, "tester",
		mock.MatchedBy(func(f *types.RepoFilter) bool { return f != nil && f.SkipCount }), 2, 4).
		Return([]*database.Repository{}, &types.RepoPageMeta{Total: 5, TotalExact: true}, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(mock.Anything, []int64(nil)).Return(nil, nil)
	mc.mocks.components.repo.EXPECT().LocalModelFilterCandidates(mock.Anything, "tester", mock.Anything, []string(nil)).
		Return(&types.LocalModelFilterCandidateResult{}, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.Empty(t, resp.Data)
	// The store counts the empty page within the same query, so the total is
	// exact instead of the page offset.
	require.Equal(t, 5, resp.TotalConfirmed)
	require.True(t, resp.TotalExact)
	require.False(t, resp.HasMore)
	require.True(t, resp.CandidatesQueried)
}

func TestModelComponent_ListLocalModelFilter_OutOfRangePageCountTimeout(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Per = 2
	req.Page = 4

	// The store's empty-page COUNT shares the data deadline, so its timeout
	// surfaces as a deadline error from the page query.
	mc.mocks.components.repo.EXPECT().PublicToUserPage(mock.Anything, types.ModelRepo, "tester",
		mock.MatchedBy(func(f *types.RepoFilter) bool { return f != nil && f.SkipCount }), 2, 4).
		Return(nil, nil, context.DeadlineExceeded)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.True(t, resp.QueryTimeout)
	require.False(t, resp.PageLimitExceeded)
	require.False(t, resp.TotalExact)
	require.False(t, resp.HasMore)
	require.Empty(t, resp.Data)
}

func TestModelComponent_ListLocalModelFilter_FullPageWithoutMoreStops(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Per = 2

	mc.mocks.components.repo.EXPECT().PublicToUserPage(mock.Anything, types.ModelRepo, "tester",
		mock.MatchedBy(func(f *types.RepoFilter) bool { return f != nil && f.SkipCount }), 2, 1).
		Return([]*database.Repository{
			{ID: 1, Name: "r1", DefaultBranch: "main"},
			{ID: 2, Name: "r2", DefaultBranch: "main"},
		}, &types.RepoPageMeta{Total: 2}, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(mock.Anything, []int64{1, 2}).Return([]database.Model{
		{ID: 11, RepositoryID: 1, Repository: &database.Repository{}},
		{ID: 12, RepositoryID: 2, Repository: &database.Repository{}},
	}, nil)
	mc.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDs(mock.Anything, []int64{1, 2}).Return(nil, nil)
	mc.mocks.components.repo.EXPECT().LocalModelFilterCandidates(mock.Anything, "tester", mock.Anything, []string(nil)).
		Return(&types.LocalModelFilterCandidateResult{}, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.Len(t, resp.Data, 2)
	require.Equal(t, 2, resp.TotalConfirmed)
	require.False(t, resp.TotalExact)
	require.False(t, resp.HasMore)
	require.True(t, resp.CandidatesQueried)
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

	mc.mocks.components.repo.EXPECT().PublicToUserPage(mock.Anything, types.ModelRepo, "tester", mock.Anything, 2, 1).
		Return(nil, &types.RepoPageMeta{}, nil)
	mc.mocks.stores.ModelMock().EXPECT().ByRepoIDs(mock.Anything, mock.Anything).Return(nil, nil)
	mc.mocks.components.repo.EXPECT().LocalModelFilterCandidates(mock.Anything, "tester", mock.Anything, []string(nil)).
		Return(&types.LocalModelFilterCandidateResult{}, nil)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.NotNil(t, resp.Data)
	require.Empty(t, resp.Data)
}

func TestLocalModelFilterPageParams_MaxOffsetBoundary(t *testing.T) {
	cases := []struct {
		name         string
		per          int
		page         int
		wantPer      int
		wantPage     int
		wantOffset   int
		wantExceeded bool
	}{
		{"defaults", 0, 0, types.LocalModelFilterDefaultPer, 1, 0, false},
		{"at max offset", 10, 201, 10, 201, 2000, false},
		{"past max offset", 10, 202, 10, 202, 2010, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			per, page, offset, exceeded := localModelFilterPageParams(&types.LocalModelFilterRequest{Per: tc.per, Page: tc.page})
			require.Equal(t, tc.wantPer, per)
			require.Equal(t, tc.wantPage, page)
			require.Equal(t, tc.wantOffset, offset)
			require.Equal(t, tc.wantExceeded, exceeded)
		})
	}
}

func TestModelComponent_ListLocalModelFilter_PageLimitExceededCountTimeout(t *testing.T) {
	ctx := context.TODO()
	mc := initializeTestModelComponent(ctx, t)
	req := localModelFilterTestRequest()
	req.Page = 50
	req.Per = 50

	mc.mocks.components.repo.EXPECT().PublicToUser(mock.Anything, types.ModelRepo, "tester",
		mock.MatchedBy(func(f *types.RepoFilter) bool { return f != nil && !f.SkipCount }), 1, 1).
		Return(nil, 0, context.DeadlineExceeded)

	resp, err := mc.ListLocalModelFilter(ctx, req, "tester")
	require.NoError(t, err)
	require.True(t, resp.PageLimitExceeded)
	require.True(t, resp.QueryTimeout)
	require.False(t, resp.TotalExact)
	require.False(t, resp.HasMore)
	require.Empty(t, resp.Data)
}
