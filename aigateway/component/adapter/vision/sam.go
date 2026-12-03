package vision

import (
	"encoding/json"
	"fmt"
	"mime/multipart"
	"strconv"
	"time"

	"opencsg.com/csghub-server/aigateway/types"
)

const (
	samAdapterName      = "sam"
	segmentEndpointPath = "/segment"
	samModeAuto         = "auto"
	samMaskFormatRLE    = "rle"
)

// SAMAdapter serves automatic whole-image segmentation through the upstream
// /segment contract.
type SAMAdapter struct{}

func NewSAMAdapter() *SAMAdapter {
	return &SAMAdapter{}
}

func (a *SAMAdapter) Name() string {
	return samAdapterName
}

func (a *SAMAdapter) Tasks() []TaskKind {
	return []TaskKind{types.TaskMaskGeneration}
}

func (a *SAMAdapter) RuntimeFrameworks() []string {
	return []string{RuntimeFrameworkVision}
}

func (a *SAMAdapter) EndpointPath(task TaskKind) string {
	if task == types.TaskMaskGeneration {
		return segmentEndpointPath
	}
	return ""
}

func (a *SAMAdapter) Modes() []string {
	return []string{samModeAuto}
}

func (a *SAMAdapter) BuildUpstreamRequest(in *SegmentationInput) ([]byte, string, error) {
	if in == nil || len(in.FileBytes) == 0 {
		return nil, "", fmt.Errorf("segmentation input file is empty")
	}
	mode := in.Mode
	if mode == "" {
		mode = samModeAuto
	}
	maskFormat := in.MaskFormat
	if maskFormat == "" {
		maskFormat = samMaskFormatRLE
	}

	return buildMultipart(func(writer *multipart.Writer) error {
		if err := writeFileField(writer, "file", in.Filename, in.FileBytes); err != nil {
			return err
		}
		if err := writer.WriteField("mode", mode); err != nil {
			return err
		}
		if err := writer.WriteField("max_masks", strconv.Itoa(in.MaxMasks)); err != nil {
			return err
		}
		return writer.WriteField("mask_format", maskFormat)
	})
}

// segmentResponse mirrors the upstream /segment contract. Mask size is
// [height,width] because COCO RLE counts are column-major.
type segmentResponse struct {
	Size  []int         `json:"size"`
	Masks []segmentMask `json:"masks"`
}

type segmentMask struct {
	Label  string    `json:"label"`
	Score  float64   `json:"score"`
	Box    []float64 `json:"box"`
	Size   []int     `json:"size"`
	Counts []int     `json:"counts"`
	PNG    string    `json:"png"`
}

func (a *SAMAdapter) TransformResponse(body []byte, opts *ResponseOptions) (*types.SegmentationResponse, error) {
	var upstream segmentResponse
	if err := json.Unmarshal(body, &upstream); err != nil {
		return nil, fmt.Errorf("decode vision segmentation response: %w", err)
	}
	if len(upstream.Size) != 2 || upstream.Size[0] <= 0 || upstream.Size[1] <= 0 {
		return nil, fmt.Errorf("invalid segmentation response size %v", upstream.Size)
	}
	width, height := upstream.Size[0], upstream.Size[1]

	resp := &types.SegmentationResponse{
		ID:      types.NewSegmentationResponseID(),
		Object:  types.SegmentationResponseObject,
		Created: time.Now().Unix(),
		Size:    [2]int{width, height},
		Masks:   make([]types.SegmentMask, 0, len(upstream.Masks)),
		Usage:   types.VisionUsage{Images: 1},
	}
	if opts != nil {
		resp.Model = opts.ModelID
		resp.Mode = opts.Mode
	}
	if resp.Mode == "" {
		resp.Mode = samModeAuto
	}

	for i, mask := range upstream.Masks {
		segment := types.SegmentMask{
			Index:  i,
			Label:  mask.Label,
			Score:  clampScore(mask.Score),
			Counts: mask.Counts,
			PNG:    mask.PNG,
		}
		if len(mask.Size) == 2 && mask.Size[0] > 0 && mask.Size[1] > 0 {
			segment.Size = [2]int{mask.Size[0], mask.Size[1]}
		} else {
			// A mask always covers the whole image when the upstream omits its
			// own size; keep the field populated so COCO consumers can decode.
			segment.Size = [2]int{height, width}
		}
		if len(mask.Box) == 4 {
			box := clampBBox(mask.Box[0], mask.Box[1], mask.Box[2], mask.Box[3], float64(width), float64(height))
			segment.Box = &box
		}
		resp.Masks = append(resp.Masks, segment)
	}

	if opts != nil && opts.RawResponse {
		var raw any
		if err := json.Unmarshal(body, &raw); err == nil {
			resp.RawResult = raw
		}
	}
	return resp, nil
}
