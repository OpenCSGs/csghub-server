package gitaly

import (
	"context"
	"fmt"
	"io"
	"path"

	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/common/commitsession"
)

// FindMergeBase returns the best common ancestor of two commits.
func (c *Client) FindMergeBase(ctx context.Context, req gitserver.GetMergeBaseReq) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return "", err
	}
	resp, err := c.repoClient.FindMergeBase(ctx, &gitalypb.FindMergeBaseRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
		},
		Revisions: [][]byte{[]byte(req.LeftCommitID), []byte(req.RightCommitID)},
	})
	if err != nil {
		return "", fmt.Errorf("find merge base: %w", err)
	}
	return resp.GetBase(), nil
}

// GetDiffStatsBetweenTwoCommits returns per-path additions and deletions.
func (c *Client) GetDiffStatsBetweenTwoCommits(ctx context.Context, req gitserver.GetDiffStatsReq) ([]gitserver.DiffStat, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return nil, err
	}
	resp, err := c.diffClient.DiffStats(ctx, &gitalypb.DiffStatsRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
		},
		LeftCommitId:  req.LeftCommitID,
		RightCommitId: req.RightCommitID,
	})
	if err != nil {
		return nil, fmt.Errorf("diff stats: %w", err)
	}
	out := make([]gitserver.DiffStat, 0)
	for {
		batch, err := resp.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("diff stats receive: %w", err)
		}
		for _, stat := range batch.GetStats() {
			out = append(out, gitserver.DiffStat{
				Path:      string(stat.GetPath()),
				OldPath:   string(stat.GetOldPath()),
				Additions: int(stat.GetAdditions()),
				Deletions: int(stat.GetDeletions()),
			})
		}
	}
	return out, nil
}

// MergeBranch creates a merge commit for the source commit on the target
// branch. It uses the internal hook actor so protected-branch authorization is
// performed by the application layer.
func (c *Client) MergeBranch(ctx context.Context, req gitserver.MergeBranchReq) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return "", err
	}
	stream, err := c.operationClient.UserMergeBranch(ctx)
	if err != nil {
		return "", fmt.Errorf("start merge branch stream: %w", err)
	}
	repository := &gitalypb.Repository{
		StorageName:  c.config.GitalyServer.Storage,
		RelativePath: relativePath,
		GlRepository: path.Join(string(req.RepoType)+"s", req.Namespace, req.Name),
	}
	if err := stream.Send(&gitalypb.UserMergeBranchRequest{
		Repository:     repository,
		User:           internalGitUser(req.Username, req.Email),
		CommitId:       req.SourceCommitID,
		Branch:         []byte(req.TargetBranch),
		Message:        []byte(req.Message),
		ExpectedOldOid: req.ExpectedOldOID,
		Apply:          false,
	}); err != nil {
		return "", fmt.Errorf("send merge request: %w", err)
	}
	first, err := stream.Recv()
	if err != nil {
		return "", mapMergeBranchError(err)
	}
	if first.GetCommitId() == "" {
		return "", fmt.Errorf("merge branch returned an empty commit")
	}
	if req.BeforeApply != nil {
		if err := req.BeforeApply(first.GetCommitId()); err != nil {
			return "", err
		}
	}
	if err := stream.Send(&gitalypb.UserMergeBranchRequest{Apply: true}); err != nil {
		return "", fmt.Errorf("apply merge request: %w", err)
	}
	second, err := stream.Recv()
	if err != nil {
		return "", mapMergeBranchError(err)
	}
	if second.GetBranchUpdate().GetCommitId() != first.GetCommitId() {
		return "", fmt.Errorf("%w: merge result did not acknowledge the prepared commit", gitserver.ErrBranchUpdateUnconfirmed)
	}
	return second.GetBranchUpdate().GetCommitId(), nil
}

