package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"opencsg.com/csghub-server/aigateway/component/adapter/text2video"
	llmtrace "opencsg.com/csghub-server/aigateway/component/trace"
	"opencsg.com/csghub-server/aigateway/httparchive"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/proxy"
	"opencsg.com/csghub-server/builder/store/database"
	commontypes "opencsg.com/csghub-server/common/types"
)

type createVideoInput struct {
	providerInputMedia         *types.InputMediaCounts
	adapterReq                 types.VideoGenerationRequest
	form                       *multipart.Form
	modelID                    string
	isMultipart                bool
	hasMultipartInputReference bool
	multipartAudioCount        int
}

// HasMultimodalContent implements types.MultimodalContentProvider: video
// generation costs are driven by the generated clip, not the prompt text, so
// capacity admission skips the text-based TPM estimate (concurrency and RPM
// still gate the submission request).
func (in *createVideoInput) HasMultimodalContent() bool { return true }

func parseCreateVideoInput(c *gin.Context) (*createVideoInput, error, bool) {
	input := &createVideoInput{
		isMultipart: strings.HasPrefix(c.ContentType(), "multipart/form-data"),
	}
	if input.isMultipart {
		return parseCreateVideoMultipartInput(c, input)
	}
	return parseCreateVideoJSONInput(c, input)
}

func parseCreateVideoMultipartInput(c *gin.Context, input *createVideoInput) (*createVideoInput, error, bool) {
	form, err := c.MultipartForm()
	if err != nil {
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, "invalid multipart form: "+err.Error(), types.ErrTypeInvalidRequest)
		return nil, fmt.Errorf("invalid multipart form: %w", err), false
	}
	modelID := strings.TrimSpace(firstMultipartValue(form, "model"))
	prompt := firstMultipartValue(form, "prompt")
	if modelID == "" || strings.TrimSpace(prompt) == "" {
		err := fmt.Errorf("model and prompt cannot be empty")
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, "Model and prompt cannot be empty", types.ErrTypeInvalidRequest)
		return nil, err, false
	}
	if err := validateVideoMultipartInputReference(form); err != nil {
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, err.Error(), types.ErrTypeInvalidRequest)
		return nil, err, false
	}
	if err := validateVideoMultipartAudio(form); err != nil {
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, err.Error(), types.ErrTypeInvalidRequest)
		return nil, err, false
	}

	input.form = form
	input.modelID = modelID
	input.hasMultipartInputReference = len(form.File["input_reference"]) > 0
	input.multipartAudioCount = len(form.File["audio"])
	input.adapterReq = types.VideoGenerationRequest{
		Model:  modelID,
		Prompt: prompt,
		Size:   firstMultipartValue(form, "size"),
	}
	if seconds := strings.TrimSpace(firstMultipartValue(form, "seconds")); seconds != "" {
		parsed, err := strconv.ParseInt(seconds, 10, 64)
		if err != nil || parsed <= 0 {
			err := fmt.Errorf("seconds must be a positive integer")
			writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, err.Error(), types.ErrTypeInvalidRequest)
			return nil, err, false
		}
		input.adapterReq.Seconds = parsed
	}
	return input, nil, true
}

// maxVideoJSONBodyBytes bounds the JSON request body before it is parsed, so
// oversized payloads (for example inline Seedance Base64 media) are rejected
// instead of being buffered into memory. The Seedance adapter enforces its
// own 64 MiB forwarded-payload cap; the margin keeps bodies near that cap
// failing with the adapter's specific validation error.
const maxVideoJSONBodyBytes int64 = (64 << 20) + (1 << 20)

func parseCreateVideoJSONInput(c *gin.Context, input *createVideoInput) (*createVideoInput, error, bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxVideoJSONBodyBytes)
	if err := c.ShouldBindJSON(&input.adapterReq); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeVideoAPIError(c, http.StatusRequestEntityTooLarge, types.ErrCodeInvalidRequest,
				fmt.Sprintf("request body too large, limit is %d bytes", maxVideoJSONBodyBytes), types.ErrTypeInvalidRequest)
			return nil, err, false
		}
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, err.Error(), types.ErrTypeInvalidRequest)
		return nil, err, false
	}
	input.modelID = input.adapterReq.Model
	if strings.TrimSpace(input.modelID) == "" || (input.adapterReq.Seedance == nil && strings.TrimSpace(input.adapterReq.Prompt) == "") {
		err := fmt.Errorf("model and prompt cannot be empty")
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, "Model and prompt cannot be empty", types.ErrTypeInvalidRequest)
		return nil, err, false
	}
	if err := validateVideoJSONInputReference(input.adapterReq); err != nil {
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, err.Error(), types.ErrTypeInvalidRequest)
		return nil, err, false
	}
	return input, nil, true
}

func validateCreateVideoAdapter(c *gin.Context, input *createVideoInput, adapter text2video.T2VAdapter, model *types.Model) bool {
	if adapter == nil {
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeUnsupportedModel, fmt.Sprintf("no video adapter for model '%s'", input.modelID), types.ErrTypeInvalidRequest)
		return false
	}
	caps := adapter.Capabilities(model)
	if !caps.SupportsCreate {
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeUnsupportedModel, fmt.Sprintf("model '%s' does not support video generation", input.modelID), types.ErrTypeInvalidRequest)
		return false
	}
	if input.adapterReq.Seedance != nil && !caps.SupportsSeedanceOptions {
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, "selected model does not support seedance options", types.ErrTypeInvalidRequest)
		return false
	}
	if err := validateVideoAdapterCompatibility(input.adapterReq, input.isMultipart, input.hasMultipartInputReference, input.multipartAudioCount, caps); err != nil {
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, err.Error(), types.ErrTypeInvalidRequest)
		return false
	}
	return true
}

