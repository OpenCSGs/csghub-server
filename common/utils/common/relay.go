package common

import "strings"

const (
	// CSGRelayUpstreamAPIPathPrefix restricts forwarded paths to the relay
	// business API surface.
	CSGRelayUpstreamAPIPathPrefix = "/v1/"
	// CSGRelayUpstreamAdminPathPrefix is never exposed through a gateway.
	CSGRelayUpstreamAdminPathPrefix = "/v1/admin"
)

// IsCSGRelayAdminPath reports whether path targets the relay admin API.
func IsCSGRelayAdminPath(path string) bool {
	return path == CSGRelayUpstreamAdminPathPrefix ||
		strings.HasPrefix(path, CSGRelayUpstreamAdminPathPrefix+"/")
}

// ValidCSGRelayUpstreamPath restricts forwarding to normalized API paths so
// dot segments cannot escape into the admin surface after upstream cleanup.
func ValidCSGRelayUpstreamPath(path string) bool {
	if !strings.HasPrefix(path, CSGRelayUpstreamAPIPathPrefix) {
		return false
	}
	trimmed := strings.TrimSuffix(path, "/")
	if trimmed == "" || trimmed == strings.TrimSuffix(CSGRelayUpstreamAPIPathPrefix, "/") {
		return false
	}
	for _, char := range trimmed {
		if char < 0x20 || char == 0x7f || char == '\\' {
			return false
		}
	}
	for _, segment := range strings.Split(strings.TrimPrefix(trimmed, "/"), "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}
