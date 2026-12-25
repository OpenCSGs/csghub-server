//go:build !ee && !saas

package component

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestSpaceComponent_Show_CEPreservesUnauthorized401(t *testing.T) {
	ctx := context.Background()
	spaceStore := mockdb.NewMockSpaceStore(t)
	repoComp := mockcomp.NewMockRepoComponent(t)

	shareComp, err := NewInstanceShareComponent(&config.Config{})
	require.NoError(t, err)
	require.NotNil(t, shareComp)

	sc := &spaceComponentImpl{
		spaceStore:    spaceStore,
		repoComponent: repoComp,
		instanceShare: shareComp,
		config:        &config.Config{},
	}

	dbRepo := &database.Repository{
		ID:      100,
		Name:    "private-app",
		Path:    "linzhou/private-app",
		Private: true,
		UserID:  1,
	}
	dbSpace := &database.Space{
		ID:           10,
		RepositoryID: 100,
		Repository:   dbRepo,
	}

	spaceStore.EXPECT().FindByPath(ctx, "linzhou", "private-app").Return(dbSpace, nil).Once()
	repoComp.EXPECT().GetUserRepoPermission(ctx, "stranger", dbRepo).
		Return(&types.UserRepoPermission{CanRead: false}, nil).Once()

	res, err := sc.Show(ctx, "linzhou", "private-app", "stranger", false)
	require.Nil(t, res)
	require.ErrorIs(t, err, errorx.ErrUnauthorized)
}

func TestNotebookComponent_GetAndStatus_CESkipsShareFallbackAndEnforcesType(t *testing.T) {
	ctx := context.Background()
	deployStore := mockdb.NewMockDeployTaskStore(t)
	repoComp := mockcomp.NewMockRepoComponent(t)

	shareComp, err := NewInstanceShareComponent(&config.Config{})
	require.NoError(t, err)
	require.NotNil(t, shareComp)

	nc := &notebookComponentImpl{
		deployTaskStore: deployStore,
		repoComponent:   repoComp,
		instanceShare:   shareComp,
	}

	// CE must NOT execute the share fallback (no deployTaskStore.GetDeployByID call) and must
	// consistently return ErrForbidden for any unauthorized deploy.
	repoComp.EXPECT().CheckDeployPermissionForUser(ctx, types.DeployActReq{DeployID: 41, CurrentUser: "stranger"}).
		Return(nil, nil, errorx.ErrForbidden).Twice()
	_, err = nc.GetNotebook(ctx, &types.GetNotebookReq{ID: 41, CurrentUser: "stranger"})
	require.ErrorIs(t, err, errorx.ErrForbidden)
	_, err = nc.StatusNotebook(ctx, &types.StatusNotebookReq{ID: 41, CurrentUser: "stranger"})
	require.ErrorIs(t, err, errorx.ErrForbidden)

	// Authorized non-Notebook deploy is rejected with ErrDatabaseNoRows in CE as well.
	ownEndpoint := &database.Deploy{ID: 42, Type: types.InferenceType, UserID: 1}
	repoComp.EXPECT().CheckDeployPermissionForUser(ctx, types.DeployActReq{DeployID: 42, CurrentUser: "linzhou"}).
		Return(&database.User{ID: 1}, ownEndpoint, nil).Twice()
	_, err = nc.GetNotebook(ctx, &types.GetNotebookReq{ID: 42, CurrentUser: "linzhou"})
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	_, err = nc.StatusNotebook(ctx, &types.StatusNotebookReq{ID: 42, CurrentUser: "linzhou"})
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
}
