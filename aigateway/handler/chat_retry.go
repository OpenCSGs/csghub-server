package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"opencsg.com/csghub-server/aigateway/types"

	commontypes "opencsg.com/csghub-server/common/types"
	commonutils "opencsg.com/csghub-server/common/utils/common"
)

const defaultChatMaxFallbackAttempts = 2

// chatErrorBodyCaptureLimit caps how many bytes of a passthrough failed
// response are recorded, so a huge upstream error page cannot balloon
// gateway memory before the log-level truncation applies.
const chatErrorBodyCaptureLimit = 4 * 1024

// chatBufferedErrorBodyLimit caps the buffered error body retained for replay
// when all fallback attempts fail, preventing oversized upstream error pages
// from exhausting gateway memory while preserving normal JSON error payloads.
const chatBufferedErrorBodyLimit = 64 * 1024

type retryBufferOptions struct {
	bufferRetryable    bool
	bufferClientErrors bool
	protocol           types.Protocol
}

type chatRetryResponseWriter struct {
	downstream    types.HTTPResponseWriter
	headers       http.Header
	routedModel   string
	protocol      types.Protocol
	statusCode    int
	buffering     bool
	committed     bool
	streamStarted bool
	firstWriteAt  time.Time
	// bufferRetryable holds back retryable upstream failures (>400, !=499)
	// before the first byte is committed to downstream so another upstream or
	// ranked model can replace the response.
	bufferRetryable bool
	// bufferClientErrors holds back a client-argument failure (400) as
	// well, because the request still has another ranked model to try.
	// Such a failure is not worth another upstream of the same model, but
	// it is worth another model: the caller asked the gateway to choose,
	// so a model that rejects the request is the gateway's to route
	// around.  Streaming the 400 through would commit the response and
	// leave nothing to replace.
	bufferClientErrors bool
	bufferedBody       bytes.Buffer
	bufferedTruncated  bool
	// errorBody records body bytes of failed responses that were streamed
	// straight through to the client (client-argument errors such as 400
	// are not retried and never enter bufferedBody), so they stay available
	// for diagnostic logging after the attempt.
	errorBody bytes.Buffer
}

func newChatRetryResponseWriter(downstream types.HTTPResponseWriter) *chatRetryResponseWriter {
	return newChatRetryResponseWriterWithOptions(downstream, retryBufferOptions{
		bufferRetryable: true,
	})
}

// newChatRetryResponseWriterWithClientErrors builds the attempt writer for a
// request that can still be served by another model, so a client-argument
// failure is buffered rather than committed to the client.
func newChatRetryResponseWriterWithClientErrors(downstream types.HTTPResponseWriter, bufferClientErrors bool) *chatRetryResponseWriter {
	return newChatRetryResponseWriterWithOptions(downstream, retryBufferOptions{
		bufferRetryable:    true,
		bufferClientErrors: bufferClientErrors,
	})
}

// newChatRetryResponseWriterWithOptions builds an attempt response writer with
// explicit buffering controls so bound or terminal attempts can stream errors
// directly while retryable attempts buffer bounded error responses before the
// first byte is committed.
func newChatRetryResponseWriterWithOptions(downstream types.HTTPResponseWriter, opts retryBufferOptions) *chatRetryResponseWriter {
	return &chatRetryResponseWriter{
		downstream:         downstream,
		headers:            make(http.Header),
		protocol:           opts.protocol,
		bufferRetryable:    opts.bufferRetryable,
		bufferClientErrors: opts.bufferClientErrors,
	}
}

// shouldBuffer reports whether a failure of this status can still be
// replaced by another attempt, and therefore must not reach the client
// yet.  A client-closed connection is never buffered: there is nobody
// left to send a replacement to.
func (w *chatRetryResponseWriter) shouldBuffer(statusCode int) bool {
	if w.bufferRetryable && types.ShouldAttemptFailureStatus(statusCode) {
		return true
	}
	return w.bufferClientErrors && statusCode == http.StatusBadRequest
}

func (w *chatRetryResponseWriter) Header() http.Header {
	return w.headers
}

func (w *chatRetryResponseWriter) WriteHeader(statusCode int) {
	if w.committed {
		return
	}
	w.statusCode = statusCode
	if w.shouldBuffer(statusCode) {
		w.buffering = true
		return
	}
	w.commit(statusCode)
}

