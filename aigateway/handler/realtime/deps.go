package realtime

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
)

// Deps bundles all dependencies required by the realtime Handler.
//
// Each dependency is an explicit interface so the Handler has no compile-time
// dependency on the handler package — the handler package provides concrete
// adapters (realtime_bridge.go).
type Deps struct {
	// CheckBalance checks the existing account balance before forwarding client messages.
	CheckBalance BalanceCheck

	// UsageRecorder records the SESSION-TOTAL token usage once, when the
	// session ends.  This is the request-count-bearing path: one realtime
	// connection consumes exactly one API-key request/coverage unit, the
	// same contract every other protocol has.
	UsageRecorder UsageRecorder
	// RateLimitCommitter feeds per-response token increments into the
	// per-user TPM window WHILE the session runs, without creating a
	// request-count record or a metering event per response.  Optional:
	// nil disables incremental TPM feedback (CE builds are a no-op anyway).
	RateLimitCommitter SessionUsageCommitter
	// MetricsRecorder records request-level token usage metrics.
	MetricsRecorder MetricsRecorder
	// Dialer dials the upstream WebSocket.  Optional: nil uses the default
	// gorilla dialer (tests may inject a dialer bound to a local server).
	Dialer UpstreamDialer
	// RenderPlanError renders a Plan-phase rejection over plain HTTP (the
	// handshake has not happened yet).  New defaults it to the shared
	// OpenAI mapping (openaiplanerr.Render); the bridge overrides it only to
	// inject the frontend recharge URL — the mapping itself lives in one
	// place for every protocol.
	RenderPlanError PlanErrorRenderer
	// RequiresModeration reports whether the resolved model+upstream
	// effectively requires text moderation: model enrollment (the
	// NeedSensitiveCheck flag) minus namespace/provider whitelist
	// exemptions.  Wired to the shared SensitivePolicy so realtime applies
	// the same gate as every other protocol.  Optional: nil falls back to
	// the raw NeedSensitiveCheck flag (conservative).
	RequiresModeration ModerationGate
}

// PlanErrorRenderer renders a Plan-phase rejection.  The WebSocket handshake
// has not happened yet, so this is a plain HTTP response.
type PlanErrorRenderer func(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, err error)

// ModerationGate reports whether a model served by the given provider must go
// through text moderation under the shared safety policy.
type ModerationGate func(ctx context.Context, model *types.Model, provider string) (bool, error)

// SessionUsageCommitter commits token usage to the per-user rate-limit
// window only (no request count, no metering event).
type SessionUsageCommitter interface {
	CommitUsage(ctx context.Context, nsUUID string, model *types.Model, usage *token.Usage)
}

// UsageRecorder records token usage for billing/metering.
type UsageRecorder interface {
	RecordUsage(ctx context.Context, nsUUID string, model *types.Model, targetModelName string, usage *token.Usage, tokenID int64) error
}

// MetricsRecorder records request-level token usage metrics.
type MetricsRecorder interface {
	RecordTokenUsage(c *gin.Context, inputTokens, outputTokens, cachedPromptTokens int64)
}

// UpstreamDialer dials the upstream realtime WebSocket endpoint and returns
// the established connection (plus the handshake response, if any) or an
// error.
type UpstreamDialer interface {
	DialContext(ctx context.Context, url string, header http.Header) (*websocket.Conn, *http.Response, error)
}

// BalanceCheck uses the shared balance policy for the resolved model.
type BalanceCheck func(context.Context, string, *types.Model) error
