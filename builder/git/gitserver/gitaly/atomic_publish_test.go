package gitaly

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/git/gitserver"
)

// Exercise the same stateless receive-pack wire protocol used by Gitaly,
// including real hooks and CAS when the client retries an ambiguous request.
func TestAtomicPublishReceivePack(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) { testAtomicPublishReceivePack(t, format) })
	}
}

func testAtomicPublishReceivePack(t *testing.T, format string) {
	repo := t.TempDir()
	git := func(input string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=test", "GIT_COMMITTER_NAME=test", "GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_EMAIL=test@example.org")
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	git("", "init", "--bare", "--quiet", "--object-format="+format)
	tree := git("", "mktree")
	base := git("base", "commit-tree", tree)
	stage := git("batch", "commit-tree", tree, "-p", base)
	squash := git("final", "commit-tree", tree, "-p", base)
	req := gitserver.FFBranchReq{Branch: "target", StagingBranch: "session", ResultBranch: "published", CommitID: squash, ExpectedOldOid: base, StagingTip: stage}
	git("", "update-ref", "refs/heads/target", base)
	git("", "update-ref", "refs/heads/session", stage)
	data, err := atomicPublishRequest(req)
	require.NoError(t, err)
	push := func() error {
		cmd := exec.Command("git", "-c", "receive.advertiseAtomic=true", "receive-pack", "--stateless-rpc", repo)
		cmd.Stdin = bytes.NewReader(data)
		out, err := cmd.Output()
		if err != nil {
			return err
		}
		return atomicPublishStatus(bytes.NewReader(out), req)
	}
	hooks := filepath.Join(repo, "hooks")
	pre := filepath.Join(hooks, "pre-receive")
	require.NoError(t, os.WriteFile(pre, []byte("#!/bin/sh\nexit 1\n"), 0700))
	require.ErrorIs(t, push(), gitserver.ErrPreReceiveRejected)
	require.Equal(t, base, git("", "rev-parse", "refs/heads/target"))
	require.Equal(t, stage, git("", "rev-parse", "refs/heads/session"))
	require.NoError(t, os.Remove(pre))
	git("", "update-ref", "refs/heads/session", base)
	require.ErrorIs(t, push(), gitserver.ErrBranchUpdateConflict)
	require.Equal(t, base, git("", "rev-parse", "refs/heads/target"))
	git("", "update-ref", "refs/heads/session", stage)
	post := filepath.Join(hooks, "post-receive")
	require.NoError(t, os.WriteFile(post, []byte("#!/bin/sh\ncat > published-refs\n"), 0700))
	outcomes := make(chan error, 2)
	for range 2 {
		go func() { outcomes <- push() }()
	}
	first, second := <-outcomes, <-outcomes
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, gitserver.ErrBranchUpdateConflict)
	refs, err := os.ReadFile(filepath.Join(repo, "published-refs"))
	require.NoError(t, err)
	require.Contains(t, string(refs), base+" "+squash+" refs/heads/target")
	require.Contains(t, string(refs), stage+" "+strings.Repeat("0", len(stage))+" refs/heads/session")
	require.Equal(t, squash, git("", "rev-parse", "refs/heads/target"))
	require.Equal(t, squash, git("", "rev-parse", "refs/heads/published"))
	require.Empty(t, git("", "for-each-ref", "refs/heads/session"))
	git("", "update-ref", "refs/heads/target", base)
	require.ErrorIs(t, push(), gitserver.ErrBranchUpdateConflict)
	require.Equal(t, base, git("", "rev-parse", "refs/heads/target"))
}

func TestAtomicPublishRequiresCompleteReport(t *testing.T) {
	req := gitserver.FFBranchReq{Branch: "main", StagingBranch: "session", ResultBranch: "published"}
	packet := func(line string) string { return fmt.Sprintf("%04x%s", len(line)+4, line) }
	first := packet("unpack ok\n") + packet("ok refs/heads/main\n")
	valid := first + packet("ok refs/heads/session\n") + packet("ok refs/heads/published\n") + "0000"
	require.NoError(t, atomicPublishStatus(strings.NewReader(valid), req))
	for _, invalid := range []string{first, first + "0000", first + packet("ok refs/heads/main\n") + "0000", first + packet("ok refs/heads/session\n") + "0000"} {
		require.Error(t, atomicPublishStatus(strings.NewReader(invalid), req))
	}
}

func TestPublishHookIDRolloutAndRollback(t *testing.T) {
	// Old hooks require the literal user-00; switch back to it before rolling receivers back.
	require.Equal(t, "user-00", publishHookID(42, true))
	require.Equal(t, "user-0042", publishHookID(42, false))
}
