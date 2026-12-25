package component

import (
	"context"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrebac "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rebac"
	mockdatabase "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// TestCheckDeployReadAccessForUser_ServerlessAdmin verifies a platform
// administrator may read a serverless deployment they do not own, while the
// no-implicit-admin policy stays intact for dedicated deployments.
func TestCheckDeployReadAccessForUser_ServerlessAdmin(t *testing.T) {
	c := &repoComponentImpl{}
	adminCtx := types.WithAdminAuthorization(context.Background())
	admin := database.User{ID: 2, Username: "admin"}

	t.Run("serverless administrator is allowed", func(t *testing.T) {
		deploy := &database.Deploy{ID: 7, UserID: 1, Type: types.ServerlessType, OwnerNamespace: "owner"}
		got, err := c.checkDeployReadAccessForUser(adminCtx, "admin", admin, deploy)
		require.NoError(t, err)
		require.Same(t, deploy, got)
	})

	t.Run("serverless non-administrator is denied", func(t *testing.T) {
		deploy := &database.Deploy{ID: 7, UserID: 1, Type: types.ServerlessType}
		_, err := c.checkDeployReadAccessForUser(context.Background(), "user", database.User{ID: 3}, deploy)
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("dedicated deployment keeps no-implicit-admin access", func(t *testing.T) {
		deploy := &database.Deploy{ID: 7, UserID: 1, Type: types.InferenceType}
		_, err := c.checkDeployReadAccessForUser(adminCtx, "admin", admin, deploy)
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("dedicated namespace check ignores the admin marker", func(t *testing.T) {
		user := database.User{ID: 2, Username: "admin", UUID: "admin-uuid"}
		userStore := mockdatabase.NewMockUserStore(t)
		userStore.EXPECT().FindByUsername(mock.Anything, "admin").Return(user, nil)
		namespaceStore := mockdatabase.NewMockNamespaceStore(t)
		namespaceStore.EXPECT().FindByPath(mock.Anything, "org").Return(database.Namespace{UUID: "org-uuid"}, nil)
		authorizer := mockrebac.NewMockAuthorizer(t)
		authorizer.EXPECT().Check(mock.Anything, mock.MatchedBy(func(req rebac.CheckRequest) bool {
			return req.Subject == rebac.UserSubject("admin-uuid") &&
				req.Relation == rebac.NamespaceCanRead &&
				req.Object == rebac.NamespaceObject("org-uuid")
		})).Return(rebac.Decision{Allowed: false}, nil).Once()

		component := &repoComponentImpl{userStore: userStore, namespaceStore: namespaceStore, rebac: authorizer}
		deploy := &database.Deploy{
			ID: 7, UserID: 1, Type: types.InferenceType,
			OwnerNamespace: "org", SecureLevel: types.EndpointPublic,
		}
		_, err := component.checkDeployReadAccessForUser(adminCtx, "admin", user, deploy)
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("status lookup allows a serverless administrator", func(t *testing.T) {
		user := database.User{ID: 2, Username: "admin", UUID: "admin-uuid"}
		userStore := mockdatabase.NewMockUserStore(t)
		userStore.EXPECT().FindByUsername(mock.Anything, "admin").Return(user, nil)
		component := &repoComponentImpl{userStore: userStore}
		deploy := &database.Deploy{
			ID: 7, UserID: 1, RepoID: 42, Type: types.ServerlessType, OwnerNamespace: "owner",
		}
		allowed, err := component.checkAccessDeployForUser(adminCtx, 42, "admin", deploy)
		require.NoError(t, err)
		require.True(t, allowed)
	})

	t.Run("status lookup keeps no-implicit-admin access for dedicated deploys", func(t *testing.T) {
		user := database.User{ID: 2, Username: "admin", UUID: "admin-uuid"}
		userStore := mockdatabase.NewMockUserStore(t)
		userStore.EXPECT().FindByUsername(mock.Anything, "admin").Return(user, nil)
		namespaceStore := mockdatabase.NewMockNamespaceStore(t)
		namespaceStore.EXPECT().FindByPath(mock.Anything, "org").Return(database.Namespace{UUID: "org-uuid"}, nil)
		authorizer := mockrebac.NewMockAuthorizer(t)
		authorizer.EXPECT().Check(mock.Anything, mock.MatchedBy(func(req rebac.CheckRequest) bool {
			return req.Subject == rebac.UserSubject("admin-uuid") &&
				req.Relation == rebac.NamespaceCanRead &&
				req.Object == rebac.NamespaceObject("org-uuid")
		})).Return(rebac.Decision{Allowed: false}, nil).Once()

		component := &repoComponentImpl{userStore: userStore, namespaceStore: namespaceStore, rebac: authorizer}
		deploy := &database.Deploy{
			ID: 7, UserID: 1, RepoID: 42, Type: types.InferenceType,
			OwnerNamespace: "org", SecureLevel: types.EndpointPublic,
		}
		allowed, err := component.checkAccessDeployForUser(adminCtx, 42, "admin", deploy)
		require.ErrorIs(t, err, errorx.ErrForbidden)
		require.False(t, allowed)
	})
}
