package text2video

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

func TestCTyunH3Video(t *testing.T) {
	model := &types.Model{BaseModel: types.BaseModel{ID: "minimax-h3"}}
	model.Endpoint = "https://ai.ctaigw.cn/v1/video_generation"
	adapter := NewMiniMaxAdapter()
	req := types.VideoGenerationRequest{Model: "minimax-h3", Prompt: "a boat", Seconds: 4}
	req.RawJSON = json.RawMessage(`{"content":[{"type":"text","text":"a boat"},{"type":"image_url","image_url":{"url":"https://example.test/sea.png"}},{"type":"video_url"},{"type":"audio_url"}]}`)
	create, err := adapter.BuildCreateRequest(t.Context(), model, CreateRequestInput{Request: req})
	require.NoError(t, err)
	require.Equal(t, types.InputMediaCounts{Images: 1, Video: 1, Audio: 1}, *create.InputMedia)
	require.JSONEq(t, `{"model":"minimax-h3","content":[{"type":"text","text":"a boat"},{"type":"image_url","image_url":{"url":"https://example.test/sea.png"}},{"type":"video_url"},{"type":"audio_url"}],"duration":4,"resolution":"768P"}`, string(create.Body))
	poll, err := adapter.BuildRetrieveRequest(t.Context(), model, "123", nil)
	require.NoError(t, err)
	require.Equal(t, "/v1/query/video_generation/123", poll.Path)
	require.Empty(t, poll.Query)
	body := []byte(`{"task":{"id":"123","status":"succeeded","duration":4,"usage":{"prompt_tokens":10,"completion_tokens":20},"content":{"url":"https://example.test/video.mp4"}}}`)
	result, err := adapter.ParseRetrieveResponse(t.Context(), body)
	require.NoError(t, err)
	require.Equal(t, "completed", result.Video.Status)
	require.EqualValues(t, 10, result.Video.Usage.InputTokens)
	content, err := adapter.ParseContentResponse(t.Context(), body)
	require.NoError(t, err)
	require.Equal(t, "https://example.test/video.mp4", content.DownloadURL)
}

func TestCTyunH3RetrieveStatus(t *testing.T) {
	for _, tt := range []struct {
		rawStatus  string
		body       string
		status     string
		videoError *types.VideoError
	}{
		{" QUEUED ", `{"task":{"id":"123","status":" QUEUED "}}`, "queued", nil},
		{"running", `{"task":{"id":"123","status":"running"}}`, "in_progress", nil},
		{"cancelled", `{"task":{"id":"123","status":"cancelled"}}`, "cancelled", nil},
		{"failed", `{"task":{"id":"123","status":"failed","error":{"code":"invalid_media","message":"Image could not be read"}}}`, "failed", &types.VideoError{Code: "invalid_media", Message: "Image could not be read"}},
		{"FAIL", `{"task":{"id":"123","status":"FAIL"},"error":{"code":"failed","message":"Generation rejected"}}`, "failed", &types.VideoError{Code: "failed", Message: "Generation rejected"}},
		{"error", `{"task":{"id":"123","status":"error","error":{"code":"internal_error"}}}`, "failed", &types.VideoError{Code: "internal_error", Message: "CTyun MiniMax H3 video generation failed"}},
		{"not_found", `{"task":{"id":"123","status":"not_found"}}`, "failed", &types.VideoError{Message: "CTyun MiniMax H3 video generation failed"}},
		{"future_status", `{"task":{"id":"123","status":"future_status"}}`, "future_status", nil},
	} {
		t.Run(tt.rawStatus, func(t *testing.T) {
			result, err := NewMiniMaxAdapter().ParseRetrieveResponse(t.Context(), []byte(tt.body))
			require.NoError(t, err)
			require.Equal(t, tt.status, result.Video.Status)
			require.Equal(t, tt.videoError, result.Video.Error)
			require.Equal(t, tt.rawStatus, result.ProviderMetadata[ProviderStatusMetadataKey])
		})
	}
}

func TestCTyunH3RetrieveImageCount(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		field  string
		want   string
	}{
		{name: "reported", status: "succeeded", field: `,"input_image_count":1`, want: "1"},
		{name: "explicit zero", status: "succeeded", field: `,"input_image_count":0`, want: "0"},
		{name: "absent", status: "succeeded"},
		{name: "null", status: "succeeded", field: `,"input_image_count":null`},
		{name: "negative", status: "succeeded", field: `,"input_image_count":-1`},
		{name: "invalid", status: "succeeded", field: `,"input_image_count":"bad"`},
		{name: "fraction", status: "succeeded", field: `,"input_image_count":1.5`},
		{name: "pending", status: "running", field: `,"input_image_count":2`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"task":{"id":"123","status":"` + tc.status + `","usage":{"prompt_tokens":10,"input_audio_seconds":6` + tc.field + `}}}`
			result, err := NewMiniMaxAdapter().ParseRetrieveResponse(t.Context(), []byte(body))
			require.NoError(t, err)
			require.EqualValues(t, 10, result.Video.Usage.InputTokens)
			if tc.want == "" {
				require.NotContains(t, result.ProviderMetadata, commontypes.PromptImageCount)
			} else {
				require.Equal(t, tc.want, result.ProviderMetadata[commontypes.PromptImageCount])
			}
			require.NotContains(t, result.ProviderMetadata, commontypes.PromptAudioCount)
		})
	}
}
