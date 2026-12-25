package modelmirror

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
)

var ErrApprovalRequired = errors.New("model mirror has no matching snapshot approval; restart repository synchronization")

const approvalPrefix = "model-mirror-quarantine:v2:"

// Snapshot records the branch reviewed and the exact refs to publish after LFS completes.
type Snapshot struct {
	MetadataDigest string            `json:"metadata_digest,omitempty"`
	Branch         string            `json:"branch"`
	Refs           map[string]string `json:"refs"`
}

func (s Snapshot) Commit() string {
	return s.Refs["refs/heads/"+s.Branch]
}

func (s Snapshot) Revisions() []string {
	return slices.Compact(slices.Sorted(maps.Values(s.Refs)))
}

func (s Snapshot) Receipt() string {
	data, _ := json.Marshal(s)
	return approvalPrefix + string(data)
}

func ReadSnapshot(commit, receipt string) (*Snapshot, error) {
	value, ok := strings.CutPrefix(receipt, approvalPrefix)
	var snapshot Snapshot
	if !ok || json.Unmarshal([]byte(value), &snapshot) != nil || snapshot.Branch == "" || commit == "" || snapshot.Commit() != commit {
		return nil, ErrApprovalRequired
	}
	for name, id := range snapshot.Refs {
		if !strings.HasPrefix(name, "refs/heads/") && !strings.HasPrefix(name, "refs/tags/") {
			return nil, ErrApprovalRequired
		}
		if len(id) != 40 && len(id) != 64 {
			return nil, ErrApprovalRequired
		}
		if _, err := hex.DecodeString(id); err != nil {
			return nil, ErrApprovalRequired
		}
	}
	return &snapshot, nil
}
