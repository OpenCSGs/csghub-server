package component

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	redisgo "github.com/redis/go-redis/v9"

	"golang.org/x/sync/singleflight"
	"opencsg.com/csghub-server/aigateway/component/router"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	common "opencsg.com/csghub-server/common/types"
)

// inferenceModelConfigStore deliberately separates static loading from the
// caller's grant check. A shared flight never contains a caller's identity.
type inferenceModelConfigStore interface {
	GetInferenceModelConfig(context.Context, string) (*database.LLMConfig, error)
	InferenceModelAccess(context.Context, int64, *common.GatewayWhitelistCaller) (map[int64]common.InferenceDeploymentAccess, error)
}

type InferenceAvailability interface {
	GetHealthState(context.Context, int64) (*types.ProviderHealthStatus, error)
	GetCircuitState(context.Context, int64) (*types.ProviderCircuitStatus, error)
}

type inferenceModelSnapshot struct {
	model   types.Model
	id      int64
	expires time.Time
}

type inferenceModelCache struct {
	component *openaiComponentImpl
	store     inferenceModelConfigStore
	live      InferenceAvailability
	ttl       time.Duration
	mu        sync.Mutex
	models    map[string]*inferenceModelSnapshot
	version   uint64
	flights   singleflight.Group
	cancel    context.CancelFunc
}

const maxInferenceModels = 2048

// StartInferenceModelCache attaches the cache to the inference handler's
// lifetime. A handler without a live availability source uses the DB path.
func (m *openaiComponentImpl) StartInferenceModelCache(ttl time.Duration, live InferenceAvailability) {
	store, ok := m.extllmStore.(inferenceModelConfigStore)
	if !ok || ttl <= 0 || live == nil {
		return
	}
	cache := &inferenceModelCache{
		component: m, store: store, live: live, ttl: ttl,
		models: make(map[string]*inferenceModelSnapshot),
	}
	m.inferenceModels = cache
	ctx, cancel := context.WithCancel(context.Background())
	cache.cancel = cancel
	go cache.listen(ctx, m.modelListCache)
}

func (m *openaiComponentImpl) StopInferenceModelCache() {
	if c := m.inferenceModels; c != nil && c.cancel != nil {
		c.cancel()
	}
}

func (c *inferenceModelCache) invalidate(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.version++
	if name == "" {
		clear(c.models)
	} else {
		delete(c.models, name)
	}
}

