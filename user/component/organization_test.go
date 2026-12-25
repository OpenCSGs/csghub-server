package component

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrebac "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rebac"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/workhub"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestMain(m *testing.M) {
	database.EnableSQLFixtureMasterKeyForTest()
	testutil.PinSQLFixtureCredentialsForTestMain()
	if _, err := config.LoadConfig(); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// TestOrganizationDeletionWorkerReturnsCleanupFailureForRiverRetry verifies the
// durable path reports failures even though the request fast path only logs them.
func TestOrganizationDeletionWorkerReturnsCleanupFailureForRiverRetry(t *testing.T) {
	ctx := context.Background()
	sso := mockrpc.NewMockSSOInterface(t)
	sso.EXPECT().DeleteUser(ctx, "organization-uuid").Return(errors.New("SSO unavailable")).Once()
	worker := NewOrganizationDeletionWorker(sso, nil)

	err := worker.Work(ctx, &river.Job[workhub.OrganizationDeletionArgs]{Args: workhub.OrganizationDeletionArgs{
		OrganizationUUIDs: []string{"organization-uuid"},
	}})

	require.ErrorContains(t, err, "SSO unavailable")
}

// TestOrganizationDeletionWorkerRejectsEmptySnapshot verifies malformed jobs
// are retried or discarded by River instead of being silently completed.
func TestOrganizationDeletionWorkerRejectsEmptySnapshot(t *testing.T) {
	worker := NewOrganizationDeletionWorker(nil, nil)
	err := worker.Work(context.Background(), &river.Job[workhub.OrganizationDeletionArgs]{})
	require.ErrorContains(t, err, "requires organization UUIDs")
}

// TestOrganizationDeletionWorkerNextRetry keeps twelve attempts with River's native backoff.
// Persisted errors determine the delay independently of the execution attempt count.
func TestOrganizationDeletionWorkerNextRetry(t *testing.T) {
	worker := NewOrganizationDeletionWorker(nil, nil)
	require.Equal(t, 12, workhub.OrganizationDeletionJobMaxAttempts)
	for _, errorCount := range []int{0, 1, 2, 5, 10} {
		t.Run(fmt.Sprintf("errors=%d", errorCount), func(t *testing.T) {
			job := &river.Job[workhub.OrganizationDeletionArgs]{JobRow: &rivertype.JobRow{
				Attempt: 42,
				Errors:  make([]rivertype.AttemptError, errorCount),
			}}
			n := time.Duration(errorCount + 1)
			baseDelay := n * n * n * n * time.Second
			before := time.Now()
			next := worker.NextRetry(job)
			after := time.Now()
			require.False(t, next.Before(before.Add(baseDelay-baseDelay/10)))
			require.False(t, next.After(after.Add(baseDelay+baseDelay/10)))
		})
	}
}

// TestOrganizationComponent_DeleteAlreadyMissing is idempotent when the database row was already removed.
func TestOrganizationComponent_DeleteAlreadyMissing(t *testing.T) {
	ctx := context.Background()
	req := &types.DeleteOrgReq{Name: "already-deleted", CurrentUser: "admin"}
	orgStore := mockdb.NewMockOrgStore(t)
	orgStore.EXPECT().FindForDeletion(ctx, database.OrganizationDeletionLookup{Path: req.Name}).Return(database.Organization{}, sql.ErrNoRows).Once()

	c := &organizationComponentImpl{orgStore: orgStore}
	require.NoError(t, c.Delete(ctx, req))
}

func TestOrganizationComponent_Create(t *testing.T) {
	req := &types.CreateOrgReq{
		Name:        "org1",
		Nickname:    "org_nickname",
		Description: "org_description",
		Username:    "user1",
		Homepage:    "org-homepage.com",
		Logo:        "org-logo.png",
		Verified:    false,
		OrgType:     "school",
	}
	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, req.Username).Return(database.User{
		Username: "user1",
		UUID:     "user-uuid",
	}, nil).Once()

	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().Exists(mock.Anything, req.Name).Return(false, nil).Once()
	mockNamespaceStore.EXPECT().ExistsByUUID(mock.Anything, mock.Anything).Return(false, nil).Once()

	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().CreateWithRelations(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Once()

	mockSSO := mockrpc.NewMockSSOInterface(t)
	mockSSO.EXPECT().IsExistByName(mock.Anything, req.Name).Return(false, nil).Once()
	mockSSO.EXPECT().CreateUser(mock.Anything, mock.Anything).Return(nil).Once()

	mockTagStore := mockdb.NewMockTagStore(t)
	mockAuthorizer := mockrebac.NewMockAuthorizer(t)

	// GetOrganizationTags is called to return tags in the response
	mockOrgStore.EXPECT().GetOrganizationTags(mock.Anything, mock.Anything).Return([]database.Tag{}, nil).Once()

	c := &organizationComponentImpl{
		userStore: mockUserStore,
		nsStore:   mockNamespaceStore,
		orgStore:  mockOrgStore,
		tagStore:  mockTagStore,
		sso:       mockSSO,
		rebac:     mockAuthorizer,
	}
	org, err := c.Create(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, req.Name, org.Name)
	require.Equal(t, req.Nickname, org.Nickname)
	require.Equal(t, req.Homepage, org.Homepage)
	require.Equal(t, req.Logo, org.Logo)
	require.Equal(t, req.OrgType, org.OrgType)
	require.Equal(t, req.Verified, org.Verified)
	require.True(t, org.IsRoot)
	require.NotEqual(t, uuid.Nil, org.UUID)
}

// TestOrganizationComponent_ListCurrentUserWritableNamespaces resolves OpenFGA namespace objects to display data.
func TestOrganizationComponent_ListCurrentUserWritableNamespaces(t *testing.T) {
	ctx := context.Background()
	userUUID := "user-uuid"
	organizationUUID := uuid.New()
	newerOrganizationUUID := uuid.New()
	actor := database.User{ID: 42, Username: "current-user", UUID: userUUID}
	organizationNamespaceUUID := organizationUUID.String()
	newerOrganizationNamespaceUUID := newerOrganizationUUID.String()
	userNamespace := database.Namespace{Path: actor.Username, UUID: userUUID, NamespaceType: database.UserNamespace}
	userNamespace.CreatedAt = time.Date(2026, 9, 17, 0, 0, 0, 0, time.UTC)
	organizationNamespace := database.Namespace{Path: "engineering", UUID: organizationNamespaceUUID, NamespaceType: database.OrgNamespace}
	organizationNamespace.CreatedAt = time.Date(2026, 9, 19, 0, 0, 0, 0, time.UTC)
	newerOrganizationNamespace := database.Namespace{Path: "research", UUID: newerOrganizationNamespaceUUID, NamespaceType: database.OrgNamespace}
	newerOrganizationNamespace.CreatedAt = time.Date(2026, 9, 19, 0, 0, 0, 0, time.UTC)
	organization := database.Organization{ID: 1, Name: "engineering", Nickname: "IT Department", UUID: organizationUUID}
	newerOrganization := database.Organization{ID: 2, Name: "research", Nickname: "Research", UUID: newerOrganizationUUID}

	userStore := mockdb.NewMockUserStore(t)
	userStore.EXPECT().FindByUsername(mock.Anything, actor.Username).Return(actor, nil).Once()
	userStore.EXPECT().FindByUUIDs(mock.Anything, []string{userUUID}).Return([]*database.User{{UUID: userUUID, Username: actor.Username, NickName: "Alice"}}, nil).Once()
	orgStore := mockdb.NewMockOrgStore(t)
	orgStore.EXPECT().FindByUUIDs(mock.Anything, []string{organizationNamespaceUUID, newerOrganizationNamespaceUUID}).Return([]database.Organization{organization, newerOrganization}, nil).Once()
	nsStore := mockdb.NewMockNamespaceStore(t)
	nsStore.EXPECT().FindByUUIDs(mock.Anything, []string{organizationNamespaceUUID, userUUID, newerOrganizationNamespaceUUID}).Return([]database.Namespace{organizationNamespace, userNamespace, newerOrganizationNamespace}, nil).Once()
	authorizer := mockrebac.NewMockAuthorizer(t)
	authorizer.EXPECT().ListObjects(ctx, rebac.ListObjectsRequest{
		Subject: rebac.UserSubject(userUUID), Relation: rebac.NamespaceCanWrite,
		ObjectType: rebac.ObjectTypeNamespace, Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.ListObjectsResult{Objects: []rebac.Object{
		rebac.NamespaceObject(organizationNamespaceUUID), rebac.NamespaceObject(userUUID), rebac.NamespaceObject(newerOrganizationNamespaceUUID),
	}}, nil).Once()

	component := &organizationComponentImpl{userStore: userStore, nsStore: nsStore, orgStore: orgStore, rebac: authorizer}
	result, err := component.ListCurrentUserWritableNamespaces(ctx, actor.Username)

	require.NoError(t, err)
	require.Equal(t, []types.WritableNamespace{
		{Path: actor.Username, Type: "user", Name: "Alice", UUID: userUUID},
		{Path: "engineering", Type: "organization", Name: "IT Department", UUID: organizationNamespaceUUID},
		{Path: "research", Type: "organization", Name: "Research", UUID: newerOrganizationNamespaceUUID},
	}, result)
}

// TestOrganizationComponent_ListCurrentUserWritableNamespacesFallsBackToUsername uses username when a display name is empty.
func TestOrganizationComponent_ListCurrentUserWritableNamespacesFallsBackToUsername(t *testing.T) {
	ctx := context.Background()
	actor := database.User{Username: "current-user", UUID: "user-uuid"}
	userStore := mockdb.NewMockUserStore(t)
	userStore.EXPECT().FindByUsername(mock.Anything, actor.Username).Return(actor, nil).Once()
	userStore.EXPECT().FindByUUIDs(mock.Anything, []string{actor.UUID}).Return([]*database.User{{UUID: actor.UUID, Username: actor.Username}}, nil).Once()
	nsStore := mockdb.NewMockNamespaceStore(t)
	nsStore.EXPECT().FindByUUIDs(mock.Anything, []string{actor.UUID}).Return([]database.Namespace{{Path: actor.Username, UUID: actor.UUID, NamespaceType: database.UserNamespace}}, nil).Once()
	authorizer := mockrebac.NewMockAuthorizer(t)
	authorizer.EXPECT().ListObjects(mock.Anything, mock.Anything).Return(rebac.ListObjectsResult{Objects: []rebac.Object{rebac.NamespaceObject(actor.UUID)}}, nil).Once()

	component := &organizationComponentImpl{userStore: userStore, nsStore: nsStore, orgStore: mockdb.NewMockOrgStore(t), rebac: authorizer}
	result, err := component.ListCurrentUserWritableNamespaces(ctx, actor.Username)

	require.NoError(t, err)
	require.Equal(t, []types.WritableNamespace{{Path: actor.Username, Type: "user", Name: actor.Username, UUID: actor.UUID}}, result)
}

// TestOrganizationComponent_Create_UsesAtomicStore verifies the component creates organization records through the atomic Store path.
func TestOrganizationComponent_Create_UsesAtomicStore(t *testing.T) {
	req := &types.CreateOrgReq{
		Name:     "org-atomic",
		Username: "user1",
		TagIDs:   []int64{7, 7},
	}
	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, req.Username).Return(database.User{
		Username: "user1",
		ID:       42,
		UUID:     "user-uuid",
	}, nil).Once()

	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().Exists(mock.Anything, req.Name).Return(false, nil).Once()
	mockNamespaceStore.EXPECT().ExistsByUUID(mock.Anything, mock.Anything).Return(false, nil).Once()

	mockSSO := mockrpc.NewMockSSOInterface(t)
	mockSSO.EXPECT().IsExistByName(mock.Anything, req.Name).Return(false, nil).Once()
	mockSSO.EXPECT().CreateUser(mock.Anything, mock.Anything).Return(nil).Once()

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExistInScope(mock.Anything, req.TagIDs, types.OrganizationTagScope, string(types.IndustryCategory)).Return(nil).Once()

	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().CreateWithRelations(mock.Anything, mock.Anything, mock.Anything, req.TagIDs).Return(nil).Once()
	mockOrgStore.EXPECT().GetOrganizationTags(mock.Anything, mock.Anything).Return([]database.Tag{}, nil).Once()
	mockAuthorizer := mockrebac.NewMockAuthorizer(t)

	c := &organizationComponentImpl{
		userStore: mockUserStore,
		nsStore:   mockNamespaceStore,
		orgStore:  mockOrgStore,
		tagStore:  mockTagStore,
		sso:       mockSSO,
		rebac:     mockAuthorizer,
	}
	org, err := c.Create(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, req.Name, org.Name)
}