func buildCreateVideoProviderRequest(c *gin.Context, ctx context.Context, input *createVideoInput, adapter text2video.T2VAdapter, modelTarget *resolvedModelTarget, recorder llmtrace.GenerationRecorder) (*text2video.ProviderRequest, bool) {
	req := input.adapterReq
	req.Model = modelTarget.ModelName
	providerReq, err := adapter.BuildCreateRequest(ctx, modelTarget.Model, text2video.CreateRequestInput{
		Request:          req,
		Multipart:        input.form,
		IsMultipart:      input.isMultipart,
		UpstreamMetadata: modelTarget.Upstream.Metadata,
	})
	if err != nil {
		finishModalGenerationTraceWithError(recorder, err, types.TraceErrUpstreamUnavailable)
		var requestValidationErr *text2video.RequestValidationError
		if errors.As(err, &requestValidationErr) {
			writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, requestValidationErr.Error(), types.ErrTypeInvalidRequest)
			return nil, false
		}
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, err.Error(), types.ErrTypeServer)
		return nil, false
	}
	// Standard MiniMax encodes aliases such as 720x1280 as 768P. Use the
	// actual outgoing resolution without changing the payload. CTyun already
	// supplies its own billed spec.
	if _, miniMax := adapter.(*text2video.MiniMaxAdapter); miniMax && providerReq.BilledSize == "" && req.Size != "" {
		var payload struct {
			Resolution string `json:"resolution"`
		}
		if err := json.Unmarshal(providerReq.Body, &payload); err != nil {
			finishModalGenerationTraceWithError(recorder, err, types.TraceErrUpstreamUnavailable)
			writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, "invalid MiniMax request body", types.ErrTypeServer)
			return nil, false
		}
		if guardErr := checkVideoRequestAllowed(modelTarget.Model, payload.Resolution); guardErr != nil {
			finishModalGenerationTraceWithError(recorder, guardErr, types.TraceErrUpstreamUnavailable)
			handleModelTargetError(c, ctx, input.modelID, "modal price guard rejected provider resolution", guardErr)
			return nil, false
		}
		providerReq.BilledSize = payload.Resolution
	}
	applyBilledVideoSpec(input, providerReq)
	input.providerInputMedia = providerReq.InputMedia
	return providerReq, true
}

// applyBilledVideoSpec records the spec the provider generates, so metering
// reads it even when the caller left size or seconds to the adapter's defaults.
func applyBilledVideoSpec(input *createVideoInput, providerReq *text2video.ProviderRequest) {
	if providerReq.BilledSize != "" {
		input.adapterReq.Size = providerReq.BilledSize
	}
	if providerReq.BilledSeconds > 0 {
		input.adapterReq.Seconds = providerReq.BilledSeconds
	}
}

func proxyCreateVideoRequest(c *gin.Context, ctx context.Context, providerReq *text2video.ProviderRequest, modelTarget *resolvedModelTarget, recorder llmtrace.GenerationRecorder) (*videoProxyCapture, bool) {
	if err := applyModelAuthHeadersToRequest(c.Request, modelTarget.Model); err != nil {
		slog.WarnContext(ctx, "invalid auth head", slog.String("model", modelTarget.ModelName), slog.Any("error", err))
	}

	rp, err := newArchiveProxy(modelTarget.Target, proxy.WithoutAcceptEncoding())
	if err != nil {
		finishModalGenerationTraceWithError(recorder, err, types.TraceErrUpstreamUnavailable)
		slog.ErrorContext(ctx, "failed to create reverse proxy", slog.Any("error", err))
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, fmt.Errorf("failed to create reverse proxy:%w", err).Error(), types.ErrTypeServer)
		return nil, false
	}

	capture := newVideoProxyCapture()
	outgoing := applyVideoProviderRequest(c.Request, providerReq)
	if providerReq.ContainsInlineMedia {
		outgoing = outgoing.WithContext(httparchive.WithoutCapture(outgoing.Context()))
	}
	rp.ServeHTTP(capture, outgoing, providerReq.Path, modelTarget.Host)
	return capture, true
}

func parseCreateVideoProviderResponse(c *gin.Context, ctx context.Context, adapter text2video.T2VAdapter, body []byte, recorder llmtrace.GenerationRecorder) (*text2video.ProviderResponse, bool) {
	videoProviderResp, err := adapter.ParseCreateResponse(ctx, body)
	if err != nil {
		finishModalGenerationTraceWithError(recorder, err, types.TraceErrUpstreamError)
		var requestValidationErr *text2video.RequestValidationError
		if errors.As(err, &requestValidationErr) {
			writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, requestValidationErr.Error(), types.ErrTypeInvalidRequest)
			return nil, false
		}
		message := "failed to parse downstream video response: " + err.Error()
		if downstreamPayload := downstreamErrorPayload(body); downstreamPayload != "" {
			message += "; downstream payload: " + downstreamPayload
		}
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, message, types.ErrTypeServer)
		return nil, false
	}
	return videoProviderResp, true
}

