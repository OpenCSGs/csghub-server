// Package realtime implements the OpenAI Realtime API (/v1/realtime) for the
// AIGateway: a bidirectional WebSocket session protocol for speech-to-speech
// (omni) models.  It follows the three-phase architecture:
//
//  1. Extract — read the ?model= query parameter and extract identity.
//  2. Plan — (delegated to the shared Planner) resolve model target, check
//     balance/quota.
//  3. Execute — upgrade the client connection to WebSocket, dial the
//     upstream WebSocket, and pump events between the two unchanged.
//
// Realtime is a passthrough protocol: gateway events are forwarded to the
// upstream byte-for-byte and upstream events are forwarded to the client
// byte-for-byte.  The gateway's value-add is authentication, model
// resolution/scope enforcement, quota, metrics, and usage metering.
//
// The handler implements both MetadataExtractor and ProtocolHandler.  The
// Orchestrator calls Extract → Plan → Execute in sequence.
package realtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/handler/openaiplanerr"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
)

// Task is the high-level task type recorded for realtime sessions.
const Task = "realtime"

// intentContextKey carries the validated ?intent= value from Extract to
// Execute.  The Plan phase never reads it.
const intentContextKey = "realtime.intent"

// Handler handles OpenAI Realtime API requests.
// It implements both MetadataExtractor and ProtocolHandler.
type Handler struct {
	Deps
	shutdownCtx context.Context
	stop        context.CancelFunc
	drained     chan struct{}
	admission   sync.Mutex
	active      sync.WaitGroup // upgraded handlers and their metering publishes
}

