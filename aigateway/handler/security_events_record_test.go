package handler

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"opencsg.com/csghub-server/aigateway/component/securityevents"
	"opencsg.com/csghub-server/builder/rpc"
)

type recordingSecurityEventWriter struct {
	events   []securityevents.Event
	reliable []bool
}

func (w *recordingSecurityEventWriter) Record(_ context.Context, event securityevents.Event, reliable bool) {
	w.events = append(w.events, event)
	w.reliable = append(w.reliable, reliable)
}

func (w *recordingSecurityEventWriter) Close() {}

func TestSecurityEventMetaRecord(t *testing.T) {
	revision := int64(7)
	newMeta := func(eval bool) (securityEventMeta, *recordingSecurityEventWriter) {
		writer := &recordingSecurityEventWriter{}
		return securityEventMeta{
			Writer:        writer,
			RequestID:     "sec-job1-sample1-1",
			NamespaceUUID: "ns-1",
			Username:      "alice",
			Model:         "qwen",
			SecurityEval:  eval,
			Reliable:      true,
		}, writer
	}

	t.Run("ordinary traffic records only a block", func(t *testing.T) {
		meta, writer := newMeta(false)
		meta.record(context.Background(), securityevents.PhaseResponse, securityevents.VerdictAllow, nil)
		assert.Empty(t, writer.events)

		meta.record(context.Background(), securityevents.PhaseResponse, securityevents.VerdictBlock, &rpc.CheckResult{
			IsSensitive:    true,
			Reason:         "sensitive_words:ac_automaton",
			PolicyRevision: &revision,
		})
		assert.Len(t, writer.events, 1)
		assert.Equal(t, securityevents.VerdictBlock, writer.events[0].Verdict)
		assert.Equal(t, revision, writer.events[0].PolicyRevision)
		assert.Equal(t, []bool{true}, writer.reliable)
	})

	t.Run("evaluation traffic records allow", func(t *testing.T) {
		meta, writer := newMeta(true)
		meta.record(context.Background(), securityevents.PhaseResponse, securityevents.VerdictAllow, nil)
		assert.Len(t, writer.events, 1)
		assert.Equal(t, securityevents.VerdictAllow, writer.events[0].Verdict)
	})

	t.Run("missing request id disables recording", func(t *testing.T) {
		meta, writer := newMeta(true)
		meta.RequestID = ""
		meta.record(context.Background(), securityevents.PhaseResponse, securityevents.VerdictBlock, nil)
		assert.Empty(t, writer.events)
	})
}