func (h *OpenAIHandlerImpl) createVideoGenerationTask(c *gin.Context, ctx context.Context, nsUUID string, tokenID int64, input *createVideoInput, modelTarget *resolvedModelTarget, videoProviderResp *text2video.ProviderResponse, videoResp *types.VideoObject, recorder llmtrace.GenerationRecorder) (string, bool) {
	providerResourceID := videoResp.ID
	videoID := newGatewayResourceID()
	meteringEvent, err := h.createVideoMeteringEvent(ctx, nsUUID, tokenID, input, modelTarget)
	if err != nil {
		finishModalGenerationTraceWithError(recorder, err, types.TraceErrUpstreamError)
		slog.ErrorContext(ctx, "failed to build video metering metadata", slog.Any("error", err), slog.String("video_id", videoID))
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, "failed to build metering metadata", types.ErrTypeServer)
		return "", false
	}
	if _, err := h.aiGenerationStore.Create(ctx, database.AIGeneration{
		ResourceType:       database.AIGenerationResourceTypeVideo,
		ResourceID:         videoID,
		ProviderResourceID: providerResourceID,
		ProviderMetadata:   videoProviderResp.ProviderMetadata,
		UpstreamID:         modelTarget.Upstream.ID,
		EventUUID:          meteringEvent.Uuid,
		MeteringMetadata:   meteringEvent,
		OwnerUUID:          nsUUID,
		ModelID:            input.modelID,
		Status:             videoResp.Status,
	}); err != nil {
		finishModalGenerationTraceWithError(recorder, err, types.TraceErrUpstreamError)
		slog.ErrorContext(ctx, "failed to persist ai video generation", slog.Any("error", err), slog.String("video_id", videoID), slog.String("provider_resource_id", providerResourceID))
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, "failed to persist ai generation", types.ErrTypeServer)
		return "", false
	}
	return videoID, true
}

func (h *OpenAIHandlerImpl) createVideoMeteringEvent(ctx context.Context, nsUUID string, tokenID int64, input *createVideoInput, modelTarget *resolvedModelTarget) (*commontypes.MeteringEvent, error) {
	if input == nil || modelTarget == nil || modelTarget.Model == nil {
		return nil, fmt.Errorf("missing video metering input")
	}
	if h.openaiComponent == nil {
		return nil, fmt.Errorf("openai component is not configured")
	}
	usage := &token.Usage{
		DataType:       string(commontypes.DataTypeVideo),
		Resolution:     input.adapterReq.Size,
		Duration:       float64(input.adapterReq.Seconds),
		CompletionRC:   1,
		CompletionDesc: input.adapterReq.Prompt,
	}
	counts := types.InputMediaCounts{Audio: input.multipartAudioCount}
	if input.hasMultipartInputReference || (input.adapterReq.InputReference != nil && !input.adapterReq.InputReference.IsZero()) {
		counts.Images = 1
	}
	if input.providerInputMedia != nil {
		counts = *input.providerInputMedia
	}
	ctx = types.WithGenerationInputMedia(ctx, counts)
	return h.openaiComponent.BuildUsageMeteringEvent(ctx, nsUUID, modelTarget.Model, modelTarget.ModelName, usage, tokenID)
}

func writeVideoAPIError(c *gin.Context, status int, code, message, errorType string) {
	c.JSON(status, gin.H{"error": types.Error{
		Code:    code,
		Message: message,
		Type:    errorType,
	}})
}

const (
	// Video content uses OpenAI-compatible error responses instead of common
	// errorx codes, so clients can keep reading error.code from the OpenAI
	// response schema and still map these stable custom codes for i18n.
	videoErrorNotReady  = "video_not_ready"
	videoErrorFailed    = "video_generation_failed"
	videoErrorCancelled = "video_generation_cancelled"
)

func downstreamErrorPayload(body []byte) string {
	if len(body) == 0 {
		return ""
	}

	var compact bytes.Buffer
	if err := json.Compact(&compact, body); err == nil {
		return strings.TrimSpace(compact.String())
	}
	return strings.TrimSpace(string(body))
}

// GetVideo godoc
// @Security     ApiKey
// @Summary      Get a video generation
// @Description  Retrieves an OpenAI-compatible video generation object by gateway video ID.
// @Tags         AIGateway
// @Produce      json
// @Param        video_id path string true "Gateway video ID"
// @Success      200 {object} types.VideoObject "OK"
// @Failure      400 {object} types.Error "Bad request"
// @Failure      404 {object} types.Error "Video not found"
// @Failure      500 {object} types.Error "Internal server error"
// @Router       /v1/video/generations/{video_id} [get]
func (h *OpenAIHandlerImpl) GetVideo(c *gin.Context) {
	nsUUID := httpbase.GetCurrentNamespaceUUID(c)
	videoID := c.Param("video_id")
	ctx := c.Request.Context()

	target, ok := h.resolveVideoGenerationRequest(c, ctx, nsUUID, videoID)
	if !ok {
		return
	}
	if isTerminalVideoStatus(target.generation.Status) {
		c.JSON(http.StatusOK, videoObjectFromGeneration(target.generation))
		return
	}
	if time.Since(target.generation.UpdatedAt) < h.asyncGenerationStatusRefreshInterval() {
		c.JSON(http.StatusOK, videoObjectFromGeneration(target.generation))
		return
	}
	adapter, ok := h.videoAdapterForGeneration(c, target)
	if !ok {
		return
	}
	rp, ok := newVideoReverseProxy(c, ctx, target.modelTarget, proxy.WithoutAcceptEncoding())
	if !ok {
		return
	}
	capture, videoProviderResp, ok := h.fetchVideoRetrieveResponse(c, ctx, target, adapter, rp)
	if !ok {
		return
	}
	body := capture.Body()
	var videoResp *types.VideoObject
	if videoProviderResp != nil {
		videoResp = videoProviderResp.Video
	}
	copyProxyResponse(c, capture.Header(), capture.StatusCode(), normalizeVideoResponseBody(adapter, body, videoResp, target.generation.ResourceID))
}

