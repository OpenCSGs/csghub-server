package middleware

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
	"golang.org/x/net/http/httpguts"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/utils/trace"
)

// BuildCORS returns the shared gin CORS middleware driven by an origin
// whitelist. It replaces the previous global AllowAllOrigins+AllowCredentials
// combination (CWE-942, issue #1430): whitelisted origins get their exact
// origin echoed back in Access-Control-Allow-Origin together with
// Access-Control-Allow-Credentials, while any other foreign origin is rejected
// with 403 and receives no cross-origin read headers. Requests without an
// Origin header and same-origin browser requests are passed through untouched.
// When config.CORS.AllowedOrigins carries at least one valid entry the
// whitelist is exactly that list; when it is empty the fallback in
// collectAllowedOrigins applies instead.
func BuildCORS(config *config.Config) gin.HandlerFunc {
	return buildCORS(config, cors.Config{AllowHeaders: []string{"*"}, AllowMethods: []string{"*"}}, nil)
}

// BuildGatewayCORS applies the shared origin whitelist and handles the request
// headers used by browser-based SDKs, including Authorization.
func BuildGatewayCORS(config *config.Config) gin.HandlerFunc {
	return buildCORS(config, cors.Config{
		AllowMethods: []string{
			http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
			http.MethodPatch, http.MethodDelete, http.MethodOptions,
		},
		ExposeHeaders: []string{trace.HeaderRequestID},
	}, allowGatewayPreflightHeaders)
}

func buildCORS(config *config.Config, policy cors.Config, onAllowed func(*gin.Context)) gin.HandlerFunc {
	origins := collectAllowedOrigins(config)
	policy.AllowCredentials = true
	policy.AllowOriginWithContextFunc = func(c *gin.Context, origin string) bool {
		if !matchCORSOrigin(origins, origin) {
			recordCORSRejection(c, origin)
			return false
		}
		if onAllowed != nil {
			onAllowed(c)
		}
		return true
	}
	return cors.New(policy)
}

func allowGatewayPreflightHeaders(c *gin.Context) {
	if c.Request.Method == http.MethodOptions {
		c.Header("Access-Control-Allow-Headers", preflightRequestedHeaders(c.Request.Header.Values("Access-Control-Request-Headers")))
	}
}

func preflightRequestedHeaders(values []string) string {
	var headers []string
	for _, value := range values {
		for _, name := range strings.Split(value, ",") {
			name = strings.TrimSpace(name)
			if name != "*" && httpguts.ValidHeaderFieldName(name) {
				headers = append(headers, http.CanonicalHeaderKey(name))
			}
		}
	}
	return strings.Join(headers, ", ")
}

// CORSOriginDenied identifies an origin rejected by the configured whitelist.
const CORSOriginDenied = "cors_origin_denied"

const corsRejectedOriginKey = "corsRejectedOrigin"

func recordCORSRejection(c *gin.Context, origin string) {
	origin = diagnosticCORSOrigin(origin)
	c.Set(corsRejectedOriginKey, origin)
	oteltrace.SpanFromContext(c.Request.Context()).SetAttributes(
		attribute.String("error.type", CORSOriginDenied),
		attribute.String("cors.origin", origin),
		attribute.String("request.id", trace.GetTraceIDInGinContext(c)),
	)
}

// RejectedCORSOrigin returns the origin recorded for a rejected CORS request.
func RejectedCORSOrigin(c *gin.Context) (string, bool) {
	origin := c.GetString(corsRejectedOriginKey)
	return origin, origin != ""
}

func diagnosticCORSOrigin(raw string) string {
	const maxOriginLength = 256
	raw = strings.TrimSpace(raw)
	if raw == "null" {
		return raw
	}
	if len(raw) > maxOriginLength {
		return "invalid"
	}
	origin, err := url.Parse(raw)
	if err != nil || origin.User != nil || origin.Hostname() == "" ||
		(origin.Scheme != "http" && origin.Scheme != "https") ||
		(origin.Path != "" && origin.Path != "/") || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" {
		return "invalid"
	}
	return strings.ToLower(origin.Scheme + "://" + origin.Host)
}

