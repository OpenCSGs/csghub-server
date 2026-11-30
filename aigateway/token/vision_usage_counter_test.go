package token

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

func TestVisionUsageCounter_DetectionResponse(t *testing.T) {
	c := NewVisionUsageCounter()
	c.DetectionResponse(&types.DetectionResponse{
		Size:  [2]int{1280, 720},
		Usage: types.VisionUsage{Images: 2},
	})

	usage, err := c.Usage(context.Background())
	require.NoError(t, err)
	assert.Equal(t, string(commontypes.DataTypeImage), usage.DataType)
	assert.EqualValues(t, 2, usage.CompletionRC)
	assert.Equal(t, "1280x720", usage.Resolution)
	assert.Zero(t, usage.TotalTokens)
}

func TestVisionUsageCounter_SegmentationResponse(t *testing.T) {
	c := NewVisionUsageCounter()
	c.SegmentationResponse(&types.SegmentationResponse{
		Size:  [2]int{640, 480},
		Usage: types.VisionUsage{},
	})

	usage, err := c.Usage(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 1, usage.CompletionRC)
	assert.Equal(t, "640x480", usage.Resolution)
}

func TestVisionUsageCounter_NilResponse(t *testing.T) {
	c := NewVisionUsageCounter()
	c.DetectionResponse(nil)
	c.SegmentationResponse(nil)

	_, err := c.Usage(context.Background())
	require.Error(t, err)
}
