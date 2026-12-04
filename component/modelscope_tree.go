package component

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"time"

	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const datasetTreeCursorTTL = 15 * time.Minute

// DatasetTreePage translates numbered pages into Git tree cursors for a single commit.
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

	tree.Ref, tree.Cursor = commit.ID, ""
	snapshot := fmt.Sprintf("%d:%q:%q:%t:%d", repo.ID, tree.Ref, tree.Path, tree.Recursive, tree.Limit)
	key := fmt.Sprintf("dataset:tree:cursor:v1:%x", sha256.Sum256([]byte(snapshot)))
	return c.datasetGitTreePage(ctx, gitTreePage{tree: tree, page: req.Page, cacheKey: key})
}

type gitTreePage struct {
	tree     types.GetTreeRequest
	page     int
	cacheKey string
}

func (c *repoComponentImpl) datasetGitTreePage(ctx context.Context, req gitTreePage) (*types.GetRepoFileTreeResp, error) {
	tree := req.tree
	cache := c.repositoryAccessCache
	page := 1
	if cache != nil && req.page > 1 {
		cursor, err := cache.Get(ctx, fmt.Sprintf("%s:%d", req.cacheKey, req.page))
		if err == nil {
			if cursor == "" {
				return &types.GetRepoFileTreeResp{}, nil
			}
			tree.Cursor, page = cursor, req.page
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result, err := c.git.GetTree(ctx, tree)
		if err != nil {
			return nil, err
		}
		if result == nil {
			result = &types.GetRepoFileTreeResp{}
		}
		if result.Cursor != "" && result.Cursor == tree.Cursor {
			return nil, errors.New("dataset tree cursor did not advance")
		}
		if cache != nil && page < math.MaxInt {
			// An empty cached cursor records the end of the snapshot.
			_ = cache.SetEx(ctx, fmt.Sprintf("%s:%d", req.cacheKey, page+1), result.Cursor, datasetTreeCursorTTL)
		}
		if page == req.page {
			return result, nil
		}
		if result.Cursor == "" {
			return &types.GetRepoFileTreeResp{}, nil
		}
		tree.Cursor = result.Cursor
		page++
	}
}
