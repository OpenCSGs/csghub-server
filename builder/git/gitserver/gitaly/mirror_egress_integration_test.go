package gitaly

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestGitDirectEgress verifies the startup wrapper against real Git clone/fetch traffic.
// RPC address selection and trusted-domain behavior are covered by the mirror mock tests.
// Git must be installed; all HTTP traffic stays on local ephemeral test servers.
func TestGitDirectEgress(t *testing.T) {
	_, err := exec.LookPath("git")
	require.NoError(t, err, "Git must be installed to test direct egress")
	script, err := filepath.Abs("../../../../docker/gitaly/direct-egress.sh")
	require.NoError(t, err)
	for _, proxyMode := range []string{"environment", "git_config", "combined"} {
		for _, operation := range []string{"clone", "fetch"} {
			for _, direct := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/direct=%t", proxyMode, operation, direct), func(t *testing.T) {
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					source := newMirrorEgressRepository(t, ctx)
					var originRequests, proxyRequests atomic.Int64
					files := http.FileServer(http.Dir(filepath.Dir(source)))
					origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						originRequests.Add(1)
						files.ServeHTTP(w, r)
					}))
					t.Cleanup(origin.Close)
					proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						proxyRequests.Add(1)
						http.Error(w, "unexpected proxy connection", http.StatusBadGateway)
					}))
					t.Cleanup(proxy.Close)

					url := origin.URL + "/repo.git"
					mirror := filepath.Join(t.TempDir(), "mirror.git")
					args := []string{"clone", "--mirror", url, mirror}
					if operation == "fetch" {
						runMirrorEgressGit(t, ctx, args...)
						args = []string{"--git-dir=" + mirror, "fetch", "--force", "origin"}
					}
					initial := runMirrorEgressGit(t, ctx, "--git-dir="+source, "rev-parse", "main")
					updated := runMirrorEgressGit(t, ctx, "--git-dir="+source, "commit-tree", "HEAD^{tree}", "-p", initial, "-m", "updated")
					runMirrorEgressGit(t, ctx, "--git-dir="+source, "update-ref", "refs/heads/main", updated)
					runMirrorEgressGit(t, ctx, "--git-dir="+source, "update-server-info")
					originRequests.Store(0)

					if proxyMode != "environment" {
						args = append([]string{"-c", "http.proxy=" + proxy.URL}, args...)
					}
					command := mirrorEgressGitCommand(ctx, args...)
					if proxyMode != "git_config" {
						for _, key := range []string{"http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY"} {
							command.Env = append(command.Env, key+"="+proxy.URL)
						}
					}
					if direct {
						wrapped := exec.CommandContext(ctx, "sh", append([]string{script, command.Path}, command.Args[1:]...)...)
						wrapped.Env = command.Env
						command = wrapped
					}
					output, err := command.CombinedOutput()
					if direct {
						require.NoError(t, err, "%s", output)
						require.Zero(t, proxyRequests.Load())
						require.Positive(t, originRequests.Load())
						require.Equal(t, updated, runMirrorEgressGit(t, ctx, "--git-dir="+mirror, "rev-parse", "main"))
					} else {
						require.Error(t, err, "%s", output)
						require.Positive(t, proxyRequests.Load())
						require.Zero(t, originRequests.Load())
						if operation == "fetch" {
							require.Equal(t, initial, runMirrorEgressGit(t, ctx, "--git-dir="+mirror, "rev-parse", "main"))
						}
					}
				})
			}
		}
	}
}

// mirrorEgressGitCommand isolates Git from caller configuration and proxy settings.
func mirrorEgressGitCommand(ctx context.Context, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "git", append([]string{
		"-c", "user.name=Test", "-c", "user.email=test@example.com",
	}, args...)...)
	for _, variable := range os.Environ() {
		key, _, _ := strings.Cut(variable, "=")
		if strings.HasPrefix(strings.ToUpper(key), "GIT_") {
			continue
		}
		switch strings.ToLower(key) {
		case "http_proxy", "https_proxy", "all_proxy", "no_proxy":
			continue
		}
		command.Env = append(command.Env, variable)
	}
	command.Env = append(command.Env,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0", "no_proxy=", "NO_PROXY=",
	)
	return command
}

// runMirrorEgressGit runs a fixture command and includes Git diagnostics on failure.
func runMirrorEgressGit(t *testing.T, ctx context.Context, args ...string) string {
	t.Helper()
	output, err := mirrorEgressGitCommand(ctx, args...).CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, output)
	return strings.TrimSpace(string(output))
}

// newMirrorEgressRepository seeds a bare repository served by the local HTTP fixture.
func newMirrorEgressRepository(t *testing.T, ctx context.Context) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo.git")
	runMirrorEgressGit(t, ctx, "init", "--bare", repo)
	tree := runMirrorEgressGit(t, ctx, "--git-dir="+repo, "mktree")
	commit := runMirrorEgressGit(t, ctx, "--git-dir="+repo, "commit-tree", tree, "-m", "initial")
	runMirrorEgressGit(t, ctx, "--git-dir="+repo, "update-ref", "refs/heads/main", commit)
	runMirrorEgressGit(t, ctx, "--git-dir="+repo, "symbolic-ref", "HEAD", "refs/heads/main")
	runMirrorEgressGit(t, ctx, "--git-dir="+repo, "update-server-info")
	return repo
}
