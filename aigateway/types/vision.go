package types

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	commontypes "opencsg.com/csghub-server/common/types"
)

// TaskKind is the vision pipeline task vocabulary. It is an alias of
// common/types.PipelineTask so that the gateway, deploy.Task, HF_TASK and the
// runtime registry share exactly one set of values at compile time.
//
// Exception: image-object-detection is a platform built-in model-scope tag, not
// an HF pipeline task; it is only kept as a legacy alias of object-detection and
// must not be used as the primary task name.
type TaskKind = commontypes.PipelineTask

const (
	TaskZeroShotObjectDetection TaskKind = commontypes.ZeroShotObjectDetection
	TaskMaskGeneration          TaskKind = commontypes.MaskGeneration
	// Reserved for later phases; each one gets a common/types constant when it
	// is implemented.
	TaskObjectDetection     TaskKind = "object-detection"
	TaskDepthEstimation     TaskKind = "depth-estimation"
	TaskImageClassification TaskKind = "image-classification"
	TaskImageSegmentation   TaskKind = "image-segmentation"
	TaskBackgroundRemoval   TaskKind = "background-removal"
)

const (
	DetectionResponseObject    = "detection.result"
	SegmentationResponseObject = "segmentation.result"
)

// NewDetectionResponseID generates the public id for a detection result.
func NewDetectionResponseID() string {
	return fmt.Sprintf("det_%s", strings.ReplaceAll(uuid.NewString(), "-", ""))
}

// NewSegmentationResponseID generates the public id for a segmentation result.
func NewSegmentationResponseID() string {
	return fmt.Sprintf("seg_%s", strings.ReplaceAll(uuid.NewString(), "-", ""))
}

// DetectionRequest carries the normalized multipart form values of a
// /v1/detections call.
type DetectionRequest struct {
	Model         string
	Labels        []string // optional for fixed-class models (later phases)
	BoxThreshold  float64  // default 0.3
	TextThreshold float64  // default 0.25
	MaxBoxes      int      // default 100, max 500; truncate by score
	RawResponse   bool
}

// DetectionResponse is the AIGateway-owned normalized detection result.
type DetectionResponse struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	Model   string `json:"model"`
	// Size is [width,height] in pixels: the reference frame for Box.
	Size      [2]int        `json:"size"`
	Data      []DetectedBox `json:"data"`
	Usage     VisionUsage   `json:"usage"`
	RawResult any           `json:"raw_result,omitempty"`
}

// DetectedBox is one detected object with pixel and normalized coordinates.
type DetectedBox struct {
	Label         string  `json:"label"`
	Score         float64 `json:"score"`
	Box           BBox    `json:"box"`            // pixel coordinates
	BoxNormalized BBox    `json:"box_normalized"` // 0-1
}

// BBox is a rectangle. The json tags are required: without them the fields are
// serialized as XMin/YMin/XMax/YMax.
type BBox struct {
	XMin float64 `json:"xmin"`
	YMin float64 `json:"ymin"`
	XMax float64 `json:"xmax"`
	YMax float64 `json:"ymax"`
}

// SegmentationRequest carries the normalized multipart form values of a
// /v1/segmentations call.
type SegmentationRequest struct {
	Model      string
	Mode       string // auto (phase 1) | point/box (phase 2); default auto
	MaxMasks   int    // rle: 1-500 default 100; png: 1-50 default 50
	MaskFormat string // rle | png
	// Points/Boxes are parsed and rejected while non-empty in phase 1; the
	// fields are added here when interactive segmentation is implemented.
	RawResponse bool
}

// SegmentationResponse is the AIGateway-owned normalized segmentation result.
type SegmentationResponse struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	Model   string `json:"model"`
	Mode    string `json:"mode"`
	// Size is [width,height] in pixels: the reference frame for Mask.Box.
	Size      [2]int        `json:"size"`
	Masks     []SegmentMask `json:"masks"`
	Usage     VisionUsage   `json:"usage"`
	RawResult any           `json:"raw_result,omitempty"`
}

// SegmentMask is one segmentation mask. Size is [height,width] because COCO
// RLE counts are column-major and bound to that order; it intentionally differs
// from the response-level Size ([width,height]).
type SegmentMask struct {
	Index  int     `json:"index"`
	Label  string  `json:"label,omitempty"`
	Score  float64 `json:"score"`
	Box    *BBox   `json:"box,omitempty"`
	Size   [2]int  `json:"size"`
	Counts []int   `json:"counts,omitempty"`
	PNG    string  `json:"png,omitempty"`
}

// VisionUsage reports the billable dimensions of a vision request. Frames and
// Duration are reserved for asynchronous video tasks.
type VisionUsage struct {
	Images   int     `json:"images"`
	Frames   int     `json:"frames,omitempty"`
	Duration float64 `json:"duration,omitempty"`
}
