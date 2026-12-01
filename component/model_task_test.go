package component

import (
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func TestResolveDeployTask_ASR(t *testing.T) {
	tests := []struct {
		name string
		tags []database.Tag
	}{
		{
			name: "canonical hf task",
			tags: []database.Tag{{Name: string(types.AutomaticSpeechRecognition)}},
		},
		{
			name: "legacy auto speech recognition tag",
			tags: []database.Tag{{Name: string(types.AutoSpeechRecognition)}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, string(types.AutomaticSpeechRecognition), resolveDeployTask(tt.tags, string(types.LlamaCpp), "b11785"))
		})
	}
}

func TestResolveDeployTask_Image2Image(t *testing.T) {
	task := resolveDeployTask([]database.Tag{{Name: string(types.Image2Image)}}, string(types.LlamaCpp), "b11785")

	require.Equal(t, string(types.Image2Image), task)
}

func TestResolveDeployTask_TextRanking(t *testing.T) {
	task := resolveDeployTask([]database.Tag{{Name: string(types.TextRanking)}}, string(types.LlamaCpp), "b11785")

	require.Equal(t, string(types.TextRanking), task)
}

func TestResolveDeployTask_TextToAudio(t *testing.T) {
	task := resolveDeployTask([]database.Tag{{Name: string(types.TextToAudio)}}, string(types.LlamaCpp), "b11785")

	require.Equal(t, string(types.TextToAudio), task)
}

func TestResolveDeployTask_AudioDrivenVideo(t *testing.T) {
	tasks := []types.PipelineTask{
		types.AudioText2Video,
		types.AudioImageText2Video,
		types.AudioDrivenVideoContinuation,
	}
	for _, task := range tasks {
		t.Run(string(task), func(t *testing.T) {
			tags := []database.Tag{{Name: string(task)}}

			require.Equal(t, string(task), resolveDeployTask(tags, string(types.LlamaCpp), "b11785"))
		})
	}
}

func TestResolveDeployTask_OpticalCharacterRecognition(t *testing.T) {
	task := resolveDeployTask([]database.Tag{{Name: string(types.OpticalCharacterRecognition)}}, string(types.LlamaCpp), "b11785")

	require.Equal(t, string(types.OpticalCharacterRecognition), task)
}

func TestResolveDeployTask_VisionTasks(t *testing.T) {
	tests := []struct {
		name             string
		tag              types.PipelineTask
		runtimeFramework string
		want             string
	}{
		{
			name:             "mask generation on vision engine",
			tag:              types.MaskGeneration,
			runtimeFramework: "vision",
			want:             string(types.MaskGeneration),
		},
		{
			name:             "zero shot object detection on vision engine",
			tag:              types.ZeroShotObjectDetection,
			runtimeFramework: "vision",
			want:             string(types.ZeroShotObjectDetection),
		},
		{
			name:             "mask generation on other engine keeps fallback",
			tag:              types.MaskGeneration,
			runtimeFramework: string(types.LlamaCpp),
			want:             string(types.TextGeneration),
		},
		{
			name:             "zero shot object detection on other engine keeps fallback",
			tag:              types.ZeroShotObjectDetection,
			runtimeFramework: "paddleocr",
			want:             string(types.TextGeneration),
		},
		{
			name:             "vision engine without vision tags keeps built-in mapping",
			tag:              types.TextGeneration,
			runtimeFramework: "vision",
			want:             string(types.TextGeneration),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tags := []database.Tag{{Name: string(tt.tag)}}

			require.Equal(t, tt.want, resolveDeployTask(tags, tt.runtimeFramework, "1.0.0"))
		})
	}
}

