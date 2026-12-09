package text2video

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"

	"opencsg.com/csghub-server/aigateway/types"
	commonTypes "opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

const (
	sglangDiffusionAdapterName = "sglang-diffusion"
	// Video models share the sglang runtime; serve.sh starts SGLang Diffusion
	// for text-to-video and image-to-video deploys.
	frameworkSGLang            = "sglang"
	sglangDiffusionVideosPath  = "/v1/videos"
	sglangDiffusionDefaultTask = "t2va"
	// sglangDiffusionReferenceTask is implied by caller conditions on models
	// that serve no other task.
	sglangDiffusionReferenceTask = "ref2va"
	// MiniMax-H3 shapes the output from target only; these are its
	// recommended short edge and default clip length.
	sglangDiffusionDefaultShortEdge = 768
	sglangDiffusionDefaultSeconds   = 5
	// sglangDiffusionDefaultSize is the output of the default target.
	sglangDiffusionDefaultSize = "1344x768"
)

// sglangDiffusionAspectRatios are the finite target.aspect_ratio values
// MiniMax-H3 accepts.
var sglangDiffusionAspectRatios = []struct {
	name  string
	ratio float64
}{
	{"21:9", 21.0 / 9}, {"16:9", 16.0 / 9}, {"4:3", 4.0 / 3},
	{"1:1", 1}, {"3:4", 3.0 / 4}, {"9:16", 9.0 / 16},
}

// SGLangDiffusionAdapter normalizes the SGLang Diffusion async video API served
// by CSGHub deployments, such as MiniMax-H3.
// Docs:
//   - https://docs.sglang.io/cookbook/diffusion/MiniMax/MiniMax-H3
type SGLangDiffusionAdapter struct{}

func NewSGLangDiffusionAdapter() *SGLangDiffusionAdapter {
	return &SGLangDiffusionAdapter{}
}

func (a *SGLangDiffusionAdapter) Name() string {
	return sglangDiffusionAdapterName
}

func (a *SGLangDiffusionAdapter) CanHandle(model *types.Model) bool {
	if model == nil {
		return false
	}
	if strings.TrimSpace(model.CSGHubModelID) == "" {
		return false
	}
	// serve.sh starts SGLang Diffusion for both video tasks, since a repo tagged
	// with both may deploy as either one.
	if model.Task != string(commonTypes.Text2Video) && model.Task != string(commonTypes.Image2Video) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(model.RuntimeFramework), frameworkSGLang)
}

func (a *SGLangDiffusionAdapter) Capabilities(model *types.Model) Capabilities {
	if !a.CanHandle(model) {
		return Capabilities{}
	}
	return Capabilities{
		SupportsCreate:                 true,
		SupportsDirectContentStreaming: true,
	}
}

func (a *SGLangDiffusionAdapter) BuildCreateRequest(ctx context.Context, model *types.Model, input CreateRequestInput) (*ProviderRequest, error) {
	if input.IsMultipart || input.Request.InputReference != nil {
		return nil, &RequestValidationError{Message: "selected model does not support input_reference"}
	}
	body, media, err := a.buildCreateBody(model, input.Request)
	if err != nil {
		return nil, err
	}
	providerReq := &ProviderRequest{
		Method:        http.MethodPost,
		Path:          sglangDiffusionVideosPath,
		Body:          body,
		ContentType:   "application/json",
		BilledSize:    input.Request.Size,
		BilledSeconds: input.Request.Seconds,
		InputMedia:    media,
	}
	if providerReq.BilledSize == "" {
		providerReq.BilledSize = sglangDiffusionDefaultSize
	}
	if providerReq.BilledSeconds <= 0 {
		providerReq.BilledSeconds = sglangDiffusionDefaultSeconds
	}
	return providerReq, nil
}

// buildCreateBody forwards caller extension fields (task, conditions, seed,
// num_inference_steps, ...) and maps the OpenAI size and seconds to width,
// height and the target MiniMax-H3 requires. A caller target is rejected
// because MiniMax-H3 generates from target while pricing and metering read
// size and seconds. The gateway model ID is dropped because the engine serves
// a single local model.
func (a *SGLangDiffusionAdapter) buildCreateBody(model *types.Model, req types.VideoGenerationRequest) ([]byte, *types.InputMediaCounts, error) {
	payload := map[string]any{}
	if len(req.RawJSON) > 0 {
		if err := json.Unmarshal(req.RawJSON, &payload); err != nil {
			return nil, nil, err
		}
	}
	if _, ok := payload["target"]; ok {
		return nil, nil, &RequestValidationError{Message: "SGLang Diffusion video backend derives target from size and seconds; set those instead"}
	}
	var media *types.InputMediaCounts
	conditions, hasConditions := payload["conditions"]
	if hasConditions {
		counts, err := countSGLangDiffusionConditionImages(conditions)
		if err != nil {
			return nil, nil, err
		}
		media = &counts
	}
	payload["prompt"] = req.Prompt
	if _, ok := payload["task"]; !ok {
		payload["task"] = sglangDiffusionDefaultTask
		if hasConditions {
			if !isSGLangDiffusionReferenceOnlyModel(model) {
				return nil, nil, &RequestValidationError{Message: "task is required with conditions on this model, such as fl2va or ref2va"}
			}
			payload["task"] = sglangDiffusionReferenceTask
		}
	}
	target := map[string]any{
		"short_edge":       sglangDiffusionDefaultShortEdge,
		"aspect_ratio":     "16:9",
		"duration_seconds": sglangDiffusionDefaultSeconds,
	}
	if req.Seconds > 0 {
		payload["seconds"] = req.Seconds
		target["duration_seconds"] = req.Seconds
	}
	if req.Size != "" {
		width, height, ok := parseOpenAIVideoSize(req.Size)
		if !ok {
			return nil, nil, &RequestValidationError{Message: fmt.Sprintf("SGLang Diffusion video backend requires size in {width}x{height} format, got %q", req.Size)}
		}
		payload["width"] = width
		payload["height"] = height
		target["short_edge"] = min(width, height)
		target["aspect_ratio"] = nearestSGLangDiffusionAspectRatio(width, height)
	}
	payload["target"] = target
	body, err := json.Marshal(payload)
	return body, media, err
}

