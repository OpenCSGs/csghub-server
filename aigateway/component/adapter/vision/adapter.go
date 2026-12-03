package vision

import (
	"errors"
	"strings"

	"opencsg.com/csghub-server/aigateway/types"
)

// TaskKind re-exports the gateway task vocabulary for adapter implementations.
type TaskKind = types.TaskKind

var (
	// ErrUnsupportedOption reports a client option that is syntactically valid
	// but not supported by this release (for example interactive segmentation
	// prompts in phase 1). It maps to HTTP 400.
	ErrUnsupportedOption = errors.New("unsupported vision option")
	// ErrAdapterMismatch reports that the selected adapter does not implement
	// the sub-interface a task descriptor needs. It is a wiring error between
	// the descriptor and the registry, so it maps to HTTP 500.
	ErrAdapterMismatch = errors.New("vision adapter does not implement the task interface")
)

// RuntimeFrameworkVision is the engine_name of the vision runtime framework
// registered from configs/inference/vision.json.
const RuntimeFrameworkVision = "vision"

// DetectionInput carries everything an adapter needs to build the upstream
// detection request. It holds upstream fields only; RawResponse is a response
// concern and lives in ResponseOptions.
type DetectionInput struct {
	FileBytes     []byte
	Filename      string
	Labels        []string
	BoxThreshold  float64
	TextThreshold float64
	MaxBoxes      int
}

// SegmentationInput carries everything an adapter needs to build the upstream
// segmentation request.
type SegmentationInput struct {
	FileBytes  []byte
	Filename   string
	Mode       string
	MaxMasks   int
	MaskFormat string
}

// ResponseOptions controls response normalization, mirroring
// ocr.ResponseOptions. It only carries the source of response fields, never
// upstream business parameters (thresholds, limits, formats) - those belong to
// the *Input structs.
type ResponseOptions struct {
	ModelID     string // fills resp.Model
	RawResponse bool   // fills resp.RawResult
	// Mode is segmentation-only: it fills resp.Mode. TransformResponse only
	// receives the body and opts, so dispatch must copy the request mode here.
	Mode string
}

// Adapter is the base interface shared by every vision task adapter.
type Adapter interface {
	Name() string
	// Tasks declares the tasks this adapter supports. A multi-task model
	// returns several; the registry dispatches by requested task, never by
	// guessing from the model.
	Tasks() []TaskKind
	// RuntimeFrameworks declares the engines this adapter serves. Phase 1 is
	// ["vision"]; later engines (vision-video, yolo) are added here without
	// touching dispatch logic.
	RuntimeFrameworks() []string
	// EndpointPath is the upstream route for a task: the same model may serve
	// different tasks on different paths.
	EndpointPath(task TaskKind) string
}

// DetectionAdapter serves object detection tasks.
type DetectionAdapter interface {
	Adapter
	// RequiresLabels reports whether the task needs client-provided labels
	// (zero-shot) or not (fixed-class models in later phases).
	RequiresLabels() bool
	// BuildUpstreamRequest returns (body, content type, error). The multipart
	// boundary can only travel with the body, so callers must not guess it.
	BuildUpstreamRequest(in *DetectionInput) ([]byte, string, error)
	TransformResponse(body []byte, opts *ResponseOptions) (*types.DetectionResponse, error)
}

// SegmentationAdapter serves segmentation tasks.
type SegmentationAdapter interface {
	Adapter
	// Modes declares the supported mode values; the handler validates against
	// the adapter's declaration instead of a hard-coded set.
	Modes() []string
	BuildUpstreamRequest(in *SegmentationInput) ([]byte, string, error)
	TransformResponse(body []byte, opts *ResponseOptions) (*types.SegmentationResponse, error)
}

// Registry dispatches by (task, model). It must not be reduced to
// GetAdapter(model): one model may serve several tasks (for example a future
// Florence-2, or SAM once interactive segmentation lands), and a model-only
// lookup would make the second task unreachable.
type Registry struct {
	adapters []Adapter
}

func NewRegistry() *Registry {
	return &Registry{
		adapters: []Adapter{
			NewZeroShotAdapter(),
			NewSAMAdapter(),
		},
	}
}

// Get returns the first adapter that declares the task and can handle the
// model.
func (r *Registry) Get(task TaskKind, model *types.Model) (Adapter, bool) {
	if model == nil {
		return nil, false
	}
	for _, adapter := range r.adapters {
		if CanHandle(adapter, task, model) {
			return adapter, true
		}
	}
	return nil, false
}

// CanHandle reports whether the adapter serves the task for this model.
// RuntimeFramework matching is case-insensitive and never hard-codes "vision",
// so a new engine only needs to be added to RuntimeFrameworks().
func CanHandle(adapter Adapter, task TaskKind, model *types.Model) bool {
	if adapter == nil || model == nil {
		return false
	}
	tasks := adapter.Tasks()
	if !containsTask(tasks, task) {
		return false
	}
	if !containsFramework(adapter.RuntimeFrameworks(), model.RuntimeFramework) {
		return false
	}
	// A single-task adapter also requires the model's task labels to contain
	// the requested task, otherwise a SAM model calling /v1/detections would be
	// routed to the detection adapter (both declare the vision engine) and hit
	// an unregistered upstream route. model.Task is a comma-separated label
	// list (buildInternalModel joins internal_model.tasks), so match per entry.
	// Multi-task adapters skip this: their capability list is Tasks().
	if len(tasks) == 1 {
		for _, label := range strings.Split(model.Task, ",") {
			if strings.EqualFold(strings.TrimSpace(label), string(task)) {
				return true
			}
		}
		return false
	}
	return true
}

func containsTask(tasks []TaskKind, task TaskKind) bool {
	for _, candidate := range tasks {
		if candidate == task {
			return true
		}
	}
	return false
}

func containsFramework(frameworks []string, framework string) bool {
	framework = strings.TrimSpace(framework)
	if framework == "" {
		return false
	}
	for _, candidate := range frameworks {
		if strings.EqualFold(strings.TrimSpace(candidate), framework) {
			return true
		}
	}
	return false
}
