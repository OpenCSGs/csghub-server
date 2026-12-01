package wrapper

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/component/adapter/vision"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
)

const visionUpstreamDetectBody = `{
  "size": [640, 480],
  "objects": [
    {"label": "cat", "score": 0.9, "box": [10, 20, 110, 220]}
  ]
}`

const visionUpstreamSegmentBody = `{
  "size": [640, 480],
  "masks": [
    {"label": "", "score": 0.8, "box": [0, 0, 100, 100], "size": [480, 640], "counts": [1, 2, 3]}
  ]
}`

func newVisionTestGinWriter(recorder *httptest.ResponseRecorder) gin.ResponseWriter {
	w, _ := gin.CreateTestContext(recorder)
	return w.Writer
}

func TestVisionWrapper_DetectionSuccess(t *testing.T) {
	recorder := httptest.NewRecorder()
	ginWriter := newVisionTestGinWriter(recorder)
	counter := token.NewVisionUsageCounter()

	w := NewVisionDetection(ginWriter, vision.NewZeroShotAdapter(), counter, &vision.ResponseOptions{ModelID: "owner/gd:1"})

	ginWriter.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(visionUpstreamDetectBody))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	assert.Equal(t, http.StatusOK, recorder.Code)

	var resp types.DetectionResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	assert.Equal(t, types.DetectionResponseObject, resp.Object)
	assert.Equal(t, "owner/gd:1", resp.Model)
	assert.Equal(t, [2]int{640, 480}, resp.Size)
	require.Len(t, resp.Data, 1)
	assert.Equal(t, "cat", resp.Data[0].Label)

	usage, err := counter.Usage(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 1, usage.CompletionRC)
	assert.Equal(t, "image", usage.DataType)
	assert.Equal(t, "640x480", usage.Resolution)
}

func TestVisionWrapper_SegmentationSuccess(t *testing.T) {
	recorder := httptest.NewRecorder()
	ginWriter := newVisionTestGinWriter(recorder)
	counter := token.NewVisionUsageCounter()

	w := NewVisionSegmentation(ginWriter, vision.NewSAMAdapter(), counter, &vision.ResponseOptions{
		ModelID: "owner/sam:1",
		Mode:    "auto",
	})

	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(visionUpstreamSegmentBody))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	var resp types.SegmentationResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	assert.Equal(t, "auto", resp.Mode)
	require.Len(t, resp.Masks, 1)
	assert.Equal(t, [2]int{480, 640}, resp.Masks[0].Size)

	usage, err := counter.Usage(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "640x480", usage.Resolution)
}

func TestVisionWrapper_PassthroughOnUpstreamError(t *testing.T) {
	recorder := httptest.NewRecorder()
	ginWriter := newVisionTestGinWriter(recorder)
	counter := token.NewVisionUsageCounter()

	w := NewVisionDetection(ginWriter, vision.NewZeroShotAdapter(), counter, &vision.ResponseOptions{})

	errBody := `{"error": "upstream exploded"}`
	ginWriter.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_, err := w.Write([]byte(errBody))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Equal(t, errBody, recorder.Body.String())
}

func TestVisionWrapper_RawResultTooLarge(t *testing.T) {
	recorder := httptest.NewRecorder()
	ginWriter := newVisionTestGinWriter(recorder)
	counter := token.NewVisionUsageCounter()

	w := NewVisionDetection(ginWriter, vision.NewZeroShotAdapter(), counter, &vision.ResponseOptions{RawResponse: true})

	// Upstream headers are copied by the reverse proxy before Finalize runs.
	ginWriter.Header().Set("Content-Length", "9999")
	ginWriter.Header().Set("Content-Encoding", "gzip")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(make([]byte, visionMaxRawResultBytes+1))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.NotEqual(t, "9999", recorder.Header().Get("Content-Length"))
	assert.Empty(t, recorder.Header().Get("Content-Encoding"))

	var body struct {
		Error types.Error `json:"error"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	assert.Equal(t, types.ErrCodeRawResponseTooLarge, body.Error.Code)
	assert.Equal(t, types.ErrTypeInvalidRequest, body.Error.Type)
	assert.Equal(t, "raw_response", body.Error.Param)

	// The counter must not be touched for a rejected response.
	_, err = counter.Usage(t.Context())
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, w.StatusCode())
}

func TestVisionWrapper_SegmentationRawResultTooLarge(t *testing.T) {
	recorder := httptest.NewRecorder()
	ginWriter := newVisionTestGinWriter(recorder)
	counter := token.NewVisionUsageCounter()

	w := NewVisionSegmentation(ginWriter, vision.NewSAMAdapter(), counter, &vision.ResponseOptions{
		Mode:        "auto",
		RawResponse: true,
	})

	w.WriteHeader(http.StatusOK)
	_, err := w.Write(make([]byte, visionMaxRawResultBytes+1))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	assert.Equal(t, http.StatusBadRequest, recorder.Code)

	var body struct {
		Error types.Error `json:"error"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	assert.Equal(t, types.ErrCodeRawResponseTooLarge, body.Error.Code)
	assert.Equal(t, types.ErrTypeInvalidRequest, body.Error.Type)
	assert.Equal(t, "raw_response", body.Error.Param)

	// The counter must not be touched for a rejected response.
	_, err = counter.Usage(t.Context())
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, w.StatusCode())
}

