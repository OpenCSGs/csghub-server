package component

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

const (
	localModelFilterDataTimeout        = 2 * time.Second
	localModelFilterCandidateTimeout   = 1200 * time.Millisecond
	localModelFilterEnrichTimeout      = 1 * time.Second
	localModelFilterCacheTTL           = 60 * time.Second
	localModelFilterCacheMaxEntries    = 5000
	localModelFilterCacheMaxBytes      = 64 << 20
	localModelFilterCacheMaxEntryBytes = 200 << 10
)

// localModelFilterPageResult is the data-page half of a response: the confirmed
// models plus the state needed to decide whether candidates must be fetched.
type localModelFilterPageResult struct {
	models            []*types.Model
	total             int
	totalExact        bool
	dataHasMore       bool
	queryTimeout      bool
	pageLimitExceeded bool
}

// ListLocalModelFilter returns the confirmed-runnable page plus the candidate set
// that the client still has to check locally.
func (c *modelComponentImpl) ListLocalModelFilter(ctx context.Context, req *types.LocalModelFilterRequest, currentUser string) (*types.LocalModelFilterResponse, error) {
	criteria := buildLocalModelFilterCriteria(req)
	filter := buildLocalModelFilterRepoFilter(req, criteria, currentUser)
	per, page, offset, pageLimitExceeded := localModelFilterPageParams(req)

	resp := &types.LocalModelFilterResponse{
		Data:       []*types.Model{},
		LocalCheck: []types.LocalModelFilterCandidate{},
		Applied:    localModelFilterApplied(criteria, req),
	}

	cacheable := currentUser == "" && len(req.ExcludePaths) == 0
	cacheKey := ""
	if cacheable {
		cacheKey = localModelFilterCacheKey(req, filter)
		if cached := localModelFilterCache.get(cacheKey); cached != nil {
			return cached, nil
		}
	}

	pageResult, err := c.loadLocalModelFilterPage(ctx, filter, currentUser, per, page, offset, pageLimitExceeded)
	if err != nil {
		return nil, err
	}
	if !applyLocalModelFilterPage(resp, pageResult) {
		return resp, nil
	}
	resp.TotalExact = pageResult.totalExact

	if localModelFilterNeedsCandidates(len(resp.Data), per, pageResult.dataHasMore) {
		if err := c.loadLocalModelFilterCandidates(ctx, resp, filter, currentUser, req.ExcludePaths); err != nil {
			return nil, err
		}
	}
	localModelFilterFinalizeResponse(resp, pageResult.dataHasMore)

	if cacheable && localModelFilterResponseCacheable(resp) {
		localModelFilterCache.set(cacheKey, resp)
	}
	return resp, nil
}

func localModelFilterPageParams(req *types.LocalModelFilterRequest) (per, page, offset int, pageLimitExceeded bool) {
	per = req.Per
	if per <= 0 {
		per = types.LocalModelFilterDefaultPer
	}
	page = req.Page
	if page <= 0 {
		page = 1
	}
	offset = (page - 1) * per
	return per, page, offset, offset > types.LocalModelFilterMaxOffset
}

func buildLocalModelFilterRepoFilter(req *types.LocalModelFilterRequest, criteria *types.LocalModelFilterCriteria, currentUser string) *types.RepoFilter {
	sortName := req.Filters.Sort
	if sortName == "" {
		sortName = types.LocalModelFilterDefaultSort
	}
	search := strings.TrimSpace(req.Filters.Search)
	return &types.RepoFilter{
		Tags:             req.Filters.Tags,
		Sort:             sortName,
		Search:           search,
		Username:         currentUser,
		ModelParamsMin:   req.Filters.ModelParamsMin,
		ModelParamsMax:   req.Filters.ModelParamsMax,
		LocalModelFilter: criteria,
		// The data page only needs has_more, so skip COUNT and let the store
		// fetch one extra row. The search path keeps its existing exact-count
		// behavior.
		SkipCount: search == "",
	}
}

