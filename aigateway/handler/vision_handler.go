package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component/adapter/vision"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/http/response/wrapper"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/proxy"
	commontrace "opencsg.com/csghub-server/common/utils/trace"
)

// responseFinalizer is what dispatch hands to the reverse proxy and finalizes
// afterwards. The proxy only requires http.ResponseWriter, and both vision
// endpoints are non-streaming JSON, so Hijack/Flush/CloseNotify are deliberately
// not part of the contract.
type responseFinalizer interface {
	http.ResponseWriter
	Finalize() error
	StatusCode() int
}

// taskDescriptor collapses every task-specific step into one value. Adding a
// task (depth, classification, ...) means adding a descriptor, an adapter and a
// type; dispatch itself never branches on the task.
type taskDescriptor struct {
	Task types.TaskKind
	// Parse performs syntax/range validation only (it cannot see the adapter)
	// and returns *types.DetectionRequest or *types.SegmentationRequest.
	Parse func(*multipart.Form) (any, error)
	// Validate performs adapter-dependent validation. The closure asserts the
	// sub-interface and checks RequiresLabels()/Modes(): a parameter error is a
	// plain error (400), a failed assertion returns vision.ErrAdapterMismatch
	// (500, because it is a descriptor/registry wiring bug).
	Validate func(vision.Adapter, any) error
	// Build maps the parsed request plus the uploaded bytes to the upstream
	// request and returns body + content type, because a multipart boundary can
	// only travel with the body. The bytes are passed explicitly so the public
	// request types stay transport-agnostic.
	Build func(vision.Adapter, any, []byte) ([]byte, string, error)
	// NewOptions fills the response field sources from the parsed request.
	NewOptions func(any, string) *vision.ResponseOptions
	NewCounter func() *token.VisionUsageCounter
	NewWrapper func(gin.ResponseWriter, vision.Adapter, *token.VisionUsageCounter, *vision.ResponseOptions) responseFinalizer
}

// VisionHandlerImpl extends OpenAIHandlerImpl to serve /v1/detections and
// /v1/segmentations through the three-stage pipeline (Extract → Plan → Execute).
type VisionHandlerImpl struct {
	*OpenAIHandlerImpl
	visionPipeline *visionPipelineHandler
	orchestrator   *plan.Orchestrator
}

func NewVisionHandler(openai *OpenAIHandlerImpl) *VisionHandlerImpl {
	h := &VisionHandlerImpl{
		OpenAIHandlerImpl: openai,
		visionPipeline: &visionPipelineHandler{
			handler:  openai,
			registry: vision.NewRegistry(),
		},
	}
	h.orchestrator = newOrchestrator(openai)
	return h
}

// Detect handles POST /v1/detections.
// @Summary      Zero-shot object detection
// @Description  Detect objects in an image from text labels (Grounding DINO / OWLv2)
// @Tags         AIGateway
// @Accept       multipart/form-data
// @Produce      json
// @Param        model formData string true "Model ID"
// @Param        file formData file true "Image file (png/jpeg/webp/bmp/tiff)"
// @Param        labels formData string false "Comma-separated labels, required for zero-shot models, e.g. cat,dog"
// @Param        box_threshold formData number false "Box confidence threshold, 0-1, default 0.3"
// @Param        text_threshold formData number false "Text confidence threshold, 0-1, default 0.25"
// @Param        max_boxes formData int false "Maximum boxes, 1-500, default 100"
// @Param        raw_response formData bool false "Include the upstream raw JSON in raw_result"
// @Success      200  {object}  types.DetectionResponse "OK"
// @Failure      400  {object}  error "Bad request"
// @Failure      500  {object}  error "Internal server error"
// @Router       /v1/detections [post]
func (h *VisionHandlerImpl) Detect(c *gin.Context) {
	pipeline := visionTaskPipeline{handler: h.visionPipeline, descriptor: detectionDescriptor}
	h.orchestrator.Dispatch(c, pipeline, pipeline)
}

