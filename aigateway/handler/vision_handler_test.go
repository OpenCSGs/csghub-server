package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/component/adapter/vision"
	"opencsg.com/csghub-server/aigateway/types"
)

func testForm(values map[string]string) *multipart.Form {
	form := &multipart.Form{Value: map[string][]string{}}
	for key, value := range values {
		form.Value[key] = []string{value}
	}
	return form
}

func TestParseDetectionRequestDefaults(t *testing.T) {
	parsed, err := parseDetectionRequest(testForm(map[string]string{
		"model":  "owner/gd:1",
		"labels": "cat, dog ,cat",
	}))
	require.NoError(t, err)

	req, ok := parsed.(*types.DetectionRequest)
	require.True(t, ok)
	assert.Equal(t, "owner/gd:1", req.Model)
	assert.Equal(t, []string{"cat", "dog"}, req.Labels)
	assert.Equal(t, 0.3, req.BoxThreshold)
	assert.Equal(t, 0.25, req.TextThreshold)
	assert.Equal(t, 100, req.MaxBoxes)
	assert.False(t, req.RawResponse)
}

func TestParseDetectionRequestExplicit(t *testing.T) {
	parsed, err := parseDetectionRequest(testForm(map[string]string{
		"model":          "owner/gd:1",
		"labels":         "cat",
		"box_threshold":  "0.5",
		"text_threshold": "0",
		"max_boxes":      "500",
		"raw_response":   "TRUE",
	}))
	require.NoError(t, err)

	req := parsed.(*types.DetectionRequest)
	assert.Equal(t, 0.5, req.BoxThreshold)
	assert.Equal(t, 0.0, req.TextThreshold)
	assert.Equal(t, 500, req.MaxBoxes)
	assert.True(t, req.RawResponse)
}

func TestParseDetectionRequestValidation(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]string
	}{
		{name: "box threshold out of range", values: map[string]string{"labels": "cat", "box_threshold": "1.5"}},
		{name: "text threshold out of range", values: map[string]string{"labels": "cat", "text_threshold": "-0.1"}},
		{name: "threshold not a number", values: map[string]string{"labels": "cat", "box_threshold": "high"}},
		{name: "box threshold NaN", values: map[string]string{"labels": "cat", "box_threshold": "NaN"}},
		{name: "text threshold NaN", values: map[string]string{"labels": "cat", "text_threshold": "NaN"}},
		{name: "max boxes below range", values: map[string]string{"labels": "cat", "max_boxes": "0"}},
		{name: "max boxes above range", values: map[string]string{"labels": "cat", "max_boxes": "501"}},
		{name: "too many labels", values: map[string]string{"labels": manyLabels(101)}},
		{name: "label too long", values: map[string]string{"labels": strings.Repeat("x", 65)}},
		{name: "labels too long in total", values: map[string]string{"labels": manyLabelsWithLength(20, 60)}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseDetectionRequest(testForm(tt.values))
			require.Error(t, err)
		})
	}
}

func manyLabels(count int) string {
	labels := make([]string, 0, count)
	for i := 0; i < count; i++ {
		labels = append(labels, fmt.Sprintf("label%d", i))
	}
	return strings.Join(labels, ",")
}

func manyLabelsWithLength(count, length int) string {
	labels := make([]string, 0, count)
	for i := 0; i < count; i++ {
		prefix := fmt.Sprintf("l%d", i)
		labels = append(labels, prefix+strings.Repeat("x", length-len(prefix)))
	}
	return strings.Join(labels, ",")
}

func TestParseSegmentationRequestDefaults(t *testing.T) {
	parsed, err := parseSegmentationRequest(testForm(map[string]string{"model": "owner/sam:1"}))
	require.NoError(t, err)

	req := parsed.(*types.SegmentationRequest)
	assert.Equal(t, "auto", req.Mode)
	assert.Equal(t, "rle", req.MaskFormat)
	assert.Equal(t, 100, req.MaxMasks)
	assert.False(t, req.RawResponse)
}