// A repository can carry a generic tag next to a vision one, and the tag order
// returned by the database is not guaranteed. The vision engine must resolve
// its own task in both orders, and every other engine must keep the generic
// mapping.
func TestResolveDeployTask_VisionTaskWinsOverGenericTags(t *testing.T) {
	textGeneration := database.Tag{Name: string(types.TextGeneration)}
	maskGeneration := database.Tag{Name: string(types.MaskGeneration)}
	zeroShot := database.Tag{Name: string(types.ZeroShotObjectDetection)}

	tests := []struct {
		name             string
		tags             []database.Tag
		runtimeFramework string
		want             string
	}{
		{
			name:             "generic tag first",
			tags:             []database.Tag{textGeneration, maskGeneration},
			runtimeFramework: "vision",
			want:             string(types.MaskGeneration),
		},
		{
			name:             "vision tag first",
			tags:             []database.Tag{maskGeneration, textGeneration},
			runtimeFramework: "vision",
			want:             string(types.MaskGeneration),
		},
		{
			name:             "zero shot behind generic tag",
			tags:             []database.Tag{textGeneration, zeroShot},
			runtimeFramework: "vision",
			want:             string(types.ZeroShotObjectDetection),
		},
		{
			name:             "both vision tags resolve deterministically",
			tags:             []database.Tag{zeroShot, textGeneration, maskGeneration},
			runtimeFramework: "vision",
			want:             string(types.MaskGeneration),
		},
		{
			name:             "other engine keeps the generic mapping",
			tags:             []database.Tag{textGeneration, maskGeneration},
			runtimeFramework: string(types.LlamaCpp),
			want:             string(types.TextGeneration),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, resolveDeployTask(tt.tags, tt.runtimeFramework, "1.0.0"))
		})
	}
}

func TestResolveDeployTask_Text2VideoSynthesis(t *testing.T) {
	tests := []struct {
		name string
		tags []database.Tag
	}{
		{
			name: "platform text-to-video tag",
			tags: []database.Tag{{Name: string(types.Text2Video)}},
		},
		{
			name: "upstream text-to-video-synthesis tag",
			tags: []database.Tag{{Name: string(types.Text2VideoSynthesis)}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, string(types.Text2Video), resolveDeployTask(tt.tags, string(types.LlamaCpp), "b11785"))
		})
	}
}