// Segment handles POST /v1/segmentations.
// @Summary      Automatic image segmentation
// @Description  Generate masks for the whole image (SAM). Interactive point/box prompts are not supported yet.
// @Tags         AIGateway
// @Accept       multipart/form-data
// @Produce      json
// @Param        model formData string true "Model ID"
// @Param        file formData file true "Image file (png/jpeg/webp/bmp/tiff)"
// @Param        mode formData string false "Segmentation mode, only auto in this release"
// @Param        max_masks formData int false "Maximum masks: rle 1-500 (default 100), png 1-50 (default 50)"
// @Param        mask_format formData string false "Mask encoding: rle or png, default rle"
// @Param        raw_response formData bool false "Include the upstream raw JSON in raw_result"
// @Success      200  {object}  types.SegmentationResponse "OK"
// @Failure      400  {object}  error "Bad request"
// @Failure      500  {object}  error "Internal server error"
// @Router       /v1/segmentations [post]
func (h *VisionHandlerImpl) Segment(c *gin.Context) {
	pipeline := visionTaskPipeline{handler: h.visionPipeline, descriptor: segmentationDescriptor}
	h.orchestrator.Dispatch(c, pipeline, pipeline)
}

// visionTaskPipeline binds one descriptor to the pipeline phases.
type visionTaskPipeline struct {
	handler    *visionPipelineHandler
	descriptor *taskDescriptor
}

var (
	_ plan.MetadataExtractor = visionTaskPipeline{}
	_ plan.ProtocolHandler   = visionTaskPipeline{}
)

type visionPipelineHandler struct {
	handler  *OpenAIHandlerImpl
	registry *vision.Registry
}

// visionParsedBody carries the parsed request and the uploaded file header
// through the pipeline phases.
type visionParsedBody struct {
	Req        any
	FileHeader *multipart.FileHeader
}

// HasMultimodalContent implements types.MultimodalContentProvider: vision
// requests carry image files, so capacity admission skips the text TPM estimate.
func (b *visionParsedBody) HasMultimodalContent() bool { return true }

// --- Phase 1: Extract ---

func (p visionTaskPipeline) Extract(c *gin.Context) (*types.RequestMetadata, error) {
	return p.handler.extract(c, p.descriptor)
}

func (h *visionPipelineHandler) extract(c *gin.Context, descriptor *taskDescriptor) (*types.RequestMetadata, error) {
	username := httpbase.GetCurrentUser(c)
	nsUUID := httpbase.GetCurrentNamespaceUUID(c)

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxOCRRequestSize)
	if err := c.Request.ParseMultipartForm(maxOCRMultipartMemory); err != nil {
		writeVisionBadRequest(c, "invalid multipart form: "+err.Error())
		return nil, err
	}
	form := c.Request.MultipartForm
	if form == nil {
		writeVisionBadRequest(c, "request must be multipart/form-data")
		return nil, fmt.Errorf("request must be multipart/form-data")
	}

	modelID := strings.TrimSpace(firstMultipartValue(form, "model"))
	if modelID == "" {
		writeVisionBadRequest(c, types.MsgModelEmpty)
		return nil, fmt.Errorf("model cannot be empty")
	}

	files := form.File["file"]
	if len(files) == 0 {
		writeVisionBadRequest(c, "File cannot be empty")
		return nil, fmt.Errorf("file cannot be empty")
	}
	if len(files) > 1 {
		writeVisionBadRequest(c, "Only one file is allowed")
		return nil, fmt.Errorf("only one file is allowed")
	}
	fileHeader := files[0]

	contentType := strings.ToLower(strings.TrimSpace(fileHeader.Header.Get("Content-Type")))
	if _, allowed := visionAllowedContentTypes[contentType]; !allowed {
		writeVisionBadRequest(c, fmt.Sprintf("Unsupported file content type: %s", contentType))
		return nil, fmt.Errorf("unsupported content type %q", contentType)
	}
	if fileHeader.Size > maxOCRFileSize {
		writeVisionBadRequest(c, "File size exceeds the 20MB limit")
		return nil, fmt.Errorf("file size %d exceeds limit %d", fileHeader.Size, maxOCRFileSize)
	}
	// An empty upload is a request error, not an upstream failure: reject it
	// here so it does not reach adapter Build (which would map to a 500) and
	// does not consume model resolution or capacity admission.
	if fileHeader.Size == 0 {
		writeVisionBadRequest(c, "File is empty")
		return nil, fmt.Errorf("file is empty")
	}

	parsed, err := descriptor.Parse(form)
	if err != nil {
		writeVisionBadRequest(c, err.Error())
		return nil, err
	}

	return &types.RequestMetadata{
		Protocol:      string(types.ProtocolChat),
		Task:          string(descriptor.Task),
		Model:         modelID,
		TenantID:      nsUUID,
		UserID:        username,
		PriorityScope: httpbase.GetAPIKeyPriorityScope(c),
		Streaming:     false,
		Headers:       c.Request.Header,
		ParsedBody:    &visionParsedBody{Req: parsed, FileHeader: fileHeader},
	}, nil
}

