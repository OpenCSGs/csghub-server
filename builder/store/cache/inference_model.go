package cache

import (
	"context"
	"log/slog"
	"time"

	"opencsg.com/csghub-server/common/config"
)

const InferenceModelInvalidationChannel = "aigateway:inference-model:invalidate"

type InferenceModelInvalidator struct {
	redis RedisClient
}

// NewInferenceModelInvalidator provides best-effort cross-replica invalidation.
// Redis outages fall back to each gateway's short cache TTL.
func NewInferenceModelInvalidator(cfg *config.Config) InferenceModelInvalidator {
	if cfg.Redis.Endpoint == "" && !cfg.Redis.SentinelMode {
		return InferenceModelInvalidator{}
	}
	client, err := newRedisClient(RedisConfigFromAppConfig(cfg))
	if err != nil {
		slog.Warn("configure inference model invalidation", "error", err)
		return InferenceModelInvalidator{}
	}
	return InferenceModelInvalidator{redis: newCacheFromClient(client)}
}

// Invalidate sends a model name or an empty string to clear every model. Bulk
// changes and writers without a model name use the empty string.
func (p InferenceModelInvalidator) Invalidate(ctx context.Context, model string) {
	if p.redis == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 200*time.Millisecond)
	defer cancel()
	if err := p.redis.Publish(ctx, InferenceModelInvalidationChannel, model); err != nil {
		slog.WarnContext(ctx, "invalidate inference model cache", "error", err)
	}
}
