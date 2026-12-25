package middleware

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
)

const (
	mirrorTokenVerifiedCtxKey       = "mirrorTokenVerified"
	multiSyncAccountingDownloadPath = "/api/v1/accounting/multisync/downloads"
	maxReadOnlyLFSBatchBodyBytes    = 4 << 20
)

func firstConfig(cfgs []*config.Config) *config.Config {
	for _, cfg := range cfgs {
		if cfg != nil {
			return cfg
		}
	}
	return nil
}

// isReadOnlyCredential reports whether the authenticated request must be restricted to read-only operations.
// Trusted internal service-to-service calls authenticated with the system API token are exempt.
func isReadOnlyCredential(c *gin.Context, cfg *config.Config) (bool, string) {
	authType := httpbase.GetAuthType(c)
	if authType == httpbase.AuthTypeSystemApiKey {
		return false, ""
	}
	if authType == httpbase.AuthTypeMultiSyncToken {
		return true, "multisync_token"
	}
	if httpbase.GetMultiSyncReadOnly(c) || cfg.IsMultiSyncReadOnlyAccount(httpbase.GetCurrentUser(c)) {
		return true, "multisync_account"
	}
	if httpbase.IsReadOnlyTokenPermission(httpbase.GetCurrentTokenPermission(c)) {
		return true, "readonly_token_permission"
	}
	if c.GetBool(mirrorTokenVerifiedCtxKey) {
		return true, "mirror_token"
	}
	return false, ""
}

// IsReadOnlyMultiSyncRequest reports whether the current request is authenticated as a
// read-only multi-sync account, a multi-sync mirror token, or a read-only access token.
func IsReadOnlyMultiSyncRequest(c *gin.Context, cfg *config.Config) bool {
	restricted, _ := isReadOnlyCredential(c, cfg)
	return restricted
}

func isAllowedReadOnlyHTTPMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

// enforceMultiSyncReadOnly propagates configured read-only account state onto the request context
// and aborts mutating HTTP methods with 403 Forbidden.
func enforceMultiSyncReadOnly(c *gin.Context, cfg *config.Config, allowAccountingDownload bool) bool {
	if httpbase.GetAuthType(c) != httpbase.AuthTypeSystemApiKey && cfg.IsMultiSyncReadOnlyAccount(httpbase.GetCurrentUser(c)) {
		httpbase.SetMultiSyncReadOnly(c, true)
	}
	restricted, reason := isReadOnlyCredential(c, cfg)
	if !restricted {
		return true
	}
	if allowAccountingDownload &&
		httpbase.GetAuthType(c) == httpbase.AuthTypeMultiSyncToken &&
		c.Request.Method == http.MethodPost &&
		path.Clean("/"+c.Request.URL.Path) == multiSyncAccountingDownloadPath {
		return true
	}
	if !isAllowedReadOnlyHTTPMethod(c.Request.Method) {
		slog.WarnContext(c.Request.Context(), "Read-only multi-sync credential attempted write operation",
			slog.String("reason", reason),
			slog.String("method", c.Request.Method),
			slog.String("path", c.Request.URL.Path),
			slog.String("user", httpbase.GetCurrentUser(c)),
			slog.Any("auth_type", httpbase.GetAuthType(c)),
		)
		httpbase.ForbiddenError(c, errorx.ErrForbidden)
		c.Abort()
		return false
	}
	return true
}

// RestrictMultiSyncTokenToRead restricts multi-sync tokens, multi-sync service accounts
// (regardless of authentication method), and read-only access tokens to GET/HEAD requests.
func RestrictMultiSyncTokenToRead(cfgs ...*config.Config) gin.HandlerFunc {
	cfg := firstConfig(cfgs)
	return func(c *gin.Context) {
		if !enforceMultiSyncReadOnly(c, cfg, false) {
			return
		}
		c.Next()
	}
}

// ForbidMultiSyncReadOnlyAccount blocks any access (including GET/WebSocket/SSE) by
// read-only multi-sync accounts, multi-sync mirror tokens, or read-only access tokens on
// interactive compute, proxy, sandbox, or inference routes.
func ForbidMultiSyncReadOnlyAccount(cfgs ...*config.Config) gin.HandlerFunc {
	cfg := firstConfig(cfgs)
	return func(c *gin.Context) {
		if httpbase.GetAuthType(c) != httpbase.AuthTypeSystemApiKey && cfg.IsMultiSyncReadOnlyAccount(httpbase.GetCurrentUser(c)) {
			httpbase.SetMultiSyncReadOnly(c, true)
		}
		restricted, reason := isReadOnlyCredential(c, cfg)
		if restricted {
			slog.WarnContext(c.Request.Context(), "Read-only multi-sync credential attempted forbidden interactive/proxy route",
				slog.String("reason", reason),
				slog.String("method", c.Request.Method),
				slog.String("path", c.Request.URL.Path),
				slog.String("user", httpbase.GetCurrentUser(c)),
				slog.Any("auth_type", httpbase.GetAuthType(c)),
			)
			httpbase.ForbiddenError(c, errorx.ErrForbidden)
			c.Abort()
			return
		}
		c.Next()
	}
}

