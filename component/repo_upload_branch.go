package component

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path"

	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/git/gitserver/gitaly"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func (c *repoComponentImpl) commitUploadOnNewBranch(ctx context.Context, repo *database.Repository, commit gitserver.CommitFilesReq, req types.CommitFilesReq) error {
	if req.Revision == "" || req.NewBranch == req.Revision || len(req.Files) == 0 {
		return fmt.Errorf("%w: upload requires files and a distinct new branch", errorx.ErrBadRequest)
	}
	if err := c.checkFileWriteTarget(repo, req.RepoType, req.NewBranch); err != nil {
		return err
	}
	if err := c.checkProtectedBranchWrite(ctx, repo, types.CheckProtectedBranchPushReq{Branches: []string{req.NewBranch}, Username: req.CurrentUser}); err != nil {
		return err
	}

	commit.ExpectedRepoID = repo.ID
	commit.Revision = req.NewBranch
	err := c.commitOnNewFileBranch(ctx, newFileBranch{
		Base: gitserver.GetBranchReq{ExpectedRepoID: repo.ID, RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, Ref: req.Revision},
		Name: req.NewBranch, Username: commit.Username, Email: commit.Email,
		ValidateBase: func(base string) error {
			commit.StartSha = base
			files, err := c.prepareFileActions(ctx, repo, commit, req.Files)
			if err != nil {
				return err
			}
			commit.Files = files
			return c.prepareUploadLFS(ctx, repo, commit)
		},
	}, func(string) error {
		return c.git.CommitFiles(ctx, commit)
	})
	if err != nil {
		return err
	}
	c.asyncSyncRepositoryPackage(ctx, repo, req.Namespace, req.Name, req.NewBranch)
	return nil
}

// Use the same pinned base for file existence, LFS rules and the Git commit.
func (c *repoComponentImpl) prepareUploadLFS(ctx context.Context, repo *database.Repository, commit gitserver.CommitFilesReq) error {
	rules, err := c.git.GetRepoFileContents(ctx, gitserver.GetRepoInfoByPathReq{
		ExpectedRepoID: repo.ID, RepoType: commit.RepoType, Namespace: commit.Namespace, Name: commit.Name, Ref: commit.StartSha, Path: GitAttributesFileName,
	})
	if err != nil && !isMissingPreuploadRule(err) {
		return fmt.Errorf("read upload attributes: %w", err)
	}
	var attrs map[string][]string
	if rules != nil {
		decoded, err := base64.StdEncoding.DecodeString(rules.Content)
		if err != nil {
			return fmt.Errorf("decode upload attributes: %w", err)
		}
		attrs = parseGitattributesContent(string(decoded))
	}
	for i := range commit.Files {
		file := &commit.Files[i]
		if !shouldUseLFS(path.Base(file.Path), attrs) {
			if int64(len(file.Content)) > c.config.Git.MaxUnLfsFileSize {
				return fmt.Errorf("%w: file exceeds the maximum allowed size for non-LFS files", errorx.ErrBadRequest)
			}
			continue
		}
		content, err := base64.StdEncoding.DecodeString(file.Content)
		if err != nil {
			return err
		}
		// prepareFileActions already verified explicit LFS pointers.
		if _, err := gitaly.ReadPointerFromBuffer(content); err == nil {
			continue
		}
		pointer, encoded := generateLFSPointerFromContent(content)
		if repo.XnetEnabled {
			// XNet downloads cannot read an object staged only in S3.
			if err := c.checkCommitLFSPointer(ctx, repo, *pointer); err != nil {
				if errors.Is(err, errorx.ErrLFSNotFound) {
					return fmt.Errorf("%w: upload %q through XNet before creating the pull request", errorx.ErrBadRequest, file.Path)
				}
				return err
			}
		} else if err := c.storeUploadLFS(ctx, repo, pointer, content); err != nil {
			return err
		}
		file.Content = encoded
	}
	return nil
}
