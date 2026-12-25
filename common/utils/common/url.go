package common

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"
)

var unsafeHTTPHeaders = map[string]struct{}{
	"connection":          {},
	"content-length":      {},
	"host":                {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"proxy-connection":    {},
	"te":                  {},
	"trailer":             {},
	"transfer-encoding":   {},
	"upgrade":             {},
}

// imageHostValidator is the function used to validate the image URL host.
// It is a package-level variable so tests can replace it.
var imageHostValidator = validateImageHost

// imagePortValidator is the function used to validate the image URL port.
// It is a package-level variable so tests can replace it.
var imagePortValidator = validateImagePort

// imageHTTPClient is the HTTP client used by ValidateImageURL to fetch
// image URLs. It is a package-level variable so tests can replace it.
// Redirects are not followed to prevent SSRF via open redirects.
// The DialContext validates the actual connected IP to prevent DNS rebinding.
var imageHTTPClient = &http.Client{
	Timeout: 10 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
	Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if tcpAddr, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
				if isPrivateIP(tcpAddr.IP) {
					conn.Close()
					return nil, fmt.Errorf("connection to %s is not allowed: private or internal IP address", tcpAddr.IP)
				}
			}
			return conn, nil
		},
	},
}

// ValidateImageURL checks that the URL is a valid absolute HTTP/HTTPS URL on
// port 80 or 443, does not resolve to a private/internal IP address, and that
// the remote resource is a PNG or JPEG image using its Content-Type or content.
// The HTTP transport validates the actual connected IP to prevent DNS rebinding.
func ValidateImageURL(urlString string) error {
	if err := ValidatePublicURL(urlString); err != nil {
		return err
	}

	resp, err := imageHTTPClient.Head(urlString)
	if err != nil {
		return fmt.Errorf("failed to fetch image url: %w", err)
	}
	resp.Body.Close()
	if err := validateImageResponseStatus(resp.StatusCode); err != nil {
		return err
	}

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		return validateImageContent(urlString)
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return fmt.Errorf("failed to parse content type: %w", err)
	}

	switch mediaType {
	case "image/png", "image/jpeg":
		return nil
	case "application/octet-stream":
		return validateImageContent(urlString)
	default:
		return fmt.Errorf("image url content type is %s, must be image/png or image/jpeg", mediaType)
	}
}

func validateImageResponseStatus(statusCode int) error {
	if statusCode >= 300 && statusCode < 400 {
		return fmt.Errorf("image url returned redirect status %d, redirects are not allowed", statusCode)
	}
	if statusCode >= 400 {
		return fmt.Errorf("image url returned status %d", statusCode)
	}
	return nil
}

func validateImageContent(urlString string) error {
	req, err := http.NewRequest(http.MethodGet, urlString, nil)
	if err != nil {
		return fmt.Errorf("failed to create image request: %w", err)
	}
	req.Header.Set("Range", "bytes=0-511")
	resp, err := imageHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to fetch image url: %w", err)
	}
	defer resp.Body.Close()
	if err := validateImageResponseStatus(resp.StatusCode); err != nil {
		return err
	}

	var buf [512]byte
	n, err := io.ReadFull(resp.Body, buf[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return fmt.Errorf("failed to read image url: %w", err)
	}
	mediaType := http.DetectContentType(buf[:n])
	if mediaType != "image/png" && mediaType != "image/jpeg" {
		return fmt.Errorf("image url content type is %s, must be image/png or image/jpeg", mediaType)
	}
	return nil
}

// ValidatePublicURL checks that the URL is a valid absolute HTTP/HTTPS URL on
// port 80 or 443 that does not resolve to a private/internal IP address. It
// does not fetch the URL, so a later fetch can still be redirected or rebound.
func ValidatePublicURL(urlString string) error {
	if urlString == "" {
		return fmt.Errorf("url is empty")
	}

	u, err := url.Parse(urlString)
	if err != nil {
		return fmt.Errorf("failed to parse url: %w", err)
	}

	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("url scheme must be http or https")
	}
	if u.Host == "" {
		return fmt.Errorf("url must have a host")
	}

	if err := imageHostValidator(u.Hostname()); err != nil {
		return err
	}
	return imagePortValidator(u.Port())
}