// loadLocalModelFilterPage runs the data-page query. A deadline hit is reported
// on the result instead of as an error because the endpoint still renders an
// empty page with query_timeout set.
func (c *modelComponentImpl) loadLocalModelFilterPage(ctx context.Context, filter *types.RepoFilter, currentUser string, per, page, offset int, pageLimitExceeded bool) (*localModelFilterPageResult, error) {
	result := &localModelFilterPageResult{
		models:            []*types.Model{},
		pageLimitExceeded: pageLimitExceeded,
	}
	if pageLimitExceeded {
		// This branch only reports the exact total, so keep COUNT even when the
		// data page asked to skip it.
		total, timedOut, err := c.countLocalModelFilterTotal(ctx, filter, currentUser)
		if err != nil {
			return nil, err
		}
		if timedOut {
			result.queryTimeout = true
			return result, nil
		}
		setLocalModelFilterExactTotal(result, filter, total)
		return result, nil
	}

	dataCtx, cancel := context.WithTimeout(ctx, localModelFilterDataTimeout)
	repoPage, err := c.indexReposAndModels(dataCtx, filter, per, page, false)
	cancel()
	if err != nil {
		if localModelFilterDeadlineHit(ctx, err) {
			result.queryTimeout = true
			return result, nil
		}
		return nil, err
	}
	if filter.SkipCount {
		// The store reported has_more and whether the total is exact; it trimmed
		// the extra row before loading models, so the page already matches.
		result.dataHasMore = repoPage.hasMore
		result.total = repoPage.total
		result.totalExact = repoPage.totalExact
	} else {
		setLocalModelFilterExactTotal(result, filter, repoPage.total)
		result.dataHasMore = offset+len(repoPage.models) < repoPage.total
	}
	if err := c.fillLocalModelFilterRepoSize(ctx, repoPage.repos, repoPage.models); err != nil {
		slog.WarnContext(ctx, "failed to fill local model filter repo size", "error", err)
	}
	models := repoPage.models
	if models == nil {
		// The response contract is `data: []`, and a nil slice serialises as
		// null.
		models = []*types.Model{}
	}
	result.models = models
	return result, nil
}

// setLocalModelFilterExactTotal records a COUNT-derived total. Search totals
// stay non-exact to preserve the endpoint's existing contract.
func setLocalModelFilterExactTotal(result *localModelFilterPageResult, filter *types.RepoFilter, total int) {
	result.total = total
	result.totalExact = filter.Search == ""
}

// applyLocalModelFilterPage copies the page onto the response. It returns false
// when the query timed out, which ends the response early: no candidates are
// fetched and nothing is cached.
func applyLocalModelFilterPage(resp *types.LocalModelFilterResponse, page *localModelFilterPageResult) bool {
	resp.PageLimitExceeded = page.pageLimitExceeded
	if page.queryTimeout {
		resp.QueryTimeout = true
		resp.TotalExact = false
		resp.HasMore = false
		return false
	}
	resp.Data = page.models
	resp.TotalConfirmed = page.total
	return true
}

// countLocalModelFilterTotal runs the exact COUNT path for the branches that
// must report a real total instead of the page-derived lower bound.
func (c *modelComponentImpl) countLocalModelFilterTotal(ctx context.Context, filter *types.RepoFilter, currentUser string) (int, bool, error) {
	countFilter := *filter
	countFilter.SkipCount = false
	countCtx, cancel := context.WithTimeout(ctx, localModelFilterDataTimeout)
	defer cancel()
	_, total, err := c.repoComponent.PublicToUser(countCtx, types.ModelRepo, currentUser, &countFilter, 1, 1)
	if err != nil {
		if localModelFilterDeadlineHit(ctx, err) {
			return 0, true, nil
		}
		return 0, false, err
	}
	return total, false, nil
}

// localModelFilterNeedsCandidates skips the candidate query only when the data
// page is already full and the data source has more rows.
func localModelFilterNeedsCandidates(dataLen, per int, dataHasMore bool) bool {
	return !(dataLen == per && dataHasMore)
}