// RestrictMultiSyncGitToRead enforces read-only Git/LFS operations for multi-sync service
// accounts and read-only tokens on Git HTTP routes while preserving clone and LFS download.
func RestrictMultiSyncGitToRead(cfgs ...*config.Config) gin.HandlerFunc {
	cfg := firstConfig(cfgs)
	return func(c *gin.Context) {
		if httpbase.GetAuthType(c) != httpbase.AuthTypeSystemApiKey && cfg.IsMultiSyncReadOnlyAccount(httpbase.GetCurrentUser(c)) {
			httpbase.SetMultiSyncReadOnly(c, true)
		}
		restricted, reason := isReadOnlyCredential(c, cfg)
		if !restricted {
			c.Next()
			return
		}
		if !isAllowedGitReadOperation(c, false) {
			slog.WarnContext(c.Request.Context(), "Read-only multi-sync credential attempted Git/LFS write operation",
				slog.String("reason", reason),
				slog.String("method", c.Request.Method),
				slog.String("path", c.Request.URL.Path),
				slog.String("user", httpbase.GetCurrentUser(c)),
				slog.Any("auth_type", httpbase.GetAuthType(c)),
			)
			httpbase.ForbiddenError(c, errorx.ErrForbidden)
			c.Abort()
			return
		}
		c.Next()
	}
}

// RestrictMultiSyncMirrorProxyToRead ensures the dedicated multi-sync mirror proxy
// never forwards Git push (git-receive-pack) or LFS upload requests to the Git server.
func RestrictMultiSyncMirrorProxyToRead() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !isAllowedGitReadOperation(c, true) {
			slog.WarnContext(c.Request.Context(), "Multi-sync mirror proxy rejected non-read Git/LFS operation",
				slog.String("method", c.Request.Method),
				slog.String("path", c.Request.URL.Path),
			)
			httpbase.ForbiddenError(c, errorx.ErrForbidden)
			c.Abort()
			return
		}
		c.Next()
	}
}

func gitRouteSuffix(c *gin.Context) string {
	rawPath := c.Request.URL.Path
	repoType := c.Param("repo_type")
	namespace := c.Param("namespace")
	name := c.Param("name")
	if repoType != "" && namespace != "" && name != "" {
		prefix := "/" + repoType + "/" + namespace + "/" + name
		if strings.HasPrefix(rawPath, prefix) {
			suffix := strings.TrimPrefix(rawPath, prefix)
			if suffix == "" {
				return ""
			}
			return path.Clean("/" + suffix)
		}
	}
	return path.Clean("/" + rawPath)
}

func isAllowedGitReadOperation(c *gin.Context, mirrorProxy bool) bool {
	suffix := gitRouteSuffix(c)
	method := c.Request.Method
	switch suffix {
	case "/info/refs":
		if method != http.MethodGet && method != http.MethodHead {
			return false
		}
		if strings.Contains(c.Request.URL.RawQuery, ";") {
			return false
		}
		services := c.QueryArray("service")
		if len(services) == 0 {
			return mirrorProxy
		}
		return len(services) == 1 && services[0] == "git-upload-pack"
	case "/git-upload-pack":
		return method == http.MethodPost
	case "/info/lfs/objects/batch":
		return method == http.MethodPost && isReadOnlyLFSBatchBody(c)
	case "/info/lfs/locks":
		return method == http.MethodGet || method == http.MethodHead
	}
	if method == http.MethodGet || method == http.MethodHead {
		if strings.HasPrefix(suffix, "/info/lfs/") {
			rest := strings.TrimPrefix(suffix, "/info/lfs/")
			if mirrorProxy && strings.HasPrefix(rest, "objects/") {
				oid := strings.TrimPrefix(rest, "objects/")
				return oid != "" && !strings.Contains(oid, "/")
			}
			return rest != "" && !strings.Contains(rest, "/")
		}
		if mirrorProxy && (suffix == "/HEAD" || strings.HasPrefix(suffix, "/objects/")) {
			return true
		}
	}
	return false
}

