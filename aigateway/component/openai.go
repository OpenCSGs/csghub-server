package component

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"opencsg.com/csghub-server/aigateway/component/router"
	"opencsg.com/csghub-server/aigateway/component/upstream"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/event"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	commontypes "opencsg.com/csghub-server/common/types"
)

var apiKeyJSONFieldRegex = regexp.MustCompile(`"api_key"\s*:\s*"[^"]*"`)

type OpenAIComponent interface {
	GetAvailableModels(c context.Context, req *types.GetAvailableModelsReq) ([]types.Model, error)
	ListModels(c context.Context, req types.ListModelsReq) (types.ModelList, error)
	GetModelByID(c context.Context, req *types.GetModelByIDReq) (*types.Model, error)
	// AutoModelID returns the virtual model ID that selects automatic
	// routing, or "" when automatic routing is not configured.
	AutoModelID() string
	// ResolveAutoModel picks the concrete model that should serve one
	// turn requested against the virtual model.  The returned decision
	// always names a model: it may be one a real model of the caller's
	// already owns the virtual ID for, or the one a pinned conversation
	// is bound to, and the decision says which.
	ResolveAutoModel(c context.Context, req types.AutoRouteRequest) (*types.AutoRouteDecision, error)
	RecordUsageFromTokenUsage(c context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) error
	BuildUsageMeteringEvent(c context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) (*commontypes.MeteringEvent, error)
	CheckBalance(ctx context.Context, nsUUID string, model *types.Model) error
	// CheckCapacityAdmission evaluates per-upstream CapacityPolicy admission
	// for the router-owned candidate set carried in the request (initial
	// admission: selection + occupation, or waiting in the upstream's
	// admission reservation queue when capacity is exhausted and queueing is
	// configured). Returns nil when admission does not apply (no candidate
	// upstream has an enabled CapacityPolicy).
	CheckCapacityAdmission(ctx context.Context, req types.CapacityAdmissionRequest) *types.AdmissionDecision
	// AcquireCapacityAdmission pins a specific upstream and atomically
	// check+acquires its lease (fallback operation: no re-selection).
	AcquireCapacityAdmission(ctx context.Context, model *types.Model, upstreamID int64, estimatedTokens int64) *types.AdmissionDecision
	// FinalizeCapacityAdmission closes the lease lifecycle: releases the
	// lease and, when usage is non-nil, commits actual token usage to the
	// TPM window. Idempotent; safe to call from multiple paths.
	FinalizeCapacityAdmission(ctx context.Context, lease *types.AdmissionLease, usage *token.Usage)
	// FinalizeCanceledCapacityAdmission finalizes a lease whose CLIENT
	// aborted the attempt (HTTP 499 / context canceled): releases the lease
	// and also removes its RPM window entry, so the aborted attempt does not
	// rate-lock a legitimate client retry for the rest of the sliding
	// window.
	FinalizeCanceledCapacityAdmission(ctx context.Context, lease *types.AdmissionLease, usage *token.Usage)
	// EstimateAdmissionTokens returns the TPM pre-reservation estimate for
	// a prompt text.
	EstimateAdmissionTokens(promptText string) int64
	// SetCapacityAdmissionAvailabilitySource injects the live circuit-state
	// source used by the admission reservation queue to detect an upstream
	// that turned unavailable while a request waits (reroute signal).
	SetCapacityAdmissionAvailabilitySource(src types.UpstreamCircuitStateSource)
	// ShutdownCapacityAdmission stops controller-owned background
	// goroutines (queue wake subscription). Call once at service shutdown.
	ShutdownCapacityAdmission()
	// CanManageModel reports whether the caller or its namespace owns the deployment.
	CanManageModel(ctx context.Context, username, nsUUID string, model *types.Model) (bool, error)
}

type openaiComponentImpl struct {
	userStore       database.UserStore
	organStore      database.OrgStore
	deployStore     database.DeployTaskStore
	eventPub        *event.EventPublisher
	extllmStore     database.LLMConfigStore
	modelListCache  cache.RedisClient
	inferenceModels *inferenceModelCache
	extendOpenai
	modelIDBuilder         upstream.ModelIDBuilder
	capacityPolicyDefaults commontypes.CapacityPolicy
	quotaRateComponent     QuotaRateComponent
	autoRouter             AutoModelRouter
	edgeUsage              EdgeUsageRecorder
}

func (m *openaiComponentImpl) getModelIDBuilder() upstream.ModelIDBuilder {
	if m.modelIDBuilder == nil {
		return upstream.NewModelIDBuilder()
	}
	return m.modelIDBuilder
}

// callerOrDefault substitutes the anonymous identity for a nil caller, so
// catalogue reads fail closed (whitelist models hidden) instead of
// dereferencing nil or bypassing the whitelist filter.
func callerOrDefault(caller *commontypes.GatewayWhitelistCaller) *commontypes.GatewayWhitelistCaller {
	if caller == nil {
		return &commontypes.GatewayWhitelistCaller{}
	}
	return caller
}

// resolveNamespaceSelection validates the namespace a personal caller picked
// (the model-services switcher) and rewrites the caller for whitelist
// matching, so the store only ever sees a direct namespace-uuid equality:
//   - a user selection needs no lookup — the existing own-namespace matching
//     already covers it;
//   - an organization selection is resolved against the caller's memberships
//     (one user lookup plus one membership query, never per candidate row)
//     and becomes NamespaceUUID, matching the api-key identity shape;
//   - anything else, including a forged uuid or a non-member selection, fails
//     closed to public-only visibility.
//
// API-key and platform identities keep their fixed namespace and ignore the
// selection.
func (m *openaiComponentImpl) resolveNamespaceSelection(ctx context.Context, caller *commontypes.GatewayWhitelistCaller) *commontypes.GatewayWhitelistCaller {
	selectionType := strings.ToLower(strings.TrimSpace(caller.SelectedNamespaceType))
	selectionUUID := strings.TrimSpace(caller.SelectedNamespaceUUID)
	caller.SelectedNamespaceType = ""
	caller.SelectedNamespaceUUID = ""
	if caller.Bypass || caller.NamespaceUUID != "" || caller.UserUUID == "" {
		return caller
	}
	switch selectionType {
	case "", "user":
		return caller
	case "organization", "org":
		user, err := m.userStore.FindByUUID(ctx, caller.UserUUID)
		if err != nil {
			slog.WarnContext(ctx, "failed to resolve caller for namespace selection",
				slog.String("user_uuid", caller.UserUUID), slog.Any("error", err))
			caller.UserUUID = ""
			return caller
		}
		orgs, err := m.organStore.GetUserBelongOrgs(ctx, user.ID)
		if err != nil {
			slog.WarnContext(ctx, "failed to load caller organizations for namespace selection",
				slog.String("user_uuid", caller.UserUUID), slog.Any("error", err))
			caller.UserUUID = ""
			return caller
		}
		for _, org := range orgs {
			if org.Namespace != nil && org.Namespace.UUID == selectionUUID {
				caller.NamespaceUUID = selectionUUID
				return caller
			}
		}
		// Not a member of the selected organization (or unknown uuid).
		caller.UserUUID = ""
		return caller
	default:
		caller.UserUUID = ""
		return caller
	}
}

