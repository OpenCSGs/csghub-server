package vision

import (
	"encoding/json"
	"os"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func testModel(task, runtimeFramework string) *types.Model {
	return &types.Model{
		BaseModel:         types.BaseModel{Task: task},
		InternalModelInfo: types.InternalModelInfo{RuntimeFramework: runtimeFramework},
	}
}

func TestCanHandle(t *testing.T) {
	tests := []struct {
		name    string
		adapter Adapter
		task    TaskKind
		model   *types.Model
		want    bool
	}{
		{
			name:    "zero shot on vision engine",
			adapter: NewZeroShotAdapter(),
			task:    types.TaskZeroShotObjectDetection,
			model:   testModel(string(types.TaskZeroShotObjectDetection), "vision"),
			want:    true,
		},
		{
			name:    "engine match is case insensitive",
			adapter: NewZeroShotAdapter(),
			task:    types.TaskZeroShotObjectDetection,
			model:   testModel(string(types.TaskZeroShotObjectDetection), " VISION "),
			want:    true,
		},
		{
			name:    "wrong task for adapter",
			adapter: NewZeroShotAdapter(),
			task:    types.TaskMaskGeneration,
			model:   testModel(string(types.TaskMaskGeneration), "vision"),
			want:    false,
		},
		{
			name:    "empty runtime framework",
			adapter: NewZeroShotAdapter(),
			task:    types.TaskZeroShotObjectDetection,
			model:   testModel(string(types.TaskZeroShotObjectDetection), ""),
			want:    false,
		},
		{
			name:    "other engine",
			adapter: NewZeroShotAdapter(),
			task:    types.TaskZeroShotObjectDetection,
			model:   testModel(string(types.TaskZeroShotObjectDetection), "paddleocr"),
			want:    false,
		},
		{
			name:    "empty deploy task",
			adapter: NewZeroShotAdapter(),
			task:    types.TaskZeroShotObjectDetection,
			model:   testModel("", "vision"),
			want:    false,
		},
		{
			name:    "deploy task does not match the request",
			adapter: NewZeroShotAdapter(),
			task:    types.TaskZeroShotObjectDetection,
			model:   testModel(string(types.TaskMaskGeneration), "vision"),
			want:    false,
		},
		{
			// model.Task is the comma-joined internal_model.tasks list; one
			// matching entry is enough (same rule as the PaddleX adapter).
			name:    "multi-label task list contains the request",
			adapter: NewSAMAdapter(),
			task:    types.TaskMaskGeneration,
			model:   testModel("text-generation, mask-generation", "vision"),
			want:    true,
		},
		{
			name:    "sam serves mask generation",
			adapter: NewSAMAdapter(),
			task:    types.TaskMaskGeneration,
			model:   testModel(string(types.TaskMaskGeneration), "vision"),
			want:    true,
		},
		{
			name:    "sam does not serve detection",
			adapter: NewSAMAdapter(),
			task:    types.TaskZeroShotObjectDetection,
			model:   testModel(string(types.TaskZeroShotObjectDetection), "vision"),
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, CanHandle(tt.adapter, tt.task, tt.model))
		})
	}
}

func TestRegistryGet(t *testing.T) {
	registry := NewRegistry()

	detect, ok := registry.Get(types.TaskZeroShotObjectDetection, testModel(string(types.TaskZeroShotObjectDetection), "vision"))
	assert.True(t, ok)
	assert.Equal(t, zeroShotAdapterName, detect.Name())

	segment, ok := registry.Get(types.TaskMaskGeneration, testModel(string(types.TaskMaskGeneration), "vision"))
	assert.True(t, ok)
	assert.Equal(t, samAdapterName, segment.Name())

	_, ok = registry.Get(types.TaskMaskGeneration, testModel(string(types.TaskMaskGeneration), "paddleocr"))
	assert.False(t, ok)

	_, ok = registry.Get(types.TaskMaskGeneration, nil)
	assert.False(t, ok)
}

// TestRegistryTasksMatchImageManifest locks the gateway task vocabulary to the
// image's REGISTRY. docker/inference/vision/registry_tasks.json is the single
// source of truth; the Dockerfile asserts the same file against server.py with
// an ast check. A missing file must fail the test, not skip it.
func TestRegistryTasksMatchImageManifest(t *testing.T) {
	data, err := os.ReadFile("../../../../docker/inference/vision/registry_tasks.json")
	require.NoError(t, err)

	var expected []string
	require.NoError(t, json.Unmarshal(data, &expected))

	registry := NewRegistry()
	tasks := make(map[string]struct{})
	for _, adapter := range registry.adapters {
		for _, task := range adapter.Tasks() {
			tasks[string(task)] = struct{}{}
		}
	}
	actual := make([]string, 0, len(tasks))
	for task := range tasks {
		actual = append(actual, task)
	}
	sort.Strings(actual)
	sort.Strings(expected)
	assert.Equal(t, expected, actual)
}

// TestDecodeImageCopiesMatch keeps the vision and easyocr images' decoder
// copies byte-identical. Engine directories are self-contained, so each image
// ships its own copy; a divergent I;16 scaling silently produces dark images,
// which is why the copies are compared here.
func TestDecodeImageCopiesMatch(t *testing.T) {
	visionCopy, err := os.ReadFile("../../../../docker/inference/vision/decode_image.py")
	require.NoError(t, err)
	easyocrCopy, err := os.ReadFile("../../../../docker/inference/easyocr/decode_image.py")
	require.NoError(t, err)
	assert.Equal(t, string(visionCopy), string(easyocrCopy),
		"docker/inference/vision/decode_image.py and docker/inference/easyocr/decode_image.py must stay identical")
}
