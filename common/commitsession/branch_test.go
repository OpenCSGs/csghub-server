package commitsession

import (
	"strings"
	"testing"
	"time"

	"opencsg.com/csghub-server/common/types"
)

func allowsRefChanges(key string, repoID int64, req types.GitalyAllowedReq) bool {
	_, ok := ProtectedBranchRequest(key, repoID, req)
	return ok
}

func TestExpiredBranch(t *testing.T) {
	const key = "01234567890123456789012345678901"
	now := time.Unix(1700000000, 0)
	old := NewBranch(key, types.ModelRepo, "org/repo", now.Add(-time.Hour))
	for _, tc := range []struct {
		name, path string
		expired    bool
	}{
		{old, "org/repo", true}, {old, "org/other", false}, {NewBranch(key, types.ModelRepo, "org/repo", now), "org/repo", false}, {"__staging_release", "org/repo", false}, {"__staging_1600000000_0f8fad5b-d9cb-469f-a165-70867728950e", "org/repo", false},
	} {
		if got := ExpiredBranch(key, types.ModelRepo, tc.path, tc.name, now, time.Hour); got != tc.expired {
			t.Errorf("%s in %s expired=%t", tc.name, tc.path, got)
		}
	}
}

func TestOnlySessionRPCMayChangeSignedBranch(t *testing.T) {
	const key = "01234567890123456789012345678901"
	name := NewBranch(key, types.ModelRepo, "org/repo.git", time.Now())
	req := types.GitalyAllowedReq{GlRepository: "models/org/repo.git", Changes: "old new refs/heads/" + name, Protocol: "web", UserID: HookUserID}
	if !allowsRefChanges(key, 0, req) {
		t.Fatal("session RPC rejected")
	}
	req.Protocol = "ssh"
	if allowsRefChanges(key, 0, req) {
		t.Fatal("SSH write accepted")
	}
	req.Changes = "old new refs/heads/__staging_release"
	if !allowsRefChanges(key, 0, req) {
		t.Fatal("user-owned branch rejected")
	}
}

func TestStagingBranchRepositoryPathCase(t *testing.T) {
	const key = "01234567890123456789012345678901"
	now := time.Now()
	branch := NewBranch(key, types.ModelRepo, "Org/MyRepo", now.Add(-time.Hour))
	changes := "old new refs/heads/" + branch
	for _, protocol := range []string{"http", "ssh"} {
		req := types.GitalyAllowedReq{GlRepository: "models/ORG/myrepo", Protocol: protocol, Changes: changes}
		if allowsRefChanges(key, 0, req) {
			t.Errorf("%s accepted a write through a path alias", protocol)
		}
	}
	if !ExpiredBranch(key, types.ModelRepo, "org/MYREPO", branch, now, time.Hour) {
		t.Error("cleanup skipped an expired session")
	}
	if ExpiredBranch(key, types.DatasetRepo, "org/MYREPO", branch, now, time.Hour) {
		t.Error("cleanup accepted a different repository type")
	}
}

func TestIsStagingBranchRequiresConfiguredKey(t *testing.T) {
	for _, key := range []string{"", "short"} {
		name := NewBranch(key, types.ModelRepo, "org/repo", time.Now())
		if IsStagingBranch(key, types.ModelRepo, "org/repo", name) {
			t.Fatal("accepted a branch signed with an unusable key")
		}
	}
}

func TestRepositoryBoundBranchSurvivesTransfer(t *testing.T) {
	const key = "01234567890123456789012345678901"
	now := time.Now()
	branch := NewRepositoryBranch(key, types.ModelRepo, 42, now.Add(-time.Hour))
	if !ExpiredRepositoryBranch(key, types.ModelRepo, 42, "new/name", branch, now, time.Hour) {
		t.Fatal("transferred branch escaped cleanup")
	}
	if IsRepositoryStagingBranch(key, types.ModelRepo, 43, "old/name", branch) {
		t.Fatal("copied ref recognized in another repository")
	}
	if IsRepositoryStagingBranch(key, types.DatasetRepo, 42, "new/name", branch) {
		t.Fatal("wrong repository type accepted")
	}
}

