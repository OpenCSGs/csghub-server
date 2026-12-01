package vision

import (
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func readMultipartFields(t *testing.T, body []byte, contentType string) (map[string]string, []byte) {
	t.Helper()

	mediaType, params, err := mime.ParseMediaType(contentType)
	require.NoError(t, err)
	require.Equal(t, "multipart/form-data", mediaType)

	reader := multipart.NewReader(strings.NewReader(string(body)), params["boundary"])
	fields := map[string]string{}
	var fileBytes []byte
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		data, err := io.ReadAll(part)
		require.NoError(t, err)
		if part.FormName() == "file" {
			fileBytes = data
			continue
		}
		fields[part.FormName()] = string(data)
	}
	return fields, fileBytes
}

func TestZeroShotAdapter_BuildUpstreamRequest(t *testing.T) {
	adapter := NewZeroShotAdapter()

	body, contentType, err := adapter.BuildUpstreamRequest(&DetectionInput{
		FileBytes:     []byte("image-bytes"),
		Filename:      "cat.png",
		Labels:        []string{"cat", "dog"},
		BoxThreshold:  0.4,
		TextThreshold: 0.3,
		MaxBoxes:      20,
	})
	require.NoError(t, err)
	assert.Contains(t, contentType, "multipart/form-data")

	fields, fileBytes := readMultipartFields(t, body, contentType)
	assert.Equal(t, "image-bytes", string(fileBytes))
	assert.Equal(t, "cat,dog", fields["labels"])
	assert.Equal(t, "0.4", fields["box_threshold"])
	assert.Equal(t, "0.3", fields["text_threshold"])
	assert.Equal(t, "20", fields["max_boxes"])
}

// Thresholds keep an explicit 0: the handler fills the defaults for omitted
// fields, so a 0 that reaches the adapter means "keep everything" and must not
// be turned back into 0.3 / 0.25. max_boxes has no valid 0 upstream, so it is
// still defaulted here.
func TestZeroShotAdapter_KeepsExplicitZeroThresholds(t *testing.T) {
	body, contentType, err := NewZeroShotAdapter().BuildUpstreamRequest(&DetectionInput{
		FileBytes:     []byte("image-bytes"),
		Labels:        []string{"cat"},
		BoxThreshold:  0,
		TextThreshold: 0,
	})
	require.NoError(t, err)

	fields, _ := readMultipartFields(t, body, contentType)
	assert.Equal(t, "0", fields["box_threshold"])
	assert.Equal(t, "0", fields["text_threshold"])
	assert.Equal(t, "100", fields["max_boxes"])
}

func TestZeroShotAdapter_BuildUpstreamRequestEmptyFile(t *testing.T) {
	_, _, err := NewZeroShotAdapter().BuildUpstreamRequest(&DetectionInput{Labels: []string{"cat"}})
	require.Error(t, err)
}

func TestZeroShotAdapter_TransformResponse(t *testing.T) {
	body := []byte(`{
		"size": [640, 480],
		"objects": [
			{"label": "cat", "score": 1.2, "box": [-10, 20, 700, 500]},
			{"label": "dog", "score": -0.5, "box": [300, 100, 200, 50]}
		]
	}`)

	resp, err := NewZeroShotAdapter().TransformResponse(body, &ResponseOptions{ModelID: "owner/model:1"})
	require.NoError(t, err)

	assert.Equal(t, types.DetectionResponseObject, resp.Object)
	assert.Equal(t, "owner/model:1", resp.Model)
	assert.Equal(t, [2]int{640, 480}, resp.Size)
	assert.Equal(t, types.VisionUsage{Images: 1}, resp.Usage)
	require.Len(t, resp.Data, 2)

	first := resp.Data[0]
	assert.Equal(t, "cat", first.Label)
	assert.Equal(t, 1.0, first.Score)
	assert.Equal(t, types.BBox{XMin: 0, YMin: 20, XMax: 640, YMax: 480}, first.Box)
	assert.InDelta(t, 1.0, first.BoxNormalized.XMax, 1e-9)

	second := resp.Data[1]
	assert.Equal(t, 0.0, second.Score)
	// Reversed coordinates are normalized to xmin<xmax, ymin<ymax.
	assert.Equal(t, types.BBox{XMin: 200, YMin: 50, XMax: 300, YMax: 100}, second.Box)

	assert.Nil(t, resp.RawResult)
}

func TestZeroShotAdapter_TransformResponseRawResult(t *testing.T) {
	body := []byte(`{"size":[10,10],"objects":[]}`)

	resp, err := NewZeroShotAdapter().TransformResponse(body, &ResponseOptions{RawResponse: true})
	require.NoError(t, err)
	require.NotNil(t, resp.RawResult)

	raw, ok := resp.RawResult.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{float64(10), float64(10)}, raw["size"])
}

func TestZeroShotAdapter_TransformResponseRejectsInvalidPayload(t *testing.T) {
	adapter := NewZeroShotAdapter()

	_, err := adapter.TransformResponse([]byte(`not-json`), &ResponseOptions{})
	require.Error(t, err)

	_, err = adapter.TransformResponse([]byte(`{"size":[0,10],"objects":[]}`), &ResponseOptions{})
	require.Error(t, err)

	_, err = adapter.TransformResponse([]byte(`{"size":[10,10],"objects":[{"box":[1,2,3]}]}`), &ResponseOptions{})
	require.Error(t, err)
}

func TestZeroShotAdapter_JSONTags(t *testing.T) {
	resp := types.DetectionResponse{Data: []types.DetectedBox{{Box: types.BBox{XMin: 1}}}}
	out, err := json.Marshal(resp)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"xmin":1`)
	assert.NotContains(t, string(out), `"XMin"`)
}
