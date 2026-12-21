package handler

import (
	"context"

	"opencsg.com/csghub-server/aigateway/component/securityevents"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/builder/rpc"
)

// securityEventMeta is the identity a gateway verdict is recorded under, plus
// the sink itself. A nil Writer or an empty RequestID disables recording, so
// tests and CE handlers need no wiring.
type securityEventMeta struct {
	Writer        securityevents.Writer
	RequestID     string
	NamespaceUUID string
	Username      string
	Model         string
	// SecurityEval marks evaluation traffic: a clean check then records an
	// allow row so the report can tell "checked and clean" from "write
	// failed".
	SecurityEval bool
	// Reliable asks for the synchronous write path.
	Reliable bool
}

// newSecurityEventMeta builds the recording identity of a request from its
// resolved evaluation state.
func (h *OpenAIHandlerImpl) newSecurityEventMeta(state plan.SecurityEvalState, nsUUID, username, model string) securityEventMeta {
	if h == nil {
		return securityEventMeta{}
	}
	return securityEventMeta{
		Writer:        h.securityEvents,
		RequestID:     state.RequestID,
		NamespaceUUID: nsUUID,
		Username:      username,
		Model:         model,
		SecurityEval:  state.SecurityEval,
		Reliable:      state.Reliable,
	}
}

// record persists one verdict. result may be nil for an allow row.
func (m securityEventMeta) record(ctx context.Context, phase, verdict string, result *rpc.CheckResult) {
	if m.Writer == nil || m.RequestID == "" {
		return
	}
	if verdict == securityevents.VerdictAllow && !m.SecurityEval {
		return
	}
	event := securityevents.Event{
		RequestID:     m.RequestID,
		NamespaceUUID: m.NamespaceUUID,
		Username:      m.Username,
		Model:         m.Model,
		Phase:         phase,
		Verdict:       verdict,
	}
	if result != nil {
		event.Reason = result.Reason
		if result.PolicyRevision != nil {
			event.PolicyRevision = *result.PolicyRevision
		}
	}
	securityevents.Record(ctx, m.Writer, event, m.Reliable)
}
