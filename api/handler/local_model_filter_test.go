package handler

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

func validLocalModelFilterRequest() *types.LocalModelFilterRequest {
	enabled := true
	allowEmpty := true
	return &types.LocalModelFilterRequest{
		Hardware: types.LocalModelFilterHardware{
			FreeDiskBytes: 100 * types.LocalModelFilterGiB,
			RAMBytes:      32 * types.LocalModelFilterGiB,
		},
		Capabilities: types.LocalModelFilterCapabilities{
			Formats:              []string{"GGUF", "safetensors"},
			Tasks:                []string{"text-generation"},
			Convert:              types.LocalModelFilterConvert{Enabled: &enabled, Architectures: []string{"LlamaForCausalLM"}},
			AllowEmptyImageClass: &allowEmpty,
			TaskAliases:          map[string]string{"Stable-Diffusion": "text-to-image"},
		},
		Filters: types.LocalModelFilterOptions{Sort: "most_download"},
	}
}

func TestNormalizeLocalModelFilterRequest_Defaults(t *testing.T) {
	req := validLocalModelFilterRequest()
	req.Capabilities.Convert.DiskMultiplier = 0
	require.NoError(t, normalizeLocalModelFilterRequest(req))

	require.Equal(t, 1, req.Page)
	require.Equal(t, types.LocalModelFilterDefaultPer, req.Per)
	require.Equal(t, types.LocalModelFilterDefaultDiskMultiplier, req.Capabilities.Convert.DiskMultiplier)
	require.Equal(t, []string{"gguf", "safetensors"}, req.Capabilities.Formats)
	require.Equal(t, map[string]string{"stable-diffusion": "text-to-image"}, req.Capabilities.TaskAliases)
}

