package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/proxy"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/trace"
)

const (
	// defaultPlaygroundProxyMaxBodyBytes is a coarse guard against unbounded
	// uploads. The gateway still enforces its per-endpoint limits.
	defaultPlaygroundProxyMaxBodyBytes int64 = 64 << 20
)

// playgroundProxyMaxBodyBytes is a variable so focused tests can lower the
// limit without streaming a 64 MiB body.
var playgroundProxyMaxBodyBytes = defaultPlaygroundProxyMaxBodyBytes

// playgroundPresetEndpoints is the inference surface the playground proxy
// exposes by default. It is an explicit capability boundary, not a denylist:
// management endpoints (e.g. POST /v1/audio/voices) are deliberately absent,
// because the injected shared key resolves to its creator's identity at the
// gateway. Operators may append more inference endpoints through
// AIGateway.PlaygroundExtraInferenceEndpoints; management/internal paths are
// rejected even there.
var playgroundPresetEndpoints = []string{
	"POST /v1/chat/completions",
	"POST /v1/responses",
	"POST /v1/messages",
	"POST /anthropic/v1/messages",
	"POST /v1/embeddings",
	"POST /v1/rerank",
	"POST /v1/images/generations",
	"POST /v1/images/edits",
	"POST /v1/audio/speech",
	"POST /v1/audio/speech/batch",
	"POST /v1/audio/transcriptions",
	"POST /v1/ocr",
	"POST /v1/detections",
	"POST /v1/segmentations",
	"POST /v1/systemone",
	"GET /v1/audio/voices",
}

// playgroundDeniedPathPrefixes is a fail-fast safety net for configured extras
// and for accidental preset mistakes. It never widens the allowlist; the
// allowlist itself is the capability boundary.
var playgroundDeniedPathPrefixes = []string{
	"/v1/mcp",
	"/v1/gateway/mcp",
	"/v1/agent",
	"/v1/sandboxes",
	"/v1/shared/sandboxes",
	"/v1/llmwikis",
	"/v1/admin",
}

// playgroundForwardHeaders is the allowlist of client headers forwarded to the
// gateway. Everything else — credentials, cookies, forwarding and actor
// headers — is dropped before the server-side key is injected.
var playgroundForwardHeaders = map[string]struct{}{
	"content-type":    {},
	"accept":          {},
	"accept-language": {},
	"user-agent":      {},
	"x-request-id":    {},
	"x-pii-check":     {},
	"traceparent":     {},
	"tracestate":      {},
	"baggage":         {},
}

// AIGatewayPlaygroundProxyHandler proxies model-playground inference calls to
// the configured AI Gateway with a server-resolved builtin key. The browser
// only ever presents its own user session; the organization/personal key never
// leaves the server.
type AIGatewayPlaygroundProxyHandler struct {
	reverseProxy     proxy.ErrorReportingReverseProxy
	userSvcClient    rpc.UserSvcClient
	allowedEndpoints map[string]struct{}
}

