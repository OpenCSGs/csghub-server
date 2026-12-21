package text2video

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

func isCTyunH3(model *types.Model) bool {
	if model == nil {
		return false
	}
	endpoint, err := url.Parse(model.Endpoint)
	return err == nil && strings.EqualFold(endpoint.Hostname(), "ai.ctaigw.cn") &&
		(strings.EqualFold(model.ID, "minimax-h3") || strings.EqualFold(model.ID, "minimax-h3-max"))
}

func buildCTyunH3Request(model *types.Model, req types.VideoGenerationRequest) (*ProviderRequest, error) {
	path, err := buildMiniMaxCreatePath(model)
	if err != nil {
		return nil, err
	}
	var options struct {
		Content []map[string]any `json:"content"`
		Ratio   string           `json:"ratio"`
	}
	if len(req.RawJSON) != 0 {
		if err := json.Unmarshal(req.RawJSON, &options); err != nil {
			return nil, &RequestValidationError{Message: "invalid MiniMax H3 content or ratio"}
		}
	}
	if len(options.Content) == 0 {
		options.Content = append(options.Content, map[string]any{"type": "text", "text": req.Prompt})
		if ref := req.InputReference; ref != nil && ref.ImageURL != "" {
			options.Content = append(options.Content, map[string]any{
				"type": "image_url", "role": "first_frame", "image_url": map[string]string{"url": ref.ImageURL},
			})
		}
	} else if req.InputReference != nil {
		return nil, &RequestValidationError{Message: "use content or input_reference for MiniMax H3"}
	}
	var counts types.InputMediaCounts
	for _, part := range options.Content {
		switch part["type"] {
		case "image_url":
			counts.Images++
		case "video_url":
			counts.Video++
		case "audio_url":
			counts.Audio++
		}
	}
	size := strings.ToUpper(strings.TrimSpace(req.Size))
	switch size {
	case "", "1280X720", "720X1280":
		size = "768P"
	case "480P", "768P", "2K":
	default:
		return nil, &RequestValidationError{Message: "MiniMax H3 resolution must be 480P, 768P or 2K"}
	}
	seconds := req.Seconds
	if seconds == 0 {
		seconds = 6
	}
	payload := map[string]any{"model": req.Model, "content": options.Content, "resolution": size, "duration": seconds}
	if options.Ratio != "" {
		payload["ratio"] = options.Ratio
	} else if counts == (types.InputMediaCounts{}) {
		payload["ratio"] = "16:9"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return &ProviderRequest{
		Method: http.MethodPost, Path: path, ContentType: "application/json", Body: body,
		BilledSize: size, BilledSeconds: seconds, InputMedia: &counts,
	}, nil
}

func parseCTyunH3Task(body []byte) (*ProviderResponse, error) {
	var response struct {
		Error *types.VideoError `json:"error"`
		Task  *struct {
			ID         string            `json:"id"`
			Status     string            `json:"status"`
			Resolution string            `json:"resolution"`
			Duration   int64             `json:"duration"`
			Error      *types.VideoError `json:"error"`
			Usage      *struct {
				PromptTokens     int64           `json:"prompt_tokens"`
				CompletionTokens int64           `json:"completion_tokens"`
				TotalTokens      int64           `json:"total_tokens"`
				InputImageCount  json.RawMessage `json:"input_image_count"`
			} `json:"usage"`
			Content struct {
				URL string `json:"url"`
			} `json:"content"`
		} `json:"task"`
	}
	if err := json.Unmarshal(body, &response); err != nil || response.Task == nil {
		return nil, err
	}
	task := response.Task
	status := normalizeCTyunH3Status(task.Status)
	video := &types.VideoObject{ID: task.ID, Object: "video", Status: status, Size: task.Resolution, Seconds: task.Duration}
	if status == string(commontypes.AIGatewayAsyncGenerationStatusFailed) || status == string(commontypes.AIGatewayAsyncGenerationStatusCancelled) {
		video.Error = task.Error
		if video.Error == nil {
			video.Error = response.Error
		}
		if status == string(commontypes.AIGatewayAsyncGenerationStatusFailed) {
			if video.Error == nil {
				video.Error = &types.VideoError{}
			}
			if strings.TrimSpace(video.Error.Message) == "" {
				video.Error.Message = "CTyun MiniMax H3 video generation failed"
			}
		}
	}
	metadata := WithProviderStatus(nil, task.Status)
	if u := task.Usage; u != nil {
		video.Usage = &types.VideoUsage{InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens, TotalTokens: u.TotalTokens}
		if status == string(commontypes.AIGatewayAsyncGenerationStatusCompleted) {
			var count *int64
			if json.Unmarshal(u.InputImageCount, &count) == nil && count != nil && *count >= 0 {
				metadata[commontypes.PromptImageCount] = strconv.FormatInt(*count, 10)
			}
		}
	}
	if task.Content.URL != "" {
		metadata = mergeMetadata(metadata, map[string]any{"download_url": task.Content.URL})
	}
	return &ProviderResponse{Video: video, ProviderMetadata: metadata}, nil
}

func normalizeCTyunH3Status(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "queued":
		return string(commontypes.AIGatewayAsyncGenerationStatusQueued)
	case "running", "in_progress":
		return string(commontypes.AIGatewayAsyncGenerationStatusInProgress)
	case "succeeded", "completed":
		return string(commontypes.AIGatewayAsyncGenerationStatusCompleted)
	case "failed", "fail", "error", "not_found":
		return string(commontypes.AIGatewayAsyncGenerationStatusFailed)
	case "cancelled", "canceled":
		return string(commontypes.AIGatewayAsyncGenerationStatusCancelled)
	default:
		return raw
	}
}
