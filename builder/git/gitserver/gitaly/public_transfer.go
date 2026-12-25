package gitaly

import (
	"context"
	"fmt"
	"io"
	"strings"

	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/types"
)

// PublicGitTransfer prepares both discovery and pack RPCs. The internal
// receive-pack used to publish a commit session must not hide these refs.
func (c *Client) PublicGitTransfer(ctx context.Context, req gitserver.PublicGitTransferReq) (*gitserver.PublicGitTransfer, error) {
	path, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.RepoID)
	if err != nil {
		return nil, err
	}
	out := &gitserver.PublicGitTransfer{RelativePath: path}
	if quarantineModels && req.RepoType == types.ModelRepo {
		out.GitConfigOptions = append(out.GitConfigOptions, "transfer.hideRefs="+mirrorStagingRefPrefix+"/")
	}
	key := c.config.Git.CommitSessionSigningKey
	if commitsession.ValidateKey(key) != nil {
		return out, nil
	}
	const hide = "transfer.hideRefs=refs/heads/"
	out.GitConfigOptions = append(out.GitConfigOptions, hide+commitsession.TransferNamespace(key, req.RepoType, req.RepoID))

	// Older sessions used flat branch names. Match just their two historical
	// formats, then verify the signatures to preserve ordinary user branches.
	const prefix = "refs/heads/" + types.CommitSessionStagingBranchPrefix
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	stream, err := c.refClient.ListRefs(ctx, &gitalypb.ListRefsRequest{
		Repository: &gitalypb.Repository{StorageName: c.config.GitalyServer.Storage, RelativePath: path},
		Patterns:   [][]byte{[]byte(prefix + "[0-9]*"), []byte(prefix + "v2_*")},
	})
	if err != nil {
		return nil, fmt.Errorf("list legacy session refs: %w", err)
	}
	repoPath := req.Namespace + "/" + req.Name
	for {
		response, err := stream.Recv()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read legacy session refs: %w", err)
		}
		for _, ref := range response.GetReferences() {
			name := strings.TrimPrefix(string(ref.GetName()), "refs/heads/")
			if !commitsession.IsRepositoryStagingBranch(key, req.RepoType, req.RepoID, repoPath, name) {
				continue
			}
			out.GitConfigOptions = append(out.GitConfigOptions, hide+name)
			// Finalize can atomically replace staging with its receipt after
			// ListRefs and before upload-pack starts advertising refs.
			if !strings.Contains(name, "_published_") {
				out.GitConfigOptions = append(out.GitConfigOptions, hide+commitsession.ResultBranch(key, req.RepoType, req.RepoID, repoPath, name))
			}
		}
	}
}
