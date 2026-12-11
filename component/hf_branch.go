package component

import (
	"context"
	"errors"
	"strings"

	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

var ErrInvalidHFBranch = errors.New("invalid branch name")

func (c *repoComponentImpl) CreateHFBranch(ctx context.Context, req types.HFCreateBranchReq) error {
	if !validHFBranch(req.Branch) {
		return ErrInvalidHFBranch
	}
	repo, err := c.findWritableRepo(ctx, req.RepoType, req.Namespace, req.Name, req.CurrentUser)
	if err != nil {
		return err
	}
	if err := c.checkFileWriteTarget(repo, req.RepoType, req.Branch); err != nil {
		return err
	}

	base := req.StartingPoint
	if base == "" {
		if repo.DefaultBranch == "" {
			return errorx.ErrGitCommitNotFound
		}
		base = "refs/heads/" + repo.DefaultBranch
	}
	commitReq := gitserver.GetRepoLastCommitReq{
		RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, Ref: base,
	}
	if repo.Hashed {
		commitReq.RelativePath = common.BuildHashedRelativePath(repo.ID)
	}
	commit, err := c.git.GetRepoLastCommit(ctx, commitReq)
	if err != nil {
		return err
	}
	if commit == nil || commit.ID == "" {
		return errorx.ErrGitCommitNotFound
	}
	return c.git.CreateBranch(ctx, gitserver.CreateBranchReq{
		RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name,
		ExpectedRepoID: repo.ID, BranchName: req.Branch, CommitID: commit.ID, CreateOnly: true,
	})
}

func validHFBranch(branch string) bool {
	if branch == "" || branch == "HEAD" || branch == "@" ||
		strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "refs/") ||
		strings.HasSuffix(branch, ".") || strings.Contains(branch, "..") || strings.Contains(branch, "@{") {
		return false
	}
	if strings.ContainsAny(branch, " ~^:?*[\\") || strings.IndexFunc(branch, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	}) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(branch, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}