// FastForwardBranch moves the target branch to the source commit.
func (c *Client) FastForwardBranch(ctx context.Context, req gitserver.FastForwardBranchReq) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return err
	}
	resp, err := c.operationClient.UserFFBranch(ctx, &gitalypb.UserFFBranchRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
			GlRepository: path.Join(string(req.RepoType)+"s", req.Namespace, req.Name),
		},
		User:           internalGitUser(req.Username, req.Email),
		CommitId:       req.SourceCommitID,
		Branch:         []byte(req.TargetBranch),
		ExpectedOldOid: req.ExpectedOldOID,
	})
	if err != nil {
		st := status.Convert(err)
		if st.Code() == codes.FailedPrecondition && st.Message() == "not fast forward" {
			return fmt.Errorf("%w: %v", gitserver.ErrNotFastForward, err)
		}
		return fmt.Errorf("fast-forward branch: %w", err)
	}
	if resp.GetPreReceiveError() != "" {
		return fmt.Errorf("%w: %s", gitserver.ErrPreReceiveRejected, resp.GetPreReceiveError())
	}
	// UserFFBranch also sends an empty response on a transaction commit error.
	if resp.GetBranchUpdate() == nil || resp.GetBranchUpdate().GetCommitId() != req.SourceCommitID {
		return fmt.Errorf("%w: fast-forward result did not acknowledge the requested commit", gitserver.ErrBranchUpdateUnconfirmed)
	}
	return nil
}

// SquashCommits collapses a linear commit range into one commit.
func (c *Client) SquashCommits(ctx context.Context, req gitserver.SquashCommitsReq) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return "", err
	}
	author := internalGitUser(req.AuthorName, req.AuthorEmail)
	resp, err := c.operationClient.UserSquash(ctx, &gitalypb.UserSquashRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
		},
		User:          internalGitUser(req.Username, req.Email),
		Author:        author,
		StartSha:      req.StartSHA,
		EndSha:        req.EndSHA,
		CommitMessage: []byte(req.Message),
		Timestamp:     timestamppb.Now(),
	})
	if err != nil {
		return "", fmt.Errorf("squash commits: %w", err)
	}
	return resp.GetSquashSha(), nil
}

func internalGitUser(name, email string) *gitalypb.User {
	return &gitalypb.User{
		GlId:       "user-" + commitsession.InternalHookUserID,
		Name:       []byte(name),
		GlUsername: name,
		Email:      []byte(email),
	}
}

func mapMergeBranchError(err error) error {
	st := status.Convert(err)
	if st.Code() == codes.PermissionDenied && rejectedByPreUpdateHook(st) {
		return fmt.Errorf("%w: %w", gitserver.ErrPreReceiveRejected, err)
	}
	if st.Code() == codes.FailedPrecondition {
		for _, detail := range st.Details() {
			if mergeErr, ok := detail.(*gitalypb.UserMergeBranchError); ok && mergeErr.GetReferenceUpdate() != nil {
				// Gitaly v16.10 wraps both Prepare and Commit errors in ReferenceUpdate.
				// Only its specific old-OID mismatch proves the compare-and-swap failed.
				if st.Message() == "reference update: reference does not point to expected object" {
					return fmt.Errorf("%w: %v", gitserver.ErrBranchUpdateConflict, err)
				}
				return fmt.Errorf("%w: %w", gitserver.ErrBranchUpdateUnconfirmed, err)
			}
		}
		return fmt.Errorf("%w: %v", gitserver.ErrMergeConflict, err)
	}
	return fmt.Errorf("merge branch: %w", err)
}

// Gitaly reports hook failures on either side of the ref transaction.
func rejectedByPreUpdateHook(st *status.Status) bool {
	for _, detail := range st.Details() {
		mergeErr, ok := detail.(*gitalypb.UserMergeBranchError)
		if !ok {
			continue
		}
		if mergeErr.GetAccessCheck() != nil {
			return true
		}
		switch mergeErr.GetCustomHook().GetHookType() {
		case gitalypb.CustomHookError_HOOK_TYPE_PRERECEIVE, gitalypb.CustomHookError_HOOK_TYPE_UPDATE:
			return true
		}
	}
	return false
}
