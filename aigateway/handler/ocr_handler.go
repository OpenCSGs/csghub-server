package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component/adapter/ocr"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/http/response/wrapper"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/proxy"
	commontrace "opencsg.com/csghub-server/common/utils/trace"
)

// OcrHandlerImpl extends OpenAIHandlerImpl to serve the /v1/ocr endpoint
// through the three-stage pipeline (Extract → Plan → Execute).
type OcrHandlerImpl struct {
	*OpenAIHandlerImpl
	ocrPipeline  *ocrPipelineHandler
	orchestrator *plan.Orchestrator
}

func NewOcrHandler(openai *OpenAIHandlerImpl) *OcrHandlerImpl {
	h := &OcrHandlerImpl{
		OpenAIHandlerImpl: openai,
		ocrPipeline:       &ocrPipelineHandler{handler: openai},
	}

	h.orchestrator = newOrchestrator(openai)

	return h
}

// OCR handles POST /v1/ocr.
// @Summary      OCR
// @Description  Extract text from an image or document with OCR
// @Tags         AIGateway
// @Accept       multipart/form-data
// @Produce      json
// @Param        model formData string true "Model ID"
// @Param        file formData file true "Image or PDF file"
// @Param        lang formData string false "Comma-separated language list for EasyOCR models, e.g. ch_sim,en (ignored by PaddleOCR models)"
// @Success      200  {object}  types.OCRResponse "OK"
// @Failure      400  {object}  error "Bad request"
// @Failure      404  {object}  error "Model not found"
// @Failure      500  {object}  error "Internal server error"
// @Router       /v1/ocr [post]
func (h *OcrHandlerImpl) OCR(c *gin.Context) {
	h.orchestrator.Dispatch(c, h.ocrPipeline, h.ocrPipeline)
}

// ocrPipelineHandler implements plan.MetadataExtractor and
// plan.ProtocolHandler for the /v1/ocr endpoint.
type ocrPipelineHandler struct {
	handler *OpenAIHandlerImpl
}

var (
	_ plan.MetadataExtractor = (*ocrPipelineHandler)(nil)
	_ plan.ProtocolHandler   = (*ocrPipelineHandler)(nil)
)

// ocrParsedBody carries the parsed OCR request and the uploaded file header
// through the pipeline phases.
type ocrParsedBody struct {
	Req        *types.OCRRequest
	FileHeader *multipart.FileHeader
}

// HasMultimodalContent implements types.MultimodalContentProvider: OCR
// requests carry image files, so capacity admission skips the text-based TPM
// estimate (concurrency and RPM still gate them).
func (b *ocrParsedBody) HasMultimodalContent() bool { return true }

// --- Phase 1: Extract ---

func (h *ocrPipelineHandler) Extract(c *gin.Context) (*types.RequestMetadata, error) {
	username := httpbase.GetCurrentUser(c)
	nsUUID := httpbase.GetCurrentNamespaceUUID(c)

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxOCRRequestSize)
	if err := c.Request.ParseMultipartForm(maxOCRMultipartMemory); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: "invalid multipart form: " + err.Error(), Type: types.ErrTypeInvalidRequest,
		}})
		return nil, err
	}
	form := c.Request.MultipartForm
	if form == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: "request must be multipart/form-data", Type: types.ErrTypeInvalidRequest,
		}})
		return nil, fmt.Errorf("request must be multipart/form-data")
	}

	modelID := strings.TrimSpace(firstMultipartValue(form, "model"))
	if modelID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: types.MsgModelEmpty, Type: types.ErrTypeInvalidRequest,
		}})
		return nil, fmt.Errorf("model cannot be empty")
	}

	files := form.File["file"]
	if len(files) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: "File cannot be empty", Type: types.ErrTypeInvalidRequest,
		}})
		return nil, fmt.Errorf("file cannot be empty")
	}
	if len(files) > 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: "Only one file is allowed", Type: types.ErrTypeInvalidRequest,
		}})
		return nil, fmt.Errorf("only one file is allowed")
	}
	fileHeader := files[0]

	pageRanges := strings.TrimSpace(firstMultipartValue(form, "page_ranges"))
	if pageRanges != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: "page_ranges is not supported", Type: types.ErrTypeInvalidRequest,
		}})
		return nil, fmt.Errorf("page_ranges is not supported")
	}

	contentType := strings.ToLower(strings.TrimSpace(fileHeader.Header.Get("Content-Type")))
	if _, allowed := ocrAllowedContentTypes[contentType]; !allowed {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: fmt.Sprintf("Unsupported file content type: %s", contentType), Type: types.ErrTypeInvalidRequest,
		}})
		return nil, fmt.Errorf("unsupported content type %q", contentType)
	}
	if fileHeader.Size > maxOCRFileSize {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: "File size exceeds the 20MB limit", Type: types.ErrTypeInvalidRequest,
		}})
		return nil, fmt.Errorf("file size %d exceeds limit %d", fileHeader.Size, maxOCRFileSize)
	}

	ocrReq := &types.OCRRequest{
		Model:                     modelID,
		PageRanges:                pageRanges,
		UseDocOrientationClassify: optionalMultipartBool(form, "use_doc_orientation_classify"),
		UseDocUnwarping:           optionalMultipartBool(form, "use_doc_unwarping"),
		UseTextlineOrientation:    optionalMultipartBool(form, "use_textline_orientation"),
		ReturnImage:               strings.EqualFold(firstMultipartValue(form, "return_image"), "true"),
		RawResponse:               strings.EqualFold(firstMultipartValue(form, "raw_response"), "true"),
		Lang:                      firstMultipartValue(form, "lang"),
	}

	return &types.RequestMetadata{
		Protocol:      string(types.ProtocolChat),
		Task:          "ocr",
		Model:         modelID,
		TenantID:      nsUUID,
		UserID:        username,
		PriorityScope: httpbase.GetAPIKeyPriorityScope(c),
		Streaming:     false,
		Headers:       c.Request.Header,
		ParsedBody:    &ocrParsedBody{Req: ocrReq, FileHeader: fileHeader},
	}, nil
}

