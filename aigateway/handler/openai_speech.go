package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"

	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

const (
	// maxSpeechBatchItems bounds the number of items in one batch speech
	// request to protect the moderation service and the backend model.
	maxSpeechBatchItems = 100
	// maxSpeechBatchInputChars bounds the total input text length across all
	// items in one batch speech request.
	maxSpeechBatchInputChars = 100000

	speechStreamFormatAudio = "audio"
	speechStreamFormatSSE   = "sse"

	// Speech speed bounds from the OpenAI Create Speech API.
	minSpeechSpeed = 0.25
	maxSpeechSpeed = 4.0
)

var (
	// supportedSpeechResponseFormats lists the OpenAI Create Speech output
	// encodings. Backends may not support every encoding; unsupported values
	// are rejected here instead of being forwarded and failing upstream.
	supportedSpeechResponseFormats = []string{"mp3", "opus", "aac", "flac", "wav", "pcm"}
	// supportedSpeechStreamFormats lists the OpenAI streaming output modes.
	// "audio" streams raw audio bytes, "sse" streams OpenAI speech.audio.*
	// events.
	supportedSpeechStreamFormats = []string{speechStreamFormatAudio, speechStreamFormatSSE}
)

func supportsSpeechTask(task string) bool {
	for _, candidate := range strings.Split(task, ",") {
		switch strings.TrimSpace(candidate) {
		case string(commontypes.TextToSpeech), string(commontypes.TextToAudio):
			return true
		}
	}
	return false
}

// speechBatchProxyPath derives the upstream path for batch speech requests.
// External model endpoints are configured with the single speech API path
// (e.g. https://host/v1/audio/speech), so "/batch" is appended. CSGHub
// serverless endpoints have no path and pass the incoming request path
// (/v1/audio/speech/batch) through unchanged.
func speechBatchProxyPath(ctx context.Context, endpoint string) string {
	if endpoint == "" {
		return ""
	}
	uri, err := url.ParseRequestURI(endpoint)
	if err != nil {
		slog.WarnContext(ctx, "endpoint has wrong struct", slog.String("endpoint", endpoint))
		return ""
	}
	path := uri.Path
	if path == "" || path == "/" {
		return ""
	}
	if strings.HasSuffix(path, "/batch") {
		return path
	}
	return strings.TrimSuffix(path, "/") + "/batch"
}

// validateSpeechRequest validates and normalizes the OpenAI Create Speech
// parameters the gateway understands before the request reaches the backend.
// Unknown/backend-specific fields stay in RawJSON and are passed through, so
// only values with a fixed OpenAI meaning are checked here; an unsupported
// value is reported to the caller instead of being forwarded to fail upstream.
//
// The legacy `stream` boolean is accepted as an alias for
// `stream_format: "sse"`: backends expose streaming either through OpenAI's
// `stream_format` or through the vLLM/vendor `stream` switch, and both select
// the same speech.audio.* SSE event stream.
func validateSpeechRequest(req *types.SpeechRequest) error {
	if req == nil {
		return errors.New("speech request is empty")
	}

	if err := normalizeSpeechFormat("response_format", req.ResponseFormat, supportedSpeechResponseFormats); err != nil {
		return err
	}
	if err := normalizeSpeechFormat("stream_format", req.StreamFormat, supportedSpeechStreamFormats); err != nil {
		return err
	}
	if req.Stream && req.StreamFormat == nil {
		req.StreamFormat = new(speechStreamFormatSSE)
	}

	if req.Speed != nil && (*req.Speed < minSpeechSpeed || *req.Speed > maxSpeechSpeed) {
		return fmt.Errorf("unsupported speed %v, must be between %v and %v",
			*req.Speed, minSpeechSpeed, maxSpeechSpeed)
	}

	if bytes.Equal(req.Voice, []byte("null")) {
		req.Voice = nil
	}
	return validateSpeechVoice(req.Voice)
}

func normalizeSpeechFormat(field string, value *string, supported []string) error {
	if value == nil {
		return nil
	}
	normalized := strings.ToLower(strings.TrimSpace(*value))
	if !slices.Contains(supported, normalized) {
		return fmt.Errorf("unsupported %s %q, supported values are %s",
			field, *value, strings.Join(supported, ", "))
	}
	*value = normalized
	return nil
}

// validateSpeechVoice accepts the OpenAI voice selector forms: a preset voice
// name string or a custom voice reference object {"id":"voice_1234"}.
func validateSpeechVoice(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}

	var name string
	if err := json.Unmarshal(trimmed, &name); err == nil {
		if strings.TrimSpace(name) == "" {
			return errors.New("voice must not be empty")
		}
		return nil
	}

	var ref map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &ref); err != nil {
		return errors.New(`voice must be a preset voice name or a custom voice object {"id":"..."}`)
	}
	var id string
	if err := json.Unmarshal(ref["id"], &id); err != nil || strings.TrimSpace(id) == "" {
		return errors.New(`voice object must contain a non-empty "id"`)
	}
	return nil
}