// TestOrganizationComponent_Create_DatabaseFailureCompensatesSSO verifies a failed database write cleans up SSO once.
func TestOrganizationComponent_Create_DatabaseFailureCompensatesSSO(t *testing.T) {
	req := &types.CreateOrgReq{Name: "org-db-failure", Username: "user1"}
	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, req.Username).Return(database.User{Username: req.Username}, nil).Once()
	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().Exists(mock.Anything, req.Name).Return(false, nil).Once()
	mockNamespaceStore.EXPECT().ExistsByUUID(mock.Anything, mock.Anything).Return(false, nil).Once()
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().CreateWithRelations(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(errors.New("database transaction failed")).Once()
	mockSSO := mockrpc.NewMockSSOInterface(t)
	mockSSO.EXPECT().IsExistByName(mock.Anything, req.Name).Return(false, nil).Once()
	mockSSO.EXPECT().CreateUser(mock.Anything, mock.Anything).Return(nil).Once()
	mockSSO.EXPECT().DeleteUser(mock.Anything, mock.Anything).Return(errors.New("SSO cleanup failed")).Once()

	c := &organizationComponentImpl{
		userStore: mockUserStore,
		nsStore:   mockNamespaceStore,
		orgStore:  mockOrgStore,
		sso:       mockSSO,
	}
	organization, err := c.Create(context.Background(), req)
	require.Nil(t, organization)
	require.ErrorContains(t, err, "database transaction failed")
}

// TestOrganizationComponent_DeleteDefersSSOFailure verifies a durable job owns
// eventual cleanup when the synchronous SSO attempt fails.
func TestOrganizationComponent_DeleteDefersSSOFailure(t *testing.T) {
	ctx := context.Background()
	organizationUUID := uuid.New()
	req := &types.DeleteOrgReq{Name: "org-delete", CurrentUser: "admin"}
	cleanup := types.OrganizationReBACCleanup{
		OrganizationUUID: organizationUUID.String(),
		NamespaceUUID:    "organization-namespace-uuid",
		UserUUIDs:        []string{"member-uuid"},
	}
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().FindForDeletion(ctx, database.OrganizationDeletionLookup{Path: req.Name}).Return(database.Organization{
		ID: 17, Name: req.Name, UUID: organizationUUID,
		Namespace: &database.Namespace{UUID: cleanup.NamespaceUUID, NamespaceType: database.OrgNamespace},
	}, nil).Once()
	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(ctx, req.CurrentUser).Return(database.User{
		Username: req.CurrentUser,
		UUID:     "admin-uuid",
	}, nil).Once()
	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().FindByPath(ctx, req.Name).Return(database.Namespace{
		Path:          req.Name,
		UUID:          cleanup.NamespaceUUID,
		NamespaceType: database.OrgNamespace,
	}, nil).Once()
	mockMemberStore := mockdb.NewMockMemberStore(t)
	mockOrgStore.EXPECT().Delete(ctx, req.Name).Return(database.OrganizationDeleteResult{OrganizationJobID: 99, DeletedReBACRelationships: []types.OrganizationReBACCleanup{cleanup}}, nil).Once()
	mockAuthorizer := mockrebac.NewMockAuthorizer(t)
	mockAuthorizer.EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject("admin-uuid"),
		Relation:    rebac.NamespaceCanAdmin,
		Object:      rebac.NamespaceObject(cleanup.NamespaceUUID),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil).Once()
	mockSSO := mockrpc.NewMockSSOInterface(t)
	mockSSO.EXPECT().DeleteUser(mock.Anything, organizationUUID.String()).Return(errors.New("SSO unavailable")).Once()

	c := &organizationComponentImpl{
		userStore: mockUserStore, nsStore: mockNamespaceStore,
		orgStore: mockOrgStore, memberStore: mockMemberStore,
		rebac: mockAuthorizer, sso: mockSSO,
	}
	require.NoError(t, c.Delete(ctx, req))
	mockAuthorizer.AssertNotCalled(t, "Delete", mock.Anything, mock.Anything)
	mockAuthorizer.AssertNotCalled(t, "BatchCheck", mock.Anything, mock.Anything)
}

// TestOrganizationComponent_Delete_LeavesRepositoryCleanupToWorker defers every tuple deletion.
func TestOrganizationComponent_Delete_LeavesRepositoryCleanupToWorker(t *testing.T) {
	ctx := context.Background()
	organizationUUID := uuid.New()
	req := &types.DeleteOrgReq{Name: "org-repositories", CurrentUser: "admin"}
	cleanup := types.OrganizationReBACCleanup{
		OrganizationUUID: organizationUUID.String(), NamespaceUUID: "organization-namespace-uuid",
	}
	repository := database.DeletedRepository{ID: 42, RepositoryType: types.ModelRepo, Path: req.Name + "/model"}

	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().FindForDeletion(ctx, database.OrganizationDeletionLookup{Path: req.Name}).Return(database.Organization{
		ID: 17, Name: req.Name, UUID: organizationUUID,
		Namespace: &database.Namespace{UUID: cleanup.NamespaceUUID, NamespaceType: database.OrgNamespace},
	}, nil).Once()
	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(ctx, req.CurrentUser).Return(database.User{Username: req.CurrentUser, UUID: "admin-uuid"}, nil).Once()
	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().FindByPath(ctx, req.Name).Return(database.Namespace{
		Path: req.Name, UUID: cleanup.NamespaceUUID, NamespaceType: database.OrgNamespace,
	}, nil).Once()
	mockMemberStore := mockdb.NewMockMemberStore(t)
	mockOrgStore.EXPECT().Delete(ctx, req.Name).Return(database.OrganizationDeleteResult{
		DeletedRepositories:       []database.DeletedRepository{repository},
		DeletedReBACRelationships: []types.OrganizationReBACCleanup{cleanup},
	}, nil).Once()
	mockAuthorizer := mockrebac.NewMockAuthorizer(t)
	mockAuthorizer.EXPECT().Check(ctx, mock.Anything).Return(rebac.Decision{Allowed: true}, nil).Once()
	mockSSO := mockrpc.NewMockSSOInterface(t)
	mockSSO.EXPECT().DeleteUser(mock.Anything, organizationUUID.String()).Return(nil).Once()

	c := &organizationComponentImpl{
		userStore: mockUserStore, nsStore: mockNamespaceStore, orgStore: mockOrgStore,
		memberStore: mockMemberStore, rebac: mockAuthorizer, sso: mockSSO,
	}
	require.NoError(t, c.Delete(ctx, req))
	mockAuthorizer.AssertNotCalled(t, "Delete", mock.Anything, mock.Anything)
	mockAuthorizer.AssertNotCalled(t, "BatchCheck", mock.Anything, mock.Anything)
}

// TestOrganizationComponent_DeleteRejectsHierarchyOrganization verifies the legacy endpoint cannot delete a hierarchy tree.
func TestOrganizationComponent_DeleteRejectsHierarchyOrganization(t *testing.T) {
	ctx := context.Background()
	req := &types.DeleteOrgReq{Name: "hierarchy-root", CurrentUser: "admin"}
	organizationUUID := uuid.New()

	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().FindForDeletion(ctx, database.OrganizationDeletionLookup{Path: req.Name}).Return(database.Organization{
		ID: 1, Name: req.Name, UUID: organizationUUID, IsRoot: true, IsHierarchical: true,
	}, nil).Once()

	c := &organizationComponentImpl{
		orgStore: mockOrgStore,
	}

	err := c.Delete(ctx, req)
	require.ErrorContains(t, err, "hierarchy organizations must be deleted through the hierarchy organization API")
}

func TestOrganizationComponent_Create_NamespaceExists(t *testing.T) {
	req := &types.CreateOrgReq{
		Name:     "org1",
		Username: "user1",
	}
	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, req.Username).Return(database.User{
		Username: "user1",
	}, nil).Once()

	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().Exists(mock.Anything, req.Name).Return(true, nil).Once()

	c := &organizationComponentImpl{
		userStore: mockUserStore,
		nsStore:   mockNamespaceStore,
	}
	org, err := c.Create(context.Background(), req)
	require.Nil(t, org)
	require.ErrorIs(t, err, errorx.ErrNamespaceAlreadyExists)
}

func TestOrganizationComponent_Create_SSOUserExists(t *testing.T) {
	req := &types.CreateOrgReq{
		Name:     "org1",
		Username: "user1",
	}
	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, req.Username).Return(database.User{
		Username: "user1",
	}, nil).Once()

	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().Exists(mock.Anything, req.Name).Return(false, nil).Once()

	mockSSO := mockrpc.NewMockSSOInterface(t)
	mockSSO.EXPECT().IsExistByName(mock.Anything, req.Name).Return(true, nil).Once()

	c := &organizationComponentImpl{
		userStore: mockUserStore,
		nsStore:   mockNamespaceStore,
		sso:       mockSSO,
	}
	org, err := c.Create(context.Background(), req)
	require.Nil(t, org)
	require.ErrorIs(t, err, errorx.ErrNamespaceAlreadyExists)
}

func TestOrganizationComponent_Create_InvalidTagIDs(t *testing.T) {
	req := &types.CreateOrgReq{
		Name:     "org1",
		Username: "user1",
		TagIDs:   []int64{999},
	}
	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, req.Username).Return(database.User{
		Username: "user1",
	}, nil).Once()

	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().Exists(mock.Anything, req.Name).Return(false, nil).Once()

	mockSSO := mockrpc.NewMockSSOInterface(t)
	mockSSO.EXPECT().IsExistByName(mock.Anything, req.Name).Return(false, nil).Once()

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExistInScope(mock.Anything, []int64{999}, types.OrganizationTagScope, string(types.IndustryCategory)).Return(database.ErrTagIDsNotFoundInScope).Once()

	// No mocks for Git, SSO CreateUser, or DB Create — tag validation fails first
	c := &organizationComponentImpl{
		userStore: mockUserStore,
		nsStore:   mockNamespaceStore,
		sso:       mockSSO,
		tagStore:  mockTagStore,
	}
	org, err := c.Create(context.Background(), req)
	require.Nil(t, org)
	require.ErrorIs(t, err, errorx.ErrTagIDsNotExist)
}

