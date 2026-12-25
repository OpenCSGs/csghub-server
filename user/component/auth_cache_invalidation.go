package component

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

const authCacheInvalidationPublishTimeout = 500 * time.Millisecond

type authCacheRedisKey struct {
	endpoint string
	user     string
}

var (
	authCacheRedisMu      sync.Mutex
	authCacheRedisClients = map[authCacheRedisKey]cache.RedisClient{}
	defaultAuthCacheRedis cache.RedisClient
)

// sharedAuthCacheInvalidationClient returns a process-shared auto-reconnecting
// Redis client for best-effort auth cache invalidation publishing, avoiding
// per-instance connection leaks. Even if the initial Ping fails at startup, the
// returned auto-reconnecting client is retained so publishing recovers once
// Redis becomes reachable.
func sharedAuthCacheInvalidationClient(cfg *config.Config) cache.RedisClient {
	if cfg == nil || cfg.Redis.Endpoint == "" {
		return nil
	}
	key := authCacheRedisKey{endpoint: cfg.Redis.Endpoint, user: cfg.Redis.User}

	authCacheRedisMu.Lock()
	defer authCacheRedisMu.Unlock()
	if existing, ok := authCacheRedisClients[key]; ok {
		return existing
	}
	rc, err := cache.NewAutoReconnectCache(context.Background(), cache.RedisConfig{
		Addr:     cfg.Redis.Endpoint,
		Username: cfg.Redis.User,
		Password: cfg.Redis.Password,
	})
	if err != nil {
		slog.Warn("initial redis ping failed for auth cache invalidation publisher; retaining auto-reconnect client",
			slog.Any("error", err))
	}
	if rc == nil {
		return nil
	}
	authCacheRedisClients[key] = rc
	if defaultAuthCacheRedis == nil {
		defaultAuthCacheRedis = rc
	}
	return rc
}

// publishAuthCacheInvalidation broadcasts a best-effort invalidation event to
// AIGateway replicas after a credential, account status, or routing-tag change.
// Failures are logged and never fail the already-committed database mutation.
func publishAuthCacheInvalidation(ctx context.Context, rc cache.RedisClient, event types.AuthCacheInvalidationEvent) {
	if rc == nil {
		return
	}
	payload, err := json.Marshal(event)
	if err != nil {
		slog.WarnContext(ctx, "failed to marshal auth cache invalidation event",
			slog.String("kind", string(event.Kind)), slog.Any("error", err))
		return
	}
	pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), authCacheInvalidationPublishTimeout)
	defer cancel()
	if err := rc.Publish(pubCtx, types.AuthCacheInvalidationChannel, string(payload)); err != nil {
		slog.WarnContext(ctx, "failed to publish auth cache invalidation event",
			slog.String("kind", string(event.Kind)), slog.Any("error", err))
	}
}