// loadLocalModelFilterCandidates fills resp.LocalCheck. Candidate query and
// hydration get separate deadlines so a slow hydration cannot spend the
// candidate budget twice.
func (c *modelComponentImpl) loadLocalModelFilterCandidates(ctx context.Context, resp *types.LocalModelFilterResponse, filter *types.RepoFilter, currentUser string, excludePaths []string) error {
	candCtx, cancel := context.WithTimeout(ctx, localModelFilterCandidateTimeout)
	result, err := c.repoComponent.LocalModelFilterCandidates(candCtx, currentUser, filter, excludePaths)
	cancel()
	if err != nil {
		if localModelFilterDeadlineHit(ctx, err) {
			resp.LocalCheckTimeout = true
			return nil
		}
		return err
	}
	if result.TimedOut {
		resp.LocalCheckTimeout = true
		return nil
	}

	resp.CandidatesQueried = true
	resp.LocalCheckTruncated = result.Truncated
	enrichCtx, cancelEnrich := context.WithTimeout(ctx, localModelFilterEnrichTimeout)
	items, buildErr := c.buildLocalModelFilterCandidates(enrichCtx, result.Candidates)
	enrichTimedOut := localModelFilterDeadlineHit(enrichCtx, buildErr)
	cancelEnrich()
	if buildErr != nil {
		if enrichTimedOut {
			resp.LocalCheck = []types.LocalModelFilterCandidate{}
			resp.LocalCheckTruncated = true
			return nil
		}
		return buildErr
	}
	resp.LocalCheck = items
	return nil
}

func localModelFilterFinalizeResponse(resp *types.LocalModelFilterResponse, dataHasMore bool) {
	resp.LocalCheckExhausted = resp.CandidatesQueried && !resp.LocalCheckTruncated
	resp.HasMore = dataHasMore || (resp.CandidatesQueried && !resp.LocalCheckExhausted)
}

func localModelFilterResponseCacheable(resp *types.LocalModelFilterResponse) bool {
	return !resp.QueryTimeout && !resp.LocalCheckTimeout && !resp.LocalCheckTruncated
}

func localModelFilterDeadlineHit(ctx context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)
}

func buildLocalModelFilterCriteria(req *types.LocalModelFilterRequest) *types.LocalModelFilterCriteria {
	caps := req.Capabilities
	convertEnabled := true
	if caps.Convert.Enabled != nil {
		convertEnabled = *caps.Convert.Enabled
	}
	diskMultiplier := caps.Convert.DiskMultiplier
	if diskMultiplier < 1 {
		diskMultiplier = types.LocalModelFilterDefaultDiskMultiplier
	}
	if !convertEnabled {
		diskMultiplier = 1
	}
	allowEmptyImageClass := true
	if caps.AllowEmptyImageClass != nil {
		allowEmptyImageClass = *caps.AllowEmptyImageClass
	}

	criteria := &types.LocalModelFilterCriteria{
		ClusterSkipHardware:             req.ClusterSkipHardware,
		HardwareApplied:                 !req.ClusterSkipHardware,
		DiskMultiplier:                  diskMultiplier,
		Formats:                         caps.Formats,
		NativeFormats:                   caps.NativeFormats,
		Tasks:                           caps.Tasks,
		ConvertEnabled:                  convertEnabled,
		ConvertArchitectures:            caps.Convert.Architectures,
		TaskAliases:                     caps.TaskAliases,
		ImagePipelineSubstrings:         caps.ImagePipelineSubstrings,
		ImageClassFallbackSubstrings:    caps.ImageClassFallbackSubstrings,
		ImageUnsupportedClassSubstrings: caps.ImageUnsupportedClassSubstrings,
		ASRNameFamilies:                 caps.ASRNameFamilies,
		ASRArchSubstrings:               caps.ASRArchSubstrings,
		TTSNameFamilies:                 caps.TTSNameFamilies,
		TTSNameTokens:                   caps.TTSNameTokens,
		TTSTaskArchSubstrings:           caps.TTSTaskArchSubstrings,
		TTSBackendArchSubstrings:        caps.TTSBackendArchSubstrings,
		TTSBackendNameSubstrings:        caps.TTSBackendNameSubstrings,
		DiffusionGGUFArchitectures:      caps.DiffusionGGUFArchitectures,
		AllowEmptyImageClass:            allowEmptyImageClass,
		UnsupportedFormatTags:           caps.UnsupportedFormatTags,
		UnsupportedRuntimeTags:          caps.UnsupportedRuntimeTags,
		QuantSubstrings:                 caps.QuantSubstrings,
		QuantTokens:                     caps.QuantTokens,
		GGUFNonTextKeywords:             caps.GGUFNonTextKeywords,
		ModelParamsMin:                  req.Filters.ModelParamsMin,
		ModelParamsMax:                  req.Filters.ModelParamsMax,
		BoostOrgs:                       req.Boost.Orgs,
	}

	if !req.ClusterSkipHardware {
		criteria.DiskFreeBytes = req.Hardware.FreeDiskBytes
		maxMemory := req.Hardware.RAMBytes
		for _, gpu := range req.Hardware.GPUs {
			if !gpu.SharedMemory {
				maxMemory += gpu.VRAMBytes
			}
		}
		criteria.MaxMemoryBytes = maxMemory
		if req.Hardware.FreeDiskBytes > 0 {
			criteria.MaxDownloadBytes = req.Hardware.FreeDiskBytes / int64(diskMultiplier)
		}
		if maxMemory > 0 {
			criteria.ParamsCap = float64(maxMemory) / types.LocalModelFilterParamsBytesPerBillion
		}
	}
	return criteria
}

