package cache

import (
	"context"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	otelcodes "go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"opencsg.com/csghub-server/builder/instrumentation"
	"opencsg.com/csghub-server/common/config"
)

func setupTestTracer(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	oldProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(oldProvider)
		_ = provider.Shutdown(context.Background())
	})
	return exporter
}

func TestNewCache_OTelEnabledRecordsSpansWithoutDBStatementOrScriptLeak(t *testing.T) {
	exporter := setupTestTracer(t)
	mr := miniredis.RunT(t)

	enabled := true
	rc, err := NewCache(context.Background(), RedisConfig{
		Addr:          mr.Addr(),
		EnableTracing: &enabled,
	})
	require.NoError(t, err)

	exporter.Reset()
	parentCtx, parentSpan := otel.Tracer("test").Start(context.Background(), "parent.request")
	secretKey := "secret:token:sk-very-sensitive-credential"
	secretVal := "super-secret-value-12345"
	largeLuaScript := "local secret_marker = 'LARGE_LUA_SCRIPT_BODY_" + strings.Repeat("x", 256) + "'\nreturn redis.call('GET', KEYS[1])"

	require.NoError(t, rc.Set(parentCtx, secretKey, secretVal))
	got, err := rc.Get(parentCtx, secretKey)
	require.NoError(t, err)
	require.Equal(t, secretVal, got)

	scriptRes, err := rc.RunScript(parentCtx, largeLuaScript, []string{secretKey})
	require.NoError(t, err)
	require.Equal(t, secretVal, scriptRes)

	_, err = rc.Pipelined(parentCtx, func(pipe redis.Pipeliner) error {
		pipe.Set(parentCtx, secretKey, secretVal, 0)
		pipe.Get(parentCtx, secretKey)
		return nil
	})
	require.NoError(t, err)
	parentSpan.End()

	spans := exporter.GetSpans()
	require.NotEmpty(t, spans)

	parentTraceID := parentSpan.SpanContext().TraceID()
	parentSpanID := parentSpan.SpanContext().SpanID()
	seenNames := make(map[string]bool)
	for _, sp := range spans {
		if sp.Name == "parent.request" {
			continue
		}
		seenNames[sp.Name] = true
		require.Equal(t, parentTraceID, sp.SpanContext.TraceID(), "span %s must share caller trace ID", sp.Name)
		require.Equal(t, parentSpanID, sp.Parent.SpanID(), "span %s must attach to parent span", sp.Name)
		require.NotContains(t, sp.Name, secretKey)
		require.NotContains(t, sp.Name, secretVal)
		require.NotContains(t, sp.Name, "LARGE_LUA_SCRIPT_BODY")
		for _, attr := range sp.Attributes {
			require.NotEqual(t, "db.statement", string(attr.Key), "db.statement must be disabled on span %s", sp.Name)
			val := attr.Value.String()
			require.NotContains(t, val, secretKey)
			require.NotContains(t, val, secretVal)
			require.NotContains(t, val, "LARGE_LUA_SCRIPT_BODY")
		}
	}
	require.True(t, seenNames["set"], "expected set span, got %v", seenNames)
	require.True(t, seenNames["get"], "expected get span, got %v", seenNames)
	require.True(t, seenNames["evalsha"] || seenNames["eval"], "expected evalsha/eval span, got %v", seenNames)
	require.True(t, seenNames["redis.pipeline set get"], "expected pipeline span, got %v", seenNames)
}

func TestNewCache_OTelDisabledProducesNoRedisSpans(t *testing.T) {
	exporter := setupTestTracer(t)
	mr := miniredis.RunT(t)

	prev := instrumentation.IsTracingEnabled()
	instrumentation.SetTracingEnabled(false)
	t.Cleanup(func() { instrumentation.SetTracingEnabled(prev) })

	rc, err := NewCache(context.Background(), RedisConfig{Addr: mr.Addr()})
	require.NoError(t, err)

	exporter.Reset()
	parentCtx, parentSpan := otel.Tracer("test").Start(context.Background(), "parent.request")
	require.NoError(t, rc.Set(parentCtx, "k", "v"))
	val, err := rc.Get(parentCtx, "k")
	require.NoError(t, err)
	require.Equal(t, "v", val)
	parentSpan.End()

	spans := exporter.GetSpans()
	require.Len(t, spans, 1, "expected only parent span when OTel is disabled")
	require.Equal(t, "parent.request", spans[0].Name)
}