func TestParseSegmentationRequestPNGDefaults(t *testing.T) {
	parsed, err := parseSegmentationRequest(testForm(map[string]string{
		"model":       "owner/sam:1",
		"mask_format": "PNG",
	}))
	require.NoError(t, err)

	req := parsed.(*types.SegmentationRequest)
	assert.Equal(t, "png", req.MaskFormat)
	assert.Equal(t, 50, req.MaxMasks)
}

func testFormWithImage(t *testing.T, img image.Image, values map[string]string) *multipart.Form {
	t.Helper()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range values {
		require.NoError(t, writer.WriteField(key, value))
	}
	part, err := writer.CreateFormFile("file", "test.png")
	require.NoError(t, err)
	require.NoError(t, png.Encode(part, img))
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	require.NoError(t, req.ParseMultipartForm(1<<20))
	return req.MultipartForm
}

func TestParseSegmentationRequestLargeImageDefault(t *testing.T) {
	// 4000x4000 = 16MP falls into the 8-20MP band: png defaults to 20 masks.
	form := testFormWithImage(t, image.NewGray(image.Rect(0, 0, 4000, 4000)), map[string]string{
		"model":       "owner/sam:1",
		"mask_format": "png",
	})

	parsed, err := parseSegmentationRequest(form)
	require.NoError(t, err)
	assert.Equal(t, 20, parsed.(*types.SegmentationRequest).MaxMasks)
}

func TestParseSegmentationRequestExplicitMaxMasksNotOverridden(t *testing.T) {
	form := testFormWithImage(t, image.NewGray(image.Rect(0, 0, 4000, 4000)), map[string]string{
		"model":       "owner/sam:1",
		"mask_format": "png",
		"max_masks":   "50",
	})

	parsed, err := parseSegmentationRequest(form)
	require.NoError(t, err)
	assert.Equal(t, 50, parsed.(*types.SegmentationRequest).MaxMasks)
}

func TestSegmentationMaxMasksForArea(t *testing.T) {
	tests := []struct {
		name       string
		area       int64
		maskFormat string
		want       int
	}{
		{name: "rle small", area: 8 * 1024 * 1024, maskFormat: "rle", want: 100},
		{name: "rle just over 8MP", area: 8*1024*1024 + 1, maskFormat: "rle", want: 50},
		{name: "rle 20MP", area: 20 * 1024 * 1024, maskFormat: "rle", want: 50},
		{name: "rle over 20MP", area: 20*1024*1024 + 1, maskFormat: "rle", want: 20},
		{name: "png small", area: 8 * 1024 * 1024, maskFormat: "png", want: 50},
		{name: "png just over 8MP", area: 8*1024*1024 + 1, maskFormat: "png", want: 20},
		{name: "png 20MP", area: 20 * 1024 * 1024, maskFormat: "png", want: 20},
		{name: "png over 20MP", area: 20*1024*1024 + 1, maskFormat: "png", want: 10},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, segmentationMaxMasksForArea(tt.area, tt.maskFormat))
		})
	}
}

func TestParseSegmentationRequestValidation(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]string
		want   error
	}{
		{name: "invalid mask format", values: map[string]string{"mask_format": "webp"}},
		{name: "rle max masks above range", values: map[string]string{"max_masks": "501"}},
		{name: "png max masks above range", values: map[string]string{"mask_format": "png", "max_masks": "51"}},
		{name: "max masks below range", values: map[string]string{"max_masks": "0"}},
		{name: "points not supported yet", values: map[string]string{"points": "10,10,1"}, want: vision.ErrUnsupportedOption},
		{name: "boxes not supported yet", values: map[string]string{"boxes": "1,1,2,2"}, want: vision.ErrUnsupportedOption},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseSegmentationRequest(testForm(tt.values))
			require.Error(t, err)
			if tt.want != nil {
				assert.True(t, errors.Is(err, tt.want))
			}
		})
	}
}