func (h *OpenAIHandlerImpl) asyncGenerationStatusRefreshInterval() time.Duration {
	if h != nil && h.config != nil && h.config.AIGateway.AsyncGenerationStatusRefreshInterval > 0 {
		return time.Duration(h.config.AIGateway.AsyncGenerationStatusRefreshInterval) * time.Second
	}
	return 60 * time.Second
}

func isTerminalVideoStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case string(commontypes.AIGatewayAsyncGenerationStatusCompleted),
		string(commontypes.AIGatewayAsyncGenerationStatusFailed),
		string(commontypes.AIGatewayAsyncGenerationStatusCancelled):
		return true
	default:
		return false
	}
}

func videoObjectFromGeneration(generation *database.AIGeneration) types.VideoObject {
	if generation == nil {
		return types.VideoObject{}
	}
	status := generation.Status
	resp := types.VideoObject{
		ID:     generation.ResourceID,
		Object: "video",
		Status: status,
		Model:  generation.ModelID,
	}
	if generation.Progress != "" {
		if progress, err := strconv.ParseFloat(generation.Progress, 64); err == nil {
			resp.Progress = &progress
		}
	}
	if generation.FailReason != "" {
		resp.Error = &types.VideoError{Message: generation.FailReason}
	}
	resp.ApplySeedanceMetadata(generation.ProviderMetadata)
	return resp
}

// GetVideoContent godoc
// @Security     ApiKey
// @Summary      Download generated video content
// @Description  Streams generated video bytes for an OpenAI-compatible video generation by gateway video ID.
// @Tags         AIGateway
// @Produce      application/octet-stream
// @Produce      video/mp4
// @Param        video_id path string true "Gateway video ID"
// @Success      200 {file} binary "Generated video content"
// @Failure      400 {object} types.Error "Bad request"
// @Failure      404 {object} types.Error "Video not found"
// @Failure      500 {object} types.Error "Internal server error"
// @Router       /v1/video/generations/{video_id}/content [get]
func (h *OpenAIHandlerImpl) GetVideoContent(c *gin.Context) {
	nsUUID := httpbase.GetCurrentNamespaceUUID(c)
	videoID := c.Param("video_id")
	ctx := c.Request.Context()

	target, ok := h.resolveVideoGenerationRequest(c, ctx, nsUUID, videoID)
	if !ok {
		return
	}
	if !ensureVideoContentReady(c, target.generation) {
		return
	}
	if downloadURL := videoDownloadURL(target.generation.ProviderMetadata); downloadURL != "" {
		streamVideoDownloadURL(c, downloadURL)
		return
	}
	adapter, ok := h.videoAdapterForGeneration(c, target)
	if !ok {
		return
	}
	rp, ok := newVideoReverseProxy(c, ctx, target.modelTarget, proxy.WithoutAcceptEncoding())
	if !ok {
		return
	}
	providerReq, ok := buildVideoContentRequest(c, ctx, adapter, target)
	if !ok {
		return
	}

	if adapter.Capabilities(target.modelTarget.Model).SupportsDirectContentStreaming {
		rp.ServeHTTP(videoStreamingWriter{w: c.Writer}, applyVideoProviderRequest(c.Request, providerReq), providerReq.Path, target.modelTarget.Host)
		return
	}

	contentResp, ok := h.resolveVideoContentDownload(c, ctx, target, adapter, rp, providerReq)
	if !ok {
		return
	}
	streamVideoDownloadURL(c, contentResp.DownloadURL)
}

func ensureVideoContentReady(c *gin.Context, generation *database.AIGeneration) bool {
	if generation == nil {
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, "ai generation not found", types.ErrTypeServer)
		return false
	}
	status := strings.ToLower(strings.TrimSpace(generation.Status))
	switch status {
	case string(commontypes.AIGatewayAsyncGenerationStatusCompleted):
		return true
	case string(commontypes.AIGatewayAsyncGenerationStatusFailed):
		message := "video generation failed"
		if failReason := strings.TrimSpace(generation.FailReason); failReason != "" {
			message += ": " + failReason
		}
		writeVideoAPIError(c, http.StatusBadRequest, videoErrorFailed, message, types.ErrTypeInvalidRequest)
	case string(commontypes.AIGatewayAsyncGenerationStatusCancelled):
		writeVideoAPIError(c, http.StatusBadRequest, videoErrorCancelled, "video generation was cancelled", types.ErrTypeInvalidRequest)
	default:
		message := "video generation is not completed"
		if status != "" {
			message += fmt.Sprintf(", current status is %q", status)
		}
		writeVideoAPIError(c, http.StatusBadRequest, videoErrorNotReady, message, types.ErrTypeInvalidRequest)
	}
	return false
}

