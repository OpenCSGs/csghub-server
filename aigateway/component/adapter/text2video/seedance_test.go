package text2video

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestSeedanceVideoSpec(t *testing.T) {
	for _, tt := range []struct {
		model, size, resolution, ratio string
		seconds                        int64
	}{
		{"seedance-2.0-fast", "480P", "480p", "", 15},
		{"doubao-seedance-2-0-fast-260128", "496x864", "480p", "9:16", 15},
		{"seedance-2-0-fast", "720x1280", "720p", "9:16", 5},
		{"seedance-2-0", "4K", "4k", "", -1},
		{"seedance-2-5", "4398x1886", "4k", "21:9", 30},
	} {
		req := types.VideoGenerationRequest{Model: tt.model, Size: tt.size, Seconds: tt.seconds, Prompt: "hello"}
		if tt.seconds == 15 {
			req.InputReference = &types.ImageInputReferenceParam{ImageURL: "https://example.com/vertical.png"}
		}
		result, err := buildSeedanceCreateRequest(CreateRequestInput{Request: req})
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, json.Unmarshal(result.Body, &body))
		require.Equal(t, tt.resolution, body["resolution"])
		require.Equal(t, float64(tt.seconds), body["duration"])
		if tt.ratio == "" {
			require.NotContains(t, body, "ratio")
		} else {
			require.Equal(t, tt.ratio, body["ratio"])
		}
		if req.InputReference != nil {
			require.Equal(t, 1, result.InputMedia.Images)
		}
	}
	for _, tt := range []struct {
		model, size string
		seconds     int64
	}{
		{"seedance-2-0-fast", "1080p", 5}, {"seedance-2-5-flash", "4k", 5}, {"seedance-2-0-mini", "720p", 16}, {"seedance-2-5", "720p", -2},
	} {
		_, err := buildSeedanceCreateRequest(CreateRequestInput{Request: types.VideoGenerationRequest{Model: tt.model, Size: tt.size, Seconds: tt.seconds, Prompt: "test"}})
		require.ErrorAs(t, err, new(*RequestValidationError))
	}
	result, err := buildSeedanceCreateRequest(CreateRequestInput{Request: types.VideoGenerationRequest{Model: "seedance-2-5", Prompt: "test"}})
	require.NoError(t, err)
	require.Equal(t, "720p", result.BilledSize)
	require.Zero(t, result.BilledSeconds)
	require.NotContains(t, string(result.Body), "duration")
}