// GetAvailableModels returns all enabled models from the llm_config table.
// Both internal (csghub deploy) and external models are served uniformly from
// llm_config, which loads its upstreams as a relation. Visibility filtering
// is applied per-model: internal non-serverless models are only visible to the
// deploy owner; serverless and external models are visible to all users.
func (m *openaiComponentImpl) GetAvailableModels(c context.Context, req *types.GetAvailableModelsReq) ([]types.Model, error) {
	req.Caller = callerOrDefault(req.Caller)
	models, err := m.getModelsFromLLMConfig(c, req)
	if err != nil {
		return nil, err
	}
	return m.enrichAndPreferModels(c, req.Caller.NsUUID, models)
}

// visibleModels returns the model catalogue the caller may see. A non-empty
// API key model scope REPLACES the tenant's full model list as the candidate
// set: only the scoped IDs are fetched from the catalogue and run through the
// same conversion, visibility and enrichment rules, so the rest of the
// catalogue is never read. An empty scope keeps the full-list behaviour.
func (m *openaiComponentImpl) visibleModels(c context.Context, caller *commontypes.GatewayWhitelistCaller, scope []string) ([]types.Model, error) {
	if len(scope) == 0 {
		return m.GetAvailableModels(c, &types.GetAvailableModelsReq{Caller: caller})
	}
	models, err := m.scopedModels(c, caller, scope)
	if err != nil {
		return nil, err
	}
	return m.enrichAndPreferModels(c, caller.NsUUID, models)
}

// scopedModels resolves exactly the model IDs an API key's scope names. A
// scope entry that does not exist, is disabled, or is not visible to the
// caller simply drops out — a scoped key cannot name it anywhere else
// either. Duplicate scope entries are fetched once.
func (m *openaiComponentImpl) scopedModels(c context.Context, caller *commontypes.GatewayWhitelistCaller, scope []string) ([]types.Model, error) {
	models := make([]types.Model, 0, len(scope))
	seen := make(map[string]struct{}, len(scope))
	for _, modelID := range scope {
		if _, dup := seen[modelID]; dup {
			continue
		}
		seen[modelID] = struct{}{}
		cfg, err := m.extllmStore.GetByModelNameForCaller(c, modelID, caller)
		if err != nil {
			return nil, fmt.Errorf("failed to get llm config by model name %q: %w", modelID, err)
		}
		if cfg == nil || !cfg.Enabled {
			continue
		}
		if model, ok := m.llmConfigToModel(c, cfg, caller.NsUUID); ok {
			models = append(models, model)
		}
	}
	return models, nil
}

// enrichAndPreferModels applies price enrichment and the caller's user
// preference ordering to a converted model list. It is the shared tail of
// the full-catalogue and the scoped fetch paths, so both produce the same
// shape of result.
func (m *openaiComponentImpl) enrichAndPreferModels(c context.Context, nsUUID string, models []types.Model) ([]types.Model, error) {
	// Soft-fail on price read errors: the full-catalogue and single-model
	// paths keep the previous behaviour of returning the models flagged as
	// unconfigured (only the unscoped listing fails hard).
	models, priceErr := m.enrichModelsWithPrice(c, models)
	if priceErr != nil {
		slog.WarnContext(c, "failed to enrich models with prices", slog.Any("error", priceErr))
	}

	if strings.TrimSpace(nsUUID) != "" {
		req := &types.UserPreferenceRequest{
			UserUUID: nsUUID,
			Models:   models,
			Scenario: types.AgenticHubApp,
		}
		var prefErr error
		models, prefErr = m.userPreference(c, req)
		if prefErr != nil {
			slog.Warn("failed to apply user preference", "error", prefErr)
		}
	}

	return models, nil
}

func (m *openaiComponentImpl) ListModels(c context.Context, req types.ListModelsReq) (types.ModelList, error) {
	c, cancel := context.WithTimeout(c, types.LookupTimeout)
	defer cancel()

	// A non-empty API key model scope already narrows the fetch itself to a
	// handful of point lookups; only the unscoped catalogue listing needs the
	// SQL-pushdown path.
	caller := callerOrDefault(req.Caller)
	caller = m.resolveNamespaceSelection(c, caller)
	// The whitelist badge is filled only by the model-services path
	// (listCatalogueModels with has_associated_model=true); the shared model
	// conversion never carries it, so every other listing and detail path is
	// safe by construction.
	if len(req.ModelScope) > 0 {
		return m.listScopedModels(c, caller, req)
	}
	return m.listCatalogueModels(c, caller, req)
}

// listScopedModels serves a scoped listing from the caller's visible scoped
// models. The scope filter in filterAndPaginateModels then only has to drop
// the injected virtual auto model when the scope does not name it.
func (m *openaiComponentImpl) listScopedModels(c context.Context, caller *commontypes.GatewayWhitelistCaller, req types.ListModelsReq) (types.ModelList, error) {
	models, err := m.visibleModels(c, caller, req.ModelScope)
	if err != nil {
		return types.ModelList{}, err
	}
	// Whether a real model owns the virtual ID must not depend on how
	// healthy it is, or the listing and the request path would disagree
	// about what that ID means.  The check therefore runs against the
	// caller's full visible list, before unhealthy models are dropped.
	autos := m.autoModels(c)
	virtuals := make([]types.Model, 0, len(autos))
	for _, auto := range autos {
		if _, found := findModelByID(models, auto.ID); !found {
			virtuals = append(virtuals, auto)
		}
	}
	models = computeModelListAvailability(models)
	models = append(virtuals, models...)
	modelList := filterAndPaginateModels(models, req)
	return modelList, nil
}

