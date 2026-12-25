package component

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

type fakeEdgeUsageRecorder struct{ calls []commontypes.EdgeUsageInput }

func (f *fakeEdgeUsageRecorder) RecordEdgeUsage(_ context.Context, input commontypes.EdgeUsageInput) error {
	f.calls = append(f.calls, input)
	return nil
}

func TestRecordEdgeUsage_OnlyLiteUpstreams(t *testing.T) {
	rec := &fakeEdgeUsageRecorder{}
	m := &openaiComponentImpl{edgeUsage: rec}
	event := &commontypes.MeteringEvent{Uuid: uuid.New(), UserUUID: "caller"}
	usage := &token.Usage{PromptTokens: 10, CompletionTokens: 20}
	model := &types.Model{
		UpstreamID: 7,
		Upstreams: []commontypes.UpstreamConfig{
			{ID: 6, Source: commontypes.UpstreamSourceExternal},
			{ID: 7, Source: commontypes.UpstreamSourceLite},
		},
	}

	m.recordEdgeUsage(context.Background(), event, model, usage)
	require.Equal(t, []commontypes.EdgeUsageInput{{
		EventUUID: event.Uuid.String(), CallerUUID: "caller", UpstreamID: 7, PromptTokens: 10, CompletionTokens: 20,
	}}, rec.calls)
	event.Scene = commontypes.SceneMultiModalServerless
	event.Value = 3
	m.recordEdgeUsage(context.Background(), event, model, usage)
	require.Equal(t, int64(3), *rec.calls[1].MediaUnits)

	// A request served by another upstream of the same model is not edge usage.
	model.UpstreamID = 6
	m.recordEdgeUsage(context.Background(), event, model, usage)
	require.Len(t, rec.calls, 2)

	// Without a recorder (CE) nothing happens.
	(&openaiComponentImpl{}).recordEdgeUsage(context.Background(), event, model, usage)
}