func (w *chatRetryResponseWriter) Write(data []byte) (int, error) {
	if !w.committed && !w.buffering {
		if w.statusCode == 0 {
			w.statusCode = http.StatusOK
		}
		if w.shouldBuffer(w.statusCode) {
			w.buffering = true
		} else {
			w.commit(w.statusCode)
		}
	}
	if w.buffering {
		if remaining := chatBufferedErrorBodyLimit - w.bufferedBody.Len(); remaining > 0 {
			chunk := data
			if len(chunk) > remaining {
				chunk = chunk[:remaining]
				w.bufferedTruncated = true
			}
			_, _ = w.bufferedBody.Write(chunk)
		} else if len(data) > 0 {
			w.bufferedTruncated = true
		}
		return len(data), nil
	}
	// Record a bounded copy of the failed response body for diagnostics
	// only; the client must still receive the original, untruncated data.
	if w.statusCode >= http.StatusBadRequest && w.errorBody.Len() < chatErrorBodyCaptureLimit {
		captured := data
		if remaining := chatErrorBodyCaptureLimit - w.errorBody.Len(); len(captured) > remaining {
			captured = captured[:remaining]
		}
		w.errorBody.Write(captured)
	}
	if len(data) > 0 {
		w.streamStarted = true
		if w.firstWriteAt.IsZero() {
			w.firstWriteAt = time.Now()
		}
	}
	return w.downstream.Write(data)
}

func (w *chatRetryResponseWriter) Flush() {
	if w.buffering {
		return
	}
	w.downstream.Flush()
}

func (w *chatRetryResponseWriter) StatusCode() int {
	if w.statusCode != 0 {
		return w.statusCode
	}
	return http.StatusOK
}

func (w *chatRetryResponseWriter) StreamStarted() bool {
	return w.streamStarted
}

func (w *chatRetryResponseWriter) Committed() bool {
	return w.committed
}

func (w *chatRetryResponseWriter) Buffered() bool {
	return w.buffering
}

func (w *chatRetryResponseWriter) FirstWriteAt() time.Time {
	return w.firstWriteAt
}

func (w *chatRetryResponseWriter) ReplayBufferedResponse() error {
	if !w.buffering {
		return nil
	}
	statusCode := w.StatusCode()
	truncated := w.bufferedTruncated
	w.commit(statusCode)
	if truncated {
		_, err := w.downstream.Write(truncatedBufferedErrorBody(w.protocol, statusCode))
		return err
	}
	if w.bufferedBody.Len() == 0 {
		return nil
	}
	_, err := w.downstream.Write(w.bufferedBody.Bytes())
	return err
}

func truncatedBufferedErrorBody(proto types.Protocol, statusCode int) []byte {
	msg := fmt.Sprintf("upstream returned HTTP %d with an error response exceeding the gateway buffer limit", statusCode)
	if proto == types.ProtocolMessages {
		payload, _ := json.Marshal(map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    types.ErrTypeAPI,
				"message": msg,
			},
		})
		return payload
	}
	payload, _ := json.Marshal(map[string]any{
		"error": types.Error{
			Message: msg,
			Type:    types.ErrTypeAPI,
			Code:    "upstream_error",
		},
	})
	return payload
}

// responseBodyForLog returns the upstream response body recorded for
// diagnostics: buffered failure responses keep their body in bufferedBody,
// while passthrough failure responses (e.g. 400) land in errorBody.
func (w *chatRetryResponseWriter) responseBodyForLog() string {
	if w.bufferedBody.Len() > 0 {
		return w.bufferedBody.String()
	}
	return w.errorBody.String()
}

func (w *chatRetryResponseWriter) commit(statusCode int) {
	if w.committed {
		return
	}
	// Only Gateway's committed attempt can assert the routed model.
	w.headers.Del(chatRoutedModelHeader)
	if w.bufferedTruncated {
		w.headers.Del("Content-Length")
		w.headers.Del("Content-Encoding")
		w.headers.Del("Transfer-Encoding")
		w.headers.Set("Content-Type", "application/json")
	}
	copyHeader(w.downstream.Header(), w.headers)
	if statusCode == http.StatusOK && w.routedModel != "" {
		w.downstream.Header().Set(chatRoutedModelHeader, w.routedModel)
	}
	w.downstream.WriteHeader(statusCode)
	w.committed = true
	w.buffering = false
}

func copyHeader(dst, src http.Header) {
	for k, values := range src {
		dst.Del(k)
		for _, v := range values {
			dst.Add(k, v)
		}
	}
}

// normalizeProxyAttemptWriter converts a recovered transport interruption that
// never wrote an HTTP status into a synthetic 499 (client canceled) or 502
// (upstream error) so fallback orchestration never mistakes it for a 200 OK.
func normalizeProxyAttemptWriter(ctx context.Context, w *chatRetryResponseWriter, proxyErr error) {
	if w == nil || proxyErr == nil || w.statusCode != 0 || w.Committed() {
		return
	}
	if errors.Is(proxyErr, context.Canceled) || clientCanceledAttempt(ctx, 0) {
		w.WriteHeader(commonutils.StatusClientClosedRequest)
		return
	}
	w.WriteHeader(http.StatusBadGateway)
}