// listCatalogueModels serves the unscoped listing straight from one SQL query
// (LLMConfigStore.ListGatewayModels): keyword/type/task/association filters,
// visibility, availability, the SaaS price-configured filter, pinned-first
// ordering, and the pagination window are all pushed down. Only the page rows
// are converted and price-enriched.
func (m *openaiComponentImpl) listCatalogueModels(c context.Context, caller *commontypes.GatewayWhitelistCaller, req types.ListModelsReq) (types.ModelList, error) {
	autos := m.autoModels(c)
	virtuals := make([]types.Model, 0, len(autos))
	for _, auto := range autos {
		if !m.realModelOwnsID(c, caller, auto.ID) && modelPassesListFilters(&auto, req) {
			virtuals = append(virtuals, auto)
		}
	}
	paginate := req.Per > 0 && req.Page > 0
	per, page := req.Per, req.Page
	if per > 100 {
		per = 100
	}
	limit, offset := -1, 0
	pageVirtuals := virtuals
	if paginate {
		start := (page - 1) * per
		vstart, vend := min(start, len(virtuals)), min(start+per, len(virtuals))
		pageVirtuals = virtuals[vstart:vend]
		limit, offset = per-len(pageVirtuals), max(0, start-len(virtuals))
	}

	query := &commontypes.GatewayModelListQuery{
		Keyword:                req.ModelID,
		LLMTypes:               req.LLMTypes,
		Task:                   req.Task,
		HasAssociatedModel:     req.HasAssociatedModel,
		CallerUUID:             caller.NsUUID,
		RequireConfiguredPrice: m.priceConfiguredFilterEnabled(),
		WhitelistCaller:        caller,
	}
	query.PinnedUserUUID = m.pinnedUserUUID(caller.NsUUID)
	// A preference-table failure degrades the listing to unpinned instead of
	// failing it on the pinned decoration.
	if query.PinnedUserUUID != "" && !m.pinnedOrderingAvailable(c, query.PinnedUserUUID) {
		query.PinnedUserUUID = ""
	}
	configs, realTotal, err := m.extllmStore.ListGatewayModels(c, limit, offset, query)
	if err != nil {
		return types.ModelList{}, err
	}

	if errors.Is(c.Err(), context.DeadlineExceeded) {
		return types.ModelList{}, context.DeadlineExceeded
	}

	models := make([]types.Model, 0, len(configs))
	// The whitelist badge rides only on the model-services query
	// (has_associated_model=true) — the only place the frontend renders it —
	// and only for whitelist-mode models: the column's "public" default stays
	// off the wire.
	modelServicesQuery := req.HasAssociatedModel != nil && *req.HasAssociatedModel
	for _, cfg := range configs {
		if model, ok := m.llmConfigToModel(c, cfg, caller.NsUUID); ok {
			if modelServicesQuery && cfg.AccessPolicy == commontypes.LLMAccessPolicyWhitelist {
				model.AccessPolicy = cfg.AccessPolicy
			}
			// The pinned flag comes from the same SQL statement that ordered
			// the page, so it always agrees with the pinned-first ordering.
			if cfg.IsPinned {
				model.IsPinned = new(bool)
				*model.IsPinned = true
			}
			models = append(models, model)
		}
	}
	// Availability was already filtered inside the listing statement
	// (is_available); annotate the returned rows without dropping any —
	// dropping here would desynchronize the page from total_count.
	annotateModelListAvailability(models)
	// A price read error fails the request: the page was selected by the
	// price filter, so returning rows flagged unconfigured would contradict
	// the filter and the reported total.
	models, err = m.enrichModelsWithPrice(c, models)
	if err != nil {
		return types.ModelList{}, err
	}
	models = append(pageVirtuals, models...)
	totalCount := realTotal + len(virtuals)
	hasMore := paginate && page*per < totalCount
	var firstID, lastID *string
	if len(models) > 0 {
		firstID = &models[0].ID
		lastID = &models[len(models)-1].ID
	}
	return types.ModelList{
		Object:     "list",
		Data:       models,
		FirstID:    firstID,
		LastID:     lastID,
		HasMore:    hasMore,
		TotalCount: totalCount,
	}, nil
}

// realModelOwnsID reports whether a real, enabled, caller-visible model
// answers to the exact model ID — the single-ID equivalent of the full-list
// shadow check in listScopedModels.
func (m *openaiComponentImpl) realModelOwnsID(c context.Context, caller *commontypes.GatewayWhitelistCaller, modelID string) bool {
	// Caller-aware on purpose: when a real model owns the virtual ID but is
	// whitelist-hidden from this caller, the caller cannot name it, so the
	// virtual auto model must stay publishable for them.
	cfg, err := m.extllmStore.GetByModelNameForCaller(c, modelID, caller)
	if err != nil || cfg == nil || !cfg.Enabled {
		return false
	}
	_, ok := m.llmConfigToModel(c, cfg, caller.NsUUID)
	return ok
}

// modelPassesListFilters runs the same request-level filters the full
// catalogue listing applies (default edition filters plus the request's own),
// so the injected virtual model is published under exactly the conditions a
// real model with the same shape would be.
func modelPassesListFilters(m *types.Model, req types.ListModelsReq) bool {
	filters := modelListDefaultFilters()
	if searchQuery := strings.ToLower(req.ModelID); searchQuery != "" {
		filters = append(filters, filterByModelID(searchQuery))
	}
	if len(req.LLMTypes) > 0 {
		filters = append(filters, filterByLLMTypes(req.LLMTypes))
	}
	if task := strings.ToLower(strings.TrimSpace(req.Task)); task != "" {
		filters = append(filters, filterByTask(task))
	}
	if req.HasAssociatedModel != nil {
		filters = append(filters, filterByHasAssociatedModel(*req.HasAssociatedModel))
	}
	return len(applyFilters([]types.Model{*m}, filters)) == 1
}

// findModelByID looks a model up by its exact ID.  Model identity is
// exact everywhere else in the gateway — the catalogue is queried with a
// plain equality on model_name — so the virtual ID is owned only by a
// model spelled exactly the same way, and every path agrees on that.
func findModelByID(models []types.Model, modelID string) (types.Model, bool) {
	wanted := strings.TrimSpace(modelID)
	if wanted == "" {
		return types.Model{}, false
	}
	for _, model := range models {
		if strings.TrimSpace(model.ID) == wanted {
			return model, true
		}
	}
	return types.Model{}, false
}

// computeModelListAvailability sets ModelAvailability.IsAvailable for each model
// based on the already-loaded upstream health/circuit state (no extra DB call),
// and returns only models whose IsAvailable is true. Used by paths that hold
// the complete candidate set in memory (scoped listing), where filtering and
// counting stay consistent.
func computeModelListAvailability(models []types.Model) []types.Model {
	if len(models) == 0 {
		return models
	}
	filtered := make([]types.Model, 0, len(models))
	for _, model := range models {
		available := modelUpstreamsAvailable(model.Upstreams)
		model.Availability = &types.ModelAvailability{
			IsAvailable: available,
		}
		if available {
			filtered = append(filtered, model)
		}
	}
	return filtered
}

// annotateModelListAvailability fills ModelAvailability for each model WITHOUT
// dropping rows. The catalogue listing already filtered on is_available inside
// the same statement as the count; the upstream states reloaded as relations
// may be marginally newer than that statement, so a row can be annotated
// IsAvailable=false while remaining listed — dropping it here would shrink the
// page below the reported total and skip it on the next offset.
func annotateModelListAvailability(models []types.Model) {
	for i := range models {
		models[i].Availability = &types.ModelAvailability{
			IsAvailable: modelUpstreamsAvailable(models[i].Upstreams),
		}
	}
}

