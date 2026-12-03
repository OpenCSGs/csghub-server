package types

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"math"
	"testing"
)

func autoMetadata(t *testing.T) map[string]any {
	t.Helper()
	raw, err := json.Marshal(DefaultAutoRoutingConfig())
	require.NoError(t, err)
	var value any
	require.NoError(t, json.Unmarshal(raw, &value))
	return map[string]any{AutoRoutingMetadataKey: value}
}
func TestParseAutoRoutingConfig(t *testing.T) {
	cfg, err := ParseAutoRoutingConfig(autoMetadata(t))
	require.NoError(t, err)
	require.Equal(t, "balanced", cfg.DefaultProfile)
	p, ok := cfg.Profile("economy")
	require.True(t, ok)
	require.Greater(t, p.Weights.Money, p.Weights.Quality)
	_, ok = cfg.Profile("unknown")
	require.False(t, ok)
	cfg, err = ParseAutoRoutingConfig(nil)
	require.NoError(t, err)
	require.Nil(t, cfg)
	require.True(t, IsAutoRoutingConfig(map[string]any{AutoRoutingMetadataKey: nil}))
}
func TestParseAutoRoutingConfigRejectsMalformed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"null", func(m map[string]any) { m[AutoRoutingMetadataKey] = nil }},
		{"wrong type", func(m map[string]any) { m[AutoRoutingMetadataKey] = "bad" }},
		{"default", func(m map[string]any) { m[AutoRoutingMetadataKey].(map[string]any)["default_profile"] = "economy" }},
		{"duplicate", func(m map[string]any) {
			p := m[AutoRoutingMetadataKey].(map[string]any)["profiles"].([]any)
			p[0].(map[string]any)["id"] = "balanced"
		}},
		{"missing weight", func(m map[string]any) {
			delete(m[AutoRoutingMetadataKey].(map[string]any)["profiles"].([]any)[0].(map[string]any)["weights"].(map[string]any), "ttft")
		}},
		{"string weight", func(m map[string]any) {
			m[AutoRoutingMetadataKey].(map[string]any)["profiles"].([]any)[0].(map[string]any)["weights"].(map[string]any)["money"] = "0.5"
		}},
		{"out of range", func(m map[string]any) {
			m[AutoRoutingMetadataKey].(map[string]any)["profiles"].([]any)[0].(map[string]any)["weights"].(map[string]any)["money"] = 1e101
		}},
		{"nonfinite", func(m map[string]any) {
			m[AutoRoutingMetadataKey].(map[string]any)["profiles"].([]any)[0].(map[string]any)["weights"].(map[string]any)["money"] = math.NaN()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := autoMetadata(t)
			tc.mutate(m)
			_, err := ParseAutoRoutingConfig(m)
			require.Error(t, err)
		})
	}
}

func TestIsAutoRoutingModelID(t *testing.T) {
	for _, id := range []string{"auto"} {
		if !IsAutoRoutingModelID("auto", id) {
			t.Errorf("missing alias %s", id)
		}
	}
	for _, id := range []string{"", "auto-economy", "auto-balanced", "auto-quality", "auto-unknown", "Auto", "auto-quality-extra"} {
		if IsAutoRoutingModelID("auto", id) {
			t.Errorf("unexpected alias %s", id)
		}
	}
	if IsAutoRoutingModelID("", "") {
		t.Fatal("disabled router cannot recognize an empty ID")
	}
}

func TestAutoRoutingDynamicProfiles(t *testing.T) {
	cfg := DefaultAutoRoutingConfig()
	cfg.Profiles = append([]AutoRoutingProfile{{ID: "custom-fast", Name: "快速", Weights: AutoRoutingWeights{TTFT: 1}}}, cfg.Profiles[1])
	parsed, err := ParseAutoRoutingConfig(map[string]any{AutoRoutingMetadataKey: cfg})
	require.NoError(t, err)
	require.Equal(t, cfg.Profiles, parsed.Profiles)
	for _, id := range []string{"", " padded ", "comma,value", "line\nvalue", "balanced"} {
		t.Run(id, func(t *testing.T) {
			invalid := *cfg
			invalid.Profiles = append([]AutoRoutingProfile(nil), cfg.Profiles...)
			invalid.Profiles[0].ID = id
			_, err := ParseAutoRoutingConfig(map[string]any{AutoRoutingMetadataKey: &invalid})
			require.Error(t, err)
		})
	}
	cfg.Profiles = cfg.Profiles[:1]
	_, err = ParseAutoRoutingConfig(map[string]any{AutoRoutingMetadataKey: cfg})
	require.Error(t, err, "balanced is mandatory")
}