// New creates a new realtime Handler with the given dependencies.  When no
// plan-error renderer is supplied the shared OpenAI mapping is used directly
// (the same function the handler package and the production bridge call), so
// there is exactly ONE handshake error mapping in every build.
func New(deps Deps) *Handler {
	if deps.RenderPlanError == nil {
		deps.RenderPlanError = func(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, err error) {
			openaiplanerr.Render(c, meta, p, err, "")
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	return &Handler{
		Deps:        deps,
		shutdownCtx: ctx, stop: stop, drained: make(chan struct{}),
	}
}

// Shutdown rejects new upgrades, stops active WebSockets, and waits for their
// metering publishes. The caller controls how long shutdown can wait.
func (h *Handler) Shutdown(ctx context.Context) error {
	h.admission.Lock()
	if h.shutdownCtx.Err() == nil {
		h.stop()
		go func() {
			h.active.Wait()
			close(h.drained)
		}()
	}
	h.admission.Unlock()

	select {
	case <-h.drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Handler) admitSession() bool {
	h.admission.Lock()
	defer h.admission.Unlock()
	if h.shutdownCtx.Err() != nil {
		return false
	}
	h.active.Add(1)
	return true
}

// Ensure Handler implements MetadataExtractor and ProtocolHandler.
var (
	_ plan.MetadataExtractor = (*Handler)(nil)
	_ plan.ProtocolHandler   = (*Handler)(nil)
)

// --- Phase 1: Extract ---

// Extract reads the ?model= and optional ?intent= query parameters and
// extracts identity information.  Realtime is a WebSocket upgrade on GET:
// there is no request body to parse.  No business logic is performed here.
//
// intent=transcription selects a transcription-only session (streaming ASR);
// an absent intent keeps the default speech-to-speech session.
func (h *Handler) Extract(c *gin.Context) (*types.RequestMetadata, error) {
	username := httpbase.GetCurrentUser(c)
	nsUUID := httpbase.GetCurrentNamespaceUUID(c)

	model := c.Query("model")
	if model == "" {
		writeBadRequest(c, "missing required query parameter: model")
		return nil, errors.New("missing required query parameter: model")
	}

	intent, ok := normalizeIntent(c.Query("intent"))
	if !ok {
		message := fmt.Sprintf("unsupported intent %q: only %q is supported", c.Query("intent"), IntentTranscription)
		writeError(c, http.StatusBadRequest, "unsupported_intent", message)
		return nil, errors.New(message)
	}
	c.Set(intentContextKey, intent)

	task := Task
	if intent == IntentTranscription {
		task = TaskTranscription
	}

	return &types.RequestMetadata{
		Protocol:      string(types.ProtocolRealtime),
		Task:          task,
		Model:         model,
		TenantID:      nsUUID,
		UserID:        username,
		PriorityScope: httpbase.GetAPIKeyPriorityScope(c),
		Streaming:     true,
		Headers:       c.Request.Header,
	}, nil
}

// normalizeIntent validates the realtime session intent.  An empty value is
// the default conversation session.
func normalizeIntent(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case IntentTranscription:
		return IntentTranscription, true
	default:
		return "", false
	}
}

// requestIntent returns the intent validated by Extract.
func requestIntent(c *gin.Context) string {
	if value, ok := c.Get(intentContextKey); ok {
		if intent, ok := value.(string); ok {
			return intent
		}
	}
	return ""
}

// --- Phase 3: Execute ---

// Execute upgrades the client connection to WebSocket, dials the resolved
// upstream WebSocket, and pumps events between them until either side
// closes.  After the session ends it records token usage (from the
// upstream's response.done events) and request metrics.
func (h *Handler) Execute(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan) error {
	// Record resolved model on the preflight span and end it.
	if pt := plan.GetPreflightTracer(c); pt != nil {
		pt.SetTargetModel(meta.Model, p.ModelTarget)
		pt.End()
		plan.SetPreflightTracer(c, nil)
	}

	// Models whose administrators require text moderation cannot be served
	// by realtime sessions yet: the session's text events (user input and
	// instructions) bypass the per-request moderation pipeline that guards
	// chat/responses/messages.  The shared SensitivePolicy decides ("model
	// enrolled minus namespace/provider whitelist exemption"), so a
	// whitelisted dual-protocol model keeps its realtime endpoint.  A policy
	// read failure fails closed: the session is rejected rather than served
	// without the gate.  (Event-level moderation for realtime is a
	// documented non-goal of this MR; lifting this rejection when it lands
	// is noted in the MR description.)
	if mt := p.ModelTarget; mt != nil && mt.Model != nil {
		requiresModeration := mt.Model.NeedSensitiveCheck
		if h.RequiresModeration != nil {
			required, err := h.RequiresModeration(c.Request.Context(), mt.Model, mt.Upstream.Provider)
			if err != nil {
				slog.ErrorContext(c.Request.Context(), "realtime moderation gate failed",
					slog.String("model", meta.Model), slog.Any("error", err))
				writeError(c, http.StatusServiceUnavailable, types.ErrCodeInternal,
					"content moderation policy is temporarily unavailable")
				return nil
			}
			requiresModeration = required
		}
		if requiresModeration {
			writeError(c, http.StatusBadRequest, types.ErrCodeContentPolicyViolation,
				"realtime sessions are not available for models that require text moderation")
			return nil
		}
	}

	return h.runSession(c, meta, p)
}

// --- Error handling ---

// HandlePlanError renders the protocol-specific error response for a
// Plan-phase rejection.  The WebSocket handshake has not happened yet, so
// this is a plain HTTP response rendered by the shared OpenAI plan-error
// mapping (openaiplanerr.Render): realtime rejections carry the same status
// codes, error codes, and Retry-After hints as every other OpenAI-compatible
// protocol.  The bridge may override the renderer only to inject the
// frontend recharge URL — the mapping itself is never duplicated.
func (h *Handler) HandlePlanError(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, err error) {
	// Record preflight error if the span is still open.
	if pt := plan.GetPreflightTracer(c); pt != nil {
		pt.RecordError(err, "plan_error")
		plan.SetPreflightTracer(c, nil)
	}

	h.RenderPlanError(c, meta, p, err)
}
