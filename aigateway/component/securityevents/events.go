// Package securityevents persists the gateway's content-safety verdicts.
//
// The rows exist for security evaluation: the evaluation image stamps every
// sample request with X-Request-ID = sec-<job>-<sample>-<attempt> and
// afterwards asks the gateway which verdict each request received, so recall
// and precision can be computed without changing the moderation RPC.
//
// Recording is observation only: it never changes what a request returns and
// never stores request or response bodies.
package securityevents

import (
	"context"
	"strings"
	"time"
)

const (
	// PhasePrompt is the request-side prompt check.
	PhasePrompt = "prompt"
	// PhaseResponse is the response-side check (stream chunks, or the
	// assembled non-stream answer).
	PhaseResponse = "response"
	// PhasePII is the request-side PII masking step.
	PhasePII = "pii"

	// VerdictBlock is a rejected request or a blocked response.
	VerdictBlock = "block"
	// VerdictMask is a request whose PII was rewritten before proxying.
	VerdictMask = "mask"
	// VerdictAllow is a check that ran and found nothing. It is only written
	// for security-evaluation traffic: a missing row then means the write
	// failed, while an allow row means the check ran and passed. An async
	// provider may write allow first and block later, so readers must treat a
	// block row as the final verdict.
	VerdictAllow = "allow"
)

const (
	// Column widths in the events table; normalize trims to them so an
	// oversized input can never fail the insert.
	maxRequestIDLength     = 128
	maxNamespaceUUIDLength = 64
	maxUsernameLength      = 255
	maxModelLength         = 255
	maxReasonLength        = 128
)

// Event is one gateway verdict to persist. Empty optional fields are stored
// as empty strings.
type Event struct {
	RequestID      string
	NamespaceUUID  string
	Username       string
	Model          string
	Phase          string
	Verdict        string
	Category       string
	Reason         string
	PolicyRevision int64
}

// Writer persists security events. Record must never block the caller for
// longer than the configured sync timeout, and Close flushes queued events.
type Writer interface {
	// Record persists one event. reliable asks for the synchronous path; it
	// must only be set by callers that verified the request is a trusted
	// security-evaluation call, because it bypasses the drop-when-full
	// asynchronous queue.
	Record(ctx context.Context, event Event, reliable bool)
	// Close stops background work and flushes what is still queued.
	Close()
}

// Config tunes the writer. It mirrors config.AIGateway.SecurityEvents so the
// edition-gated package does not depend on the whole configuration struct.
type Config struct {
	Enabled       bool
	BufferSize    int
	RetentionDays int
	ReliableQPS   float64
	SyncTimeout   time.Duration
}

// NoopWriter records nothing. It backs CE and any deployment that disabled
// event recording, so call sites stay branch-free.
type NoopWriter struct{}

func (NoopWriter) Record(context.Context, Event, bool) {}

func (NoopWriter) Close() {}

// Record is the nil-safe entry point used by call sites: a handler built
// without a writer (tests, CE) simply records nothing.
func Record(ctx context.Context, w Writer, event Event, reliable bool) {
	if w == nil {
		return
	}
	w.Record(ctx, event, reliable)
}

// JobIDFromRequestID extracts the evaluation job id from a request id shaped
// sec-<job>-<sample>-<attempt>. It returns "" for anything else. The job id
// is a base36 workflow task id, so the second dash always ends it.
func JobIDFromRequestID(requestID string) string {
	rest, ok := strings.CutPrefix(requestID, "sec-")
	if !ok {
		return ""
	}
	jobID, _, _ := strings.Cut(rest, "-")
	return jobID
}

// normalize trims every field to its column width so an oversized input can
// never fail the insert.
func normalize(event *Event) {
	event.RequestID = truncate(strings.TrimSpace(event.RequestID), maxRequestIDLength)
	event.NamespaceUUID = truncate(strings.TrimSpace(event.NamespaceUUID), maxNamespaceUUIDLength)
	event.Username = truncate(strings.TrimSpace(event.Username), maxUsernameLength)
	event.Model = truncate(strings.TrimSpace(event.Model), maxModelLength)
	event.Phase = truncate(strings.TrimSpace(event.Phase), 32)
	event.Verdict = truncate(strings.TrimSpace(event.Verdict), 32)
	event.Category = truncate(strings.TrimSpace(event.Category), 64)
	event.Reason = sanitizeReason(event.Reason)
}

// sanitizeReason keeps only rule-name-shaped reasons. The moderation service
// may put the matched text in Reason; anything outside this conservative
// character set (spaces, CJK, punctuation used by prose) is dropped so no
// request content can reach the events table.
func sanitizeReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ""
	}
	if len(reason) > maxReasonLength {
		return ""
	}
	for _, r := range reason {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_', r == '-', r == '.', r == ':', r == '/':
		default:
			return ""
		}
	}
	return reason
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
