package plan

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	common "opencsg.com/csghub-server/common/types"
)

// mockAutoModelSelector records what the Planner asked for and returns a
// canned decision.
type mockAutoModelSelector struct {
	autoID            string
	decision          *types.AutoRouteDecision
	err               error
	called            bool
	gotNsUUID         string
	gotRequestedModel string
	gotMessage        string
	gotUpstreamID     int64
	gotModelScope     []string
	gotInput          types.AutoRouteInput
}

func (m *mockAutoModelSelector) AutoModelID() string { return m.autoID }

func (m *mockAutoModelSelector) ResolveAutoModel(_ context.Context, req types.AutoRouteRequest) (*types.AutoRouteDecision, error) {
	m.called = true
	m.gotInput = req.Input
	m.gotRequestedModel = req.RequestedModel
	m.gotNsUUID = req.TenantID
	m.gotUpstreamID = req.RequiredUpstreamID
	m.gotModelScope = req.ModelScope
	if len(req.Input.CurrentInput) > 0 {
		m.gotMessage = req.Input.CurrentInput[0].Content
	}
	return m.decision, m.err
}

// autoRouteBody is a parsed body that can describe itself to the ranking
// service, as every routable protocol's body does.
type autoRouteBody struct {
	text string
}

func (b *autoRouteBody) PromptText() string { return b.text }

func (b *autoRouteBody) AutoRouteContext() types.AutoRouteInput {
	return types.AutoRouteInput{CurrentInput: []types.AutoRouteMessage{{Role: "user", Content: b.text}}}
}

func autoPlannerDeps(selector AutoModelSelector) PlannerDeps {
	return PlannerDeps{
		ModelResolver:     &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/chat/completions", "")},
		BalanceChecker:    &mockBalanceChecker{},
		ContentSafety:     &mockContentSafetyChecker{},
		AutoModelSelector: selector,
	}
}

func autoRouteMeta(model string) *types.RequestMetadata {
	return &types.RequestMetadata{
		Protocol:   string(types.ProtocolChat),
		Task:       "chat",
		UserID:     "user1",
		Model:      model,
		TenantID:   "ns-123",
		ParsedBody: &autoRouteBody{text: "write a csv dedupe function"},
	}
}

func TestPlan_AutoModel_ReplacesVirtualModel(t *testing.T) {
	selector := &mockAutoModelSelector{
		autoID: "auto",
		decision: &types.AutoRouteDecision{
			ModelID:      "glm-5.1",
			BenchmarkID:  "glm-5.1",
			Rank:         2,
			IndexVersion: "live-abc",
		},
	}
	deps := autoPlannerDeps(selector)
	enricher := &stubMetricsEnricher{}
	deps.MetricsEnricher = enricher
	p := NewPlanner(deps)

	meta := autoRouteMeta("auto")
	pl, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)

	require.True(t, selector.called)
	assert.Equal(t, "ns-123", selector.gotNsUUID)
	assert.Equal(t, "write a csv dedupe function", selector.gotMessage)

	assert.Equal(t, "auto", meta.RequestModel, "the requested model must survive automatic routing")
	assert.Equal(t, "auto", enricher.requestModel, "metrics must record the requested model, not the routed one")
	assert.Equal(t, "glm-5.1", enricher.modelID, "the resolved model target is still recorded separately")
	assert.Equal(t, "glm-5.1", meta.Model, "later stages must see the concrete model, not the placeholder")
	require.NotNil(t, pl.AutoRoute)
	assert.Equal(t, "glm-5.1", pl.AutoRoute.ModelID)
	assert.Equal(t, 2, pl.AutoRoute.Rank)
	assert.Equal(t, "live-abc", pl.AutoRoute.IndexVersion)
	require.NotNil(t, pl.ModelTarget)
}

// The virtual ID is matched exactly, like every other model ID, so that
// the listing, the planner and the catalogue lookup cannot disagree about
// which requests are for the virtual model.
func TestPlan_AutoModel_MatchesVirtualModelIDExactly(t *testing.T) {
	for _, requested := range []string{"Auto", "AUTO", "auto-routing"} {
		t.Run(requested, func(t *testing.T) {
			selector := &mockAutoModelSelector{autoID: "auto", decision: &types.AutoRouteDecision{ModelID: "glm-5.1"}}
			p := NewPlanner(autoPlannerDeps(selector))

			meta := autoRouteMeta(requested)
			_, err := p.Plan(newTestGinContext(), meta)
			require.NoError(t, err)
			assert.False(t, selector.called, "only the exact ID selects automatic routing")
			assert.Equal(t, requested, meta.Model)
		})
	}

	// Surrounding whitespace is still tolerated.
	selector := &mockAutoModelSelector{autoID: "auto", decision: &types.AutoRouteDecision{ModelID: "glm-5.1"}}
	p := NewPlanner(autoPlannerDeps(selector))
	_, err := p.Plan(newTestGinContext(), autoRouteMeta("  auto "))
	require.NoError(t, err)
	assert.True(t, selector.called)
}

