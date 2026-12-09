package pii

import (
	"context"

	aitypes "opencsg.com/csghub-server/aigateway/types"
)

// MaskOutcome reports what one MaskChatRequest call did, so callers can tell
// "checked and clean" from "the check did not complete". Security evaluation
// relies on that distinction: a failed check must not be recorded as a
// completed allow.
type MaskOutcome int

const (
	// MaskSkipped means the check did not run: the masker is disabled or the
	// request carries no body to inspect.
	MaskSkipped MaskOutcome = iota
	// MaskClean means the check ran and found nothing to mask.
	MaskClean
	// MaskApplied means the request body was rewritten.
	MaskApplied
	// MaskFailed means the check ran but could not rewrite the request; the
	// original body was forwarded (fail-open).
	MaskFailed
)

// PIIMasker masks sensitive content (PII, credentials) in request prompts
// before they reach the upstream model. The engine lives in
// builder/sensitive/pii; this component owns the gateway-side wiring
// (edition gating and protocol-level rewriting). CE builds get an inert
// masker.
type PIIMasker interface {
	// Enabled reports whether the deployment turned PII masking on.
	Enabled() bool
	// MaskChatRequest rewrites the chat request in place when it carries
	// sensitive content and reports the outcome. Callers gate the
	// per-request opt-in (X-PII-Check header) before invoking it.
	MaskChatRequest(ctx context.Context, chatReq *aitypes.ChatCompletionRequest) MaskOutcome
}
