package config

import (
	"fmt"
	"strings"
)

// PublicAIGatewayURL returns the OpenAI-compatible base URL for platform AIGateway.
// Example: http://aigateway:8094/v1
func (cfg *Config) PublicAIGatewayURL() string {
	if cfg == nil {
		return "http://aigateway:8094/v1"
	}
	if url := strings.TrimSpace(cfg.AIGateway.PublicAIGatewayURL); url != "" {
		return strings.TrimSuffix(url, "/")
	}
	return fmt.Sprintf("http://aigateway:%d/v1", cfg.AIGateway.Port)
}

// AIGatewayOrigin returns the public AI Gateway origin, without the /v1
// suffix, for non-inference gateway APIs. It defaults to PublicAIGatewayURL.
// Example: https://opencsg.com/aigateway
func (cfg *Config) AIGatewayOrigin() string {
	if cfg != nil {
		if origin := strings.TrimSpace(cfg.AIGateway.Origin); origin != "" {
			return strings.TrimSuffix(origin, "/")
		}
	}
	return strings.TrimSuffix(cfg.PublicAIGatewayURL(), "/v1")
}

// InternalAIGatewayURL returns the in-cluster AI Gateway origin used by the
// model playground proxy. Unlike PublicAIGatewayURL it carries no /v1 suffix:
// the proxy appends a fully validated gateway path (e.g. /v1/chat/completions).
func (cfg *Config) InternalAIGatewayURL() string {
	if cfg == nil {
		return "http://aigateway:8094"
	}
	if url := strings.TrimSpace(cfg.AIGateway.InternalURL); url != "" {
		return strings.TrimSuffix(url, "/")
	}
	// Zero-value configs (tests, embedded use) still resolve a usable default.
	port := cfg.AIGateway.Port
	if port <= 0 {
		port = 8094
	}
	return fmt.Sprintf("http://aigateway:%d", port)
}
