package plan

import (
	"log/slog"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"opencsg.com/csghub-server/api/httpbase"
	commontypes "opencsg.com/csghub-server/common/types"
	commontrace "opencsg.com/csghub-server/common/utils/trace"
)

const (
	// SecurityEvalHeader marks traffic from a security-evaluation job.
	// Ordinary clients must not send it: it only enables extra event
	// recording and the reliable write path, never a behaviour change.
	SecurityEvalHeader = "X-Security-Eval"
	// SecurityEvalRequestIDPrefix is the evaluation job's request-id shape
	// (sec-<job>-<sample>-<attempt>).
	SecurityEvalRequestIDPrefix = "sec-"
)

// securityEvalRequestIDPattern bounds the accepted X-Request-ID value to the
// events column width and a safe character set, so an evaluation id can never
// carry spaces, quotes or control characters into logs or the database.
var securityEvalRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// SecurityEvalRequested reports whether the caller explicitly asked for
// security-evaluation event recording.
func SecurityEvalRequested(c *gin.Context) bool {
	if state, ok := cachedSecurityEvalState(c); ok {
		return state.SecurityEval
	}
	if c == nil || c.Request == nil {
		return false
	}
	return strings.TrimSpace(c.GetHeader(SecurityEvalHeader)) == "1"
}

// SecurityEvalRequestID returns the X-Request-ID of a security-evaluation
// request, or "" when the header is absent or malformed.
func SecurityEvalRequestID(c *gin.Context) string {
	if !SecurityEvalRequested(c) {
		return ""
	}
	id := strings.TrimSpace(c.GetHeader(commontrace.HeaderRequestID))
	if !securityEvalRequestIDPattern.MatchString(id) {
		if id != "" {
			slog.Warn("security eval: ignoring malformed X-Request-ID", slog.String("request_id", id))
		}
		return ""
	}
	return id
}

// securityEvalStateKey caches the resolved state on the gin context, because
// the control headers are stripped once their values have been consumed.
const securityEvalStateKey = "securityEvalRequestState"

// SecurityEvalState is the security-evaluation identity of one request,
// resolved once before the gateway control headers are stripped.
type SecurityEvalState struct {
	// EvalID is the validated X-Request-ID of an evaluation request, "" when
	// the header is absent or malformed.
	EvalID string
	// RequestID is the id events are keyed by: EvalID when present, the
	// usual trace id otherwise.
	RequestID string
	// SecurityEval reports that the caller marked the request as evaluation
	// traffic.
	SecurityEval bool
	// Reliable reports that the request may use the synchronous event write
	// path.
	Reliable bool
}

// ResolveSecurityEvalState resolves the state and caches it for the rest of
// the request. It must run before StripSecurityEvalHeaders.
func ResolveSecurityEvalState(c *gin.Context) SecurityEvalState {
	// Idempotent: later phases resolve the same state after the control
	// headers are gone.
	if cached, ok := cachedSecurityEvalState(c); ok {
		return cached
	}
	state := SecurityEvalState{
		EvalID:       SecurityEvalRequestID(c),
		SecurityEval: SecurityEvalRequested(c),
		Reliable:     securityEvalReliable(c),
	}
	state.RequestID = state.EvalID
	if state.RequestID == "" {
		state.RequestID = commontrace.GetTraceIDInGinContext(c)
	}
	if c != nil {
		c.Set(securityEvalStateKey, state)
	}
	return state
}

// StripSecurityEvalHeaders removes the gateway control headers from the
// outbound request once ResolveSecurityEvalState consumed them, so they never
// reach the upstream. X-Security-Eval is gateway-only and always removed;
// X-Request-ID is removed only for evaluation traffic, so ordinary clients keep
// the previous pass-through behaviour (and a chained gateway cannot re-record
// because the evaluation marker is already gone).
func StripSecurityEvalHeaders(c *gin.Context) {
	if c == nil || c.Request == nil {
		return
	}
	c.Request.Header.Del(SecurityEvalHeader)
	if state, ok := cachedSecurityEvalState(c); ok && state.SecurityEval {
		c.Request.Header.Del(commontrace.HeaderRequestID)
	}
}

func cachedSecurityEvalState(c *gin.Context) (SecurityEvalState, bool) {
	if c == nil {
		return SecurityEvalState{}, false
	}
	value, ok := c.Get(securityEvalStateKey)
	if !ok {
		return SecurityEvalState{}, false
	}
	state, ok := value.(SecurityEvalState)
	return state, ok
}

// EvalRequestID is the request id every security event is keyed by.
//
// Evaluation traffic reads X-Request-ID directly: GetTraceIDInGinContext
// prefers an ingress-injected traceparent, which would overwrite the id the
// job needs to correlate its samples. Other traffic keeps the existing
// resolution untouched.
func EvalRequestID(c *gin.Context) string {
	if state, ok := cachedSecurityEvalState(c); ok {
		return state.RequestID
	}
	if id := SecurityEvalRequestID(c); id != "" {
		return id
	}
	return commontrace.GetTraceIDInGinContext(c)
}

// SecurityEvalReliable reports whether this request may use the synchronous
// event write path. It requires the evaluation marker, an evaluation-shaped
// request id, and a platform builtin API key: only the evaluation job holds
// one, so an arbitrary caller cannot turn the synchronous path into an
// amplification vector.
func SecurityEvalReliable(c *gin.Context) bool {
	if state, ok := cachedSecurityEvalState(c); ok {
		return state.Reliable
	}
	return securityEvalReliable(c)
}

func securityEvalReliable(c *gin.Context) bool {
	if !strings.HasPrefix(SecurityEvalRequestID(c), SecurityEvalRequestIDPrefix) {
		return false
	}
	return httpbase.GetCurrentTokenType(c) == string(commontypes.AccessTokenTypeBuiltIn)
}