func TestAtomicPublishHookAuthorizesExactRefs(t *testing.T) {
	const key = "01234567890123456789012345678901"
	const repoID int64 = 7
	staging := NewRepositoryBranch(key, types.ModelRepo, repoID, time.Now())
	another := NewRepositoryBranch(key, types.ModelRepo, repoID, time.Now())
	zeros, old, next := strings.Repeat("0", 40), strings.Repeat("1", 40), strings.Repeat("2", 40)
	update := old + " " + next + " refs/heads/main"
	remove := old + " " + zeros + " refs/heads/" + staging
	receipt := ResultBranch(key, types.ModelRepo, repoID, "ns/repo", staging)
	add := zeros + " " + next + " refs/heads/" + receipt
	if !ExpiredRepositoryBranch(key, types.ModelRepo, repoID, "renamed/repo", receipt, time.Now().Add(2*time.Hour), time.Hour) {
		t.Fatal("published receipt escaped expiry after rename")
	}
	for _, tc := range []struct {
		name, protocol, userID, changes string
		allowed                         bool
	}{
		{"publish", "http", PublishHookUserID + "42", update + "\n" + remove + "\n" + add, true},
		{"reordered", "http", PublishHookUserID + "42", add + "\n" + remove + "\n" + update, true},
		{"legacy publisher", "http", PublishHookUserID, update + "\n" + remove + "\n" + add, true},
		{"legacy without receipt", "http", PublishHookUserID, update + "\n" + remove, false},
		{"legacy wrong protocol", "web", PublishHookUserID, update + "\n" + remove + "\n" + add, false},
		{"wrong receipt", "http", PublishHookUserID + "42", update + "\n" + remove + "\n" + strings.Replace(add, receipt, another, 1), false},
		{"wrong result SHA", "http", PublishHookUserID + "42", update + "\n" + remove + "\n" + strings.Replace(add, next, old, 1), false},
		{"ordinary HTTP zero", "http", "0", update + "\n" + remove + "\n" + add, false},
		{"ordinary receipt write", "http", "42", add, false},
		{"ordinary user", "http", "42", update + "\n" + remove, false},
		{"wrong protocol", "ssh", PublishHookUserID + "42", update + "\n" + remove, false},
		{"single deletion", "http", PublishHookUserID + "42", remove, false},
		{"unrelated deletion", "http", PublishHookUserID + "42", update + "\n" + old + " " + zeros + " refs/heads/__staging_user", false},
		{"signed target", "http", PublishHookUserID + "42", old + " " + next + " refs/heads/" + another + "\n" + remove, false},
		{"target creation", "http", PublishHookUserID + "42", zeros + " " + next + " refs/heads/main\n" + remove, false},
		{"extra ref", "http", PublishHookUserID + "42", update + "\n" + remove + "\n" + update, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := types.GitalyAllowedReq{GlRepository: "models/ns/repo", Protocol: tc.protocol, UserID: tc.userID, Changes: tc.changes}
			if got := allowsRefChanges(key, repoID, req); got != tc.allowed {
				t.Errorf("allowed=%v, want %v", got, tc.allowed)
			}
		})
	}
}

func TestSessionHookCannotDeleteCopiedBranch(t *testing.T) {
	const key = "01234567890123456789012345678901"
	name := NewRepositoryBranch(key, types.ModelRepo, 17, time.Now())
	req := types.GitalyAllowedReq{GlRepository: "models/ns/repo", Protocol: "web", UserID: HookUserID, Changes: "old new refs/heads/" + name}
	if !allowsRefChanges(key, 17, req) || allowsRefChanges(key, 18, req) {
		t.Fatal("session RPC must operate only on a staging branch owned by the resolved repository")
	}
}

func TestInternalHookWritesOnlyRegularRefs(t *testing.T) {
	const key = "01234567890123456789012345678901"
	const repoID = 17
	staging := NewRepositoryBranch(key, types.ModelRepo, repoID, time.Now())
	req := types.GitalyAllowedReq{
		GlRepository: "models/ns/repo",
		Protocol:     "web",
		UserID:       InternalHookUserID,
		Changes:      strings.Repeat("0", 40) + " " + strings.Repeat("1", 40) + " refs/heads/main",
	}
	if !allowsRefChanges(key, repoID, req) {
		t.Fatal("initial commit rejected")
	}
	req.Changes += "\nold new refs/heads/" + staging
	if allowsRefChanges(key, repoID, req) {
		t.Fatal("internal write to a signed staging branch accepted")
	}
}
