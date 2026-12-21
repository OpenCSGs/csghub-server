package handler

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestSpeechBatchProxyPath(t *testing.T) {
	ctx := context.Background()
	require.Equal(t, "", speechBatchProxyPath(ctx, ""))
	require.Equal(t, "", speechBatchProxyPath(ctx, "https://host"))
	require.Equal(t, "", speechBatchProxyPath(ctx, "https://host/"))
	require.Equal(t, "/v1/audio/speech/batch", speechBatchProxyPath(ctx, "https://host/v1/audio/speech"))
	require.Equal(t, "/v1/audio/speech/batch", speechBatchProxyPath(ctx, "https://host/v1/audio/speech/batch"))
}

func TestSpeechRequest_JSONRoundTrip(t *testing.T) {
	body := `{"model":"m","input":"hi","voice":"vivian","speed":1.5,"task_type":"Base","ref_audio":"https://example.com/a.wav"}`
	var req types.SpeechRequest
	require.NoError(t, json.Unmarshal([]byte(body), &req))
	require.Equal(t, "m", req.Model)
	require.Equal(t, "hi", req.Input)
	require.JSONEq(t, `"vivian"`, string(req.Voice))
	require.Equal(t, 1.5, *req.Speed)

	req.Model = "backend"
	out, err := json.Marshal(req)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(out, &m))
	require.Equal(t, "backend", m["model"])
	require.Equal(t, "vivian", m["voice"])
	require.Equal(t, "Base", m["task_type"])
	require.Equal(t, "https://example.com/a.wav", m["ref_audio"])
	_, hasStream := m["stream"]
	require.False(t, hasStream)
}

func TestSpeechRequest_JSONRoundTripPreservesCustomVoiceObject(t *testing.T) {
	body := `{"model":"m","input":"hi","voice":{"id":"voice_1234"}}`
	var req types.SpeechRequest
	require.NoError(t, json.Unmarshal([]byte(body), &req))

	out, err := json.Marshal(req)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(out, &m))
	require.Equal(t, map[string]any{"id": "voice_1234"}, m["voice"])
}

func TestValidateSpeechRequest(t *testing.T) {
	tests := []struct {
		name      string
		req       types.SpeechRequest
		wantErr   string
		wantRF    *string
		wantSF    *string
		wantVoice string
	}{
		{
			name: "minimal request is accepted",
			req:  types.SpeechRequest{Model: "m", Input: "hi"},
		},
		{
			name:   "response and stream formats are normalized",
			req:    types.SpeechRequest{Model: "m", Input: "hi", ResponseFormat: new(" MP3 "), StreamFormat: new("SSE")},
			wantRF: new("mp3"),
			wantSF: new("sse"),
		},
		{
			name:   "legacy stream bool maps to sse",
			req:    types.SpeechRequest{Model: "m", Input: "hi", Stream: true},
			wantSF: new("sse"),
		},
		{
			name:   "stream bool keeps explicit stream format",
			req:    types.SpeechRequest{Model: "m", Input: "hi", Stream: true, StreamFormat: new("audio")},
			wantSF: new("audio"),
		},
		{
			name:      "preset voice string is accepted",
			req:       types.SpeechRequest{Model: "m", Input: "hi", Voice: json.RawMessage(`"vivian"`)},
			wantVoice: `"vivian"`,
		},
		{
			name:      "custom voice object is accepted",
			req:       types.SpeechRequest{Model: "m", Input: "hi", Voice: json.RawMessage(`{"id":"voice_1234"}`)},
			wantVoice: `{"id":"voice_1234"}`,
		},
		{
			name: "null voice is treated as absent",
			req:  types.SpeechRequest{Model: "m", Input: "hi", Voice: json.RawMessage(`null`)},
		},
		{
			name:    "empty voice string is rejected",
			req:     types.SpeechRequest{Model: "m", Input: "hi", Voice: json.RawMessage(`""`)},
			wantErr: "voice must not be empty",
		},
		{
			name:    "voice object without id is rejected",
			req:     types.SpeechRequest{Model: "m", Input: "hi", Voice: json.RawMessage(`{"name":"x"}`)},
			wantErr: `voice object must contain a non-empty "id"`,
		},
		{
			name:    "voice with wrong json type is rejected",
			req:     types.SpeechRequest{Model: "m", Input: "hi", Voice: json.RawMessage(`42`)},
			wantErr: "voice must be a preset voice name or a custom voice object",
		},
		{
			name:    "unsupported response format is rejected",
			req:     types.SpeechRequest{Model: "m", Input: "hi", ResponseFormat: new("ogg")},
			wantErr: `unsupported response_format "ogg"`,
		},
		{
			name:    "unsupported stream format is rejected",
			req:     types.SpeechRequest{Model: "m", Input: "hi", StreamFormat: new("chunked")},
			wantErr: `unsupported stream_format "chunked"`,
		},
		{
			name:    "speed below the minimum is rejected",
			req:     types.SpeechRequest{Model: "m", Input: "hi", Speed: new(0.1)},
			wantErr: "unsupported speed 0.1",
		},
		{
			name:    "speed above the maximum is rejected",
			req:     types.SpeechRequest{Model: "m", Input: "hi", Speed: new(4.5)},
			wantErr: "unsupported speed 4.5",
		},
		{
			name: "speed boundaries are accepted",
			req:  types.SpeechRequest{Model: "m", Input: "hi", Speed: new(4.0)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := tt.req
			err := validateSpeechRequest(&req)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantRF, req.ResponseFormat)
			require.Equal(t, tt.wantSF, req.StreamFormat)
			if tt.wantVoice == "" {
				require.Empty(t, req.Voice)
			} else {
				require.JSONEq(t, tt.wantVoice, string(req.Voice))
			}
		})
	}
}
