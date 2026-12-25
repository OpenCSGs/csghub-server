package agentruntime

import (
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
)

// ProxyRecoveryBudget is the time Runner allows for actor proxy recovery.
const ProxyRecoveryBudget = 3 * time.Minute

// ValidProxyPath rejects ambiguous paths before they can be interpreted by another hop.
func ValidProxyPath(requestURL *url.URL, forwarded string) bool {
	escaped := strings.ToLower(requestURL.EscapedPath())
	if strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%5c") {
		return false
	}
	return cleanProxyPath(requestURL.Path) && cleanProxyPath(forwarded)
}

func cleanProxyPath(value string) bool {
	if !strings.HasPrefix(value, "/") || strings.Contains(value, "//") || strings.ContainsAny(value, "\\%?#") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return false
	}
	return value == "/" || path.Clean(value) == strings.TrimSuffix(value, "/")
}
