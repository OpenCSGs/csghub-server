package config

import (
	"testing"

	"github.com/mcuadros/go-defaults"
	"github.com/stretchr/testify/require"
)

func TestConfig_PublicAIGatewayURL(t *testing.T) {
	t.Run("explicit config", func(t *testing.T) {
		cfg := &Config{}
		cfg.AIGateway.PublicAIGatewayURL = "https://gateway.example.com/v1/"
		require.Equal(t, "https://gateway.example.com/v1", cfg.PublicAIGatewayURL())
	})

	t.Run("default internal service", func(t *testing.T) {
		cfg := &Config{}
		cfg.AIGateway.Port = 8094
		require.Equal(t, "http://aigateway:8094/v1", cfg.PublicAIGatewayURL())
	})
}

func TestConfig_AIGatewayOrigin(t *testing.T) {
	t.Run("explicit origin", func(t *testing.T) {
		cfg := &Config{}
		cfg.AIGateway.PublicAIGatewayURL = "https://aigateway.example.com/v1"
		cfg.AIGateway.Origin = " https://example.com/aigateway/ "
		require.Equal(t, "https://example.com/aigateway", cfg.AIGatewayOrigin())
	})

	t.Run("derived from the public URL", func(t *testing.T) {
		cfg := &Config{}
		cfg.AIGateway.PublicAIGatewayURL = "https://aigateway.example.com/v1/"
		require.Equal(t, "https://aigateway.example.com", cfg.AIGatewayOrigin())
	})

	t.Run("nil config", func(t *testing.T) {
		var cfg *Config
		require.Equal(t, "http://aigateway:8094", cfg.AIGatewayOrigin())
	})
}

func TestConfig_InternalAIGatewayURL(t *testing.T) {
	t.Run("explicit config", func(t *testing.T) {
		cfg := &Config{}
		cfg.AIGateway.InternalURL = "https://gateway.internal:8443/"
		require.Equal(t, "https://gateway.internal:8443", cfg.InternalAIGatewayURL())
	})

	t.Run("port-derived fallback for zero-value configs", func(t *testing.T) {
		cfg := &Config{}
		cfg.AIGateway.Port = 18094
		require.Equal(t, "http://aigateway:18094", cfg.InternalAIGatewayURL())
	})

	t.Run("default port when the config is empty", func(t *testing.T) {
		require.Equal(t, "http://aigateway:8094", (&Config{}).InternalAIGatewayURL())
	})

	t.Run("normal defaults load the in-cluster service name and port", func(t *testing.T) {
		cfg := &Config{}
		defaults.SetDefaults(cfg)
		require.Equal(t, "http://csghub-aigateway:8094", cfg.AIGateway.InternalURL)
		require.Equal(t, "http://csghub-aigateway:8094", cfg.InternalAIGatewayURL())
	})
}

func TestConfig_PlaygroundExtraInferenceEndpointsDefault(t *testing.T) {
	cfg := &Config{}
	defaults.SetDefaults(cfg)
	require.Empty(t, cfg.AIGateway.PlaygroundExtraInferenceEndpoints)
}
