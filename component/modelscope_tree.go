package component

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strings"

	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// DatasetTreePage serves numbered pages for a dataset at a single commit.
func (c *repoComponentImpl) DatasetTreePage(ctx context.Context, req types.DatasetTreePageRequest) (*types.GetRepoFileTreeResp, error) {
	tree := req.Tree
	tree.RepoType = types.DatasetRepo
	if req.Page < 1 || tree.Limit < 1 || tree.Limit > MaxTreeLimit {
		return nil, errors.New("invalid dataset tree pagination")
	}

	repo, err := c.readableTreeRepository(ctx, &tree)
	if err != nil {
		return nil, err
	}
	if c.usesStoredTree(ctx, repo) {
		// Remote metadata is already stored in a table that supports direct offsets.
		if req.Page-1 > (math.MaxInt-tree.Limit)/tree.Limit {
			return &types.GetRepoFileTreeResp{}, nil
		}
		return c.storedTree(ctx, repo.ID, tree.Path, types.OffsetPagination{
			Limit: tree.Limit, Offset: (req.Page - 1) * tree.Limit,
		})
	}

	if tree.Ref == "" {
		tree.Ref = repo.DefaultBranch
	}
	commit, err := c.git.GetRepoLastCommit(ctx, gitserver.GetRepoLastCommitReq{
		RepoType: tree.RepoType, Namespace: tree.Namespace, Name: tree.Name, Ref: tree.Ref,
	})
	if err != nil {
		return nil, fmt.Errorf("resolve dataset tree revision: %w", err)
	}
	if commit == nil || commit.ID == "" {
		return nil, errorx.ErrNotFound
	}

	tree.Ref = commit.ID
	tree.Path = strings.Trim(tree.Path, "/")
	query := fmt.Sprintf("%d:%q:%q:%t", repo.ID, tree.Ref, tree.Path, tree.Recursive)
	key := fmt.Sprintf("dataset:tree:snapshot:v1:%x", sha256.Sum256([]byte(query)))
	return c.datasetSnapshotPage(ctx, tree, datasetTreePage{key: key, number: req.Page, size: tree.Limit})
}