// isSGLangDiffusionReferenceOnlyModel matches FastH3 Omni the way SGLang's own
// detector does. A repo renamed past this match must send task explicitly.
func isSGLangDiffusionReferenceOnlyModel(model *types.Model) bool {
	if model == nil {
		return false
	}
	return strings.Contains(strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(model.CSGHubModelID)), "fasth3omni")
}

// countSGLangDiffusionConditionImages counts the images in the validated
// conditions forwarded to SGLang. Only public references are admitted because the
// engine fetches uri values from inside the cluster and also reads them as
// paths on its own filesystem.
func countSGLangDiffusionConditionImages(conditions any) (types.InputMediaCounts, error) {
	var counts types.InputMediaCounts
	list, ok := conditions.([]any)
	if !ok {
		return counts, &RequestValidationError{Message: "conditions must be an array"}
	}
	for _, item := range list {
		condition, ok := item.(map[string]any)
		if !ok {
			return types.InputMediaCounts{}, &RequestValidationError{Message: "each condition must be an object"}
		}
		uri, _ := condition["uri"].(string)
		if err := common.ValidatePublicURL(uri); err != nil {
			return types.InputMediaCounts{}, &RequestValidationError{Message: "each condition requires a public http or https uri: " + err.Error()}
		}
		if kind, _ := condition["type"].(string); kind == "image" {
			counts.Images++
		}
	}
	return counts, nil
}

func nearestSGLangDiffusionAspectRatio(width, height int) string {
	ratio := float64(width) / float64(height)
	best := sglangDiffusionAspectRatios[0]
	for _, candidate := range sglangDiffusionAspectRatios[1:] {
		if math.Abs(candidate.ratio-ratio) < math.Abs(best.ratio-ratio) {
			best = candidate
		}
	}
	return best.name
}

func (a *SGLangDiffusionAdapter) ParseCreateResponse(ctx context.Context, body []byte) (*ProviderResponse, error) {
	payload, err := decodeJSON(body)
	if err != nil {
		return nil, err
	}
	id := stringAt(payload, "id")
	if id == "" {
		return nil, fmt.Errorf("sglang diffusion response missing id")
	}
	rawStatus := stringAt(payload, "status")
	video := &types.VideoObject{
		ID:     id,
		Object: "video",
		Status: rawStatus,
	}
	if progress, ok := float64At(payload, "progress"); ok {
		video.Progress = &progress
	}
	if rawStatus == string(commonTypes.AIGatewayAsyncGenerationStatusFailed) {
		// SGLang reports error as a free-form object; keep only its message.
		video.Error = &types.VideoError{
			Code:    "generation_failed",
			Message: stringAt(payload, "error.message"),
		}
	}
	return &ProviderResponse{Video: video, ProviderMetadata: WithProviderStatus(nil, rawStatus)}, nil
}

func (a *SGLangDiffusionAdapter) BuildRetrieveRequest(ctx context.Context, model *types.Model, providerResourceID string, providerMetadata map[string]any) (*ProviderRequest, error) {
	return &ProviderRequest{
		Method: http.MethodGet,
		Path:   sglangDiffusionVideosPath + "/" + providerResourceID,
	}, nil
}

func (a *SGLangDiffusionAdapter) ParseRetrieveResponse(ctx context.Context, body []byte) (*ProviderResponse, error) {
	return a.ParseCreateResponse(ctx, body)
}

func (a *SGLangDiffusionAdapter) BuildContentRequest(ctx context.Context, model *types.Model, providerResourceID string, providerMetadata map[string]any) (*ProviderRequest, error) {
	return &ProviderRequest{
		Method: http.MethodGet,
		Path:   sglangDiffusionVideosPath + "/" + providerResourceID + "/content",
	}, nil
}

func (a *SGLangDiffusionAdapter) ParseContentResponse(ctx context.Context, body []byte) (*ContentResponse, error) {
	return &ContentResponse{}, nil
}
