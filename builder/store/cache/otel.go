package cache

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/redis/go-redis/extra/redisotel/v9"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"
	"opencsg.com/csghub-server/builder/instrumentation"
	"opencsg.com/csghub-server/common/config"
)

// ErrInvalidSentinelConfig is returned when Redis Sentinel mode is enabled
// without at least one valid Sentinel address.
var ErrInvalidSentinelConfig = errors.New("redis sentinel mode enabled without valid sentinel addresses")

// newBoundedRedisClient creates a bounded, non-retrying Redis client (standalone or
// Sentinel failover) honoring context deadlines and attaching redisotel tracing when enabled.
func newBoundedRedisClient(cfg *config.Config, timeout time.Duration) (*redis.Client, error) {
	if cfg == nil {
		client := redis.NewClient(&redis.Options{
			MaxRetries:            -1,
			DialTimeout:           timeout,
			ReadTimeout:           timeout,
			WriteTimeout:          timeout,
			ContextTimeoutEnabled: true,
		})
		instrumentRedisClient(client, instrumentation.IsOTelEnabled(nil))
		return client, nil
	}
	var client *redis.Client
	if cfg.Redis.SentinelMode {
		sentinelAddrs, err := validateSentinelAddrs(parseSentinelAddrs(cfg.Redis.SentinelEndpoint))
		if err != nil {
			return nil, err
		}
		client = redis.NewFailoverClient(&redis.FailoverOptions{
			MasterName:            cfg.Redis.SentinelMaster,
			SentinelAddrs:         sentinelAddrs,
			Username:              cfg.Redis.User,
			Password:              cfg.Redis.Password,
			MaxRetries:            -1,
			MinIdleConns:          cfg.Redis.MinIdleConnections,
			DialTimeout:           timeout,
			ReadTimeout:           timeout,
			WriteTimeout:          timeout,
			ContextTimeoutEnabled: true,
		})
	} else {
		client = redis.NewClient(&redis.Options{
			Addr:                  cfg.Redis.Endpoint,
			Username:              cfg.Redis.User,
			Password:              cfg.Redis.Password,
			MaxRetries:            -1,
			MinIdleConns:          cfg.Redis.MinIdleConnections,
			DialTimeout:           timeout,
			ReadTimeout:           timeout,
			WriteTimeout:          timeout,
			ContextTimeoutEnabled: true,
		})
	}
	instrumentRedisClient(client, instrumentation.IsOTelEnabled(cfg))
	return client, nil
}

// RedisConfigFromAppConfig converts application Redis and OTel settings into a RedisConfig.
func RedisConfigFromAppConfig(cfg *config.Config) RedisConfig {
	if cfg == nil {
		return RedisConfig{}
	}
	tracingEnabled := instrumentation.IsOTelEnabled(cfg)
	return RedisConfig{
		Addr:           cfg.Redis.Endpoint,
		Username:       cfg.Redis.User,
		Password:       cfg.Redis.Password,
		MaxRetries:     cfg.Redis.MaxRetries,
		MinIdleConns:   cfg.Redis.MinIdleConnections,
		SentinelMode:   cfg.Redis.SentinelMode,
		SentinelMaster: cfg.Redis.SentinelMaster,
		SentinelAddrs:  parseSentinelAddrs(cfg.Redis.SentinelEndpoint),
		EnableTracing:  &tracingEnabled,
	}
}

func parseSentinelAddrs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return normalizeSentinelAddrs(strings.Split(raw, ","))
}

func normalizeSentinelAddrs(raw []string) []string {
	addrs := make([]string, 0, len(raw))
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			if addr := strings.TrimSpace(part); addr != "" {
				addrs = append(addrs, addr)
			}
		}
	}
	if len(addrs) == 0 {
		return nil
	}
	return addrs
}

func validateSentinelAddrs(addrs []string) ([]string, error) {
	normalized := normalizeSentinelAddrs(addrs)
	if len(normalized) == 0 {
		return nil, ErrInvalidSentinelConfig
	}
	return normalized, nil
}

