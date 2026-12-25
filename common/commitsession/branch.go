// Package commitsession identifies staging branches created by the commit session API.
package commitsession

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"opencsg.com/csghub-server/common/types"
)

// ValidateKey rejects unconfigured or short commit session keys.
func ValidateKey(key string) error {
	if len(strings.TrimSpace(key)) < 32 {
		return errors.New("commit sessions require a signing key of at least 32 bytes")
	}
	return nil
}

func branchMAC(key string, kind types.RepositoryType, path, base string) []byte {
	mac := hmac.New(sha256.New, []byte(key))
	// Repository lookup compares paths case-insensitively.
	path = strings.ToLower(path)
	mac.Write([]byte("staging-branch\x00" + string(kind) + "\x00" + path + "\x00" + base))
	return mac.Sum(nil)
}

func NewBranch(key string, kind types.RepositoryType, path string, now time.Time) string {
	base := types.CommitSessionStagingBranchPrefix + strconv.FormatInt(now.Unix(), 10) + "_" + uuid.NewString()
	return base + "_" + hex.EncodeToString(branchMAC(key, kind, path, base))
}

// TransferNamespace is reserved for this repository's session refs. Git hideRefs
// matches directory boundaries, and the keyed name avoids existing user branches.
func TransferNamespace(key string, kind types.RepositoryType, repoID int64) string {
	mac := branchMAC(key, kind, strconv.FormatInt(repoID, 10), "transfer-namespace")
	return types.CommitSessionStagingBranchPrefix + "v3_" + hex.EncodeToString(mac)
}

// NewRepositoryBranch signs for the immutable database ID so that a transfer
// or rename cannot turn an internal ref into a user branch.
func NewRepositoryBranch(key string, kind types.RepositoryType, repoID int64, now time.Time) string {
	base := TransferNamespace(key, kind, repoID) + "/" + strconv.FormatInt(now.Unix(), 10) + "_" + uuid.NewString()
	return base + "_" + hex.EncodeToString(branchMAC(key, kind, strconv.FormatInt(repoID, 10), base))
}

// ResultBranch names the immutable publication receipt. It has its own signature
// and inherits the staging timestamp so the existing TTL cleanup handles both.
func ResultBranch(key string, kind types.RepositoryType, repoID int64, path, staging string) string {
	base := staging + "_published"
	if NeedsRepositoryID(staging) {
		path = strconv.FormatInt(repoID, 10)
	}
	return base + "_" + hex.EncodeToString(branchMAC(key, kind, path, base))
}

func NeedsRepositoryID(name string) bool {
	return strings.HasPrefix(name, types.CommitSessionStagingBranchPrefix+"v2_") || strings.HasPrefix(name, types.CommitSessionStagingBranchPrefix+"v3_")
}

func repositoryBranchTime(key string, kind types.RepositoryType, repoID int64, path, name string) (time.Time, bool) {
	if !NeedsRepositoryID(name) {
		return branchTime(key, kind, path, name)
	}
	if repoID <= 0 {
		return time.Time{}, false
	}
	return branchTime(key, kind, strconv.FormatInt(repoID, 10), name)
}

func IsRepositoryStagingBranch(key string, kind types.RepositoryType, repoID int64, path, name string) bool {
	_, ok := repositoryBranchTime(key, kind, repoID, path, name)
	return ok
}

func ExpiredRepositoryBranch(key string, kind types.RepositoryType, repoID int64, path, name string, now time.Time, ttl time.Duration) bool {
	created, ok := repositoryBranchTime(key, kind, repoID, path, name)
	return ok && now.Sub(created) >= ttl
}

func branchTime(key string, kind types.RepositoryType, path, name string) (time.Time, bool) {
	split := strings.LastIndexByte(name, '_')
	if split < 0 {
		return time.Time{}, false
	}
	base := name[:split]
	rest, ok := strings.CutPrefix(base, types.CommitSessionStagingBranchPrefix)
	if !ok || ValidateKey(key) != nil {
		return time.Time{}, false
	}
	if strings.HasPrefix(rest, "v3_") {
		_, rest, ok = strings.Cut(rest, "/")
		if !ok {
			return time.Time{}, false
		}
	}
	timestamp, _, ok := strings.Cut(strings.TrimPrefix(rest, "v2_"), "_")
	if !ok {
		return time.Time{}, false
	}
	sig, err := hex.DecodeString(name[split+1:])
	if err != nil || !hmac.Equal(sig, branchMAC(key, kind, path, base)) {
		return time.Time{}, false
	}
	sec, err := strconv.ParseInt(timestamp, 10, 64)
	return time.Unix(sec, 0), err == nil
}

// IsStagingBranch verifies that the server signed this branch for the repository.
func IsStagingBranch(key string, kind types.RepositoryType, path, name string) bool {
	_, signed := branchTime(key, kind, path, name)
	return signed
}

func ExpiredBranch(key string, kind types.RepositoryType, path, name string, now time.Time, ttl time.Duration) bool {
	created, ok := branchTime(key, kind, path, name)
	return ok && now.Sub(created) >= ttl
}

// HookUserID identifies server-initiated batch commits and session cleanup in
// Gitaly's authenticated web-protocol hook callback.
const HookUserID = "0"

