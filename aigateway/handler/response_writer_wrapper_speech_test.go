package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/token"
)

func TestSpeechAudioResponseWriterCapturesDurationHeader(t *testing.T) {
	counter := token.NewAudioUsageCounter(nil)
	counter.Text("ocean waves")
	recorder := httptest.NewRecorder()
	recorder.Header().Set(speechAudioDurationHeader, "2.5")
	writer := NewResponseWriterWrapperSpeech(recorder, counter)

	writer.WriteHeader(http.StatusOK)
	_, err := writer.Write([]byte("RIFF-audio"))
	require.NoError(t, err)

	usage, err := counter.Usage(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2.5, usage.Duration)
}

// vLLM-Omni advertises the duration of non-streaming responses through the
// X-Audio-Duration-Seconds header.
func TestSpeechAudioResponseWriterCapturesVLLMDurationHeader(t *testing.T) {
	counter := token.NewAudioUsageCounter(nil)
	counter.Text("ocean waves")
	recorder := httptest.NewRecorder()
	recorder.Header().Set(speechAudioDurationHeaderV1, "3.75")
	writer := NewResponseWriterWrapperSpeech(recorder, counter)

	writer.WriteHeader(http.StatusOK)
	_, err := writer.Write([]byte("RIFF-audio"))
	require.NoError(t, err)

	usage, err := counter.Usage(context.Background())
	require.NoError(t, err)
	require.Equal(t, 3.75, usage.Duration)
}

func TestSpeechResponseDurationPrefersVLLMHeader(t *testing.T) {
	header := http.Header{}
	header.Set(speechAudioDurationHeader, "1.5")
	require.Equal(t, 1.5, speechResponseDuration(header))

	header.Set(speechAudioDurationHeaderV1, "2.5")
	require.Equal(t, 2.5, speechResponseDuration(header))

	header.Set(speechAudioDurationHeaderV1, "0")
	require.Zero(t, speechResponseDuration(header))

	for _, value := range []string{"-1", "NaN", "+Inf", "not-a-number"} {
		header.Set(speechAudioDurationHeaderV1, value)
		require.Equal(t, 1.5, speechResponseDuration(header), value)
	}

	invalid := http.Header{}
	invalid.Set(speechAudioDurationHeaderV1, "not-a-number")
	require.Equal(t, 0.0, speechResponseDuration(invalid))
}

func TestSpeechAudioResponseWriterCapturesDurationFromSSEDone(t *testing.T) {
	counter := token.NewAudioUsageCounter(nil)
	recorder := httptest.NewRecorder()
	writer := NewResponseWriterWrapperSpeech(recorder, counter)

	writer.Header().Set("Content-Type", "text/event-stream")
	writer.WriteHeader(http.StatusOK)
	first := "event: speech.audio.done\r\n"
	last := `data: {"type":"speech.audio.done","duration":1.23}` + "\r\n\r\n"
	_, err := writer.Write([]byte(first))
	require.NoError(t, err)
	require.Equal(t, first, recorder.Body.String())
	_, err = writer.Write([]byte(last))
	require.NoError(t, err)
	require.Equal(t, first+last, recorder.Body.String())

	usage, err := counter.Usage(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1.23, usage.Duration)
}

func TestSpeechBatchResponseWriterSumsDuration(t *testing.T) {
	counter := token.NewAudioUsageCounter(nil)
	recorder := httptest.NewRecorder()
	writer := NewResponseWriterWrapperSpeechBatch(recorder, counter)

	_, err := writer.Write([]byte(`{
		"results": [
			{"status":"success","usage":{"input_tokens":5,"total_tokens":5,"seconds":1.25}},
			{"status":"error","usage":{"input_tokens":9,"total_tokens":9,"seconds":9}},
			{"status":"success","usage":{"input_tokens":4,"total_tokens":4,"seconds":0.75}}
		]
	}`))
	require.NoError(t, err)

	usage, err := counter.Usage(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2.0, usage.Duration)
	require.Equal(t, int64(9), usage.TotalTokens)
	require.Equal(t, int64(2), usage.CompletionRC)
}