func TestOrganizationComponent_Index(t *testing.T) {
	var dbOrgs []database.Organization
	dbOrgs = append(dbOrgs, database.Organization{
		ID:       1,
		Name:     "org1",
		Nickname: "org_nickname",
		Homepage: "org-homepage.com",
		Logo:     "org-logo.png",
		OrgType:  "school",
		Verified: false,
		Namespace: &database.Namespace{
			Path:          "org1",
			NamespaceType: database.OrgNamespace,
		},
	})
	dbOrgs = append(dbOrgs, database.Organization{
		ID:       2,
		Name:     "org2",
		Nickname: "org_nickname",
		Homepage: "org-homepage.com",
		Logo:     "org-logo.png",
		OrgType:  "school",
		Verified: false,
		Namespace: &database.Namespace{
			Path:          "org2",
			NamespaceType: database.OrgNamespace,
		},
	})
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().Search(mock.Anything, "", 10, 0, "", "", "").Return(dbOrgs, len(dbOrgs), nil).Once()
	mockOrgStore.EXPECT().GetOrganizationTagsByOrgIDs(mock.Anything, []int64{1, 2}).Return(map[int64][]database.Tag{}, nil).Once()

	c := &organizationComponentImpl{
		orgStore: mockOrgStore,
	}
	expectedOrgs, total, err := c.Index(context.Background(), "", 10, 0, "", "", "")

	require.NoError(t, err)
	require.Len(t, expectedOrgs, 2)
	require.Equal(t, 2, total)
	require.Condition(t, func() bool {

		for i := 0; i < len(expectedOrgs); i++ {
			if expectedOrgs[i].Name != dbOrgs[i].Name {
				return false
			}
			if expectedOrgs[i].Nickname != dbOrgs[i].Nickname {
				return false
			}
			if expectedOrgs[i].Homepage != dbOrgs[i].Homepage {
				return false
			}
			if expectedOrgs[i].Logo != dbOrgs[i].Logo {
				return false
			}
			if expectedOrgs[i].OrgType != dbOrgs[i].OrgType {
				return false
			}
			if expectedOrgs[i].Verified != dbOrgs[i].Verified {
				return false
			}
			if expectedOrgs[i].Namespace == nil {
				return false
			}
			if expectedOrgs[i].Namespace.Path != dbOrgs[i].Namespace.Path {
				return false
			}
		}
		return true
	})
}

func TestOrganizationComponent_ListUserOrgs_Admin(t *testing.T) {
	var dbOrgs []database.Organization
	dbOrgs = append(dbOrgs, database.Organization{
		ID:      1,
		Name:    "org1",
		OrgType: "school",
		Namespace: &database.Namespace{
			Path:          "org1",
			NamespaceType: database.OrgNamespace,
		},
	})

	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().SearchUserBelongOrgs(mock.Anything, int64(1), "", 10, 1, "", "", "", "").Return(dbOrgs, len(dbOrgs), nil).Once()
	mockOrgStore.EXPECT().GetOrganizationTagsByOrgIDs(mock.Anything, []int64{1}).Return(map[int64][]database.Tag{}, nil).Once()

	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, "admin1").Return(database.User{
		ID:       1,
		Username: "admin1",
		RoleMask: "admin",
	}, nil)

	c := &organizationComponentImpl{
		orgStore:  mockOrgStore,
		userStore: mockUserStore,
	}
	orgs, total, err := c.ListUserOrgs(context.Background(), &types.ListUserOrgsReq{
		Username: "admin1", Per: 10, Page: 1,
	})

	require.NoError(t, err)
	require.Len(t, orgs, 1)
	require.Equal(t, 1, total)
	require.Equal(t, "org1", orgs[0].Name)
}

func TestOrganizationComponent_ListUserOrgs_RegularUser(t *testing.T) {
	var dbOrgs []database.Organization
	dbOrgs = append(dbOrgs, database.Organization{
		ID:      1,
		Name:    "org1",
		OrgType: "school",
		Namespace: &database.Namespace{
			Path:          "org1",
			NamespaceType: database.OrgNamespace,
		},
	})

	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().SearchUserBelongOrgs(mock.Anything, int64(2), "", 10, 1, "", "", "", "").Return(dbOrgs, len(dbOrgs), nil).Once()
	mockOrgStore.EXPECT().GetOrganizationTagsByOrgIDs(mock.Anything, []int64{1}).Return(map[int64][]database.Tag{}, nil).Once()

	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1").Return(database.User{
		ID:       2,
		Username: "user1",
		RoleMask: "",
	}, nil)

	c := &organizationComponentImpl{
		orgStore:  mockOrgStore,
		userStore: mockUserStore,
	}
	orgs, total, err := c.ListUserOrgs(context.Background(), &types.ListUserOrgsReq{
		Username: "user1", Per: 10, Page: 1,
	})

	require.NoError(t, err)
	require.Len(t, orgs, 1)
	require.Equal(t, 1, total)
	require.Equal(t, "org1", orgs[0].Name)
}

func TestOrganizationComponent_ListUserOrgs_RegularUserWithFilters(t *testing.T) {
	var dbOrgs []database.Organization
	dbOrgs = append(dbOrgs, database.Organization{
		ID:      1,
		Name:    "org1",
		OrgType: "school",
		Namespace: &database.Namespace{
			Path:          "org1",
			NamespaceType: database.OrgNamespace,
		},
	})

	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().SearchUserBelongOrgs(mock.Anything, int64(2), "search", 5, 2, "school", "approved", "", "").Return(dbOrgs, len(dbOrgs), nil).Once()
	mockOrgStore.EXPECT().GetOrganizationTagsByOrgIDs(mock.Anything, []int64{1}).Return(map[int64][]database.Tag{}, nil).Once()

	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1").Return(database.User{
		ID:       2,
		Username: "user1",
		RoleMask: "",
	}, nil)

	c := &organizationComponentImpl{
		orgStore:  mockOrgStore,
		userStore: mockUserStore,
	}
	orgs, total, err := c.ListUserOrgs(context.Background(), &types.ListUserOrgsReq{
		Username: "user1", Search: "search", Per: 5, Page: 2, OrgType: "school", VerifyStatus: "approved",
	})

	require.NoError(t, err)
	require.Len(t, orgs, 1)
	require.Equal(t, 1, total)
	require.Equal(t, "org1", orgs[0].Name)
}

func TestOrganizationComponent_ListUserOrgs_EmptyUsername(t *testing.T) {
	c := &organizationComponentImpl{}
	orgs, total, err := c.ListUserOrgs(context.Background(), &types.ListUserOrgsReq{})

	require.Error(t, err)
	require.Nil(t, orgs)
	require.Equal(t, 0, total)
	require.Contains(t, err.Error(), "username is required")
}

func TestOrganizationComponent_ListUserOrgs_WriteRole(t *testing.T) {
	var dbOrgs []database.Organization
	dbOrgs = append(dbOrgs, database.Organization{
		ID:      1,
		Name:    "org1",
		OrgType: "school",
		Namespace: &database.Namespace{
			Path:          "org1",
			NamespaceType: database.OrgNamespace,
		},
	})

	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().SearchUserBelongOrgs(mock.Anything, int64(2), "", 10, 1, "", "", string(types.UserWrite), "").Return(dbOrgs, len(dbOrgs), nil).Once()
	mockOrgStore.EXPECT().GetOrganizationTagsByOrgIDs(mock.Anything, []int64{1}).Return(map[int64][]database.Tag{}, nil).Once()

	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1").Return(database.User{
		ID:       2,
		Username: "user1",
		RoleMask: "",
	}, nil)

	c := &organizationComponentImpl{
		orgStore:  mockOrgStore,
		userStore: mockUserStore,
	}
	orgs, total, err := c.ListUserOrgs(context.Background(), &types.ListUserOrgsReq{
		Username: "user1", Per: 10, Page: 1, Role: string(types.UserWrite),
	})

	require.NoError(t, err)
	require.Len(t, orgs, 1)
	require.Equal(t, 1, total)
	require.Equal(t, "org1", orgs[0].Name)
}

func TestOrganizationComponent_ListUserOrgs_AdminRole(t *testing.T) {
	var dbOrgs []database.Organization
	dbOrgs = append(dbOrgs, database.Organization{
		ID:      1,
		Name:    "org1",
		OrgType: "school",
		Namespace: &database.Namespace{
			Path:          "org1",
			NamespaceType: database.OrgNamespace,
		},
	})

	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().SearchUserBelongOrgs(mock.Anything, int64(2), "", 10, 1, "", "", string(types.UserAdmin), "").Return(dbOrgs, len(dbOrgs), nil).Once()
	mockOrgStore.EXPECT().GetOrganizationTagsByOrgIDs(mock.Anything, []int64{1}).Return(map[int64][]database.Tag{}, nil).Once()

	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1").Return(database.User{
		ID:       2,
		Username: "user1",
		RoleMask: "",
	}, nil)

	c := &organizationComponentImpl{
		orgStore:  mockOrgStore,
		userStore: mockUserStore,
	}
	orgs, total, err := c.ListUserOrgs(context.Background(), &types.ListUserOrgsReq{
		Username: "user1", Per: 10, Page: 1, Role: string(types.UserAdmin),
	})

	require.NoError(t, err)
	require.Len(t, orgs, 1)
	require.Equal(t, 1, total)
	require.Equal(t, "org1", orgs[0].Name)
}

func TestOrganizationComponent_toOrgList(t *testing.T) {
	dbOrgs := []database.Organization{
		{
			ID:           1,
			Name:         "org1",
			Nickname:     "nick1",
			Description:  "desc1",
			Homepage:     "https://org1.com",
			Logo:         "logo1.png",
			OrgType:      "school",
			Verified:     true,
			VerifyStatus: "approved",
			UUID:         uuid.New(),
			Namespace: &database.Namespace{
				Path:          "org1",
				NamespaceType: database.OrgNamespace,
			},
		},
		{
			ID:      2,
			Name:    "org2",
			OrgType: "company",
		},
	}

	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().GetOrganizationTagsByOrgIDs(mock.Anything, []int64{1, 2}).Return(map[int64][]database.Tag{}, nil).Once()

	c := &organizationComponentImpl{
		orgStore: mockOrgStore,
	}
	orgs, err := c.toOrgList(context.Background(), dbOrgs)
	require.NoError(t, err)

	require.Len(t, orgs, 2)
	require.Equal(t, "org1", orgs[0].Name)
	require.Equal(t, "nick1", orgs[0].Nickname)
	require.Equal(t, "desc1", orgs[0].Description)
	require.Equal(t, "https://org1.com", orgs[0].Homepage)
	require.Equal(t, "logo1.png", orgs[0].Logo)
	require.Equal(t, "school", orgs[0].OrgType)
	require.True(t, orgs[0].Verified)
	require.Equal(t, "approved", orgs[0].VerifyStatus)
	require.NotNil(t, orgs[0].Namespace)
	require.Equal(t, "org1", orgs[0].Namespace.Path)

	require.Equal(t, "org2", orgs[1].Name)
	require.Nil(t, orgs[1].Namespace)
}

