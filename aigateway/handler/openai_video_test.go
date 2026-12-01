package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/component/adapter/text2video"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestStreamVideoDownloadURL_Success(t *testing.T) {
	videoContent := "fake-video-bytes"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(videoContent))
	}))
	defer upstream.Close()

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = &http.Request{
		URL:    &url.URL{},
		Header: http.Header{},
	}

	streamVideoDownloadURL(c, upstream.URL+"/path/to/video.mp4")

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, videoContent, w.Body.String())
	require.Equal(t, "video/mp4", w.Header().Get("Content-Type"))
}

func TestStreamVideoDownloadURL_InvalidURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = &http.Request{
		URL:    &url.URL{},
		Header: http.Header{},
	}

	streamVideoDownloadURL(c, "://invalid-url")

	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.Contains(t, w.Body.String(), "internal_error")
}

func TestStreamVideoDownloadURL_UpstreamError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	}))
	defer upstream.Close()

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = &http.Request{
		URL:    &url.URL{},
		Header: http.Header{},
	}

	streamVideoDownloadURL(c, upstream.URL+"/path/to/missing-video.mp4")

	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestApplyBilledVideoSpec(t *testing.T) {
	input := &createVideoInput{adapterReq: types.VideoGenerationRequest{Prompt: "a fox"}}
	applyBilledVideoSpec(input, &text2video.ProviderRequest{BilledSize: "1344x768", BilledSeconds: 5})
	require.Equal(t, "1344x768", input.adapterReq.Size)
	require.Equal(t, int64(5), input.adapterReq.Seconds)

	// Adapters that do not report a spec leave the caller's values alone.
	input = &createVideoInput{adapterReq: types.VideoGenerationRequest{Size: "720x1280", Seconds: 10}}
	applyBilledVideoSpec(input, &text2video.ProviderRequest{})
	require.Equal(t, "720x1280", input.adapterReq.Size)
	require.Equal(t, int64(10), input.adapterReq.Seconds)
}

func TestCreateVideo_RejectsSeedanceOptionsForOtherAdapters(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(`{"model":"fake-video","prompt":"A fox","seedance":{"generate_audio":false}}`))
	c.Request.Header.Set("Content-Type", "application/json")

	input, err, ok := parseCreateVideoInput(c)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, input.adapterReq.Seedance)

	model := &types.Model{Task: "text-to-video"}
	require.False(t, validateCreateVideoAdapter(c, input, text2video.NewOpenAICompatibleAdapter(), model))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "selected model does not support seedance options")
}

func TestCreateVideoJSONBodyLimit(t *testing.T) {
	// The oversized prompt never closes, so the decoder keeps reading until
	// the bounded body errors instead of buffering an unbounded request.
	oversized := io.MultiReader(
		strings.NewReader(`{"model":"seedance-2-5","prompt":"`),
		&repeatByteReader{content: 'A', remaining: int(maxVideoJSONBodyBytes) + 1},
		strings.NewReader(`"}`),
	)
	request := httptest.NewRequest(http.MethodPost, "/v1/video/generations", oversized)
	request.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = request

	input, err, ok := parseCreateVideoInput(c)
	require.False(t, ok)
	require.Error(t, err)
	require.Nil(t, input)
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	require.Contains(t, w.Body.String(), "request body too large")
}

type repeatByteReader struct {
	content   byte
	remaining int
}

func (r *repeatByteReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	if len(p) > r.remaining {
		p = p[:r.remaining]
	}
	for i := range p {
		p[i] = r.content
	}
	r.remaining -= len(p)
	return len(p), nil
}