func localModelFilterApplied(criteria *types.LocalModelFilterCriteria, req *types.LocalModelFilterRequest) types.LocalModelFilterApplied {
	applied := types.LocalModelFilterApplied{
		DiskFreeBytes:    criteria.DiskFreeBytes,
		MaxDownloadBytes: criteria.MaxDownloadBytes,
		DiskMultiplier:   criteria.DiskMultiplier,
		MaxMemoryBytes:   criteria.MaxMemoryBytes,
		ParamsCap:        criteria.ParamsCap,
		HardwareApplied:  criteria.HardwareApplied,
	}
	switch {
	case criteria.ParamsCap > 0 && req.Filters.ModelParamsMax != nil:
		applied.ParamsMaxEffective = minFloat(criteria.ParamsCap, *req.Filters.ModelParamsMax)
	case criteria.ParamsCap > 0:
		applied.ParamsMaxEffective = criteria.ParamsCap
	case req.Filters.ModelParamsMax != nil:
		applied.ParamsMaxEffective = *req.Filters.ModelParamsMax
	}
	return applied
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func (c *modelComponentImpl) fillLocalModelFilterRepoSize(ctx context.Context, repos []*database.Repository, models []*types.Model) error {
	if len(repos) == 0 || len(models) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(repos))
	branchByRepo := make(map[int64]string, len(repos))
	for _, repo := range repos {
		ids = append(ids, repo.ID)
		branchByRepo[repo.ID] = repo.DefaultBranch
	}
	statsCtx, cancelStats := context.WithTimeout(ctx, localModelFilterEnrichTimeout)
	defer cancelStats()
	stats, err := c.repositoryStatisticsStore.FindByRepositoryIDs(statsCtx, ids)
	if err != nil {
		return err
	}
	sizeByRepo := make(map[int64]int64, len(stats))
	for _, stat := range stats {
		if stat.Branch == branchByRepo[stat.RepositoryID] {
			sizeByRepo[stat.RepositoryID] = stat.TotalSize
		}
	}
	for _, model := range models {
		model.RepoSize = sizeByRepo[model.RepositoryID]
	}
	return nil
}

