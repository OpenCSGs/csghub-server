package common

import (
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

// OriginParseOptions controls policy-specific constraints when parsing and
// normalizing a URL's origin component.
type OriginParseOptions struct {
	// RequireHTTPOrHTTPS restricts the scheme to "http" or "https".
	RequireHTTPOrHTTPS bool
	// RequireOriginOnly rejects URLs with non-empty path, query, force-query,
	// or fragment components after trimming a single trailing "/".
	RequireOriginOnly bool
	// AllowWildcard permits standalone "*" DNS labels (never IP literals) for
	// allowlist pattern matching.
	AllowWildcard bool
}

// NormalizedOrigin holds canonicalized origin components parsed from a URL.
type NormalizedOrigin struct {
	URL           *url.URL
	Scheme        string
	Host          string // canonical ASCII hostname or netip.Addr.String() (unbracketed)
	Port          string // explicit normalized decimal port, or "" when omitted in input
	EffectivePort string // explicit normalized decimal port, or "80"/"443" for http/https
	IsIP          bool
}

// FormattedHost returns the canonical host suitable for URL/origin formatting:
// IPv6 addresses are enclosed in brackets and explicit ports are appended.
func (o NormalizedOrigin) FormattedHost() string {
	host := o.Host
	if o.IsIP && strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if o.Port != "" {
		host += ":" + o.Port
	}
	return host
}

// OriginString returns the canonical "scheme://host[:port]" representation.
func (o NormalizedOrigin) OriginString() string {
	return o.Scheme + "://" + o.FormattedHost()
}

// ParseNormalizedOrigin parses raw into a canonical origin while validating
// scheme, userinfo, IP literal bracketing/zone, IDNA/RFC 1123 DNS host rules,
// numeric IPv4 tail rejection, and port range.
func ParseNormalizedOrigin(raw string, opts OriginParseOptions) (NormalizedOrigin, bool) {
	trimmed := strings.TrimSpace(raw)
	if opts.RequireOriginOnly {
		trimmed = strings.TrimSuffix(trimmed, "/")
	}
	if trimmed == "" {
		return NormalizedOrigin{}, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.Hostname() == "" {
		return NormalizedOrigin{}, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if opts.RequireHTTPOrHTTPS && scheme != "http" && scheme != "https" {
		return NormalizedOrigin{}, false
	}
	if opts.RequireOriginOnly && (parsed.Path != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "") {
		return NormalizedOrigin{}, false
	}
	if strings.HasSuffix(parsed.Host, ":") {
		return NormalizedOrigin{}, false
	}
	host, isIP, ok := NormalizeOriginHost(parsed.Host, parsed.Hostname(), opts.AllowWildcard)
	if !ok {
		return NormalizedOrigin{}, false
	}
	var explicitPort, effectivePort string
	if rawPort := parsed.Port(); rawPort != "" {
		portNum, ok := ParseValidOriginPort(rawPort)
		if !ok {
			return NormalizedOrigin{}, false
		}
		explicitPort = strconv.Itoa(portNum)
		effectivePort = explicitPort
	} else {
		switch scheme {
		case "https":
			effectivePort = "443"
		case "http":
			effectivePort = "80"
		}
	}
	return NormalizedOrigin{
		URL:           parsed,
		Scheme:        scheme,
		Host:          host,
		Port:          explicitPort,
		EffectivePort: effectivePort,
		IsIP:          isIP,
	}, true
}

// NormalizeOriginHost validates and canonicalizes a URL host (IPv4, IPv6, or
// IDNA/ASCII DNS hostname). IPv6 literals must be bracketed in rawHost and
// carry no zone identifier; IPv4 literals must not be bracketed; IPv4-mapped
// IPv6 addresses preserve their distinct IPv6 representation (without Unmap).
func NormalizeOriginHost(rawHost, hostname string, allowWildcard bool) (normalized string, isIP bool, ok bool) {
	host := strings.TrimSpace(hostname)
	if host == "" {
		return "", false, false
	}
	bracketed := strings.HasPrefix(rawHost, "[")
	if addr, err := netip.ParseAddr(strings.ToLower(host)); err == nil {
		if bracketed != addr.Is6() || addr.Zone() != "" {
			return "", false, false
		}
		return addr.String(), true, true
	}
	if bracketed {
		return "", false, false
	}
	asciiHost, ok := normalizeOriginDNSHost(host, allowWildcard)
	if !ok {
		return "", false, false
	}
	return asciiHost, false, true
}

// normalizeOriginDNSHost applies IDNA (UTS #46 Lookup) normalization to DNS
// hostnames (converting Unicode label separators such as U+3002/U+FF0E/U+FF61
// to ASCII '.' and internationalized labels to punycode), enforces strict ASCII
// RFC 1123 LDH label rules, and rejects non-IP hosts whose final label is
// numeric (such as malformed/abbreviated IPv4 forms like 999.999.999.999,
// 127.1, 2130706433, or 0x7f000001).
func normalizeOriginDNSHost(host string, allowWildcard bool) (string, bool) {
	if host == "" {
		return "", false
	}
	var asciiHost string
	if allowWildcard && strings.Contains(host, "*") {
		replaced := strings.NewReplacer("\u3002", ".", "\uff0e", ".", "\uff61", ".").Replace(host)
		rawLabels := strings.Split(replaced, ".")
		normLabels := make([]string, 0, len(rawLabels))
		for _, label := range rawLabels {
			if label == "*" {
				normLabels = append(normLabels, "*")
				continue
			}
			if label == "" || strings.Contains(label, "*") {
				return "", false
			}
			converted, err := idna.Lookup.ToASCII(label)
			if err != nil || converted == "" {
				return "", false
			}
			normLabels = append(normLabels, strings.Split(strings.ToLower(converted), ".")...)
		}
		asciiHost = strings.Join(normLabels, ".")
	} else {
		if strings.Contains(host, "*") {
			return "", false
		}
		converted, err := idna.Lookup.ToASCII(host)
		if err != nil || converted == "" {
			return "", false
		}
		asciiHost = strings.ToLower(converted)
	}
	if len(asciiHost) > 253 {
		return "", false
	}
	labels := strings.Split(asciiHost, ".")
	for _, label := range labels {
		if label == "*" {
			if !allowWildcard {
				return "", false
			}
			continue
		}
		if !isValidOriginASCIIDNSLabel(label) {
			return "", false
		}
	}
	last := labels[len(labels)-1]
	if last != "*" && isNumericOriginIPv4TailLabel(last) {
		return "", false
	}
	return asciiHost, true
}

func isValidOriginASCIIDNSLabel(label string) bool {
	if len(label) == 0 || len(label) > 63 {
		return false
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
	}
	return true
}

func isNumericOriginIPv4TailLabel(label string) bool {
	if label == "" {
		return false
	}
	if strings.HasPrefix(label, "0x") && len(label) > 2 {
		for i := 2; i < len(label); i++ {
			c := label[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(label); i++ {
		if label[i] < '0' || label[i] > '9' {
			return false
		}
	}
	return true
}

// ParseValidOriginPort parses an unsigned ASCII decimal port in [1, 65535].
func ParseValidOriginPort(port string) (int, bool) {
	if port == "" {
		return 0, false
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return 0, false
		}
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return 0, false
	}
	return portNum, true
}