// collectAllowedOrigins resolves the effective CORS whitelist. An explicit
// CORS.AllowedOrigins list with at least one valid entry wins outright and
// disables derivation, giving deployments full control (including narrowing).
// An empty or entirely invalid list falls back to the deployment's own
// addresses: the exact origins of the frontend (Frontend.URL) and the API
// (APIServer.PublicDomain), and a per-label subdomain wildcard over both
// schemes for Space.PublicRootDomain (space instances are exposed at
// <instance>.<PublicRootDomain>). Invalid entries are dropped with a warning;
// duplicates are removed. The resolved list is logged so the effective policy
// can be verified at startup.
func collectAllowedOrigins(config *config.Config) []string {
	add := func(origins []string, entry string) []string {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return origins
		}
		normalized := strings.TrimSuffix(strings.ToLower(entry), "/")
		if _, _, ok := splitOrigin(normalized); !ok {
			slog.Warn("ignoring invalid CORS allowed origin", "origin", entry)
			return origins
		}
		for _, existing := range origins {
			if existing == normalized {
				return origins
			}
		}
		return append(origins, normalized)
	}

	explicit := make([]string, 0, len(config.CORS.AllowedOrigins))
	for _, entry := range config.CORS.AllowedOrigins {
		explicit = add(explicit, entry)
	}
	if len(explicit) > 0 {
		slog.Info("CORS allowed origins from explicit config", "origins", explicit)
		return explicit
	}

	origins := make([]string, 0, 4)
	origins = add(origins, config.Frontend.URL)
	origins = add(origins, config.APIServer.PublicDomain)
	if root := strings.ToLower(strings.TrimSpace(config.Space.PublicRootDomain)); root != "" &&
		!strings.ContainsAny(root, "/:") {
		origins = add(origins, "https://*."+root)
		origins = add(origins, "http://*."+root)
	}
	slog.Info("CORS allowed origins derived from deployment config", "origins", origins)
	return origins
}

// matchCORSOrigin reports whether origin is covered by one of the whitelist
// entries. An entry that is not a valid origin never matches. The wildcard
// label "*" matches exactly one host label, following DNS wildcard semantics:
// "https://*.opencsg.com" matches "https://a.opencsg.com" but neither
// "https://a.b.opencsg.com" nor "https://evil-opencsg.com".
func matchCORSOrigin(patterns []string, origin string) bool {
	scheme, host, ok := splitOrigin(origin)
	if !ok {
		return false
	}
	for _, pattern := range patterns {
		pScheme, pHost, ok := splitOrigin(pattern)
		if !ok || pScheme != scheme {
			continue
		}
		if matchOriginHost(pHost, host) {
			return true
		}
	}
	return false
}

// matchOriginHost compares host labels pairwise; a "*" pattern label matches
// any single non-empty host label.
func matchOriginHost(pattern, host string) bool {
	patternLabels := strings.Split(pattern, ".")
	hostLabels := strings.Split(host, ".")
	if len(patternLabels) != len(hostLabels) {
		return false
	}
	for i, patternLabel := range patternLabels {
		if patternLabel == "*" {
			if hostLabels[i] == "" {
				return false
			}
			continue
		}
		if patternLabel != hostLabels[i] {
			return false
		}
	}
	return true
}

// splitOrigin normalizes an origin (lowercase scheme and host, no trailing
// slash) and validates that it carries a scheme and a host but no path.
func splitOrigin(value string) (scheme, host string, ok bool) {
	normalized := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), "/")
	if normalized == "" {
		return "", "", false
	}
	parsed, err := url.Parse(normalized)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.Path != "" {
		return "", "", false
	}
	return parsed.Scheme, parsed.Host, true
}
