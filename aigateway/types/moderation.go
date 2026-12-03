package types

import "context"

type TextModerationPhase string

const (
	TextModerationPhasePrompt   TextModerationPhase = "prompt"
	TextModerationPhaseResponse TextModerationPhase = "response"
)

type TextModerationMode string

const (
	TextModerationModeNonStream TextModerationMode = "non_stream"
	TextModerationModeStream    TextModerationMode = "stream"
)

type TextModerationRequest struct {
	Content string
	Key     string
	Phase   TextModerationPhase
	Mode    TextModerationMode
}

// ModerationPart is the text of one visible field of a streaming response
// event, tagged with the stable key that keeps the field's fragments together
// across the request's moderation lifecycle. It is a cross-layer contract:
// handlers extract the parts, the moderation component streams each key's
// text continuously to the moderation service.
type ModerationPart struct {
	Key  string
	Text string
}

// moderationSessionIDCtxKey keys the per-request moderation session id in
// the request context. The planner generates the id when the prompt check
// runs; response-side moderation reads it back from the request context.
type moderationSessionIDCtxKey struct{}

// WithModerationSessionID returns a context carrying the per-request
// moderation session id.
func WithModerationSessionID(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, moderationSessionIDCtxKey{}, sessionID)
}

// ModerationSessionIDFromContext returns the per-request moderation session
// id, or "" when the context carries none.
func ModerationSessionIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(moderationSessionIDCtxKey{}).(string)
	return id
}
