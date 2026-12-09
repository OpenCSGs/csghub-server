package types

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCapacityPolicy_ApplyDefaults(t *testing.T) {
	defaults := CapacityPolicy{
		MaxConcurrency:   32,
		MaxQueueDepth:    16,
		MaxTPM:           10000000,
		MaxRPM:           100,
		QueueWaitSeconds: 60,
	}

	t.Run("nil policy is a no-op", func(t *testing.T) {
		var p *CapacityPolicy
		p.ApplyDefaults(defaults)
		require.Nil(t, p)
	})

	t.Run("disabled policy is left untouched", func(t *testing.T) {
		p := &CapacityPolicy{Enabled: false, MaxConcurrency: -1}
		p.ApplyDefaults(defaults)
		require.Equal(t, &CapacityPolicy{Enabled: false, MaxConcurrency: -1}, p)
	})

	t.Run("enabled policy with all limits unset is default-filled as queue mode", func(t *testing.T) {
		p := &CapacityPolicy{Enabled: true}
		p.ApplyDefaults(defaults)
		// Queue mode: only concurrency + queue fields are filled; TPM/RPM
		// stay unset because they are not enforceable in queue mode.
		require.Equal(t, &CapacityPolicy{
			Enabled:          true,
			MaxConcurrency:   32,
			MaxQueueDepth:    16,
			QueueWaitSeconds: 60,
		}, p)
		require.True(t, p.QueueEnabled())
	})

	t.Run("any limit set keeps the whole policy untouched", func(t *testing.T) {
		p := &CapacityPolicy{Enabled: true, MaxConcurrency: 8}
		p.ApplyDefaults(defaults)
		// Unset fields stay zero (= unlimited for MaxTPM, unset for others);
		// defaults must not leak into partially configured policies.
		require.Equal(t, &CapacityPolicy{Enabled: true, MaxConcurrency: 8}, p)
	})

	t.Run("explicit MaxTPM=0 unlimited survives when other limits are set", func(t *testing.T) {
		p := &CapacityPolicy{Enabled: true, MaxConcurrency: 4, MaxQueueDepth: 4, MaxRPM: 4, QueueWaitSeconds: 30}
		p.ApplyDefaults(defaults)
		require.Equal(t, &CapacityPolicy{
			Enabled:          true,
			MaxConcurrency:   4,
			MaxQueueDepth:    4,
			MaxTPM:           0,
			MaxRPM:           4,
			QueueWaitSeconds: 30,
		}, p)
	})

	t.Run("non-positive default values are ignored", func(t *testing.T) {
		p := &CapacityPolicy{Enabled: true}
		p.ApplyDefaults(CapacityPolicy{MaxConcurrency: 0, MaxQueueDepth: -1, MaxTPM: 0, MaxRPM: -1, QueueWaitSeconds: 0})
		require.Equal(t, &CapacityPolicy{Enabled: true}, p)
	})
}

func TestCapacityPolicy_QueueEnabled(t *testing.T) {
	require.False(t, (&CapacityPolicy{}).QueueEnabled())
	require.False(t, (&CapacityPolicy{MaxQueueDepth: 16}).QueueEnabled())
	require.False(t, (&CapacityPolicy{QueueWaitSeconds: 60}).QueueEnabled())
	require.False(t, (&CapacityPolicy{MaxQueueDepth: 16, QueueWaitSeconds: 0}).QueueEnabled())
	require.False(t, (&CapacityPolicy{MaxQueueDepth: 0, QueueWaitSeconds: 60}).QueueEnabled())
	require.True(t, (&CapacityPolicy{MaxQueueDepth: 16, QueueWaitSeconds: 60}).QueueEnabled())
}

func TestCapacityPolicy_AllLimitsUnset(t *testing.T) {
	require.True(t, (&CapacityPolicy{}).AllLimitsUnset())
	require.True(t, (&CapacityPolicy{Enabled: true}).AllLimitsUnset())
	require.False(t, (&CapacityPolicy{MaxConcurrency: 1}).AllLimitsUnset())
	require.False(t, (&CapacityPolicy{MaxTPM: -1}).AllLimitsUnset())
	require.False(t, (&CapacityPolicy{QueueWaitSeconds: -1}).AllLimitsUnset())
}

func TestUpstreamCostResourceID_RoundTrip(t *testing.T) {
	for _, id := range []int64{1, 42, 1001} {
		resourceID := UpstreamCostResourceID(id)
		gotID, err := ParseUpstreamCostResourceID(resourceID)
		require.NoError(t, err)
		require.Equal(t, id, gotID)
	}
}

func TestParseUpstreamCostResourceID_Invalid(t *testing.T) {
	tests := []string{
		"",
		"thirdparty://42",
		"upstream://",
		"upstream://abc",
		"upstream://1.5",
		"upstream://0",
		"upstream://-3",
		"upstream://deepseek-r1/42",
	}
	for _, resourceID := range tests {
		t.Run(resourceID, func(t *testing.T) {
			_, err := ParseUpstreamCostResourceID(resourceID)
			require.Error(t, err)
		})
	}
}

func TestModelIDFromResourceID(t *testing.T) {
	tests := []struct {
		name             string
		resourceID       string
		includeInference bool
		want             string
	}{
		{name: "serverless accepted", resourceID: "csghub://serverless/ns/model", want: "ns/model"},
		{name: "inference rejected by default", resourceID: "csghub://inference/ns/model", want: ""},
		{name: "inference accepted when opted in", resourceID: "csghub://inference/ns/model", includeInference: true, want: "ns/model"},
		{name: "thirdparty", resourceID: "thirdparty://deepseek-r1", want: "deepseek-r1"},
		{name: "csghub no slash", resourceID: "csghub://serverless", want: ""},
		{name: "csghub empty model", resourceID: "csghub://serverless/", want: ""},
		{name: "csghub empty type", resourceID: "csghub:///ns/model", want: ""},
		{name: "csghub empty type and leading slash model", resourceID: "csghub:////ns/model", want: ""},
		{name: "thirdparty empty", resourceID: "thirdparty://", want: ""},
		{name: "upstream scheme", resourceID: "upstream://42", want: ""},
		{name: "empty", resourceID: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, ModelIDFromResourceID(tt.resourceID, tt.includeInference))
		})
	}
}

