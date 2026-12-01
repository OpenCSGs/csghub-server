package vision

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"opencsg.com/csghub-server/aigateway/types"
)

const (
	zeroShotAdapterName = "zeroshot"
	detectEndpointPath  = "/detect"
	defaultMaxBoxes     = 100
)

// ZeroShotAdapter serves Grounding DINO and OWLv2 through the same upstream
// /detect contract. Both models are zero-shot detectors, so one adapter covers
// them; the runtime picks the actual model from the weights it loaded.
type ZeroShotAdapter struct{}

func NewZeroShotAdapter() *ZeroShotAdapter {
	return &ZeroShotAdapter{}
}

func (a *ZeroShotAdapter) Name() string {
	return zeroShotAdapterName
}

func (a *ZeroShotAdapter) Tasks() []TaskKind {
	return []TaskKind{types.TaskZeroShotObjectDetection}
}

func (a *ZeroShotAdapter) RuntimeFrameworks() []string {
	return []string{RuntimeFrameworkVision}
}

func (a *ZeroShotAdapter) EndpointPath(task TaskKind) string {
	if task == types.TaskZeroShotObjectDetection {
		return detectEndpointPath
	}
	return ""
}

func (a *ZeroShotAdapter) RequiresLabels() bool {
	return true
}

func (a *ZeroShotAdapter) BuildUpstreamRequest(in *DetectionInput) ([]byte, string, error) {
	if in == nil || len(in.FileBytes) == 0 {
		return nil, "", fmt.Errorf("detection input file is empty")
	}
	// Thresholds are passed through unchanged: 0 is a valid value that means
	// "keep everything", and the handler fills the defaults for omitted fields.
	// Only max_boxes is defaulted here, because 0 is outside the upstream
	// range (1-500) and therefore cannot be a meaningful client value.
	maxBoxes := in.MaxBoxes
	if maxBoxes == 0 {
		maxBoxes = defaultMaxBoxes
	}

	return buildMultipart(func(writer *multipart.Writer) error {
		if err := writeFileField(writer, "file", in.Filename, in.FileBytes); err != nil {
			return err
		}
		if err := writer.WriteField("labels", strings.Join(in.Labels, ",")); err != nil {
			return err
		}
		if err := writer.WriteField("box_threshold", strconv.FormatFloat(in.BoxThreshold, 'f', -1, 64)); err != nil {
			return err
		}
		if err := writer.WriteField("text_threshold", strconv.FormatFloat(in.TextThreshold, 'f', -1, 64)); err != nil {
			return err
		}
		return writer.WriteField("max_boxes", strconv.Itoa(maxBoxes))
	})
}

// detectResponse mirrors the upstream /detect contract.
type detectResponse struct {
	Size    []int          `json:"size"`
	Objects []detectObject `json:"objects"`
}

type detectObject struct {
	Label string    `json:"label"`
	Score float64   `json:"score"`
	Box   []float64 `json:"box"`
}

func (a *ZeroShotAdapter) TransformResponse(body []byte, opts *ResponseOptions) (*types.DetectionResponse, error) {
	var upstream detectResponse
	if err := json.Unmarshal(body, &upstream); err != nil {
		return nil, fmt.Errorf("decode vision detection response: %w", err)
	}
	if len(upstream.Size) != 2 || upstream.Size[0] <= 0 || upstream.Size[1] <= 0 {
		return nil, fmt.Errorf("invalid detection response size %v", upstream.Size)
	}
	width, height := upstream.Size[0], upstream.Size[1]

	resp := &types.DetectionResponse{
		ID:      types.NewDetectionResponseID(),
		Object:  types.DetectionResponseObject,
		Created: time.Now().Unix(),
		Size:    [2]int{width, height},
		Data:    make([]types.DetectedBox, 0, len(upstream.Objects)),
		Usage:   types.VisionUsage{Images: 1},
	}
	if opts != nil {
		resp.Model = opts.ModelID
	}

	for _, object := range upstream.Objects {
		if len(object.Box) != 4 {
			return nil, fmt.Errorf("invalid detection box %v", object.Box)
		}
		box := clampBBox(object.Box[0], object.Box[1], object.Box[2], object.Box[3], float64(width), float64(height))
		resp.Data = append(resp.Data, types.DetectedBox{
			Label:         object.Label,
			Score:         clampScore(object.Score),
			Box:           box,
			BoxNormalized: normalizeBBox(box, float64(width), float64(height)),
		})
	}

	if opts != nil && opts.RawResponse {
		var raw any
		if err := json.Unmarshal(body, &raw); err == nil {
			resp.RawResult = raw
		}
	}
	return resp, nil
}

func clampBBox(xmin, ymin, xmax, ymax, width, height float64) types.BBox {
	xmin = clampFloat(xmin, 0, width)
	ymin = clampFloat(ymin, 0, height)
	xmax = clampFloat(xmax, 0, width)
	ymax = clampFloat(ymax, 0, height)
	if xmax < xmin {
		xmin, xmax = xmax, xmin
	}
	if ymax < ymin {
		ymin, ymax = ymax, ymin
	}
	return types.BBox{XMin: xmin, YMin: ymin, XMax: xmax, YMax: ymax}
}

func normalizeBBox(box types.BBox, width, height float64) types.BBox {
	return types.BBox{
		XMin: box.XMin / width,
		YMin: box.YMin / height,
		XMax: box.XMax / width,
		YMax: box.YMax / height,
	}
}

func clampScore(score float64) float64 {
	return clampFloat(score, 0, 1)
}

func clampFloat(value, min, max float64) float64 {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

func buildMultipart(write func(writer *multipart.Writer) error) ([]byte, string, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := write(writer); err != nil {
		_ = writer.Close()
		return nil, "", err
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), writer.FormDataContentType(), nil
}

func writeFileField(writer *multipart.Writer, field, filename string, data []byte) error {
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, filename))
	header.Set("Content-Type", "application/octet-stream")
	part, err := writer.CreatePart(header)
	if err != nil {
		return err
	}
	_, err = part.Write(data)
	return err
}
