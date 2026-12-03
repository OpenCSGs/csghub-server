package token

import (
	"context"
	"fmt"

	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

var _ Counter = (*VisionUsageCounter)(nil)

// VisionUsageCounter derives vision usage from the normalized vision response.
// Images are the billing unit; resolution is taken from the response size, so
// no image decoding is needed at extract time.
type VisionUsageCounter struct {
	usage *Usage
}

func NewVisionUsageCounter() *VisionUsageCounter {
	return &VisionUsageCounter{}
}

func (c *VisionUsageCounter) DetectionResponse(resp *types.DetectionResponse) {
	if resp == nil {
		return
	}
	images := int64(resp.Usage.Images)
	if images <= 0 {
		images = 1
	}
	c.usage = &Usage{
		DataType:       string(commontypes.DataTypeImage),
		CompletionRC:   images,
		Resolution:     fmt.Sprintf("%dx%d", resp.Size[0], resp.Size[1]),
		CompletionDesc: fmt.Sprintf("images=%d", images),
	}
}

func (c *VisionUsageCounter) SegmentationResponse(resp *types.SegmentationResponse) {
	if resp == nil {
		return
	}
	images := int64(resp.Usage.Images)
	if images <= 0 {
		images = 1
	}
	c.usage = &Usage{
		DataType:       string(commontypes.DataTypeImage),
		CompletionRC:   images,
		Resolution:     fmt.Sprintf("%dx%d", resp.Size[0], resp.Size[1]),
		CompletionDesc: fmt.Sprintf("images=%d", images),
	}
}

func (c *VisionUsageCounter) Usage(_ context.Context) (*Usage, error) {
	if c.usage == nil {
		return nil, fmt.Errorf("no usage data available")
	}
	return c.usage, nil
}