// A real model owning the virtual ID makes the request an ordinary one:
// the planner adopts that model's own ID and records no routing decision.
func TestPlan_AutoModel_ShadowedByARealModel(t *testing.T) {
	selector := &mockAutoModelSelector{
		autoID:   "auto",
		decision: &types.AutoRouteDecision{ModelID: "auto", Shadowed: true},
	}
	p := NewPlanner(autoPlannerDeps(selector))

	meta := autoRouteMeta("auto")
	pl, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	assert.Equal(t, "auto", meta.Model)
	assert.Nil(t, pl.AutoRoute, "a shadowed request is not a routing decision")
}

// A conversation pinned to an upstream must carry that pin into
// selection, or the model chosen will not own the upstream that
// resolution then insists on.
func TestPlan_AutoModel_CarriesTheUpstreamPin(t *testing.T) {
	selector := &mockAutoModelSelector{
		autoID:   "auto",
		decision: &types.AutoRouteDecision{ModelID: "glm-5.1", Pinned: true},
	}
	p := NewPlanner(autoPlannerDeps(selector))

	meta := autoRouteMeta("auto")
	meta.RequiredUpstreamID = 42
	pl, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	assert.Equal(t, int64(42), selector.gotUpstreamID, "the pin has to reach the selector")
	assert.Equal(t, "glm-5.1", meta.Model)
	require.NotNil(t, pl.AutoRoute)
	assert.True(t, pl.AutoRoute.Pinned)
}

func TestPlan_AutoModel_IgnoresOtherModelIDs(t *testing.T) {
	selector := &mockAutoModelSelector{autoID: "auto"}
	p := NewPlanner(autoPlannerDeps(selector))

	meta := autoRouteMeta("glm-5.1")
	_, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	assert.False(t, selector.called)
	assert.Equal(t, "glm-5.1", meta.Model)
}

// The API key's model scope has to reach the ranking service so automatic
// routing can only land on a model the key is allowed to access.
func TestPlan_AutoModel_CarriesTheModelScope(t *testing.T) {
	selector := &mockAutoModelSelector{
		autoID:   "auto",
		decision: &types.AutoRouteDecision{ModelID: "model-a"},
	}
	p := NewPlanner(autoPlannerDeps(selector))

	c := newTestGinContext()
	httpbase.SetAPIKeyModelScope(c, "model-a, model-b")
	meta := autoRouteMeta("auto")
	_, err := p.Plan(c, meta)
	require.NoError(t, err)
	require.True(t, selector.called)
	assert.Equal(t, []string{"model-a", "model-b"}, selector.gotModelScope)
}

func TestPlan_AutoModel_NoModelScopeRestrictsNothing(t *testing.T) {
	selector := &mockAutoModelSelector{
		autoID:   "auto",
		decision: &types.AutoRouteDecision{ModelID: "glm-5.1"},
	}
	p := NewPlanner(autoPlannerDeps(selector))

	_, err := p.Plan(newTestGinContext(), autoRouteMeta("auto"))
	require.NoError(t, err)
	require.True(t, selector.called)
	assert.Empty(t, selector.gotModelScope)
}

func TestPlan_AutoModel_SkippedWhenRoutingIsNotConfigured(t *testing.T) {
	// An empty AutoModelID means the feature is off, so "auto" is just an
	// ordinary model name and is resolved like any other.
	selector := &mockAutoModelSelector{autoID: ""}
	p := NewPlanner(autoPlannerDeps(selector))

	meta := autoRouteMeta("auto")
	_, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	assert.False(t, selector.called)
	assert.Equal(t, "auto", meta.Model)
}

// A ranking service that is down is a temporary condition: it has to
// surface as a retryable unavailability, not as a model that does not
// exist, or clients and agent frameworks will stop retrying.
func TestPlan_AutoModel_ServiceDownIsRetryable(t *testing.T) {
	selector := &mockAutoModelSelector{autoID: "auto", err: &codedErrStub{code: "model_unavailable"}}
	p := NewPlanner(autoPlannerDeps(selector))

	pl, err := p.Plan(newTestGinContext(), autoRouteMeta("auto"))
	require.Error(t, err)
	assert.ErrorContains(t, err, "automatic model routing failed")
	assert.Equal(t, types.PlanErrModelUnavailable, pl.ErrorCode)
	assert.Nil(t, pl.ModelTarget, "no upstream is resolved once selection fails")
}

