package component

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/component/router"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/store/database"
	common "opencsg.com/csghub-server/common/types"
)

type inferenceTestStore struct {
	cfg   atomic.Pointer[database.LLMConfig]
	loads atomic.Int32
	grant atomic.Bool
}

func (s *inferenceTestStore) GetInferenceModelConfig(context.Context, string) (*database.LLMConfig, error) {
	s.loads.Add(1)
	return s.cfg.Load(), nil
}

func (s *inferenceTestStore) InferenceModelAccess(_ context.Context, id int64, caller *common.GatewayWhitelistCaller) (map[int64]common.InferenceDeploymentAccess, error) {
	cfg := s.cfg.Load()
	if cfg == nil || cfg.ID != id || !cfg.Enabled {
		return nil, nil
	}
	if !caller.Bypass && cfg.AccessPolicy == common.LLMAccessPolicyWhitelist && (!s.grant.Load() || caller.NamespaceUUID != "granted") {
		return nil, nil
	}
	access := make(map[int64]common.InferenceDeploymentAccess)
	for _, u := range cfg.Upstreams {
		if u.Source == common.UpstreamSourceCSGHubDeploy && u.Metadata != nil && u.Metadata.InternalModelInfo != nil {
			access[u.ID] = common.InferenceDeploymentAccess{Enabled: u.Enabled, Info: *u.Metadata.InternalModelInfo}
		}
	}
	return access, nil
}

type inferenceTestAvailability struct{ down atomic.Bool }

func (l *inferenceTestAvailability) GetHealthState(context.Context, int64) (*types.ProviderHealthStatus, error) {
	state := types.HealthStateHealthy
	if l.down.Load() {
		state = types.HealthStateUnhealthy
	}
	return &types.ProviderHealthStatus{HealthState: state}, nil
}

func (l *inferenceTestAvailability) GetCircuitState(context.Context, int64) (*types.ProviderCircuitStatus, error) {
	state := types.CircuitStateClosed
	if l.down.Load() {
		state = types.CircuitStateOpen
	}
	return &types.ProviderCircuitStatus{CircuitState: state}, nil
}

func newTestInferenceModelCache() (*inferenceModelCache, *inferenceTestStore, *inferenceTestAvailability) {
	store := &inferenceTestStore{}
	store.cfg.Store(&database.LLMConfig{
		ID: 7, Enabled: true, ModelName: "model",
		Metadata: map[string]any{"nested": []any{map[string]any{"name": "first"}}},
		Upstreams: []database.Upstream{{
			ID: 1, Enabled: true, HealthCheckEnabled: true, CircuitBreakerEnabled: true,
			AuthHeader: "old", Weight: 1, Tags: map[string]string{"region": "a"},
		}},
	})
	live := &inferenceTestAvailability{}
	return &inferenceModelCache{
		component: &openaiComponentImpl{}, store: store, live: live,
		ttl: time.Minute, models: make(map[string]*inferenceModelSnapshot),
	}, store, live
}

func TestInferenceModelCacheConcurrentReadersOwnTheirModels(t *testing.T) {
	c, store, _ := newTestInferenceModelCache()
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			m, err := c.resolve(context.Background(), "model", &common.GatewayWhitelistCaller{})
			if !assertInferenceModel(t, m, err) {
				return
			}
			m.Endpoint = "changed"
			m.Upstreams[0].Tags["region"] = "changed"
			m.Metadata["nested"].([]any)[0].(map[string]any)["name"] = "changed"
		})
	}
	wg.Wait()
	m, err := c.resolve(context.Background(), "model", &common.GatewayWhitelistCaller{})
	require.NoError(t, err)
	require.Equal(t, "a", m.Upstreams[0].Tags["region"])
	require.Equal(t, "first", m.Metadata["nested"].([]any)[0].(map[string]any)["name"])
	require.Equal(t, int32(1), store.loads.Load())
}

func assertInferenceModel(t *testing.T, m *types.Model, err error) bool {
	t.Helper()
	if err == nil && m != nil {
		return true
	}
	t.Errorf("resolve model: result %v, error %v", m, err)
	return false
}