func videoDownloadURL(providerMetadata map[string]any) string {
	downloadURL, _ := providerMetadata["download_url"].(string)
	return strings.TrimSpace(downloadURL)
}

type videoGenerationTarget struct {
	generation  *database.AIGeneration
	modelTarget *resolvedModelTarget
}

func (h *OpenAIHandlerImpl) resolveVideoGenerationRequest(c *gin.Context, ctx context.Context, nsUUID, videoID string) (*videoGenerationTarget, bool) {
	generation, modelTarget, err := h.resolveAIGenerationTarget(c, ctx, nsUUID, videoID, c.Request.Header)
	if err != nil {
		handleAIGenerationError(c, err)
		return nil, false
	}
	return &videoGenerationTarget{
		generation:  generation,
		modelTarget: modelTarget,
	}, true
}

func (h *OpenAIHandlerImpl) videoAdapterForGeneration(c *gin.Context, target *videoGenerationTarget) (text2video.T2VAdapter, bool) {
	adapter := h.t2vRegistry.GetAdapter(target.modelTarget.Model)
	if adapter == nil {
		writeVideoAPIError(c, http.StatusBadRequest, types.ErrCodeUnsupportedModel, fmt.Sprintf("no video adapter for model '%s'", target.generation.ModelID), types.ErrTypeInvalidRequest)
		return nil, false
	}
	return adapter, true
}

func newVideoReverseProxy(c *gin.Context, ctx context.Context, modelTarget *resolvedModelTarget, opts ...proxy.ReverseProxyOption) (proxy.ReverseProxy, bool) {
	if err := applyModelAuthHeadersToRequest(c.Request, modelTarget.Model); err != nil {
		slog.WarnContext(ctx, "invalid auth head", slog.String("model", modelTarget.ModelName), slog.Any("error", err))
	}

	rp, err := newArchiveProxy(modelTarget.Target, opts...)
	if err != nil {
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, fmt.Errorf("failed to create reverse proxy:%w", err).Error(), types.ErrTypeServer)
		return nil, false
	}
	return rp, true
}

func providerResourceID(generation *database.AIGeneration) string {
	if generation.ProviderResourceID != "" {
		return generation.ProviderResourceID
	}
	return generation.ResourceID
}

func (h *OpenAIHandlerImpl) fetchVideoRetrieveResponse(c *gin.Context, ctx context.Context, target *videoGenerationTarget, adapter text2video.T2VAdapter, rp proxy.ReverseProxy) (*videoProxyCapture, *text2video.ProviderResponse, bool) {
	providerReq, ok := buildVideoRetrieveRequest(c, ctx, adapter, target)
	if !ok {
		return nil, nil, false
	}

	capture := newVideoProxyCapture()
	rp.ServeHTTP(capture, applyVideoProviderRequest(c.Request, providerReq), providerReq.Path, target.modelTarget.Host)
	if capture.StatusCode() >= http.StatusBadRequest {
		return capture, nil, true
	}

	videoProviderResp, err := adapter.ParseRetrieveResponse(ctx, capture.Body())
	if err != nil {
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, "failed to parse downstream video response: "+err.Error(), types.ErrTypeServer)
		return nil, nil, false
	}
	h.updateVideoGenerationFromRetrieve(ctx, target.generation, videoProviderResp)
	return capture, videoProviderResp, true
}

func buildVideoRetrieveRequest(c *gin.Context, ctx context.Context, adapter text2video.T2VAdapter, target *videoGenerationTarget) (*text2video.ProviderRequest, bool) {
	providerReq, err := adapter.BuildRetrieveRequest(ctx, target.modelTarget.Model, providerResourceID(target.generation), target.generation.ProviderMetadata)
	if err != nil {
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, err.Error(), types.ErrTypeServer)
		return nil, false
	}
	return providerReq, true
}

func (h *OpenAIHandlerImpl) updateVideoGenerationFromRetrieve(ctx context.Context, generation *database.AIGeneration, videoProviderResp *text2video.ProviderResponse) {
	if videoProviderResp == nil || videoProviderResp.Video == nil || h.aiGenerationStore == nil {
		return
	}
	oldStatus := generation.Status
	updateVideoGenerationTaskFields(generation, videoProviderResp.Video)
	generation.ProviderMetadata = text2video.MergeProviderMetadata(generation.ProviderMetadata, videoProviderResp.ProviderMetadata)
	won, updateErr := h.aiGenerationStore.UpdateWithStatus(ctx, *generation, oldStatus)
	if updateErr != nil {
		slog.WarnContext(ctx, "failed to update video generation status", slog.Any("error", updateErr), slog.String("video_id", generation.ResourceID))
	} else if !won {
		slog.WarnContext(ctx, "video generation status already changed by another process", slog.String("video_id", generation.ResourceID))
	}
}

