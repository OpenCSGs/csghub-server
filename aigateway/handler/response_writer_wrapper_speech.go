package handler

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"

	"opencsg.com/csghub-server/aigateway/handler/streamdecoder"
	"opencsg.com/csghub-server/aigateway/token"
	commontypes "opencsg.com/csghub-server/common/types"
)

const (
	speechAudioDurationHeader = "Audio-Duration-Seconds"
	// speechAudioDurationHeaderV1 is the duration header emitted by vLLM-Omni
	// and other vLLM-derived speech servers for non-streaming responses.
	// speechAudioDurationHeader remains supported for older backends.
	speechAudioDurationHeaderV1 = "X-Audio-Duration-Seconds"
)

type speechResponseWriter interface {
	Header() http.Header
	WriteHeader(int)
	Write([]byte) (int, error)
	Flush()
	StatusCode() int
}

// NewResponseWriterWrapperSpeech wraps the response of an OpenAI-compatible
// text-to-speech request (POST /v1/audio/speech). Binary audio responses and
// raw audio streams pass through unchanged; SSE responses (stream=true or
// stream_format="sse") are decoded to capture token usage and generated
// duration from the terminal speech.audio.done event.
func NewResponseWriterWrapperSpeech(internalWriter http.ResponseWriter, tokenCounter *token.AudioUsageCounter) speechResponseWriter {
	return &speechAudioResponseWriter{
		internalWriter: internalWriter,
		tokenCounter:   tokenCounter,
		statusCode:     http.StatusOK,
	}
}

type speechAudioResponseWriter struct {
	internalWriter http.ResponseWriter
	tokenCounter   *token.AudioUsageCounter
	decoder        streamdecoder.Decoder
	statusCode     int
}

func (rw *speechAudioResponseWriter) Header() http.Header {
	return rw.internalWriter.Header()
}

func (rw *speechAudioResponseWriter) WriteHeader(statusCode int) {
	rw.statusCode = statusCode
	if rw.tokenCounter != nil {
		header := rw.Header()
		rw.tokenCounter.Duration(speechResponseDuration(header))
		if strings.Contains(header.Get("Content-Type"), "text/event-stream") {
			rw.decoder = streamdecoder.NewSSE()
		}
	}
	rw.internalWriter.WriteHeader(statusCode)
}

// speechResponseDuration returns the audio duration advertised by a
// non-streaming speech response, preferring the vLLM-Omni header and falling
// back to the legacy name. A valid zero from the backend also takes precedence
// over the legacy header. The usage counter requires a positive duration.
func speechResponseDuration(header http.Header) float64 {
	for _, name := range []string{speechAudioDurationHeaderV1, speechAudioDurationHeader} {
		raw := strings.TrimSpace(header.Get(name))
		if raw == "" {
			continue
		}
		if duration, err := strconv.ParseFloat(raw, 64); err == nil && duration >= 0 && !math.IsInf(duration, 0) {
			return duration
		}
	}
	return 0
}

func (rw *speechAudioResponseWriter) Write(data []byte) (int, error) {
	n, err := rw.internalWriter.Write(data)
	if rw.decoder != nil && n > 0 {
		// The SSE decoder observes usage only. Forward the original bytes so
		// line endings and incomplete events still reach the client unchanged.
		events, _ := rw.decoder.Write(data[:n])
		for _, event := range events {
			rw.captureUsage(event.Data)
		}
	}
	return n, err
}

func (rw *speechAudioResponseWriter) captureUsage(payload []byte) {
	if rw.tokenCounter == nil {
		return
	}
	var event struct {
		Type     string  `json:"type"`
		Duration float64 `json:"duration"`
		Usage    struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
			TotalTokens  int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		return
	}
	if event.Type != "speech.audio.done" {
		return
	}
	if event.Duration > 0 {
		rw.tokenCounter.Duration(event.Duration)
	}
	if event.Usage.TotalTokens == 0 && event.Usage.InputTokens == 0 && event.Usage.OutputTokens == 0 {
		return
	}
	rw.tokenCounter.SetUsage(token.Usage{
		TotalTokens:      event.Usage.TotalTokens,
		PromptTokens:     event.Usage.InputTokens,
		CompletionTokens: event.Usage.OutputTokens,
		DataType:         string(commontypes.DataTypeAudio),
		CompletionRC:     1,
	})
}

func (rw *speechAudioResponseWriter) Flush() {
	if flusher, ok := rw.internalWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (rw *speechAudioResponseWriter) StatusCode() int {
	// Match net/http behavior: a body write without WriteHeader implies 200 OK.
	if rw == nil || rw.statusCode == 0 {
		return http.StatusOK
	}
	return rw.statusCode
}

// NewResponseWriterWrapperSpeechBatch wraps the JSON response of a batch
// text-to-speech request (POST /v1/audio/speech/batch) and sums the usage of
// all successful items for billing.
func NewResponseWriterWrapperSpeechBatch(internalWriter http.ResponseWriter, tokenCounter *token.AudioUsageCounter) speechResponseWriter {
	return &speechBatchResponseWriter{
		internalWriter: internalWriter,
		tokenCounter:   tokenCounter,
		statusCode:     http.StatusOK,
	}
}

type speechBatchResponseWriter struct {
	internalWriter http.ResponseWriter
	tokenCounter   *token.AudioUsageCounter
	buffer         bytes.Buffer
	statusCode     int
}

func (rw *speechBatchResponseWriter) Header() http.Header {
	return rw.internalWriter.Header()
}

func (rw *speechBatchResponseWriter) WriteHeader(statusCode int) {
	rw.statusCode = statusCode
	rw.internalWriter.WriteHeader(statusCode)
}

func (rw *speechBatchResponseWriter) Write(data []byte) (int, error) {
	rw.captureUsage(data)
	return rw.internalWriter.Write(data)
}

// captureUsage accumulates the response body and, once it parses as the batch
// response JSON, sums per-item usage of successful results.
func (rw *speechBatchResponseWriter) captureUsage(data []byte) {
	if rw.tokenCounter == nil || len(data) == 0 {
		return
	}
	rw.buffer.Write(data)

	var resp struct {
		Results []struct {
			Status string `json:"status"`
			Usage  *struct {
				InputTokens  int64   `json:"input_tokens"`
				OutputTokens int64   `json:"output_tokens"`
				TotalTokens  int64   `json:"total_tokens"`
				Seconds      float64 `json:"seconds"`
			} `json:"usage"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rw.buffer.Bytes(), &resp); err != nil {
		return
	}
	usage := token.Usage{
		DataType: string(commontypes.DataTypeAudio),
	}
	for _, result := range resp.Results {
		if result.Status != "success" || result.Usage == nil {
			continue
		}
		usage.PromptTokens += result.Usage.InputTokens
		usage.CompletionTokens += result.Usage.OutputTokens
		usage.TotalTokens += result.Usage.TotalTokens
		usage.Duration += result.Usage.Seconds
		usage.CompletionRC++
	}
	if usage.CompletionRC == 0 {
		return
	}
	rw.tokenCounter.SetUsage(usage)
}

func (rw *speechBatchResponseWriter) Flush() {
	if flusher, ok := rw.internalWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (rw *speechBatchResponseWriter) StatusCode() int {
	// Match net/http behavior: a body write without WriteHeader implies 200 OK.
	if rw == nil || rw.statusCode == 0 {
		return http.StatusOK
	}
	return rw.statusCode
}