// modelUpstreamsAvailable returns true if at least one upstream is not unavailable
// based on the inline health/circuit state carried on UpstreamConfig.
// After unification, all llm_config records must have upstreams configured;
// a model with no upstreams at all is not routable and should be filtered out.
func modelUpstreamsAvailable(upstreams []commontypes.UpstreamConfig) bool {
	if len(upstreams) == 0 {
		return false
	}
	for _, u := range upstreams {
		if unavailable, _ := types.IsUpstreamUnavailable(u); !unavailable {
			return true
		}
	}
	return false
}

type modelFilter func(m *types.Model) bool

func filterByModelID(query string) modelFilter {
	return func(m *types.Model) bool {
		return strings.Contains(strings.ToLower(m.ID), query)
	}
}

func filterByLLMTypes(llmTypes []string) modelFilter {
	allowedTypes := parseLLMTypes(llmTypes)
	return func(m *types.Model) bool {
		if len(allowedTypes) == 0 {
			return true
		}
		if m == nil || m.Metadata == nil {
			return false
		}
		llmType, _ := m.Metadata[types.MetaKeyLLMType].(string)
		return allowedTypes[strings.ToLower(strings.TrimSpace(llmType))]
	}
}

func parseLLMTypes(llmTypes []string) map[string]bool {
	allowedTypes := make(map[string]bool)
	for _, rawType := range llmTypes {
		llmType := strings.ToLower(strings.TrimSpace(rawType))
		if llmType == "" {
			continue
		}
		allowedTypes[llmType] = true
	}
	return allowedTypes
}

func filterByTask(task string) modelFilter {
	return func(m *types.Model) bool {
		modelTasks := strings.FieldsFunc(strings.ToLower(m.Task), func(r rune) bool {
			return r == ','
		})
		return slices.Contains(modelTasks, task)
	}
}

func filterByHasAssociatedModel(hasAssociatedModel bool) modelFilter {
	return func(m *types.Model) bool {
		hasRepoPath := false
		if m != nil && m.Metadata != nil {
			repoPath, _ := m.Metadata[types.MetaKeyRepoPath].(string)
			hasRepoPath = strings.TrimSpace(repoPath) != ""
		}
		return hasRepoPath == hasAssociatedModel
	}
}

// filterByModelScope keeps only the models an API key's model scope allows.
// The scope must be non-empty; an empty scope is unrestricted and the caller
// skips the filter. With the scope-first fetch in visibleModels the real
// models already come from the scope, so this mainly drops the injected
// virtual auto model when the scope does not name it.
func filterByModelScope(scope []string) modelFilter {
	return func(m *types.Model) bool {
		return slices.Contains(scope, m.ID)
	}
}

func applyFilters(models []types.Model, filters []modelFilter) []types.Model {
	if len(filters) == 0 {
		return models
	}
	filtered := make([]types.Model, 0, len(models))
	for i := range models {
		m := &models[i]
		keep := true
		for _, f := range filters {
			if !f(m) {
				keep = false
				break
			}
		}
		if keep {
			filtered = append(filtered, *m)
		}
	}
	return filtered
}

func filterAndPaginateModels(models []types.Model, req types.ListModelsReq) types.ModelList {
	filters := modelListDefaultFilters()

	if searchQuery := strings.ToLower(req.ModelID); searchQuery != "" {
		filters = append(filters, filterByModelID(searchQuery))
	}
	if len(req.LLMTypes) > 0 {
		filters = append(filters, filterByLLMTypes(req.LLMTypes))
	}
	if task := strings.ToLower(strings.TrimSpace(req.Task)); task != "" {
		filters = append(filters, filterByTask(task))
	}
	if req.HasAssociatedModel != nil {
		filters = append(filters, filterByHasAssociatedModel(*req.HasAssociatedModel))
	}
	if len(req.ModelScope) > 0 {
		filters = append(filters, filterByModelScope(req.ModelScope))
	}

	models = applyFilters(models, filters)

	totalCount := len(models)
	paginated := models
	hasMore := false

	if req.Per > 0 && req.Page > 0 {
		per := req.Per
		if per > 100 {
			per = 100
		}

		startIndex := (req.Page - 1) * per
		if startIndex > totalCount {
			startIndex = totalCount
		}
		endIndex := startIndex + per
		if endIndex > totalCount {
			endIndex = totalCount
		}

		paginated = models[startIndex:endIndex]
		hasMore = endIndex < totalCount
	}

	var firstID, lastID *string
	if len(paginated) > 0 {
		firstID = &paginated[0].ID
		lastID = &paginated[len(paginated)-1].ID
	}

	return types.ModelList{
		Object:     "list",
		Data:       paginated,
		FirstID:    firstID,
		LastID:     lastID,
		HasMore:    hasMore,
		TotalCount: totalCount,
	}
}

// buildInternalModel converts a csghub-sourced llm_config into a types.Model.
func (m *openaiComponentImpl) buildInternalModel(cfg *database.LLMConfig, info *commontypes.InternalModelInfo, upstreams []commontypes.UpstreamConfig) types.Model {
	modelID := info.LegacyModelID

	supportFunctionCall := commontypes.EngineArgToolCallingEnabled(info.EngineArgs, info.RuntimeFramework)
	model := types.Model{
		BaseModel: types.BaseModel{
			Object:              "model",
			ID:                  modelID,
			Created:             info.CreatedAt,
			SupportFunctionCall: supportFunctionCall,
			// Comma-joined capability labels: multimodal deploys carry both
			// their raw task and text-generation, matching the external-model
			// task output format. filterByTask splits on commas.
			Task: strings.Join(info.TaskLabels(), ","),
			Metadata: map[string]any{
				types.MetaKeyLLMType:  commontypes.ProviderTypeFromDeployType(info.SvcType),
				types.MetaKeyRepoPath: info.CSGHubModelID,
			},
		},
		InternalModelInfo: types.InternalModelInfo{
			CSGHubModelID:    info.CSGHubModelID,
			LegacyModelID:    info.LegacyModelID,
			OwnerUUID:        info.OwnerUUID,
			OwnerUsername:    info.OwnerUsername,
			OwnerNamespace:   info.OwnerNamespace,
			OwnerType:        info.OwnerType,
			ClusterID:        info.ClusterID,
			SvcName:          info.SvcName,
			SvcType:          info.SvcType,
			ImageID:          info.ImageID,
			RuntimeFramework: info.RuntimeFramework,
			EngineArgs:       info.EngineArgs,
			SourceDeployID:   info.SourceDeployID,
			CreatedAt:        info.CreatedAt,
			Host:             info.Host,
		},
		ExternalModelInfo: types.ExternalModelInfo{
			NeedSensitiveCheck: cfg.NeedSensitiveCheck,
		},
		Endpoint:      router.FirstEnabledUpstream(upstreams),
		Upstreams:     upstreams,
		RoutingPolicy: cfg.RoutingPolicy,
		RateLimit:     cfg.RateLimit,
	}
	model.OwnedBy = m.getModelIDBuilder().GetModelOwner(info.SvcType, info.OwnerUsername)
	return model
}