func TestInferenceModelCacheChecksCallerAndRevocation(t *testing.T) {
	c, store, _ := newTestInferenceModelCache()
	cfg := store.cfg.Load()
	cfg.AccessPolicy = common.LLMAccessPolicyWhitelist
	cfg.Upstreams[0].Source = common.UpstreamSourceCSGHubDeploy
	cfg.Upstreams[0].Metadata = &common.UpstreamMetadata{
		InternalModelInfo: &common.InternalModelInfo{OwnerUUID: "owner", SvcType: common.InferenceType},
	}
	store.grant.Store(true)
	ctx := context.Background()
	owner := &common.GatewayWhitelistCaller{NsUUID: "owner", NamespaceUUID: "granted"}
	model, err := c.resolve(ctx, "model", owner)
	require.NoError(t, err)
	require.NotNil(t, model)
	for _, caller := range []*common.GatewayWhitelistCaller{
		{NsUUID: "other", NamespaceUUID: "granted"},
		{NsUUID: "owner", NamespaceUUID: "denied"},
		{NsUUID: "other", Bypass: true},
	} {
		model, err := c.resolve(ctx, "model", caller)
		require.NoError(t, err)
		require.Nil(t, model)
	}
	store.grant.Store(false)
	model, err = c.resolve(ctx, "model", owner)
	require.NoError(t, err)
	require.Nil(t, model)
	require.Equal(t, int32(1), store.loads.Load())
}

func TestInferenceModelCacheLiveStateAndInvalidation(t *testing.T) {
	c, store, live := newTestInferenceModelCache()
	ctx := context.Background()
	caller := &common.GatewayWhitelistCaller{}
	model, err := c.resolve(ctx, "model", caller)
	require.NoError(t, err)
	require.False(t, types.IsUpstreamCircuitOpen(model.Upstreams[0]))
	live.down.Store(true)
	model, err = c.resolve(ctx, "model", caller)
	require.NoError(t, err)
	require.True(t, types.IsUpstreamCircuitOpen(model.Upstreams[0]))
	require.True(t, types.IsUpstreamUnhealthy(model.Upstreams[0]))
	require.Equal(t, int32(1), store.loads.Load())

	cfg := *store.cfg.Load()
	cfg.Upstreams = append([]database.Upstream(nil), cfg.Upstreams...)
	cfg.Upstreams[0].AuthHeader = "rotated"
	cfg.Upstreams[0].Weight = 3
	store.cfg.Store(&cfg)
	c.invalidate("model")
	model, err = c.resolve(ctx, "model", caller)
	require.NoError(t, err)
	require.Equal(t, "rotated", model.Upstreams[0].AuthHeader)
	require.Equal(t, 3, model.Upstreams[0].Weight)

	disabled := cfg
	disabled.Enabled = false
	store.cfg.Store(&disabled)
	c.invalidate("")
	model, err = c.resolve(ctx, "model", caller)
	require.NoError(t, err)
	require.Nil(t, model)
}

func BenchmarkInferenceModelCacheHit(b *testing.B) {
	c, _, _ := newTestInferenceModelCache()
	caller := &common.GatewayWhitelistCaller{}
	for b.Loop() {
		_, _ = c.resolve(context.Background(), "model", caller)
	}
}

func TestInferenceModelCachePolicyChangesWithoutInvalidation(t *testing.T) {
	c, store, _ := newTestInferenceModelCache()
	ctx := context.Background()
	caller := &common.GatewayWhitelistCaller{NamespaceUUID: "denied"}
	model, err := c.resolve(ctx, "model", caller)
	require.NoError(t, err)
	require.NotNil(t, model)

	restricted := *store.cfg.Load()
	restricted.AccessPolicy = common.LLMAccessPolicyWhitelist
	store.cfg.Store(&restricted)
	model, err = c.resolve(ctx, "model", caller)
	require.NoError(t, err)
	require.Nil(t, model)

	caller.Bypass = true
	model, err = c.resolve(ctx, "model", caller)
	require.NoError(t, err)
	require.NotNil(t, model)

	disabled := restricted
	disabled.AccessPolicy = common.LLMAccessPolicyPublic
	disabled.Enabled = false
	store.cfg.Store(&disabled)
	for _, bypass := range []bool{true, false} {
		caller.Bypass = bypass
		model, err = c.resolve(ctx, "model", caller)
		require.NoError(t, err)
		require.Nil(t, model)
	}
	require.Equal(t, int32(1), store.loads.Load())
}