// Nothing matching the caller's catalogue will not fix itself on retry,
// so that stays a not-found.
func TestPlan_AutoModel_NoUsableCandidateIsNotFound(t *testing.T) {
	selector := &mockAutoModelSelector{autoID: "auto", err: &codedErrStub{code: "model_not_found"}}
	p := NewPlanner(autoPlannerDeps(selector))

	pl, err := p.Plan(newTestGinContext(), autoRouteMeta("auto"))
	require.Error(t, err)
	assert.Equal(t, types.PlanErrModelNotFound, pl.ErrorCode)
}

// A plan error only renders an HTTP response, so the rejection has to be
// logged here or the 404 is untraceable.
func TestPlan_AutoModel_LogsTheRejection(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	selector := &mockAutoModelSelector{autoID: "auto", err: errors.New("ranking unavailable")}
	p := NewPlanner(autoPlannerDeps(selector))

	_, err := p.Plan(newTestGinContext(), autoRouteMeta("auto"))
	require.Error(t, err)

	out := buf.String()
	assert.Contains(t, out, "automatic model routing failed")
	assert.Contains(t, out, "ranking unavailable")
	assert.Contains(t, out, "requested_model=auto")
	assert.Contains(t, out, "protocol=chat")
	assert.Contains(t, out, "tenant=ns-123")
}

func TestPlan_AutoModel_NoSelectorConfigured(t *testing.T) {
	deps := autoPlannerDeps(nil)
	deps.AutoModelSelector = nil
	p := NewPlanner(deps)

	meta := autoRouteMeta("auto")
	_, err := p.Plan(newTestGinContext(), meta)
	require.NoError(t, err)
	assert.Equal(t, "auto", meta.Model)
}

// The API key's model scope gates model resolution for every protocol: a
// model outside the scope is reported as unknown before any resolution work.
// The rejection is still attributed to the requested model in metrics, the
// same way a not-found after resolution is.
func TestPlan_ModelScope_OutOfScopeModelIsNotFound(t *testing.T) {
	resolver := &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/chat/completions", "")}
	enricher := &stubMetricsEnricher{}
	deps := autoPlannerDeps(nil)
	deps.AutoModelSelector = nil
	deps.ModelResolver = resolver
	deps.MetricsEnricher = enricher
	p := NewPlanner(deps)

	c := newTestGinContext()
	httpbase.SetAPIKeyModelScope(c, "model-a,model-b")
	pl, err := p.Plan(c, autoRouteMeta("secret-model"))

	require.Error(t, err)
	assert.Equal(t, types.PlanErrModelNotFound, pl.ErrorCode)
	assert.Zero(t, resolver.resolveCalls, "an out-of-scope model must not be resolved")
	assert.True(t, enricher.called, "the rejection must still be attributed in metrics")
	assert.Equal(t, "secret-model", enricher.modelID)
	assert.Nil(t, enricher.target)
}

func TestPlan_ModelScope_InScopeModelResolves(t *testing.T) {
	resolver := &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/chat/completions", "")}
	deps := autoPlannerDeps(nil)
	deps.AutoModelSelector = nil
	deps.ModelResolver = resolver
	p := NewPlanner(deps)

	c := newTestGinContext()
	httpbase.SetAPIKeyModelScope(c, "model-a,model-b")
	_, err := p.Plan(c, autoRouteMeta("model-b"))

	require.NoError(t, err)
	assert.Equal(t, 1, resolver.resolveCalls)
}

func TestPlan_ModelScope_EmptyScopeIsUnrestricted(t *testing.T) {
	resolver := &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/chat/completions", "")}
	deps := autoPlannerDeps(nil)
	deps.AutoModelSelector = nil
	deps.ModelResolver = resolver
	p := NewPlanner(deps)

	_, err := p.Plan(newTestGinContext(), autoRouteMeta("any-model"))

	require.NoError(t, err)
	assert.Equal(t, 1, resolver.resolveCalls)
}

// Automatic routing replaces the virtual ID with a concrete model before
// resolution, so the scope must be judged against that final choice — an
// "auto" entry in the scope must not open the door to every model.
func TestPlan_ModelScope_AutoRoutedModelIsChecked(t *testing.T) {
	resolver := &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/chat/completions", "")}
	selector := &mockAutoModelSelector{autoID: "auto", decision: &types.AutoRouteDecision{ModelID: "blocked-model"}}
	deps := autoPlannerDeps(nil)
	deps.ModelResolver = resolver
	deps.AutoModelSelector = selector
	p := NewPlanner(deps)

	c := newTestGinContext()
	httpbase.SetAPIKeyModelScope(c, "auto,model-b")
	pl, err := p.Plan(c, autoRouteMeta("auto"))

	require.Error(t, err)
	assert.Equal(t, types.PlanErrModelNotFound, pl.ErrorCode)
	assert.Zero(t, resolver.resolveCalls, "a routed model outside the scope must not be resolved")
}

