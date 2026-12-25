package text2video

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"

	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
	commonutils "opencsg.com/csghub-server/common/utils/common"
)

// SeedanceAdapter normalizes BytePlus ModelArk Seedance video generation APIs.
// Docs:
//   - https://docs.volcengine.com/docs/ark/create-video-generation-task-api?lang=zh
//   - https://docs.volcengine.com/docs/ark/get-video-generation-task-api?lang=zh
type SeedanceAdapter struct{}

const (
	seedanceCreatePathSuffix = "/api/v3/contents/generations/tasks"
	seedanceMaxRequestBytes  = 64 << 20
)

func NewSeedanceAdapter() *SeedanceAdapter {
	return &SeedanceAdapter{}
}

func (a *SeedanceAdapter) Name() string {
	return videoAPITypeSeedance
}

func (a *SeedanceAdapter) CanHandle(model *types.Model) bool {
	return isProviderType(model, videoAPITypeSeedance)
}

func (a *SeedanceAdapter) Capabilities(model *types.Model) Capabilities {
	if !a.CanHandle(model) {
		return Capabilities{}
	}
	return Capabilities{
		SupportsCreate:          true,
		SupportsSeedanceOptions: seedanceOptionsEnabled,
		SupportsImageReference:  true,
		SupportsJSONImageURL:    true,
	}
}

func (a *SeedanceAdapter) TransformRequest(_ context.Context, req types.VideoGenerationRequest) ([]byte, error) {
	request, err := buildSeedanceCreateRequest(CreateRequestInput{Request: req})
	if err != nil {
		return nil, err
	}
	return request.Body, nil
}

func buildSeedanceCreateRequest(input CreateRequestInput) (*ProviderRequest, error) {
	req := input.Request
	var content []any
	var containsInlineMedia bool
	var counts types.InputMediaCounts
	if strings.TrimSpace(req.Prompt) != "" {
		content = append(content, map[string]string{"type": "text", "text": req.Prompt})
	}
	if req.InputReference != nil && req.InputReference.ImageURL != "" {
		scheme, _, _ := strings.Cut(strings.TrimSpace(req.InputReference.ImageURL), ":")
		if strings.EqualFold(scheme, "asset") {
			return nil, &RequestValidationError{Message: "Seedance input_reference.image_url does not support private Ark asset references"}
		}
		containsInlineMedia = strings.EqualFold(scheme, "data")
		content = append(content, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": req.InputReference.ImageURL},
		})
		counts.Images++
	}
	payload := map[string]any{"model": req.Model}
	var options seedanceOptions
	if req.Seedance != nil {
		var err error
		options, err = seedanceOptionsFor(input)
		if err != nil {
			return nil, err
		}
		for _, item := range options.Content {
			content = append(content, item)
			switch item.Type {
			case "image_url":
				counts.Images++
			case "video_url":
				counts.Video++
			case "audio_url":
				counts.Audio++
			}
		}
		options.apply(payload)
	}
	if strings.TrimSpace(req.Prompt) == "" && len(options.Content) == 0 {
		return nil, &RequestValidationError{Message: "Seedance requires a prompt or seedance.content media"}
	}
	payload["content"] = content
	billedSize, err := applySeedanceSpec(payload, input, options.adaptiveRatio)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if req.Seedance != nil && len(body) > seedanceMaxRequestBytes {
		return nil, &RequestValidationError{Message: "Seedance request body exceeds 64 MiB"}
	}
	return &ProviderRequest{
		Method: http.MethodPost, Body: body, ContentType: "application/json",
		ContainsInlineMedia: containsInlineMedia || options.containsInlineMedia,
		InputMedia:          &counts,
		BilledSize:          billedSize,
	}, nil
}

func (a *SeedanceAdapter) BuildCreateRequest(ctx context.Context, model *types.Model, input CreateRequestInput) (*ProviderRequest, error) {
	request, err := buildSeedanceCreateRequest(input)
	if err != nil {
		return nil, err
	}
	request.Path, err = buildSeedanceCreatePath(model)
	if err != nil {
		return nil, err
	}
	return request, nil
}

func (a *SeedanceAdapter) ParseCreateResponse(ctx context.Context, body []byte) (*ProviderResponse, error) {
	video, metadata, err := a.parseResponse(body)
	if err != nil {
		return nil, err
	}
	if video.Status == "" {
		video.Status = string(commontypes.AIGatewayAsyncGenerationStatusQueued)
	}
	return &ProviderResponse{Video: video, ProviderMetadata: metadata}, nil
}

