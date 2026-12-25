//go:build !saas

package component

import (
	"context"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func userModel(*database.Repository) bool { return false }

func (*repoComponentImpl) prepareModelUpload(context.Context, *database.Repository, string, string) error {
	return nil
}
func (*repoComponentImpl) checkUploadFile(context.Context, *database.Repository, string, string, string) error {
	return nil
}
func (*repoComponentImpl) uploadSettings(context.Context, *database.Repository, *database.Repository, *types.RepositoryUpdateOptions) error {
	return nil
}
func (*internalComponentImpl) checkModelPush(context.Context, types.GitalyAllowedReq) error {
	return nil
}

func (*internalComponentImpl) ConfirmModelPush(context.Context, types.PostReceiveReq) error {
	return nil
}
func (*repoComponentImpl) submitUploadCheck(context.Context, *database.Repository) error { return nil }

func (*repoComponentImpl) applyUploadBranch(context.Context, *database.Repository, types.UploadReview) error {
	return nil
}
