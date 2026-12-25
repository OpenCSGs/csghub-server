//go:build !saas

package component

import (
	"context"

	"go.temporal.io/sdk/client"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func (*repoComponentImpl) prepareUploadWorkflow(context.Context, RepoFullCheckRequest, *client.StartWorkflowOptions) (*types.UploadReview, error) {
	return nil, nil
}
func checkStores(*database.Repository) (database.RepoStore, database.RepoFileStore) {
	return database.NewRepoStore(), database.NewRepoFileStore()
}

func (c *repoComponentImpl) markWhitelisted(ctx context.Context, repo *database.Repository, _ bool) error {
	return c.UpdateRepoSensitiveCheckStatus(ctx, repo.ID, types.SensitiveCheckSkip)
}
