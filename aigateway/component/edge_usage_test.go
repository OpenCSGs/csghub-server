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

type edgeUsageCall struct {
	event, caller      string
	upstream           int64
	prompt, completion int64
}

type fakeEdgeUsageRecorder struct{ calls []edgeUsageCall }

func (f *fakeEdgeUsageRecorder) RecordEdgeUsage(_ context.Context, eventUUID, callerUUID string, upstreamID, promptTokens, completionTokens int64) error {
	f.calls = append(f.calls, edgeUsageCall{eventUUID, callerUUID, upstreamID, promptTokens, completionTokens})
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
	require.Equal(t, []edgeUsageCall{{event.Uuid.String(), "caller", 7, 10, 20}}, rec.calls)

	// A request served by another upstream of the same model is not edge usage.
	model.UpstreamID = 6
	m.recordEdgeUsage(context.Background(), event, model, usage)
	require.Len(t, rec.calls, 1)

	// Without a recorder (CE) nothing happens.
	(&openaiComponentImpl{}).recordEdgeUsage(context.Background(), event, model, usage)
}
