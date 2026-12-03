package vision

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestSAMAdapter_BuildUpstreamRequest(t *testing.T) {
	body, contentType, err := NewSAMAdapter().BuildUpstreamRequest(&SegmentationInput{
		FileBytes:  []byte("image-bytes"),
		Filename:   "image.png",
		Mode:       "auto",
		MaxMasks:   50,
		MaskFormat: "png",
	})
	require.NoError(t, err)
	assert.Contains(t, contentType, "multipart/form-data")

	fields, fileBytes := readMultipartFields(t, body, contentType)
	assert.Equal(t, "image-bytes", string(fileBytes))
	assert.Equal(t, "auto", fields["mode"])
	assert.Equal(t, "50", fields["max_masks"])
	assert.Equal(t, "png", fields["mask_format"])
}

func TestSAMAdapter_BuildUpstreamRequestDefaults(t *testing.T) {
	body, contentType, err := NewSAMAdapter().BuildUpstreamRequest(&SegmentationInput{
		FileBytes: []byte("image-bytes"),
	})
	require.NoError(t, err)

	fields, _ := readMultipartFields(t, body, contentType)
	assert.Equal(t, "auto", fields["mode"])
	assert.Equal(t, "rle", fields["mask_format"])
}

func TestSAMAdapter_BuildUpstreamRequestEmptyFile(t *testing.T) {
	_, _, err := NewSAMAdapter().BuildUpstreamRequest(&SegmentationInput{})
	require.Error(t, err)
}

func TestSAMAdapter_Modes(t *testing.T) {
	assert.Equal(t, []string{"auto"}, NewSAMAdapter().Modes())
}

func TestSAMAdapter_TransformResponse(t *testing.T) {
	body := []byte(`{
		"size": [640, 480],
		"masks": [
			{"label": "", "score": 0.75, "box": [10, 20, 110, 220], "size": [480, 640], "counts": [1, 2, 3]},
			{"label": "sky", "score": 2, "png": "aGVsbG8="}
		]
	}`)

	resp, err := NewSAMAdapter().TransformResponse(body, &ResponseOptions{ModelID: "owner/sam:1", Mode: "auto"})
	require.NoError(t, err)

	assert.Equal(t, types.SegmentationResponseObject, resp.Object)
	assert.Equal(t, "owner/sam:1", resp.Model)
	assert.Equal(t, "auto", resp.Mode)
	assert.Equal(t, [2]int{640, 480}, resp.Size)
	assert.Equal(t, types.VisionUsage{Images: 1}, resp.Usage)
	require.Len(t, resp.Masks, 2)

	first := resp.Masks[0]
	assert.Equal(t, 0, first.Index)
	assert.Equal(t, 0.75, first.Score)
	assert.Equal(t, [2]int{480, 640}, first.Size)
	assert.Equal(t, []int{1, 2, 3}, first.Counts)
	require.NotNil(t, first.Box)
	assert.Equal(t, types.BBox{XMin: 10, YMin: 20, XMax: 110, YMax: 220}, *first.Box)

	second := resp.Masks[1]
	assert.Equal(t, 1.0, second.Score)
	assert.Equal(t, "aGVsbG8=", second.PNG)
	// Missing mask size falls back to the whole image in [h,w] order.
	assert.Equal(t, [2]int{480, 640}, second.Size)
	assert.Nil(t, second.Box)
}

func TestSAMAdapter_TransformResponseDefaultMode(t *testing.T) {
	resp, err := NewSAMAdapter().TransformResponse([]byte(`{"size":[10,10],"masks":[]}`), &ResponseOptions{})
	require.NoError(t, err)
	assert.Equal(t, "auto", resp.Mode)
}

func TestSAMAdapter_TransformResponseRejectsInvalidPayload(t *testing.T) {
	_, err := NewSAMAdapter().TransformResponse([]byte(`not-json`), &ResponseOptions{})
	require.Error(t, err)

	_, err = NewSAMAdapter().TransformResponse([]byte(`{"size":[],"masks":[]}`), &ResponseOptions{})
	require.Error(t, err)
}