// --- Phase 3: Execute ---

func (h *ocrPipelineHandler) Execute(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan) error {
	nsUUID := meta.TenantID
	requestID := commontrace.GetTraceIDInGinContext(c)
	ctx := plan.FinishPreflight(c, meta.Model, p.ModelTarget)

	mt := p.ModelTarget
	parsed := meta.ParsedBody.(*ocrParsedBody)
	ocrReq := parsed.Req
	fileHeader := parsed.FileHeader

	// OCR adapter lookup — protocol-specific capability check.
	adapter := h.handler.ocrRegistry.GetAdapter(mt.Model)
	if adapter == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeUnsupportedModel, Message: fmt.Sprintf("model '%s' does not support OCR", meta.Model), Type: types.ErrTypeInvalidRequest,
		}})
		return nil
	}
	fileType, _ := ocrFileTypeForContentType(fileHeader.Header.Get("Content-Type"))
	if !adapter.SupportsFileType(fileType) {
		c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
			Code: types.ErrCodeInvalidRequest, Message: "PDF input requires a paddleocr-vl runtime", Type: types.ErrTypeInvalidRequest,
		}})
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
			"aigateway.ocr.page_ranges":  ocrReq.PageRanges,
			"aigateway.ocr.return_image": ocrReq.ReturnImage,
		},
	})
	ctx = traceCtx
	c.Request = c.Request.WithContext(traceCtx)

	fileBytes, err := readOCRUpload(fileHeader)
	if err != nil {
		finishModalGenerationTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		slog.ErrorContext(ctx, "failed to read ocr upload", slog.Any("error", err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": types.Error{
			Code: types.ErrCodeInternal, Message: "failed to read uploaded file", Type: types.ErrTypeServer,
		}})
		return nil
	}

	bodyBytes, upstreamContentType, err := adapter.BuildUpstreamRequest(&ocr.UpstreamInput{
		FileBytes:                 fileBytes,
		FileType:                  fileType,
		UseDocOrientationClassify: ocrReq.UseDocOrientationClassify,
		UseDocUnwarping:           ocrReq.UseDocUnwarping,
		UseTextlineOrientation:    ocrReq.UseTextlineOrientation,
		Visualize:                 ocrReq.ReturnImage,
		ReturnMarkdownImages:      ocrReq.ReturnImage,
		Lang:                      ocrReq.Lang,
	})
	if err != nil {
		finishModalGenerationTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		status := ocrBuildErrorStatus(err)
		if status == http.StatusBadRequest {
			c.JSON(status, gin.H{"error": types.Error{
				Code: types.ErrCodeInvalidRequest, Message: err.Error(), Type: types.ErrTypeInvalidRequest,
			}})
			return nil
		}
		slog.ErrorContext(ctx, "failed to build ocr upstream request", slog.Any("error", err))
		c.JSON(status, gin.H{"error": types.Error{
			Code: types.ErrCodeInternal, Message: err.Error(), Type: types.ErrTypeServer,
		}})
		return nil
	}

	c.Request.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	c.Request.ContentLength = int64(len(bodyBytes))
	c.Request.Header.Set("Content-Type", upstreamContentType)
	c.Request.Header.Del("Content-Length")

	if err := applyModelAuthHeadersToRequest(c.Request, mt.Model); err != nil {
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

	proxyToApi := adapter.EndpointPath(mt.Model)
	if mt.Model.Endpoint != "" {
		uri, err := url.ParseRequestURI(mt.Model.Endpoint)
		if err != nil {
			slog.WarnContext(ctx, "endpoint has wrong struct", slog.String("model", mt.ModelName))
		} else if uri.Path != "" && uri.Path != "/" {
			proxyToApi = uri.Path
		}
	}

	slog.InfoContext(ctx, "proxy ocr request to model endpoint",
		slog.Any("target", mt.Target), slog.Any("host", mt.Host),
		slog.Any("user", meta.UserID), slog.Any("model_id", meta.Model))

	ocrCounter := token.NewOCRUsageCounter()
	setOCRResolution(ctx, ocrCounter, adapter, fileType, fileBytes)
	w := wrapper.NewOCR(c.Writer, adapter, ocrCounter, &ocr.ResponseOptions{
		ModelID:     meta.Model,
		RawResponse: ocrReq.RawResponse,
		ReturnImage: ocrReq.ReturnImage,
	})
	rp.ServeHTTP(w, c.Request, proxyToApi, mt.Host)

	if err := w.Finalize(); err != nil {
		finishModalGenerationTraceWithError(generationRecorder, err, types.TraceErrUpstreamError)
		slog.ErrorContext(ctx, "failed to finalize ocr response", slog.Any("error", err))
		return nil
	}

	// Capture tokenID synchronously before spawning the goroutine; Gin pools
	// and reuses *gin.Context once the handler returns.
	tokenID := httpbase.GetCurrentTokenID(c)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.ErrorContext(ctx, "panic in ocr usage recording", slog.Any("panic", r))
			}
		}()
		usageCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()

		var usage *token.Usage
		if isSuccessfulStatus(w.StatusCode()) {
			var usageErr error
			usage, usageErr = ocrCounter.Usage(usageCtx)
			if usageErr != nil {
				slog.ErrorContext(usageCtx, "failed to get ocr usage", slog.Any("error", usageErr))
			}
		}
		if generationRecorder != nil {
			metadata := map[string]any{}
			if resp := w.Response(); resp != nil {
				metadata["aigateway.ocr.pages"] = resp.Usage.Pages
				metadata["aigateway.ocr.images"] = resp.Usage.Images
			}
			recordModalGenerationTraceCompletion(modalTraceCompletionInput{
				Recorder:   generationRecorder,
				Provider:   mt.Model.Provider,
				Model:      mt.ModelName,
				Usage:      usage,
				StatusCode: w.StatusCode(),
				Metadata:   metadata,
			})
			generationRecorder.End()
		}

		if isSuccessfulStatus(w.StatusCode()) && usage != nil {
			if err := h.handler.openaiComponent.RecordUsageFromTokenUsage(usageCtx, nsUUID, mt.Model, mt.ModelName, usage, tokenID); err != nil {
				slog.ErrorContext(usageCtx, "failed to record ocr usage", slog.Any("error", err))
			}
		}
	}()

	return nil
}

