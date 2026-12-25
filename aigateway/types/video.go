package types

import (
	"encoding/json"
	"strconv"
	"strings"
)

// ImageInputReferenceParam is the OpenAI-compatible image reference shape used
// by AIGateway's public image-to-video request API.
type ImageInputReferenceParam struct {
	FileID   string `json:"file_id,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

func (p ImageInputReferenceParam) IsZero() bool {
	return p.FileID == "" && p.ImageURL == ""
}

// VideoGenerationRequest is the OpenAI-compatible video generation request
// accepted by AIGateway. Provider adapters translate this public DTO into each
// provider's native text-to-video or image-to-video request shape.
type VideoGenerationRequest struct {
	Model          string                    `json:"model"`
	Prompt         string                    `json:"prompt"`
	Size           string                    `json:"size,omitempty"`
	Seconds        int64                     `json:"seconds,omitempty"`
	InputReference *ImageInputReferenceParam `json:"input_reference,omitempty"`
	Seedance       *json.RawMessage          `json:"seedance,omitempty" swaggertype:"object"`

	// RawJSON preserves unknown OpenAI-compatible request fields so the default
	// OpenAI-compatible adapter can forward them instead of silently dropping
	// fields that AIGateway does not understand yet. Provider-native adapters may
	// intentionally ignore these fields when building provider-specific payloads.
	RawJSON json.RawMessage `json:"-"`
}

// UnmarshalJSON captures unknown request fields in RawJSON for passthrough to
// OpenAI-compatible backends.
func (r *VideoGenerationRequest) UnmarshalJSON(data []byte) error {
	type tempVideoGenerationRequest VideoGenerationRequest

	var temp tempVideoGenerationRequest
	if err := json.Unmarshal(data, &temp); err != nil {
		return err
	}

	var allFields map[string]json.RawMessage
	if err := json.Unmarshal(data, &allFields); err != nil {
		return err
	}

	delete(allFields, "model")
	delete(allFields, "prompt")
	delete(allFields, "size")
	delete(allFields, "seconds")
	delete(allFields, "input_reference")
	delete(allFields, "seedance")

	*r = VideoGenerationRequest(temp)
	if len(allFields) > 0 {
		rawJSON, err := json.Marshal(allFields)
		if err != nil {
			return err
		}
		r.RawJSON = rawJSON
	}
	return nil
}

// MarshalJSON merges RawJSON back into the request when forwarding to an
// OpenAI-compatible backend.
func (r VideoGenerationRequest) MarshalJSON() ([]byte, error) {
	type tempVideoGenerationRequest VideoGenerationRequest
	data, err := json.Marshal(tempVideoGenerationRequest(r))
	if err != nil {
		return nil, err
	}

	if len(r.RawJSON) == 0 {
		return data, nil
	}

	var knownFields map[string]json.RawMessage
	if err := json.Unmarshal(data, &knownFields); err != nil {
		return nil, err
	}

	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(r.RawJSON, &rawFields); err != nil {
		return nil, err
	}

	for k, v := range rawFields {
		knownFields[k] = v
	}

	return json.Marshal(knownFields)
}

// VideoError is the OpenAI-compatible error object embedded in video resources.
type VideoError struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// VideoObject is the OpenAI-compatible video generation object returned by
// AIGateway after normalizing provider-specific responses.
type VideoObject struct {
	ID                 string      `json:"id"`
	Object             string      `json:"object,omitempty"`
	CreatedAt          int64       `json:"created_at,omitempty"`
	CompletedAt        *int64      `json:"completed_at,omitempty"`
	ExpiresAt          *int64      `json:"expires_at,omitempty"`
	Status             string      `json:"status,omitempty"`
	Model              string      `json:"model,omitempty"`
	Prompt             string      `json:"prompt,omitempty"`
	Size               string      `json:"size,omitempty"`
	Seconds            int64       `json:"seconds,omitempty"`
	Ratio              string      `json:"ratio,omitempty"`
	Duration           float64     `json:"duration,omitempty"`
	Frames             int64       `json:"frames,omitempty"`
	FramesPerSecond    int64       `json:"framespersecond,omitempty"`
	LastFrameURL       string      `json:"last_frame_url,omitempty"`
	Progress           *float64    `json:"progress,omitempty"`
	Error              *VideoError `json:"error,omitempty"`
	RemixedFromVideoID string      `json:"remixed_from_video_id,omitempty"`
	Usage              *VideoUsage `json:"usage,omitempty"`
}

func (v *VideoObject) UnmarshalJSON(data []byte) error {
	type videoObject VideoObject
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if rawSeconds, ok := fields["seconds"]; ok {
		var seconds string
		if err := json.Unmarshal(rawSeconds, &seconds); err == nil {
			seconds = strings.TrimSpace(seconds)
			if seconds != "" {
				parsed, parseErr := strconv.ParseInt(seconds, 10, 64)
				if parseErr != nil {
					return parseErr
				}
				fields["seconds"] = []byte(strconv.FormatInt(parsed, 10))
			}
		}
	}
	// OpenAI-compatible providers may already use these extension names
	// with different shapes. Read supported values without rejecting an
	// otherwise valid response. The proxy still forwards the original JSON.
	var alias videoObject
	for key, dst := range map[string]any{
		"duration": &alias.Duration, "ratio": &alias.Ratio,
		"frames": &alias.Frames, "framespersecond": &alias.FramesPerSecond,
		"last_frame_url": &alias.LastFrameURL,
	} {
		if raw, ok := fields[key]; ok {
			_ = json.Unmarshal(raw, dst)
		}
		// encoding/json also matches noncanonical spellings. Keep only the
		// exact provider key above, even if a differently typed alias exists.
		for name := range fields {
			if strings.EqualFold(name, key) {
				delete(fields, name)
			}
		}
	}
	normalized, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(normalized, &alias); err != nil {
		return err
	}
	*v = VideoObject(alias)
	return nil
}

// VideoUsage carries OpenAI-compatible usage fields when a video provider
// returns them with the asynchronous job object.
type VideoUsage struct {
	InputTokens  int64 `json:"input_tokens,omitempty"`
	OutputTokens int64 `json:"output_tokens,omitempty"`
	TotalTokens  int64 `json:"total_tokens,omitempty"`

	hasOutput, hasTotal bool
}

// MarshalJSON retains explicit zero counts from Seedance. Other adapters
// keep the existing omitempty behavior for fields they do not supply.
func (u VideoUsage) MarshalJSON() ([]byte, error) {
	var output, total *int64
	if u.hasOutput || u.OutputTokens != 0 {
		output = &u.OutputTokens
	}
	if u.hasTotal || u.TotalTokens != 0 {
		total = &u.TotalTokens
	}
	return json.Marshal(struct {
		InputTokens  int64  `json:"input_tokens,omitempty"`
		OutputTokens *int64 `json:"output_tokens,omitempty"`
		TotalTokens  *int64 `json:"total_tokens,omitempty"`
	}{u.InputTokens, output, total})
}

// SeedanceMetadataKey scopes the provider's output snapshot to its own adapter.
const SeedanceMetadataKey = "seedance_output"

// ApplySeedanceMetadata projects the same allowlisted fields for live and cached GETs.
// Numbers in both the provider JSON and the stored JSON decode as float64.
func (v *VideoObject) ApplySeedanceMetadata(metadata map[string]any) {
	details, ok := metadata[SeedanceMetadataKey].(map[string]any)
	if !ok {
		return
	}
	v.Size, _ = details["resolution"].(string)
	v.Ratio, _ = details["ratio"].(string)
	v.LastFrameURL, _ = details["last_frame_url"].(string)
	v.Duration, _ = details["duration"].(float64)
	if float64(int64(v.Duration)) == v.Duration {
		v.Seconds = int64(v.Duration)
	}
	frames, _ := details["frames"].(float64)
	fps, _ := details["framespersecond"].(float64)
	v.Frames = int64(frames)
	v.FramesPerSecond = int64(fps)
	output, hasOutput := details["completion_tokens"].(float64)
	total, hasTotal := details["total_tokens"].(float64)
	if hasOutput || hasTotal {
		v.Usage = &VideoUsage{
			OutputTokens: int64(output), TotalTokens: int64(total),
			hasOutput: hasOutput, hasTotal: hasTotal,
		}
	}
	if code, _ := details["error_code"].(string); code != "" {
		message, _ := details["error_message"].(string)
		v.Error = &VideoError{Code: code, Message: message}
	}
}