// validateImageHost checks that the host does not resolve to a private,
// loopback, link-local, or unspecified IP address.
func validateImageHost(host string) error {
	// Check if the host is already an IP address.
	if ip := net.ParseIP(host); ip != nil {
		if isPrivateIP(ip) {
			return fmt.Errorf("image url must not be a private or internal IP address")
		}
		return nil
	}

	ips, err := net.LookupIP(host)
	if err != nil {
		return fmt.Errorf("failed to resolve host: %w", err)
	}
	for _, ip := range ips {
		if isPrivateIP(ip) {
			return fmt.Errorf("image url resolves to a private or internal IP address")
		}
	}
	return nil
}

// validateImagePort checks that the port is 80 or 443 (or empty, meaning the
// default port for the scheme).
func validateImagePort(port string) error {
	if port == "" || port == "80" || port == "443" {
		return nil
	}
	return fmt.Errorf("image url port must be 80 or 443, got %s", port)
}

// isPrivateIP returns true if the IP is loopback, private, link-local,
// multicast, unspecified, or an IPv6 transition address whose embedded
// IPv4 destination falls into any of those categories. Transition
// mechanisms translate traffic to the embedded IPv4 address, so checking
// only the IPv6 literal would miss private destinations hidden inside
// NAT64, 6to4, and Teredo addresses.
func isPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		// Plain IPv4 or IPv4-mapped IPv6 (::ffff:0:0/96).
		return isPrivateIPv4(v4)
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, v4 := range transitionEmbeddedIPv4(ip) {
		if isPrivateIPv4(v4) {
			return true
		}
	}
	return false
}

// isPrivateIPv4 returns true if the 4-byte IP is loopback, private,
// link-local, multicast, unspecified, in the shared address space used by
// some cloud metadata services, or in the "this network" / reserved
// ranges which are not globally routable.
func isPrivateIPv4(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	switch {
	case ip[0] == 0:
		// 0.0.0.0/8 ("this network").
		return true
	case ip[0] == 100 && ip[1]&0xc0 == 64:
		// 100.64.0.0/10 shared address space (RFC 6598), e.g. the
		// 100.100.200.200 metadata endpoint on Alibaba Cloud.
		return true
	case ip[0] >= 240:
		// 240.0.0.0/4 reserved range including broadcast.
		return true
	}
	return false
}

// transitionEmbeddedIPv4 returns the IPv4 destinations that traffic to the
// IPv6 transition address ip is translated to: the NAT64 well-known prefix
// (64:ff9b::/96) embeds it in the last 4 bytes, 6to4 (2002::/16) after the
// prefix, and Teredo (2001::/32) as the Teredo server IPv4 plus the
// obfuscated (bitwise NOT) client IPv4 in the last 4 bytes. It returns nil
// for addresses that do not embed an IPv4 destination.
func transitionEmbeddedIPv4(ip net.IP) []net.IP {
	ip16 := ip.To16()
	if ip16 == nil {
		return nil
	}
	switch {
	case ip16[0] == 0x00 && ip16[1] == 0x64 && ip16[2] == 0xff && ip16[3] == 0x9b:
		for _, b := range ip16[4:12] {
			if b != 0 {
				return nil
			}
		}
		return []net.IP{net.IP(ip16[12:16])}
	case ip16[0] == 0x20 && ip16[1] == 0x02:
		return []net.IP{net.IP(ip16[2:6])}
	case ip16[0] == 0x20 && ip16[1] == 0x01 && ip16[2] == 0x00 && ip16[3] == 0x00:
		client := make(net.IP, 4)
		for i := 0; i < 4; i++ {
			client[i] = ^ip16[12+i]
		}
		return []net.IP{net.IP(ip16[4:8]), client}
	}
	return nil
}

func ValidateURLFormat(urlString string) error {
	if urlString == "" {
		return fmt.Errorf("url is empty")
	}

	u, err := url.Parse(urlString)
	if err != nil {
		return fmt.Errorf("failed to parse url: %w", err)
	}

	if u.Scheme == "" {
		return fmt.Errorf("url must have a scheme")
	}
	if u.Host == "" {
		return fmt.Errorf("url must have a host")
	}
	return nil
}

func ValidateHeader(key, value string) error {
	key = strings.TrimSpace(key)
	if !httpguts.ValidHeaderFieldName(key) {
		return errors.New("invalid header name")
	}
	if !httpguts.ValidHeaderFieldValue(value) {
		return errors.New("invalid header value")
	}
	if _, ok := unsafeHTTPHeaders[strings.ToLower(key)]; ok {
		return errors.New("unsafe header")
	}
	return nil
}