func TestPlan_ModelScope_AutoAllowedByScopedCandidate(t *testing.T) {
	selector := &mockAutoModelSelector{autoID: "auto", decision: &types.AutoRouteDecision{ModelID: "model-b"}}
	resolver := &mockModelResolver{target: makeResolvedTarget("http://upstream/v1/chat/completions", "")}
	deps := autoPlannerDeps(selector)
	deps.ModelResolver = resolver
	p := NewPlanner(deps)

	c := newTestGinContext()
	httpbase.SetAPIKeyModelScope(c, "model-b")
	meta := autoRouteMeta("auto")
	pl, err := p.Plan(c, meta)

	require.NoError(t, err)
	require.NotNil(t, pl.ModelTarget)
	assert.True(t, selector.called, "the virtual ID need not be repeated in an existing scoped key")
	assert.Equal(t, []string{"model-b"}, selector.gotModelScope)
	assert.Equal(t, 1, resolver.resolveCalls)
	assert.Equal(t, "model-b", meta.Model)
}

func TestPlanAutoReasoningResolvesChatFallbackWireProtocol(t *testing.T) {
	selector := &mockAutoModelSelector{autoID: "auto", decision: &types.AutoRouteDecision{ModelID: "glm-5.1"}}
	_, err := NewPlanner(autoPlannerDeps(selector)).Plan(newTestGinContext(), autoRouteMeta("auto"))
	require.NoError(t, err)
	require.NotNil(t, selector.gotInput.ResolveUpstreamProtocol)
	for _, endpoint := range []string{"https://example.com/v1/responses", "https://example.com/anthropic/messages"} {
		wire, ok := selector.gotInput.ResolveUpstreamProtocol(types.Model{}, common.UpstreamConfig{URL: endpoint, IsFullURL: true})
		require.True(t, ok)
		require.Equal(t, "chat", wire)
	}
}

type rankedTestResolver struct {
	models  []string
	results map[string]error
}

func (r *rankedTestResolver) ResolveModelTarget(_ context.Context, _, modelID string, _ http.Header, _ ResolveOptions) (*types.ModelTarget, error) {
	r.models = append(r.models, modelID)
	if err := r.results[modelID]; err != nil {
		return nil, err
	}
	return makeResolvedTarget("https://upstream.example/v1/chat/completions", ""), nil
}

func TestPlan_RankedFallbacksSkipModelsWithNoAvailableUpstream(t *testing.T) {
	decision := &types.AutoRouteDecision{
		ModelID: "A",
		RankedCandidates: []types.AutoRouteCandidate{
			{ModelID: "A"},
			{ModelID: "B", Unavailable: true},
			{ModelID: "C", Unavailable: true},
			{ModelID: "D"},
			{ModelID: "E", Unavailable: true},
			{ModelID: "F"},
		},
	}
	selector := &mockAutoModelSelector{autoID: "auto", decision: decision}
	resolver := &rankedTestResolver{}
	deps := autoPlannerDeps(selector)
	deps.ModelResolver = resolver
	meta := autoRouteMeta("auto")
	meta.CandidateFilter = func(context.Context, types.Model, common.UpstreamConfig) error { return nil }

	result, err := NewPlanner(deps).Plan(newTestGinContext(), meta)

	require.NoError(t, err)
	require.Equal(t, []string{"A"}, resolver.models)
	require.Equal(t, []types.AutoRouteCandidate{{ModelID: "D"}, {ModelID: "F"}}, result.AutoRoute.Alternates)
}

func TestPlan_RankedCandidatesSkipModelRemovedFromCatalog(t *testing.T) {
	decision := &types.AutoRouteDecision{
		ModelID: "A",
		RankedCandidates: []types.AutoRouteCandidate{
			{ModelID: "A"},
			{ModelID: "B", BenchmarkID: "router-B", Rank: 2},
		},
	}
	selector := &mockAutoModelSelector{autoID: "auto", decision: decision}
	resolver := &rankedTestResolver{results: map[string]error{
		"A": &codedErrStub{code: types.ErrCodeModelNotFound},
	}}
	deps := autoPlannerDeps(selector)
	deps.ModelResolver = resolver
	meta := autoRouteMeta("auto")
	meta.CandidateFilter = func(context.Context, types.Model, common.UpstreamConfig) error { return nil }

	result, err := NewPlanner(deps).Plan(newTestGinContext(), meta)

	require.NoError(t, err)
	require.Equal(t, []string{"A", "B"}, resolver.models)
	require.Equal(t, "B", meta.Model)
	require.Equal(t, "router-B", result.AutoRoute.BenchmarkID)
	require.Equal(t, 2, result.AutoRoute.Rank)
}

