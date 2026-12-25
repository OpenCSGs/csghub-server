package httpbase

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

// ShouldRedirectAfterAuthQueryStrip reports whether the request is a browser
// navigation (non-WebSocket GET or HEAD) that should be redirected after
// stripping authentication query parameters such as jwt or jwt_token.
func ShouldRedirectAfterAuthQueryStrip(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	return (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) &&
		!strings.EqualFold(c.GetHeader("Upgrade"), "websocket")
}

// SanitizedSameOriginRedirectLocation returns a normalized same-origin path
// and query string derived from targetURL, ensuring a single leading "/" so
// protocol-relative targets like "//evil.example" cannot trigger open redirects.
func SanitizedSameOriginRedirectLocation(targetURL *url.URL) string {
	if targetURL == nil {
		return "/"
	}
	location := targetURL.RequestURI()
	if !strings.HasPrefix(location, "/") {
		location = "/" + location
	}
	if strings.HasPrefix(location, "//") {
		location = "/" + strings.TrimLeft(location, "/")
	}
	return location
}

// RedirectAfterAuthQueryStrip writes a non-cacheable, no-referrer same-origin
// redirect to the sanitized targetURL and aborts the Gin handler chain.
func RedirectAfterAuthQueryStrip(c *gin.Context, statusCode int, targetURL *url.URL) {
	if c == nil {
		return
	}
	if targetURL == nil && c.Request != nil {
		targetURL = c.Request.URL
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Redirect(statusCode, SanitizedSameOriginRedirectLocation(targetURL))
	c.Abort()
}