// buildExternalModel converts an external llm_config into a types.Model.
func (m *openaiComponentImpl) buildExternalModel(ctx context.Context, cfg *database.LLMConfig, upstreams []commontypes.UpstreamConfig) types.Model {
	metadata := maps.Clone(cfg.Metadata)
	if metadata == nil {
		metadata = map[string]any{}
	}

	task := ""
	if tasks, ok := metadata[types.MetaKeyTasks].([]any); ok && len(tasks) > 0 {
		tasksStrings := make([]string, 0, len(tasks))
		for _, t := range tasks {
			if s, ok := t.(string); ok {
				tasksStrings = append(tasksStrings, s)
			}
		}
		task = strings.Join(tasksStrings, ",")
	}

	if cfg.RepoID != 0 {
		if cfg.Repo != nil && cfg.Repo.Path != "" {
			metadata[types.MetaKeyRepoPath] = cfg.Repo.Path
		} else {
			slog.WarnContext(ctx, "llm config repo relation unavailable", "llm_config_id", cfg.ID, "repo_id", cfg.RepoID)
		}
	}
	metadata[types.MetaKeyLLMType] = commontypes.ProviderTypeExternalLLM

	provider := cfg.PrimaryProvider()
	model := types.Model{
		BaseModel: types.BaseModel{
			Object:   "model",
			ID:       cfg.ModelName,
			OwnedBy:  provider,
			Metadata: metadata,
			Task:     task,
		},
		Endpoint:      router.FirstEnabledUpstream(upstreams),
		Upstreams:     upstreams,
		RoutingPolicy: cfg.RoutingPolicy,
		RateLimit:     cfg.RateLimit,
		ExternalModelInfo: types.ExternalModelInfo{
			Provider:           provider,
			AuthHead:           cfg.PrimaryAuthHeader(),
			NeedSensitiveCheck: cfg.NeedSensitiveCheck,
		},
	}
	return model
}

// llmConfigToModel converts a single LLMConfig into a types.Model.
// The model type (internal vs external) is determined by the upstream's Source
// field, not by the presence of InternalModelInfo.
//
// Returns (model, true) for a valid model, or (zero, false) to skip:
//   - A csghub upstream without InternalModelInfo is skipped (with a warning).
//   - When applyVisibility is true, internal non-serverless models that are
//     not public (SecureLevel != EndpointPublic) and whose OwnerUUID does
//     not match callerUUID are skipped.
func (m *openaiComponentImpl) llmConfigToModel(ctx context.Context, cfg *database.LLMConfig, callerUUID string) (types.Model, bool) {
	return m.convertLLMConfigToModel(ctx, cfg, callerUUID, false)
}

func (m *openaiComponentImpl) convertLLMConfigToModel(ctx context.Context, cfg *database.LLMConfig, callerUUID string, allowShared bool) (types.Model, bool) {
	if commontypes.IsAutoRoutingConfig(cfg.Metadata) {
		return types.Model{}, false
	}
	upstreams := dbUpstreamsToConfigs(cfg.Upstreams, m.capacityPolicyDefaults)

	for _, u := range cfg.Upstreams {
		if u.Source != commontypes.UpstreamSourceCSGHubDeploy {
			continue
		}
		// Internal (csghub deploy) model.
		if u.Metadata == nil || u.Metadata.InternalModelInfo == nil {
			slog.WarnContext(ctx, "skip csghub upstream without internal model info", "upstream_id", u.ID)
			return types.Model{}, false
		}
		info := u.Metadata.InternalModelInfo

		// Visibility: public (SecureLevel == EndpointPublic) internal models
		// are visible to any caller; private (and legacy zero-value) models
		// are owner-only (or active personal-share recipients on direct lookup).
		// Serverless models are always public.
		if !deploymentVisible(info, callerUUID) && (!allowShared || !m.hasSharedEndpointAccess(ctx, info, callerUUID)) {
			return types.Model{}, false
		}

		return m.buildInternalModel(cfg, info, upstreams), true
	}

	// No csghub upstream found — external model.
	return m.buildExternalModel(ctx, cfg, upstreams), true
}

func deploymentVisible(info *commontypes.InternalModelInfo, caller string) bool {
	return info.SvcType == commontypes.ServerlessType || info.SecureLevel == commontypes.EndpointPublic ||
		(info.OwnerUUID != "" && info.OwnerUUID == caller)
}

// getModelsFromLLMConfig reads all enabled llm_configs from the database
// and converts them to types.Model. This is the unified read path — both
// internal (csghub deploy) and external models are stored in llm_config
// with their upstreams as a relation.
//
// Visibility rules for internal (csghub-sourced) models:
//   - Serverless deploys (SvcType == ServerlessType) are visible to all users.
//   - Non-serverless deploys with a public secure level
//     (SecureLevel == EndpointPublic) are visible to all users.
//   - Other non-serverless deploys (private or legacy unset secure level) are
//     only visible to the deploy owner (OwnerUUID == callerUUID).
//
// External models are always visible.
func (m *openaiComponentImpl) getModelsFromLLMConfig(ctx context.Context, req *types.GetAvailableModelsReq) ([]types.Model, error) {
	enabled := true
	search := &commontypes.SearchLLMConfig{
		Enabled:   &enabled,
		SortBy:    "model_size_b",
		SortOrder: "desc",
	}

	per := 50
	page := 1
	var models []types.Model
	for {
		// Whitelist enforcement rides in the same statement as the listing
		// (LEFT JOIN LATERAL grant probe) — no separate access-check query.
		configs, _, err := m.extllmStore.IndexWithRepoForCaller(ctx, per, page, search, req.Caller)
		if err != nil {
			return nil, fmt.Errorf("failed to list llm configs: %w", err)
		}

		for _, cfg := range configs {
			model, ok := m.llmConfigToModel(ctx, cfg, req.Caller.NsUUID)
			if !ok {
				continue
			}
			models = append(models, model)
		}

		if len(configs) < per {
			break
		}
		page++
	}
	return models, nil
}