// --- Phase 3: Execute ---

func (p visionTaskPipeline) Execute(c *gin.Context, meta *types.RequestMetadata, requestPlan *types.RequestPlan) error {
	return p.handler.execute(c, meta, requestPlan, p.descriptor)
}

func (h *visionPipelineHandler) execute(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, descriptor *taskDescriptor) error {
	ctx := c.Request.Context()
	nsUUID := meta.TenantID
	requestID := commontrace.GetTraceIDInGinContext(c)

	if pt := plan.GetPreflightTracer(c); pt != nil {
		pt.SetTargetModel(meta.Model, p.ModelTarget)
		pt.End()
		plan.SetPreflightTracer(c, nil)
	}

	mt := p.ModelTarget
	parsedBody, ok := meta.ParsedBody.(*visionParsedBody)
	if !ok {
		writeVisionServerError(c, "invalid parsed body")
		return fmt.Errorf("invalid parsed body type %T", meta.ParsedBody)
	}
	parsed := parsedBody.Req
	fileHeader := parsedBody.FileHeader

	adapter, ok := h.registry.Get(descriptor.Task, mt.Model)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code:    types.ErrCodeUnsupportedModel,
			Message: fmt.Sprintf("model '%s' does not support task %s; the deployment may lack the %s task tag, rebuild it to pick the tag up", meta.Model, descriptor.Task, descriptor.Task),
			Type:    types.ErrTypeInvalidRequest,
		}})
		return nil
	}
	// The adapter selection log is the only reliable signal when
	// model.RuntimeFramework is empty or the wrong adapter is picked.
	slog.InfoContext(ctx, "vision adapter selected",
		slog.String("adapter", adapter.Name()),
		slog.String("model", meta.Model),
		slog.String("runtime_framework", mt.Model.RuntimeFramework),
		slog.String("task", string(descriptor.Task)))

	if err := descriptor.Validate(adapter, parsed); err != nil {
		if errors.Is(err, vision.ErrAdapterMismatch) {
			writeVisionServerError(c, err.Error())
			return nil
		}
		writeVisionBadRequest(c, err.Error())
		return nil
	}

	traceCtx, generationRecorder := h.handler.startModalGenerationTrace(ctx, modalTraceStartInput{
		API:           c.FullPath(),
		OperationName: modalTraceOperationGenerateContent,
		OutputType:    modalTraceOutputText,
		RequestID:     requestID,
		NSUUID:        nsUUID,
		ModelID:       meta.Model,
		ModelTarget: &resolvedModelTarget{
			Model: mt.Model, Upstream: mt.Upstream, Target: mt.Target, Host: mt.Host, ModelName: mt.ModelName,
		},
		Metadata: map[string]any{
			"aigateway.vision.task": string(descriptor.Task),
		},
	})
	ctx = traceCtx
	c.Request = c.Request.WithContext(traceCtx)

	fileBytes, err := readOCRUpload(fileHeader)
	if err != nil {
		finishModalGenerationTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		slog.ErrorContext(ctx, "failed to read vision upload", slog.Any("error", err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{
			Code: types.ErrCodeInternal, Message: "failed to read uploaded file", Type: types.ErrTypeServer,
		}})
		return nil
	}

	bodyBytes, contentType, err := descriptor.Build(adapter, parsed, fileBytes)
	if err != nil {
		finishModalGenerationTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		slog.ErrorContext(ctx, "failed to build vision upstream request", slog.Any("error", err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{
			Code: types.ErrCodeInternal, Message: err.Error(), Type: types.ErrTypeServer,
		}})
		return nil
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	c.Request.ContentLength = int64(len(bodyBytes))
	c.Request.Header.Set("Content-Type", contentType)
	c.Request.Header.Del("Content-Length")

	if err := applyModelAuthHeaders(c.Request.Header, mt.Model); err != nil {
		slog.WarnContext(ctx, "invalid auth head", slog.String("model", mt.ModelName), slog.Any("error", err))
	}

	rp, err := newArchiveProxy(mt.Target, proxy.WithoutAcceptEncoding())
	if err != nil {
		finishModalGenerationTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		slog.ErrorContext(ctx, "failed to create reverse proxy", slog.Any("error", err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{
			Code: types.ErrCodeInternal, Message: types.MsgInternalError, Type: types.ErrTypeServer,
		}})
		return nil
	}

	proxyToApi := adapter.EndpointPath(descriptor.Task)
	if mt.Model.Endpoint != "" {
		uri, err := url.ParseRequestURI(mt.Model.Endpoint)
		if err != nil {
			slog.WarnContext(ctx, "endpoint has wrong struct", slog.String("model", mt.ModelName))
		} else if uri.Path != "" && uri.Path != "/" {
			proxyToApi = uri.Path
		}
	}

	slog.InfoContext(ctx, "proxy vision request to model endpoint",
		slog.Any("target", mt.Target), slog.Any("host", mt.Host),
		slog.Any("user", meta.UserID), slog.Any("model_id", meta.Model),
		slog.String("task", string(descriptor.Task)))

	counter := descriptor.NewCounter()
	opts := descriptor.NewOptions(parsed, meta.Model)
	w := descriptor.NewWrapper(c.Writer, adapter, counter, opts)
	proxyErr := rp.(proxy.ErrorReportingReverseProxy).ServeHTTPWithError(w, c.Request, proxyToApi, mt.Host)

	// The wrapper buffers the upstream body, so nothing has reached the client
	// yet. A proxy error means the transfer was interrupted: finalize would
	// write the truncated body as a successful response, so replace it with a
	// gateway error instead.
	if proxyErr != nil {
		slog.WarnContext(ctx, "vision proxy interrupted", slog.Any("error", proxyErr))
		finishModalGenerationTraceWithError(generationRecorder, proxyErr, types.TraceErrUpstreamError)
		writeVisionProxyError(c)
		return nil
	}

	if err := w.Finalize(); err != nil {
		finishModalGenerationTraceWithError(generationRecorder, err, types.TraceErrUpstreamError)
		slog.ErrorContext(ctx, "failed to finalize vision response", slog.Any("error", err))
		return nil
	}

	// The Gin context is pooled and reused once the handler returns, so the
	// API key ID must be read synchronously here; reading it inside the
	// goroutine could attribute this request's usage to a later request's
	// API key.
	tokenID := httpbase.GetCurrentTokenID(c)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.ErrorContext(ctx, "panic in vision usage recording", slog.Any("panic", r))
			}
		}()
		usageCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()

		var usage *token.Usage
		if isSuccessfulStatus(w.StatusCode()) {
			var usageErr error
			usage, usageErr = counter.Usage(usageCtx)
			if usageErr != nil {
				slog.ErrorContext(usageCtx, "failed to get vision usage", slog.Any("error", usageErr))
			}
		}
		if generationRecorder != nil {
			recordModalGenerationTraceCompletion(modalTraceCompletionInput{
				Recorder:   generationRecorder,
				Provider:   mt.Model.Provider,
				Model:      mt.ModelName,
				Usage:      usage,
				StatusCode: w.StatusCode(),
			})
			generationRecorder.End()
		}

		if isSuccessfulStatus(w.StatusCode()) && usage != nil {
			if err := h.handler.openaiComponent.RecordUsageFromTokenUsage(usageCtx, nsUUID, mt.Model, mt.ModelName, usage, tokenID); err != nil {
				slog.ErrorContext(usageCtx, "failed to record vision usage", slog.Any("error", err))
			}
		}
	}()

	return nil
}

