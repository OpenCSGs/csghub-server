package component

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func (c *repoComponentImpl) createFileOnNewBranch(ctx context.Context, repo *database.Repository, req *types.CreateFileReq) error {
	from := gitserver.GetBranchReq{
		ExpectedRepoID: repo.ID, RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, Ref: req.Branch,
	}
	return c.commitOnNewFileBranch(ctx, newFileBranch{
		Base: from, Name: req.NewBranch, Username: req.Username, Email: req.Email,
	}, func(base string) error {
		commit := *req
		commit.Branch = req.NewBranch
		commit.ExpectedRepoID = repo.ID
		commit.ExpectedOldOID = base
		commit.StartSha = base
		commit.StartBranch, commit.StartNamespace, commit.StartName = "", "", ""
		return c.git.CreateRepoFile(&commit)
	})
}

func (c *repoComponentImpl) updateFileOnNewBranch(ctx context.Context, repo *database.Repository, req *types.UpdateFileReq) error {
	if req.SHA == "" {
		return fmt.Errorf("%w: the original file SHA is required when proposing an edit", errorx.ErrBadRequest)
	}
	from := gitserver.GetBranchReq{
		ExpectedRepoID: repo.ID, RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, Ref: req.Branch,
	}
	return c.commitOnNewFileBranch(ctx, newFileBranch{
		Base: from, Name: req.NewBranch, Username: req.Username, Email: req.Email,
		ValidateBase: func(base string) error {
			return c.checkEditorSnapshot(ctx, req, repo.ID, base)
		},
	}, func(base string) error {
		commit := *req
		commit.Branch = req.NewBranch
		commit.ExpectedRepoID = repo.ID
		commit.ExpectedOldOID = base
		commit.StartSha = base
		commit.StartBranch, commit.StartNamespace, commit.StartName = "", "", ""
		return c.git.UpdateRepoFile(&commit)
	})
}

func (c *repoComponentImpl) checkEditorSnapshot(ctx context.Context, req *types.UpdateFileReq, repoID int64, base string) error {
	path := strings.TrimPrefix(req.OriginPath, "/")
	if path == "" {
		path = strings.TrimPrefix(req.FilePath, "/")
	}
	files, err := c.git.GetRepoFileTree(ctx, gitserver.GetRepoInfoByPathReq{
		ExpectedRepoID: repoID, RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name,
		Ref: base, Path: path, File: true,
	})
	if err != nil && !errors.Is(err, errorx.ErrGitFileNotFound) {
		return err
	}
	for _, file := range files {
		if file.Path == path && file.SHA == req.SHA {
			return nil
		}
	}
	return fmt.Errorf("%w: the file changed while you were editing; reload it before submitting", gitserver.ErrBranchUpdateConflict)
}

type newFileBranch struct {
	Base         gitserver.GetBranchReq
	Name         string
	Username     string
	Email        string
	ValidateBase func(string) error
}

func (c *repoComponentImpl) commitOnNewFileBranch(ctx context.Context, branch newFileBranch, commit func(base string) error) error {
	from := branch.Base
	base, err := c.branchTip(ctx, from)
	if err != nil {
		return err
	}
	if base == "" {
		return fmt.Errorf("%w: base branch %q has no commit", errorx.ErrBadRequest, from.Ref)
	}
	if branch.ValidateBase != nil {
		if err := branch.ValidateBase(base); err != nil {
			return err
		}
	}
	if err := c.git.CreateBranch(ctx, gitserver.CreateBranchReq{
		ExpectedRepoID: from.ExpectedRepoID, RepoType: from.RepoType, Namespace: from.Namespace, Name: from.Name,
		BranchName: branch.Name, CommitID: base, OnlyIfAbsent: true,
	}); err != nil {
		return err
	}

	if err := commit(base); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if cleanupErr := c.git.DeleteRepoBranch(cleanupCtx, gitserver.DeleteBranchReq{
			ExpectedRepoID: from.ExpectedRepoID, RepoType: from.RepoType, Namespace: from.Namespace, Name: from.Name,
			Ref: branch.Name, ExpectedOldOID: base, Username: branch.Username, Email: branch.Email,
		}); cleanupErr != nil {
			slog.WarnContext(cleanupCtx, "could not remove new branch after file commit failed", "branch", branch.Name, "error", cleanupErr)
		}
		return err
	}
	return nil
}
