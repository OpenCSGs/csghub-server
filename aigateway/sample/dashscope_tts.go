package sample

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"opencsg.com/csghub-server/aigateway/types"
)

const (
	dashScopeTTSServiceSuffix = "/services/aigc/multimodal-generation/generation"
	dashScopeTTSTimeout       = 60 * time.Second
)

// dashScopeTTSProvider probes Alibaba Cloud Bailian's native Qwen3-TTS Flash
// endpoint. Its request body is DashScope-native (input.text/input.voice), so
// the OpenAI speech sample would be rejected by the upstream.
type dashScopeTTSProvider struct{}

func newDashScopeTTSProvider() dashScopeTTSProvider {
	return dashScopeTTSProvider{}
}

func (p dashScopeTTSProvider) Supports(endpoint string) bool {
	trimmed := strings.TrimSpace(endpoint)
	if trimmed == "" {
		return false
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	return strings.HasSuffix(strings.ToLower(strings.TrimSuffix(u.Path, "/")), dashScopeTTSServiceSuffix)
}

func (p dashScopeTTSProvider) ExecutionPolicy(kind types.SampleKind) (types.SampleExecutionPolicy, error) {
	switch kind {
	case types.SampleKindL7API:
		return types.SampleExecutionPolicy{Timeout: defaultSampleTimeout}, nil
	case types.SampleKindInference:
		return types.SampleExecutionPolicy{Timeout: dashScopeTTSTimeout}, nil
	default:
		return types.SampleExecutionPolicy{}, fmt.Errorf("unsupported sample kind %q", kind)
	}
}

func (p dashScopeTTSProvider) Build(kind types.SampleKind, input types.SampleInput) (*types.SampleRequest, error) {
	switch kind {
	case types.SampleKindL7API:
		return dashScopeModelsL7Request(input)
	case types.SampleKindInference:
		return dashScopeTTSRequest(input)
	default:
		return nil, fmt.Errorf("unsupported sample kind %q", kind)
	}
}

func (p dashScopeTTSProvider) Execute(ctx context.Context, kind types.SampleKind, input types.SampleInput, client types.HTTPDoer) (*types.SampleExecutionResult, error) {
	var factory requestFactory
	switch kind {
	case types.SampleKindL7API:
		factory = dashScopeModelsL7Request
	case types.SampleKindInference:
		factory = dashScopeTTSRequest
	default:
		return nil, fmt.Errorf("unsupported sample kind %q", kind)
	}
	result, err := executeSampleFactory(ctx, factory, input, client)
	if err != nil {
		return nil, err
	}
	if kind == types.SampleKindL7API && modelsProbeNeedsInferenceFallback(result) {
		result.InferenceFallbackRequired = true
	}
	return result, nil
}

func dashScopeModelsL7Request(input types.SampleInput) (*types.SampleRequest, error) {
	base, err := dashScopeTTSBaseURL(input.Endpoint)
	if err != nil {
		return nil, err
	}
	return &types.SampleRequest{
		Method:   http.MethodGet,
		Endpoint: base + "/models",
		Headers:  cloneSampleHeaders(input.Headers),
	}, nil
}

func dashScopeTTSRequest(input types.SampleInput) (*types.SampleRequest, error) {
	body, err := json.Marshal(map[string]any{
		"model": input.Model,
		"input": map[string]any{
			"text":  "你好",
			"voice": "Cherry",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("marshal dashscope tts sample: %w", err)
	}
	headers := cloneSampleHeaders(input.Headers)
	headers.Set("Content-Type", "application/json")
	return &types.SampleRequest{
		Method:   http.MethodPost,
		Endpoint: input.Endpoint,
		Headers:  headers,
		Body:     body,
	}, nil
}

// dashScopeTTSBaseURL strips the native TTS service path to recover the host
// base used for the L7 /models probe.
func dashScopeTTSBaseURL(endpoint string) (string, error) {
	trimmed := strings.TrimSpace(endpoint)
	if trimmed == "" {
		return "", fmt.Errorf("dashscope tts endpoint is empty")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid dashscope tts endpoint")
	}
	path := strings.TrimSuffix(u.Path, "/")
	if idx := strings.Index(path, "/api/v1"); idx >= 0 {
		path = path[:idx]
	} else if idx := strings.Index(path, "/services/aigc"); idx >= 0 {
		path = path[:idx]
	} else {
		path = ""
	}
	u.Path = path
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/"), nil
}