// ocrBuildErrorStatus maps an adapter build error to the HTTP status: invalid
// client input (an unsupported option, or an empty upload on an engine that
// rejects it) is a 400, anything else is a gateway-side 500. PaddleX and
// PaddleX-VL keep their historical 500 for an empty upload because their
// adapters do not return ErrEmptyFile.
func ocrBuildErrorStatus(err error) int {
	if errors.Is(err, ocr.ErrUnsupportedOption) || errors.Is(err, ocr.ErrEmptyFile) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// setOCRResolution records the request image size for the EasyOCR adapter only.
// PaddleX / PaddleX-VL keep their historical empty resolution (billed at the
// lowest tier), so the image header is not even read for them.
func setOCRResolution(ctx context.Context, counter *token.OCRUsageCounter, adapter ocr.Adapter, fileType int, fileBytes []byte) {
	if counter == nil || adapter == nil || adapter.Name() != "easyocr" || fileType != ocr.FileTypeImage {
		return
	}
	width, height, err := imageResolution(fileBytes)
	if err != nil {
		slog.WarnContext(ctx, "failed to read ocr image size, resolution stays empty", slog.Any("error", err))
		return
	}
	counter.SetResolution(width, height)
}

// --- Error handling ---

func (h *ocrPipelineHandler) HandlePlanError(c *gin.Context, meta *types.RequestMetadata, p *types.RequestPlan, err error) {
	if pt := plan.GetPreflightTracer(c); pt != nil {
		pt.RecordError(err, "plan_error")
		plan.SetPreflightTracer(c, nil)
	}

	frontendURL := ""
	if h.handler.config != nil {
		frontendURL = h.handler.config.Frontend.URL
	}
	handleOpenAIPlanError(c, meta, p, err, frontendURL)
}
