package types

import (
	"strings"
	"testing"
)

func TestAgentSubstrateTemplateName(t *testing.T) {
	cases := []struct {
		name      string
		prefix    string
		agentType string
		version   string
		want      string
		wantErr   bool
	}{
		{"csgclaw", "s-", "csgclaw", "v0.11.0-beta.12", "s-csgclaw-v0-11-0-beta-12", false},
		{"csgclaw workspace", "s-", "csgclaw-workspace", "v0.11.0-beta.12", "s-csgclaw-workspace-v0-11-0-beta-12", false},
		{"uppercase lowered", "S-", "CSGClaw", "V1.2", "s-csgclaw-v1-2", false},
		{"empty prefix", "", "csgclaw", "v1", "csgclaw-v1", false},
		{"trims spaces", "s-", " csgclaw ", " v1 ", "s-csgclaw-v1", false},
		{"missing version", "s-", "csgclaw", "", "", true},
		{"missing type", "s-", "", "v1", "", true},
		{"underscore invalid", "s-", "csg_claw", "v1", "", true},
		{"plus invalid", "s-", "csgclaw", "v1+build", "", true},
		{"trailing dash invalid", "s-", "csgclaw", "v1.", "", true},
		{"exactly 63", "s-", strings.Repeat("a", 58), "v1", "s-" + strings.Repeat("a", 58) + "-v1", false},
		{"too long", "s-", strings.Repeat("a", 59), "v1", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AgentSubstrateTemplateName(tc.prefix, tc.agentType, tc.version)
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
	if got := AgentSubstrateMaxSandboxNameLength("s-"); got != 54 {
		t.Errorf("max length with s- = %d, want 54", got)
	}
	if got := AgentSubstrateMaxSandboxNameLength(""); got != 56 {
		t.Errorf("max length without a prefix = %d, want 56", got)
	}
}
