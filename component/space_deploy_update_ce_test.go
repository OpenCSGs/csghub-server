//go:build !ee && !saas

package component

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	deployStatus "opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestSpaceDeployUpdateCEKeepsRunningChecks(t *testing.T) {
	ctx := context.Background()
	owner := database.User{ID: 9, Username: "creator"}
	deploy := &database.Deploy{ID: 7, SpaceID: 8, Type: types.SpaceType, UserID: owner.ID, Status: deployStatus.Running}
	repo := initializeTestRepoComponent(ctx, t)
	repo.mocks.stores.DeployTaskMock().EXPECT().GetDeployByID(ctx, deploy.ID).Return(deploy, nil).Once()
	repo.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, owner.Username).Return(owner, nil).Once()
	public := types.EndpointPublic
	err := repo.DeployUpdate(ctx, types.DeployActReq{
		RepoType: types.ModelRepo, CurrentUser: owner.Username, DeployID: deploy.ID, DeployType: types.InferenceType,
	}, &types.DeployUpdateReq{SecureLevel: &public})
	require.ErrorIs(t, err, errorx.ErrDeployStopFirst)

	nc := initializeTestNotebookComponent(ctx, t)
	nc.mocks.components.repo.EXPECT().CheckDeployOperateAccess(ctx, types.DeployActReq{
		DeployID: deploy.ID, CurrentUser: owner.Username,
	}).Return(&owner, deploy, nil).Once()
	nc.mocks.deployer.EXPECT().Exist(ctx, types.DeployRequest{DeployID: deploy.ID}).Return(true, nil).Once()
	err = nc.UpdateNotebook(ctx, &types.UpdateNotebookReq{ID: deploy.ID, CurrentUser: owner.Username, ResourceID: 42})
	require.ErrorIs(t, err, errorx.ErrDeployStopFirst)
}
