package component

import (
	"context"
	"log/slog"

	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

// EdgeUsageRecorder records usage served by CSGLite edge nodes, so node
// owners' monthly earnings can be settled (EE/SaaS; nil in CE).
type EdgeUsageRecorder interface {
	RecordEdgeUsage(ctx context.Context, input commontypes.EdgeUsageInput) error
}

// recordEdgeUsage forwards a metered request to the edge recorder when the
// upstream that served it is a lite upstream. The source is read from the
// upstreams already resolved on the model, so other requests cost nothing.
func (m *openaiComponentImpl) recordEdgeUsage(c context.Context, event *commontypes.MeteringEvent, model *types.Model, usage *token.Usage) {
	if m.edgeUsage == nil || model == nil || model.UpstreamID == 0 || !servedByLite(model) {
		return
	}
	input := commontypes.EdgeUsageInput{
		EventUUID: event.Uuid.String(), CallerUUID: event.UserUUID, UpstreamID: model.UpstreamID,
		PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
	}
	if event.Scene == commontypes.SceneMultiModalServerless {
		input.MediaUnits = &event.Value
	}
	err := m.edgeUsage.RecordEdgeUsage(c, input)
	if err != nil {
		slog.ErrorContext(c, "failed to record edge serving usage", slog.Int64("upstream_id", model.UpstreamID), slog.Any("error", err))
	}
}

func servedByLite(model *types.Model) bool {
	for _, u := range model.Upstreams {
		if u.ID == model.UpstreamID {
			return u.Source == commontypes.UpstreamSourceLite
		}
	}
	return false
}
