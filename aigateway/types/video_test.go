package types

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVideoObject_UnmarshalJSON_OpenAISecondsString(t *testing.T) {
	var video VideoObject
	err := json.Unmarshal([]byte(`{
		"id":"video_123",
		"object":"video",
		"size":"1280x720",
		"seconds":"8",
		"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7}
	}`), &video)

	require.NoError(t, err)
	require.Equal(t, "video_123", video.ID)
	require.Equal(t, "1280x720", video.Size)
	require.Equal(t, int64(8), video.Seconds)
	require.NotNil(t, video.Usage)
	require.Equal(t, int64(3), video.Usage.InputTokens)
	require.Equal(t, int64(4), video.Usage.OutputTokens)
	require.Equal(t, int64(7), video.Usage.TotalTokens)
}

func TestVideoObject_OpenAICompatibleProviderExtensions(t *testing.T) {
	var video VideoObject
	err := json.Unmarshal([]byte(`{"id":"other","status":"completed","seconds":"5","duration":"5s","frames":[1,2],"ratio":1.5,"framespersecond":23.976,"last_frame_url":{"url":"frame"}}`), &video)
	require.NoError(t, err)
	require.Equal(t, "other", video.ID)
	require.Equal(t, int64(5), video.Seconds)
	require.Equal(t, "completed", video.Status)
	require.NoError(t, json.Unmarshal([]byte(`{"id":"new","duration":5.01,"ratio":"9:16","frames":120,"framespersecond":24,"last_frame_url":"frame"}`), &video))
	require.Equal(t, 5.01, video.Duration)
	require.Equal(t, "9:16", video.Ratio)
	require.Equal(t, int64(120), video.Frames)
	require.Equal(t, int64(24), video.FramesPerSecond)
	require.Equal(t, "frame", video.LastFrameURL)
	require.Error(t, json.Unmarshal([]byte(`{"seconds":"bad"}`), &video))
}

func TestVideoObject_MixedCaseExtensions(t *testing.T) {
	var video VideoObject
	require.NoError(t, json.Unmarshal([]byte(`{"id":"other","Duration":"5s","FrAmEs":[1,2],"RATIO":1.5,"FramesPerSecond":23.976,"Last_Frame_Url":{}}`), &video))
	require.Equal(t, VideoObject{ID: "other"}, video)
	require.NoError(t, json.Unmarshal([]byte(`{"id":"other","duration":5.01,"DURATION":8,"ratio":"9:16","rAtio":"1:1"}`), &video))
	require.Equal(t, 5.01, video.Duration)
	require.Equal(t, "9:16", video.Ratio)
}
