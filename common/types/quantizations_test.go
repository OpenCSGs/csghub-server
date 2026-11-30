package types_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

// TestQuantizationsUnmarshalJSON checks that persisted quantizations decode
// from a JSON array and that legacy non-array values decode to an empty list
// instead of failing the whole row.
func TestQuantizationsUnmarshalJSON(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want types.Quantizations
	}{
		{
			name: "array",
			in:   `[{"version":"Q4_K_M","type":"Q4_K_M","mini_gpu_memory_gb":5.2}]`,
			want: types.Quantizations{{VERSION: "Q4_K_M", TYPE: "Q4_K_M", MiniGPUMemoryGB: 5.2}},
		},
		{name: "empty array", in: `[]`, want: types.Quantizations{}},
		{name: "null", in: `null`, want: nil},
		{name: "object", in: `{"a":1}`, want: nil},
		{name: "string", in: `"abc"`, want: nil},
		{name: "number", in: `3`, want: nil},
		{name: "array with invalid element", in: `["abc"]`, want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got types.Quantizations
			require.NoError(t, json.Unmarshal([]byte(tt.in), &got))
			require.Equal(t, tt.want, got)
		})
	}
}