func (p visionTaskPipeline) HandlePlanError(c *gin.Context, meta *types.RequestMetadata, requestPlan *types.RequestPlan, err error) {
	if pt := plan.GetPreflightTracer(c); pt != nil {
		pt.RecordError(err, "plan_error")
		plan.SetPreflightTracer(c, nil)
	}

	frontendURL := ""
	if p.handler.handler.config != nil {
		frontendURL = p.handler.handler.config.Frontend.URL
	}
	handleOpenAIPlanError(c, meta, requestPlan, err, frontendURL)
}

// --- Request parsing ---

var visionAllowedContentTypes = map[string]struct{}{
	"image/png":  {},
	"image/jpeg": {},
	"image/webp": {},
	"image/bmp":  {},
	"image/tiff": {},
}

func writeVisionBadRequest(c *gin.Context, message string) {
	c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
		Code: types.ErrCodeInvalidRequest, Message: message, Type: types.ErrTypeInvalidRequest,
	}})
}

func writeVisionServerError(c *gin.Context, message string) {
	c.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{
		Code: types.ErrCodeInternal, Message: message, Type: types.ErrTypeServer,
	}})
}

// writeVisionProxyError renders a 502 for an interrupted upstream transfer.
// The proxy copied the upstream headers into the same header map, so a stale
// Content-Length would truncate this small JSON body.
func writeVisionProxyError(c *gin.Context) {
	h := c.Writer.Header()
	h.Del("Content-Length")
	h.Del("Content-Encoding")
	c.JSON(http.StatusBadGateway, gin.H{"error": types.Error{
		Code:    types.ErrCodeUpstreamResponse,
		Message: "the upstream response was interrupted before it completed",
		Type:    types.ErrTypeServer,
	}})
}

