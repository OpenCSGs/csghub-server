package component

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMatchProtectedBranchPattern(t *testing.T) {
	cases := []struct {
		pattern string
		branch  string
		want    bool
	}{
		{"main", "main", true},
		{"main", "main2", false},
		{"release/*", "release/v1", true},
		{"release/*", "release/v1/hotfix", true},
		{"release/*", "main", false},
		{"v?.*", "v1.0", true},
		{"v?.*", "v12.0", false},
		{"*", "any/branch", true},
		{"feature/?", "feature/a", true},
		{"feature/?", "feature/ab", false},
	}
	for _, tc := range cases {
		t.Run(tc.pattern+"/"+tc.branch, func(t *testing.T) {
			require.Equal(t, tc.want, matchProtectedBranchPattern(tc.pattern, tc.branch))
		})
	}
}

func TestValidateProtectedBranchPattern(t *testing.T) {
	require.NoError(t, validateProtectedBranchPattern("main"))
	require.NoError(t, validateProtectedBranchPattern("release/*"))
	require.Error(t, validateProtectedBranchPattern(""))
	require.Error(t, validateProtectedBranchPattern("/main"))
	require.Error(t, validateProtectedBranchPattern("main branch"))
	require.Error(t, validateProtectedBranchPattern("main\t"))
	require.Error(t, validateProtectedBranchPattern(string(make([]byte, 256))))
}
