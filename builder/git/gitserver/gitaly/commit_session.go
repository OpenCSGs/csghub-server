package gitaly

import (
	"context"
	"fmt"
	"path/filepath"

	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"opencsg.com/csghub-server/builder/git/gitserver"
)

// SquashCommit collapses the commit range [StartSha, EndSha] into one commit
// whose parent is StartSha and returns the new commit ID.
func (c *Client) SquashCommit(ctx context.Context, req gitserver.SquashCommitReq) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return "", err
	}

	user := &gitalypb.User{
		GlId:       "user-1",
		Name:       []byte(req.Username),
		GlUsername: req.Username,
		Email:      []byte(req.Email),
	}

	resp, err := c.operationClient.UserSquash(ctx, &gitalypb.UserSquashRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
			GlRepository: filepath.Join(fmt.Sprintf("%ss", req.RepoType), req.Namespace, req.Name),
		},
		User:          user,
		Author:        user,
		StartSha:      req.StartSha,
		EndSha:        req.EndSha,
		CommitMessage: []byte(req.Message),
		Timestamp:     timestamppb.Now(),
	})
	if err != nil {
		return "", fmt.Errorf("squash commit: %w", err)
	}

	return resp.GetSquashSha(), nil
}

// FFBranch fast-forwards Branch to CommitID, guarded by ExpectedOldOid.
func (c *Client) FFBranch(ctx context.Context, req gitserver.FFBranchReq) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return err
	}

	if req.StagingBranch != "" || req.StagingTip != "" {
		return c.publishStagedCommit(ctx, relativePath, req)
	}
	resp, err := c.operationClient.UserFFBranch(ctx, &gitalypb.UserFFBranchRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
			GlRepository: filepath.Join(fmt.Sprintf("%ss", req.RepoType), req.Namespace, req.Name),
		},
		User: &gitalypb.User{
			GlId:       "user-1",
			Name:       []byte(req.Username),
			GlUsername: req.Username,
			Email:      []byte(req.Email),
		},
		CommitId:       req.CommitID,
		Branch:         []byte(req.Branch),
		ExpectedOldOid: req.ExpectedOldOid,
	})
	if err != nil {
		return fmt.Errorf("fast-forward branch: %w", err)
	}
	if resp.GetPreReceiveError() != "" {
		return fmt.Errorf("%w: %s", gitserver.ErrPreReceiveRejected, resp.GetPreReceiveError())
	}
	// Gitaly swallows reference update races and returns an empty response.
	if resp.GetBranchUpdate() == nil {
		return gitserver.ErrBranchUpdateConflict
	}

	return nil
}