func TestNewCache_FollowsGlobalOTelSwitch(t *testing.T) {
	exporter := setupTestTracer(t)
	mr := miniredis.RunT(t)

	prev := instrumentation.IsTracingEnabled()
	instrumentation.SetTracingEnabled(true)
	t.Cleanup(func() { instrumentation.SetTracingEnabled(prev) })

	rc, err := NewCache(context.Background(), RedisConfig{Addr: mr.Addr()})
	require.NoError(t, err)

	exporter.Reset()
	parentCtx, parentSpan := otel.Tracer("test").Start(context.Background(), "parent.global")
	require.NoError(t, rc.Set(parentCtx, "k", "v"))
	parentSpan.End()

	var foundSet bool
	for _, sp := range exporter.GetSpans() {
		if sp.Name == "set" {
			foundSet = true
			require.Equal(t, parentSpan.SpanContext().TraceID(), sp.SpanContext.TraceID())
		}
	}
	require.True(t, foundSet, "expected set span when global OTel switch is enabled")
}

func TestRedisConfigFromAppConfig(t *testing.T) {
	cfg := &config.Config{}
	cfg.Redis.Endpoint = "127.0.0.1:6379"
	cfg.Redis.User = "u"
	cfg.Redis.Password = "p"
	cfg.Redis.MaxRetries = 5
	cfg.Redis.MinIdleConnections = 8
	cfg.Redis.SentinelMode = true
	cfg.Redis.SentinelMaster = "mymaster"
	cfg.Redis.SentinelEndpoint = " 10.0.0.1:26379 , , 10.0.0.2:26379 "
	cfg.Instrumentation.OTLPEndpoint = "http://tempo:4317"

	rc := RedisConfigFromAppConfig(cfg)
	require.Equal(t, "127.0.0.1:6379", rc.Addr)
	require.Equal(t, "u", rc.Username)
	require.Equal(t, "p", rc.Password)
	require.Equal(t, 5, rc.MaxRetries)
	require.Equal(t, 8, rc.MinIdleConns)
	require.True(t, rc.SentinelMode)
	require.Equal(t, "mymaster", rc.SentinelMaster)
	require.Equal(t, []string{"10.0.0.1:26379", "10.0.0.2:26379"}, rc.SentinelAddrs)
	require.NotNil(t, rc.EnableTracing)
	require.True(t, *rc.EnableTracing)

	cfg.Instrumentation.OTLPEndpoint = ""
	rcDisabled := RedisConfigFromAppConfig(cfg)
	require.NotNil(t, rcDisabled.EnableTracing)
	require.False(t, *rcDisabled.EnableTracing)
}

