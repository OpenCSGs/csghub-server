package gitaly

import (
	"context"
	"fmt"

	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

// resolveRelativePath uses a caller-provided Gitaly path and falls back to repository metadata lookup.
func (c *Client) resolveRelativePath(
	ctx context.Context,
	relativePath string,
	repoType types.RepositoryType,
	namespace, name string,
) (string, error) {
	if relativePath != "" {
		return relativePath, nil
	}
	return c.BuildRelativePath(ctx, repoType, namespace, name)
}

func (c *Client) BuildRelativePath(ctx context.Context, repoType types.RepositoryType, namespace, name string) (string, error) {
	return c.branchRepositoryPath(ctx, repoType, namespace, name, 0)
}

// branchRepositoryPath checks the snapshot identity in the same lookup that
// selects Gitaly storage. Hashed repositories stay pinned to that database ID.
func (c *Client) branchRepositoryPath(ctx context.Context, repoType types.RepositoryType, namespace, name string, expectedID int64) (string, error) {
	if expectedID != 0 || repoType != types.RepositoryType(c.config.RepoTemplate.EmptyRepoType) {
		repo, err := c.repoStore.FindByPath(ctx, repoType, namespace, name)
		if err != nil {
			return "", fmt.Errorf("failed to find repository: %w", err)
		}
		if repo == nil || (expectedID != 0 && repo.ID != expectedID) {
			return "", fmt.Errorf("repository %s/%s no longer matches expected ID %d", namespace, name, expectedID)
		}
		if repo.Hashed {
			return common.BuildHashedRelativePath(repo.ID), nil
		}
	}
	repoTypeS := fmt.Sprintf("%ss", string(repoType))
	return common.BuildRelativePath(repoTypeS, namespace, name) + ".git", nil
}