func (a *SeedanceAdapter) BuildRetrieveRequest(ctx context.Context, model *types.Model, providerResourceID string, providerMetadata map[string]any) (*ProviderRequest, error) {
	path, err := buildSeedanceRetrievePath(model, providerResourceID)
	if err != nil {
		return nil, err
	}
	return &ProviderRequest{
		Method: http.MethodGet,
		Path:   path,
	}, nil
}

func (a *SeedanceAdapter) ParseRetrieveResponse(ctx context.Context, body []byte) (*ProviderResponse, error) {
	video, metadata, err := a.parseResponse(body)
	if err != nil {
		return nil, err
	}
	return &ProviderResponse{Video: video, ProviderMetadata: metadata}, nil
}

func (a *SeedanceAdapter) BuildContentRequest(ctx context.Context, model *types.Model, providerResourceID string, providerMetadata map[string]any) (*ProviderRequest, error) {
	return a.BuildRetrieveRequest(ctx, model, providerResourceID, providerMetadata)
}

func (a *SeedanceAdapter) ParseContentResponse(ctx context.Context, body []byte) (*ContentResponse, error) {
	_, metadata, err := a.parseResponse(body)
	if err != nil {
		return nil, err
	}
	downloadURL, _ := metadata["download_url"].(string)
	if downloadURL == "" {
		// Seedance exposes the final video URL on the task response; unlike
		// MiniMax there is no separate file-resolution step for this adapter.
		return nil, fmt.Errorf("seedance response missing video download url")
	}
	// A link refresh can omit the output fields. Never replace the terminal
	// snapshot used by cached GETs and pending metering retries.
	return &ContentResponse{DownloadURL: downloadURL, ProviderMetadata: map[string]any{"download_url": downloadURL}}, nil
}

func (a *SeedanceAdapter) ParseVideoResponse(ctx context.Context, body []byte) (*types.VideoObject, error) {
	video, _, err := a.parseResponse(body)
	return video, err
}

func (a *SeedanceAdapter) parseResponse(body []byte) (*types.VideoObject, map[string]any, error) {
	payload, err := decodeJSON(body)
	if err != nil {
		return nil, nil, err
	}
	id := stringAt(payload, "id")
	if id == "" {
		id = stringAt(payload, "task_id")
	}
	if id == "" {
		return nil, nil, fmt.Errorf("seedance response missing id")
	}
	rawStatus := stringAt(payload, "status")
	status := mapSeedanceStatus(rawStatus)
	downloadURL := stringAt(payload, "content.video_url")
	if downloadURL == "" {
		downloadURL = stringAt(payload, "video_url")
	}
	video := &types.VideoObject{ID: id, Object: "video", Status: status}
	metadata := WithProviderStatus(map[string]any{"download_url": downloadURL}, rawStatus)
	details := seedanceDetails(payload)
	if status == string(commontypes.AIGatewayAsyncGenerationStatusFailed) || status == string(commontypes.AIGatewayAsyncGenerationStatusCancelled) {
		code := strings.TrimSpace(stringAt(payload, "error.code"))
		if code == "" {
			code = "generation_failed"
		}
		message := seedanceFailureMessage(payload)
		if message == "" {
			message = rawStatus
		}
		details["error_code"] = code
		details["error_message"] = message
	}
	metadata[types.SeedanceMetadataKey] = details
	video.ApplySeedanceMetadata(metadata)
	return video, metadata, nil
}

func mapSeedanceStatus(status string) string {
	switch status {
	case "queued", "pending":
		return string(commontypes.AIGatewayAsyncGenerationStatusQueued)
	case "running", "processing":
		return string(commontypes.AIGatewayAsyncGenerationStatusInProgress)
	case "succeeded", "success", "completed":
		return string(commontypes.AIGatewayAsyncGenerationStatusCompleted)
	case "cancelled", "canceled":
		return string(commontypes.AIGatewayAsyncGenerationStatusCancelled)
	case "failed", "expired":
		return string(commontypes.AIGatewayAsyncGenerationStatusFailed)
	default:
		return status
	}
}