func (c *modelComponentImpl) buildLocalModelFilterCandidates(ctx context.Context, repos []types.LocalModelFilterCandidateRepo) ([]types.LocalModelFilterCandidate, error) {
	if len(repos) == 0 {
		return []types.LocalModelFilterCandidate{}, nil
	}
	ids := make([]int64, 0, len(repos))
	branchByRepo := make(map[int64]string, len(repos))
	for _, repo := range repos {
		ids = append(ids, repo.ID)
		branchByRepo[repo.ID] = repo.DefaultBranch
	}

	models, err := c.modelStore.ByRepoIDsBasic(ctx, ids)
	if err != nil {
		return nil, err
	}
	modelIDByRepo := make(map[int64]int64, len(models))
	for _, model := range models {
		modelIDByRepo[model.RepositoryID] = model.ID
	}

	metadatas, err := c.metadataStore.FindByRepoIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	metadataByRepo := make(map[int64]*database.Metadata, len(metadatas))
	for i := range metadatas {
		metadataByRepo[metadatas[i].RepositoryID] = &metadatas[i]
	}

	tagsByRepo, err := c.tagStore.ByRepoIDs(ctx, ids)
	if err != nil {
		return nil, err
	}

	sizes, err := c.repositoryStatisticsStore.FindByRepositoryIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	sizeByRepo := make(map[int64]int64, len(sizes))
	for _, stat := range sizes {
		if stat.Branch == branchByRepo[stat.RepositoryID] {
			sizeByRepo[stat.RepositoryID] = stat.TotalSize
		}
	}

	items := make([]types.LocalModelFilterCandidate, 0, len(repos))
	for _, repo := range repos {
		item := types.LocalModelFilterCandidate{
			Reason: repo.Reason,
			Model: &types.LocalModelFilterCandidateModel{
				ID:           modelIDByRepo[repo.ID],
				Name:         repo.Name,
				Nickname:     repo.Nickname,
				Description:  truncateRunes(repo.Description, types.LocalModelFilterCandidateDescriptionRunes),
				Path:         repo.Path,
				RepositoryID: repo.ID,
				Repository: types.LocalModelFilterCandidateRepository{
					ID:            repo.ID,
					Path:          repo.Path,
					Name:          repo.Name,
					Nickname:      repo.Nickname,
					DefaultBranch: repo.DefaultBranch,
					Source:        repo.Source,
					Private:       repo.Private,
					License:       repo.License,
					Downloads:     repo.Downloads,
					Likes:         repo.Likes,
					UpdatedAt:     repo.UpdatedAt,
					CreatedAt:     repo.CreatedAt,
				},
				DefaultBranch: repo.DefaultBranch,
				Source:        repo.Source,
				Tags:          localModelFilterTags(tagsByRepo[repo.ID]),
				License:       repo.License,
				Private:       repo.Private,
				RepoSize:      sizeByRepo[repo.ID],
				Downloads:     repo.Downloads,
				Likes:         repo.Likes,
				UpdatedAt:     repo.UpdatedAt,
				CreatedAt:     repo.CreatedAt,
				LibraryName:   localModelFilterLibraryName(tagsByRepo[repo.ID]),
			},
		}
		if md, ok := metadataByRepo[repo.ID]; ok {
			valid := md.ModelParamsValid
			item.Model.Metadata = &types.LocalModelFilterCandidateMetadata{
				Architecture:     md.Architecture,
				ClassName:        md.ClassName,
				ModelParams:      md.ModelParams,
				ModelParamsValid: &valid,
			}
		}
		items = append(items, item)
	}
	return items, nil
}

func localModelFilterTags(tags []database.Tag) []types.RepoTag {
	if len(tags) == 0 {
		return nil
	}
	out := make([]types.RepoTag, 0, len(tags))
	for _, tag := range tags {
		out = append(out, types.RepoTag{
			Name:     tag.Name,
			Category: tag.Category,
			Group:    tag.Group,
			BuiltIn:  tag.BuiltIn,
			// Match the list mapping: the localized label comes from I18nKey.
			ShowName:  tag.I18nKey,
			I18nKey:   tag.I18nKey,
			CreatedAt: tag.CreatedAt,
			UpdatedAt: tag.UpdatedAt,
		})
	}
	return out
}

// localModelFilterLibraryName mirrors the detail page: only the runtime_framework
// mlx tag becomes library_name.
func localModelFilterLibraryName(tags []database.Tag) string {
	for _, tag := range tags {
		if tag.Category == "runtime_framework" && tag.Name == "mlx" {
			return "mlx"
		}
	}
	return ""
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit])
}

type localModelFilterCacheEntry struct {
	expires time.Time
	size    int
	resp    *types.LocalModelFilterResponse
}

type localModelFilterResponseCache struct {
	mu      sync.Mutex
	entries map[string]*localModelFilterCacheEntry
	bytes   int
}

var localModelFilterCache = &localModelFilterResponseCache{entries: make(map[string]*localModelFilterCacheEntry)}