func TestPlan_RankedCandidatesAllRemovedFromCatalogKeepNotFound(t *testing.T) {
	decision := &types.AutoRouteDecision{
		ModelID: "A",
		RankedCandidates: []types.AutoRouteCandidate{
			{ModelID: "A"},
			{ModelID: "B"},
		},
	}
	selector := &mockAutoModelSelector{autoID: "auto", decision: decision}
	resolver := &rankedTestResolver{results: map[string]error{
		"A": &codedErrStub{code: types.ErrCodeModelNotFound},
		"B": &codedErrStub{code: types.ErrCodeModelNotFound},
	}}
	deps := autoPlannerDeps(selector)
	deps.ModelResolver = resolver
	meta := autoRouteMeta("auto")
	meta.CandidateFilter = func(context.Context, types.Model, common.UpstreamConfig) error { return nil }

	result, err := NewPlanner(deps).Plan(newTestGinContext(), meta)

	require.Error(t, err)
	require.Equal(t, []string{"A", "B"}, resolver.models)
	require.Equal(t, types.PlanErrModelNotFound, result.ErrorCode)
}

func TestPlan_RankedCandidatesStopAtFirstCompatibleTarget(t *testing.T) {
	candidateFailure := func(code string) error {
		return &CandidateFailure{Err: &codedErrStub{code: code}}
	}
	for _, tt := range []struct {
		name         string
		candidates   []types.AutoRouteCandidate
		failures     map[string]error
		wantModels   []string
		wantCategory types.PlanErrorCategory
	}{
		{
			name: "first three rejected fourth serves request",
			candidates: []types.AutoRouteCandidate{
				{ModelID: "A"}, {ModelID: "B"}, {ModelID: "C"}, {ModelID: "D", BenchmarkID: "router-D", Rank: 4}, {ModelID: "E"},
			},
			failures: map[string]error{
				"A": candidateFailure(types.ErrCodeUpstreamPriorityDenied),
				"B": candidateFailure(types.ErrCodeUnsupportedFeature),
				"C": candidateFailure(types.ErrCodeModelUnavailable),
			},
			wantModels: []string{"A", "B", "C", "D"},
		},
		{
			name:       "compatible unavailable beats incompatible",
			candidates: []types.AutoRouteCandidate{{ModelID: "A"}, {ModelID: "B"}},
			failures: map[string]error{
				"A": candidateFailure(types.ErrCodeUnsupportedFeature),
				"B": candidateFailure(types.ErrCodeModelUnavailable),
			},
			wantModels:   []string{"A", "B"},
			wantCategory: types.PlanErrModelUnavailable,
		},
		{
			name:         "infrastructure failure stops evaluation",
			candidates:   []types.AutoRouteCandidate{{ModelID: "A"}, {ModelID: "B"}},
			failures:     map[string]error{"A": &codedErrStub{code: types.ErrCodeInternal}},
			wantModels:   []string{"A"},
			wantCategory: types.PlanErrInternal,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			decision := &types.AutoRouteDecision{ModelID: "A", RankedCandidates: tt.candidates, Alternates: tt.candidates[1:]}
			selector := &mockAutoModelSelector{autoID: "auto", decision: decision}
			resolver := &rankedTestResolver{results: tt.failures}
			deps := autoPlannerDeps(selector)
			deps.ModelResolver = resolver
			meta := autoRouteMeta("auto")
			meta.CandidateFilter = func(context.Context, types.Model, common.UpstreamConfig) error { return nil }
			result, err := NewPlanner(deps).Plan(newTestGinContext(), meta)
			require.Equal(t, tt.wantModels, resolver.models)
			require.True(t, selector.gotInput.ResolveRankedCandidates)
			if tt.wantCategory != types.PlanErrUnknown {
				require.Error(t, err)
				require.Equal(t, tt.wantCategory, result.ErrorCode)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "D", meta.Model)
			require.Equal(t, "router-D", result.AutoRoute.BenchmarkID)
			require.Equal(t, 4, result.AutoRoute.Rank)
			require.Equal(t, []types.AutoRouteCandidate{{ModelID: "E"}}, result.AutoRoute.Alternates)
		})
	}
}
