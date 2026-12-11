package gitaly

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func (c *Client) GetRepoBranches(ctx context.Context, req gitserver.GetBranchesReq) ([]types.Branch, error) {
	var branches []types.Branch
	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	branchesReq := &gitalypb.FindAllBranchesRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
		},
	}
	stream, err := c.refClient.FindAllBranches(ctx, branchesReq)

	if err != nil {
		return nil, err
	}
	for {
		resp, err := stream.Recv()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, errorx.FindBranchFailed(err, errorx.Ctx().
				Set("repo_type", req.RepoType).
				Set("path", relativePath),
			)
		}
		if resp != nil {
			for _, branch := range resp.Branches {
				branchName, local := strings.CutPrefix(string(branch.Name), "refs/heads/")
				if !local {
					branchName = filepath.Base(branchName)
				}
				branches = append(branches, types.Branch{
					Name:    branchName,
					Message: string(branch.Target.Subject),
					Commit: types.RepoBranchCommit{
						ID: branch.Target.Id,
					},
				})
			}
		}
	}

	return branches, nil
}

func (c *Client) GetRepoBranchByName(ctx context.Context, req gitserver.GetBranchReq) (*types.Branch, error) {
	var branch types.Branch
	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	branchReq := &gitalypb.FindBranchRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
		},
		Name: []byte(req.Ref),
	}
	resp, err := c.refClient.FindBranch(ctx, branchReq)

	if err != nil {
		return nil, errorx.FindBranchFailed(err, errorx.Ctx().
			Set("repo_type", req.RepoType).
			Set("path", relativePath).
			Set("branch", req.Ref),
		)
	}

	// if branch not found, return nil
	if resp == nil || resp.Branch == nil {
		return nil, nil
	}

	branch.Name = string(resp.Branch.Name)
	branch.Message = string(resp.Branch.TargetCommit.Subject)
	branch.Commit = types.RepoBranchCommit{
		ID: resp.Branch.TargetCommit.Id,
	}

	return &branch, nil
}

func (c *Client) DeleteRepoBranch(ctx context.Context, req gitserver.DeleteBranchReq) error {
	repoType := fmt.Sprintf("%ss", string(req.RepoType))
	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return err
	}

	glID := "user-1"
	if req.CommitSession {
		glID = "user-" + commitsession.HookUserID
	}

	deleteBranchReq := &gitalypb.UserDeleteBranchRequest{
		ExpectedOldOid: req.ExpectedOldOID,
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
			GlRepository: filepath.Join(repoType, req.Namespace, req.Name),
		},
		BranchName: []byte(req.Ref),
		User: &gitalypb.User{
			GlId:       glID,
			Name:       []byte(req.Name),
			GlUsername: req.Username,
			Email:      []byte(req.Email),
		},
	}

	_, err = c.operationClient.UserDeleteBranch(ctx, deleteBranchReq)
	if err != nil {
		if req.ExpectedOldOID != "" && status.Code(err) == codes.FailedPrecondition {
			return fmt.Errorf("%w: %v", gitserver.ErrBranchUpdateConflict, err)
		}
		return errorx.DeleteBranchFailed(err, errorx.Ctx().
			Set("repo_type", req.RepoType).
			Set("path", relativePath).
			Set("branch", req.Ref),
		)
	}

	return nil
}

func (c *Client) CreateBranch(ctx context.Context, req gitserver.CreateBranchReq) error {
	repoType := fmt.Sprintf("%ss", string(req.RepoType))
	relativePath, err := c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	if err != nil {
		return err
	}
	client, err := c.refClient.UpdateReferences(ctx)
	if err != nil {
		return err
	}
	createBranchReq := &gitalypb.UpdateReferencesRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
			GlRepository: filepath.Join(repoType, req.Namespace, req.Name),
		},
		Updates: []*gitalypb.UpdateReferencesRequest_Update{
			{
				Reference:   []byte("refs/heads/" + req.BranchName),
				NewObjectId: []byte(req.CommitID),
			},
		},
	}

	if req.CreateOnly {
		createBranchReq.Updates[0].OldObjectId = []byte(strings.Repeat("0", len(req.CommitID)))
	}

	err = client.Send(createBranchReq)
	if err != nil {
		return errorx.CreateBranchFailed(err, errorx.Ctx().
			Set("repo_type", req.RepoType).
			Set("path", relativePath).
			Set("branch", req.BranchName).
			Set("commit_id", req.CommitID),
		)
	}

	_, err = client.CloseAndRecv()
	if err != nil {
		if req.CreateOnly && c.branchCreateConflict(ctx, createBranchReq.GetRepository(), req.BranchName, err) {
			return errorx.ErrAlreadyExists
		}
		return errorx.CreateBranchFailed(err, errorx.Ctx().
			Set("repo_type", req.RepoType).
			Set("path", relativePath).
			Set("branch", req.BranchName).
			Set("commit_id", req.CommitID),
		)
	}
	return nil
}

func (c *Client) branchCreateConflict(ctx context.Context, repo *gitalypb.Repository, branch string, err error) bool {
	rpcStatus := status.Convert(err)
	for _, detail := range rpcStatus.Details() {
		if update, ok := detail.(*gitalypb.UpdateReferencesError); ok && update.GetReferenceStateMismatch() != nil {
			return true
		}
	}

	// Gitaly v16 can wrap Git's existing-ref error without any RPC details.
	switch rpcStatus.Code() {
	case codes.Unknown, codes.Internal, codes.AlreadyExists:
		if !strings.HasSuffix(rpcStatus.Message(), "reference already exists") {
			return false
		}
	default:
		return false
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	resp, err := c.refClient.FindBranch(ctx, &gitalypb.FindBranchRequest{
		Repository: repo,
		Name:       []byte(branch),
	})
	return err == nil && resp.GetBranch() != nil
}

func (c *Client) SetDefaultBranch(ctx context.Context, req gitserver.SetDefaultBranchReq) error {
	repoType := fmt.Sprintf("%ss", string(req.RepoType))
	relativePath, err := c.BuildRelativePath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return err
	}
	_, err = c.repoClient.WriteRef(ctx, &gitalypb.WriteRefRequest{
		Repository: &gitalypb.Repository{
			StorageName:  c.config.GitalyServer.Storage,
			RelativePath: relativePath,
			GlRepository: filepath.Join(repoType, req.Namespace, req.Name),
		},
		Ref:      []byte("HEAD"),
		Revision: []byte("refs/heads/" + req.BranchName),
	})
	if err != nil {
		return errorx.SetDefaultBranchFailed(err, errorx.Ctx().
			Set("repo_type", req.RepoType).
			Set("path", relativePath).
			Set("branch", req.BranchName),
		)
	}
	return nil
}