func TestOrganizationComponent_Update(t *testing.T) {
	org := database.Organization{
		ID:        1,
		UserID:    1,
		Name:      "org1",
		Nickname:  "org_nickname",
		Homepage:  "org-homepage.com",
		Logo:      "org-logo.png",
		OrgType:   "school",
		Verified:  false,
		Namespace: &database.Namespace{Path: "org1", UUID: "namespace-uuid"},
	}
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().FindByPath(mock.Anything, "org1").Return(org, nil)
	mockOrgStore.EXPECT().Update(mock.Anything, mock.Anything).Return(nil)

	newDesc := "org1 description"
	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, "op").Return(database.User{
		Username: "op",
		UUID:     "op-uuid",
	}, nil).Once()
	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().FindByPath(mock.Anything, "org1").Return(database.Namespace{
		Path:          "org1",
		UUID:          "namespace-uuid",
		NamespaceType: database.OrgNamespace,
	}, nil).Once()
	mockAuthorizer := mockrebac.NewMockAuthorizer(t)
	mockAuthorizer.EXPECT().Check(mock.Anything, rebac.CheckRequest{
		Subject:     rebac.UserSubject("op-uuid"),
		Relation:    rebac.NamespaceCanAdmin,
		Object:      rebac.NamespaceObject("namespace-uuid"),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil).Once()

	c := &organizationComponentImpl{
		orgStore: mockOrgStore, userStore: mockUserStore,
		nsStore: mockNamespaceStore, rebac: mockAuthorizer,
	}

	returnOrg, err := c.Update(context.Background(), &types.EditOrgReq{
		Name:        "org1",
		CurrentUser: "op",
		Description: &newDesc,
	})

	require.NoError(t, err)
	require.Equal(t, "org1", returnOrg.Name)
	require.Equal(t, newDesc, returnOrg.Description)
	require.Equal(t, int64(1), returnOrg.UserID)
}

func TestOrganizationComponent_Get(t *testing.T) {
	dbOrg := database.Organization{
		ID:       1,
		Nickname: "org1",
		Name:     "org_path",
		Homepage: "https://org1.com",
		Logo:     "https://org1.com/logo.png",
		OrgType:  "company",
		Verified: true,
		Namespace: &database.Namespace{
			ID:            1,
			Path:          "org_path",
			NamespaceType: database.OrgNamespace,
			UUID:          "ns-uuid-1",
		},
	}
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().FindByPath(mock.Anything, "org_path").Return(dbOrg, nil)
	mockOrgStore.EXPECT().GetOrganizationTags(mock.Anything, dbOrg.ID).Return([]database.Tag{}, nil)

	c := &organizationComponentImpl{
		orgStore: mockOrgStore,
	}
	org, err := c.Get(context.Background(), "org_path")
	require.NoError(t, err)
	require.Equal(t, "org_path", org.Name)
	require.Equal(t, "org1", org.Nickname)
	require.Equal(t, "https://org1.com", org.Homepage)
	require.NotNil(t, org.Namespace)
	require.Equal(t, "org_path", org.Namespace.Path)
}

func TestOrganizationComponent_GetByUUID(t *testing.T) {
	dbOrg := &database.Organization{
		ID:       1,
		Nickname: "org1",
		Name:     "org_path",
		Homepage: "https://org1.com",
		Logo:     "https://org1.com/logo.png",
		OrgType:  "company",
		Verified: true,
		Namespace: &database.Namespace{
			ID:            1,
			Path:          "org_path",
			NamespaceType: database.OrgNamespace,
			UUID:          "ns-uuid-1",
		},
	}
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().FindByUUID(mock.Anything, "org-uuid-123").Return(dbOrg, nil)
	mockOrgStore.EXPECT().GetOrganizationTags(mock.Anything, dbOrg.ID).Return([]database.Tag{}, nil)

	c := &organizationComponentImpl{
		orgStore: mockOrgStore,
	}
	org, err := c.GetByUUID(context.Background(), "org-uuid-123")
	require.NoError(t, err)
	require.Equal(t, "org_path", org.Name)
	require.Equal(t, "org1", org.Nickname)
	require.Equal(t, "https://org1.com", org.Homepage)
	require.NotNil(t, org.Namespace)
	require.Equal(t, "org_path", org.Namespace.Path)
}

// deletionTestAuthorizer models missing tuples and a transient cleanup failure.
func deletionTestAuthorizer(t *testing.T, failCleanup *bool) *mockrebac.MockAuthorizer {
	t.Helper()
	authorizer := mockrebac.NewMockAuthorizer(t)
	authorizer.EXPECT().Check(mock.Anything, mock.MatchedBy(func(req rebac.CheckRequest) bool {
		return req.Relation == rebac.NamespaceCanAdmin || req.Relation == rebac.OrganizationCanAdmin
	})).Return(rebac.Decision{Allowed: true}, nil).Once()
	authorizer.EXPECT().Check(mock.Anything, mock.MatchedBy(func(req rebac.CheckRequest) bool {
		return req.Relation != rebac.NamespaceCanAdmin && req.Relation != rebac.OrganizationCanAdmin
	})).Return(rebac.Decision{Allowed: false}, nil).Maybe()
	authorizer.EXPECT().BatchCheck(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, req rebac.BatchCheckRequest) (rebac.BatchCheckResult, error) {
		if *failCleanup {
			return rebac.BatchCheckResult{}, errors.New("ReBAC unavailable")
		}
		result := rebac.BatchCheckResult{Results: make(map[string]rebac.BatchCheckOutcome)}
		for _, check := range req.Checks {
			result.Results[check.CorrelationID] = rebac.BatchCheckOutcome{Decision: rebac.Decision{Allowed: false}}
		}
		return result, nil
	}).Maybe()
	return authorizer
}

// TestOrganizationComponent_DeleteDefersFailedCleanup uses real tombstones and
// verifies repeated requests do not become the cleanup retry mechanism.
func TestOrganizationComponent_DeleteDefersFailedCleanup(t *testing.T) {
	for _, failure := range []string{"SSO", "ReBAC"} {
		t.Run(failure, func(t *testing.T) {
			db := tests.InitSQLMockDB(t, sqlFixturesOrganization)
			previous := database.GetDB()
			database.SetDB(db)
			defer database.SetDB(previous)
			ctx := context.Background()
			actor := &database.User{Username: "retry-admin", UUID: uuid.NewString()}
			outsider := &database.User{Username: "outsider", UUID: uuid.NewString()}
			_, err := db.Core.NewInsert().Model(actor).Exec(ctx)
			require.NoError(t, err)
			_, err = db.Core.NewInsert().Model(outsider).Exec(ctx)
			require.NoError(t, err)
			store := database.NewOrgStoreWithJobClients(false, nil, nil, testutil.SQLMockTupleJobs{DB: db.BunDB})
			org := &database.Organization{Name: "retry-org", UUID: uuid.New(), UserID: actor.ID}
			ns := &database.Namespace{Path: org.Name, UUID: org.UUID.String()}
			require.NoError(t, store.CreateWithRelations(ctx, org, ns, nil))
			failReBAC := failure == "ReBAC"
			authorizer := deletionTestAuthorizer(t, &failReBAC)
			sso := mockrpc.NewMockSSOInterface(t)
			if failure == "SSO" {
				sso.EXPECT().DeleteUser(mock.Anything, org.UUID.String()).Return(errors.New("SSO unavailable")).Once()
			} else {
				sso.EXPECT().DeleteUser(mock.Anything, org.UUID.String()).Return(nil).Once()
			}
			component := &organizationComponentImpl{orgStore: store, nsStore: database.NewNamespaceStoreWithDB(db), userStore: database.NewUserStoreWithDB(db), rebac: authorizer, sso: sso}
			req := &types.DeleteOrgReq{Name: org.Name, CurrentUser: actor.Username}
			require.NoError(t, component.Delete(ctx, req))
			authorizer.AssertNotCalled(t, "BatchCheck", mock.Anything, mock.Anything)
			authorizer.AssertNotCalled(t, "Delete", mock.Anything, mock.Anything)
			retained, err := store.FindForDeletion(ctx, database.OrganizationDeletionLookup{Path: org.Name})
			require.NoError(t, err)
			require.False(t, retained.DeletedAt.IsZero())
			require.False(t, retained.Namespace.DeletedAt.IsZero())
			require.NoError(t, component.Delete(ctx, &types.DeleteOrgReq{Name: org.Name, CurrentUser: outsider.Username}))
			failReBAC = false
			require.NoError(t, component.Delete(ctx, req))
		})
	}
}

// TestOrganizationComponent_Choices enforces one minimal projection for lists and voucher details.
func TestOrganizationComponent_Choices(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	org := database.Organization{Name: "org", Nickname: "Organization", UUID: uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"), Logo: "logo.png",
		Description: "private description", Homepage: "https://example.com", Verified: true, IsHierarchical: true,
		Namespace: &database.Namespace{Path: "org", NamespaceType: database.OrgNamespace, UUID: "org-ns"},
	}
	want := `{"path":"org","name":"Organization","uuid":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","logo":"logo.png","namespace":{"Path":"org","Type":"organization","UUID":"org-ns"}}`
	t.Run("search filters and projection", func(t *testing.T) {
		store := mockdb.NewMockOrgStore(t)
		req := types.OrganizationChoiceListRequest{Search: "org", Per: 10, Page: 2, OrgType: "school", VerifyStatus: "verified", Tag: "industry"}
		store.EXPECT().Search(ctx, req.Search, req.Per, req.Page, req.OrgType, req.VerifyStatus, req.Tag).Return([]database.Organization{org}, 11, nil).Once()
		choices, total, err := (&organizationComponentImpl{orgStore: store}).OrganizationChoices(ctx, req)
		require.NoError(t, err)
		require.Equal(t, 11, total)
		require.Len(t, choices, 1)
		require.True(t, choices[0].IsHierarchical)
		encoded, err := json.Marshal(choices[0])
		require.NoError(t, err)
		require.JSONEq(t, want, string(encoded))
	})
	t.Run("recipient detail", func(t *testing.T) {
		store := mockdb.NewMockOrgStore(t)
		store.EXPECT().FindByPath(ctx, "org").Return(org, nil).Once()
		choice, err := (&organizationComponentImpl{orgStore: store}).OrganizationChoice(ctx, "org")
		require.NoError(t, err)
		require.True(t, choice.IsHierarchical)
		encoded, err := json.Marshal(choice)
		require.NoError(t, err)
		require.JSONEq(t, want, string(encoded))
	})
	t.Run("empty list", func(t *testing.T) {
		store := mockdb.NewMockOrgStore(t)
		store.EXPECT().Search(ctx, "", 10, 1, "", "", "").Return(nil, 0, nil).Once()
		choices, total, err := (&organizationComponentImpl{orgStore: store}).OrganizationChoices(ctx, types.OrganizationChoiceListRequest{Per: 10, Page: 1})
		require.NoError(t, err)
		require.Zero(t, total)
		require.NotNil(t, choices)
		require.Empty(t, choices)
	})
	t.Run("detail without namespace", func(t *testing.T) {
		store := mockdb.NewMockOrgStore(t)
		withoutNamespace := org
		withoutNamespace.Namespace = nil
		store.EXPECT().FindByPath(ctx, "org").Return(withoutNamespace, nil).Once()
		choice, err := (&organizationComponentImpl{orgStore: store}).OrganizationChoice(ctx, "org")
		require.NoError(t, err)
		require.Nil(t, choice.Namespace)
	})
	t.Run("errors propagate", func(t *testing.T) {
		store := mockdb.NewMockOrgStore(t)
		storeErr := errors.New("store unavailable")
		store.EXPECT().Search(ctx, "", 10, 1, "", "", "").Return(nil, 0, storeErr).Once()
		store.EXPECT().FindByPath(ctx, "missing").Return(database.Organization{}, storeErr).Once()
		c := &organizationComponentImpl{orgStore: store}
		_, _, err := c.OrganizationChoices(ctx, types.OrganizationChoiceListRequest{Per: 10, Page: 1})
		require.ErrorIs(t, err, storeErr)
		_, err = c.OrganizationChoice(ctx, "missing")
		require.ErrorIs(t, err, storeErr)
	})
}

