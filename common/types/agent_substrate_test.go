package types

import (
	"strings"
	"testing"
)

func TestAgentSubstrateTemplateName(t *testing.T) {
	cases := []struct {
		name      string
		agentType string
		version   string
		want      string
		wantErr   bool
	}{
		{"csgclaw", "csgclaw", "v0.11.0-beta.12", "csgclaw-v0-11-0-beta-12", false},
		{"csgclaw workspace", "csgclaw-workspace", "v0.11.0-beta.12", "csgclaw-workspace-v0-11-0-beta-12", false},
		{"uppercase lowered", "CSGClaw", "V1.2", "csgclaw-v1-2", false},
		{"trims spaces", " csgclaw ", " v1 ", "csgclaw-v1", false},
		{"missing version", "csgclaw", "", "", true},
		{"missing type", "", "v1", "", true},
		{"underscore invalid", "csg_claw", "v1", "", true},
		{"plus invalid", "csgclaw", "v1+build", "", true},
		{"trailing dash invalid", "csgclaw", "v1.", "", true},
		{"exactly 63", strings.Repeat("a", 60), "v1", strings.Repeat("a", 60) + "-v1", false},
		{"too long", strings.Repeat("a", 61), "v1", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AgentSubstrateTemplateName(tc.agentType, tc.version)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("name = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAgentSubstrateMaxSandboxNameLength(t *testing.T) {
	if got := AgentSubstrateMaxSandboxNameLength(); got != 56 {
		t.Errorf("max length = %d, want 56", got)
	}
}
