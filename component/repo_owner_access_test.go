package component

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// TestRepoComponent_EnsureRepositoryOwnerAccess covers the synchronous owner
// tuple projection used by create-then-read flows.
func TestRepoComponent_EnsureRepositoryOwnerAccess(t *testing.T) {
	ctx := context.Background()
	ownerRelationship := rebac.Relationship{
		Subject:  rebac.UserSubject("owner-uuid"),
		Relation: rebac.RelationOwner,
		Object:   rebac.RepositoryObject(42),
	}
	ownerCheck := rebac.CheckRequest{
		Subject:     ownerRelationship.Subject,
		Relation:    ownerRelationship.Relation,
		Object:      ownerRelationship.Object,
		Consistency: rebac.ConsistencyHigher,
	}

	t.Run("writes the owner relationship for a personal repository", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.CodeRepo, "owner", "agent-1").Return(
			&database.Repository{ID: 42, UserID: 7}, nil).Once()
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "owner").Return(
			database.Namespace{Path: "owner", NamespaceType: database.UserNamespace, UserID: 7, User: database.User{ID: 7, UUID: "owner-uuid"}}, nil).Once()
		repoAuthorizerMock(repo).EXPECT().Check(ctx, ownerCheck).Return(rebac.Decision{Allowed: false}, nil).Once()
		repoAuthorizerMock(repo).EXPECT().Write(ctx, []rebac.Relationship{ownerRelationship}).Return(nil).Once()

		require.NoError(t, repo.EnsureRepositoryOwnerAccess(ctx, types.CodeRepo, "owner", "agent-1", "owner"))
	})

	t.Run("skips the write when the relationship already exists", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.CodeRepo, "owner", "agent-1").Return(
			&database.Repository{ID: 42, UserID: 7}, nil).Once()
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "owner").Return(
			database.Namespace{Path: "owner", NamespaceType: database.UserNamespace, UserID: 7, User: database.User{ID: 7, UUID: "owner-uuid"}}, nil).Once()
		repoAuthorizerMock(repo).EXPECT().Check(ctx, ownerCheck).Return(rebac.Decision{Allowed: true}, nil).Once()

		require.NoError(t, repo.EnsureRepositoryOwnerAccess(ctx, types.CodeRepo, "owner", "agent-1", "owner"))
	})

	t.Run("rejects a repository owned by another user", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.CodeRepo, "owner", "agent-1").Return(
			&database.Repository{ID: 42, UserID: 8}, nil).Once()
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "owner").Return(
			database.Namespace{Path: "owner", NamespaceType: database.UserNamespace, UserID: 7, User: database.User{ID: 7, UUID: "owner-uuid"}}, nil).Once()

		err := repo.EnsureRepositoryOwnerAccess(ctx, types.CodeRepo, "owner", "agent-1", "owner")
		require.ErrorContains(t, err, "not owned by the current user")
	})

	t.Run("writes the organization relationship", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		organizationUUID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.CodeRepo, "team", "agent-1").Return(
			&database.Repository{ID: 42, UserID: 7}, nil).Once()
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "team").Return(
			database.Namespace{Path: "team", NamespaceType: database.OrgNamespace}, nil).Once()
		repo.mocks.stores.OrgMock().EXPECT().FindByPath(ctx, "team").Return(
			database.Organization{UUID: organizationUUID}, nil).Once()
		relationship := rebac.Relationship{
			Subject:  rebac.NewSubject(rebac.ObjectTypeOrganization, organizationUUID.String()),
			Relation: rebac.RelationOrganization,
			Object:   rebac.RepositoryObject(42),
		}
		repoAuthorizerMock(repo).EXPECT().Check(ctx, rebac.CheckRequest{
			Subject:     relationship.Subject,
			Relation:    relationship.Relation,
			Object:      relationship.Object,
			Consistency: rebac.ConsistencyHigher,
		}).Return(rebac.Decision{Allowed: false}, nil).Once()
		repoAuthorizerMock(repo).EXPECT().Write(ctx, []rebac.Relationship{relationship}).Return(nil).Once()

		require.NoError(t, repo.EnsureRepositoryOwnerAccess(ctx, types.CodeRepo, "team", "agent-1", "creator"))
	})

	t.Run("writes the direct organization relationship when inheritance is blocked", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		organizationUUID := uuid.MustParse("22222222-2222-2222-2222-222222222222")
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.CodeRepo, "team", "agent-1").Return(
			&database.Repository{ID: 42, UserID: 7, OrgInheritBlocked: true}, nil).Once()
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "team").Return(
			database.Namespace{Path: "team", NamespaceType: database.OrgNamespace}, nil).Once()
		repo.mocks.stores.OrgMock().EXPECT().FindByPath(ctx, "team").Return(
			database.Organization{UUID: organizationUUID}, nil).Once()
		relationship := rebac.Relationship{
			Subject:  rebac.NewSubject(rebac.ObjectTypeOrganization, organizationUUID.String()),
			Relation: rebac.RelationOrganizationDirect,
			Object:   rebac.RepositoryObject(42),
		}
		repoAuthorizerMock(repo).EXPECT().Check(ctx, rebac.CheckRequest{
			Subject:     relationship.Subject,
			Relation:    relationship.Relation,
			Object:      relationship.Object,
			Consistency: rebac.ConsistencyHigher,
		}).Return(rebac.Decision{Allowed: false}, nil).Once()
		repoAuthorizerMock(repo).EXPECT().Write(ctx, []rebac.Relationship{relationship}).Return(nil).Once()

		require.NoError(t, repo.EnsureRepositoryOwnerAccess(ctx, types.CodeRepo, "team", "agent-1", "creator"))
	})

	t.Run("requires a current user", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		err := repo.EnsureRepositoryOwnerAccess(ctx, types.CodeRepo, "owner", "agent-1", " ")
		require.ErrorContains(t, err, "requires a current user")
	})

	t.Run("returns an error when the repository is missing", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.CodeRepo, "owner", "agent-1").Return(nil, nil).Once()

		err := repo.EnsureRepositoryOwnerAccess(ctx, types.CodeRepo, "owner", "agent-1", "owner")
		require.ErrorContains(t, err, "repository not found")
	})

	t.Run("requires an authorizer", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.CodeRepo, "owner", "agent-1").Return(
			&database.Repository{ID: 42, UserID: 7}, nil).Once()
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "owner").Return(
			database.Namespace{Path: "owner", NamespaceType: database.UserNamespace, UserID: 7, User: database.User{ID: 7, UUID: "owner-uuid"}}, nil).Once()
		repo.rebac = nil

		err := repo.EnsureRepositoryOwnerAccess(ctx, types.CodeRepo, "owner", "agent-1", "owner")
		require.ErrorContains(t, err, "authorizer is required")
	})

	t.Run("returns the relationship build error", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.CodeRepo, "owner", "agent-1").Return(
			&database.Repository{ID: 42, UserID: 7}, nil).Once()
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "owner").Return(
			database.Namespace{Path: "owner", NamespaceType: database.UserNamespace, UserID: 7, User: database.User{ID: 7}}, nil).Once()

		err := repo.EnsureRepositoryOwnerAccess(ctx, types.CodeRepo, "owner", "agent-1", "owner")
		require.ErrorContains(t, err, "has no user UUID")
	})

	t.Run("returns the projection error", func(t *testing.T) {
		repo := initializeTestRepoComponent(ctx, t)
		repo.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.CodeRepo, "owner", "agent-1").Return(
			&database.Repository{ID: 42, UserID: 7}, nil).Once()
		repo.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, "owner").Return(
			database.Namespace{Path: "owner", NamespaceType: database.UserNamespace, UserID: 7, User: database.User{ID: 7, UUID: "owner-uuid"}}, nil).Once()
		writeErr := errors.New("fga unavailable")
		repoAuthorizerMock(repo).EXPECT().Check(ctx, ownerCheck).Return(rebac.Decision{Allowed: false}, nil).Once()
		repoAuthorizerMock(repo).EXPECT().Write(ctx, []rebac.Relationship{ownerRelationship}).Return(writeErr).Once()

		err := repo.EnsureRepositoryOwnerAccess(ctx, types.CodeRepo, "owner", "agent-1", "owner")
		require.ErrorIs(t, err, errorx.ErrReBACNamespacePermissionCreateFailed)
		require.ErrorIs(t, err, writeErr)
	})
}