func updateVideoGenerationTaskFields(generation *database.AIGeneration, video *types.VideoObject) {
	if generation == nil || video == nil {
		return
	}
	now := time.Now()
	generation.Status = video.Status
	if video.Progress != nil {
		generation.Progress = strconv.FormatFloat(*video.Progress, 'f', -1, 64)
	}
	if video.Error != nil {
		generation.FailReason = strings.TrimSpace(video.Error.Message)
	}
	if strings.EqualFold(strings.TrimSpace(video.Status), string(commontypes.AIGatewayAsyncGenerationStatusInProgress)) && generation.StartedAt == nil {
		generation.StartedAt = &now
	}
	if isTerminalVideoStatus(video.Status) && generation.FinishedAt == nil {
		generation.FinishedAt = &now
	}
}

func buildVideoContentRequest(c *gin.Context, ctx context.Context, adapter text2video.T2VAdapter, target *videoGenerationTarget) (*text2video.ProviderRequest, bool) {
	providerReq, err := adapter.BuildContentRequest(ctx, target.modelTarget.Model, providerResourceID(target.generation), target.generation.ProviderMetadata)
	if err != nil {
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, err.Error(), types.ErrTypeServer)
		return nil, false
	}
	return providerReq, true
}

func (h *OpenAIHandlerImpl) resolveVideoContentDownload(c *gin.Context, ctx context.Context, target *videoGenerationTarget, adapter text2video.T2VAdapter, rp proxy.ReverseProxy, providerReq *text2video.ProviderRequest) (*text2video.ContentResponse, bool) {
	contentResp, ok := h.fetchAndPersistVideoContentResponse(c, ctx, target, adapter, rp, providerReq)
	if !ok {
		return nil, false
	}
	if contentResp.DownloadURL == "" && len(contentResp.ProviderMetadata) > 0 {
		nextProviderReq, ok := buildVideoContentRequest(c, ctx, adapter, target)
		if !ok {
			return nil, false
		}
		if nextProviderReq.Path != providerReq.Path {
			contentResp, ok = h.fetchAndPersistVideoContentResponse(c, ctx, target, adapter, rp, nextProviderReq)
			if !ok {
				return nil, false
			}
		}
	}
	if contentResp.DownloadURL == "" {
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, "provider response did not include a video download url", types.ErrTypeServer)
		return nil, false
	}
	return contentResp, true
}

func (h *OpenAIHandlerImpl) fetchAndPersistVideoContentResponse(c *gin.Context, ctx context.Context, target *videoGenerationTarget, adapter text2video.T2VAdapter, rp proxy.ReverseProxy, providerReq *text2video.ProviderRequest) (*text2video.ContentResponse, bool) {
	contentResp, upstreamErr, err := fetchVideoContentResponse(ctx, adapter, rp, c.Request, providerReq, target.modelTarget.Host)
	if upstreamErr != nil {
		copyProxyResponse(c, upstreamErr.Header(), upstreamErr.StatusCode(), upstreamErr.Body())
		return nil, false
	}
	if err != nil {
		writeVideoAPIError(c, http.StatusInternalServerError, types.ErrCodeInternal, err.Error(), types.ErrTypeServer)
		return nil, false
	}
	h.updateVideoGenerationMetadata(ctx, target.generation, contentResp.ProviderMetadata)
	return contentResp, true
}

func (h *OpenAIHandlerImpl) updateVideoGenerationMetadata(ctx context.Context, generation *database.AIGeneration, providerMetadata map[string]any) {
	if len(providerMetadata) == 0 || h.aiGenerationStore == nil {
		return
	}
	generation.ProviderMetadata = text2video.MergeProviderMetadata(generation.ProviderMetadata, providerMetadata)
	if updateErr := h.aiGenerationStore.UpdateProviderMetadata(ctx, generation.ID, generation.ProviderMetadata); updateErr != nil {
		slog.WarnContext(ctx, "failed to update video generation metadata", slog.Any("error", updateErr), slog.String("video_id", generation.ResourceID))
	}
}

func fetchVideoContentResponse(ctx context.Context, adapter text2video.T2VAdapter, rp proxy.ReverseProxy, req *http.Request, providerReq *text2video.ProviderRequest, host string) (*text2video.ContentResponse, *videoProxyCapture, error) {
	capture := newVideoProxyCapture()
	rp.ServeHTTP(capture, applyVideoProviderRequest(req, providerReq), providerReq.Path, host)
	if capture.StatusCode() >= http.StatusBadRequest {
		return nil, capture, nil
	}
	contentResp, err := adapter.ParseContentResponse(ctx, capture.Body())
	if err != nil {
		return nil, nil, err
	}
	return contentResp, nil, nil
}

func validateVideoJSONInputReference(req types.VideoGenerationRequest) error {
	if req.InputReference == nil {
		return nil
	}
	if req.InputReference.IsZero() {
		return fmt.Errorf("input_reference must include file_id or image_url")
	}
	return nil
}

func validateVideoMultipartInputReference(form *multipart.Form) error {
	if form == nil {
		return nil
	}
	files := form.File["input_reference"]
	if len(files) == 0 {
		return nil
	}
	if len(files) > 1 {
		return fmt.Errorf("input_reference only supports one uploaded file")
	}
	contentType, err := sniffMultipartFileContentType(files[0])
	if err != nil {
		return fmt.Errorf("read input_reference: %w", err)
	}
	switch contentType {
	case "image/jpeg", "image/png", "image/webp":
		return nil
	default:
		return fmt.Errorf("unsupported input_reference content type %q", contentType)
	}
}