// TestUserRiverQueueIsolation gives each leased client its own four-worker capacity.
func TestUserRiverQueueIsolation(t *testing.T) {
	organizationWorker := NewOrganizationDeletionWorker(nil, nil)
	tupleWorker := NewRebacTupleWorker(nil)
	cfg := newOrganizationDeletionRiverConfig(organizationWorker)
	require.Equal(t, map[string]river.QueueConfig{
		workhub.OrganizationDeletionQueue: {MaxWorkers: 4},
	}, cfg.Queues)
	require.NotNil(t, cfg.Workers)
	require.True(t, userRegistryHasWorker(cfg.Workers, workhub.OrganizationDeletionArgs{}, organizationWorker))
	require.NotNil(t, cfg.JobLease)
	require.Equal(t, 15*time.Minute, organizationWorker.Timeout(nil))
	cfg = newRebacTupleRiverConfig(tupleWorker)
	require.Equal(t, map[string]river.QueueConfig{
		workhub.RebacTupleQueue: {MaxWorkers: 4},
	}, cfg.Queues)
	require.NotNil(t, cfg.Workers)
	require.True(t, userRegistryHasWorker(cfg.Workers, workhub.RebacTupleArgs{}, tupleWorker))
	require.NotNil(t, cfg.JobLease)
	require.Equal(t, 30*time.Second, tupleWorker.Timeout(nil))
	_, err := NewOrganizationDeletionWorkClient(context.Background(), "", nil)
	require.ErrorContains(t, err, "organization deletion worker is required")
	_, err = NewRebacTupleWorkClient(context.Background(), "", nil)
	require.ErrorContains(t, err, "ReBAC tuple worker is required")
}

// userRegistryHasWorker checks the actual registered instance rather than calling a detached worker.
// River exposes no lookup API; read-only reflection avoids unsafe access and fails closed on layout changes.
func userRegistryHasWorker(registry *river.Workers, args river.JobArgs, expected any) bool {
	if registry == nil {
		return false
	}
	entries := reflect.ValueOf(registry).Elem().FieldByName("workersMap")
	if entries.Kind() != reflect.Map {
		return false
	}
	entry := entries.MapIndex(reflect.ValueOf(args.Kind()))
	if !entry.IsValid() {
		return false
	}
	factory := entry.FieldByName("workUnitFactory")
	if factory.Kind() != reflect.Interface || factory.IsNil() || factory.Elem().Kind() != reflect.Pointer {
		return false
	}
	worker := factory.Elem().Elem().FieldByName("worker")
	if worker.Kind() != reflect.Interface || worker.IsNil() {
		return false
	}
	actual, want := worker.Elem(), reflect.ValueOf(expected)
	return actual.Kind() == reflect.Pointer && want.Kind() == reflect.Pointer && actual.Type() == want.Type() && actual.Pointer() == want.Pointer()
}

// TestUserRiverWorkerRegistrationRejectsFallback catches missing overrides and wrong worker instances.
func TestUserRiverWorkerRegistrationRejectsFallback(t *testing.T) {
	organizationWorker := NewOrganizationDeletionWorker(nil, nil)
	tupleWorker := NewRebacTupleWorker(nil)
	missing := workhub.NewWorkerRegistry(workhub.WorkerOverrides{})
	require.False(t, userRegistryHasWorker(missing, workhub.OrganizationDeletionArgs{}, organizationWorker))
	require.False(t, userRegistryHasWorker(missing, workhub.RebacTupleArgs{}, tupleWorker))
	cfg := newRebacTupleRiverConfig(tupleWorker)
	require.False(t, userRegistryHasWorker(cfg.Workers, workhub.RebacTupleArgs{}, NewRebacTupleWorker(nil)))
}

// TestUserWorkersDispatchPayloadsAndPropagateFailures checks independent cleanup and tuple worker contracts.
func TestUserWorkersDispatchPayloadsAndPropagateFailures(t *testing.T) {
	ctx := context.Background()
	sso := mockrpc.NewMockSSOInterface(t)
	failure := errors.New("temporary SSO failure")
	first := sso.EXPECT().DeleteUser(ctx, "deleted-org").Return(failure).Once()
	sso.EXPECT().DeleteUser(ctx, "deleted-org").Return(nil).Once().NotBefore(first)
	organizationWorker := NewOrganizationDeletionWorker(sso, nil)
	authorizer := mockrebac.NewMockAuthorizer(t)
	relationships := []rebac.Relationship{{Subject: rebac.UserSubject("tuple-user"), Relation: rebac.RelationOwner, Object: rebac.RepositoryObject(1)}}
	authorizer.EXPECT().Write(ctx, relationships).Return(nil).Once()
	tupleFailure := errors.New("temporary FGA failure")
	failed := authorizer.EXPECT().Delete(ctx, relationships).Return(tupleFailure).Once()
	authorizer.EXPECT().Delete(ctx, relationships).Return(nil).Once().NotBefore(failed)
	tupleWorker := NewRebacTupleWorker(authorizer)
	organizationConfig, tupleConfig := newOrganizationDeletionRiverConfig(organizationWorker), newRebacTupleRiverConfig(tupleWorker)
	require.Contains(t, organizationConfig.Queues, workhub.OrganizationDeletionQueue)
	require.NotContains(t, organizationConfig.Queues, workhub.RebacTupleQueue)
	require.Contains(t, tupleConfig.Queues, workhub.RebacTupleQueue)
	require.NotContains(t, tupleConfig.Queues, workhub.OrganizationDeletionQueue)
	organizationJob := &river.Job[workhub.OrganizationDeletionArgs]{Args: workhub.OrganizationDeletionArgs{OrganizationUUIDs: []string{"deleted-org"}}}
	require.ErrorIs(t, organizationWorker.Work(ctx, organizationJob), failure)
	for _, model := range []string{types.OpenFgaAuthorizationModelIDVer1_0, types.OpenFgaAuthorizationModelIDVer1_2} {
		event := types.NewRebacTuple("migration.organization_namespace", types.TupleOperation{Delete: model == types.OpenFgaAuthorizationModelIDVer1_2, Relationships: relationships})
		event.ModelID = model
		job := &river.Job[workhub.RebacTupleArgs]{Args: workhub.RebacTupleArgs{SubjectKey: workhub.RebacSequenceKey(relationships[0]), RebacTuple: event}}
		if model == types.OpenFgaAuthorizationModelIDVer1_2 {
			require.ErrorIs(t, tupleWorker.Work(ctx, job), tupleFailure)
		}
		require.NoError(t, tupleWorker.Work(ctx, job))
	}
	require.NoError(t, organizationWorker.Work(ctx, organizationJob))
}