// NewAIGatewayPlaygroundProxyHandler builds the proxy against the in-cluster
// gateway origin. The target is server configuration only: a client-supplied
// host or scheme is never honored.
func NewAIGatewayPlaygroundProxyHandler(config *config.Config) (*AIGatewayPlaygroundProxyHandler, error) {
	target := config.InternalAIGatewayURL()
	targetURL, err := url.Parse(target)
	if err != nil {
		return nil, fmt.Errorf("parse aigateway internal url: %w", err)
	}
	if targetURL.Scheme != "http" && targetURL.Scheme != "https" {
		return nil, fmt.Errorf("aigateway internal url must be http(s): %q", target)
	}
	if targetURL.Host == "" {
		return nil, fmt.Errorf("aigateway internal url has no host: %q", target)
	}
	if targetURL.Path != "" && targetURL.Path != "/" {
		return nil, fmt.Errorf("aigateway internal url must not carry a path: %q", target)
	}

	reverseProxy, err := proxy.NewReverseProxy(
		target,
		// The client header map is rebuilt from an allowlist before proxying,
		// so these deletions are defense in depth for anything that slips
		// through. Authorization is NOT listed here: the Director runs after
		// the handler injects the server-side key.
		proxy.WithoutRequestHeaders("Cookie", "Proxy-Authorization"),
		proxy.WithoutAcceptEncoding(),
		// Streaming inference (SSE) must not wait for a buffer to fill.
		proxy.WithFlushInterval(-1),
		proxy.WithResponseModifier(func(resp *http.Response) error {
			// The proxy shares the API origin with the browser session: a
			// gateway cookie must never land there.
			resp.Header.Del("Set-Cookie")
			// The API may sit behind nginx; without this SSE is buffered by
			// the ingress even though the service flushes every write.
			if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
				resp.Header.Set("X-Accel-Buffering", "no")
			}
			return nil
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("create aigateway playground reverse proxy: %w", err)
	}
	errorReportingProxy, ok := reverseProxy.(proxy.ErrorReportingReverseProxy)
	if !ok {
		return nil, errors.New("aigateway playground reverse proxy does not report errors")
	}

	allowedEndpoints, err := buildPlaygroundAllowedEndpoints(config.AIGateway.PlaygroundExtraInferenceEndpoints)
	if err != nil {
		return nil, fmt.Errorf("aigateway playground endpoints: %w", err)
	}

	userSvcClient := rpc.NewUserSvcHttpClient(
		fmt.Sprintf("%s:%d", config.User.Host, config.User.Port),
		rpc.AuthWithApiKey(config.APIToken),
	)
	return &AIGatewayPlaygroundProxyHandler{
		reverseProxy:     errorReportingProxy,
		userSvcClient:    userSvcClient,
		allowedEndpoints: allowedEndpoints,
	}, nil
}

// Proxy is the gin handler registered at /api/v1/aigateway/playground/*path.
func (h *AIGatewayPlaygroundProxyHandler) Proxy() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		startedAt := time.Now()

		gatewayPath, ok := h.validateGatewayPath(ctx.Request.Method, ctx.Param("path"))
		if !ok {
			httpbase.BadRequest(ctx, "playground endpoint is not allowed")
			return
		}

		// This route exists for browser user sessions. API keys (including the
		// organization key) and the platform token are not identities this
		// proxy can re-check against memberships.
		authType := httpbase.GetAuthType(ctx)
		if authType != httpbase.AuthTypeJwt && authType != httpbase.AuthTypeAccessToken {
			httpbase.ForbiddenError(ctx, errors.New("playground proxy requires a user session"))
			return
		}
		username := httpbase.GetCurrentUser(ctx)
		userUUID := httpbase.GetCurrentUserUUID(ctx)
		if username == "" {
			httpbase.UnauthorizedError(ctx, errors.New("missing authenticated user"))
			return
		}

		namespaceType, namespaceUUID, ok := playgroundNamespaceSelection(ctx)
		if !ok {
			return
		}
		if ctx.Request.ContentLength > playgroundProxyMaxBodyBytes {
			ctx.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, httpbase.R{
				Msg: "playground request body is too large",
			})
			return
		}
		// Chunked requests have no Content-Length; bound the body while it is
		// streamed so a client cannot bypass the size guard.
		if playgroundProxyMaxBodyBytes > 0 {
			ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, playgroundProxyMaxBodyBytes)
		}

		// Membership is verified on every request; a removed member loses
		// access immediately even though the shared key stays valid. The key
		// lookup is bounded so a hung user service cannot hang the inference
		// request indefinitely.
		keyCtx, cancelKey := context.WithTimeout(ctx.Request.Context(), 5*time.Second)
		key, err := h.userSvcClient.GetPlaygroundBuiltinKey(
			keyCtx, username, userUUID, namespaceType, namespaceUUID,
		)
		cancelKey()
		if err != nil {
			if errors.Is(err, errorx.ErrForbidden) {
				httpbase.ForbiddenError(ctx, errors.New("current user cannot use the selected namespace"))
				return
			}
			slog.ErrorContext(ctx.Request.Context(), "failed to resolve playground builtin key",
				slog.String("user_uuid", userUUID),
				slog.String("namespace_type", namespaceType),
				slog.String("namespace_uuid", namespaceUUID),
				slog.Any("error", err))
			ctx.AbortWithStatusJSON(http.StatusBadGateway, httpbase.R{
				Msg: "failed to resolve playground credential",
			})
			return
		}

		sanitizePlaygroundRequest(ctx.Request)
		ctx.Request.Header.Set(types.HeaderAuthorization, types.HeaderBearerPrefix+key)
		trace.PropagateTrace(ctx.Request.Context(), ctx.Request.Header)
		ctx.Request.URL.RawPath = ""

		proxyErr := h.reverseProxy.ServeHTTPWithError(ctx.Writer, ctx.Request, gatewayPath, "")
		if proxyErr != nil && !ctx.Writer.Written() {
			// Transport errors are already mapped by the reverse proxy; this
			// covers a recovered panic before anything reached the client.
			ctx.AbortWithStatusJSON(http.StatusBadGateway, httpbase.R{
				Msg: "playground proxy failed",
			})
		}

		attrs := []any{
			slog.String("user_uuid", userUUID),
			slog.String("namespace_type", namespaceType),
			slog.String("namespace_uuid", namespaceUUID),
			slog.String("method", ctx.Request.Method),
			slog.String("path", gatewayPath),
			slog.Int("status", ctx.Writer.Status()),
			slog.Int64("latency_ms", time.Since(startedAt).Milliseconds()),
		}
		if proxyErr != nil {
			attrs = append(attrs, slog.Any("error", proxyErr))
			slog.WarnContext(ctx.Request.Context(), "aigateway playground proxy failed", attrs...)
			return
		}
		slog.InfoContext(ctx.Request.Context(), "aigateway playground request", attrs...)
	}
}