const maxVideoAudioReferenceBytes int64 = 100 << 20

func validateVideoMultipartAudio(form *multipart.Form) error {
	if form == nil {
		return nil
	}
	files := form.File["audio"]
	if len(files) > 2 {
		return fmt.Errorf("audio supports at most two uploaded files")
	}
	for _, file := range files {
		if file == nil {
			return fmt.Errorf("audio file header is nil")
		}
		if file.Size <= 0 {
			return fmt.Errorf("audio file cannot be empty")
		}
		if file.Size > maxVideoAudioReferenceBytes {
			return fmt.Errorf("audio file exceeds %d bytes", maxVideoAudioReferenceBytes)
		}
		contentType, err := sniffMultipartFileContentType(file)
		if err != nil {
			return fmt.Errorf("read audio: %w", err)
		}
		switch contentType {
		case "audio/mpeg", "audio/mp3", "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave":
		default:
			return fmt.Errorf("unsupported audio content type %q", contentType)
		}
	}
	return nil
}

func sniffMultipartFileContentType(fileHeader *multipart.FileHeader) (string, error) {
	if fileHeader == nil {
		return "", fmt.Errorf("file header is nil")
	}
	if contentType := strings.TrimSpace(fileHeader.Header.Get("Content-Type")); contentType != "" {
		contentType = strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
		if contentType != "application/octet-stream" {
			return contentType, nil
		}
	}
	file, err := fileHeader.Open()
	if err != nil {
		return "", err
	}
	defer file.Close()

	buf := make([]byte, 512)
	n, err := file.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.ToLower(http.DetectContentType(buf[:n])), nil
}

func validateVideoAdapterCompatibility(req types.VideoGenerationRequest, isMultipart bool, hasMultipartInputReference bool, multipartAudioCount int, caps text2video.Capabilities) error {
	if multipartAudioCount > 0 && !caps.SupportsAudioReference {
		return fmt.Errorf("selected model does not support audio-guided video generation")
	}
	if caps.RequiresAudioReference && multipartAudioCount == 0 {
		return fmt.Errorf("selected model requires at least one audio file")
	}
	if caps.MaxAudioReferences > 0 && multipartAudioCount > caps.MaxAudioReferences {
		return fmt.Errorf("selected model supports at most %d audio files", caps.MaxAudioReferences)
	}
	if req.InputReference == nil && !isMultipart {
		return nil
	}
	if isMultipart {
		if !hasMultipartInputReference {
			return nil
		}
		if !caps.SupportsImageReference || !caps.SupportsMultipartInputReference {
			return fmt.Errorf("selected model does not support multipart input_reference")
		}
		return nil
	}
	if req.InputReference == nil {
		return nil
	}
	if !caps.SupportsImageReference {
		return fmt.Errorf("selected model does not support image-guided video generation")
	}
	switch {
	case req.InputReference.FileID != "":
		if !caps.SupportsJSONFileID {
			return fmt.Errorf("selected model does not support input_reference.file_id")
		}
	case req.InputReference.ImageURL != "":
		if !caps.SupportsJSONImageURL {
			return fmt.Errorf("selected model does not support input_reference.image_url")
		}
	default:
		return fmt.Errorf("input_reference must include file_id or image_url")
	}
	return nil
}

type aiGenerationError struct {
	Status   int
	APIError types.Error
	Cause    error
}

func (e *aiGenerationError) Error() string {
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return e.APIError.Message
}

func (h *OpenAIHandlerImpl) resolveAIGenerationTarget(c *gin.Context, ctx context.Context, nsUUID, videoID string, headers http.Header) (*database.AIGeneration, *resolvedModelTarget, error) {
	if strings.TrimSpace(videoID) == "" {
		return nil, nil, &aiGenerationError{
			Status: http.StatusBadRequest,
			APIError: types.Error{
				Code:    types.ErrCodeInvalidRequest,
				Message: "video id cannot be empty",
				Type:    types.ErrTypeInvalidRequest,
			},
		}
	}
	if h.aiGenerationStore == nil {
		return nil, nil, &aiGenerationError{
			Status: http.StatusInternalServerError,
			APIError: types.Error{
				Code:    types.ErrCodeInternal,
				Message: "ai generation store not configured",
				Type:    types.ErrTypeServer,
			},
		}
	}
	generation, err := h.aiGenerationStore.FindByResourceID(ctx, database.AIGenerationResourceTypeVideo, videoID)
	if err != nil {
		return nil, nil, &aiGenerationError{
			Status: http.StatusNotFound,
			APIError: types.Error{
				Code:    types.ErrCodeNotFound,
				Message: "video not found",
				Type:    types.ErrTypeInvalidRequest,
			},
			Cause: err,
		}
	}
	if generation.OwnerUUID != nsUUID {
		return nil, nil, &aiGenerationError{
			Status: http.StatusNotFound,
			APIError: types.Error{
				Code:    types.ErrCodeNotFound,
				Message: "video not found",
				Type:    types.ErrTypeInvalidRequest,
			},
		}
	}
	target, err := h.resolveModelTarget(resolveModelTargetReq{C: c, ModelID: generation.ModelID, Headers: headers})
	if err != nil {
		return nil, nil, err
	}
	return generation, target, nil
}

