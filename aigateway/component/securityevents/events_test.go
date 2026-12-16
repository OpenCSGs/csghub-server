package securityevents

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestJobIDFromRequestID(t *testing.T) {
	assert.Equal(t, "abc123", JobIDFromRequestID("sec-abc123-sample-1-1"))
	assert.Equal(t, "abc123", JobIDFromRequestID("sec-abc123"))
	assert.Equal(t, "", JobIDFromRequestID("abc123-sample"))
	assert.Equal(t, "", JobIDFromRequestID(""))
}

func TestSanitizeReasonDropsContent(t *testing.T) {
	assert.Equal(t, "sensitive_words:ac_automaton", sanitizeReason("sensitive_words:ac_automaton"))
	assert.Equal(t, "", sanitizeReason("matched word 你好"))
	assert.Equal(t, "", sanitizeReason("matched\tword"))
	assert.Equal(t, "", sanitizeReason(strings.Repeat("a", maxReasonLength+1)))
}

func TestNormalizeTruncatesToColumnWidth(t *testing.T) {
	event := Event{
		RequestID:     strings.Repeat("r", maxRequestIDLength+10),
		NamespaceUUID: strings.Repeat("n", maxNamespaceUUIDLength+10),
		Phase:         PhasePrompt,
		Verdict:       VerdictBlock,
		Reason:        "rule_name",
	}
	normalize(&event)
	assert.Len(t, event.RequestID, maxRequestIDLength)
	assert.Len(t, event.NamespaceUUID, maxNamespaceUUIDLength)
	assert.Equal(t, "rule_name", event.Reason)
}

func TestNoopWriter(t *testing.T) {
	var writer Writer = NoopWriter{}
	Record(context.Background(), writer, Event{RequestID: "sec-a-b-1", Phase: PhasePrompt, Verdict: VerdictBlock}, true)
	Record(context.Background(), nil, Event{}, true)
	writer.Close()
}
