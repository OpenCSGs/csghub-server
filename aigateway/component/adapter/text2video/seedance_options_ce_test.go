//go:build !ee && !saas

package text2video

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestSeedanceAdapter_OptionsUnavailableInCE(t *testing.T) {
	model := &types.Model{
		BaseModel: types.BaseModel{Metadata: map[string]any{"video_api": map[string]any{"type": "seedance"}}},
		Endpoint:  "https://ark.example.com" + seedanceCreatePathSuffix,
	}
	adapter := NewSeedanceAdapter()
	require.True(t, adapter.Capabilities(model).SupportsCreate)
	require.False(t, adapter.Capabilities(model).SupportsSeedanceOptions)
	options := json.RawMessage(`{"generate_audio":false}`)
	_, err := adapter.BuildCreateRequest(t.Context(), model, CreateRequestInput{
		Request: types.VideoGenerationRequest{Model: "doubao-seedance-2-5", Prompt: "Say hello", Seedance: &options},
	})
	require.ErrorContains(t, err, "does not support seedance options")
}