func TestInternalModelSyncTasks(t *testing.T) {
	tests := []struct {
		name string
		task string
		want []string
	}{
		{"multimodal task expands to both labels", "image-text-to-text", []string{"image-text-to-text", "text-generation"}},
		{"whitespace padded multimodal task expands", " image-text-to-text ", []string{"image-text-to-text", "text-generation"}},
		{"text-generation task yields a single label", "text-generation", []string{"text-generation"}},
		{"unknown task is carried as-is", "text-to-image", []string{"text-to-image"}},
		{"empty task yields no labels", "", nil},
		{"typed-decisions is not expanded to text-generation", "typed-decisions", []string{"typed-decisions"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, InternalModelSyncTasks(tt.task))
		})
	}
}

func TestEngineServesSystemOne(t *testing.T) {
	tests := []struct {
		name      string
		framework string
		want      bool
	}{
		{"laya serves SystemOne", string(Laya), true},
		{"llama.cpp serves SystemOne", string(LlamaCpp), true},
		{"amd llama.cpp serves SystemOne", string(AMDLlamaCpp), true},
		{"vllm serves SystemOne", string(VLLM), true},
		{"engine name is case and space insensitive", " VLLM ", true},
		{"nvidia vllm is not enabled", "nvidia-vllm", false},
		{"amd vllm is not enabled", "amd-vllm", false},
		{"ascend vllm is not enabled", "ascend-vllm", false},
		{"sglang is not enabled", "sglang", false},
		{"empty engine is not enabled", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, EngineServesSystemOne(tt.framework))
		})
	}
}

func TestEngineVersionServesSystemOne(t *testing.T) {
	tests := []struct {
		name      string
		framework string
		version   string
		want      bool
	}{
		{"vllm on the minimum version", string(VLLM), "v0.32.0", true},
		{"vllm on a newer version", string(VLLM), "v0.33.0", true},
		{"vllm on a prerelease of the minimum version", string(VLLM), "v0.32.0-rc1", false},
		{"vllm version without the v prefix", string(VLLM), "0.32.0", true},
		{"vllm before the minimum", string(VLLM), "v0.24.0", false},
		{"vllm with an unparsable version", string(VLLM), "latest", false},
		{"vllm with an empty version", string(VLLM), "", false},
		{"laya ignores the version", string(Laya), "0.3.22", true},
		{"llama.cpp ignores the version", string(LlamaCpp), "b6123", true},
		{"amd llama.cpp ignores the version", string(AMDLlamaCpp), "rocm6.3.1", true},
		{"engine outside the SystemOne set stays unsupported", "sglang", "v0.32.0", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, EngineVersionServesSystemOne(tt.framework, tt.version))
		})
	}
}

func TestEngineVersionComparable(t *testing.T) {
	tests := []struct {
		name      string
		framework string
		version   string
		want      bool
	}{
		{"vllm with a release version", string(VLLM), "v0.32.0", true},
		{"vllm with a prerelease version", string(VLLM), "v0.32.0-rc1", true},
		{"vllm with a vendor suffix", string(VLLM), "v0.9.2-cu118", true},
		{"vllm with a moving tag", string(VLLM), "latest", false},
		{"vllm with an empty version", string(VLLM), "", false},
		{"laya is not version gated", string(Laya), "0.3.22", true},
		{"llama.cpp is not version gated", string(LlamaCpp), "b6123", true},
		{"engine outside the SystemOne set", "sglang", "v0.32.0", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, EngineVersionComparable(tt.framework, tt.version))
		})
	}
}

func TestInternalModelInfo_TaskLabels(t *testing.T) {
	t.Run("sync-owned tasks list wins", func(t *testing.T) {
		info := &InternalModelInfo{Task: "image-text-to-text", Tasks: []string{"image-text-to-text", "text-generation"}}
		require.Equal(t, []string{"image-text-to-text", "text-generation"}, info.TaskLabels())
	})
	t.Run("falls back to raw task for legacy rows", func(t *testing.T) {
		info := &InternalModelInfo{Task: "image-text-to-text,text-generation"}
		require.Equal(t, []string{"image-text-to-text,text-generation"}, info.TaskLabels())
	})
	t.Run("empty info yields no labels", func(t *testing.T) {
		require.Nil(t, (&InternalModelInfo{}).TaskLabels())
	})
	t.Run("nil receiver yields no labels", func(t *testing.T) {
		var info *InternalModelInfo
		require.Nil(t, info.TaskLabels())
	})
}

func TestUpstreamMetadata_VideoSettingsRoundTrip(t *testing.T) {
	input := []byte(`{"seedance_reference_profile":"2.5","input_media_billed_separately":true,"protocol":"chat","responses":{"chat_adapter":{}}}`)
	var metadata UpstreamMetadata
	require.NoError(t, json.Unmarshal(input, &metadata))
	require.Equal(t, "2.5", metadata.SeedanceReferenceProfile)
	require.True(t, metadata.InputMediaBilledSeparately)
	require.NotNil(t, metadata.ResponsesChatAdapter)

	encoded, err := json.Marshal(metadata)
	require.NoError(t, err)
	require.JSONEq(t, string(input), string(encoded))
}