func TestDetectionDescriptorValidate(t *testing.T) {
	zeroshot := vision.NewZeroShotAdapter()
	sam := vision.NewSAMAdapter()

	req := &types.DetectionRequest{Labels: []string{"cat"}}
	require.NoError(t, detectionDescriptor.Validate(zeroshot, req))

	// Zero-shot requires labels.
	require.Error(t, detectionDescriptor.Validate(zeroshot, &types.DetectionRequest{}))

	// A segmentation adapter is a wiring error, not a client error.
	err := detectionDescriptor.Validate(sam, req)
	require.Error(t, err)
	assert.True(t, errors.Is(err, vision.ErrAdapterMismatch))
}

func TestSegmentationDescriptorValidate(t *testing.T) {
	zeroshot := vision.NewZeroShotAdapter()
	sam := vision.NewSAMAdapter()

	require.NoError(t, segmentationDescriptor.Validate(sam, &types.SegmentationRequest{Mode: "auto"}))

	// Phase 1 only supports auto.
	require.Error(t, segmentationDescriptor.Validate(sam, &types.SegmentationRequest{Mode: "point"}))

	err := segmentationDescriptor.Validate(zeroshot, &types.SegmentationRequest{Mode: "auto"})
	require.Error(t, err)
	assert.True(t, errors.Is(err, vision.ErrAdapterMismatch))
}

func TestDetectionDescriptorBuild(t *testing.T) {
	req := &types.DetectionRequest{
		Model:         "owner/gd:1",
		Labels:        []string{"cat"},
		BoxThreshold:  0.4,
		TextThreshold: 0.3,
		MaxBoxes:      10,
	}

	body, contentType, err := detectionDescriptor.Build(vision.NewZeroShotAdapter(), req, []byte("image"))
	require.NoError(t, err)
	assert.Contains(t, contentType, "multipart/form-data")
	assert.Contains(t, string(body), "cat")
}

func TestSegmentationDescriptorBuild(t *testing.T) {
	req := &types.SegmentationRequest{
		Model:      "owner/sam:1",
		Mode:       "auto",
		MaxMasks:   10,
		MaskFormat: "rle",
	}

	body, contentType, err := segmentationDescriptor.Build(vision.NewSAMAdapter(), req, []byte("image"))
	require.NoError(t, err)
	assert.Contains(t, contentType, "multipart/form-data")
	assert.Contains(t, string(body), "auto")
}

func TestDescriptorsOptions(t *testing.T) {
	detectionOpts := detectionDescriptor.NewOptions(&types.DetectionRequest{
		RawResponse: true,
	}, "owner/gd:1")
	assert.Equal(t, "owner/gd:1", detectionOpts.ModelID)
	assert.True(t, detectionOpts.RawResponse)
	assert.Empty(t, detectionOpts.Mode)

	segmentationOpts := segmentationDescriptor.NewOptions(&types.SegmentationRequest{
		Mode:        "auto",
		RawResponse: true,
	}, "owner/sam:1")
	assert.Equal(t, "owner/sam:1", segmentationOpts.ModelID)
	assert.True(t, segmentationOpts.RawResponse)
	assert.Equal(t, "auto", segmentationOpts.Mode)
}

func TestVisionParsedBodyIsMultimodal(t *testing.T) {
	var body any = &visionParsedBody{}
	provider, ok := body.(types.MultimodalContentProvider)
	require.True(t, ok)
	assert.True(t, provider.HasMultimodalContent())
}

// The whitelist is the only gate between a client-supplied content type and the
// upstream runtime; keep it explicit so a new type is a deliberate change.
func TestVisionAllowedContentTypes(t *testing.T) {
	want := []string{"image/png", "image/jpeg", "image/webp", "image/bmp", "image/tiff"}
	for _, contentType := range want {
		_, ok := visionAllowedContentTypes[contentType]
		assert.True(t, ok, contentType)
	}
	assert.Len(t, visionAllowedContentTypes, len(want))
}

