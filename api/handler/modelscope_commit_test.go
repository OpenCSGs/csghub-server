package handler

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestModelScopeConvertCommit(t *testing.T) {
	sha := strings.Repeat("a", 64)
	req := modelScopeCommitRequest{Message: "upload", Actions: []modelScopeCommitAction{{Action: "create", Path: "config.json", Type: "normal", Encoding: "base64", Content: base64.StdEncoding.EncodeToString([]byte("{}")), Size: 2}, {Action: "create", Path: "weights.bin", Type: "lfs", SHA256: sha, Size: 98}}}
	got, err := convertModelScopeCommit(req)
	if err != nil {
		t.Fatal(err)
	}
	if got.Message != "upload" || len(got.Files) != 2 {
		t.Fatalf("unexpected commit: %+v", got)
	}
	p, err := base64.StdEncoding.DecodeString(got.Files[1].Content)
	if err != nil || !strings.Contains(string(p), "oid sha256:"+sha+"\nsize 98\n") {
		t.Fatalf("invalid pointer %q: %v", p, err)
	}
}
func TestModelScopeConvertCommitRejectsInvalidActions(t *testing.T) {
	for _, a := range []modelScopeCommitAction{{Action: "create", Path: "../escape", Type: "normal", Encoding: "base64"}, {Action: "create", Path: "w", Type: "lfs", SHA256: "bad", Size: 1}, {Action: "create", Path: "w", Type: "normal", Encoding: "base64", Content: "eA==", Size: 2}} {
		if _, err := convertModelScopeCommit(modelScopeCommitRequest{Actions: []modelScopeCommitAction{a}}); err == nil {
			t.Errorf("accepted invalid action %+v", a)
		}
	}
}

func TestModelScopeConvertCommitRejectsGitMetadataAndDuplicatePaths(t *testing.T) {
	for _, req := range []modelScopeCommitRequest{
		{Actions: []modelScopeCommitAction{{Action: "create", Path: ".git/config", Type: "normal", Encoding: "base64", Size: 0}}},
		{Actions: []modelScopeCommitAction{{Action: "delete", Path: "x"}, {Action: "delete", Path: "x"}}},
	} {
		if _, err := convertModelScopeCommit(req); err == nil {
			t.Fatalf("accepted invalid commit: %+v", req)
		}
	}
}