func TestVisionWrapper_LargeResponseGate(t *testing.T) {
	previous := visionMaxRawResultBytes
	visionMaxRawResultBytes = 1024
	defer func() { visionMaxRawResultBytes = previous }()

	// A valid response larger than the (temporarily lowered) limit.
	largeBody := `{"size":[640,480],"objects":[{"label":"` + strings.Repeat("x", 2048) + `","score":0.9,"box":[0,0,1,1]}]}`
	require.Greater(t, len(largeBody), visionMaxRawResultBytes)

	t.Run("raw_response=false succeeds", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		ginWriter := newVisionTestGinWriter(recorder)
		counter := token.NewVisionUsageCounter()
		w := NewVisionDetection(ginWriter, vision.NewZeroShotAdapter(), counter, &vision.ResponseOptions{})

		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(largeBody))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		assert.Equal(t, http.StatusOK, recorder.Code)
		var resp types.DetectionResponse
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
		assert.Equal(t, [2]int{640, 480}, resp.Size)
	})

	t.Run("raw_response=true returns 400", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		ginWriter := newVisionTestGinWriter(recorder)
		counter := token.NewVisionUsageCounter()
		w := NewVisionDetection(ginWriter, vision.NewZeroShotAdapter(), counter, &vision.ResponseOptions{RawResponse: true})

		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(largeBody))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		assert.Equal(t, http.StatusBadRequest, recorder.Code)
		var body struct {
			Error types.Error `json:"error"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
		assert.Equal(t, types.ErrCodeRawResponseTooLarge, body.Error.Code)
	})
}

// TestVisionWrapper_UpstreamBodyLimit pins the write-boundary cap: the wrapper
// must not buffer an unbounded upstream body, and a capped body must not be
// forwarded as a truncated 200.
func TestVisionWrapper_UpstreamBodyLimit(t *testing.T) {
	previous := visionMaxUpstreamBytes
	visionMaxUpstreamBytes = 1024
	defer func() { visionMaxUpstreamBytes = previous }()

	base := `{"size":[640,480],"objects":[]}`
	require.Less(t, len(base), visionMaxUpstreamBytes)
	atLimit := base + strings.Repeat(" ", visionMaxUpstreamBytes-len(base))
	overLimit := atLimit + " "

	t.Run("body at the limit succeeds", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		ginWriter := newVisionTestGinWriter(recorder)
		counter := token.NewVisionUsageCounter()
		w := NewVisionDetection(ginWriter, vision.NewZeroShotAdapter(), counter, &vision.ResponseOptions{})

		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(atLimit))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		assert.Equal(t, http.StatusOK, recorder.Code)
		var resp types.DetectionResponse
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
		assert.Equal(t, [2]int{640, 480}, resp.Size)
	})

	t.Run("body over the limit returns 502", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		ginWriter := newVisionTestGinWriter(recorder)
		counter := token.NewVisionUsageCounter()
		w := NewVisionDetection(ginWriter, vision.NewZeroShotAdapter(), counter, &vision.ResponseOptions{})

		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(overLimit))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		assert.Equal(t, http.StatusBadGateway, recorder.Code)
		var body struct {
			Error types.Error `json:"error"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
		assert.Equal(t, types.ErrCodeUpstreamResponse, body.Error.Code)
		assert.Equal(t, types.ErrTypeServer, body.Error.Type)

		_, err = counter.Usage(t.Context())
		require.Error(t, err)
	})
}