func (c *inferenceModelCache) listen(ctx context.Context, redis cache.RedisClient) {
	if redis == nil {
		return
	}
	for ctx.Err() == nil {
		sub, err := redis.PSubscribe(ctx, cache.InferenceModelInvalidationChannel)
		if err == nil {
			c.invalidate("")
			c.consumeInvalidations(ctx, sub)
			_ = sub.Close()
		} else {
			slog.WarnContext(ctx, "subscribe to inference model invalidations", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (c *inferenceModelCache) consumeInvalidations(ctx context.Context, sub *redisgo.PubSub) {
	messages := sub.ChannelWithSubscriptions()
	for {
		select {
		case <-ctx.Done():
			return
		case item, ok := <-messages:
			if !ok {
				return
			}
			switch msg := item.(type) {
			case *redisgo.Subscription:
				// The stream may have lost updates while disconnected.
				c.invalidate("")
			case *redisgo.Message:
				c.invalidate(msg.Payload)
			}
		}
	}
}

func (c *inferenceModelCache) resolve(ctx context.Context, name string, caller *common.GatewayWhitelistCaller) (*types.Model, error) {
	snapshot, err := c.lookup(ctx, name)
	if err != nil || snapshot == nil {
		return nil, err
	}
	access, err := c.store.InferenceModelAccess(ctx, snapshot.id, caller)
	if err != nil || access == nil {
		return nil, err
	}
	model := cloneInferenceModel(snapshot.model)
	if !c.applyDeploymentAccess(ctx, &model, access, caller.NsUUID) {
		return nil, nil
	}
	c.overlayAvailability(ctx, model.Upstreams)
	return &model, nil
}

// Check every cached deployment before routing, including for whitelist bypass.
// Reject changed membership until the static snapshot is refreshed.
func (c *inferenceModelCache) applyDeploymentAccess(ctx context.Context, model *types.Model, access map[int64]common.InferenceDeploymentAccess, caller string) bool {
	seen := 0
	var checkedShared map[int64]bool
	for i := range model.Upstreams {
		u := &model.Upstreams[i]
		if u.Source != common.UpstreamSourceCSGHubDeploy {
			continue
		}
		deployment, ok := access[u.ID]
		info := deployment.Info
		if !ok || u.Metadata == nil || !c.canAccessDeployment(ctx, &info, caller, &checkedShared) {
			return false
		}
		u.Enabled = deployment.Enabled
		u.Metadata.InternalModelInfo = &info
		if seen == 0 {
			model.OwnerUUID = info.OwnerUUID
			model.OwnerUsername = info.OwnerUsername
			model.OwnerNamespace = info.OwnerNamespace
			model.OwnerType = info.OwnerType
			model.SvcType = info.SvcType
			model.Metadata[types.MetaKeyLLMType] = common.ProviderTypeFromDeployType(info.SvcType)
		}
		seen++
	}
	if seen != len(access) {
		return false
	}
	if seen > 0 {
		// Clear the cached fallback endpoint when the last deployment stops.
		model.Endpoint = router.FirstEnabledUpstream(model.Upstreams)
	}
	return true
}

func (c *inferenceModelCache) canAccessDeployment(
	ctx context.Context,
	info *common.InternalModelInfo,
	caller string,
	checkedShared *map[int64]bool,
) bool {
	if deploymentVisible(info, caller) {
		return true
	}
	if c.component == nil {
		return false
	}
	if *checkedShared != nil {
		if allowed, ok := (*checkedShared)[info.SourceDeployID]; ok {
			return allowed
		}
	}
	allowed := c.component.hasSharedEndpointAccess(ctx, info, caller)
	if *checkedShared == nil {
		*checkedShared = make(map[int64]bool, 1)
	}
	(*checkedShared)[info.SourceDeployID] = allowed
	return allowed
}

func (c *inferenceModelCache) lookup(ctx context.Context, name string) (*inferenceModelSnapshot, error) {
	for {
		c.mu.Lock()
		hit, version := c.models[name], c.version
		c.mu.Unlock()
		if hit != nil && time.Now().Before(hit.expires) {
			return hit, nil
		}

		// A completed write invalidates the generation, including a flight
		// that began before the mutation committed.
		key := fmt.Sprintf("%d:%s", version, name)
		result := c.flights.DoChan(key, func() (any, error) {
			loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), types.LookupTimeout)
			defer cancel()
			return c.load(loadCtx, name, version)
		})
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-result:
			if errors.Is(r.Err, errInferenceModelInvalidated) {
				continue
			}
			if r.Err != nil {
				return nil, r.Err
			}
			return r.Val.(*inferenceModelSnapshot), nil
		}
	}
}

var errInferenceModelInvalidated = errors.New("inference model invalidated during load")

func (c *inferenceModelCache) load(ctx context.Context, name string, version uint64) (*inferenceModelSnapshot, error) {
	c.mu.Lock()
	hit, currentVersion := c.models[name], c.version
	c.mu.Unlock()
	if currentVersion != version {
		return nil, errInferenceModelInvalidated
	}
	// A preceding flight may have completed before this one joined.
	if hit != nil && time.Now().Before(hit.expires) {
		return hit, nil
	}

	cfg, err := c.store.GetInferenceModelConfig(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("load inference model %q: %w", name, err)
	}
	if cfg == nil || !cfg.Enabled {
		return nil, nil
	}
	snapshot := &inferenceModelSnapshot{id: cfg.ID}
	var owner string
	for _, u := range cfg.Upstreams {
		if u.Source != common.UpstreamSourceCSGHubDeploy {
			continue
		}
		if u.Metadata != nil && u.Metadata.InternalModelInfo != nil {
			info := u.Metadata.InternalModelInfo
			owner = info.OwnerUUID
		}
		break
	}
	model, ok := c.component.llmConfigToModel(ctx, cfg, owner)
	if !ok {
		return nil, nil
	}
	models, priceErr := c.component.enrichModelsWithBasePrice(ctx, []types.Model{model})
	snapshot.model = models[0]
	now := time.Now()
	snapshot.expires = now.Add(c.ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.version != version {
		return nil, errInferenceModelInvalidated
	}
	// Preserve the existing soft failure without caching a transient price
	// error, which would delay recovery after the price store comes back.
	if priceErr == nil && ctx.Err() == nil {
		if len(c.models) >= maxInferenceModels {
			for id, old := range c.models {
				if !now.Before(old.expires) {
					delete(c.models, id)
				}
			}
			if len(c.models) >= maxInferenceModels {
				for id := range c.models {
					delete(c.models, id)
					break
				}
			}
		}
		c.models[name] = snapshot
	}
	return snapshot, nil
}

func (c *inferenceModelCache) overlayAvailability(ctx context.Context, upstreams []common.UpstreamConfig) {
	for i := range upstreams {
		u := &upstreams[i]
		if !u.Enabled {
			continue
		}
		if u.HealthCheckEnabled {
			if state, err := c.live.GetHealthState(ctx, u.ID); err == nil && state != nil {
				u.HealthState = string(state.HealthState)
			}
		}
		if u.CircuitBreakerEnabled {
			if state, err := c.live.GetCircuitState(ctx, u.ID); err == nil && state != nil {
				u.CircuitState = string(state.CircuitState)
			}
		}
	}
}