// GetModelByID resolves a single model by its model ID from the llm_config table.
// It queries extllmStore.GetByModelName which loads the llm_config with its
// upstreams relation, then applies the same conversion logic as
// getModelsFromLLMConfig. Visibility filtering is applied: serverless models
// and public (SecureLevel == EndpointPublic) models are visible to all users;
// other non-serverless (private) models are only visible to the deploy owner.
func (m *openaiComponentImpl) GetModelByID(c context.Context, req *types.GetModelByIDReq) (*types.Model, error) {
	c, cancel := context.WithTimeout(c, types.LookupTimeout)
	defer cancel()
	caller := m.resolveNamespaceSelection(c, callerOrDefault(req.Caller))
	if m.inferenceModels != nil && !req.IncludeTimePrices &&
		!commontypes.IsAutoRoutingModelID(m.AutoModelID(), strings.TrimSpace(req.ModelID)) {
		return m.inferenceModels.resolve(c, req.ModelID, caller)
	}
	cfg, err := m.extllmStore.GetByModelNameForCaller(c, req.ModelID, caller)
	if err != nil {
		return nil, fmt.Errorf("failed to get llm config by model name %q: %w", req.ModelID, err)
	}
	// Only the required lookup can fail the request on budget expiry.
	if errors.Is(c.Err(), context.DeadlineExceeded) {
		return nil, context.DeadlineExceeded
	}
	if cfg != nil && cfg.Enabled {
		if model, ok := m.convertLLMConfigToModel(c, cfg, caller.NsUUID, true); ok {
			// Soft-fail: a price read error returns the model flagged as
			// unconfigured, like the single-model path always did.
			var (
				models   []types.Model
				priceErr error
			)
			if req.IncludeTimePrices {
				models, priceErr = m.enrichModelsWithPrice(c, []types.Model{model})
			} else {
				models, priceErr = m.enrichModelsWithBasePrice(c, []types.Model{model})
			}
			if priceErr != nil {
				slog.WarnContext(c, "failed to enrich model with prices", slog.Any("error", priceErr))
			}
			return &models[0], nil
		}
	}

	// No real model owns this ID, so it may be the virtual one.  The
	// lookup is in this order, not the reverse, so that a real model can
	// never be shadowed by automatic routing.
	if commontypes.IsAutoRoutingModelID(m.AutoModelID(), strings.TrimSpace(req.ModelID)) {
		for _, auto := range m.autoModels(c) {
			if strings.TrimSpace(req.ModelID) == auto.ID {
				return &auto, nil
			}
		}
	}
	return nil, nil
}

// llmTypeFromModel returns metadata llm_type used to classify usage metering records.
func llmTypeFromModel(m *types.Model) (string, error) {
	if m == nil {
		return "", fmt.Errorf("model is nil")
	}
	if m.Metadata == nil {
		return "", fmt.Errorf("model metadata is nil: cannot resolve %s", types.MetaKeyLLMType)
	}
	llmType, ok := m.Metadata[types.MetaKeyLLMType].(string)
	if !ok || strings.TrimSpace(llmType) == "" {
		return "", fmt.Errorf("model metadata %s missing or not a string", types.MetaKeyLLMType)
	}
	return llmType, nil
}

type usageMeteringInfo struct {
	Resource  types.MeteringResource
	Scene     commontypes.SceneType
	OwnerType commontypes.TokenUsageType
}

// resourceIDForMeteringModel constructs the resource identity shared by pricing and metering.
func resourceIDForMeteringModel(m *types.Model) (string, error) {
	llmType, err := llmTypeFromModel(m)
	if err != nil {
		return "", err
	}
	switch llmType {
	case commontypes.ProviderTypeExternalLLM:
		return fmt.Sprintf(commontypes.ExternalLLMResourceFmt, m.ID), nil
	case commontypes.ProviderTypeServerless, commontypes.ProviderTypeInference:
		if m.CSGHubModelID == "" {
			return "", fmt.Errorf("model metadata %s=%s requires csghub model id", types.MetaKeyLLMType, llmType)
		}
		return fmt.Sprintf(commontypes.CSGHubResourceFmt, llmType, m.CSGHubModelID), nil
	default:
		return "", fmt.Errorf("model metadata %s has unsupported value %s", types.MetaKeyLLMType, llmType)
	}
}

func (m *openaiComponentImpl) resolveUsageMeteringInfo(c context.Context, nsUUID string, model *types.Model) (usageMeteringInfo, error) {
	if model == nil {
		return usageMeteringInfo{}, fmt.Errorf("model is nil")
	}
	llmType, err := llmTypeFromModel(model)
	if err != nil {
		return usageMeteringInfo{}, err
	}
	id, err := resourceIDForMeteringModel(model)
	if err != nil {
		return usageMeteringInfo{}, err
	}
	switch llmType {
	case commontypes.ProviderTypeServerless, commontypes.ProviderTypeInference:
		meteringInfo := usageMeteringInfo{
			Resource: types.MeteringResource{
				ResourceID:   id,
				ResourceName: id,
				CustomerID:   model.ID,
			},
			Scene: commontypes.SceneModelServerless,
		}
		if llmType == commontypes.ProviderTypeInference {
			meteringInfo.Scene = commontypes.SceneModelServerless
			ownerType, err := m.resolveUsageOwnerType(c, nsUUID, model)
			if err != nil {
				return usageMeteringInfo{}, err
			}
			meteringInfo.OwnerType = ownerType
		} else {
			meteringInfo.OwnerType = commontypes.CSGHubServerlessInference
		}
		return meteringInfo, nil
	case commontypes.ProviderTypeExternalLLM:
		if model.ID == "" {
			return usageMeteringInfo{}, fmt.Errorf("model metadata %s=%s requires model id", types.MetaKeyLLMType, llmType)
		}
		return usageMeteringInfo{
			Resource: types.MeteringResource{
				ResourceID:   id,
				ResourceName: id,
				CustomerID:   model.ID,
			},
			Scene:     commontypes.SceneModelServerless,
			OwnerType: commontypes.ExternalInference,
		}, nil
	default:
		return usageMeteringInfo{}, fmt.Errorf("model metadata %s has unsupported value %s", types.MetaKeyLLMType, llmType)
	}
}

// CanManageModel checks deployment ownership for model management operations.
func (m *openaiComponentImpl) CanManageModel(ctx context.Context, username, nsUUID string, model *types.Model) (bool, error) {
	// A nil model indicates a caller bug (target resolution failed upstream),
	// not a permission decision; surface it as an error instead of a 403.
	if model == nil {
		return false, fmt.Errorf("model is nil")
	}
	user, err := m.userStore.FindByUsername(ctx, username)
	if err != nil {
		return false, fmt.Errorf("failed to find user by username in db, error: %w", err)
	}
	if model.OwnerUUID == "" {
		// An empty owner UUID cannot establish deployment ownership.
		return false, nil
	}
	return model.OwnerUUID == nsUUID || model.OwnerUUID == user.UUID, nil
}

func (m *openaiComponentImpl) resolveUsageOwnerType(c context.Context, nsUUID string, model *types.Model) (commontypes.TokenUsageType, error) {
	if model.OwnerUUID == nsUUID {
		return commontypes.CSGHubUserDeployedInference, nil
	}
	belong, err := m.checkOrganization(c, nsUUID, model.OwnerUUID)
	if err != nil {
		return "", fmt.Errorf("failed to check organization: %w", err)
	}
	if belong {
		return commontypes.CSGHubOrganFellowDeployedInference, nil
	}
	return commontypes.CSGHubOtherDeployedInference, nil
}