// Keep one snapshot per response so that queued defaults cannot be mistaken
// for actual output when a terminal response omits one of the fields.
func seedanceDetails(payload map[string]any) map[string]any {
	details := map[string]any{
		"ratio":          stringAt(payload, "ratio"),
		"last_frame_url": stringAt(payload, "content.last_frame_url"),
	}
	if spec, ok := commonutils.ParseVideoResolution(stringAt(payload, "resolution")); ok {
		details["resolution"] = spec.Resolution
	}
	if duration, ok := payload["duration"].(float64); ok && duration > 0 && duration <= 30 {
		details["duration"] = duration
	}
	for _, k := range []string{"frames", "framespersecond"} {
		if v, ok := payload[k].(float64); ok && v > 0 && v < math.MaxInt64 && math.Trunc(v) == v {
			details[k] = v
		}
	}
	if usage, ok := payload["usage"].(map[string]any); ok {
		for _, k := range []string{"completion_tokens", "total_tokens"} {
			if v, ok := usage[k].(float64); ok && v >= 0 && v < math.MaxInt64 && math.Trunc(v) == v {
				details[k] = v
			}
		}
	}
	return details
}

func seedanceModelName(model string, metadata *commontypes.UpstreamMetadata) string {
	name := strings.ToLower(model)
	name = strings.TrimPrefix(strings.TrimPrefix(name, "doubao-"), "dreamina-")
	if metadata != nil && strings.HasPrefix(name, "ep-") {
		switch metadata.SeedanceReferenceProfile {
		case "2.0", "2.5", "2.5-flash":
			name = "seedance-" + metadata.SeedanceReferenceProfile
		}
	}
	return strings.ReplaceAll(name, ".", "-") + "-"
}

func applySeedanceSpec(payload map[string]any, input CreateRequestInput, adaptive bool) (string, error) {
	req := input.Request
	name := seedanceModelName(req.Model, input.UpstreamMetadata)
	v20 := strings.HasPrefix(name, "seedance-2-0-")
	v25 := strings.HasPrefix(name, "seedance-2-5-")
	if req.Seconds != 0 {
		invalid := req.Seconds < 0
		if v20 || v25 {
			invalid = req.Seconds < 4 || req.Seconds > 30 || (v20 && req.Seconds > 15)
		}
		if req.Seconds != -1 && invalid {
			return "", &RequestValidationError{Message: "invalid Seedance video duration"}
		}
		payload["duration"] = req.Seconds
	}
	billedSize := ""
	if req.Size != "" {
		spec, ok := commonutils.ParseVideoResolution(req.Size)
		limited := strings.HasPrefix(name, "seedance-2-0-fast-") ||
			strings.HasPrefix(name, "seedance-2-0-mini-") ||
			strings.HasPrefix(name, "seedance-2-5-flash-")
		if !ok || (limited && spec.Tier > 720) {
			return "", &RequestValidationError{Message: fmt.Sprintf("Seedance video backend does not support size %q; use a supported WxH or native resolution (480p, 720p, 1080p, 4k)", req.Size)}
		}
		payload["resolution"] = spec.Resolution
		if spec.Ratio != "" {
			payload["ratio"] = spec.Ratio
		}
	} else if v20 || v25 {
		billedSize = "720p"
	}
	if adaptive || (v25 && req.InputReference != nil && req.InputReference.ImageURL != "") {
		payload["ratio"] = "adaptive"
	}
	return billedSize, nil
}

func buildSeedanceCreatePath(model *types.Model) (string, error) {
	if model == nil {
		return "", fmt.Errorf("seedance model is required")
	}
	path := commonutils.ExtractURLPath(model.Endpoint)
	if path == "" {
		return "", fmt.Errorf("seedance endpoint path is empty")
	}
	if !strings.HasSuffix(path, seedanceCreatePathSuffix) {
		return "", &RequestValidationError{
			Message: fmt.Sprintf("Seedance endpoint path must end with %s", seedanceCreatePathSuffix),
		}
	}
	return path, nil
}

func buildSeedanceRetrievePath(model *types.Model, providerResourceID string) (string, error) {
	createPath, err := buildSeedanceCreatePath(model)
	if err != nil {
		return "", err
	}
	return commonutils.JoinURLPath(createPath, providerResourceID), nil
}

func seedanceFailureMessage(payload map[string]any) string {
	for _, path := range []string{
		"error.message",
		"content.error.message",
		"message",
		"reason",
		"error",
	} {
		if message := strings.TrimSpace(stringAt(payload, path)); message != "" {
			return message
		}
	}
	return ""
}
