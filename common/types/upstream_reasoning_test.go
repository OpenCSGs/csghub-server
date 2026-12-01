package types

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpstreamReasoningConfigValidation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cfg   *UpstreamReasoningConfig
		valid bool
	}{
		{"unset", nil, true},
		{"empty disables", &UpstreamReasoningConfig{}, true},
		{"ordered levels", &UpstreamReasoningConfig{Levels: []string{"low", "medium", "high"}, Requests: map[string]map[string]map[string]any{"chat": {"medium": {"reasoning_effort": "medium"}}}}, true},
		{"reversed", &UpstreamReasoningConfig{Levels: []string{"high", "low"}}, false},
		{"unknown level", &UpstreamReasoningConfig{Levels: []string{"unknown"}}, false},
		{"unknown protocol", &UpstreamReasoningConfig{Requests: map[string]map[string]map[string]any{"unknown": {}}}, false},
		{"null mapping", &UpstreamReasoningConfig{Requests: map[string]map[string]map[string]any{"chat": {"high": nil}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if (tc.cfg.Validate() == nil) != tc.valid {
				t.Fatalf("unexpected validity: %+v", tc.cfg)
			}
		})
	}
}

func TestUpstreamReasoningRetainsInvalidStoredJSON(t *testing.T) {
	raw := []byte(`{"levels":"not-an-array","requests":{"chat":{}}}`)
	var config UpstreamReasoningConfig
	require.NoError(t, json.Unmarshal(raw, &config))
	require.Error(t, config.Validate())
	roundtrip, err := json.Marshal(config)
	require.NoError(t, err)
	require.JSONEq(t, string(raw), string(roundtrip))
	require.NoError(t, json.Unmarshal([]byte(`{"levels":["high"],"requests":{}}`), &config))
	require.NoError(t, config.Validate())
}

func TestUpstreamReasoningRetainsUnknownFields(t *testing.T) {
	raw := `{"levels":["high"],"disable":false,"requests":{},"vendor_metadata":{"version":2}}`
	var config UpstreamReasoningConfig
	require.NoError(t, json.Unmarshal([]byte(raw), &config))
	require.NoError(t, config.Validate())
	got, err := json.Marshal(config)
	require.NoError(t, err)
	require.JSONEq(t, raw, string(got))
}

func TestUpstreamReasoningWriteRejectsUnusableMappings(t *testing.T) {
	cfg := &UpstreamReasoningConfig{
		Levels:   []string{"low"},
		Requests: map[string]map[string]map[string]any{"chat": {"high": {}}},
	}
	require.ErrorContains(t, cfg.ValidateForGatewayWrite(), "requires \"high\" in levels")
	cfg.Requests = map[string]map[string]map[string]any{"gemini": {"low": {}}}
	require.NoError(t, cfg.Validate(), "existing templates must remain readable")
	require.ErrorContains(t, cfg.ValidateForGatewayWrite(), "require a native Gemini transport")
}
