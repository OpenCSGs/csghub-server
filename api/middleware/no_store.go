package middleware

import (
	"path"
	"strings"

	"github.com/gin-gonic/gin"
)

type noStoreResponseWriter struct {
	gin.ResponseWriter
}

func (w *noStoreResponseWriter) enforceHeaders() {
	h := w.ResponseWriter.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	h.Set("Referrer-Policy", "no-referrer")
}

func (w *noStoreResponseWriter) WriteHeader(code int) {
	if !w.Written() {
		w.enforceHeaders()
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *noStoreResponseWriter) WriteHeaderNow() {
	if !w.Written() {
		w.enforceHeaders()
	}
	w.ResponseWriter.WriteHeaderNow()
}

func (w *noStoreResponseWriter) Write(data []byte) (int, error) {
	if !w.Written() {
		w.enforceHeaders()
	}
	return w.ResponseWriter.Write(data)
}

func (w *noStoreResponseWriter) WriteString(s string) (int, error) {
	if !w.Written() {
		w.enforceHeaders()
	}
	return w.ResponseWriter.WriteString(s)
}

// NoStoreNoReferrer sets Cache-Control: no-store, Pragma: no-cache, and
// Referrer-Policy: no-referrer before downstream authentication or handler
// execution, and ensures single-valued headers even on proxied responses.
func NoStoreNoReferrer() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		applyNoStoreNoReferrer(ctx)
		ctx.Next()
	}
}

// NoStoreNoReferrerForPaths applies NoStoreNoReferrer when the cleaned request
// path matches one of the configured sensitive paths. Registering it before
// global authentication ensures early auth errors also carry the headers.
func NoStoreNoReferrerForPaths(paths ...string) gin.HandlerFunc {
	allowed := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		cleaned := cleanHeaderPolicyPath(p)
		if cleaned != "" {
			allowed[cleaned] = struct{}{}
		}
	}
	return func(ctx *gin.Context) {
		if ctx.Request != nil && ctx.Request.URL != nil {
			if _, ok := allowed[cleanHeaderPolicyPath(ctx.Request.URL.Path)]; ok {
				applyNoStoreNoReferrer(ctx)
			}
		}
		ctx.Next()
	}
}

// SensitiveFederationProxyNoStoreNoReferrer enforces no-store and no-referrer
// headers before global authentication for sensitive federation proxy routes.
func SensitiveFederationProxyNoStoreNoReferrer() gin.HandlerFunc {
	return NoStoreNoReferrerForPaths(
		"/api/v1/federation-adapter/oauth/authorize",
		"/api/v1/federation-adapter/oauth/callback",
		"/api/v1/federation-adapter/authorizations/access_token",
		"/api/v1/federation-adapter/redirect",
	)
}

// SensitiveOAuthNoStoreNoReferrer enforces no-store and no-referrer headers before
// global authentication for OAuth 2.1 routes so early 401/403 responses on URLs
// carrying ?flow_token=... never leak via caches or Referer headers.
func SensitiveOAuthNoStoreNoReferrer() gin.HandlerFunc {
	return NoStoreNoReferrerForPaths(
		"/.well-known/oauth-authorization-server",
		"/api/v1/oauth/metadata",
		"/api/v1/oauth/authorize",
		"/api/v1/oauth/authorize/context",
		"/api/v1/oauth/authorize/decision",
		"/api/v1/oauth/token",
		"/api/v1/oauth/revoke",
	)
}

func applyNoStoreNoReferrer(ctx *gin.Context) {
	if _, ok := ctx.Writer.(*noStoreResponseWriter); !ok {
		ctx.Writer = &noStoreResponseWriter{ResponseWriter: ctx.Writer}
	}
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Pragma", "no-cache")
	ctx.Header("Referrer-Policy", "no-referrer")
}

func cleanHeaderPolicyPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.HasPrefix(trimmed, "/") {
		trimmed = "/" + trimmed
	}
	return strings.TrimRight(path.Clean(trimmed), "/")
}