func parseDetectionRequest(form *multipart.Form) (any, error) {
	labels, err := parseVisionLabels(firstMultipartValue(form, "labels"))
	if err != nil {
		return nil, err
	}
	boxThreshold, err := parseOptionalFloat(form, "box_threshold", 0.3, 0, 1)
	if err != nil {
		return nil, err
	}
	textThreshold, err := parseOptionalFloat(form, "text_threshold", 0.25, 0, 1)
	if err != nil {
		return nil, err
	}
	maxBoxes, err := parseOptionalInt(form, "max_boxes", 100, 1, 500)
	if err != nil {
		return nil, err
	}
	return &types.DetectionRequest{
		Model:         strings.TrimSpace(firstMultipartValue(form, "model")),
		Labels:        labels,
		BoxThreshold:  boxThreshold,
		TextThreshold: textThreshold,
		MaxBoxes:      maxBoxes,
		RawResponse:   isTruthyMultipart(form, "raw_response"),
	}, nil
}

func parseSegmentationRequest(form *multipart.Form) (any, error) {
	if strings.TrimSpace(firstMultipartValue(form, "points")) != "" || strings.TrimSpace(firstMultipartValue(form, "boxes")) != "" {
		return nil, fmt.Errorf("%w: interactive segmentation with points/boxes is not supported yet", vision.ErrUnsupportedOption)
	}

	mode := strings.ToLower(strings.TrimSpace(firstMultipartValue(form, "mode")))
	if mode == "" {
		mode = "auto"
	}
	maskFormat := strings.ToLower(strings.TrimSpace(firstMultipartValue(form, "mask_format")))
	if maskFormat == "" {
		maskFormat = "rle"
	}
	if maskFormat != "rle" && maskFormat != "png" {
		return nil, fmt.Errorf("mask_format must be rle or png, got %q", maskFormat)
	}

	defaultMasks, maxMasks := 100, 500
	if maskFormat == "png" {
		defaultMasks, maxMasks = 50, 50
	}
	// Only when the client did not pass max_masks: lower the default for large
	// images so a 40MP request does not fail the image-side 32MB budget. An
	// explicit value is always honored (and range-checked) as given.
	if strings.TrimSpace(firstMultipartValue(form, "max_masks")) == "" {
		defaultMasks = segmentationMaxMasksDefault(form, maskFormat, defaultMasks)
	}
	maxMasksValue, err := parseOptionalInt(form, "max_masks", defaultMasks, 1, maxMasks)
	if err != nil {
		return nil, err
	}

	return &types.SegmentationRequest{
		Model:       strings.TrimSpace(firstMultipartValue(form, "model")),
		Mode:        mode,
		MaxMasks:    maxMasksValue,
		MaskFormat:  maskFormat,
		RawResponse: isTruthyMultipart(form, "raw_response"),
	}, nil
}

// segmentationMaxMasksDefault lowers the default mask count for large images so
// a 40MP request does not fail the image-side 32MB response budget. Values
// follow the plan (png 50/20/10, rle 100/50/20 by area) and stay provisional
// until the W4 smoke run records the real 40MP peaks. A header that cannot be
// read falls back to the static default: the runtime may still accept images
// that the Go decoders do not (for example JPEG-compressed TIFF).
func segmentationMaxMasksDefault(form *multipart.Form, maskFormat string, staticDefault int) int {
	width, height, err := uploadedImageResolution(form)
	if err != nil {
		slog.Warn("failed to read image header for max_masks default, using static default", slog.Any("error", err))
		return staticDefault
	}
	return segmentationMaxMasksForArea(int64(width)*int64(height), maskFormat)
}