func ExtractURLPath(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return ""
	}
	uri, err := url.ParseRequestURI(endpoint)
	if err != nil {
		return ""
	}
	return uri.Path
}

func JoinURLPath(base string, elems ...string) string {
	parts := make([]string, 0, len(elems)+1)
	if strings.Trim(base, "/") != "" {
		parts = append(parts, strings.Trim(base, "/"))
	}
	for _, elem := range elems {
		if strings.Trim(elem, "/") == "" {
			continue
		}
		parts = append(parts, strings.Trim(elem, "/"))
	}
	if len(parts) == 0 {
		return ""
	}
	return "/" + strings.Join(parts, "/")
}

func ExtractHostname(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}

	candidate := target
	if !strings.Contains(candidate, "://") {
		candidate = "//" + candidate
	}

	parsedURL, err := url.Parse(candidate)
	if err != nil {
		return ""
	}

	if hostname := parsedURL.Hostname(); hostname != "" {
		return hostname
	}

	host := parsedURL.Host
	if host == "" {
		host = strings.Split(parsedURL.Path, "/")[0]
	}

	if host == "" {
		return ""
	}

	if strings.Contains(host, ":") {
		if parsedHost, _, err := net.SplitHostPort(host); err == nil {
			return parsedHost
		}
	}

	return host
}

var authHeaderLowerSet = map[string]struct{}{
	"authorization":       {},
	"proxy-authorization": {},
	"cookie":              {},
	"x-api-key":           {},
	"api-key":             {},
}

var untrustedIdentityHeaderLowerSet = map[string]struct{}{
	"user-id":                  {},
	"user-name":                {},
	"user-token":               {},
	"user-email":               {},
	"user-uuid":                {},
	"x-academy-user-uuid":      {},
	"isadmin":                  {},
	"x-admin":                  {},
	"x-admin-authorized":       {},
	"x-csg-user-uuid":          {},
	"x-csg-user-name":          {},
	"x-csg-user-token":         {},
	"x-csg-acp-user":           {},
	"x-csg-desktop-credential": {},
	"x-csg-access-token":       {},
	"x-csghub-actor-id":        {},
	"x-csghub-actor-name":      {},
	"x-csghub-decision-id":     {},
	"x-csghub-policy-version":  {},
}

var untrustedIdentityHeaderPrefixes = []string{
	"x-admin",
	"x-csg-user-",
	"x-csghub-",
	"x-opencsg-user-",
	"x-user-",
}

var agentContextHeaderLowerSet = map[string]struct{}{
	"x-csg-session-id": {},
}

var agentContextHeaderPrefixes = []string{
	"x-csg-agent-",
	"x-csghub-",
}

var authQueryParamNames = []string{"jwt", "jwt_token"}

// StripAuthHeaders removes caller authentication headers before proxying to
// downstream spaces, MCP servers, edge nodes, or third-party forward targets.
func StripAuthHeaders(header http.Header) {
	if header == nil {
		return
	}
	for name := range header {
		if _, matched := authHeaderLowerSet[strings.ToLower(name)]; matched {
			delete(header, name)
		}
	}
}

// StripUntrustedIdentityHeaders removes all client-supplied internal identity
// and privilege claim headers before a proxy rebuilds trusted identity headers
// for its target service protocol. Standard headers such as User-Agent are
// preserved.
func StripUntrustedIdentityHeaders(header http.Header) {
	if header == nil {
		return
	}
	for name := range header {
		lower := strings.ToLower(name)
		if _, matched := untrustedIdentityHeaderLowerSet[lower]; matched {
			delete(header, name)
			continue
		}
		for _, prefix := range untrustedIdentityHeaderPrefixes {
			if strings.HasPrefix(lower, prefix) {
				delete(header, name)
				break
			}
		}
	}
}

// StripAgentContextHeaders removes client-supplied agent execution context and
// CSGHub proxy context headers (X-CSG-Agent-*, X-CSG-Session-Id, X-CSGHub-*)
// before proxying to downstream spaces, MCP servers, or third-party forward
// targets. Callers that legitimately forward client-selected agent/session
// routing headers (such as CSGBot / CodeAdapter) must not invoke this helper.
func StripAgentContextHeaders(header http.Header) {
	if header == nil {
		return
	}
	for name := range header {
		lower := strings.ToLower(name)
		if _, matched := agentContextHeaderLowerSet[lower]; matched {
			delete(header, name)
			continue
		}
		for _, prefix := range agentContextHeaderPrefixes {
			if strings.HasPrefix(lower, prefix) {
				delete(header, name)
				break
			}
		}
	}
}

