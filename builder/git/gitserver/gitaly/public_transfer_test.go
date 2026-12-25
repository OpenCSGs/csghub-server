package gitaly

import (
	"context"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"google.golang.org/grpc"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/types"
)

// Exercise Git's actual pattern and hideRefs semantics over the file transport,
// including refs created between the compatibility lookup and advertisement.
func TestPublicGitTransferMirror(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		b, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", b)
		return strings.TrimSpace(string(b))
	}
	git("init", "-b", "main", "source")
	git("-C", "source", "-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "base")
	git("-C", "source", "update-ref", mirrorStagingRefPrefix+"/heads/pending-readme-review", "HEAD")
	const key = "01234567890123456789012345678901"
	const repoID = 7
	legacy := commitsession.NewBranch(key, types.ModelRepo, "ns/r", time.Now())
	// Existing clients may still hold a flat v2 token signed for model repo 7.
	const legacyV2 = "__staging_v2_1700000000_cabdc4f8-65a0-46e6-8676-e04b662df3dc_ae7604687354e62aae8b3e7b5921087f8c8f70d0a334962fcdd25a77a427bde8"
	for _, name := range []string{"__staging_release", "__staging_123_user", legacy, legacyV2} {
		git("-C", "source", "branch", name)
	}
	c := newGitalyTester(t)
	c.config.Git.CommitSessionSigningKey = key
	req := gitserver.PublicGitTransferReq{RepoID: repoID, RepoType: types.ModelRepo, Namespace: "ns", Name: "r"}
	c.mocks.repoStore.EXPECT().FindByPath(mock.Anything, req.RepoType, req.Namespace, req.Name).Return(&database.Repository{ID: repoID}, nil)
	c.mocks.refClient.EXPECT().ListRefs(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, in *gitalypb.ListRefsRequest, _ ...grpc.CallOption) (gitalypb.RefService_ListRefsClient, error) {
		args := []string{"-C", "source", "for-each-ref", "--format=%(refname)"}
		for _, p := range in.Patterns {
			args = append(args, string(p))
		}
		response := &gitalypb.ListRefsResponse{}
		for _, ref := range strings.Fields(git(args...)) {
			response.References = append(response.References, &gitalypb.ListRefsResponse_Reference{Name: []byte(ref)})
		}
		return &MockGrpcStreamClient[*gitalypb.ListRefsResponse]{data: []*gitalypb.ListRefsResponse{response}}, nil
	})
	out, err := c.PublicGitTransfer(context.Background(), req)
	require.NoError(t, err)
	for _, option := range out.GitConfigOptions {
		k, v, _ := strings.Cut(option, "=")
		git("-C", "source", "config", "--add", k, v)
	}
	staged := commitsession.NewRepositoryBranch(key, types.ModelRepo, repoID, time.Now())
	for _, name := range []string{staged, commitsession.ResultBranch(key, types.ModelRepo, repoID, "ns/r", staged), commitsession.ResultBranch(key, types.ModelRepo, repoID, "ns/r", legacy)} {
		git("-C", "source", "branch", name)
	}
	remote := (&url.URL{Scheme: "file", Path: filepath.Join(dir, "source")}).String()
	for _, protocol := range []string{"0", "2"} {
		refs := git("-c", "protocol.version="+protocol, "ls-remote", "--heads", remote)
		require.Len(t, strings.Split(refs, "\n"), 3)
		require.Contains(t, refs, "refs/heads/__staging_release")
		require.Contains(t, refs, "refs/heads/__staging_123_user")
		require.Contains(t, refs, "refs/heads/main")
		git("-c", "protocol.version="+protocol, "clone", "--mirror", remote, "mirror-"+protocol+".git")
	}
	git("-C", "source", "branch", "-D", staged)
	wantRefs := "refs/heads/__staging_123_user\nrefs/heads/__staging_release\nrefs/heads/main"
	if !quarantineModels {
		wantRefs += "\n" + mirrorStagingRefPrefix + "/heads/pending-readme-review"
	}
	for _, protocol := range []string{"0", "2"} {
		require.Equal(t, wantRefs,
			git("-C", "mirror-"+protocol+".git", "for-each-ref", "--format=%(refname)"))
	}
}