// canonicalFoldKey maps a JSON key to the canonical representative of its
// strings.EqualFold equivalence class so duplicate and case-colliding keys
// (including Unicode simple-fold collisions matched by encoding/json) are
// rejected in linear time.
func canonicalFoldKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteByte(byte(r - ('a' - 'A')))
		case r < 128:
			b.WriteByte(byte(r))
		default:
			minR := r
			for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
				if next < minR {
					minR = next
				}
			}
			b.WriteRune(minR)
		}
	}
	return b.String()
}

// isReadOnlyLFSBatchBody validates that an LFS batch request is a single JSON
// object with no duplicate or case-colliding top-level keys, no trailing JSON
// values, and an exact "operation" field equal to "download", while restoring
// the bounded body for downstream handlers.
func isReadOnlyLFSBatchBody(c *gin.Context) bool {
	return matchesLFSBatchOperation(c, "download")
}

func matchesLFSBatchOperation(c *gin.Context, operation string) bool {
	if c.Request == nil || c.Request.Body == nil {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxReadOnlyLFSBatchBodyBytes+1))
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil || len(body) > maxReadOnlyLFSBatchBodyBytes {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return false
	}
	seenKeys := make(map[string]struct{})
	seenOp := false
	opVal := ""
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return false
		}
		key, ok := keyTok.(string)
		if !ok {
			return false
		}
		foldedKey := canonicalFoldKey(key)
		if _, dup := seenKeys[foldedKey]; dup {
			return false
		}
		seenKeys[foldedKey] = struct{}{}
		if foldedKey == "OPERATION" {
			if key != "operation" {
				return false
			}
			var val string
			if err := dec.Decode(&val); err != nil {
				return false
			}
			seenOp = true
			opVal = val
			continue
		}
		var discard json.RawMessage
		if err := dec.Decode(&discard); err != nil {
			return false
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return false
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		return false
	}
	return seenOp && opVal == operation
}

// mustUserOrgApiKey validates the inference API key auth context across CE, EE, and SaaS
// and forbids read-only multi-sync service accounts or read-only tokens from invoking inference.
func mustUserOrgApiKey(cfg *config.Config) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if httpbase.GetAuthType(ctx) != httpbase.AuthTypeSystemApiKey && cfg.IsMultiSyncReadOnlyAccount(httpbase.GetCurrentUser(ctx)) {
			httpbase.SetMultiSyncReadOnly(ctx, true)
		}
		if restricted, reason := isReadOnlyCredential(ctx, cfg); restricted {
			slog.WarnContext(ctx.Request.Context(), "Read-only multi-sync credential attempted inference API key route",
				slog.String("reason", reason),
				slog.String("method", ctx.Request.Method),
				slog.String("path", ctx.Request.URL.Path),
				slog.String("user", httpbase.GetCurrentUser(ctx)),
				slog.Any("auth_type", httpbase.GetAuthType(ctx)),
			)
			httpbase.ForbiddenError(ctx, errorx.ErrForbidden)
			ctx.Abort()
			return
		}
		authType := httpbase.GetAuthType(ctx)
		apikey := httpbase.GetAccessToken(ctx)
		tokenName := httpbase.GetCurrentTokenName(ctx)
		currentNamespaceUUID := httpbase.GetCurrentNamespaceUUID(ctx)
		if len(currentNamespaceUUID) < 1 {
			currentNamespaceUUID = httpbase.GetCurrentUserUUID(ctx)
			httpbase.SetCurrentNamespaceUUID(ctx, currentNamespaceUUID)
		}
		if authType != httpbase.AuthTypeUserOrgApiKey &&
			authType != httpbase.AuthTypeAgentAccessToken &&
			authType != httpbase.AuthTypeOAuthAccessToken {
			slog.ErrorContext(ctx.Request.Context(), "invalid auth type", slog.Any("authType", authType), slog.Any("nsuuid", currentNamespaceUUID), slog.String("tokenName", tokenName))
			httpbase.UnauthorizedError(ctx, fmt.Errorf("token %s invalid auth type", tokenName))
			ctx.Abort()
			return
		}
		if len(currentNamespaceUUID) < 1 || len(apikey) < 1 {
			slog.ErrorContext(ctx.Request.Context(), "invalid token",
				slog.Any("nsuuid", currentNamespaceUUID), slog.String("tokenName", tokenName))
			httpbase.UnauthorizedError(ctx, fmt.Errorf("token %s invalid", tokenName))
			ctx.Abort()
			return
		}
		ctx.Next()
	}
}