func (c *localModelFilterResponseCache) get(key string) *types.LocalModelFilterResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil
	}
	if time.Now().After(entry.expires) {
		delete(c.entries, key)
		c.bytes -= entry.size
		return nil
	}
	return entry.resp
}

func (c *localModelFilterResponseCache) set(key string, resp *types.LocalModelFilterResponse) {
	if key == "" || resp == nil {
		return
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return
	}
	size := len(raw)
	if size > localModelFilterCacheMaxEntryBytes {
		return
	}
	// Store a decoded copy instead of the caller's pointer: the caller keeps the
	// original response and a later mutation must not rewrite the cached entry.
	stored := &types.LocalModelFilterResponse{}
	if err := json.Unmarshal(raw, stored); err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[key]; ok {
		c.bytes -= old.size
	}
	c.entries[key] = &localModelFilterCacheEntry{
		expires: time.Now().Add(localModelFilterCacheTTL),
		size:    size,
		resp:    stored,
	}
	c.bytes += size
	c.evictLocked()
}

func (c *localModelFilterResponseCache) evictLocked() {
	if len(c.entries) <= localModelFilterCacheMaxEntries && c.bytes <= localModelFilterCacheMaxBytes {
		return
	}
	now := time.Now()
	for key, entry := range c.entries {
		if now.After(entry.expires) {
			delete(c.entries, key)
			c.bytes -= entry.size
		}
	}
	for key, entry := range c.entries {
		if len(c.entries) <= localModelFilterCacheMaxEntries && c.bytes <= localModelFilterCacheMaxBytes {
			return
		}
		delete(c.entries, key)
		c.bytes -= entry.size
	}
}

// localModelFilterCacheHardware is the part of the hardware request that changes
// the verdict. OS and CPU architecture are deliberately excluded: they do not
// affect the rules and would only fragment the cache.
type localModelFilterCacheHardware struct {
	FreeDiskBytes int64
	RAMBytes      int64
	GPUs          []types.LocalModelFilterGPU
}

func newLocalModelFilterCacheHardware(h types.LocalModelFilterHardware) localModelFilterCacheHardware {
	gpus := append([]types.LocalModelFilterGPU(nil), h.GPUs...)
	sort.Slice(gpus, func(i, j int) bool {
		if gpus[i].Vendor != gpus[j].Vendor {
			return gpus[i].Vendor < gpus[j].Vendor
		}
		if gpus[i].VRAMBytes != gpus[j].VRAMBytes {
			return gpus[i].VRAMBytes < gpus[j].VRAMBytes
		}
		return !gpus[i].SharedMemory && gpus[j].SharedMemory
	})
	return localModelFilterCacheHardware{
		FreeDiskBytes: h.FreeDiskBytes,
		RAMBytes:      h.RAMBytes,
		GPUs:          gpus,
	}
}

func localModelFilterCacheKey(req *types.LocalModelFilterRequest, filter *types.RepoFilter) string {
	payload := struct {
		Filters      types.LocalModelFilterOptions
		Capabilities types.LocalModelFilterCapabilities
		Hardware     localModelFilterCacheHardware
		Boost        types.LocalModelFilterBoost
		Cluster      bool
		Page         int
		Per          int
	}{
		Filters:      normalizeLocalModelFilterOptions(filter, req.Filters),
		Capabilities: req.Capabilities,
		Hardware:     newLocalModelFilterCacheHardware(req.Hardware),
		Boost:        req.Boost,
		Cluster:      req.ClusterSkipHardware,
		Page:         req.Page,
		Per:          req.Per,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func normalizeLocalModelFilterOptions(filter *types.RepoFilter, filters types.LocalModelFilterOptions) types.LocalModelFilterOptions {
	out := filters
	out.Search = filter.Search
	out.Sort = filter.Sort
	out.Tags = append([]types.TagReq(nil), filters.Tags...)
	sort.Slice(out.Tags, func(i, j int) bool {
		if out.Tags[i].Category != out.Tags[j].Category {
			return out.Tags[i].Category < out.Tags[j].Category
		}
		if out.Tags[i].Name != out.Tags[j].Name {
			return out.Tags[i].Name < out.Tags[j].Name
		}
		return out.Tags[i].Group < out.Tags[j].Group
	})
	return out
}