func TestResolveDeployTask_DecisionTags(t *testing.T) {
	tests := []struct {
		name string
		tags []database.Tag
		want string
		// engine is the deploy runtime framework; empty means llama.cpp, the
		// engine most decision models are deployed on.
		engine string
		// version is the deploy image version; empty means a llama.cpp build,
		// whose version does not gate SystemOne.
		version string
	}{
		{
			name: "decision-model tag",
			tags: []database.Tag{{Name: "decision-model"}},
			want: string(types.TypedDecisions),
		},
		{
			name: "decision-model with feature-extraction tag",
			tags: []database.Tag{{Name: "decision-model"}, {Name: string(types.FeatureExtraction)}},
			want: string(types.TypedDecisions),
		},
		{
			name: "decision-model with image-text-to-text tag",
			tags: []database.Tag{{Name: "decision-model"}, {Name: string(types.ImageText2Text)}},
			want: string(types.TypedDecisions),
		},
		{
			name: "decision-model with text-classification tag",
			tags: []database.Tag{{Name: "decision-model"}, {Name: "text-classification"}},
			want: string(types.TypedDecisions),
		},
		{
			name: "decision-model with zero-shot-classification tag",
			tags: []database.Tag{{Name: "decision-model"}, {Name: "zero-shot-classification"}},
			want: string(types.TypedDecisions),
		},
		{
			name: "decision tag",
			tags: []database.Tag{{Name: "decision"}},
			want: string(types.TypedDecisions),
		},
		{
			name: "decision tag with image-text-to-text tag",
			tags: []database.Tag{{Name: "decision"}, {Name: string(types.ImageText2Text)}},
			want: string(types.TypedDecisions),
		},
		{
			name: "decision tag with gguf tags",
			tags: []database.Tag{{Name: "decision"}, {Name: "gguf"}, {Name: "llama.cpp"}},
			want: string(types.TypedDecisions),
		},
		{
			name: "system-one with jev tag",
			tags: []database.Tag{{Name: "system-one"}, {Name: "jev"}},
			want: string(types.TypedDecisions),
		},
		{
			name: "system-one with laya tag",
			tags: []database.Tag{{Name: "system-one"}, {Name: "laya"}},
			want: string(types.TypedDecisions),
		},
		{
			name: "system-one with laya wins over text-generation tag",
			tags: []database.Tag{{Name: "system-one"}, {Name: "laya"}, {Name: string(types.TextGeneration)}},
			want: string(types.TypedDecisions),
		},
		{
			name: "system-one with jev and system-two tags",
			tags: []database.Tag{{Name: "system-one"}, {Name: "system-two"}, {Name: "jev"}},
			want: string(types.TypedDecisions),
		},
		{
			name: "system-one without jev or laya",
			tags: []database.Tag{{Name: "system-one"}},
			want: string(types.TextGeneration),
		},
		{
			name: "jev without system-one",
			tags: []database.Tag{{Name: "jev"}},
			want: string(types.TextGeneration),
		},
		{
			name: "system-2 decision model is not matched",
			tags: []database.Tag{{Name: "typed-decisions"}, {Name: "jev"}, {Name: "decision-index"}, {Name: "system-two"}},
			want: string(types.TextGeneration),
		},
		{
			name: "decision-index alone is not matched",
			tags: []database.Tag{{Name: "decision-index"}},
			want: string(types.TextGeneration),
		},
		{
			name: "text-generation tag",
			tags: []database.Tag{{Name: string(types.TextGeneration)}},
			want: string(types.TextGeneration),
		},
		{
			name: "image-text-to-text tag",
			tags: []database.Tag{{Name: string(types.ImageText2Text)}},
			want: string(types.ImageText2Text),
		},
		{
			name: "no tags falls back to text-generation",
			want: string(types.TextGeneration),
		},
		{
			name:   "decision-model on an engine without SystemOne keeps built-in task",
			tags:   []database.Tag{{Name: "decision-model"}},
			want:   string(types.TextGeneration),
			engine: "sglang",
		},
		{
			name:    "decision-model on vllm gets typed-decisions",
			tags:    []database.Tag{{Name: "decision-model"}},
			want:    string(types.TypedDecisions),
			engine:  string(types.VLLM),
			version: "v0.32.0",
		},
		{
			name:    "decision-model on an old vllm image keeps built-in task",
			tags:    []database.Tag{{Name: "decision-model"}},
			want:    string(types.TextGeneration),
			engine:  string(types.VLLM),
			version: "v0.24.0",
		},
		{
			name:    "system-one with jev on vllm gets typed-decisions",
			tags:    []database.Tag{{Name: "system-one"}, {Name: "jev"}},
			want:    string(types.TypedDecisions),
			engine:  string(types.VLLM),
			version: "v0.32.0",
		},
		{
			name:   "decision-model with image-text-to-text on sglang keeps built-in task",
			tags:   []database.Tag{{Name: "decision-model"}, {Name: string(types.ImageText2Text)}},
			want:   string(types.ImageText2Text),
			engine: "sglang",
		},
		{
			name:   "system-one with laya on an engine without SystemOne keeps built-in task",
			tags:   []database.Tag{{Name: "system-one"}, {Name: "laya"}},
			want:   string(types.TextGeneration),
			engine: "sglang",
		},
		{
			name:   "laya engine without decision tags keeps built-in task",
			tags:   []database.Tag{{Name: string(types.TextGeneration)}},
			want:   string(types.TextGeneration),
			engine: "laya",
		},
		{
			name: "decision tag with text-generation tag keeps chat task",
			tags: []database.Tag{{Name: "decision"}, {Name: string(types.TextGeneration)}},
			want: string(types.TextGeneration),
		},
		{
			name: "decision-model with text-generation tag still wins",
			tags: []database.Tag{{Name: "decision-model"}, {Name: string(types.TextGeneration)}},
			want: string(types.TypedDecisions),
		},
	}

	for _, tt := range tests {
		engine := tt.engine
		if engine == "" {
			engine = string(types.LlamaCpp)
		}
		version := tt.version
		if version == "" {
			version = "b11785"
		}
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, resolveDeployTask(tt.tags, engine, version))
		})
	}
}

func TestResolveDeployTaskReferenceToVideo(t *testing.T) {
	tags := []database.Tag{{Name: "text-to-audio-video"}, {Name: string(types.Reference2Video)}, {Name: "video-generation"}}
	require.Equal(t, string(types.Image2Video), resolveDeployTask(tags, string(types.LlamaCpp), "b11785"))
}
