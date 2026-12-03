package handler

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/component"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
)

// stubUsageComponent embeds the full component interface (nil) so only the
// two usage methods need concrete implementations.
type stubUsageComponent struct {
	component.OpenAIComponent
	skipCalled bool
	fullCalled bool
}

func (s *stubUsageComponent) RecordUsageFromTokenUsageSkipRateLimit(context.Context, string, *types.Model, string, *token.Usage, int64) error {
	s.skipCalled = true
	return nil
}

func (s *stubUsageComponent) RecordUsageFromTokenUsage(context.Context, string, *types.Model, string, *token.Usage, int64) error {
	s.fullCalled = true
	return nil
}

// TestRealtimeBridge_RecordUsage_PrefersSkipRateLimitPath proves the
// settlement path selected by the production bridge does NOT re-commit the
// TPM window: the session already committed its increments per response, so
// the final usage record must use the skip-rate-limit variant.
func TestRealtimeBridge_RecordUsage_PrefersSkipRateLimitPath(t *testing.T) {
	stub := &stubUsageComponent{}
	h := &OpenAIHandlerImpl{openaiComponent: stub}
	bridge := newRealtimeHandlerBridge(h)

	err := bridge.RecordUsage(context.Background(), "ns", &types.Model{}, "target-model",
		&token.Usage{TotalTokens: 1}, 1)
	require.NoError(t, err)
	assert.True(t, stub.skipCalled, "the session-total usage record must use the skip-TPM path")
	assert.False(t, stub.fullCalled, "the TPM-committing path must not run at settlement")
}

// stubFullOnlyComponent implements only the standard usage method: the
// bridge must fall back to it (with a warning) instead of dropping the
// settlement.
type stubFullOnlyComponent struct {
	component.OpenAIComponent
	fullCalled bool
}

func (s *stubFullOnlyComponent) RecordUsageFromTokenUsage(context.Context, string, *types.Model, string, *token.Usage, int64) error {
	s.fullCalled = true
	return nil
}

func TestRealtimeBridge_RecordUsage_FallsBackWithoutSkipMethod(t *testing.T) {
	stub := &stubFullOnlyComponent{}
	h := &OpenAIHandlerImpl{openaiComponent: stub}
	bridge := newRealtimeHandlerBridge(h)

	err := bridge.RecordUsage(context.Background(), "ns", &types.Model{}, "target-model",
		&token.Usage{TotalTokens: 1}, 1)
	require.NoError(t, err)
	assert.True(t, stub.fullCalled)
}