// playgroundNamespaceSelection normalizes the client selection. A personal
// selection never carries a uuid: the server resolves the caller's own
// namespace, so a forged uuid cannot widen visibility.
func playgroundNamespaceSelection(ctx *gin.Context) (string, string, bool) {
	namespaceType := strings.ToLower(strings.TrimSpace(ctx.Query("namespace_type")))
	namespaceUUID := strings.TrimSpace(ctx.Query("namespace_uuid"))
	switch namespaceType {
	case "", "user":
		return "user", "", true
	case "organization", "org":
		if namespaceUUID == "" {
			httpbase.BadRequest(ctx, "namespace_uuid is required for an organization selection")
			return "", "", false
		}
		return "organization", namespaceUUID, true
	default:
		httpbase.BadRequest(ctx, "invalid namespace_type")
		return "", "", false
	}
}

// sanitizePlaygroundRequest rebuilds the header/query from allowlists so client
// credentials, cookies, forwarding headers and identity assertions never reach
// the gateway. The body is left untouched (JSON, multipart and binary streams
// pass through verbatim).
func sanitizePlaygroundRequest(req *http.Request) {
	header := make(http.Header, len(playgroundForwardHeaders))
	for name, values := range req.Header {
		if _, ok := playgroundForwardHeaders[strings.ToLower(name)]; !ok {
			continue
		}
		header[http.CanonicalHeaderKey(name)] = append([]string(nil), values...)
	}
	req.Header = header

	query := req.URL.Query()
	for _, key := range []string{
		"namespace_type", "namespace_uuid",
		"current_user", "current_user_uuid",
		"jwt", "token", "access_token",
	} {
		query.Del(key)
	}
	req.URL.RawQuery = query.Encode()
}