// segmentationMaxMasksForArea maps the image area to the default mask count.
// png is base64-inlined and much larger per mask, so it gets lower defaults.
func segmentationMaxMasksForArea(area int64, maskFormat string) int {
	png := maskFormat == "png"
	switch {
	case area <= 8*1024*1024:
		if png {
			return 50
		}
		return 100
	case area <= 20*1024*1024:
		if png {
			return 20
		}
		return 50
	default:
		if png {
			return 10
		}
		return 20
	}
}

// maxImageHeaderBytes is enough for every header accepted by
// visionAllowedContentTypes; image.DecodeConfig never reads pixel data.
const maxImageHeaderBytes = 1 << 20

// uploadedImageResolution reads only the header of the uploaded file. It is
// used for the segmentation default and never rejects the request by itself.
func uploadedImageResolution(form *multipart.Form) (int, int, error) {
	files := form.File["file"]
	if len(files) == 0 {
		return 0, 0, fmt.Errorf("file is missing")
	}
	file, err := files[0].Open()
	if err != nil {
		return 0, 0, err
	}
	defer file.Close()

	buf := make([]byte, maxImageHeaderBytes)
	n, err := io.ReadFull(file, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return 0, 0, err
	}
	return imageResolution(buf[:n])
}

// parseVisionLabels splits the comma-separated labels, trims, drops empty
// entries and de-duplicates. It only performs the coarse gateway-side guard;
// exact token budgets are validated by the runtime with the model tokenizer.
func parseVisionLabels(raw string) ([]string, error) {
	seen := make(map[string]struct{})
	labels := make([]string, 0, 8)
	total := 0
	for _, part := range strings.Split(raw, ",") {
		label := strings.TrimSpace(part)
		if label == "" {
			continue
		}
		if _, ok := seen[label]; ok {
			continue
		}
		if len([]rune(label)) > 64 {
			return nil, fmt.Errorf("label %q is longer than 64 characters", label)
		}
		seen[label] = struct{}{}
		labels = append(labels, label)
		total += len([]rune(label))
	}
	if len(labels) > 100 {
		return nil, fmt.Errorf("too many labels: %d, at most 100 are allowed", len(labels))
	}
	if total > 1024 {
		return nil, fmt.Errorf("labels are too long: %d characters in total, at most 1024 are allowed", total)
	}
	return labels, nil
}

func parseOptionalFloat(form *multipart.Form, key string, defaultValue, min, max float64) (float64, error) {
	raw := strings.TrimSpace(firstMultipartValue(form, key))
	if raw == "" {
		return defaultValue, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a number, got %q", key, raw)
	}
	if math.IsNaN(value) {
		return 0, fmt.Errorf("%s must be a number, got %q", key, raw)
	}
	if value < min || value > max {
		return 0, fmt.Errorf("%s must be between %v and %v, got %v", key, min, max, value)
	}
	return value, nil
}

func parseOptionalInt(form *multipart.Form, key string, defaultValue, min, max int) (int, error) {
	raw := strings.TrimSpace(firstMultipartValue(form, key))
	if raw == "" {
		return defaultValue, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer, got %q", key, raw)
	}
	if value < min || value > max {
		return 0, fmt.Errorf("%s must be between %d and %d, got %d", key, min, max, value)
	}
	return value, nil
}

func isTruthyMultipart(form *multipart.Form, key string) bool {
	return strings.EqualFold(strings.TrimSpace(firstMultipartValue(form, key)), "true")
}

// --- Task descriptors ---