// PublishHookUserID prefixes the publishing user ID in atomic receive-pack.
// A bare prefix identifies legacy callbacks without a bound user.
// Gitaly requires decimal digits and preserves leading zeroes; ordinary HTTP
// pushes use strconv.FormatInt on the database ID, which cannot produce "00".
const PublishHookUserID = "00"

// InternalHookUserID identifies server-initiated web operations on regular refs.
// Gitaly preserves leading zeroes, and user IDs are formatted without them.
const InternalHookUserID = "000"

// PublishActor decodes the authenticated database user from the reserved
// receive-pack identity. Normal HTTP user IDs have no leading zeroes.
func PublishActor(hookID string) (string, bool) {
	digits, ok := strings.CutPrefix(hookID, PublishHookUserID)
	if !ok || digits == "" || digits[0] < '1' || digits[0] > '9' {
		return "", false
	}
	id, err := strconv.ParseInt(digits, 10, 64)
	return digits, err == nil && id > 0
}

// RefChange is one line of Git's receive-hook input.
type RefChange struct {
	OldOID string
	NewOID string
	Ref    string
}

func ParseRefChange(line string) (RefChange, bool) {
	old, rest, ok := strings.Cut(line, " ")
	newOID, ref, found := strings.Cut(rest, " ")
	if !ok || !found || old == "" || newOID == "" || ref == "" || strings.Contains(ref, " ") {
		return RefChange{}, false
	}
	return RefChange{old, newOID, ref}, true
}

func HasRepositoryRefChanges(changes string) bool {
	for _, line := range strings.Split(changes, "\n") {
		change, ok := ParseRefChange(line)
		if name, head := strings.CutPrefix(change.Ref, "refs/heads/"); ok && head && NeedsRepositoryID(name) {
			return true
		}
	}
	return false
}

// ProtectedBranchRequest validates internal refs and returns only the actor
// and refs that need to pass the current protected-branch policy.
func ProtectedBranchRequest(key string, repoID int64, req types.GitalyAllowedReq) (types.GitalyAllowedReq, bool) {
	sessionWrite := req.Protocol == "web" && req.UserID == HookUserID
	kind, path, ok := strings.Cut(strings.TrimPrefix(req.GlRepository, "/"), "/")
	actor, publish := PublishActor(req.UserID)
	legacy := req.UserID == PublishHookUserID
	if (publish || legacy) && req.Protocol != "http" {
		return req, false
	}
	if !ok {
		return req, !publish && !legacy && !sessionWrite
	}
	lines := strings.Split(strings.TrimRight(req.Changes, "\n"), "\n")
	isSession := func(change RefChange) bool {
		name, head := strings.CutPrefix(change.Ref, "refs/heads/")
		return head && IsRepositoryStagingBranch(key, types.RepositoryType(strings.TrimSuffix(kind, "s")), repoID, path, name)
	}
	if publish || legacy {
		target, ok := PublishedTarget(key, types.RepositoryType(strings.TrimSuffix(kind, "s")), repoID, path, lines)
		if publish {
			req.UserID = actor
		}
		req.Changes = target.OldOID + " " + target.NewOID + " " + target.Ref
		return req, ok
	}
	if sessionWrite {
		// Session batch/abort and cleanup only operate on one staging branch.
		// Recheck ownership here in case a repository path was reassigned.
		change, ok := ParseRefChange(lines[0])
		return req, len(lines) == 1 && ok && isSession(change)
	}
	for _, line := range lines {
		if change, ok := ParseRefChange(line); ok && isSession(change) {
			return req, false
		}
	}
	return req, true
}

// PublishedTarget verifies the staging deletion and receipt before returning the published branch.
func PublishedTarget(key string, kind types.RepositoryType, repoID int64, path string, lines []string) (RefChange, bool) {
	if len(lines) != 3 {
		return RefChange{}, false
	}
	var target, staging, result RefChange
	for _, line := range lines {
		change, ok := ParseRefChange(line)
		if !ok || !strings.HasPrefix(change.Ref, "refs/heads/") ||
			!validOID(change.OldOID) || !validOID(change.NewOID) || len(change.OldOID) != len(change.NewOID) {
			return RefChange{}, false
		}
		signed := IsRepositoryStagingBranch(key, kind, repoID, path, strings.TrimPrefix(change.Ref, "refs/heads/"))
		creating := strings.Trim(change.OldOID, "0") == ""
		deleting := strings.Trim(change.NewOID, "0") == ""
		switch {
		case deleting && !creating && signed:
			staging = change
		case creating && !deleting && signed:
			result = change
		case !signed && !creating && !deleting:
			target = change
		default:
			return RefChange{}, false
		}
	}
	return target, staging.Ref != "" && target.Ref != "" && result.NewOID == target.NewOID &&
		result.Ref == "refs/heads/"+ResultBranch(key, kind, repoID, path, strings.TrimPrefix(staging.Ref, "refs/heads/"))
}

func validOID(oid string) bool {
	if len(oid) != 40 && len(oid) != 64 {
		return false
	}
	_, err := hex.DecodeString(oid)
	return err == nil
}