// usageMeteringExtra is serialized into MeteringEvent.Extra for usage billing breakdown.
// all fields value must be strings, otherwise accounting will failed.
type usageMeteringExtra struct {
	PromptTokenNum      string                     `json:"prompt_token_num"`
	PromptTokenCacheNum string                     `json:"prompt_token_cache_num"`
	CompletionTokenNum  string                     `json:"completion_token_num"`
	ReasoningTokenNum   string                     `json:"reasoning_token_num"`
	OwnerType           commontypes.TokenUsageType `json:"owner_type"`
	APIKey              string                     `json:"api_key"` // store token ID instead of token value
	Provider            string                     `json:"provider"`
	ModelName           string                     `json:"model_name"`
	// UpstreamID is the ai_gateway_upstreams.id that served the request, as a
	// string like the other extra fields; empty/0 means unattributed (e.g.
	// events before this field existed) and is excluded from cost lookup.
	UpstreamID string `json:"upstream_id,omitempty"`
	// Media counters supplement the original token or output metering.
	PromptImageCount     string `json:"prompt_image_count,omitempty"`
	PromptVideoCount     string `json:"prompt_video_count,omitempty"`
	PromptAudioCount     string `json:"prompt_audio_count,omitempty"`
	CompletionDataType   string `json:"completion_data_type"`
	CompletionResolution string `json:"completion_resolution"`
	CompletionDuration   string `json:"completion_duration"`
	CompletionDesc       string `json:"completion_desc"`
	// RequestModel is the model ID the client asked for, before automatic
	// routing replaced it with the serving model. The accounting pipeline
	// stores it on statements and bills so the Auto usage statistics can
	// aggregate exactly the requests made through the virtual model.
	RequestModel string `json:"request_model,omitempty"`
}

func sanitizeMeteringEventForLog(event commontypes.MeteringEvent) commontypes.MeteringEvent {
	sanitized := event
	if strings.TrimSpace(event.Extra) == "" {
		return sanitized
	}
	sanitized.Extra = apiKeyJSONFieldRegex.ReplaceAllString(event.Extra, `"api_key":""`)
	return sanitized
}

// upstreamIDExtraValue formats the serving upstream id for the metering extra;
// 0/unattributed stays empty so the field is omitted from the JSON.
func upstreamIDExtraValue(upstreamID int64) string {
	if upstreamID <= 0 {
		return ""
	}
	return strconv.FormatInt(upstreamID, 10)
}

// usageExtraDataInput bundles the inputs of buildUsageExtraData.
type usageExtraDataInput struct {
	Model             *types.Model
	UpstreamModelName string
	Usage             *token.Usage
	TokenID           int64
	MeteringInfo      usageMeteringInfo
	RequestModel      string
	InputMedia        types.InputMediaCounts
}

func buildUsageExtraData(input usageExtraDataInput) (string, error) {
	extra := usageMeteringExtra{
		PromptTokenNum:       fmt.Sprintf("%d", input.Usage.PromptTokens),
		PromptTokenCacheNum:  fmt.Sprintf("%d", input.Usage.CachedPromptTokens),
		CompletionTokenNum:   fmt.Sprintf("%d", input.Usage.CompletionTokens),
		ReasoningTokenNum:    fmt.Sprintf("%d", input.Usage.ReasoningTokens),
		OwnerType:            input.MeteringInfo.OwnerType,
		APIKey:               strconv.FormatInt(input.TokenID, 10), // store token ID instead of token value
		Provider:             input.Model.Provider,
		ModelName:            input.UpstreamModelName,
		UpstreamID:           upstreamIDExtraValue(input.Model.UpstreamID),
		CompletionDataType:   input.Usage.DataType,
		CompletionResolution: input.Usage.Resolution,
		CompletionDuration:   fmt.Sprintf("%.2f", input.Usage.Duration),
		CompletionDesc:       input.Usage.CompletionDesc,
		RequestModel:         input.RequestModel,
	}
	if input.InputMedia.Images > 0 {
		extra.PromptImageCount = strconv.Itoa(input.InputMedia.Images)
	}
	if input.InputMedia.Video > 0 {
		extra.PromptVideoCount = strconv.Itoa(input.InputMedia.Video)
	}
	if input.InputMedia.Audio > 0 {
		extra.PromptAudioCount = strconv.Itoa(input.InputMedia.Audio)
	}
	extraData, err := json.Marshal(extra)
	if err != nil {
		return "", fmt.Errorf("failed to marshal usage extra: %w", err)
	}
	return string(extraData), nil
}

func (m *openaiComponentImpl) BuildUsageMeteringEvent(c context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) (*commontypes.MeteringEvent, error) {
	if usage == nil {
		return nil, fmt.Errorf("cannot record usage: nil token usage")
	}
	meteringInfo, err := m.resolveUsageMeteringInfo(c, nsUUID, model)
	if err != nil {
		slog.ErrorContext(c, "cannot record usage: invalid model for resource id", slog.Any("error", err), slog.Any("model", model))
		return nil, fmt.Errorf("cannot record usage: %w", err)
	}
	if meteringInfo.Resource.ResourceID == "" {
		slog.ErrorContext(c, "cannot record usage: empty resource id for model", slog.Any("model", model))
		return nil, fmt.Errorf("cannot record usage: empty resource id")
	}
	valueType := commontypes.TokenNumberType
	value := usage.TotalTokens
	isMultiModal := commontypes.DataType(usage.DataType).IsMultiModal()
	if isMultiModal {
		meteringInfo.Scene = commontypes.SceneMultiModalServerless
		valueType = commontypes.CountNumberType
		value = usage.CompletionRC
	}
	// The planner records the model the client asked for before automatic
	// routing rewrites it.  Callers that bypass the planner (video, tests)
	// leave it empty: Auto statistics key on the virtual model ID, so an empty
	// value keeps such events out of the Auto group instead of silently
	// attributing them to the serving model and masking a propagation gap.
	requestModel := types.RequestModelFromContext(c)
	var inputMedia types.InputMediaCounts
	if isMultiModal || !usage.PromptIncludesMediaTokens {
		inputMedia = types.BillableInputMediaFromContext(c)
	}
	extraData, err := buildUsageExtraData(usageExtraDataInput{
		Model:             model,
		UpstreamModelName: targetModelName,
		Usage:             usage,
		TokenID:           tokenID,
		MeteringInfo:      meteringInfo,
		RequestModel:      requestModel,
		InputMedia:        inputMedia,
	})
	if err != nil {
		return nil, err
	}
	event := commontypes.MeteringEvent{
		Uuid:         uuid.New(),
		UserUUID:     nsUUID,
		Value:        value,
		ValueType:    valueType,
		Scene:        meteringInfo.Scene,
		OpUID:        string(commontypes.AccessTokenAppAIGateway),
		ResourceID:   meteringInfo.Resource.ResourceID,
		ResourceName: meteringInfo.Resource.ResourceName,
		CustomerID:   meteringInfo.Resource.CustomerID,
		CreatedAt:    time.Now(),
		Extra:        extraData,
	}
	return &event, nil
}

