package types

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEdgeInferenceFormatMatchesOperation(t *testing.T) {
	for _, tc := range []struct {
		method string
		path   string
		format ApiFormat
	}{
		{http.MethodPost, "/v1/chat/completions", ApiFormatChat},
		{http.MethodPost, "/anthropic/v1/messages/count_tokens", ApiFormatEdgeCountTokens},
		{http.MethodPost, "/v1/embeddings", ApiFormatEdgeEmbeddings},
		{http.MethodPost, "/v1/images/generations", ApiFormatEdgeImageGenerations},
		{http.MethodPost, "/v1/images/edits", ApiFormatEdgeImageEdits},
		{http.MethodPost, "/v1/audio/transcriptions", ApiFormatEdgeTranscriptions},
		{http.MethodPost, "/v1/audio/speech", ApiFormatEdgeSpeech},
		{http.MethodPost, "/v1/decisions", ApiFormatDecisions},
		{http.MethodGet, "/v1/realtime", ApiFormatRealtime},
		{http.MethodGet, "/v1/realtime?intent=transcription", ApiFormatEdgeTranscriptionWS},
		{http.MethodGet, "/v1/audio/transcriptions/realtime", ApiFormatEdgeTranscriptionWS},
		{http.MethodPost, "/v1/audio/speech/batch", ""},
		{http.MethodGet, "/v1/images/edits", ""},
		{http.MethodPost, "/api/edge/enable", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		require.Equal(t, tc.format, EdgeInferenceFormat(req), tc.method+" "+tc.path)
	}
	require.False(t, EdgeRelayAllows(http.MethodPost, "/api/edge/enable"))
	require.False(t, EdgeRelayAllows(http.MethodGet, "/v1/images/edits"))
}
