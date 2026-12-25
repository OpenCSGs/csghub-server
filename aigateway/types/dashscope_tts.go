package types

import (
	"net/url"
	"strings"
)

const (
	// DashScopeTTSNativePath is the DashScope multimodal-generation endpoint
	// used by Qwen3-TTS Flash (non-realtime). It is not OpenAI-compatible.
	DashScopeTTSNativePath = "/api/v1/services/aigc/multimodal-generation/generation"
	// dashScopeTTSServicePath is the path suffix used to recognise an
	// already-configured native endpoint regardless of its API prefix.
	dashScopeTTSServicePath = "/services/aigc/multimodal-generation/generation"
)

// IsBailianProvider reports whether a model/upstream provider name belongs to
// Alibaba Cloud Bailian (DashScope). Ops configure the same provider under
// several names across the admin console and legacy records: 阿里 (ali),
// 阿里 CS (ali-cs), ModelScope, aliyun/aliyuncs, bailian, alibaba, dashscope.
// Case, spaces, hyphens and underscores are ignored.
func IsBailianProvider(provider string) bool {
	normalized := strings.ToLower(strings.TrimSpace(provider))
	normalized = strings.NewReplacer("-", "", "_", "", " ", "").Replace(normalized)
	switch normalized {
	case "dashscope", "aliyun", "aliyuncs", "alibaba", "bailian",
		"ali", "alics", "modelscope",
		"阿里", "阿里云", "百炼", "阿里云百炼", "阿里cs":
		return true
	default:
		return false
	}
}

// IsBailianHost reports whether rawURL points at an Alibaba Cloud Bailian
// host (*.aliyuncs.com, including workspace-scoped *.maas.aliyuncs.com).
func IsBailianHost(rawURL string) bool {
	host := urlHostname(rawURL)
	if host == "" {
		return false
	}
	return host == "aliyuncs.com" || strings.HasSuffix(host, ".aliyuncs.com")
}

// IsDashScopeTTSNativePath reports whether rawURL is the DashScope native TTS
// generation endpoint.
func IsDashScopeTTSNativePath(rawURL string) bool {
	u, err := parseBailianURL(rawURL)
	if err != nil {
		return false
	}
	return strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), dashScopeTTSServicePath)
}

// IsDashScopeTTSURL reports whether rawURL identifies a DashScope TTS upstream:
// an Alibaba Cloud host or the native TTS endpoint path. Realtime endpoints
// (/api-ws/v1/realtime) are excluded — they are served by /v1/realtime.
func IsDashScopeTTSURL(rawURL string) bool {
	if strings.TrimSpace(rawURL) == "" {
		return false
	}
	u, err := parseBailianURL(rawURL)
	if err != nil {
		return false
	}
	if strings.Contains(strings.ToLower(u.Path), "/realtime") || strings.Contains(strings.ToLower(u.Path), "/api-ws/") {
		return false
	}
	if IsBailianHost(rawURL) {
		return true
	}
	return strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), dashScopeTTSServicePath)
}

// DashScopeTTSEndpoint builds the native TTS endpoint URL from a configured
// upstream URL. A full native URL is kept as-is; a base URL (or an /api/v1
// base) gets the missing native path appended.
func DashScopeTTSEndpoint(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	u, err := parseBailianURL(rawURL)
	if err != nil || u.Host == "" {
		return rawURL
	}
	path := strings.TrimSuffix(u.Path, "/")
	if strings.HasSuffix(path, dashScopeTTSServicePath) {
		return u.String()
	}
	if strings.HasSuffix(path, "/api/v1") {
		u.Path = path + strings.TrimPrefix(DashScopeTTSNativePath, "/api/v1")
	} else {
		u.Path = path + DashScopeTTSNativePath
	}
	u.RawPath = ""
	return u.String()
}

// parseBailianURL parses a configured upstream URL. Scheme-less endpoints are
// treated as https, like the rest of the gateway's upstream handling.
func parseBailianURL(rawURL string) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, url.InvalidHostError("")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	return u, nil
}

func urlHostname(rawURL string) string {
	u, err := parseBailianURL(rawURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