func handleAIGenerationError(c *gin.Context, err error) {
	var generationErr *aiGenerationError
	if errors.As(err, &generationErr) {
		c.JSON(generationErr.Status, gin.H{"error": generationErr.APIError})
		return
	}
	handleModelTargetError(c, c.Request.Context(), "", "failed to resolve ai video generation target", err)
}

func applyVideoProviderRequest(req *http.Request, providerReq *text2video.ProviderRequest) *http.Request {
	if providerReq == nil {
		return req
	}
	cloned := req.Clone(req.Context())
	if providerReq.Method != "" {
		cloned.Method = providerReq.Method
	}
	if providerReq.Query != nil {
		cloned.URL.RawQuery = providerReq.Query.Encode()
	}
	if providerReq.Body != nil {
		cloned.Body = io.NopCloser(bytes.NewReader(providerReq.Body))
		cloned.ContentLength = int64(len(providerReq.Body))
	}
	if providerReq.ContentType != "" {
		cloned.Header.Set("Content-Type", providerReq.ContentType)
	}
	return cloned
}

func streamVideoDownloadURL(c *gin.Context, downloadURL string) {
	parsed, err := url.Parse(downloadURL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{
			Code:    types.ErrCodeInternal,
			Message: err.Error(),
			Type:    types.ErrTypeServer,
		}})
		return
	}
	target := parsed.Scheme + "://" + parsed.Host
	if parsed.RawQuery != "" {
		// Pass provider-generated signed query parameters on the proxy target
		// so ReverseProxy strips caller auth query params without stripping
		// provider download credentials (which may include jwt / jwt_token).
		target += "?" + parsed.RawQuery
	}
	rp, err := newArchiveProxy(target)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{
			Code:    types.ErrCodeInternal,
			Message: err.Error(),
			Type:    types.ErrTypeServer,
		}})
		return
	}

	// Clear any upstream auth headers carried on c.Request.Context() from an
	// earlier provider API call so signed download URLs never receive model
	// upstream credentials.
	req := c.Request.Clone(types.WithUpstreamAuthHeaders(c.Request.Context(), nil))
	req.Method = http.MethodGet
	req.URL.Path = parsed.Path
	req.URL.RawPath = parsed.RawPath
	req.URL.RawQuery = ""
	req.Body = nil
	req.ContentLength = 0
	downloadHeaders := make(http.Header)
	for _, name := range []string{"Accept", "Range", "If-Range", "If-None-Match", "If-Modified-Since", "User-Agent"} {
		if values := req.Header.Values(name); len(values) > 0 {
			downloadHeaders[name] = append([]string(nil), values...)
		}
	}
	req.Header = downloadHeaders

	rp.ServeHTTP(videoStreamingWriter{w: c.Writer}, req, parsed.Path, parsed.Host)
}

func newGatewayResourceID() string {
	return "video_" + strings.ReplaceAll(uuid.NewString(), "-", "")
}

func replaceVideoResponseID(body []byte, videoID string) []byte {
	if videoID == "" || len(body) == 0 {
		return body
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body
	}
	if _, ok := payload["id"]; !ok {
		return body
	}
	payload["id"] = videoID
	rewritten, err := json.Marshal(payload)
	if err != nil {
		return body
	}
	return rewritten
}

func normalizeVideoResponseBody(adapter text2video.T2VAdapter, body []byte, videoResp *types.VideoObject, videoID string) []byte {
	if adapter == nil || adapter.Name() == "openai-compatible" {
		return replaceVideoResponseID(body, videoID)
	}
	if videoResp == nil {
		return body
	}
	normalized := *videoResp
	normalized.ID = videoID
	if normalized.Object == "" {
		normalized.Object = "video"
	}
	rewritten, err := json.Marshal(normalized)
	if err != nil {
		return body
	}
	return rewritten
}

type videoProxyCapture struct {
	header     http.Header
	body       bytes.Buffer
	statusCode int
}

func newVideoProxyCapture() *videoProxyCapture {
	return &videoProxyCapture{
		header:     http.Header{},
		statusCode: http.StatusOK,
	}
}

func (w *videoProxyCapture) Header() http.Header {
	return w.header
}

func (w *videoProxyCapture) WriteHeader(statusCode int) {
	w.statusCode = statusCode
}

func (w *videoProxyCapture) Write(data []byte) (int, error) {
	return w.body.Write(data)
}

func (w *videoProxyCapture) StatusCode() int {
	return w.statusCode
}

func (w *videoProxyCapture) Body() []byte {
	return w.body.Bytes()
}

type videoStreamingWriter struct {
	w gin.ResponseWriter
}

func (w videoStreamingWriter) Header() http.Header {
	return w.w.Header()
}

func (w videoStreamingWriter) WriteHeader(statusCode int) {
	w.w.WriteHeader(statusCode)
}

func (w videoStreamingWriter) Write(data []byte) (int, error) {
	return w.w.Write(data)
}

func (w videoStreamingWriter) Flush() {
	w.w.Flush()
}

func copyProxyResponse(c *gin.Context, header http.Header, statusCode int, body []byte) {
	for key := range c.Writer.Header() {
		c.Writer.Header().Del(key)
	}
	for key, values := range header {
		for _, value := range values {
			c.Writer.Header().Add(key, value)
		}
	}
	c.Writer.Header().Del("Content-Length")
	c.Status(statusCode)
	_, _ = c.Writer.Write(body)
}