func shouldEnableTracing(explicit *bool) bool {
	if explicit != nil {
		return *explicit
	}
	return instrumentation.IsTracingEnabled()
}

// instrumentRedisClient attaches the redisotel/v9 tracing hook when OTel is enabled.
// DB statement capture is disabled and raw Redis error strings are scrubbed into stable
// error categories so sensitive keys/values and Lua script bodies never leak into traces.
func instrumentRedisClient(client redis.UniversalClient, enabled bool) {
	if client == nil || !enabled {
		return
	}
	if err := redisotel.InstrumentTracing(
		client,
		redisotel.WithDBStatement(false),
		redisotel.WithTracerProvider(newSanitizedRedisTracerProvider(otel.GetTracerProvider())),
	); err != nil {
		slog.Warn("failed to instrument redis client with otel tracing", slog.Any("error", err))
	}
}

type sanitizedRedisTracerProvider struct {
	oteltrace.TracerProvider
}

func newSanitizedRedisTracerProvider(tp oteltrace.TracerProvider) oteltrace.TracerProvider {
	return &sanitizedRedisTracerProvider{TracerProvider: tp}
}

func (p *sanitizedRedisTracerProvider) Tracer(name string, options ...oteltrace.TracerOption) oteltrace.Tracer {
	return &sanitizedRedisTracer{Tracer: p.TracerProvider.Tracer(name, options...)}
}

type sanitizedRedisTracer struct {
	oteltrace.Tracer
}

func (t *sanitizedRedisTracer) Start(ctx context.Context, spanName string, opts ...oteltrace.SpanStartOption) (context.Context, oteltrace.Span) {
	ctx, span := t.Tracer.Start(ctx, spanName, opts...)
	return ctx, &sanitizedRedisSpan{Span: span}
}

type sanitizedRedisSpan struct {
	oteltrace.Span
	lastErrCategory string
}

func (s *sanitizedRedisSpan) RecordError(err error, options ...oteltrace.EventOption) {
	if err == nil {
		return
	}
	category := classifyRedisError(err)
	s.lastErrCategory = category
	s.Span.SetAttributes(attribute.String("error.type", category))
	s.Span.RecordError(errors.New(category), options...)
}

func (s *sanitizedRedisSpan) SetStatus(code otelcodes.Code, description string) {
	if code == otelcodes.Error {
		category := s.lastErrCategory
		if category == "" {
			category = "redis_error"
		}
		s.Span.SetStatus(code, category)
		return
	}
	s.Span.SetStatus(code, description)
}

func classifyRedisError(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "context_deadline_exceeded"
	case errors.Is(err, context.Canceled):
		return "context_canceled"
	case errors.Is(err, redis.TxFailedErr):
		return "redis_tx_failed"
	case errors.Is(err, redis.ErrClosed):
		return "redis_client_closed"
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return "redis_timeout"
		}
		return "redis_network_error"
	}
	var redisErr redis.Error
	if errors.As(err, &redisErr) {
		prefix, _, _ := strings.Cut(strings.TrimSpace(redisErr.Error()), " ")
		switch strings.ToUpper(prefix) {
		case "NOSCRIPT":
			return "redis_noscript"
		case "WRONGTYPE":
			return "redis_wrongtype"
		case "NOAUTH", "WRONGPASS":
			return "redis_auth_error"
		case "NOPERM":
			return "redis_permission_error"
		case "OOM":
			return "redis_oom"
		case "LOADING":
			return "redis_loading"
		case "READONLY":
			return "redis_readonly"
		case "BUSY":
			return "redis_busy"
		case "CLUSTERDOWN":
			return "redis_clusterdown"
		case "MOVED", "ASK", "TRYAGAIN":
			return "redis_cluster_redirect"
		case "CROSSSLOT":
			return "redis_crossslot"
		case "EXECABORT":
			return "redis_execabort"
		default:
			return "redis_command_error"
		}
	}
	return "redis_error"
}