func TestInferenceModelCacheDeploymentChangesWithoutInvalidation(t *testing.T) {
	c, store, _ := newTestInferenceModelCache()
	update := func(id int64, info common.InternalModelInfo) {
		cfg := *store.cfg.Load()
		cfg.Upstreams = []database.Upstream{{ID: id, Source: common.UpstreamSourceCSGHubDeploy, Enabled: true,
			Metadata: &common.UpstreamMetadata{InternalModelInfo: &info}}}
		store.cfg.Store(&cfg)
	}
	resolve := func(ns string) *types.Model {
		t.Helper()
		m, err := c.resolve(context.Background(), "model", &common.GatewayWhitelistCaller{NsUUID: ns, Bypass: true})
		require.NoError(t, err)
		return m
	}
	info := common.InternalModelInfo{SvcType: common.InferenceType, SecureLevel: common.EndpointPublic, OwnerUUID: "old"}
	update(1, info)
	public := resolve("other")
	require.NotNil(t, public)
	info.SecureLevel = common.EndpointPrivate
	update(1, info)
	require.Nil(t, resolve("other"))
	require.NotNil(t, resolve("old"))
	info.OwnerUUID = "new"
	update(1, info)
	require.Nil(t, resolve("old"))
	current := resolve("new")
	require.NotNil(t, current)
	require.Equal(t, "new", current.OwnerUUID)
	require.Equal(t, "new", current.Upstreams[0].Metadata.InternalModelInfo.OwnerUUID)
	require.Equal(t, "old", public.Upstreams[0].Metadata.InternalModelInfo.OwnerUUID)
	info.OwnerUUID = ""
	update(1, info)
	require.Nil(t, resolve(""))
	info.SvcType = common.ServerlessType
	update(1, info)
	require.NotNil(t, resolve("other"))
	update(2, info)
	require.Nil(t, resolve("other"))
	require.Equal(t, int32(1), store.loads.Load())
}

func TestInferenceModelCacheRequiresAccessToEveryDeployment(t *testing.T) {
	c, store, _ := newTestInferenceModelCache()
	cfg := store.cfg.Load()
	for _, id := range []int64{2, 3} {
		cfg.Upstreams = append(cfg.Upstreams, database.Upstream{ID: id, Enabled: true, Source: common.UpstreamSourceCSGHubDeploy,
			Metadata: &common.UpstreamMetadata{InternalModelInfo: &common.InternalModelInfo{OwnerUUID: "owner", SvcType: common.InferenceType}}})
	}
	caller := &common.GatewayWhitelistCaller{NsUUID: "owner"}
	model, err := c.resolve(context.Background(), "model", caller)
	require.NoError(t, err)
	require.NotNil(t, model)

	changed := *cfg
	changed.Upstreams = append([]database.Upstream(nil), cfg.Upstreams...)
	changed.Upstreams[2].Metadata = &common.UpstreamMetadata{InternalModelInfo: &common.InternalModelInfo{OwnerUUID: "other", SvcType: common.InferenceType}}
	store.cfg.Store(&changed)
	model, err = c.resolve(context.Background(), "model", caller)
	require.NoError(t, err)
	require.Nil(t, model)

	removed := changed
	removed.Upstreams = changed.Upstreams[:2]
	store.cfg.Store(&removed)
	model, err = c.resolve(context.Background(), "model", caller)
	require.NoError(t, err)
	require.Nil(t, model)
	require.Equal(t, int32(1), store.loads.Load())
}

func TestInferenceModelCacheDeploymentEnabledWithoutInvalidation(t *testing.T) {
	c, store, _ := newTestInferenceModelCache()
	deploy := func(id int64, url string, enabled bool) database.Upstream {
		return database.Upstream{
			ID: id, URL: url, ModelName: "model", Source: common.UpstreamSourceCSGHubDeploy, Enabled: enabled,
			Metadata: &common.UpstreamMetadata{InternalModelInfo: &common.InternalModelInfo{SvcType: common.ServerlessType}},
		}
	}
	resolve := func(primary, fallback bool) *types.Model {
		t.Helper()
		cfg := *store.cfg.Load()
		cfg.Upstreams = []database.Upstream{deploy(1, "https://primary", primary), deploy(2, "https://fallback", fallback)}
		store.cfg.Store(&cfg)
		model, err := c.resolve(context.Background(), "model", &common.GatewayWhitelistCaller{})
		require.NoError(t, err)
		require.NotNil(t, model)
		return model
	}
	first := resolve(true, true)
	require.Equal(t, "https://primary", first.Endpoint)

	second := resolve(false, true)
	require.False(t, second.Upstreams[0].Enabled)
	require.Equal(t, "https://fallback", second.Endpoint)
	candidates := router.NormalizeEnabledUpstreams(second.Upstreams)
	require.Len(t, candidates, 1)
	require.Equal(t, int64(2), candidates[0].ID)

	stopped := resolve(false, false)
	require.Empty(t, stopped.Endpoint)
	require.Empty(t, router.NormalizeEnabledUpstreams(stopped.Upstreams))
	require.True(t, first.Upstreams[0].Enabled)
	require.True(t, second.Upstreams[1].Enabled)
	require.True(t, c.models["model"].model.Upstreams[0].Enabled)

	restarted := resolve(true, false)
	require.Equal(t, "https://primary", restarted.Endpoint)
	require.False(t, stopped.Upstreams[0].Enabled)
	require.Equal(t, int32(1), store.loads.Load())
}
