package types

import "testing"

func TestClusterSubstrateEnabled(t *testing.T) {
	cases := []struct {
		name string
		cfg  map[string]string
		want bool
	}{
		{"nil map (old runner)", nil, false},
		{"missing key", map[string]string{ClusterCFGKubeSchedulerKey: "volcano"}, false},
		{"false", map[string]string{ClusterCFGSubstrateEnabledKey: "false"}, false},
		{"true", map[string]string{ClusterCFGSubstrateEnabledKey: "true"}, true},
	}
	for _, tc := range cases {
		if got := ClusterSubstrateEnabled(tc.cfg); got != tc.want {
			t.Errorf("%s: ClusterSubstrateEnabled = %v, want %v", tc.name, got, tc.want)
		}
	}
}