func TestNormalizeLocalModelFilterRequest_Errors(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*types.LocalModelFilterRequest)
		want   string
	}{
		{
			name:   "empty formats",
			mutate: func(r *types.LocalModelFilterRequest) { r.Capabilities.Formats = nil },
			want:   "formats is required",
		},
		{
			name:   "blank format entry",
			mutate: func(r *types.LocalModelFilterRequest) { r.Capabilities.Formats = []string{"gguf", " "} },
			want:   "capabilities.formats must not contain empty entries",
		},
		{
			name: "blank native format entry",
			mutate: func(r *types.LocalModelFilterRequest) {
				r.Capabilities.NativeFormats = []string{""}
			},
			want: "capabilities.native_formats must not contain empty entries",
		},
		{
			name:   "unknown format",
			mutate: func(r *types.LocalModelFilterRequest) { r.Capabilities.Formats = []string{"unknown"} },
			want:   "must not contain unknown",
		},
		{
			name: "native not in formats",
			mutate: func(r *types.LocalModelFilterRequest) {
				r.Capabilities.NativeFormats = []string{"mlx"}
			},
			want: "must be included in formats",
		},
		{
			name:   "per too large",
			mutate: func(r *types.LocalModelFilterRequest) { r.Per = types.LocalModelFilterMaxPer + 1 },
			want:   "per must be <=",
		},
		{
			name:   "negative page",
			mutate: func(r *types.LocalModelFilterRequest) { r.Page = -1 },
			want:   "page must not be negative",
		},
		{
			name:   "negative per",
			mutate: func(r *types.LocalModelFilterRequest) { r.Per = -1 },
			want:   "per must not be negative",
		},
		{
			name:   "invalid sort",
			mutate: func(r *types.LocalModelFilterRequest) { r.Filters.Sort = "newest" },
			want:   "filters.sort must be one of",
		},
		{
			name: "invalid tag category",
			mutate: func(r *types.LocalModelFilterRequest) {
				r.Filters.Tags = []types.TagReq{{Name: "gguf", Category: "framework"}, {Name: "x", Category: "license"}}
			},
			want: "must be framework or task",
		},
		{
			name: "too many tags",
			mutate: func(r *types.LocalModelFilterRequest) {
				for i := 0; i <= types.LocalModelFilterMaxTags; i++ {
					r.Filters.Tags = append(r.Filters.Tags, types.TagReq{Name: "t", Category: "task"})
				}
			},
			want: "filters.tags must not exceed",
		},
		{
			name: "invalid alias target",
			mutate: func(r *types.LocalModelFilterRequest) {
				r.Capabilities.TaskAliases = map[string]string{"foo": "bar"}
			},
			want: "is not a supported task",
		},
		{
			name: "convert without architectures",
			mutate: func(r *types.LocalModelFilterRequest) {
				r.Capabilities.Convert.Architectures = nil
			},
			want: "architectures is required",
		},
		{
			name:   "disk multiplier too large",
			mutate: func(r *types.LocalModelFilterRequest) { r.Capabilities.Convert.DiskMultiplier = 65 },
			want:   "disk_multiplier must be between",
		},
		{
			name: "too many gpus",
			mutate: func(r *types.LocalModelFilterRequest) {
				for i := 0; i <= types.LocalModelFilterMaxGPUs; i++ {
					r.Hardware.GPUs = append(r.Hardware.GPUs, types.LocalModelFilterGPU{Vendor: "nvidia"})
				}
			},
			want: "hardware.gpus must not exceed",
		},
		{
			name: "disk budget too large",
			mutate: func(r *types.LocalModelFilterRequest) {
				r.Hardware.FreeDiskBytes = types.LocalModelFilterMaxDiskBytes + 1
			},
			want: "free_disk_bytes exceeds",
		},
		{
			name: "too many exclude paths",
			mutate: func(r *types.LocalModelFilterRequest) {
				for i := 0; i <= types.LocalModelFilterMaxExcludePaths; i++ {
					r.ExcludePaths = append(r.ExcludePaths, "org/model")
				}
			},
			want: "exclude_paths must not exceed",
		},
		{
			name: "params range inverted",
			mutate: func(r *types.LocalModelFilterRequest) {
				min, max := 10.0, 5.0
				r.Filters.ModelParamsMin = &min
				r.Filters.ModelParamsMax = &max
			},
			want: "model_params_min must not exceed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := validLocalModelFilterRequest()
			tt.mutate(req)
			err := normalizeLocalModelFilterRequest(req)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestNormalizeLocalModelFilterRequest_NativeFormatsCaseInsensitive(t *testing.T) {
	req := validLocalModelFilterRequest()
	req.Capabilities.Formats = []string{"safetensors", "MLX"}
	req.Capabilities.NativeFormats = []string{"mlx"}
	require.NoError(t, normalizeLocalModelFilterRequest(req))
	require.Equal(t, []string{"mlx", "safetensors"}, req.Capabilities.Formats)
	require.Equal(t, []string{"mlx"}, req.Capabilities.NativeFormats)
}

func TestNormalizeLocalModelFilterRequest_TrimsEmptyVocabularyItems(t *testing.T) {
	req := validLocalModelFilterRequest()
	req.Capabilities.QuantSubstrings = []string{" ", "4bit"}
	req.Capabilities.GGUFNonTextKeywords = []string{"Flux", "flux"}
	require.NoError(t, normalizeLocalModelFilterRequest(req))
	require.Equal(t, []string{"4bit"}, req.Capabilities.QuantSubstrings)
	require.Equal(t, []string{"flux"}, req.Capabilities.GGUFNonTextKeywords)
}

func TestNormalizeLocalModelFilterRequest_TagCaseAndWhitespace(t *testing.T) {
	req := validLocalModelFilterRequest()
	req.Filters.Tags = []types.TagReq{
		{Name: " Text-Generation ", Category: "TASK", Group: " multimodal "},
		{Name: "GGUF", Category: "Framework"},
	}
	require.NoError(t, normalizeLocalModelFilterRequest(req))
	require.Equal(t, []types.TagReq{
		{Name: "text-generation", Category: "task", Group: "multimodal"},
		{Name: "gguf", Category: "framework"},
	}, req.Filters.Tags)
}

func TestNormalizeLocalModelFilterRequest_EmptyTagName(t *testing.T) {
	req := validLocalModelFilterRequest()
	req.Filters.Tags = []types.TagReq{{Name: " ", Category: "task"}}
	require.ErrorContains(t, normalizeLocalModelFilterRequest(req), "filters.tags name must not be empty")
}

func TestNormalizeLocalModelFilterRequest_LongItem(t *testing.T) {
	req := validLocalModelFilterRequest()
	req.Capabilities.QuantSubstrings = []string{strings.Repeat("a", types.LocalModelFilterMaxVocabularyItemLength+1)}
	require.Error(t, normalizeLocalModelFilterRequest(req))
}

func TestNormalizeLocalModelFilterRequest_NormalizesExcludePaths(t *testing.T) {
	req := validLocalModelFilterRequest()
	req.ExcludePaths = []string{" org/model/ ", "org/model", "", "/", "org/other"}
	require.NoError(t, normalizeLocalModelFilterRequest(req))
	require.Equal(t, []string{"org/model", "org/other"}, req.ExcludePaths)
}

func TestNormalizeLocalModelFilterRequest_TTSNameTokensAreLowercased(t *testing.T) {
	req := validLocalModelFilterRequest()
	req.Capabilities.TTSNameTokens = []string{" Kokoro ", "Piper"}
	require.NoError(t, normalizeLocalModelFilterRequest(req))
	require.Equal(t, []string{"kokoro", "piper"}, req.Capabilities.TTSNameTokens)
}
