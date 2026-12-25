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

	glID := "user-" + commitsession.InternalHookUserID
	if req.CommitSession {
		glID = "user-" + commitsession.HookUserID
	} else if req.UserID > 0 {
		glID = commitFilesGlID(req.UserID)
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
	var oldObjectID []byte
	if req.OnlyIfAbsent {
		oldObjectID = []byte(strings.Repeat("0", len(req.CommitID)))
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
				OldObjectId: oldObjectID,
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
		if req.OnlyIfAbsent && status.Code(err) == codes.Aborted {
			return fmt.Errorf("branch %q already exists or is being updated: %w", req.BranchName, gitserver.ErrBranchUpdateConflict)
		}
		if req.OnlyIfAbsent && status.Code(err) == codes.InvalidArgument {
			return fmt.Errorf("%w: %s", errorx.ErrBadRequest, status.Convert(err).Message())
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

func (c *Client) SetDefaultBranch(ctx context.Context, req gitserver.SetDefaultBranchReq) error {
	repoType := fmt.Sprintf("%ss", string(req.RepoType))
	// XNet can supply the storage path from its locked repository row.
	// An explicit upload identity always requires an ID-checked lookup.
	relativePath := req.RelativePath
	var err error
	if relativePath == "" || req.ExpectedRepoID != 0 {
		relativePath, err = c.branchRepositoryPath(ctx, req.RepoType, req.Namespace, req.Name, req.ExpectedRepoID)
	}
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