// buildPlaygroundAllowedEndpoints combines the hardcoded inference preset with
// the configured extras. Invalid or management/internal extras abort startup:
// a permissive path must be a deliberate, reviewed code change, never a runtime
// configuration that silently grants the shared key's creator privileges.
func buildPlaygroundAllowedEndpoints(extras []string) (map[string]struct{}, error) {
	allowed := make(map[string]struct{}, len(playgroundPresetEndpoints)+len(extras))
	for _, entry := range playgroundPresetEndpoints {
		method, path, err := normalizePlaygroundEndpoint(entry)
		if err != nil {
			return nil, err
		}
		if isPlaygroundDeniedEndpoint(method, path) {
			return nil, fmt.Errorf("preset endpoint %q is a management/internal path", entry)
		}
		allowed[method+" "+path] = struct{}{}
	}
	for _, entry := range extras {
		method, path, err := normalizePlaygroundEndpoint(entry)
		if err != nil {
			return nil, err
		}
		if isPlaygroundDeniedEndpoint(method, path) {
			return nil, fmt.Errorf("extra endpoint %q is a management/internal path", entry)
		}
		allowed[method+" "+path] = struct{}{}
	}
	return allowed, nil
}

// normalizePlaygroundEndpoint parses a "METHOD /path" entry and enforces the
// inference-path shape.
func normalizePlaygroundEndpoint(entry string) (string, string, error) {
	fields := strings.Fields(entry)
	if len(fields) != 2 {
		return "", "", fmt.Errorf("endpoint %q must be \"METHOD /path\"", entry)
	}
	method := strings.ToUpper(fields[0])
	path := fields[1]
	if !validatePlaygroundPathShape(method, path) {
		return "", "", fmt.Errorf("endpoint %q is not a supported inference path", entry)
	}
	return method, path, nil
}

// validatePlaygroundPathShape enforces the public gateway API surface and
// rejects absolute URLs, traversal segments, encoded separators and control
// characters before anything touches the gateway.
func validatePlaygroundPathShape(method, path string) bool {
	if method != http.MethodGet && method != http.MethodPost {
		return false
	}
	if !strings.HasPrefix(path, "/v1/") && !strings.HasPrefix(path, "/anthropic/v1/") {
		return false
	}
	if !utf8.ValidString(path) || strings.Contains(path, `\`) || strings.Contains(path, "://") {
		return false
	}
	for _, char := range path {
		if char < 0x20 || char == 0x7f {
			return false
		}
	}
	lowerPath := strings.ToLower(path)
	for _, encoded := range []string{"%2e", "%2f", "%5c", "%00"} {
		if strings.Contains(lowerPath, encoded) {
			return false
		}
	}
	for _, segment := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// isPlaygroundDeniedEndpoint is the fail-fast guard: voice management would run
// with the shared key creator's identity, and MCP/agent/sandbox/admin surfaces
// are not model experience.
func isPlaygroundDeniedEndpoint(method, path string) bool {
	lowerPath := strings.ToLower(path)
	if lowerPath == "/v1/audio/voices" || strings.HasPrefix(lowerPath, "/v1/audio/voices/") {
		// Only the read-only voice list is inference-adjacent. Upload, update
		// and delete are management operations.
		return !(method == http.MethodGet && lowerPath == "/v1/audio/voices")
	}
	for _, denied := range playgroundDeniedPathPrefixes {
		if lowerPath == denied || strings.HasPrefix(lowerPath, denied+"/") {
			return true
		}
	}
	return false
}

// validateGatewayPath is the request-time capability check: exact method+path
// allowlist, plus the management/internal guard.
func (h *AIGatewayPlaygroundProxyHandler) validateGatewayPath(method, path string) (string, bool) {
	if !validatePlaygroundPathShape(method, path) {
		return "", false
	}
	if isPlaygroundDeniedEndpoint(method, path) {
		return "", false
	}
	_, ok := h.allowedEndpoints[method+" "+path]
	return path, ok
}