func (m *openaiComponentImpl) RecordUsageFromTokenUsage(c context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) error {
	// Per-user rate limit TPM commit: the shared post-Execute usage path of
	// every protocol lands here, so the TPM window is fed from one place.
	// Fail-soft and independent of the metering outcome below — the tokens
	// were consumed whether or not the metering event publishes.
	m.CommitUserRateLimitUsage(c, nsUUID, model, usage)

	return m.publishUsageMetering(c, nsUUID, model, targetModelName, usage, tokenID)
}

// RecordUsageFromTokenUsageSkipRateLimit publishes the same metering fields
// as RecordUsageFromTokenUsage WITHOUT re-committing the per-user TPM window.
// Callers that already committed their token increments to the TPM window
// during the request (realtime sessions commit per response) use it at
// settlement so the same tokens are not charged to the TPM counter twice.
func (m *openaiComponentImpl) RecordUsageFromTokenUsageSkipRateLimit(c context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) error {
	return m.publishUsageMetering(c, nsUUID, model, targetModelName, usage, tokenID)
}

// publishUsageMetering builds, records and publishes the usage metering
// event plus the request-count metadata (access-rate record via the quota
// rate component).  It deliberately does NOT touch the TPM window — that is
// the caller's decision (see the two exported entry points above).
func (m *openaiComponentImpl) publishUsageMetering(c context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) error {
	event, err := m.BuildUsageMeteringEvent(c, nsUUID, model, targetModelName, usage, tokenID)
	if err != nil {
		return err
	}
	eventData, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("failed to marshal metering event: %w", err)
	}

	// A request an edge node served is owed to its owner whether or not the
	// metering event reaches accounting; both records share the event UUID.
	m.recordEdgeUsage(c, event, model, usage)

	if m.quotaRateComponent != nil {
		err = m.quotaRateComponent.RecordUsage(c, tokenID, int64(usage.TotalTokens))
		if err != nil {
			slog.ErrorContext(c, "failed to record token rate usage", slog.Any("tokenID", tokenID), slog.Any("error", err))
		}
	}

	err = m.eventPub.PublishMeteringEvent(eventData)
	if err != nil {
		slog.ErrorContext(c, "failed to publish token usage event", slog.Any("event", sanitizeMeteringEventForLog(*event)), slog.Any("error", err))
		return fmt.Errorf("failed to publish token usage event: %w", err)
	}

	slog.InfoContext(c, "published token usage event success", slog.Any("event", sanitizeMeteringEventForLog(*event)))
	return nil
}

func (m *openaiComponentImpl) checkOrganization(c context.Context, userUUID string, ownerUUID string) (bool, error) {
	user, err := m.userStore.FindByUUID(c, userUUID)
	if err != nil {
		slog.ErrorContext(c, "Failed to find user in db")
		return false, err
	}
	owner, err := m.userStore.FindByUUID(c, ownerUUID)
	if err != nil {
		slog.ErrorContext(c, "Failed to find owner in db")
		return false, err
	}
	userOrgs, err := m.organStore.GetUserBelongOrgs(c, user.ID)
	if err != nil {
		slog.ErrorContext(c, "Failed to find user organizations")
		return false, err
	}
	if len(userOrgs) == 0 {
		return false, nil
	}
	ownerOrgs, err := m.organStore.GetUserBelongOrgs(c, owner.ID)
	if err != nil {
		slog.ErrorContext(c, "Failed to find owner organizations")
		return false, err
	}
	if len(ownerOrgs) == 0 {
		return false, nil
	}
	userOrgansMap := make(map[int64]struct{}, len(userOrgs))
	for _, org := range userOrgs {
		userOrgansMap[org.ID] = struct{}{}
	}
	for _, org := range ownerOrgs {
		if _, ok := userOrgansMap[org.ID]; ok {
			return true, nil
		}
	}
	return false, nil
}

// capacityPolicyDefaultsFromConfig maps the AIGateway CapacityPolicyDefaults
// config into a CapacityPolicy usable by ApplyDefaults. Enabled stays false:
// defaults only supply limit values, they never turn a policy on.
func capacityPolicyDefaultsFromConfig(cfg *config.Config) commontypes.CapacityPolicy {
	d := cfg.AIGateway.CapacityPolicyDefaults
	return commontypes.CapacityPolicy{
		MaxConcurrency:   d.MaxConcurrency,
		MaxQueueDepth:    d.MaxQueueDepth,
		MaxTPM:           d.MaxTPM,
		MaxRPM:           d.MaxRPM,
		QueueWaitSeconds: d.QueueWaitSeconds,
	}
}

// dbUpstreamsToConfigs converts database.Upstream slice to types.UpstreamConfig slice for routing.
// capacityDefaults fills non-positive limits of enabled CapacityPolicies
// (see CapacityPolicy.ApplyDefaults).
func dbUpstreamsToConfigs(dbUpstreams []database.Upstream, capacityDefaults commontypes.CapacityPolicy) []commontypes.UpstreamConfig {
	result := make([]commontypes.UpstreamConfig, 0, len(dbUpstreams))
	for _, u := range dbUpstreams {
		uc := commontypes.UpstreamConfig{
			ID:                    u.ID,
			ReasoningConfig:       u.ReasoningConfig,
			Source:                u.Source,
			URL:                   u.URL,
			Weight:                u.Weight,
			Enabled:               u.Enabled,
			ModelName:             u.ModelName,
			AuthHeader:            u.AuthHeader,
			Provider:              u.Provider,
			IsFullURL:             u.IsFullURL,
			Priority:              u.Priority,
			SupportedEndpoints:    u.SupportedEndpoints,
			HealthCheckEnabled:    u.HealthCheckEnabled,
			CircuitBreakerEnabled: u.CircuitBreakerEnabled,
			Tags:                  u.Tags,
			Metadata:              u.Metadata,
		}
		// Apply defaults on a copy so the shared database.Upstream row
		// (also read by health checks and admin APIs) is not mutated.
		if u.CapacityPolicy != nil {
			capacity := *u.CapacityPolicy
			capacity.ApplyDefaults(capacityDefaults)
			uc.CapacityPolicy = &capacity
		}
		// Carry health/circuit state from DB so the proxy path can use
		// inline availability checks without a separate cache call.
		if u.HealthState != nil {
			uc.HealthState = u.HealthState.HealthState
		}
		if u.CircuitState != nil {
			uc.CircuitState = u.CircuitState.CircuitState
		}
		if uc.Weight <= 0 {
			uc.Weight = 1
		}
		result = append(result, uc)
	}
	return result
}