// sqlFixturesOrganization shares exact SQL and columns and decodes only the selected test.
var sqlFixturesOrganization = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertUsers_77daa6f":                   `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (DEFAULT, 0, '', 'retry-admin', DEFAULT, '', DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "email", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
		"insertUsers_ce451be":                   `INSERT INTO "users" ("id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at") VALUES (DEFAULT, 0, '', 'outsider', DEFAULT, '', DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "email", "namespace_id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"`,
		"insertNamespaces_5e9283e":              `INSERT INTO "namespaces" AS "namespace" ("id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at") VALUES (DEFAULT, 'retry-org', 0, 'organization', FALSE, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING "id", "deleted_at", "created_at", "updated_at"`,
		"selectOrganizations_6dce4f5":           `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (organization.path = 'retry-org' AND organization.is_hierarchical = FALSE) ORDER BY organization.deleted_at IS NULL DESC, organization.id DESC LIMIT 1`,
		"selectNamespaces_e700df1":              `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (id = 51)`,
		"selectUsers_117e21c":                   `SELECT "user"."id", "user"."git_id", "user"."name", "user"."username", "user"."email", "user"."password", "user"."namespace_id", "user"."uuid", "user"."account_status", "user"."status_id", "user"."reg_provider", "user"."gender", "user"."role_mask", "user"."phone", "user"."phone_area", "user"."phone_verified", "user"."email_verified", "user"."last_login_at", "user"."avatar", "user"."company_verified", "user"."password_hash", "user"."homepage", "user"."bio", "user"."can_change_user_name", "user"."verify_status", "user"."labels", "user"."deleted_at", "user"."login_frozen", "user"."retain_data", "user"."created_at", "user"."updated_at" FROM "users" AS "user" WHERE (username = 'retry-admin') AND "user"."deleted_at" IS NULL`,
		"selectNamespaces_1e22a9a":              `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "namespaces" AS "namespace" LEFT JOIN "users" AS "user" ON ("user"."id" = "namespace"."user_id") AND "user"."deleted_at" IS NULL WHERE (LOWER(namespace.path) = LOWER('retry-org')) AND "namespace"."deleted_at" IS NULL ORDER BY (namespace.path = 'retry-org') DESC, namespace.id ASC LIMIT 1`,
		"selectOrganizations_b524ed3":           `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (path = 'retry-org' AND organization.is_hierarchical = FALSE) ORDER BY organization.deleted_at IS NULL DESC, organization.id DESC LIMIT 1 FOR UPDATE`,
		"selectRepositories_b67f4cc":            `SELECT "repository"."id" FROM "repositories" AS "repository" WHERE ((path LIKE 'retry-org/%' ESCAPE '\')) AND "repository"."deleted_at" IS NULL`,
		"selectNamespaces_ff19881":              `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (id = 91)`,
		"selectNamespaces_0f9adb0":              `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (id = 17)`,
		"selectNamespaces_293c49b":              `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (id = 92)`,
		"selectNamespaces_681813d":              `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (id = 52)`,
		"selectNamespaces_b79ef8c":              `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (id = 22)`,
		"selectUsers_117e21c_personalNamespace": `SELECT "user"."id", "user"."git_id", "user"."name", "user"."username", "user"."email", "user"."password", "user"."namespace_id", "user"."uuid", "user"."account_status", "user"."status_id", "user"."reg_provider", "user"."gender", "user"."role_mask", "user"."phone", "user"."phone_area", "user"."phone_verified", "user"."email_verified", "user"."last_login_at", "user"."avatar", "user"."company_verified", "user"."password_hash", "user"."homepage", "user"."bio", "user"."can_change_user_name", "user"."verify_status", "user"."labels", "user"."deleted_at", "user"."login_frozen", "user"."retain_data", "user"."created_at", "user"."updated_at", "namespace"."id" AS "namespace__id", "namespace"."path" AS "namespace__path", "namespace"."user_id" AS "namespace__user_id", "namespace"."namespace_type" AS "namespace__namespace_type", "namespace"."mirrored" AS "namespace__mirrored", "namespace"."deleted_at" AS "namespace__deleted_at", "namespace"."uuid" AS "namespace__uuid", "namespace"."created_at" AS "namespace__created_at", "namespace"."updated_at" AS "namespace__updated_at" FROM "users" AS "user" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "user"."namespace_id") AND "namespace"."deleted_at" IS NULL WHERE (username = 'retry-admin') AND "user"."deleted_at" IS NULL`,
	},
	Columns: map[string][]string{
		"usersFields_4dde1b0":                    {"id", "email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"organizationsFields_816a592":            {"id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "is_root", "is_hierarchical", "namespace_id", "verify_status", "uuid", "deleted_at", "created_at", "updated_at"},
		"namespacesFields_8857af1":               {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at"},
		"usersFields_c304ed0":                    {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"userRolesFields_dccfed8":                {"id", "user_id", "role_code", "operator_user_id", "created_at", "deleted_at"},
		"namespacesFields_5ba20a5":               {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"statementFields_32e160f":                {"organization_id", "organization_uuid", "namespace_uuid"},
		"repositoryAuthorizationsFields_e94da0a": {"id", "repository_id", "subject_type", "subject_id", "subject_uuid", "role", "create_user_id", "created_at", "updated_at"},
		"usersFields_c304ed0_personalNamespace":  {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at", "namespace__id", "namespace__path", "namespace__user_id", "namespace__namespace_type", "namespace__mirrored", "namespace__deleted_at", "namespace__uuid", "namespace__created_at", "namespace__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestOrganizationComponent_DeleteDefersFailedCleanup/SSO": {
			"saas": `[
{"rows":[[54,null,"active",null,"none",null,false,null,{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"bindings":[{"kind":"uuid4","value":"9b360157-a142-49bd-9f38-55bab5c4706c"}],"sql_ref":"insertUsers_77daa6f","columns_ref":"usersFields_4dde1b0"},
{"rows":[[55,null,"active",null,"none",null,false,null,{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"bindings":[{"kind":"uuid4","value":"5240720a-a9bd-43b0-a832-dbd4548c350a"}],"sql_ref":"insertUsers_ce451be","columns_ref":"usersFields_4dde1b0"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:54', 0))"},
{"columns":["id","verify_status","deleted_at","created_at","updated_at"],"rows":[[13,"none",null,{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'retry-org', '', '', 54, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"d8c7fd58-c521-4bdd-a3a6-b2bb23105e6c"}]},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[51,null,{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"bindings":[{"kind":"uuid4","value":"d8c7fd58-c521-4bdd-a3a6-b2bb23105e6c"}],"sql_ref":"insertNamespaces_5e9283e"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'retry-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 54, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 51, \"verify_status\" = 'none', \"uuid\" = '{{uuid4}}', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 13)","bindings":[{"kind":"uuid4","value":"d8c7fd58-c521-4bdd-a3a6-b2bb23105e6c"},{"kind":"timestamp","value":"2026-11-13 16:56:19.065451+00:00"}]},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 13)"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[9,null,{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 13, 54, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["uuid"],"rows":[["9b360157-a142-49bd-9f38-55bab5c4706c"]],"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 54) AND \"user\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[13,"","retry-org","","",54,"","",false,"",true,false,51,"none",{"bytes":"ZDhjN2ZkNTgtYzUyMS00YmRkLWEzYTYtYjJiYjIzMTA1ZTZj"},null,{"clock_offset_us":-12210},{"time":"2026-11-13T16:56:19.065451Z"}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[51,"retry-org",0,"organization",false,null,"d8c7fd58-c521-4bdd-a3a6-b2bb23105e6c",{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"sql_ref":"selectNamespaces_e700df1","columns_ref":"namespacesFields_8857af1"},
{"rows":[[54,0,"","retry-admin",null,"",0,"9b360157-a142-49bd-9f38-55bab5c4706c","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-12210},{"clock_offset_us":-12210},null,null,null,null,null,null,null,null,null]],"sql_ref":"selectUsers_117e21c_personalNamespace","columns_ref":"usersFields_c304ed0_personalNamespace"},
{"rows":[],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (54)) AND \"namespace\".\"deleted_at\" IS NULL","columns_ref":"namespacesFields_8857af1"},
{"rows":[],"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (54)) AND \"ur\".\"deleted_at\" IS NULL","columns_ref":"userRolesFields_dccfed8"},
{"rows":[[51,"retry-org",0,"organization",false,null,"d8c7fd58-c521-4bdd-a3a6-b2bb23105e6c",{"clock_offset_us":-12210},{"clock_offset_us":-12210},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_1e22a9a","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"begin"},
{"rows":[[13,"","retry-org","","",54,"","",false,"",true,false,51,"none",{"bytes":"ZDhjN2ZkNTgtYzUyMS00YmRkLWEzYTYtYjJiYjIzMTA1ZTZj"},null,{"clock_offset_us":-12210},{"time":"2026-11-13T16:56:19.065451Z"}]],"sql_ref":"selectOrganizations_b524ed3","columns_ref":"organizationsFields_816a592"},
{"rows":[[51,"retry-org",0,"organization",false,null,"d8c7fd58-c521-4bdd-a3a6-b2bb23105e6c",{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 51) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql_ref":"selectRepositories_b67f4cc"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 13)"},
{"affected":1,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 13 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 13 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 51 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (51) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[13,"d8c7fd58-c521-4bdd-a3a6-b2bb23105e6c","d8c7fd58-c521-4bdd-a3a6-b2bb23105e6c"]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (13) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[[13,"9b360157-a142-49bd-9f38-55bab5c4706c"]],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (13) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (13)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[[13,"","retry-org","","",54,"","",false,"",true,false,51,"none",{"bytes":"ZDhjN2ZkNTgtYzUyMS00YmRkLWEzYTYtYjJiYjIzMTA1ZTZj"},{"clock_offset_us":-12210},{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[51,"retry-org",0,"organization",false,{"clock_offset_us":-12210},"d8c7fd58-c521-4bdd-a3a6-b2bb23105e6c",{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"sql_ref":"selectNamespaces_e700df1","columns_ref":"namespacesFields_8857af1"},
{"rows":[[13,"","retry-org","","",54,"","",false,"",true,false,51,"none",{"bytes":"ZDhjN2ZkNTgtYzUyMS00YmRkLWEzYTYtYjJiYjIzMTA1ZTZj"},{"clock_offset_us":-12210},{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[51,"retry-org",0,"organization",false,{"clock_offset_us":-12210},"d8c7fd58-c521-4bdd-a3a6-b2bb23105e6c",{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"sql_ref":"selectNamespaces_e700df1","columns_ref":"namespacesFields_8857af1"},
{"rows":[[13,"","retry-org","","",54,"","",false,"",true,false,51,"none",{"bytes":"ZDhjN2ZkNTgtYzUyMS00YmRkLWEzYTYtYjJiYjIzMTA1ZTZj"},{"clock_offset_us":-12210},{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[51,"retry-org",0,"organization",false,{"clock_offset_us":-12210},"d8c7fd58-c521-4bdd-a3a6-b2bb23105e6c",{"clock_offset_us":-12210},{"clock_offset_us":-12210}]],"sql_ref":"selectNamespaces_e700df1","columns_ref":"namespacesFields_8857af1"}
]`,
			"ee": `[
{"rows":[[96,null,"active",null,"none",null,false,null,{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"bindings":[{"kind":"uuid4","value":"7e9a765c-9dfb-41da-acfe-adc05fd62db8"}],"sql_ref":"insertUsers_77daa6f","columns_ref":"usersFields_4dde1b0"},
{"rows":[[97,null,"active",null,"none",null,false,null,{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"bindings":[{"kind":"uuid4","value":"040033f2-7771-4898-b6d7-a21944d92a6a"}],"sql_ref":"insertUsers_ce451be","columns_ref":"usersFields_4dde1b0"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:96', 0))"},
{"columns":["id","verify_status","deleted_at","created_at","updated_at"],"rows":[[21,"none",null,{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'retry-org', '', '', 96, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"c224a244-64c6-435e-954a-a8ab1e541a86"}]},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[91,null,{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"bindings":[{"kind":"uuid4","value":"c224a244-64c6-435e-954a-a8ab1e541a86"}],"sql_ref":"insertNamespaces_5e9283e"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'retry-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 96, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 91, \"verify_status\" = 'none', \"uuid\" = '{{uuid4}}', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 21)","bindings":[{"kind":"uuid4","value":"c224a244-64c6-435e-954a-a8ab1e541a86"},{"kind":"timestamp","value":"2026-11-13 16:49:04.292447+00:00"}]},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 21)"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[17,null,{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 21, 96, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["uuid"],"rows":[["7e9a765c-9dfb-41da-acfe-adc05fd62db8"]],"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 96) AND \"user\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[21,"","retry-org","","",96,"","",false,"",true,false,91,"none",{"bytes":"YzIyNGEyNDQtNjRjNi00MzVlLTk1NGEtYThhYjFlNTQxYTg2"},null,{"clock_offset_us":-18425},{"time":"2026-11-13T16:49:04.292447Z"}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[91,"retry-org",0,"organization",false,null,"c224a244-64c6-435e-954a-a8ab1e541a86",{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"sql_ref":"selectNamespaces_ff19881","columns_ref":"namespacesFields_8857af1"},
{"rows":[[96,0,"","retry-admin",null,"",0,"7e9a765c-9dfb-41da-acfe-adc05fd62db8","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-18425},{"clock_offset_us":-18425},null,null,null,null,null,null,null,null,null]],"sql_ref":"selectUsers_117e21c_personalNamespace","columns_ref":"usersFields_c304ed0_personalNamespace"},
{"rows":[],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (96)) AND \"namespace\".\"deleted_at\" IS NULL","columns_ref":"namespacesFields_8857af1"},
{"rows":[],"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (96)) AND \"ur\".\"deleted_at\" IS NULL","columns_ref":"userRolesFields_dccfed8"},
{"rows":[[91,"retry-org",0,"organization",false,null,"c224a244-64c6-435e-954a-a8ab1e541a86",{"clock_offset_us":-18425},{"clock_offset_us":-18425},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_1e22a9a","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"begin"},
{"rows":[[21,"","retry-org","","",96,"","",false,"",true,false,91,"none",{"bytes":"YzIyNGEyNDQtNjRjNi00MzVlLTk1NGEtYThhYjFlNTQxYTg2"},null,{"clock_offset_us":-18425},{"time":"2026-11-13T16:49:04.292447Z"}]],"sql_ref":"selectOrganizations_b524ed3","columns_ref":"organizationsFields_816a592"},
{"rows":[[91,"retry-org",0,"organization",false,null,"c224a244-64c6-435e-954a-a8ab1e541a86",{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 91) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql_ref":"selectRepositories_b67f4cc"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 21)"},
{"affected":1,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 21 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 21 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 91 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (91) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[21,"c224a244-64c6-435e-954a-a8ab1e541a86","c224a244-64c6-435e-954a-a8ab1e541a86"]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (21) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[[21,"7e9a765c-9dfb-41da-acfe-adc05fd62db8"]],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (21) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (21)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[[21,"","retry-org","","",96,"","",false,"",true,false,91,"none",{"bytes":"YzIyNGEyNDQtNjRjNi00MzVlLTk1NGEtYThhYjFlNTQxYTg2"},{"clock_offset_us":-18425},{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[91,"retry-org",0,"organization",false,{"clock_offset_us":-18425},"c224a244-64c6-435e-954a-a8ab1e541a86",{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"sql_ref":"selectNamespaces_ff19881","columns_ref":"namespacesFields_8857af1"},
{"rows":[[21,"","retry-org","","",96,"","",false,"",true,false,91,"none",{"bytes":"YzIyNGEyNDQtNjRjNi00MzVlLTk1NGEtYThhYjFlNTQxYTg2"},{"clock_offset_us":-18425},{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[91,"retry-org",0,"organization",false,{"clock_offset_us":-18425},"c224a244-64c6-435e-954a-a8ab1e541a86",{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"sql_ref":"selectNamespaces_ff19881","columns_ref":"namespacesFields_8857af1"},
{"rows":[[21,"","retry-org","","",96,"","",false,"",true,false,91,"none",{"bytes":"YzIyNGEyNDQtNjRjNi00MzVlLTk1NGEtYThhYjFlNTQxYTg2"},{"clock_offset_us":-18425},{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[91,"retry-org",0,"organization",false,{"clock_offset_us":-18425},"c224a244-64c6-435e-954a-a8ab1e541a86",{"clock_offset_us":-18425},{"clock_offset_us":-18425}]],"sql_ref":"selectNamespaces_ff19881","columns_ref":"namespacesFields_8857af1"}
]`,
			"default": `[
{"rows":[[17,null,"active",null,"none",null,false,null,{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"bindings":[{"kind":"uuid4","value":"c7b3c7d2-3db5-4c30-9b36-530ca5a0b6b1"}],"sql_ref":"insertUsers_77daa6f","columns_ref":"usersFields_4dde1b0"},
{"rows":[[18,null,"active",null,"none",null,false,null,{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"bindings":[{"kind":"uuid4","value":"3932db5f-60d8-4789-b348-ac38ac4b7e3e"}],"sql_ref":"insertUsers_ce451be","columns_ref":"usersFields_4dde1b0"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:17', 0))"},
{"columns":["id","verify_status","deleted_at","created_at","updated_at"],"rows":[[1,"none",null,{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'retry-org', '', '', 17, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"ab7acfbb-f73f-4ed8-ad9e-cbd78c12ddd3"}]},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[17,null,{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"bindings":[{"kind":"uuid4","value":"ab7acfbb-f73f-4ed8-ad9e-cbd78c12ddd3"}],"sql_ref":"insertNamespaces_5e9283e"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'retry-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 17, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 17, \"verify_status\" = 'none', \"uuid\" = '{{uuid4}}', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 1)","bindings":[{"kind":"uuid4","value":"ab7acfbb-f73f-4ed8-ad9e-cbd78c12ddd3"},{"kind":"timestamp","value":"2026-11-13 16:47:36.835622+00:00"}]},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 1)"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[1,null,{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 17, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["uuid"],"rows":[["c7b3c7d2-3db5-4c30-9b36-530ca5a0b6b1"]],"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 17) AND \"user\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[1,"","retry-org","","",17,"","",false,"",true,false,17,"none",{"bytes":"YWI3YWNmYmItZjczZi00ZWQ4LWFkOWUtY2JkNzhjMTJkZGQz"},null,{"clock_offset_us":-24450},{"time":"2026-11-13T16:47:36.835622Z"}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[17,"retry-org",0,"organization",false,null,"ab7acfbb-f73f-4ed8-ad9e-cbd78c12ddd3",{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"sql_ref":"selectNamespaces_0f9adb0","columns_ref":"namespacesFields_8857af1"},
{"rows":[[17,0,"","retry-admin",null,"",0,"c7b3c7d2-3db5-4c30-9b36-530ca5a0b6b1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-24450},{"clock_offset_us":-24450},null,null,null,null,null,null,null,null,null]],"sql_ref":"selectUsers_117e21c_personalNamespace","columns_ref":"usersFields_c304ed0_personalNamespace"},
{"rows":[],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (17)) AND \"namespace\".\"deleted_at\" IS NULL","columns_ref":"namespacesFields_8857af1"},
{"rows":[],"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (17)) AND \"ur\".\"deleted_at\" IS NULL","columns_ref":"userRolesFields_dccfed8"},
{"rows":[[17,"retry-org",0,"organization",false,null,"ab7acfbb-f73f-4ed8-ad9e-cbd78c12ddd3",{"clock_offset_us":-24450},{"clock_offset_us":-24450},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_1e22a9a","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"begin"},
{"rows":[[1,"","retry-org","","",17,"","",false,"",true,false,17,"none",{"bytes":"YWI3YWNmYmItZjczZi00ZWQ4LWFkOWUtY2JkNzhjMTJkZGQz"},null,{"clock_offset_us":-24450},{"time":"2026-11-13T16:47:36.835622Z"}]],"sql_ref":"selectOrganizations_b524ed3","columns_ref":"organizationsFields_816a592"},
{"rows":[[17,"retry-org",0,"organization",false,null,"ab7acfbb-f73f-4ed8-ad9e-cbd78c12ddd3",{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 17) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql_ref":"selectRepositories_b67f4cc"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 1)"},
{"affected":1,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 1 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 1 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 17 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (17) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[1,"ab7acfbb-f73f-4ed8-ad9e-cbd78c12ddd3","ab7acfbb-f73f-4ed8-ad9e-cbd78c12ddd3"]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (1) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[[1,"c7b3c7d2-3db5-4c30-9b36-530ca5a0b6b1"]],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (1) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (1)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[[1,"","retry-org","","",17,"","",false,"",true,false,17,"none",{"bytes":"YWI3YWNmYmItZjczZi00ZWQ4LWFkOWUtY2JkNzhjMTJkZGQz"},{"clock_offset_us":-24450},{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[17,"retry-org",0,"organization",false,{"clock_offset_us":-24450},"ab7acfbb-f73f-4ed8-ad9e-cbd78c12ddd3",{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"sql_ref":"selectNamespaces_0f9adb0","columns_ref":"namespacesFields_8857af1"},
{"rows":[[1,"","retry-org","","",17,"","",false,"",true,false,17,"none",{"bytes":"YWI3YWNmYmItZjczZi00ZWQ4LWFkOWUtY2JkNzhjMTJkZGQz"},{"clock_offset_us":-24450},{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[17,"retry-org",0,"organization",false,{"clock_offset_us":-24450},"ab7acfbb-f73f-4ed8-ad9e-cbd78c12ddd3",{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"sql_ref":"selectNamespaces_0f9adb0","columns_ref":"namespacesFields_8857af1"},
{"rows":[[1,"","retry-org","","",17,"","",false,"",true,false,17,"none",{"bytes":"YWI3YWNmYmItZjczZi00ZWQ4LWFkOWUtY2JkNzhjMTJkZGQz"},{"clock_offset_us":-24450},{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[17,"retry-org",0,"organization",false,{"clock_offset_us":-24450},"ab7acfbb-f73f-4ed8-ad9e-cbd78c12ddd3",{"clock_offset_us":-24450},{"clock_offset_us":-24450}]],"sql_ref":"selectNamespaces_0f9adb0","columns_ref":"namespacesFields_8857af1"}
]`,
		},
		"TestOrganizationComponent_DeleteDefersFailedCleanup/ReBAC": {
			"ee": `[
{"rows":[[98,null,"active",null,"none",null,false,null,{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"bindings":[{"kind":"uuid4","value":"9a4b2062-15cd-4c65-9bee-c53d82bef63c"}],"sql_ref":"insertUsers_77daa6f","columns_ref":"usersFields_4dde1b0"},
{"rows":[[99,null,"active",null,"none",null,false,null,{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"bindings":[{"kind":"uuid4","value":"030c283a-9ed5-457e-8c8e-f77213bc7f07"}],"sql_ref":"insertUsers_ce451be","columns_ref":"usersFields_4dde1b0"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:98', 0))"},
{"columns":["id","verify_status","deleted_at","created_at","updated_at"],"rows":[[22,"none",null,{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'retry-org', '', '', 98, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"44a657c8-2ab3-4d69-9380-5f62c00fca50"}]},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[92,null,{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"bindings":[{"kind":"uuid4","value":"44a657c8-2ab3-4d69-9380-5f62c00fca50"}],"sql_ref":"insertNamespaces_5e9283e"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'retry-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 98, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 92, \"verify_status\" = 'none', \"uuid\" = '{{uuid4}}', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 22)","bindings":[{"kind":"uuid4","value":"44a657c8-2ab3-4d69-9380-5f62c00fca50"},{"kind":"timestamp","value":"2026-11-13 16:49:04.309895+00:00"}]},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 22)"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[18,null,{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 22, 98, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["uuid"],"rows":[["9a4b2062-15cd-4c65-9bee-c53d82bef63c"]],"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 98) AND \"user\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[22,"","retry-org","","",98,"","",false,"",true,false,92,"none",{"bytes":"NDRhNjU3YzgtMmFiMy00ZDY5LTkzODAtNWY2MmMwMGZjYTUw"},null,{"clock_offset_us":-16037},{"time":"2026-11-13T16:49:04.309895Z"}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[92,"retry-org",0,"organization",false,null,"44a657c8-2ab3-4d69-9380-5f62c00fca50",{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"sql_ref":"selectNamespaces_293c49b","columns_ref":"namespacesFields_8857af1"},
{"rows":[[98,0,"","retry-admin",null,"",0,"9a4b2062-15cd-4c65-9bee-c53d82bef63c","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-16037},{"clock_offset_us":-16037},null,null,null,null,null,null,null,null,null]],"sql_ref":"selectUsers_117e21c_personalNamespace","columns_ref":"usersFields_c304ed0_personalNamespace"},
{"rows":[],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (98)) AND \"namespace\".\"deleted_at\" IS NULL","columns_ref":"namespacesFields_8857af1"},
{"rows":[],"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (98)) AND \"ur\".\"deleted_at\" IS NULL","columns_ref":"userRolesFields_dccfed8"},
{"rows":[[92,"retry-org",0,"organization",false,null,"44a657c8-2ab3-4d69-9380-5f62c00fca50",{"clock_offset_us":-16037},{"clock_offset_us":-16037},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_1e22a9a","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"begin"},
{"rows":[[22,"","retry-org","","",98,"","",false,"",true,false,92,"none",{"bytes":"NDRhNjU3YzgtMmFiMy00ZDY5LTkzODAtNWY2MmMwMGZjYTUw"},null,{"clock_offset_us":-16037},{"time":"2026-11-13T16:49:04.309895Z"}]],"sql_ref":"selectOrganizations_b524ed3","columns_ref":"organizationsFields_816a592"},
{"rows":[[92,"retry-org",0,"organization",false,null,"44a657c8-2ab3-4d69-9380-5f62c00fca50",{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 92) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql_ref":"selectRepositories_b67f4cc"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 22)"},
{"affected":1,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 22 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 22 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 92 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (92) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[22,"44a657c8-2ab3-4d69-9380-5f62c00fca50","44a657c8-2ab3-4d69-9380-5f62c00fca50"]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (22) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[[22,"9a4b2062-15cd-4c65-9bee-c53d82bef63c"]],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (22) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (22)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[[22,"","retry-org","","",98,"","",false,"",true,false,92,"none",{"bytes":"NDRhNjU3YzgtMmFiMy00ZDY5LTkzODAtNWY2MmMwMGZjYTUw"},{"clock_offset_us":-16037},{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[92,"retry-org",0,"organization",false,{"clock_offset_us":-16037},"44a657c8-2ab3-4d69-9380-5f62c00fca50",{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"sql_ref":"selectNamespaces_293c49b","columns_ref":"namespacesFields_8857af1"},
{"rows":[[22,"","retry-org","","",98,"","",false,"",true,false,92,"none",{"bytes":"NDRhNjU3YzgtMmFiMy00ZDY5LTkzODAtNWY2MmMwMGZjYTUw"},{"clock_offset_us":-16037},{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[92,"retry-org",0,"organization",false,{"clock_offset_us":-16037},"44a657c8-2ab3-4d69-9380-5f62c00fca50",{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"sql_ref":"selectNamespaces_293c49b","columns_ref":"namespacesFields_8857af1"},
{"rows":[[22,"","retry-org","","",98,"","",false,"",true,false,92,"none",{"bytes":"NDRhNjU3YzgtMmFiMy00ZDY5LTkzODAtNWY2MmMwMGZjYTUw"},{"clock_offset_us":-16037},{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[92,"retry-org",0,"organization",false,{"clock_offset_us":-16037},"44a657c8-2ab3-4d69-9380-5f62c00fca50",{"clock_offset_us":-16037},{"clock_offset_us":-16037}]],"sql_ref":"selectNamespaces_293c49b","columns_ref":"namespacesFields_8857af1"}
]`,
			"saas": `[
{"rows":[[56,null,"active",null,"none",null,false,null,{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"bindings":[{"kind":"uuid4","value":"3681bf7b-7dee-4129-9bc0-db25a687a586"}],"sql_ref":"insertUsers_77daa6f","columns_ref":"usersFields_4dde1b0"},
{"rows":[[57,null,"active",null,"none",null,false,null,{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"bindings":[{"kind":"uuid4","value":"5ade31d7-de90-4c60-8944-50da3412ee39"}],"sql_ref":"insertUsers_ce451be","columns_ref":"usersFields_4dde1b0"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:56', 0))"},
{"columns":["id","verify_status","deleted_at","created_at","updated_at"],"rows":[[14,"none",null,{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'retry-org', '', '', 56, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"f0bd8410-787b-4639-89e2-c617eb89713c"}]},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[52,null,{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"bindings":[{"kind":"uuid4","value":"f0bd8410-787b-4639-89e2-c617eb89713c"}],"sql_ref":"insertNamespaces_5e9283e"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'retry-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 56, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 52, \"verify_status\" = 'none', \"uuid\" = '{{uuid4}}', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 14)","bindings":[{"kind":"uuid4","value":"f0bd8410-787b-4639-89e2-c617eb89713c"},{"kind":"timestamp","value":"2026-11-13 16:56:19.082382+00:00"}]},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 14)"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[10,null,{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 14, 56, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["uuid"],"rows":[["3681bf7b-7dee-4129-9bc0-db25a687a586"]],"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 56) AND \"user\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[14,"","retry-org","","",56,"","",false,"",true,false,52,"none",{"bytes":"ZjBiZDg0MTAtNzg3Yi00NjM5LTg5ZTItYzYxN2ViODk3MTNj"},null,{"clock_offset_us":-12246},{"time":"2026-11-13T16:56:19.082382Z"}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[52,"retry-org",0,"organization",false,null,"f0bd8410-787b-4639-89e2-c617eb89713c",{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"sql_ref":"selectNamespaces_681813d","columns_ref":"namespacesFields_8857af1"},
{"rows":[[56,0,"","retry-admin",null,"",0,"3681bf7b-7dee-4129-9bc0-db25a687a586","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-12246},{"clock_offset_us":-12246},null,null,null,null,null,null,null,null,null]],"sql_ref":"selectUsers_117e21c_personalNamespace","columns_ref":"usersFields_c304ed0_personalNamespace"},
{"rows":[],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (56)) AND \"namespace\".\"deleted_at\" IS NULL","columns_ref":"namespacesFields_8857af1"},
{"rows":[],"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (56)) AND \"ur\".\"deleted_at\" IS NULL","columns_ref":"userRolesFields_dccfed8"},
{"rows":[[52,"retry-org",0,"organization",false,null,"f0bd8410-787b-4639-89e2-c617eb89713c",{"clock_offset_us":-12246},{"clock_offset_us":-12246},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_1e22a9a","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"begin"},
{"rows":[[14,"","retry-org","","",56,"","",false,"",true,false,52,"none",{"bytes":"ZjBiZDg0MTAtNzg3Yi00NjM5LTg5ZTItYzYxN2ViODk3MTNj"},null,{"clock_offset_us":-12246},{"time":"2026-11-13T16:56:19.082382Z"}]],"sql_ref":"selectOrganizations_b524ed3","columns_ref":"organizationsFields_816a592"},
{"rows":[[52,"retry-org",0,"organization",false,null,"f0bd8410-787b-4639-89e2-c617eb89713c",{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 52) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql_ref":"selectRepositories_b67f4cc"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 14)"},
{"affected":1,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 14 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 14 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 52 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (52) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[14,"f0bd8410-787b-4639-89e2-c617eb89713c","f0bd8410-787b-4639-89e2-c617eb89713c"]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (14) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[[14,"3681bf7b-7dee-4129-9bc0-db25a687a586"]],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (14) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (14)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[[14,"","retry-org","","",56,"","",false,"",true,false,52,"none",{"bytes":"ZjBiZDg0MTAtNzg3Yi00NjM5LTg5ZTItYzYxN2ViODk3MTNj"},{"clock_offset_us":-12246},{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[52,"retry-org",0,"organization",false,{"clock_offset_us":-12246},"f0bd8410-787b-4639-89e2-c617eb89713c",{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"sql_ref":"selectNamespaces_681813d","columns_ref":"namespacesFields_8857af1"},
{"rows":[[14,"","retry-org","","",56,"","",false,"",true,false,52,"none",{"bytes":"ZjBiZDg0MTAtNzg3Yi00NjM5LTg5ZTItYzYxN2ViODk3MTNj"},{"clock_offset_us":-12246},{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[52,"retry-org",0,"organization",false,{"clock_offset_us":-12246},"f0bd8410-787b-4639-89e2-c617eb89713c",{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"sql_ref":"selectNamespaces_681813d","columns_ref":"namespacesFields_8857af1"},
{"rows":[[14,"","retry-org","","",56,"","",false,"",true,false,52,"none",{"bytes":"ZjBiZDg0MTAtNzg3Yi00NjM5LTg5ZTItYzYxN2ViODk3MTNj"},{"clock_offset_us":-12246},{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[52,"retry-org",0,"organization",false,{"clock_offset_us":-12246},"f0bd8410-787b-4639-89e2-c617eb89713c",{"clock_offset_us":-12246},{"clock_offset_us":-12246}]],"sql_ref":"selectNamespaces_681813d","columns_ref":"namespacesFields_8857af1"}
]`,
			"default": `[
{"rows":[[21,null,"active",null,"none",null,false,null,{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"bindings":[{"kind":"uuid4","value":"328fa541-e21f-46d6-adb1-65adac3cc7c1"}],"sql_ref":"insertUsers_77daa6f","columns_ref":"usersFields_4dde1b0"},
{"rows":[[22,null,"active",null,"none",null,false,null,{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"bindings":[{"kind":"uuid4","value":"83a3b704-500d-4500-93cb-1a9142863679"}],"sql_ref":"insertUsers_ce451be","columns_ref":"usersFields_4dde1b0"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:21', 0))"},
{"columns":["id","verify_status","deleted_at","created_at","updated_at"],"rows":[[5,"none",null,{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'retry-org', '', '', 21, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","bindings":[{"kind":"uuid4","value":"62e2fee1-968c-4ea2-80a1-f7efa84e1375"}]},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[22,null,{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"bindings":[{"kind":"uuid4","value":"62e2fee1-968c-4ea2-80a1-f7efa84e1375"}],"sql_ref":"insertNamespaces_5e9283e"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'retry-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 21, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 22, \"verify_status\" = 'none', \"uuid\" = '{{uuid4}}', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 5)","bindings":[{"kind":"uuid4","value":"62e2fee1-968c-4ea2-80a1-f7efa84e1375"},{"kind":"timestamp","value":"2026-11-13 16:47:36.857754+00:00"}]},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 5)"},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[5,null,{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 5, 21, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["uuid"],"rows":[["328fa541-e21f-46d6-adb1-65adac3cc7c1"]],"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 21) AND \"user\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[5,"","retry-org","","",21,"","",false,"",true,false,22,"none",{"bytes":"NjJlMmZlZTEtOTY4Yy00ZWEyLTgwYTEtZjdlZmE4NGUxMzc1"},null,{"clock_offset_us":-14473},{"time":"2026-11-13T16:47:36.857754Z"}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[22,"retry-org",0,"organization",false,null,"62e2fee1-968c-4ea2-80a1-f7efa84e1375",{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"sql_ref":"selectNamespaces_b79ef8c","columns_ref":"namespacesFields_8857af1"},
{"rows":[[21,0,"","retry-admin",null,"",0,"328fa541-e21f-46d6-adb1-65adac3cc7c1","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-14473},{"clock_offset_us":-14473},null,null,null,null,null,null,null,null,null]],"sql_ref":"selectUsers_117e21c_personalNamespace","columns_ref":"usersFields_c304ed0_personalNamespace"},
{"rows":[],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (21)) AND \"namespace\".\"deleted_at\" IS NULL","columns_ref":"namespacesFields_8857af1"},
{"rows":[],"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (21)) AND \"ur\".\"deleted_at\" IS NULL","columns_ref":"userRolesFields_dccfed8"},
{"rows":[[22,"retry-org",0,"organization",false,null,"62e2fee1-968c-4ea2-80a1-f7efa84e1375",{"clock_offset_us":-14473},{"clock_offset_us":-14473},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_1e22a9a","columns_ref":"namespacesFields_5ba20a5"},
{"tx":"begin"},
{"rows":[[5,"","retry-org","","",21,"","",false,"",true,false,22,"none",{"bytes":"NjJlMmZlZTEtOTY4Yy00ZWEyLTgwYTEtZjdlZmE4NGUxMzc1"},null,{"clock_offset_us":-14473},{"time":"2026-11-13T16:47:36.857754Z"}]],"sql_ref":"selectOrganizations_b524ed3","columns_ref":"organizationsFields_816a592"},
{"rows":[[22,"retry-org",0,"organization",false,null,"62e2fee1-968c-4ea2-80a1-f7efa84e1375",{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 22) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql_ref":"selectRepositories_b67f4cc"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 5)"},
{"affected":1,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 5 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 5 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 22 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (22) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[5,"62e2fee1-968c-4ea2-80a1-f7efa84e1375","62e2fee1-968c-4ea2-80a1-f7efa84e1375"]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (5) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[[5,"328fa541-e21f-46d6-adb1-65adac3cc7c1"]],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (5) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (5)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[[5,"","retry-org","","",21,"","",false,"",true,false,22,"none",{"bytes":"NjJlMmZlZTEtOTY4Yy00ZWEyLTgwYTEtZjdlZmE4NGUxMzc1"},{"clock_offset_us":-14473},{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[22,"retry-org",0,"organization",false,{"clock_offset_us":-14473},"62e2fee1-968c-4ea2-80a1-f7efa84e1375",{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"sql_ref":"selectNamespaces_b79ef8c","columns_ref":"namespacesFields_8857af1"},
{"rows":[[5,"","retry-org","","",21,"","",false,"",true,false,22,"none",{"bytes":"NjJlMmZlZTEtOTY4Yy00ZWEyLTgwYTEtZjdlZmE4NGUxMzc1"},{"clock_offset_us":-14473},{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[22,"retry-org",0,"organization",false,{"clock_offset_us":-14473},"62e2fee1-968c-4ea2-80a1-f7efa84e1375",{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"sql_ref":"selectNamespaces_b79ef8c","columns_ref":"namespacesFields_8857af1"},
{"rows":[[5,"","retry-org","","",21,"","",false,"",true,false,22,"none",{"bytes":"NjJlMmZlZTEtOTY4Yy00ZWEyLTgwYTEtZjdlZmE4NGUxMzc1"},{"clock_offset_us":-14473},{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"sql_ref":"selectOrganizations_6dce4f5","columns_ref":"organizationsFields_816a592"},
{"rows":[[22,"retry-org",0,"organization",false,{"clock_offset_us":-14473},"62e2fee1-968c-4ea2-80a1-f7efa84e1375",{"clock_offset_us":-14473},{"clock_offset_us":-14473}]],"sql_ref":"selectNamespaces_b79ef8c","columns_ref":"namespacesFields_8857af1"}
]`,
		},
	},
})