func isBoundRequest(meta *types.RequestMetadata, p *types.RequestPlan) bool {
	if meta != nil && meta.RequiredUpstreamID != 0 {
		return true
	}
	return p.IsBound()
}

func canRetrySameModelAttempt(ctx context.Context, p *types.RequestPlan, statusCode int, streamStarted, committed bool) bool {
	if p.IsBound() || committed || streamStarted || clientCanceledAttempt(ctx, statusCode) {
		return false
	}
	return shouldRetryChatAttempt(statusCode, streamStarted)
}

func canRetryWithAnotherModel(ctx context.Context, p *types.RequestPlan, statusCode int, streamStarted, committed bool) bool {
	if p.IsBound() || committed || streamStarted || clientCanceledAttempt(ctx, statusCode) {
		return false
	}
	if p.AutoRouteAlternatesRemaining() == 0 {
		return false
	}
	return shouldRetryChatAttemptWithAnotherModel(statusCode, streamStarted)
}

func isReasoningRewriteError(err error) bool {
	var rewriteErr *types.ReasoningRewriteError
	return errors.As(err, &rewriteErr)
}

// shouldRetryChatAttemptWithAnotherModel reports whether a failed attempt
// can be replaced by an attempt against a different ranked model.  It is
// broader than the upstream-level predicate by exactly one case: a 400,
// which says the request does not suit this model rather than that the
// upstream is unwell, and which another model may well accept.
func shouldRetryChatAttemptWithAnotherModel(statusCode int, streamStarted bool) bool {
	if streamStarted {
		return false
	}
	if statusCode == http.StatusBadRequest {
		return true
	}
	return shouldRetryChatAttempt(statusCode, streamStarted)
}

func shouldRetryChatAttempt(statusCode int, streamStarted bool) bool {
	if streamStarted {
		return false
	}
	// Chat fallback targets are independent upstreams. Before any bytes are sent to
	// the client, any upstream failure can be caused by provider-specific auth,
	// routing, model mapping, quota, or transient availability issues, so we
	// continue trying the next configured upstream.
	return types.ShouldAttemptFailureStatus(statusCode)
}

func chatRetryReason(statusCode int) string {
	switch statusCode {
	case http.StatusBadGateway:
		return "status_502_or_connect_error"
	case http.StatusServiceUnavailable:
		return "status_503"
	case http.StatusGatewayTimeout:
		return "status_504_or_timeout"
	case http.StatusTooManyRequests:
		return "status_429"
	case http.StatusUnauthorized, http.StatusForbidden:
		return "status_auth_error"
	case http.StatusNotFound:
		return "status_404_or_model_missing"
	case http.StatusBadRequest:
		return "status_400_or_request_incompatible"
	case http.StatusUnprocessableEntity:
		return "status_422_or_request_incompatible"
	case http.StatusRequestTimeout:
		return "status_408"
	case http.StatusTooEarly:
		return "status_425"
	case http.StatusConflict:
		return "status_409"
	default:
		if statusCode >= http.StatusBadRequest && statusCode < http.StatusInternalServerError {
			return "status_4xx"
		}
		return "non_retryable"
	}
}

func sessionKeyDigest(sessionKey string) string {
	sessionKey = strings.TrimSpace(sessionKey)
	if sessionKey == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(sessionKey))
	return hex.EncodeToString(sum[:8])
}

func normalizeChatMaxFallbackAttempts(maxFallbackAttempts int) int {
	if maxFallbackAttempts <= 0 {
		return defaultChatMaxFallbackAttempts
	}
	return maxFallbackAttempts
}

func buildChatAttemptTargets(primary commontypes.UpstreamConfig, upstreams []commontypes.UpstreamConfig, maxFallbackAttempts int) []commontypes.UpstreamConfig {
	if maxFallbackAttempts <= 0 || len(upstreams) <= 1 {
		return []commontypes.UpstreamConfig{}
	}
	candidates := make([]commontypes.UpstreamConfig, 0, len(upstreams)-1)
	for _, ep := range upstreams {
		url := strings.TrimSpace(ep.URL)
		if url == "" || ep.ID == primary.ID {
			continue
		}
		ep.URL = url
		candidates = append(candidates, ep)
		if len(candidates) >= maxFallbackAttempts {
			break
		}
	}
	return candidates
}

func resolveProxyPathFromModelEndpoint(endpoint string, modelName string) string {
	proxyPath := commonutils.ExtractURLPath(endpoint)
	if strings.TrimSpace(endpoint) != "" && proxyPath == "" {
		slog.Warn("endpoint has wrong struct", slog.String("model", modelName))
	}
	return proxyPath
}