func TestNewCache_OTelScrubsRawRedisErrorsFromEventsAndStatus(t *testing.T) {
	exporter := setupTestTracer(t)
	mr := miniredis.RunT(t)

	enabled := true
	rc, err := NewCache(context.Background(), RedisConfig{
		Addr:          mr.Addr(),
		EnableTracing: &enabled,
	})
	require.NoError(t, err)

	secretMarker := "sk-live-secret-token-987654"
	require.NoError(t, rc.Set(context.Background(), "string-key", "val"))

	exporter.Reset()
	parentCtx, parentSpan := otel.Tracer("test").Start(context.Background(), "parent.error")

	// 1) Lua script error containing sensitive text in error reply
	_, luaErr := rc.RunScript(parentCtx, `return redis.error_reply("ERR failed for `+secretMarker+`")`, []string{"k"})
	require.Error(t, luaErr)
	require.Contains(t, luaErr.Error(), secretMarker)

	// 2) WRONGTYPE error
	_, wrongTypeErr := rc.HGet(parentCtx, "string-key", "field")
	require.Error(t, wrongTypeErr)

	// 3) Pipeline error
	_, pipeErr := rc.Pipelined(parentCtx, func(pipe redis.Pipeliner) error {
		pipe.HGet(parentCtx, "string-key", "field")
		return nil
	})
	require.Error(t, pipeErr)

	parentSpan.End()

	spans := exporter.GetSpans()
	var sawLuaErr, sawWrongType, sawPipeErr bool
	for _, sp := range spans {
		if sp.Name == "parent.error" {
			continue
		}
		require.NotContains(t, sp.Status.Description, secretMarker, "span %s status must not leak raw Redis error", sp.Name)
		for _, attr := range sp.Attributes {
			require.NotContains(t, attr.Value.String(), secretMarker, "span %s attr %s must not leak raw Redis error", sp.Name, attr.Key)
		}
		for _, ev := range sp.Events {
			for _, attr := range ev.Attributes {
				require.NotContains(t, attr.Value.String(), secretMarker, "span %s event %s attr %s must not leak raw Redis error", sp.Name, ev.Name, attr.Key)
				if attr.Key == "exception.message" {
					require.Equal(t, sp.Status.Description, attr.Value.AsString(), "exception.message should match stable error category on %s", sp.Name)
				}
			}
		}
		switch {
		case sp.Name == "eval" || sp.Name == "evalsha":
			if sp.Status.Code == otelcodes.Error && sp.Status.Description == "redis_command_error" {
				sawLuaErr = true
				require.NotEmpty(t, sp.Events)
			}
		case sp.Name == "hget":
			require.Equal(t, otelcodes.Error, sp.Status.Code)
			require.Equal(t, "redis_wrongtype", sp.Status.Description)
			require.NotEmpty(t, sp.Events)
			sawWrongType = true
		case strings.HasPrefix(sp.Name, "redis.pipeline"):
			require.Equal(t, otelcodes.Error, sp.Status.Code)
			require.Equal(t, "redis_wrongtype", sp.Status.Description)
			require.NotEmpty(t, sp.Events)
			sawPipeErr = true
		}
	}
	require.True(t, sawLuaErr, "expected scrubbed Lua error span")
	require.True(t, sawWrongType, "expected scrubbed WRONGTYPE span")
	require.True(t, sawPipeErr, "expected scrubbed pipeline error span")
}

func TestNewCache_SentinelModeRejectsMissingOrInvalidAddrs(t *testing.T) {
	mr := miniredis.RunT(t)

	invalidCases := []struct {
		name  string
		addrs []string
	}{
		{name: "nil addrs", addrs: nil},
		{name: "empty addrs", addrs: []string{}},
		{name: "whitespace only", addrs: []string{"   ", "\t"}},
		{name: "separators only", addrs: []string{", ,", ",,,"}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := RedisConfig{
				Addr:           mr.Addr(),
				SentinelMode:   true,
				SentinelMaster: "mymaster",
				SentinelAddrs:  tc.addrs,
			}
			rc, err := NewCache(context.Background(), cfg)
			require.ErrorIs(t, err, ErrInvalidSentinelConfig)
			require.Nil(t, rc)

			autoRC, autoErr := NewAutoReconnectCache(context.Background(), cfg)
			require.ErrorIs(t, autoErr, ErrInvalidSentinelConfig)
			require.Nil(t, autoRC)
		})
	}

	t.Run("valid addresses build failover client", func(t *testing.T) {
		client, err := newRedisClient(RedisConfig{
			Addr:           mr.Addr(),
			SentinelMode:   true,
			SentinelMaster: "mymaster",
			SentinelAddrs:  []string{" 10.0.0.1:26379 , , 10.0.0.2:26379 "},
		})
		require.NoError(t, err)
		defer func() { _ = client.Close() }()
		require.Equal(t, "FailoverClient", client.Options().Addr)
	})
}

func TestNewMirrorMetricsStoreFromConfig_SentinelInvalidConfigDoesNotFallback(t *testing.T) {
	mr := miniredis.RunT(t)
	cfg := &config.Config{}
	cfg.Redis.Endpoint = mr.Addr()
	cfg.Redis.SentinelMode = true
	cfg.Redis.SentinelMaster = "mymaster"
	cfg.Redis.SentinelEndpoint = " , , "

	store := NewMirrorMetricsStoreFromConfig(cfg)
	require.NoError(t, store.Close())

	_, err := store.Read(context.Background())
	require.ErrorIs(t, err, ErrInvalidSentinelConfig)
	require.ErrorIs(t, store.PublishControl(context.Background(), nil), ErrInvalidSentinelConfig)
}
