package types

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestAutoRoutingTranslationsRoundTrip(t *testing.T) {
	cfg := DefaultAutoRoutingConfig()
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	var value map[string]any
	require.NoError(t, json.Unmarshal(raw, &value))
	profiles := value["profiles"].([]any)
	translations := map[string]any{"zh-CN": map[string]any{"name": "经济", "description": "经济实惠"}, "en-US": map[string]any{"name": "Economy", "description": "Lower cost"}}
	profiles[0].(map[string]any)["translations"] = translations
	parsed, err := ParseAutoRoutingConfig(map[string]any{AutoRoutingMetadataKey: value})
	require.NoError(t, err)
	got, err := json.Marshal(parsed)
	require.NoError(t, err)
	require.Contains(t, string(got), `"translations"`)
	require.JSONEq(t, `{"zh-CN":{"name":"经济","description":"经济实惠"},"en-US":{"name":"Economy","description":"Lower cost"}}`, func() string {
		b, e := json.Marshal(parsed.Profiles[0].Translations)
		require.NoError(t, e)
		return string(b)
	}())
	require.Equal(t, cfg.Profiles[0].Weights, parsed.Profiles[0].Weights)
	legacy, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NotContains(t, string(legacy), `"translations"`)
}

func TestAutoRoutingMalformedTranslationsDoNotAffectRouting(t *testing.T) {
	for _, raw := range []string{`"legacy"`, `123`, `true`, `[]`, `null`, `{"zh-CN":"经济"}`, `{"zh-CN":null}`, `{"zh-CN":{"name":123}}`, `{"zh-CN":{"name":"经济","description":false}}`} {
		t.Run(raw, func(t *testing.T) {
			cfg := DefaultAutoRoutingConfig()
			b, err := json.Marshal(cfg)
			require.NoError(t, err)
			var metadata map[string]any
			require.NoError(t, json.Unmarshal(b, &metadata))
			var extension any
			require.NoError(t, json.Unmarshal([]byte(raw), &extension))
			metadata["profiles"].([]any)[0].(map[string]any)["translations"] = extension
			got, err := ParseAutoRoutingConfig(map[string]any{AutoRoutingMetadataKey: metadata})
			require.NoError(t, err)
			require.Equal(t, cfg, got)
		})
	}
}

func TestAutoRoutingMixedTranslationsPreserveValidLocales(t *testing.T) {
	metadata := autoMetadata(t)
	b, err := json.Marshal(metadata)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &metadata))
	p := metadata[AutoRoutingMetadataKey].(map[string]any)["profiles"].([]any)[0].(map[string]any)
	p["translations"] = map[string]any{"zh-CN": "经济", "en-US": map[string]any{"name": "Economy", "description": "Lower cost"}, "zh-HK": nil}
	got, err := ParseAutoRoutingConfig(metadata)
	require.NoError(t, err)
	require.Equal(t, map[string]AutoRoutingTranslation{"en-US": {Name: "Economy", Description: "Lower cost"}}, got.Profiles[0].Translations)
	p["weights"] = map[string]any{"quality": -1, "money": 2, "ttft": 1, "tpot": 1}
	_, err = ParseAutoRoutingConfig(metadata)
	require.Error(t, err)
}