// ExtractQueryParamFold scans all '&' and ';' separated query segments (matching
// StripQueryParams semantics) and extracts the first non-empty decoded value
// whose decoded key matches key case-insensitively.
//
// It returns:
//   - value: the first non-empty unescaped value among all matching segments
//   - present: whether any segment's decoded key matched key (even with an empty value)
//   - malformed: whether any matching segment had an invalid percent-escape in its value
func ExtractQueryParamFold(rawQuery, key string) (value string, present bool, malformed bool) {
	key = strings.TrimSpace(key)
	if rawQuery == "" || key == "" {
		return "", false, false
	}
	parts := strings.FieldsFunc(rawQuery, func(r rune) bool {
		return r == '&' || r == ';'
	})
	for _, part := range parts {
		rawKey, rawVal, _ := strings.Cut(part, "=")
		decodedKey, keyErr := url.QueryUnescape(rawKey)
		if keyErr != nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(decodedKey), key) {
			continue
		}
		present = true
		decodedVal, valErr := url.QueryUnescape(rawVal)
		if valErr != nil {
			malformed = true
			continue
		}
		if decodedVal != "" && value == "" {
			value = decodedVal
		}
	}
	return value, present, malformed
}

// StripQueryParams removes the named parameters from rawQuery (case-insensitively),
// preserving unrelated query encoding when rawQuery is valid and none of the named
// parameters are present. When rawQuery is malformed (e.g. contains ';' separators
// or invalid '%' escapes), it fails closed by splitting on both '&' and ';',
// dropping all matching parameters as well as any malformed segments, and
// re-encoding only the remaining valid parameters.
func StripQueryParams(rawQuery string, keys ...string) string {
	if rawQuery == "" || len(keys) == 0 {
		return rawQuery
	}
	stripKeys := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		normalized := strings.ToLower(strings.TrimSpace(key))
		if normalized != "" {
			stripKeys[normalized] = struct{}{}
		}
	}
	if len(stripKeys) == 0 {
		return rawQuery
	}
	query, err := url.ParseQuery(rawQuery)
	if err == nil {
		changed := false
		for existingKey := range query {
			if _, drop := stripKeys[strings.ToLower(strings.TrimSpace(existingKey))]; drop {
				query.Del(existingKey)
				changed = true
			}
		}
		if !changed {
			return rawQuery
		}
		return query.Encode()
	}

	// Malformed query: fail closed so invalid '%' escapes or ';' separators
	// can never bypass credential stripping.
	sanitized := make(url.Values)
	parts := strings.FieldsFunc(rawQuery, func(r rune) bool {
		return r == '&' || r == ';'
	})
	for _, part := range parts {
		rawKey, rawVal, _ := strings.Cut(part, "=")
		decodedKey, keyErr := url.QueryUnescape(rawKey)
		if keyErr != nil {
			continue
		}
		if _, drop := stripKeys[strings.ToLower(strings.TrimSpace(decodedKey))]; drop {
			continue
		}
		decodedVal, valErr := url.QueryUnescape(rawVal)
		if valErr != nil {
			continue
		}
		sanitized.Add(decodedKey, decodedVal)
	}
	return sanitized.Encode()
}

// StripAuthQueryParams removes jwt and jwt_token query parameters from u.
func StripAuthQueryParams(u *url.URL) {
	if u == nil || u.RawQuery == "" {
		return
	}
	u.RawQuery = StripQueryParams(u.RawQuery, authQueryParamNames...)
}

// SanitizeUntrustedProxyRequest removes caller credentials, untrusted identity
// headers, agent execution context headers, X-CSG-Guest-ID, and auth query
// parameters in a single shared boundary helper before forwarding to third-party
// or user-hosted targets (or rebuilding trusted downstream identity headers).
func SanitizeUntrustedProxyRequest(req *http.Request) {
	if req == nil {
		return
	}
	StripAuthHeaders(req.Header)
	StripUntrustedIdentityHeaders(req.Header)
	StripAgentContextHeaders(req.Header)
	req.Header.Del("X-CSG-Guest-ID")
	StripAuthQueryParams(req.URL)
}
