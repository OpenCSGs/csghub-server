package common

import (
	"strconv"
	"testing"
)

func TestValidCSGRelayUpstreamPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{path: "/v1/agents", want: true},
		{path: "/v1/agents/agt_example/connect", want: true},
		{path: "/v1/responses/", want: true},
		{path: "/v1/", want: false},
		{path: "", want: false},
		{path: "/agents", want: false},
		{path: "/v1//agents", want: false},
		{path: "/v1/./agents", want: false},
		{path: "/v1/../agents", want: false},
		{path: "/v1/agents\\connect", want: false},
		{path: "/v1/agen\tts", want: false},
	}
	for i, test := range tests {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			if got := ValidCSGRelayUpstreamPath(test.path); got != test.want {
				t.Fatalf("ValidCSGRelayUpstreamPath(%q) = %v, want %v", test.path, got, test.want)
			}
		})
	}
}

func TestIsCSGRelayAdminPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{path: "/v1/admin", want: true},
		{path: "/v1/admin/status", want: true},
		{path: "/v1/administrator", want: false},
		{path: "/v1/agents", want: false},
	}
	for i, test := range tests {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			if got := IsCSGRelayAdminPath(test.path); got != test.want {
				t.Fatalf("IsCSGRelayAdminPath(%q) = %v, want %v", test.path, got, test.want)
			}
		})
	}
}