// TestVisionPipelineProxyInterruptSkipsBilling pins the interrupted-transfer
// handling: the gateway must not report success to the client and must not
// settle usage, even though it already buffered a complete JSON document.
// httputil only panics on a copy error while running under an HTTP server
// context, and ServeHTTPWithError turns that panic into a non-nil error.
func TestVisionPipelineProxyInterruptSkipsBilling(t *testing.T) {
	tester, c, recorder := setupTest(t)
	tester.mocks.openAIComp.ExpectedCalls = nil

	upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// Announce more bytes than are sent, flush the complete JSON document,
		// then abort: the copy fails after the gateway buffered a valid
		// detection document.
		rw.Header().Set("Content-Type", "application/json")
		rw.Header().Set("Content-Length", "200")
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte(`{"size":[100,100],"objects":[]}`))
		rw.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	defer upstream.Close()

	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition", `form-data; name="file"; filename="image.png"`)
	partHeader.Set("Content-Type", "image/png")
	part, err := mw.CreatePart(partHeader)
	require.NoError(t, err)
	_, err = part.Write([]byte("fake-png-bytes"))
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	upload := httptest.NewRequest(http.MethodPost, "/v1/detections", bytes.NewReader(form.Bytes()))
	upload.Header.Set("Content-Type", mw.FormDataContentType())
	require.NoError(t, upload.ParseMultipartForm(1<<20))
	require.NotEmpty(t, upload.MultipartForm.File["file"])
	fileHeader := upload.MultipartForm.File["file"][0]

	model := &types.Model{
		BaseModel:         types.BaseModel{ID: "test-model", Task: "zero-shot-object-detection"},
		InternalModelInfo: types.InternalModelInfo{RuntimeFramework: "vision"},
		Endpoint:          upstream.URL,
	}
	modelTarget := &types.ModelTarget{
		Model:     model,
		Target:    upstream.URL,
		ModelName: "provider-model",
	}
	meta := &types.RequestMetadata{
		Protocol: string(types.ProtocolChat),
		Task:     "zero-shot-object-detection",
		Model:    "test-model",
		TenantID: "testuuid",
		UserID:   "testuser",
		ParsedBody: &visionParsedBody{
			Req:        &types.DetectionRequest{Model: "test-model", Labels: []string{"cat"}},
			FileHeader: fileHeader,
		},
	}

	billed := newBillingSignalExpectation(t, tester.mocks.openAIComp)

	// Mark the request as server-originated so httputil panics on the copy
	// error instead of suppressing it. The synthetic request has no headers,
	// while a real server request always does.
	c.Request.Header = make(http.Header)
	c.Request = c.Request.WithContext(
		context.WithValue(c.Request.Context(), http.ServerContextKey, &http.Server{}),
	)

	pipeline := visionTaskPipeline{
		handler:    &visionPipelineHandler{handler: tester.handler, registry: vision.NewRegistry()},
		descriptor: detectionDescriptor,
	}
	require.NoError(t, pipeline.Execute(c, meta, &types.RequestPlan{ModelTarget: modelTarget}))

	// The buffered document was complete, but the transfer was not: the client
	// must see a gateway error instead of a successful detection response.
	require.Equal(t, http.StatusBadGateway, recorder.Code)
	require.Contains(t, recorder.Body.String(), `"code":"upstream_response_error"`)
	require.NotContains(t, recorder.Body.String(), "detection.result")

	require.Never(t, func() bool {
		select {
		case <-billed:
			return true
		default:
			return false
		}
	}, 300*time.Millisecond, 30*time.Millisecond)
}

// TestVisionExtractRejectsEmptyFile guards the request boundary: an empty
// upload is a 400 in Extract, before model resolution or capacity admission,
// instead of surfacing as a 500 from adapter Build.
func TestVisionExtractRejectsEmptyFile(t *testing.T) {
	_, c, recorder := setupTest(t)

	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	require.NoError(t, mw.WriteField("model", "test-model"))
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition", `form-data; name="file"; filename="empty.png"`)
	partHeader.Set("Content-Type", "image/png")
	_, err := mw.CreatePart(partHeader)
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/detections", bytes.NewReader(form.Bytes()))
	c.Request.Header.Set("Content-Type", mw.FormDataContentType())

	pipeline := visionTaskPipeline{handler: &visionPipelineHandler{}, descriptor: detectionDescriptor}
	_, err = pipeline.Extract(c)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "File is empty")
}