var detectionDescriptor = &taskDescriptor{
	Task:  types.TaskZeroShotObjectDetection,
	Parse: parseDetectionRequest,
	Validate: func(adapter vision.Adapter, parsed any) error {
		da, ok := adapter.(vision.DetectionAdapter)
		if !ok {
			return fmt.Errorf("%w: %s is not a detection adapter", vision.ErrAdapterMismatch, adapter.Name())
		}
		req, ok := parsed.(*types.DetectionRequest)
		if !ok {
			return fmt.Errorf("%w: unexpected parsed body %T", vision.ErrAdapterMismatch, parsed)
		}
		if da.RequiresLabels() && len(req.Labels) == 0 {
			return fmt.Errorf("labels is required for zero-shot object detection")
		}
		return nil
	},
	Build: func(adapter vision.Adapter, parsed any, fileBytes []byte) ([]byte, string, error) {
		da, ok := adapter.(vision.DetectionAdapter)
		if !ok {
			return nil, "", fmt.Errorf("%w: %s is not a detection adapter", vision.ErrAdapterMismatch, adapter.Name())
		}
		req, ok := parsed.(*types.DetectionRequest)
		if !ok {
			return nil, "", fmt.Errorf("%w: unexpected parsed body %T", vision.ErrAdapterMismatch, parsed)
		}
		return da.BuildUpstreamRequest(&vision.DetectionInput{
			FileBytes:     fileBytes,
			Filename:      "image",
			Labels:        req.Labels,
			BoxThreshold:  req.BoxThreshold,
			TextThreshold: req.TextThreshold,
			MaxBoxes:      req.MaxBoxes,
		})
	},
	NewOptions: func(parsed any, modelID string) *vision.ResponseOptions {
		req, _ := parsed.(*types.DetectionRequest)
		opts := &vision.ResponseOptions{ModelID: modelID}
		if req != nil {
			opts.RawResponse = req.RawResponse
		}
		return opts
	},
	NewCounter: func() *token.VisionUsageCounter {
		return token.NewVisionUsageCounter()
	},
	NewWrapper: func(w gin.ResponseWriter, adapter vision.Adapter, counter *token.VisionUsageCounter, opts *vision.ResponseOptions) responseFinalizer {
		da, ok := adapter.(vision.DetectionAdapter)
		if !ok {
			panic(fmt.Sprintf("descriptor/registry mismatch: %s is not a detection adapter", adapter.Name()))
		}
		return wrapper.NewVisionDetection(w, da, counter, opts)
	},
}

var segmentationDescriptor = &taskDescriptor{
	Task:  types.TaskMaskGeneration,
	Parse: parseSegmentationRequest,
	Validate: func(adapter vision.Adapter, parsed any) error {
		sa, ok := adapter.(vision.SegmentationAdapter)
		if !ok {
			return fmt.Errorf("%w: %s is not a segmentation adapter", vision.ErrAdapterMismatch, adapter.Name())
		}
		req, ok := parsed.(*types.SegmentationRequest)
		if !ok {
			return fmt.Errorf("%w: unexpected parsed body %T", vision.ErrAdapterMismatch, parsed)
		}
		for _, mode := range sa.Modes() {
			if mode == req.Mode {
				return nil
			}
		}
		return fmt.Errorf("mode %q is not supported, supported modes: %s", req.Mode, strings.Join(sa.Modes(), ","))
	},
	Build: func(adapter vision.Adapter, parsed any, fileBytes []byte) ([]byte, string, error) {
		sa, ok := adapter.(vision.SegmentationAdapter)
		if !ok {
			return nil, "", fmt.Errorf("%w: %s is not a segmentation adapter", vision.ErrAdapterMismatch, adapter.Name())
		}
		req, ok := parsed.(*types.SegmentationRequest)
		if !ok {
			return nil, "", fmt.Errorf("%w: unexpected parsed body %T", vision.ErrAdapterMismatch, parsed)
		}
		return sa.BuildUpstreamRequest(&vision.SegmentationInput{
			FileBytes:  fileBytes,
			Filename:   "image",
			Mode:       req.Mode,
			MaxMasks:   req.MaxMasks,
			MaskFormat: req.MaskFormat,
		})
	},
	NewOptions: func(parsed any, modelID string) *vision.ResponseOptions {
		req, _ := parsed.(*types.SegmentationRequest)
		opts := &vision.ResponseOptions{ModelID: modelID}
		if req != nil {
			opts.RawResponse = req.RawResponse
			opts.Mode = req.Mode
		}
		return opts
	},
	NewCounter: func() *token.VisionUsageCounter {
		return token.NewVisionUsageCounter()
	},
	NewWrapper: func(w gin.ResponseWriter, adapter vision.Adapter, counter *token.VisionUsageCounter, opts *vision.ResponseOptions) responseFinalizer {
		sa, ok := adapter.(vision.SegmentationAdapter)
		if !ok {
			panic(fmt.Sprintf("descriptor/registry mismatch: %s is not a segmentation adapter", adapter.Name()))
		}
		return wrapper.NewVisionSegmentation(w, sa, counter, opts)
	},
}
