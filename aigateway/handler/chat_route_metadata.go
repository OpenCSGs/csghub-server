package handler

import (
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
)

const (
	chatRouteMetadataRequestHeader = "CSG-Router-Route-Metadata"
	chatRoutedModelHeader          = "CSG-Router-Routed-Model"
	chatRouteMetadataContextKey    = "aigateway.chatRouteMetadata"
	chatStreamEndNonceContextKey   = "aigateway.chatStreamEndNonce"
	chatStreamEndProbe             = "Probe-EOF"
)

// Keep this in sync with semantic_model's turn_collect.stream_completion:
// POST /v1/chat/completions uses "Probe-EOF <uuid4().hex>" (32 lowercase hex digits).
var chatStreamEndNoncePattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

// Only Chat Completions interprets this header as an opt-in. The shared archive
// proxy also strips it for Responses, Messages, and other proxied endpoints.
func captureChatRouteMetadata(c *gin.Context) {
	option := c.Request.Header.Get(chatRouteMetadataRequestHeader)
	c.Request.Header.Del(chatRouteMetadataRequestHeader)
	if httpbase.GetAuthType(c) != httpbase.AuthTypeUserOrgApiKey {
		return
	}
	if option == "Probe" {
		c.Set(chatRouteMetadataContextKey, true)
		return
	}
	probe, nonce, _ := strings.Cut(option, " ")
	if probe != chatStreamEndProbe {
		return
	}
	if !chatStreamEndNoncePattern.MatchString(nonce) {
		slog.DebugContext(c.Request.Context(), "ignored router EOF probe with malformed nonce")
		return
	}
	c.Set(chatRouteMetadataContextKey, true)
	c.Set(chatStreamEndNonceContextKey, nonce)
}

type chatProbeStreamEnd struct {
	framed bool
}

func (end *chatProbeStreamEnd) prepare(response *http.Response) error {
	// A connection-close-delimited HTTP/1.x body can end with EOF after a
	// broken connection. Only explicit framing can prove that it ended cleanly.
	end.framed = isChatProbeSSE(response.Header) && (response.ProtoMajor >= 2 ||
		response.ContentLength >= 0 || slices.Contains(response.TransferEncoding, "chunked"))
	if end.framed {
		// The downstream body may include a Gateway-generated SSE comment.
		response.Header.Del("Content-Length")
		response.ContentLength = -1
	}
	return nil
}

func isChatProbeSSE(header http.Header) bool {
	mediaType, _, _ := mime.ParseMediaType(header.Get("Content-Type"))
	encoding := header.Get("Content-Encoding")
	return mediaType == "text/event-stream" && (encoding == "" || encoding == "identity")
}

// The proxy can close a downstream HTTP 200 cleanly after recovering from an
// upstream read failure. A probe nonce lets Worker distinguish those endings.
func (end chatProbeStreamEnd) write(c *gin.Context, nonce string, attempt *chatRetryResponseWriter, proxyErr error) {
	if !end.framed || nonce == "" || proxyErr != nil || c.Request.Context().Err() != nil ||
		attempt.StatusCode() != http.StatusOK || !attempt.StreamStarted() {
		return
	}
	if !isChatProbeSSE(attempt.Header()) {
		return
	}
	writer, ok := attempt.downstream.(*ResponseWriterWrapper)
	if !ok || writer.eventStreamDecoder.HasPendingEvent() {
		return
	}
	// Send a comment past the SSE response transformer. The nonce was stripped
	// from the upstream request, so the provider cannot attest to its own EOF.
	if _, err := c.Writer.WriteString("\n\n: csg-router-upstream-eof " + nonce + "\n\n"); err == nil {
		c.Writer.Flush()
	}
}
