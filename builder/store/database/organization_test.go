package database_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// setOrgStoreTestDB selects the test database for constructor calls and restores the previous default.
// Callers must not run in parallel because the default database is shared within the test process.
func setOrgStoreTestDB(t *testing.T, db *database.DB) {
	t.Helper()
	previousDB := database.GetDB()
	database.SetDB(db)
	t.Cleanup(func() { database.SetDB(previousDB) })
}

// TestOrganizationStore_CRUD checks business outcomes with transaction-bound mock dependencies.
func TestOrganizationStore_CRUD(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.TODO()
	uuid := fixtureUUID()

	store := database.NewOrgStore(false, &testRepositoryDeletionJobClient{db: db})
	err := store.Create(ctx, &database.Organization{
		Name:     "o1",
		Nickname: "o1_nickname",
		UUID:     uuid,
	}, &database.Namespace{Path: "o1"})
	require.Nil(t, err)

	//search with name
	orgs, total, err := store.Search(ctx, "o1", 10, 1, "", "", "")
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, "o1", orgs[0].Name)
	require.Equal(t, uuid, orgs[0].UUID)
	//search with nickname
	orgs, total, err = store.Search(ctx, "nickname", 10, 1, "", "", "")
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, "o1_nickname", orgs[0].Nickname)
	//empty search second page
	orgs, total, err = store.Search(ctx, "nickname", 10, 2, "", "", "")
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Empty(t, orgs)

	org := &database.Organization{}
	err = db.Core.NewSelect().Model(org).Where("path=?", "o1").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "o1", org.Name)
	ns := &database.Namespace{}
	err = db.Core.NewSelect().Model(ns).Where("path=?", "o1").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "o1", ns.Path)
	require.Equal(t, database.OrgNamespace, ns.NamespaceType)

	orgv, err := store.FindByPath(ctx, "o1")
	require.Nil(t, err)
	require.Equal(t, "o1", orgv.Name)
	organizationsByUUID, err := store.FindByUUIDs(ctx, []string{uuid.String()})
	require.Nil(t, err)
	require.Len(t, organizationsByUUID, 1)
	require.Equal(t, uuid, organizationsByUUID[0].UUID)

	exist, err := store.Exists(ctx, "o1")
	require.Nil(t, err)
	require.True(t, exist)
	exist, err = store.Exists(ctx, "bar")
	require.Nil(t, err)
	require.False(t, exist)

	org.Homepage = "abc"
	err = store.Update(ctx, org)
	require.Nil(t, err)
	org = &database.Organization{}
	err = db.Core.NewSelect().Model(org).Where("path=?", "o1").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "abc", org.Homepage)

	owner := &database.User{Username: "u1"}
	err = db.Core.NewInsert().Model(owner).Scan(ctx, owner)
	require.Nil(t, err)

	member := &database.Member{
		OrganizationID: org.ID,
		UserID:         321,
		Role:           string(types.UserRead),
	}

	err = store.Create(ctx, &database.Organization{
		Name:     "o2",
		Nickname: "o2_nickname",
	}, &database.Namespace{Path: "o2"})
	require.Nil(t, err)

	org2 := &database.Organization{}
	err = db.Core.NewSelect().Model(org2).Where("path=?", "o2").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "o2", org2.Name)

	member2 := &database.Member{
		OrganizationID: org2.ID,
		UserID:         321,
		Role:           string(types.UserRead),
		DeletedAt:      time.Now(),
	}

	err = db.Core.NewInsert().Model(member).Scan(ctx, member)
	require.Nil(t, err)
	org.UserID = owner.ID
	err = store.Update(ctx, org)
	require.Nil(t, err)

	err = db.Core.NewInsert().Model(member2).Scan(ctx, member2)
	require.Nil(t, err)

	orgs, total, err = store.GetUserOwnOrgs(ctx, "u1")
	require.Nil(t, err)
	require.Equal(t, 1, len(orgs))
	require.Equal(t, 1, total)
	isLastAdmin, err := store.IsLastOrganizationAdmin(ctx, "u1")
	require.NoError(t, err)
	require.False(t, isLastAdmin)
	adminMember := &database.Member{
		OrganizationID: org.ID,
		UserID:         owner.ID,
		Role:           string(types.UserAdmin),
	}
	require.NoError(t, db.Core.NewInsert().Model(adminMember).Scan(ctx, adminMember))
	isLastAdmin, err = store.IsLastOrganizationAdmin(ctx, "u1")
	require.NoError(t, err)
	require.True(t, isLastAdmin)
	require.ErrorIs(t, database.NewMemberStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db)).Delete(ctx, org.ID, owner.ID), errorx.ErrLastOrgAdmin)
	isLastAdmin, err = store.IsLastOrganizationAdmin(ctx, "u1")
	require.NoError(t, err)
	require.True(t, isLastAdmin)

	orgs, err = store.GetUserBelongOrgs(ctx, 321)
	require.Nil(t, err)
	require.Equal(t, 1, len(orgs))

	_, err = store.Delete(ctx, "o1")
	require.Nil(t, err)
	membershipCount, err := db.Core.NewSelect().Model((*database.Member)(nil)).Where("member.organization_id = ?", org.ID).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, membershipCount)
	exist, err = store.Exists(ctx, "foo")
	require.Nil(t, err)
	require.False(t, exist)

}

// TestOrganizationStore_FindByUUIDsFiltersByModeAndActiveRoot verifies UUID lookups follow the active organization mode and root state.
func TestOrganizationStore_FindByUUIDsFiltersByModeAndActiveRoot(t *testing.T) {
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.Background()

	legacyUUID := phase4UUID()
	legacyStore := database.NewOrgStore(false, nil)
	require.NoError(t, legacyStore.Create(ctx, &database.Organization{
		Name: "legacy-org", UUID: legacyUUID,
	}, &database.Namespace{Path: "legacy-org", UUID: legacyUUID.String()}))
	childUUID := phase4UUID()
	child := &database.Organization{Name: "legacy-child", UUID: childUUID}
	require.NoError(t, legacyStore.Create(ctx, child, &database.Namespace{Path: "legacy-child", UUID: childUUID.String()}))
	_, err := db.Core.NewUpdate().Model((*database.Organization)(nil)).
		Set("is_root = FALSE").Where("id = ?", child.ID).Exec(ctx)
	require.NoError(t, err)

	deletedUUID := phase4UUID()
	require.NoError(t, legacyStore.Create(ctx, &database.Organization{
		Name: "deleted-org", UUID: deletedUUID,
	}, &database.Namespace{Path: "deleted-org", UUID: deletedUUID.String()}))
	_, err = db.Core.NewUpdate().
		Model((*database.Organization)(nil)).
		Set("deleted_at = ?", time.Now()).
		Where("uuid = ?", deletedUUID).
		Exec(ctx)
	require.NoError(t, err)

	organizations, err := legacyStore.FindByUUIDs(ctx, []string{legacyUUID.String(), childUUID.String(), deletedUUID.String()})
	require.NoError(t, err)
	require.Len(t, organizations, 1)
	require.Equal(t, legacyUUID, organizations[0].UUID)

	hierarchyStore := database.NewOrgStore(true, nil)
	hierarchyUUID := phase4UUID()
	hierarchyOrganization := &database.Organization{Name: "hierarchy-child", UUID: hierarchyUUID}
	require.NoError(t, hierarchyStore.Create(ctx, hierarchyOrganization, &database.Namespace{Path: "hierarchy-child", UUID: hierarchyUUID.String()}))
	_, err = db.Core.NewUpdate().Model((*database.Organization)(nil)).
		Set("is_root = FALSE").Where("id = ?", hierarchyOrganization.ID).Exec(ctx)
	require.NoError(t, err)
	organizations, err = hierarchyStore.FindByUUIDs(ctx, []string{legacyUUID.String()})
	require.NoError(t, err)
	require.Empty(t, organizations)
	organizations, err = hierarchyStore.FindByUUIDs(ctx, []string{hierarchyUUID.String()})
	require.NoError(t, err)
	require.Len(t, organizations, 1)
	require.Equal(t, hierarchyUUID, organizations[0].UUID)
}

// TestOrganizationStore_ModeFilters verifies that list queries follow the mode while direct lookups remain unrestricted.
func TestOrganizationStore_ModeFilters(t *testing.T) {
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.Background()

	legacyStore := database.NewOrgStore(false, &testRepositoryDeletionJobClient{db: db})
	hierarchyStore := database.NewOrgStore(true, nil)
	legacyOrganization := &database.Organization{
		Name: "mode-legacy", Nickname: "Legacy", UUID: phase4UUID(),
	}
	hierarchyOrganization := &database.Organization{
		Name: "mode-hierarchy", Nickname: "Hierarchy", UUID: phase4UUID(),
	}
	require.NoError(t, legacyStore.Create(ctx, legacyOrganization, &database.Namespace{Path: legacyOrganization.Name}))
	require.NoError(t, hierarchyStore.Create(ctx, hierarchyOrganization, &database.Namespace{Path: hierarchyOrganization.Name}))
	user := &database.User{Username: "mode-filter-user", UUID: phase4UUID().String()}
	require.NoError(t, db.Core.NewInsert().Model(user).Scan(ctx, user))
	for _, member := range []*database.Member{
		{OrganizationID: legacyOrganization.ID, UserID: user.ID, Role: string(types.UserAdmin)},
		{OrganizationID: hierarchyOrganization.ID, UserID: user.ID, Role: string(types.UserAdmin)},
	} {
		require.NoError(t, db.Core.NewInsert().Model(member).Scan(ctx, member))
	}

	var storedLegacy, storedHierarchy database.Organization
	require.NoError(t, db.Core.NewSelect().Model(&storedLegacy).Where("id = ?", legacyOrganization.ID).Scan(ctx))
	require.NoError(t, db.Core.NewSelect().Model(&storedHierarchy).Where("id = ?", hierarchyOrganization.ID).Scan(ctx))
	require.False(t, storedLegacy.IsHierarchical)
	require.True(t, storedHierarchy.IsHierarchical)

	legacyResult, err := legacyStore.FindByPath(ctx, hierarchyOrganization.Name)
	require.NoError(t, err)
	require.Equal(t, hierarchyOrganization.UUID, legacyResult.UUID)
	hierarchyResult, err := hierarchyStore.FindByPath(ctx, legacyOrganization.Name)
	require.NoError(t, err)
	require.Equal(t, legacyOrganization.UUID, hierarchyResult.UUID)

	legacyOrganizations, total, err := legacyStore.Search(ctx, "mode-", 20, 1, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, legacyOrganizations, 1)
	require.Equal(t, legacyOrganization.Name, legacyOrganizations[0].Name)

	hierarchyOrganizations, total, err := hierarchyStore.Search(ctx, "mode-", 20, 1, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, hierarchyOrganizations, 1)
	require.Equal(t, hierarchyOrganization.Name, hierarchyOrganizations[0].Name)

	legacyOrganizations, total, err = legacyStore.SearchUserBelongOrgs(ctx, user.ID, "mode-", 20, 1, "", "", "", "")
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, legacyOrganizations, 1)
	require.Equal(t, legacyOrganization.Name, legacyOrganizations[0].Name)

	hierarchyOrganizations, total, err = hierarchyStore.SearchUserBelongOrgs(ctx, user.ID, "mode-", 20, 1, "", "", "", "")
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, hierarchyOrganizations, 1)
	require.Equal(t, hierarchyOrganization.Name, hierarchyOrganizations[0].Name)
}

// rootOrganizationQueryRecorder captures executed SQL to verify mode-specific table access.
type rootOrganizationQueryRecorder struct {
	queries []string
}

// BeforeQuery preserves the query context.
func (h *rootOrganizationQueryRecorder) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

// AfterQuery records the statement executed by the organization lookup.
func (h *rootOrganizationQueryRecorder) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	h.queries = append(h.queries, event.Query)
}

// TestOrganizationStore_GetUserRootOrganizationsReturnsHierarchyRoots verifies membership resolution and mode-specific queries.
func TestOrganizationStore_GetUserRootOrganizationsReturnsHierarchyRoots(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.Background()

	root := createRootOrganization(t, ctx, db, "user-root-orgs", fixtureOptions)
	unitStore := database.NewOrganizationUnitStoreWithDBAndJobClients(db, &testRepositoryDeletionJobClient{db: db}, nil, fixtureOptions.jobs(db))
	research := createChild(t, ctx, unitStore, root, "user-root-orgs-research", nil, 1, fixtureOptions)
	it := createChild(t, ctx, unitStore, root, "user-root-orgs-it", &research.UUID, 1, fixtureOptions)

	users := []*database.User{
		createOrganizationUnitMemberTestUser(t, ctx, db, "user-root-orgs-a", fixtureOptions),
		createOrganizationUnitMemberTestUser(t, ctx, db, "user-root-orgs-b", fixtureOptions),
		createOrganizationUnitMemberTestUser(t, ctx, db, "user-root-orgs-c", fixtureOptions),
		createOrganizationUnitMemberTestUser(t, ctx, db, "user-root-orgs-d", fixtureOptions),
	}
	legacyStore := database.NewOrgStore(false, nil)
	legacyOrganization := &database.Organization{
		Name:     "user-root-orgs-legacy",
		Nickname: "Legacy organization",
		UUID:     fixtureUUID(),
		UserID:   users[0].ID,
		IsRoot:   true,
	}
	require.NoError(t, legacyStore.Create(ctx, legacyOrganization, &database.Namespace{
		Path: legacyOrganization.Name,
		UUID: legacyOrganization.UUID.String(),
	}))
	memberStore := database.NewMemberStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))
	require.NoError(t, memberStore.Add(ctx, legacyOrganization.ID, users[0].ID, string(types.UserRead)))
	researchOrganizationID := organizationIDForUnit(t, ctx, unitStore, research.UUID)
	itOrganizationID := organizationIDForUnit(t, ctx, unitStore, it.UUID)
	for _, membership := range []struct {
		userID         int64
		organizationID int64
	}{
		{users[0].ID, researchOrganizationID},
		{users[1].ID, itOrganizationID},
		{users[2].ID, root.ID},
		{users[3].ID, researchOrganizationID},
		{users[3].ID, itOrganizationID},
	} {
		require.NoError(t, memberStore.Add(ctx, membership.organizationID, membership.userID, string(types.UserRead)))
	}

	recorder := &rootOrganizationQueryRecorder{}
	db.BunDB.AddQueryHook(recorder)
	store := database.NewOrgStore(true, nil)
	for _, user := range users {
		organizations, err := store.GetUserRootOrganizations(ctx, user.ID)
		require.NoError(t, err)
		require.Len(t, organizations, 1)
		require.Equal(t, root.ID, organizations[0].ID)
		require.Equal(t, root.UUID, organizations[0].UUID)
		require.Empty(t, organizations[0].Role)
	}
	require.Len(t, recorder.queries, len(users))
	for _, query := range recorder.queries {
		require.Contains(t, query, "organization_units")
		require.Contains(t, query, "hierarchy_member_organization.is_hierarchical = TRUE")
	}

	recorder.queries = nil
	legacyOrganizations, err := legacyStore.GetUserRootOrganizations(ctx, users[0].ID)
	require.NoError(t, err)
	require.Len(t, legacyOrganizations, 1)
	require.Equal(t, legacyOrganization.ID, legacyOrganizations[0].ID)
	require.Equal(t, string(types.UserRead), legacyOrganizations[0].Role)
	require.Len(t, recorder.queries, 1)
	require.NotContains(t, recorder.queries[0], "organization_units")
	require.NotContains(t, recorder.queries[0], "hierarchy_member")

	// A descendant membership alone must not match a legacy organization.
	legacyOrganizations, err = legacyStore.GetUserRootOrganizations(ctx, users[1].ID)
	require.NoError(t, err)
	require.Empty(t, legacyOrganizations)
}

// TestOrganizationStore_IsLastOrganizationAdmin verifies every organization is evaluated independently.
func TestOrganizationStore_IsLastOrganizationAdmin(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.Background()

	legacyStore := database.NewOrgStoreWithJobClients(false, &testRepositoryDeletionJobClient{db: db}, nil, fixtureOptions.jobs(database.GetDB()))
	hierarchyStore := database.NewOrgStoreWithJobClients(true, nil, nil, fixtureOptions.jobs(database.GetDB()))
	organizations := map[string]*database.Organization{}
	createOrganization := func(store database.OrgStore, name string) {
		organization := &database.Organization{Name: name, Nickname: name, UUID: fixtureUUID()}
		require.NoError(t, store.Create(ctx, organization, &database.Namespace{Path: name}))
		organizations[name] = organization
	}
	createOrganization(legacyStore, "last-admin-kng")
	createOrganization(hierarchyStore, "last-admin-dep")
	// Keep one hierarchy root because the schema allows only one active hierarchical root.
	createOrganization(legacyStore, "last-admin-qa")
	createOrganization(legacyStore, "last-admin-ci")

	users := map[string]*database.User{}
	for _, username := range []string{"last-admin-test", "last-admin-backup-one", "last-admin-backup-two"} {
		user := &database.User{Username: username, UUID: fixtureUUID().String(), Password: "test-password"}
		require.NoError(t, db.Core.NewInsert().Model(user).Scan(ctx, user))
		users[username] = user
	}
	addMember := func(organizationName, username string, role types.UserRole) {
		member := &database.Member{
			OrganizationID: organizations[organizationName].ID,
			UserID:         users[username].ID,
			Role:           string(role),
		}
		require.NoError(t, db.Core.NewInsert().Model(member).Scan(ctx, member))
	}

	addMember("last-admin-kng", "last-admin-test", types.UserAdmin)
	addMember("last-admin-kng", "last-admin-backup-one", types.UserAdmin)
	addMember("last-admin-kng", "last-admin-backup-two", types.UserAdmin)
	addMember("last-admin-dep", "last-admin-test", types.UserAdmin)
	addMember("last-admin-dep", "last-admin-backup-one", types.UserAdmin)
	addMember("last-admin-qa", "last-admin-test", types.UserWrite)
	addMember("last-admin-ci", "last-admin-test", types.UserAdmin)

	isLastAdmin, err := legacyStore.IsLastOrganizationAdmin(ctx, "last-admin-test")
	require.NoError(t, err)
	require.True(t, isLastAdmin)

	isLastAdmin, err = hierarchyStore.IsLastOrganizationAdmin(ctx, "last-admin-test")
	require.NoError(t, err)
	require.True(t, isLastAdmin)

	addMember("last-admin-ci", "last-admin-backup-two", types.UserAdmin)
	isLastAdmin, err = hierarchyStore.IsLastOrganizationAdmin(ctx, "last-admin-test")
	require.NoError(t, err)
	require.False(t, isLastAdmin)
}

// TestOrganizationStore_CreateWithRelations checks business outcomes with transaction-bound mock dependencies.
func TestOrganizationStore_CreateWithRelations(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.Background()

	userStore := database.NewUserStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	require.NoError(t, userStore.Create(ctx, &database.User{
		GitID:    90001,
		UUID:     fixtureUUID().String(),
		Username: "atomic-owner",
		Password: "test-password",
	}, &database.Namespace{Path: "atomic-owner"}))
	owner, err := userStore.FindByUsername(ctx, "atomic-owner")
	require.NoError(t, err)

	store := database.NewOrgStoreWithJobClients(false, &testRepositoryDeletionJobClient{db: db}, nil, fixtureOptions.jobs(database.GetDB()))

	org := &database.Organization{
		Name:     "atomic-org",
		Nickname: "Atomic Org",
		UUID:     fixtureUUID(),
		UserID:   owner.ID,
	}
	require.NoError(t, store.CreateWithRelations(ctx, org, &database.Namespace{Path: org.Name}, []int64{201, 202}))

	storedOrg, err := store.FindByPath(ctx, org.Name)
	require.NoError(t, err)
	require.Equal(t, org.ID, storedOrg.ID)

	member, err := database.NewMemberStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db)).Find(ctx, org.ID, owner.ID)
	require.NoError(t, err)
	require.Equal(t, string(types.UserAdmin), member.Role)

	var tagCount int
	tagCount, err = db.Core.NewSelect().
		Model((*database.OrganizationTag)(nil)).
		Where("organization_tag.organization_id = ?", org.ID).
		Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, tagCount)
}

// TestOrganizationStore_CreatePropagatesRelationFailure checks business decisions and ordered SQL calls with mocks.
func TestOrganizationStore_CreatePropagatesRelationFailure(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	db := newFixtureStoreDB(t, sqlFixturesOrganization)
	setOrgStoreTestDB(t, db)
	ctx := context.Background()

	userStore := database.NewUserStoreWithDBAndJobClients(db, nil, &sqlFixtureTupleJobs{DB: db.BunDB})
	require.NoError(t, userStore.Create(ctx, &database.User{
		GitID:    90002,
		UUID:     fixtureUUID().String(),
		Username: "rollback-owner",
		Password: "test-password",
	}, &database.Namespace{Path: "rollback-owner"}))
	owner, err := userStore.FindByUsername(ctx, "rollback-owner")
	require.NoError(t, err)

	store := database.NewOrgStoreWithJobClients(false, &testRepositoryDeletionJobClient{db: db}, nil, &sqlFixtureTupleJobs{DB: db.BunDB})

	org := &database.Organization{
		Name:     "rollback-org",
		Nickname: "Rollback Org",
		UUID:     fixtureUUID(),
		UserID:   owner.ID,
	}
	err = store.CreateWithRelations(ctx, org, &database.Namespace{Path: org.Name}, []int64{301, 301})
	require.ErrorContains(t, err, "organization_tags_organization_id_tag_id_key")
}

// TestOrganizationStore_EnsureOrganizationNamespace covers legacy organizations
// that lost their namespace row and must be repaired before repository writes.
func TestOrganizationStore_EnsureOrganizationNamespace(t *testing.T) {
	sqlFixturesOrganization.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := tests.InitSQLMockDB(t, sqlFixturesOrganization)
		setOrgStoreTestDB(t, db)
		ctx := context.Background()
		store := database.NewOrgStoreWithJobClients(false, nil, nil, testutil.SQLMockTupleJobs{DB: db.BunDB})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "missing organization returns no rows", Run: func() {
			_, err := store.EnsureOrganizationNamespace(ctx, "ensure-missing-org")
			require.ErrorIs(t, err, sql.ErrNoRows)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "creates missing namespace for active organization", Run: func() {
			org := &database.Organization{Name: "ensure-legacy-org", Nickname: "Ensure Legacy", UUID: uuid.New()}
			_, err := db.Core.NewInsert().Model(org).Exec(ctx)
			require.NoError(t, err)

			namespace, err := store.EnsureOrganizationNamespace(ctx, "Ensure-Legacy-Org")
			require.NoError(t, err)
			require.Equal(t, org.Name, namespace.Path)
			require.Equal(t, database.OrgNamespace, namespace.NamespaceType)
			require.Equal(t, org.UUID.String(), namespace.UUID)
			require.True(t, namespace.DeletedAt.IsZero())

			stored, err := store.FindByPath(ctx, org.Name)
			require.NoError(t, err)
			require.Equal(t, namespace.ID, stored.NamespaceID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "case variants require an exact or unique organization", Run: func() {
			first := &database.Organization{Name: "ensure-variant", UUID: uuid.New()}
			second := &database.Organization{Name: "Ensure-Variant", UUID: uuid.New()}
			for _, org := range []*database.Organization{first, second} {
				_, err := db.Core.NewInsert().Model(org).Exec(ctx)
				require.NoError(t, err)
			}
			_, err := store.EnsureOrganizationNamespace(ctx, "ENSURE-VARIANT")
			require.ErrorContains(t, err, "ambiguous")
			ns, err := store.EnsureOrganizationNamespace(ctx, second.Name)
			require.NoError(t, err)
			require.Equal(t, second.UUID.String(), ns.UUID)
			var unchanged database.Organization
			require.NoError(t, db.Core.NewSelect().Model(&unchanged).Where("id = ?", first.ID).Scan(ctx))
			require.Zero(t, unchanged.NamespaceID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "revives soft-deleted namespace", Run: func() {
			org := &database.Organization{Name: "ensure-deleted-org", Nickname: "Ensure Deleted", UUID: uuid.New()}
			_, err := db.Core.NewInsert().Model(org).Exec(ctx)
			require.NoError(t, err)
			historical := &database.Namespace{Path: org.Name, UUID: uuid.NewString(), NamespaceType: database.OrgNamespace, DeletedAt: time.Now()}
			_, err = db.Core.NewInsert().Model(historical).Exec(ctx)
			require.NoError(t, err)
			_, err = store.EnsureOrganizationNamespace(ctx, org.Name)
			require.ErrorContains(t, err, "no namespace identity matches")
			unchanged, err := store.FindByPath(ctx, org.Name)
			require.NoError(t, err)
			require.Zero(t, unchanged.NamespaceID)
			namespace := &database.Namespace{Path: org.Name, UUID: org.UUID.String(), NamespaceType: database.OrgNamespace}
			_, err = db.Core.NewInsert().Model(namespace).Exec(ctx)
			require.NoError(t, err)
			_, err = db.Core.NewUpdate().Model((*database.Namespace)(nil)).
				Set("deleted_at = CURRENT_TIMESTAMP").Where("id = ?", namespace.ID).Exec(ctx)
			require.NoError(t, err)
			_, err = db.Core.NewUpdate().Model((*database.Organization)(nil)).
				Set("namespace_id = ?", namespace.ID).Where("id = ?", org.ID).Exec(ctx)
			require.NoError(t, err)

			repaired, err := store.EnsureOrganizationNamespace(ctx, org.Name)
			require.NoError(t, err)
			require.Equal(t, namespace.ID, repaired.ID)
			require.True(t, repaired.DeletedAt.IsZero())
			visible, err := database.NewNamespaceStoreWithDB(db).FindByPath(ctx, org.Name)
			require.NoError(t, err)
			require.Equal(t, namespace.ID, visible.ID)
			require.Equal(t, org.UUID.String(), visible.UUID)
			require.Equal(t, database.OrgNamespace, repaired.NamespaceType)

			stored, err := store.FindByPath(ctx, org.Name)
			require.NoError(t, err)
			require.Equal(t, namespace.ID, stored.NamespaceID)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "returns existing active namespace", Run: func() {
			org := &database.Organization{Name: "ensure-active-org", Nickname: "Ensure Active", UUID: uuid.New()}
			_, err := db.Core.NewInsert().Model(org).Exec(ctx)
			require.NoError(t, err)
			namespace := &database.Namespace{Path: org.Name, UUID: org.UUID.String(), NamespaceType: database.OrgNamespace}
			_, err = db.Core.NewInsert().Model(namespace).Exec(ctx)
			require.NoError(t, err)

			existing, err := store.EnsureOrganizationNamespace(ctx, org.Name)
			require.NoError(t, err)
			require.Equal(t, namespace.ID, existing.ID)
			require.True(t, existing.DeletedAt.IsZero())
		}})
		return fixtureCases
	})
}

// TestOrganization_CreateWithForceDelete checks business outcomes with transaction-bound mock dependencies.
func TestOrganization_CreateWithForceDelete(t *testing.T) {
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.TODO()

	nsStore := database.NewNamespaceStoreWithDB(db)
	orgStore := database.NewOrgStore(false, &testRepositoryDeletionJobClient{db: db})
	err := orgStore.Create(ctx, &database.Organization{
		Name:     "o1",
		Nickname: "o1_nickname",
	}, &database.Namespace{Path: "o1", DeletedAt: time.Now()})
	require.Nil(t, err)

	_, err = orgStore.Delete(ctx, "o1")
	require.Nil(t, err)

	orgs, total, err := orgStore.Search(ctx, "o1", 10, 1, "", "", "")
	require.Nil(t, err)
	require.Equal(t, 0, total)
	require.Empty(t, orgs)

	_, err = nsStore.FindByPath(ctx, "o1")
	require.Equal(t, true, errors.Is(err, sql.ErrNoRows))
}

// TestOrganization_DeleteLocksAssociatedTombstoneWhenPathWasRecreated preserves a newer namespace identity during deletion.
func TestOrganization_DeleteLocksAssociatedTombstoneWhenPathWasRecreated(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.Background()
	orgStore := database.NewOrgStoreWithJobClients(false, &testRepositoryDeletionJobClient{db: db}, nil, fixtureOptions.jobs(db))
	org := &database.Organization{Name: "recreated-delete", Nickname: "recreated-delete", UUID: fixtureUUID()}
	associated := &database.Namespace{Path: org.Name, UUID: fixtureUUID().String(), DeletedAt: time.Now()}
	require.NoError(t, orgStore.Create(ctx, org, associated))
	recreated := &database.Namespace{Path: org.Name, UUID: fixtureUUID().String()}
	_, err := db.Core.NewInsert().Model(recreated).Exec(ctx)
	require.NoError(t, err)

	_, err = orgStore.Delete(ctx, org.Name)
	require.NoError(t, err)

	var retained database.Namespace
	require.NoError(t, db.Core.NewSelect().Model(&retained).Where("id = ?", recreated.ID).Scan(ctx))
	require.Equal(t, recreated.UUID, retained.UUID)
	var tombstone database.Namespace
	require.NoError(t, db.Core.NewSelect().Model(&tombstone).WhereAllWithDeleted().Where("id = ?", associated.ID).Scan(ctx))
	require.False(t, tombstone.DeletedAt.IsZero())
}

// TestOrganizationStore_GetOrgByUserIDs checks business outcomes with transaction-bound mock dependencies.
func TestOrganizationStore_GetOrgByUserIDs(t *testing.T) {
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.TODO()
	store := database.NewOrgStore(false, &testRepositoryDeletionJobClient{db: db})

	// Create organizations with explicit UUID values
	err := store.Create(ctx, &database.Organization{
		Name:     "org1",
		Nickname: "org1_nickname",
		UUID:     phase4UUID(),
	}, &database.Namespace{Path: "org1"})
	require.Nil(t, err)
	err = store.Create(ctx, &database.Organization{
		Name:     "org2",
		Nickname: "org2_nickname",
		UUID:     phase4UUID(),
	}, &database.Namespace{Path: "org2"})
	require.Nil(t, err)

	// Get org IDs
	org1 := &database.Organization{}
	err = db.Core.NewSelect().Model(org1).Where("path = ?", "org1").Scan(ctx)
	require.Nil(t, err)
	org2 := &database.Organization{}
	err = db.Core.NewSelect().Model(org2).Where("path = ?", "org2").Scan(ctx)
	require.Nil(t, err)

	// Add members
	userIDs := []int64{101, 102}
	for _, uid := range userIDs {
		member := &database.Member{
			OrganizationID: org1.ID,
			UserID:         uid,
			Role:           string(types.UserRead),
		}
		err = db.Core.NewInsert().Model(member).Scan(ctx, member)
		require.Nil(t, err)
	}
	// org2 only has one member
	member := &database.Member{
		OrganizationID: org2.ID,
		UserID:         101,
		Role:           string(types.UserRead),
	}
	err = db.Core.NewInsert().Model(member).Scan(ctx, member)
	require.Nil(t, err)

	// Should return org1 for both userIDs
	orgs, err := store.GetSharedOrgIDs(ctx, userIDs)
	require.Nil(t, err)
	require.Equal(t, 1, len(orgs))

	// Should return org2 for userID 101 only
	orgs, err = store.GetSharedOrgIDs(ctx, []int64{101})
	require.Nil(t, err)
	require.Len(t, orgs, 2)
	var foundOrg2 bool
	for _, o := range orgs {
		if o == org2.ID {
			foundOrg2 = true
		}
	}
	require.True(t, foundOrg2)

	// Should return empty for userID not in any org
	orgs, err = store.GetSharedOrgIDs(ctx, []int64{999})
	require.Nil(t, err)
	require.Empty(t, orgs)

	// Should return empty for empty input
	orgs, err = store.GetSharedOrgIDs(ctx, []int64{})
	require.Nil(t, err)
	require.Empty(t, orgs)
}

// TestOrganizationStore_GetSharedOrgIDsQueryError verifies database failures are not treated as an empty result.
func TestOrganizationStore_GetSharedOrgIDsQueryError(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	bunDB := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() { _ = bunDB.Close() })
	setOrgStoreTestDB(t, &database.DB{Operator: database.Operator{Core: bunDB}, BunDB: bunDB})
	store := database.NewOrgStore(false, nil)
	queryErr := errors.New("organization query failed")
	mock.ExpectQuery(`SELECT .* FROM "organizations"`).WillReturnError(queryErr)

	orgIDs, err := store.GetSharedOrgIDs(context.Background(), []int64{101, 102})

	require.ErrorIs(t, err, errorx.ErrDatabaseFailure)
	require.ErrorIs(t, err, queryErr)
	require.Nil(t, orgIDs)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestOrganizationStore_GetOrganizationTagsQueryError verifies tag query failures retain their cause.
func TestOrganizationStore_GetOrganizationTagsQueryError(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	bunDB := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() { _ = bunDB.Close() })
	setOrgStoreTestDB(t, &database.DB{Operator: database.Operator{Core: bunDB}, BunDB: bunDB})
	store := database.NewOrgStore(false, nil)
	queryErr := errors.New("organization tag query failed")
	mock.ExpectQuery(`SELECT .* FROM "tags"`).WillReturnError(queryErr)

	tags, err := store.GetOrganizationTags(context.Background(), 1)

	require.ErrorIs(t, err, errorx.ErrDatabaseFailure)
	require.ErrorIs(t, err, queryErr)
	require.Nil(t, tags)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestOrganizationStore_FindByUUID checks business outcomes with transaction-bound mock dependencies.
func TestOrganizationStore_FindByUUID(t *testing.T) {
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.TODO()

	store := database.NewOrgStore(false, &testRepositoryDeletionJobClient{db: db})

	// Test case 1: Find an existing organization by UUID
	testUUID := phase4UUID()
	err := store.Create(ctx, &database.Organization{
		Name:     "test_org",
		Nickname: "test_org_nickname",
		UUID:     testUUID,
	}, &database.Namespace{Path: "test_org"})
	require.Nil(t, err)

	// Find the organization by UUID
	org, err := store.FindByUUID(ctx, testUUID.String())
	require.Nil(t, err)
	require.NotNil(t, org)
	require.Equal(t, "test_org", org.Name)
	require.Equal(t, testUUID, org.UUID)

	// Test case 2: Find non-existent organization by UUID
	nonExistentUUID := phase4UUID()
	org, err = store.FindByUUID(ctx, nonExistentUUID.String())
	require.Nil(t, err)
	require.Nil(t, org)

	// Test case 3: Find organization with invalid UUID format
	// Database returns error for invalid UUID format
	org, err = store.FindByUUID(ctx, "invalid-uuid-format")
	require.NotNil(t, err)
	require.Nil(t, org)
}

// TestOrganizationStore_SearchOrder checks business outcomes with transaction-bound mock dependencies.
func TestOrganizationStore_SearchOrder(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.TODO()

	store := database.NewOrgStoreWithJobClients(false, &testRepositoryDeletionJobClient{db: db}, nil, fixtureOptions.jobs(database.GetDB()))
	orgsToCreate := []database.Organization{
		{
			Name:     "sss",
			Nickname: "zzz org",
			UUID:     fixtureUUID(),
		},
		{
			Name:     "sss-team",
			Nickname: "alpha org",
			UUID:     fixtureUUID(),
		},
		{
			Name:     "team-01",
			Nickname: "sss",
			UUID:     fixtureUUID(),
		},
		{
			Name:     "team-02",
			Nickname: "sss group",
			UUID:     fixtureUUID(),
		},
		{
			Name:     "team-03",
			Nickname: "group sss",
			UUID:     fixtureUUID(),
		},
	}

	for _, org := range orgsToCreate {
		err := store.Create(ctx, &org, &database.Namespace{Path: org.Name})
		require.Nil(t, err)
	}

	orgs, total, err := store.Search(ctx, "sss", 10, 1, "", "", "")
	require.Nil(t, err)
	require.Equal(t, 5, total)

	gotNames := make([]string, 0, len(orgs))
	for _, org := range orgs {
		gotNames = append(gotNames, org.Name)
	}

	require.Equal(t, []string{"sss", "sss-team", "team-01", "team-02", "team-03"}, gotNames)
}

// TestOrganizationStore_SearchFiltersByModeAndActiveState verifies that the public organization search
// only returns active root organizations from the store's configured organization mode.
func TestOrganizationStore_SearchFiltersByModeAndActiveState(t *testing.T) {
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.TODO()

	legacyStore := database.NewOrgStore(false, nil)
	hierarchyStore := database.NewOrgStore(true, nil)
	require.NoError(t, legacyStore.Create(ctx, &database.Organization{
		Name: "legacy-search", Nickname: "legacy-search", UUID: phase4UUID(),
	}, &database.Namespace{Path: "legacy-search"}))
	require.NoError(t, hierarchyStore.Create(ctx, &database.Organization{
		Name: "hierarchy-search", Nickname: "hierarchy-search", UUID: phase4UUID(),
	}, &database.Namespace{Path: "hierarchy-search"}))

	legacyOrgs, legacyTotal, err := legacyStore.Search(ctx, "", 10, 1, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 1, legacyTotal)
	require.Equal(t, "legacy-search", legacyOrgs[0].Name)

	hierarchyOrgs, hierarchyTotal, err := hierarchyStore.Search(ctx, "", 10, 1, "", "", "")
	require.NoError(t, err)
	require.Equal(t, 1, hierarchyTotal)
	require.Equal(t, "hierarchy-search", hierarchyOrgs[0].Name)

	_, err = db.Core.NewUpdate().Model((*database.Organization)(nil)).
		Set("deleted_at = CURRENT_TIMESTAMP").
		Where("path = ?", "legacy-search").Exec(ctx)
	require.NoError(t, err)

	legacyOrgs, legacyTotal, err = legacyStore.Search(ctx, "", 10, 1, "", "", "")
	require.NoError(t, err)
	require.Empty(t, legacyOrgs)
	require.Zero(t, legacyTotal)
}

// TestOrganizationStore_Tags checks business outcomes with transaction-bound mock dependencies.
func TestOrganizationStore_Tags(t *testing.T) {
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.TODO()

	store := database.NewOrgStore(false, &testRepositoryDeletionJobClient{db: db})

	// Create an organization
	err := store.Create(ctx, &database.Organization{
		Name:     "tag_org",
		Nickname: "tag_org_nickname",
		UUID:     phase4UUID(),
	}, &database.Namespace{Path: "tag_org"})
	require.Nil(t, err)

	org := &database.Organization{}
	err = db.Core.NewSelect().Model(org).Where("path = ?", "tag_org").Scan(ctx)
	require.Nil(t, err)

	// Use existing seeded industry tags
	var tagInternet database.Tag
	err = db.Core.NewSelect().Model(&tagInternet).
		Where("name = ? AND category = ? AND scope = ?", "internet", "industry", "organization").
		Scan(ctx)
	require.Nil(t, err)

	var tagFinance database.Tag
	err = db.Core.NewSelect().Model(&tagFinance).
		Where("name = ? AND category = ? AND scope = ?", "finance", "industry", "organization").
		Scan(ctx)
	require.Nil(t, err)

	// Set organization tags
	err = store.SetOrganizationTags(ctx, org.ID, []int64{tagInternet.ID, tagFinance.ID})
	require.Nil(t, err)

	// Get organization tags
	tags, err := store.GetOrganizationTags(ctx, org.ID)
	require.Nil(t, err)
	require.Len(t, tags, 2)
	require.Equal(t, "internet", tags[0].Name)
	require.Equal(t, "finance", tags[1].Name)

	// Replace tags (set new tags, old ones removed)
	var tagHealthcare database.Tag
	err = db.Core.NewSelect().Model(&tagHealthcare).
		Where("name = ? AND category = ? AND scope = ?", "healthcare", "industry", "organization").
		Scan(ctx)
	require.Nil(t, err)

	err = store.SetOrganizationTags(ctx, org.ID, []int64{tagHealthcare.ID})
	require.Nil(t, err)

	tags, err = store.GetOrganizationTags(ctx, org.ID)
	require.Nil(t, err)
	require.Len(t, tags, 1)
	require.Equal(t, "healthcare", tags[0].Name)

	// Remove all tags
	err = store.SetOrganizationTags(ctx, org.ID, []int64{})
	require.Nil(t, err)

	tags, err = store.GetOrganizationTags(ctx, org.ID)
	require.Nil(t, err)
	require.Len(t, tags, 0)
}

// TestOrganizationStore_SearchOrderCaseInsensitive checks business outcomes with transaction-bound mock dependencies.
func TestOrganizationStore_SearchOrderCaseInsensitive(t *testing.T) {
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.TODO()

	store := database.NewOrgStore(false, &testRepositoryDeletionJobClient{db: db})
	err := store.Create(ctx, &database.Organization{
		Name:     "SSS-Exact",
		Nickname: "display",
		UUID:     phase4UUID(),
	}, &database.Namespace{Path: "SSS-Exact"})
	require.Nil(t, err)
	err = store.Create(ctx, &database.Organization{
		Name:     "other",
		Nickname: "sss",
		UUID:     phase4UUID(),
	}, &database.Namespace{Path: "other"})
	require.Nil(t, err)

	orgs, total, err := store.Search(ctx, "sss-exact", 10, 1, "", "", "")
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Len(t, orgs, 1)
	require.Equal(t, "SSS-Exact", orgs[0].Name)

	orgs, total, err = store.Search(ctx, "SSS", 10, 1, "", "", "")
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.True(t, slices.Equal([]string{"SSS-Exact", "other"}, []string{orgs[0].Name, orgs[1].Name}))
}

// TestOrganizationStore_SearchUserBelongOrgs verifies direct membership filters and shared Store behavior.
func TestOrganizationStore_SearchUserBelongOrgs(t *testing.T) {
	sqlFixturesOrganization.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
		fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
		db := newFixtureStoreDB(t, sqlFixturesOrganization)

		setOrgStoreTestDB(t, db)
		ctx := context.TODO()
		store := database.NewOrgStoreWithJobClients(false, &testRepositoryDeletionJobClient{db: db}, nil, fixtureOptions.jobs(database.GetDB()))

		// Create users
		user1 := &database.User{Username: "belong_user1", UUID: fixtureUUID().String()}
		err := db.Core.NewInsert().Model(user1).Scan(ctx, user1)
		require.Nil(t, err)
		user2 := &database.User{Username: "belong_user2", UUID: fixtureUUID().String()}
		err = db.Core.NewInsert().Model(user2).Scan(ctx, user2)
		require.Nil(t, err)

		// Create orgs
		err = store.Create(ctx, &database.Organization{Name: "belong_org1", Nickname: "Belong Org 1", UUID: fixtureUUID()}, &database.Namespace{Path: "belong_org1"})
		require.Nil(t, err)
		err = store.Create(ctx, &database.Organization{Name: "belong_org2", Nickname: "Belong Org 2", UUID: fixtureUUID(), OrgType: "school"}, &database.Namespace{Path: "belong_org2"})
		require.Nil(t, err)
		err = store.Create(ctx, &database.Organization{Name: "belong_org3", Nickname: "Belong Org 3", UUID: fixtureUUID(), UserID: user1.ID}, &database.Namespace{Path: "belong_org3"})
		require.Nil(t, err)

		org1 := &database.Organization{}
		err = db.Core.NewSelect().Model(org1).Where("path = ?", "belong_org1").Scan(ctx)
		require.Nil(t, err)
		org2 := &database.Organization{}
		err = db.Core.NewSelect().Model(org2).Where("path = ?", "belong_org2").Scan(ctx)
		require.Nil(t, err)
		org3 := &database.Organization{}
		err = db.Core.NewSelect().Model(org3).Where("path = ?", "belong_org3").Scan(ctx)
		require.Nil(t, err)

		// user1 is admin of org1, write of org2, not member of org3
		members := []database.Member{
			{OrganizationID: org1.ID, UserID: user1.ID, Role: string(types.UserAdmin)},
			{OrganizationID: org2.ID, UserID: user1.ID, Role: string(types.UserWrite)},
			{OrganizationID: org1.ID, UserID: user2.ID, Role: string(types.UserRead)},
		}
		for i := range members {
			err = db.Core.NewInsert().Model(&members[i]).Scan(ctx, &members[i])
			require.Nil(t, err)
		}

		// user1: all member orgs
		orgs, total, err := store.SearchUserBelongOrgs(ctx, user1.ID, "", 10, 1, "", "", "", "")
		require.Nil(t, err)
		require.Equal(t, 2, total)
		names := make(map[string]bool, len(orgs))
		for _, o := range orgs {
			names[o.Name] = true
		}
		require.True(t, names["belong_org1"])
		require.True(t, names["belong_org2"])

		// user1: admin role only
		orgs, total, err = store.SearchUserBelongOrgs(ctx, user1.ID, "", 10, 1, "", "", string(types.UserAdmin), "")
		require.Nil(t, err)
		require.Equal(t, 1, total)
		require.Equal(t, "belong_org1", orgs[0].Name)

		// user1: write role only
		orgs, total, err = store.SearchUserBelongOrgs(ctx, user1.ID, "", 10, 1, "", "", string(types.UserWrite), "")
		require.Nil(t, err)
		require.Equal(t, 1, total)
		require.Equal(t, "belong_org2", orgs[0].Name)

		// user2: all member orgs (only read on org1)
		orgs, total, err = store.SearchUserBelongOrgs(ctx, user2.ID, "", 10, 1, "", "", "", "")
		require.Nil(t, err)
		require.Equal(t, 1, total)
		require.Equal(t, "belong_org1", orgs[0].Name)

		// user2: admin role — none
		orgs, total, err = store.SearchUserBelongOrgs(ctx, user2.ID, "", 10, 1, "", "", string(types.UserAdmin), "")
		require.Nil(t, err)
		require.Equal(t, 0, total)
		require.Empty(t, orgs)

		// Filter by org type
		orgs, total, err = store.SearchUserBelongOrgs(ctx, user1.ID, "", 10, 1, "school", "", "", "")
		require.Nil(t, err)
		require.Equal(t, 1, total)
		require.Equal(t, "belong_org2", orgs[0].Name)

		// Filter by search
		orgs, total, err = store.SearchUserBelongOrgs(ctx, user1.ID, "org1", 10, 1, "", "", "", "")
		require.Nil(t, err)
		require.Equal(t, 1, total)
		require.Equal(t, "belong_org1", orgs[0].Name)

		// Both Store constructors must preserve roles, owner compatibility, and pagination.
		stores := map[string]database.OrgStore{
			"legacy":    store,
			"hierarchy": database.NewOrgStoreWithJobClients(true, nil, nil, fixtureOptions.jobs(database.GetDB())),
		}
		for _, name := range []string{"legacy", "hierarchy"} {
			candidate := stores[name]
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: name, Run: func() {
				organizations, count, err := candidate.SearchUserBelongOrgs(ctx, user1.ID, "", 10, 1, "", "", "owner", "")
				require.NoError(t, err)
				if name == "hierarchy" {
					require.Zero(t, count)
					require.Empty(t, organizations)
					return
				}
				require.Equal(t, 1, count)
				require.Len(t, organizations, 1)
				require.Equal(t, org1.ID, organizations[0].ID)
				require.Equal(t, string(types.UserAdmin), organizations[0].Role)

				organizations, count, err = candidate.SearchUserBelongOrgs(ctx, user1.ID, "", 1, 2, "", "", "", "")
				require.NoError(t, err)
				require.Equal(t, 2, count)
				require.Len(t, organizations, 1)
				require.Equal(t, org2.ID, organizations[0].ID)
				require.Equal(t, string(types.UserWrite), organizations[0].Role)

				organizations, count, err = candidate.SearchUserBelongOrgs(ctx, user2.ID, "", 10, 1, "", "", "owner", "")
				require.NoError(t, err)
				require.Zero(t, count)
				require.NotNil(t, organizations)
				require.Empty(t, organizations)
			}})
		}
		for i := range fixtureCases {
			run := fixtureCases[i].Run
			fixtureCases[i].Run = func() {
				run()

				// Removed memberships must not appear in either the result or its total count.
				require.NoError(t, database.NewMemberStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db)).Delete(ctx, org2.ID, user1.ID))
				for _, name := range []string{"legacy", "hierarchy"} {
					candidate := stores[name]
					organizations, count, err := candidate.SearchUserBelongOrgs(ctx, user1.ID, "", 10, 1, "", "", "", "")
					require.NoError(t, err)
					if candidate == stores["hierarchy"] {
						require.Zero(t, count)
						require.Empty(t, organizations)
						continue
					}
					require.Equal(t, 1, count)
					require.Len(t, organizations, 1)
					require.Equal(t, org1.ID, organizations[0].ID)
				}

			}
		}

		return fixtureCases
	})
}

// TestOrganizationStore_GetOrganizationTagsByOrgIDs checks business outcomes with transaction-bound mock dependencies.
func TestOrganizationStore_GetOrganizationTagsByOrgIDs(t *testing.T) {
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.TODO()
	store := database.NewOrgStore(false, &testRepositoryDeletionJobClient{db: db})

	// Create two orgs
	err := store.Create(ctx, &database.Organization{Name: "tag_batch_org1", Nickname: "Batch 1", UUID: phase4UUID()}, &database.Namespace{Path: "tag_batch_org1"})
	require.Nil(t, err)
	err = store.Create(ctx, &database.Organization{Name: "tag_batch_org2", Nickname: "Batch 2", UUID: phase4UUID()}, &database.Namespace{Path: "tag_batch_org2"})
	require.Nil(t, err)
	err = store.Create(ctx, &database.Organization{Name: "tag_batch_org3", Nickname: "Batch 3", UUID: phase4UUID()}, &database.Namespace{Path: "tag_batch_org3"})
	require.Nil(t, err)

	org1 := &database.Organization{}
	err = db.Core.NewSelect().Model(org1).Where("path = ?", "tag_batch_org1").Scan(ctx)
	require.Nil(t, err)
	org2 := &database.Organization{}
	err = db.Core.NewSelect().Model(org2).Where("path = ?", "tag_batch_org2").Scan(ctx)
	require.Nil(t, err)

	// Look up seeded industry tags
	var tagInternet, tagFinance database.Tag
	err = db.Core.NewSelect().Model(&tagInternet).Where("name = ? AND category = ? AND scope = ?", "internet", "industry", "organization").Scan(ctx)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(&tagFinance).Where("name = ? AND category = ? AND scope = ?", "finance", "industry", "organization").Scan(ctx)
	require.Nil(t, err)

	// Assign tags to orgs (org1 gets both, org2 gets only finance)
	err = store.SetOrganizationTags(ctx, org1.ID, []int64{tagInternet.ID, tagFinance.ID})
	require.Nil(t, err)
	err = store.SetOrganizationTags(ctx, org2.ID, []int64{tagFinance.ID})
	require.Nil(t, err)

	// Batch load tags for all three org IDs
	tagMap, err := store.GetOrganizationTagsByOrgIDs(ctx, []int64{org1.ID, org2.ID, org1.ID + 999})
	require.Nil(t, err)
	require.Len(t, tagMap, 2) // only org1 and org2 have tags
	require.Len(t, tagMap[org1.ID], 2)
	require.Len(t, tagMap[org2.ID], 1)
	require.Equal(t, "finance", tagMap[org2.ID][0].Name)

	// Empty input
	tagMap, err = store.GetOrganizationTagsByOrgIDs(ctx, []int64{})
	require.Nil(t, err)
	require.Empty(t, tagMap)
}

// TestOrganizationStore_Delete_CleansUpTags checks business outcomes with transaction-bound mock dependencies.
func TestOrganizationStore_Delete_CleansUpTags(t *testing.T) {
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.TODO()
	store := database.NewOrgStore(false, &testRepositoryDeletionJobClient{db: db})

	err := store.Create(ctx, &database.Organization{Name: "del_org", Nickname: "Del Org", UUID: phase4UUID()}, &database.Namespace{Path: "del_org"})
	require.Nil(t, err)

	org := &database.Organization{}
	err = db.Core.NewSelect().Model(org).Where("path = ?", "del_org").Scan(ctx)
	require.Nil(t, err)

	// Assign tags
	var tagInternet database.Tag
	err = db.Core.NewSelect().Model(&tagInternet).Where("name = ? AND category = ? AND scope = ?", "internet", "industry", "organization").Scan(ctx)
	require.Nil(t, err)
	err = store.SetOrganizationTags(ctx, org.ID, []int64{tagInternet.ID})
	require.Nil(t, err)

	// Verify tags exist
	tags, err := store.GetOrganizationTags(ctx, org.ID)
	require.Nil(t, err)
	require.Len(t, tags, 1)

	// Delete the organization
	_, err = store.Delete(ctx, "del_org")
	require.Nil(t, err)

	// Verify org is gone
	exist, err := store.Exists(ctx, "del_org")
	require.Nil(t, err)
	require.False(t, exist)

	// Verify organization_tags rows are cleaned up (re-create org with same path, check no stale tags)
	err = store.Create(ctx, &database.Organization{Name: "del_org", Nickname: "Del Org 2", UUID: phase4UUID()}, &database.Namespace{Path: "del_org"})
	require.Nil(t, err)
	org2 := &database.Organization{}
	err = db.Core.NewSelect().Model(org2).Where("path = ?", "del_org").Scan(ctx)
	require.Nil(t, err)

	tags, err = store.GetOrganizationTags(ctx, org2.ID)
	require.Nil(t, err)
	require.Len(t, tags, 0)
}

// TestOrgStore_DeleteOwnedRepositories limits repository cleanup to the deleted organization.
func TestOrgStore_DeleteOwnedRepositories(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.Background()
	jobClient := &testRepositoryDeletionJobClient{db: db}
	store := database.NewOrgStoreWithJobClients(false, jobClient, nil, fixtureOptions.jobs(db))
	repoStore := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))

	for _, path := range []string{"delete-repos", "delete-repos-similar"} {
		err := store.Create(ctx, &database.Organization{Name: path, Nickname: path, UUID: fixtureUUID()}, &database.Namespace{Path: path})
		require.NoError(t, err)
	}

	modelRepo, err := repoStore.CreateRepo(ctx, database.Repository{
		Name: "model", Path: "delete-repos/model", GitPath: "models_delete-repos/model", RepositoryType: types.ModelRepo,
	})
	require.NoError(t, err)
	_, err = database.NewModelStoreWithDB(db).Create(ctx, database.Model{RepositoryID: modelRepo.ID})
	require.NoError(t, err)
	datasetRepo, err := repoStore.CreateRepo(ctx, database.Repository{
		Name: "dataset", Path: "delete-repos/dataset", GitPath: "datasets_delete-repos/dataset", RepositoryType: types.DatasetRepo,
	})
	require.NoError(t, err)
	_, err = database.NewDatasetStoreWithDB(db).Create(ctx, database.Dataset{RepositoryID: datasetRepo.ID})
	require.NoError(t, err)
	unrelatedRepo, err := repoStore.CreateRepo(ctx, database.Repository{
		Name: "keep", Path: "delete-repos-similar/keep", GitPath: "codes_delete-repos-similar/keep", RepositoryType: types.CodeRepo,
	})
	require.NoError(t, err)
	_, err = db.Core.NewInsert().Model(&database.Code{RepositoryID: unrelatedRepo.ID}).Exec(ctx)
	require.NoError(t, err)

	result, err := store.Delete(ctx, "delete-repos")
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{modelRepo.ID, datasetRepo.ID}, []int64{
		result.DeletedRepositories[0].ID, result.DeletedRepositories[1].ID,
	})
	var remaining []database.Repository
	err = db.Core.NewSelect().Model(&remaining).Order("id ASC").Scan(ctx)
	require.NoError(t, err)
	require.Len(t, remaining, 1)
	require.Equal(t, unrelatedRepo.ID, remaining[0].ID)

	inputs := jobClient.recordedInputs()
	require.Len(t, inputs, 2)
	require.ElementsMatch(t, []int64{modelRepo.ID, datasetRepo.ID}, []int64{inputs[0].RepositoryID, inputs[1].RepositoryID})
}

// TestOrgStore_DeleteIncludesRepositoryCreation checks business outcomes and ordered SQL calls with mocks.
func TestOrgStore_DeleteIncludesRepositoryCreation(t *testing.T) {
	testOrgStoreDeleteIncludesRepositoryWrite(t, func(ctx context.Context, store database.RepoStore, repository database.Repository) error {
		_, err := store.CreateRepo(ctx, repository)
		return err
	})
}

// TestOrgStore_DeleteIncludesRepositoryUpsert checks business outcomes and ordered SQL calls with mocks.
func TestOrgStore_DeleteIncludesRepositoryUpsert(t *testing.T) {
	testOrgStoreDeleteIncludesRepositoryWrite(t, func(ctx context.Context, store database.RepoStore, repository database.Repository) error {
		_, err := store.UpdateOrCreateRepo(ctx, repository)
		return err
	})
}

// testOrgStoreDeleteIncludesRepositoryWrite checks business outcomes and ordered SQL calls with mocks.
func testOrgStoreDeleteIncludesRepositoryWrite(
	t *testing.T,
	writeRepository func(context.Context, database.RepoStore, database.Repository) error,
) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	db := newFixtureStoreDB(t, sqlFixturesOrganization)
	setOrgStoreTestDB(t, db)
	ctx := context.Background()
	orgStore := database.NewOrgStoreWithJobClients(false, &testRepositoryDeletionJobClient{db: db}, nil, &sqlFixtureTupleJobs{DB: db.BunDB})
	repoStore := database.NewRepoStoreWithDBAndJobClients(db, nil, &sqlFixtureTupleJobs{DB: db.BunDB})

	err := orgStore.Create(ctx, &database.Organization{
		Name: "concurrent-org", Nickname: "Concurrent Org", UUID: fixtureUUID(),
	}, &database.Namespace{Path: "concurrent-org"})
	require.NoError(t, err)

	require.NoError(t, writeRepository(ctx, repoStore, database.Repository{Name: "new-repository", Path: "concurrent-org/new-repository", GitPath: "models_concurrent-org/new-repository", RepositoryType: types.ModelRepo}))
	_, err = orgStore.Delete(ctx, "concurrent-org")
	require.NoError(t, err)

	exists, err := db.Core.NewSelect().Model((*database.Repository)(nil)).
		Where("path = ?", "concurrent-org/new-repository").Exists(ctx)
	require.NoError(t, err)
	require.False(t, exists, "the deletion snapshot must include the existing repository")

	_, err = repoStore.CreateRepo(ctx, database.Repository{
		Name: "late-repository", Path: "concurrent-org/late-repository",
		GitPath: "models_concurrent-org/late-repository", RepositoryType: types.ModelRepo,
	})
	require.ErrorContains(t, err, `repository namespace "concurrent-org" is deleted`)
}

// TestOrgStore_RecreatedNamespaceAllowsRepositoryCreation checks business outcomes with transaction-bound mock dependencies.
func TestOrgStore_RecreatedNamespaceAllowsRepositoryCreation(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.Background()
	orgStore := database.NewOrgStore(false, &testRepositoryDeletionJobClient{db: db})
	repoStore := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))

	createOrganization := func() {
		err := orgStore.Create(ctx, &database.Organization{
			Name: "recreated-org", Nickname: "Recreated Org", UUID: fixtureUUID(),
		}, &database.Namespace{Path: "recreated-org"})
		require.NoError(t, err)
	}
	createOrganization()
	_, err := orgStore.Delete(ctx, "recreated-org")
	require.NoError(t, err)
	createOrganization()

	_, err = repoStore.CreateRepo(ctx, database.Repository{
		Name: "repository", Path: "recreated-org/repository",
		GitPath: "models_recreated-org/repository", RepositoryType: types.ModelRepo,
	})
	require.NoError(t, err)
}

// TestOrgStore_DeletionRetryKeepsOriginalIdentitySnapshot verifies business decisions and ordered SQL calls without PostgreSQL.
func TestOrgStore_DeletionRetryKeepsOriginalIdentitySnapshot(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID("TestOrgStore_DeleteRetainsRecords")

	db := newFixtureStoreDB(t, sqlFixturesOrganization)
	setOrgStoreTestDB(t, db)
	ctx := context.Background()
	admin := &database.User{Username: "retained-admin", UUID: fixtureUUID().String()}
	_, err := db.Core.NewInsert().Model(admin).Exec(ctx)
	require.NoError(t, err)
	org := &database.Organization{Name: "retained-org", UUID: fixtureUUID(), UserID: admin.ID}
	ns := &database.Namespace{Path: org.Name, UUID: fixtureUUID().String()}
	jobClient := &testRepositoryDeletionJobClient{db: db}
	store := database.NewOrgStoreWithJobClients(false, jobClient, jobClient, &sqlFixtureTupleJobs{DB: db.BunDB})
	require.NoError(t, store.CreateWithRelations(ctx, org, ns, nil))
	// A revoked administrator must not regain deletion permission through a historical membership.
	revoked := &database.Member{OrganizationID: org.ID, UserID: admin.ID + 100, Role: string(types.UserAdmin), DeletedAt: time.Now().Add(-time.Hour)}
	_, err = db.Core.NewInsert().Model(revoked).Exec(ctx)
	require.NoError(t, err)
	first, err := store.Delete(ctx, org.Name)
	require.NoError(t, err)
	require.NotZero(t, first.OrganizationJobID)
	require.Len(t, jobClient.recordedOrganizationInputs(), 1)
	require.Len(t, first.DeletedReBACRelationships, 1)
	require.Contains(t, first.DeletedReBACRelationships[0].UserUUIDs, admin.UUID)
	_, err = store.FindByPath(ctx, org.Name)
	require.Error(t, err)
	_, err = database.NewNamespaceStoreWithDB(db).FindByPath(ctx, org.Name)
	require.Error(t, err)
	retained, err := store.FindForDeletion(ctx, database.OrganizationDeletionLookup{Path: org.Name})
	require.NoError(t, err)
	require.False(t, retained.DeletedAt.IsZero())
	require.NotNil(t, retained.Namespace)
	require.False(t, retained.Namespace.DeletedAt.IsZero())
	repeated, err := store.Delete(ctx, org.Name)
	require.NoError(t, err)
	require.True(t, repeated.AlreadyDeleted)
	require.Len(t, jobClient.recordedOrganizationInputs(), 1)
	require.Equal(t, first.DeletedReBACRelationships, repeated.DeletedReBACRelationships)
	require.Empty(t, repeated.DeletedRepositories)
	// A retry still finishes namespace cleanup even when the organization was already soft-deleted.
	_, err = db.Core.NewUpdate().Model((*database.Namespace)(nil)).WhereAllWithDeleted().Set("deleted_at = NULL").Where("id = ?", ns.ID).Exec(ctx)
	require.NoError(t, err)
	_, err = store.Delete(ctx, org.Name)
	require.NoError(t, err)
	after, err := store.FindForDeletion(ctx, database.OrganizationDeletionLookup{UUID: org.UUID.String()})
	require.NoError(t, err)
	require.Equal(t, retained.DeletedAt, after.DeletedAt)
	require.False(t, after.Namespace.DeletedAt.IsZero())
	// An observed replacement identity must not change the original namespace lookup.
	replacement := &database.Organization{Name: org.Name, UUID: fixtureUUID()}
	require.NoError(t, store.Create(ctx, replacement, &database.Namespace{Path: org.Name, UUID: fixtureUUID().String()}))
	old, err := store.FindForDeletion(ctx, database.OrganizationDeletionLookup{UUID: org.UUID.String()})
	require.NoError(t, err)
	require.Equal(t, ns.ID, old.Namespace.ID)
}

// TestOrgStore_DeletePropagatesOrganizationJobFailure checks business decisions and ordered SQL calls with mocks.
func TestOrgStore_DeletePropagatesOrganizationJobFailure(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	db := newFixtureStoreDB(t, sqlFixturesOrganization)
	setOrgStoreTestDB(t, db)
	ctx := context.Background()
	jobClient := &testRepositoryDeletionJobClient{db: db, organizationErr: errors.New("river unavailable")}
	store := database.NewOrgStoreWithDeletionJobClients(false, jobClient, jobClient)
	organization := &database.Organization{Name: "organization-job-rollback", UUID: fixtureUUID()}
	require.NoError(t, store.Create(ctx, organization, &database.Namespace{Path: organization.Name, UUID: fixtureUUID().String()}))

	_, err := store.Delete(ctx, organization.Name)
	require.ErrorContains(t, err, "enqueue organization deletion")
}

// TestOrganizationUnitStore_DeleteSubtreeRetry verifies retries after closure removal include previously deleted descendants.
func TestOrganizationUnitStore_DeleteSubtreeRetry(t *testing.T) {
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesOrganization)

	setOrgStoreTestDB(t, db)
	ctx := context.Background()
	root := createRootOrganization(t, ctx, db, "retained-subtree", fixtureOptions)
	jobClient := &testRepositoryDeletionJobClient{db: db}
	store := database.NewOrganizationUnitStoreWithDBAndJobClients(db, jobClient, jobClient, fixtureOptions.jobs(db))
	child := createChild(t, ctx, store, root, "child", nil, 1, fixtureOptions)
	grandchild := createChild(t, ctx, store, root, "grandchild", &child.UUID, 1, fixtureOptions)
	sibling := createChild(t, ctx, store, root, "sibling", nil, 2, fixtureOptions)
	childUnit, err := store.FindByUUID(ctx, child.UUID)
	require.NoError(t, err)
	grandchildUnit, err := store.FindByUUID(ctx, grandchild.UUID)
	require.NoError(t, err)
	_, err = store.Delete(ctx, database.DeleteOrganizationUnitInput{RootOrganizationID: root.ID, UnitID: grandchildUnit.ID, UnitUUID: grandchild.UUID})
	require.NoError(t, err)
	input := database.DeleteOrganizationUnitInput{RootOrganizationID: root.ID, UnitID: childUnit.ID, UnitUUID: child.UUID}
	first, err := store.Delete(ctx, input)
	require.NoError(t, err)
	require.NotZero(t, first.OrganizationJobID)
	require.Len(t, jobClient.recordedOrganizationInputs(), 2)
	require.ElementsMatch(t, []string{child.UUID, grandchild.UUID}, first.DeletedOrganizationUUIDs)
	_, err = store.FindByUUID(ctx, child.UUID)
	require.Error(t, err)
	retained, err := store.FindByUUIDWithDeleted(ctx, child.UUID)
	require.NoError(t, err)
	require.NotNil(t, retained.DeletedAt)
	repeated, err := store.Delete(ctx, input)
	require.NoError(t, err)
	require.True(t, repeated.AlreadyDeleted)
	require.Len(t, jobClient.recordedOrganizationInputs(), 2)
	require.Equal(t, first.DeletedOrganizationUUIDs, repeated.DeletedOrganizationUUIDs)
	require.Equal(t, first.DeletedReBACRelationships, repeated.DeletedReBACRelationships)
	require.Equal(t, first.DeletedHierarchyRelationships, repeated.DeletedHierarchyRelationships)
	_, err = store.FindByUUID(ctx, sibling.UUID)
	require.NoError(t, err)
}

// sqlFixturesOrganization shares exact SQL and columns and decodes only the selected test.
var sqlFixturesOrganization = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertNamespaces_59ed216":        `INSERT INTO "namespaces" AS "namespace" ("id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at") VALUES (DEFAULT, 'del_org', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING "id", "deleted_at", "uuid", "created_at", "updated_at"`,
		"selectOrganizations_dc0f0f9":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (path = 'del_org') AND "organization"."deleted_at" IS NULL`,
		"selectTags_93a75f3":              `SELECT "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" WHERE (name = 'internet' AND category = 'industry' AND scope = 'organization')`,
		"selectTags_b0e6683":              `SELECT "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" WHERE (name = 'finance' AND category = 'industry' AND scope = 'organization')`,
		"selectOrganizations_9be50cf":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (id = 5) AND "organization"."deleted_at" IS NULL`,
		"selectOrganizations_583b8b4":     `SELECT count(*) FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND "organization"."deleted_at" IS NULL`,
		"selectOrganizations_b013308":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at", "namespace"."id" AS "namespace__id", "namespace"."path" AS "namespace__path", "namespace"."user_id" AS "namespace__user_id", "namespace"."namespace_type" AS "namespace__namespace_type", "namespace"."mirrored" AS "namespace__mirrored", "namespace"."deleted_at" AS "namespace__deleted_at", "namespace"."uuid" AS "namespace__uuid", "namespace"."created_at" AS "namespace__created_at", "namespace"."updated_at" AS "namespace__updated_at" FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND "organization"."deleted_at" IS NULL ORDER BY "id" asc LIMIT 10`,
		"selectOrganizations_c86fd04":     `SELECT count(*) FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%sss%' OR LOWER(organization.path) like '%sss%') AND "organization"."deleted_at" IS NULL`,
		"selectOrganizations_3d5c10c":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at", "namespace"."id" AS "namespace__id", "namespace"."path" AS "namespace__path", "namespace"."user_id" AS "namespace__user_id", "namespace"."namespace_type" AS "namespace__namespace_type", "namespace"."mirrored" AS "namespace__mirrored", "namespace"."deleted_at" AS "namespace__deleted_at", "namespace"."uuid" AS "namespace__uuid", "namespace"."created_at" AS "namespace__created_at", "namespace"."updated_at" AS "namespace__updated_at" FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%sss%' OR LOWER(organization.path) like '%sss%') AND "organization"."deleted_at" IS NULL ORDER BY CASE WHEN LOWER(organization.path) = 'sss' THEN 0 WHEN LOWER(organization.path) LIKE 'sss%' THEN 1 WHEN LOWER(organization.name) = 'sss' THEN 2 WHEN LOWER(organization.name) LIKE 'sss%' THEN 3 ELSE 4 END , "id" asc LIMIT 10`,
		"deleteOrganizationTags_75c1433":  `DELETE FROM "organization_tags" AS "organization_tag" WHERE (organization_id = 13)`,
		"selectTags_5eb2985":              `SELECT "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" JOIN organization_tags AS ot ON ot.tag_id = tag.id WHERE (ot.organization_id = 13) ORDER BY "tag"."id" ASC`,
		"selectOrganizations_2403983":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (path = 'o1' AND organization.is_hierarchical = FALSE) ORDER BY organization.deleted_at IS NULL DESC, organization.id DESC LIMIT 1 FOR UPDATE`,
		"selectRepositories_9651e15":      `SELECT "repository"."id" FROM "repositories" AS "repository" WHERE ((path LIKE 'o1/%' ESCAPE '\')) AND "repository"."deleted_at" IS NULL`,
		"selectOrganizations_0fec440":     `SELECT count(*) FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%o1%' OR LOWER(organization.path) like '%o1%') AND "organization"."deleted_at" IS NULL`,
		"selectOrganizations_7e3e6fe":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at", "namespace"."id" AS "namespace__id", "namespace"."path" AS "namespace__path", "namespace"."user_id" AS "namespace__user_id", "namespace"."namespace_type" AS "namespace__namespace_type", "namespace"."mirrored" AS "namespace__mirrored", "namespace"."deleted_at" AS "namespace__deleted_at", "namespace"."uuid" AS "namespace__uuid", "namespace"."created_at" AS "namespace__created_at", "namespace"."updated_at" AS "namespace__updated_at" FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%o1%' OR LOWER(organization.path) like '%o1%') AND "organization"."deleted_at" IS NULL ORDER BY CASE WHEN LOWER(organization.path) = 'o1' THEN 0 WHEN LOWER(organization.path) LIKE 'o1%' THEN 1 WHEN LOWER(organization.name) = 'o1' THEN 2 WHEN LOWER(organization.name) LIKE 'o1%' THEN 3 ELSE 4 END , "id" asc LIMIT 10`,
		"selectNamespaces_87ab761":        `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (LOWER(path) = LOWER('delete-repos')) ORDER BY deleted_at IS NULL DESC, (path = 'delete-repos') DESC, id ASC LIMIT 1 FOR KEY SHARE`,
		"selectNamespaces_06f5220":        `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "namespaces" AS "namespace" LEFT JOIN "users" AS "user" ON ("user"."id" = "namespace"."user_id") AND "user"."deleted_at" IS NULL WHERE (LOWER(namespace.path) = LOWER('delete-repos')) AND "namespace"."deleted_at" IS NULL ORDER BY (namespace.path = 'delete-repos') DESC, namespace.id ASC LIMIT 1`,
		"selectOrganizations_c94b7b0":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (namespace_id = 77) AND "organization"."deleted_at" IS NULL`,
		"insertNamespaces_f8e9641":        `INSERT INTO "namespaces" AS "namespace" ("id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at") VALUES (DEFAULT, 'recreated-org', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING "id", "deleted_at", "uuid", "created_at", "updated_at"`,
		"selectOrganizations_7d4a25d":     `SELECT count(*) FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%nickname%' OR LOWER(organization.path) like '%nickname%') AND "organization"."deleted_at" IS NULL`,
		"selectOrganizations_c21f712":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (path='o1') AND "organization"."deleted_at" IS NULL`,
		"selectMembers_b929b7e":           `SELECT EXISTS (SELECT "member"."id", "member"."organization_id", "member"."user_id", "member"."role", "member"."deleted_at", "member"."created_at", "member"."updated_at" FROM "members" AS "member" JOIN users AS target_user ON target_user.id = member.user_id AND target_user.deleted_at IS NULL AND NOT target_user.login_frozen JOIN organizations AS organization ON organization.id = member.organization_id AND organization.deleted_at IS NULL WHERE (member.deleted_at IS NULL) AND (member.role IN ('admin', 'owner')) AND (NOT EXISTS ( SELECT 1 FROM members AS other_member JOIN users AS other_user ON other_user.id = other_member.user_id AND other_user.deleted_at IS NULL AND NOT other_user.login_frozen WHERE other_member.organization_id = member.organization_id AND other_member.user_id <> member.user_id AND other_member.deleted_at IS NULL AND other_member.role IN ('admin', 'owner') )) AND (target_user.username = 'u1') AND "member"."deleted_at" IS NULL)`,
		"selectOrganizations_9d3cf76":     `SELECT EXISTS (SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (is_root = TRUE AND is_hierarchical = TRUE AND deleted_at IS NULL) AND "organization"."deleted_at" IS NULL)`,
		"selectOrganizations_e28d4c8":     `SELECT "organization"."id" FROM "organizations" AS "organization" WHERE (organization.id = 4 AND organization.is_hierarchical = TRUE AND organization.deleted_at IS NULL) AND "organization"."deleted_at" IS NULL FOR UPDATE`,
		"selectOrganizations_4b486d8":     `SELECT "organization"."is_root" FROM "organizations" AS "organization" WHERE (organization.id = 4 AND organization.is_hierarchical = TRUE AND organization.deleted_at IS NULL) AND "organization"."deleted_at" IS NULL`,
		"selectOrganizations_b296969":     `SELECT "organization"."uuid" FROM "organizations" AS "organization" WHERE (id = 4) AND "organization"."deleted_at" IS NULL`,
		"selectOrganizationUnits_123f57b": `SELECT "ou".*, root_organization.uuid::text AS root_organization_uuid, organization.uuid::text AS organization_uuid, parent_organization.uuid::text AS parent_unit_uuid, organization.path AS name, organization.name AS nickname, organization.description, organization.homepage, organization.logo, organization.org_type, organization.verified, organization.user_id, COALESCE(namespace.uuid, '') AS namespace_uuid, COALESCE((SELECT MAX(c.depth) FROM organization_unit_closure AS c WHERE c.root_organization_id = ou.root_organization_id AND c.descendant_unit_id = ou.id), 0) AS depth FROM "organization_units" AS "ou" JOIN organizations AS organization ON organization.id = ou.organization_id AND organization.is_hierarchical = TRUE AND organization.deleted_at IS NULL JOIN organizations AS root_organization ON root_organization.id = ou.root_organization_id AND root_organization.is_hierarchical = TRUE AND root_organization.deleted_at IS NULL LEFT JOIN organization_units AS parent ON parent.id = ou.parent_unit_id AND parent.deleted_at IS NULL LEFT JOIN organizations AS parent_organization ON parent_organization.id = parent.organization_id AND parent_organization.is_hierarchical = TRUE AND parent_organization.deleted_at IS NULL LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id AND namespace.deleted_at IS NULL WHERE (organization.uuid = '743243ed-59c0-54c6-88bd-9cc49ff58c2d') AND "ou"."deleted_at" IS NULL`,
		"selectOrganizationUnits_d9fd9bb": `SELECT "ou".*, root_organization.uuid::text AS root_organization_uuid, organization.uuid::text AS organization_uuid, parent_organization.uuid::text AS parent_unit_uuid, organization.path AS name, organization.name AS nickname, organization.description, organization.homepage, organization.logo, organization.org_type, organization.verified, organization.user_id, COALESCE(namespace.uuid, '') AS namespace_uuid, COALESCE((SELECT MAX(c.depth) FROM organization_unit_closure AS c WHERE c.root_organization_id = ou.root_organization_id AND c.descendant_unit_id = ou.id), 0) AS depth FROM "organization_units" AS "ou" JOIN organizations AS organization ON organization.id = ou.organization_id AND organization.is_hierarchical = TRUE AND organization.deleted_at IS NULL JOIN organizations AS root_organization ON root_organization.id = ou.root_organization_id AND root_organization.is_hierarchical = TRUE AND root_organization.deleted_at IS NULL LEFT JOIN organization_units AS parent ON parent.id = ou.parent_unit_id AND parent.deleted_at IS NULL LEFT JOIN organizations AS parent_organization ON parent_organization.id = parent.organization_id AND parent_organization.is_hierarchical = TRUE AND parent_organization.deleted_at IS NULL LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id AND namespace.deleted_at IS NULL WHERE (organization.uuid = '33406b01-170d-51b5-996e-3a843b165baf') AND "ou"."deleted_at" IS NULL`,
		"selectUsers_ac65a27":             `SELECT "user"."uuid" FROM "users" AS "user" WHERE (id = 57) AND "user"."deleted_at" IS NULL`,
		"selectOrganizations_6019092":     `SELECT "organization"."id" FROM "organizations" AS "organization" WHERE (id = 5) AND "organization"."deleted_at" IS NULL FOR UPDATE`,
		"selectOrganizations_7423080":     `SELECT "organization"."uuid" FROM "organizations" AS "organization" WHERE (id = 5) AND "organization"."deleted_at" IS NULL`,
		"selectOrganizations_7220335":     `SELECT "organization"."id" FROM "organizations" AS "organization" WHERE (id = 6) AND "organization"."deleted_at" IS NULL FOR UPDATE`,
		"selectOrganizations_14f11f4":     `SELECT "organization"."uuid" FROM "organizations" AS "organization" WHERE (id = 6) AND "organization"."deleted_at" IS NULL`,
		"selectUsers_66d6c1f":             `SELECT "user"."uuid" FROM "users" AS "user" WHERE (id = 60) AND "user"."deleted_at" IS NULL`,
		"selectMembers_7fe08df":           `SELECT EXISTS (SELECT "member"."id", "member"."organization_id", "member"."user_id", "member"."role", "member"."deleted_at", "member"."created_at", "member"."updated_at" FROM "members" AS "member" JOIN users AS target_user ON target_user.id = member.user_id AND target_user.deleted_at IS NULL AND NOT target_user.login_frozen JOIN organizations AS organization ON organization.id = member.organization_id AND organization.deleted_at IS NULL WHERE (member.deleted_at IS NULL) AND (member.role IN ('admin', 'owner')) AND (NOT EXISTS ( SELECT 1 FROM members AS other_member JOIN users AS other_user ON other_user.id = other_member.user_id AND other_user.deleted_at IS NULL AND NOT other_user.login_frozen WHERE other_member.organization_id = member.organization_id AND other_member.user_id <> member.user_id AND other_member.deleted_at IS NULL AND other_member.role IN ('admin', 'owner') )) AND (target_user.username = 'last-admin-test') AND "member"."deleted_at" IS NULL)`,
		"selectOrganizations_a2c576d":     `SELECT count(*) FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND "organization"."deleted_at" IS NULL`,
		"selectOrganizations_8a43f9b":     `SELECT organization.*, member.role AS role, "namespace"."id" AS "namespace__id", "namespace"."path" AS "namespace__path", "namespace"."user_id" AS "namespace__user_id", "namespace"."namespace_type" AS "namespace__namespace_type", "namespace"."mirrored" AS "namespace__mirrored", "namespace"."deleted_at" AS "namespace__deleted_at", "namespace"."uuid" AS "namespace__uuid", "namespace"."created_at" AS "namespace__created_at", "namespace"."updated_at" AS "namespace__updated_at" FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND "organization"."deleted_at" IS NULL ORDER BY "organization"."id" ASC LIMIT 10`,
		"selectOrganizations_48fcd4e":     `SELECT count(*) FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (member.role = 'admin') AND "organization"."deleted_at" IS NULL`,
		"selectOrganizations_882a412":     `SELECT organization.*, member.role AS role, "namespace"."id" AS "namespace__id", "namespace"."path" AS "namespace__path", "namespace"."user_id" AS "namespace__user_id", "namespace"."namespace_type" AS "namespace__namespace_type", "namespace"."mirrored" AS "namespace__mirrored", "namespace"."deleted_at" AS "namespace__deleted_at", "namespace"."uuid" AS "namespace__uuid", "namespace"."created_at" AS "namespace__created_at", "namespace"."updated_at" AS "namespace__updated_at" FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (member.role = 'admin') AND "organization"."deleted_at" IS NULL ORDER BY "organization"."id" ASC LIMIT 10`,
		"selectOrganizations_9470caf":     `SELECT count(*) FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 70) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (member.role = 'admin') AND "organization"."deleted_at" IS NULL`,
		"selectOrganizations_e727d7c":     `SELECT organization.*, member.role AS role, "namespace"."id" AS "namespace__id", "namespace"."path" AS "namespace__path", "namespace"."user_id" AS "namespace__user_id", "namespace"."namespace_type" AS "namespace__namespace_type", "namespace"."mirrored" AS "namespace__mirrored", "namespace"."deleted_at" AS "namespace__deleted_at", "namespace"."uuid" AS "namespace__uuid", "namespace"."created_at" AS "namespace__created_at", "namespace"."updated_at" AS "namespace__updated_at" FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 70) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (member.role = 'admin') AND "organization"."deleted_at" IS NULL ORDER BY "organization"."id" ASC LIMIT 10`,
		"selectOrganizations_990aabd":     `SELECT "organization"."id" FROM "organizations" AS "organization" WHERE (organization.id = 52 AND organization.is_hierarchical = TRUE AND organization.deleted_at IS NULL) AND "organization"."deleted_at" IS NULL FOR UPDATE`,
		"selectOrganizations_008c827":     `SELECT "organization"."is_root" FROM "organizations" AS "organization" WHERE (organization.id = 52 AND organization.is_hierarchical = TRUE AND organization.deleted_at IS NULL) AND "organization"."deleted_at" IS NULL`,
		"selectOrganizationUnits_be46246": `SELECT "ou"."id" FROM "organization_units" AS "ou" WHERE (ou.root_organization_id = 52 AND ou.organization_id = 52 AND ou.parent_unit_id IS NULL AND ou.deleted_at IS NULL) AND "ou"."deleted_at" IS NULL`,
		"selectOrganizations_8e5890d":     `SELECT "organization"."uuid" FROM "organizations" AS "organization" WHERE (id = 52) AND "organization"."deleted_at" IS NULL`,
		"selectOrganizationUnits_363e62c": `SELECT "ou".*, root_organization.uuid::text AS root_organization_uuid, organization.uuid::text AS organization_uuid, parent_organization.uuid::text AS parent_unit_uuid, organization.path AS name, organization.name AS nickname, organization.description, organization.homepage, organization.logo, organization.org_type, organization.verified, organization.user_id, COALESCE(namespace.uuid, '') AS namespace_uuid, COALESCE((SELECT MAX(c.depth) FROM organization_unit_closure AS c WHERE c.root_organization_id = ou.root_organization_id AND c.descendant_unit_id = ou.id), 0) AS depth FROM "organization_units" AS "ou" JOIN organizations AS organization ON organization.id = ou.organization_id AND organization.is_hierarchical = TRUE AND organization.deleted_at IS NULL JOIN organizations AS root_organization ON root_organization.id = ou.root_organization_id AND root_organization.is_hierarchical = TRUE AND root_organization.deleted_at IS NULL LEFT JOIN organization_units AS parent ON parent.id = ou.parent_unit_id AND parent.deleted_at IS NULL LEFT JOIN organizations AS parent_organization ON parent_organization.id = parent.organization_id AND parent_organization.is_hierarchical = TRUE AND parent_organization.deleted_at IS NULL LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id AND namespace.deleted_at IS NULL WHERE (organization.uuid = 'ed68537c-39ea-51d9-a9e5-ef4f63041342') AND "ou"."deleted_at" IS NULL`,
		"selectOrganizationUnits_f4c16ed": `SELECT "ou".*, root_organization.uuid::text AS root_organization_uuid, organization.uuid::text AS organization_uuid, parent_organization.uuid::text AS parent_unit_uuid, organization.path AS name, organization.name AS nickname, organization.description, organization.homepage, organization.logo, organization.org_type, organization.verified, organization.user_id, COALESCE(namespace.uuid, '') AS namespace_uuid, COALESCE((SELECT MAX(c.depth) FROM organization_unit_closure AS c WHERE c.root_organization_id = ou.root_organization_id AND c.descendant_unit_id = ou.id), 0) AS depth FROM "organization_units" AS "ou" JOIN organizations AS organization ON organization.id = ou.organization_id AND organization.is_hierarchical = TRUE AND organization.deleted_at IS NULL JOIN organizations AS root_organization ON root_organization.id = ou.root_organization_id AND root_organization.is_hierarchical = TRUE AND root_organization.deleted_at IS NULL LEFT JOIN organization_units AS parent ON parent.id = ou.parent_unit_id AND parent.deleted_at IS NULL LEFT JOIN organizations AS parent_organization ON parent_organization.id = parent.organization_id AND parent_organization.is_hierarchical = TRUE AND parent_organization.deleted_at IS NULL LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id AND namespace.deleted_at IS NULL WHERE (organization.uuid = '7b8bd2a4-1a95-5d6e-98c5-3612abb51d05') AND "ou"."deleted_at" IS NULL`,
		"selectOrganizationUnits_93d68ff": `SELECT "ou".*, root_organization.uuid::text AS root_organization_uuid, organization.uuid::text AS organization_uuid, parent_organization.uuid::text AS parent_unit_uuid, organization.path AS name, organization.name AS nickname, organization.description, organization.homepage, organization.logo, organization.org_type, organization.verified, organization.user_id, COALESCE(namespace.uuid, '') AS namespace_uuid, COALESCE((SELECT MAX(c.depth) FROM organization_unit_closure AS c WHERE c.root_organization_id = ou.root_organization_id AND c.descendant_unit_id = ou.id), 0) AS depth FROM "organization_units" AS "ou" JOIN organizations AS organization ON organization.id = ou.organization_id AND organization.is_hierarchical = TRUE AND organization.deleted_at IS NULL JOIN organizations AS root_organization ON root_organization.id = ou.root_organization_id AND root_organization.is_hierarchical = TRUE AND root_organization.deleted_at IS NULL LEFT JOIN organization_units AS parent ON parent.id = ou.parent_unit_id AND parent.deleted_at IS NULL LEFT JOIN organizations AS parent_organization ON parent_organization.id = parent.organization_id AND parent_organization.is_hierarchical = TRUE AND parent_organization.deleted_at IS NULL LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id AND namespace.deleted_at IS NULL WHERE (organization.uuid = '26398733-b491-5cef-bc95-d199f750cf0f') AND "ou"."deleted_at" IS NULL`,
		"selectOrganizations_a3da8eb":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (id = 52 AND is_hierarchical = TRUE) FOR UPDATE`,
		"selectStatement_3aa5a16":         `SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (54) ORDER BY organization.id ASC`,
		"selectStatement_dd22ede":         `SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (54) ORDER BY member.organization_id ASC, app_user.uuid ASC`,
		"selectOrganizationUnits_547ea8c": `SELECT "ou"."id", "ou"."root_organization_id", "ou"."organization_id", "ou"."parent_unit_id", "ou"."sort_order", "ou"."created_at", "ou"."updated_at", "ou"."deleted_at" FROM "organization_units" AS "ou" WHERE (id = 31 AND root_organization_id = 52) FOR UPDATE`,
		"withStatement_006bcda":           `WITH RECURSIVE subtree AS ( SELECT id FROM organization_units WHERE id = 31 AND root_organization_id = 52 AND deleted_at IS NOT NULL UNION SELECT child.id FROM organization_units child JOIN subtree parent ON child.parent_unit_id = parent.id WHERE child.root_organization_id = 52 AND child.deleted_at IS NOT NULL ) SELECT id FROM subtree ORDER BY id`,
		"selectStatement_28dd24f":         `SELECT CAST(COALESCE(parent_organization.uuid, root_organization.uuid) AS TEXT) AS parent_organization_uuid, CAST(child_organization.uuid AS TEXT) AS child_organization_uuid FROM organization_units AS child_unit JOIN organizations AS child_organization ON child_organization.id = child_unit.organization_id JOIN organizations AS root_organization ON root_organization.id = child_unit.root_organization_id LEFT JOIN organization_units AS parent_unit ON parent_unit.id = child_unit.parent_unit_id LEFT JOIN organizations AS parent_organization ON parent_organization.id = parent_unit.organization_id WHERE (child_unit.root_organization_id = 52) AND (child_unit.parent_unit_id IS NOT NULL OR child_unit.organization_id <> child_unit.root_organization_id) AND (child_unit.id IN (31, 32)) ORDER BY child_unit.id ASC`,
		"selectStatement_b3ae591":         `SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (53, 54) ORDER BY organization.id ASC`,
		"selectStatement_2771be8":         `SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (53, 54) ORDER BY member.organization_id ASC, app_user.uuid ASC`,
		"updateNamespaces_bfc050c":        `UPDATE "namespaces" AS "namespace" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id IN (SELECT namespace_id FROM organizations WHERE id IN (53, 54)) AND deleted_at IS NULL) AND "namespace"."deleted_at" IS NULL`,
		"selectOrganizations_2c9cc3a":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (LOWER(organization.path) = LOWER('ensure-missing-org')) AND "organization"."deleted_at" IS NULL ORDER BY (organization.path = 'ensure-missing-org') DESC, organization.id ASC LIMIT 2 FOR UPDATE`,
		"insertOrganizations_b8cde1e":     `INSERT INTO "organizations" ("id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "is_root", "is_hierarchical", "namespace_id", "verify_status", "uuid", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'Ensure Legacy', 'ensure-legacy-org', '', '', 0, '', '', FALSE, '', FALSE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "verify_status", "deleted_at", "created_at", "updated_at"`,
		"selectOrganizations_082a493":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (LOWER(organization.path) = LOWER('Ensure-Legacy-Org')) AND "organization"."deleted_at" IS NULL ORDER BY (organization.path = 'Ensure-Legacy-Org') DESC, organization.id ASC LIMIT 2 FOR UPDATE`,
		"selectNamespaces_6a181bc":        `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (LOWER(namespace.path) = LOWER('ensure-legacy-org') OR namespace.id = 0) ORDER BY namespace.id ASC FOR UPDATE`,
		"insertNamespaces_4094d96":        `INSERT INTO "namespaces" ("id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at") VALUES (DEFAULT, 'ensure-legacy-org', 0, 'organization', FALSE, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT) RETURNING "id", "deleted_at", "created_at", "updated_at"`,
		"selectOrganizations_5605c94":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at", "namespace"."id" AS "namespace__id", "namespace"."path" AS "namespace__path", "namespace"."user_id" AS "namespace__user_id", "namespace"."namespace_type" AS "namespace__namespace_type", "namespace"."mirrored" AS "namespace__mirrored", "namespace"."deleted_at" AS "namespace__deleted_at", "namespace"."uuid" AS "namespace__uuid", "namespace"."created_at" AS "namespace__created_at", "namespace"."updated_at" AS "namespace__updated_at" FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL WHERE (organization.path ='ensure-legacy-org') AND "organization"."deleted_at" IS NULL`,
		"insertOrganizations_f555756":     `INSERT INTO "organizations" ("id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "is_root", "is_hierarchical", "namespace_id", "verify_status", "uuid", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, '', 'ensure-variant', '', '', 0, '', '', FALSE, '', FALSE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "verify_status", "deleted_at", "created_at", "updated_at"`,
		"insertOrganizations_91bbdf5":     `INSERT INTO "organizations" ("id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "is_root", "is_hierarchical", "namespace_id", "verify_status", "uuid", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, '', 'Ensure-Variant', '', '', 0, '', '', FALSE, '', FALSE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "verify_status", "deleted_at", "created_at", "updated_at"`,
		"selectOrganizations_f002d44":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (LOWER(organization.path) = LOWER('ENSURE-VARIANT')) AND "organization"."deleted_at" IS NULL ORDER BY (organization.path = 'ENSURE-VARIANT') DESC, organization.id ASC LIMIT 2 FOR UPDATE`,
		"selectOrganizations_46c7499":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (LOWER(organization.path) = LOWER('Ensure-Variant')) AND "organization"."deleted_at" IS NULL ORDER BY (organization.path = 'Ensure-Variant') DESC, organization.id ASC LIMIT 2 FOR UPDATE`,
		"selectNamespaces_369514a":        `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (LOWER(namespace.path) = LOWER('Ensure-Variant') OR namespace.id = 0) ORDER BY namespace.id ASC FOR UPDATE`,
		"insertNamespaces_a3dfd72":        `INSERT INTO "namespaces" ("id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at") VALUES (DEFAULT, 'Ensure-Variant', 0, 'organization', FALSE, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT) RETURNING "id", "deleted_at", "created_at", "updated_at"`,
		"insertOrganizations_62a8e38":     `INSERT INTO "organizations" ("id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "is_root", "is_hierarchical", "namespace_id", "verify_status", "uuid", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'Ensure Deleted', 'ensure-deleted-org', '', '', 0, '', '', FALSE, '', FALSE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "verify_status", "deleted_at", "created_at", "updated_at"`,
		"insertNamespaces_c3b9ad7":        `INSERT INTO "namespaces" ("id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at") VALUES (DEFAULT, 'ensure-deleted-org', 0, 'organization', FALSE, '{{timestamp}}', '{{uuid4}}', DEFAULT, DEFAULT) RETURNING "id", "created_at", "updated_at"`,
		"selectOrganizations_73c0d37":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (LOWER(organization.path) = LOWER('ensure-deleted-org')) AND "organization"."deleted_at" IS NULL ORDER BY (organization.path = 'ensure-deleted-org') DESC, organization.id ASC LIMIT 2 FOR UPDATE`,
		"selectNamespaces_0fb29ab":        `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (LOWER(namespace.path) = LOWER('ensure-deleted-org') OR namespace.id = 0) ORDER BY namespace.id ASC FOR UPDATE`,
		"selectOrganizations_33ae1ff":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at", "namespace"."id" AS "namespace__id", "namespace"."path" AS "namespace__path", "namespace"."user_id" AS "namespace__user_id", "namespace"."namespace_type" AS "namespace__namespace_type", "namespace"."mirrored" AS "namespace__mirrored", "namespace"."deleted_at" AS "namespace__deleted_at", "namespace"."uuid" AS "namespace__uuid", "namespace"."created_at" AS "namespace__created_at", "namespace"."updated_at" AS "namespace__updated_at" FROM "organizations" AS "organization" LEFT JOIN "namespaces" AS "namespace" ON ("namespace"."id" = "organization"."namespace_id") AND "namespace"."deleted_at" IS NULL WHERE (organization.path ='ensure-deleted-org') AND "organization"."deleted_at" IS NULL`,
		"insertNamespaces_d55aa7f":        `INSERT INTO "namespaces" ("id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at") VALUES (DEFAULT, 'ensure-deleted-org', 0, 'organization', FALSE, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT) RETURNING "id", "deleted_at", "created_at", "updated_at"`,
		"selectNamespaces_0d75723":        `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "namespaces" AS "namespace" LEFT JOIN "users" AS "user" ON ("user"."id" = "namespace"."user_id") AND "user"."deleted_at" IS NULL WHERE (LOWER(namespace.path) = LOWER('ensure-deleted-org')) AND "namespace"."deleted_at" IS NULL ORDER BY (namespace.path = 'ensure-deleted-org') DESC, namespace.id ASC LIMIT 1`,
		"insertOrganizations_4dc4a52":     `INSERT INTO "organizations" ("id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "is_root", "is_hierarchical", "namespace_id", "verify_status", "uuid", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'Ensure Active', 'ensure-active-org', '', '', 0, '', '', FALSE, '', FALSE, FALSE, 0, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "verify_status", "deleted_at", "created_at", "updated_at"`,
		"insertNamespaces_f1d0265":        `INSERT INTO "namespaces" ("id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at") VALUES (DEFAULT, 'ensure-active-org', 0, 'organization', FALSE, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT) RETURNING "id", "deleted_at", "created_at", "updated_at"`,
		"selectOrganizations_865fb0f":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (LOWER(organization.path) = LOWER('ensure-active-org')) AND "organization"."deleted_at" IS NULL ORDER BY (organization.path = 'ensure-active-org') DESC, organization.id ASC LIMIT 2 FOR UPDATE`,
		"selectNamespaces_1a8b0e8":        `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (LOWER(namespace.path) = LOWER('ensure-active-org') OR namespace.id = 0) ORDER BY namespace.id ASC FOR UPDATE`,
		"insertNamespaces_0ab1a01":        `INSERT INTO "namespaces" AS "namespace" ("id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at") VALUES (DEFAULT, 'concurrent-org', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING "id", "deleted_at", "uuid", "created_at", "updated_at"`,
		"selectNamespaces_6ff6a7e":        `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (LOWER(path) = LOWER('concurrent-org')) ORDER BY deleted_at IS NULL DESC, (path = 'concurrent-org') DESC, id ASC LIMIT 1 FOR KEY SHARE`,
		"selectNamespaces_e096ce1":        `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "namespaces" AS "namespace" LEFT JOIN "users" AS "user" ON ("user"."id" = "namespace"."user_id") AND "user"."deleted_at" IS NULL WHERE (LOWER(namespace.path) = LOWER('concurrent-org')) AND "namespace"."deleted_at" IS NULL ORDER BY (namespace.path = 'concurrent-org') DESC, namespace.id ASC LIMIT 1`,
		"selectOrganizations_105dee4":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (path = 'concurrent-org' AND organization.is_hierarchical = FALSE) ORDER BY organization.deleted_at IS NULL DESC, organization.id DESC LIMIT 1 FOR UPDATE`,
		"selectRepositories_8f5e3e5":      `SELECT "repository"."id" FROM "repositories" AS "repository" WHERE ((path LIKE 'concurrent-org/%' ESCAPE '\')) AND "repository"."deleted_at" IS NULL`,
		"withNamespaces_44b5948":          `WITH "requested" ("path") AS (VALUES ('concurrent-org'::VARCHAR)) SELECT DISTINCT namespace.*, requested.path AS requested_path FROM "namespaces" AS "namespace" CROSS JOIN requested WHERE (lower(namespace.path) = lower(requested.path) AND (namespace.path = requested.path OR NOT EXISTS (SELECT 1 FROM namespaces AS other WHERE lower(other.path) = lower(namespace.path) AND other.id <> namespace.id))) ORDER BY "namespace"."id" ASC`,
		"selectRepositories_4b2fb31":      `SELECT EXISTS (SELECT "repository"."id", "repository"."user_id", "repository"."path", "repository"."git_path", "repository"."name", "repository"."nickname", "repository"."description", "repository"."private", "repository"."pending_publish", "repository"."labels", "repository"."license", "repository"."compliance_status", "repository"."commercial_permission", "repository"."readme", "repository"."default_branch", "repository"."likes", "repository"."download_count", "repository"."repository_type", "repository"."http_clone_url", "repository"."ssh_clone_url", "repository"."source", "repository"."sync_status", "repository"."sensitive_check_status", "repository"."ms_path", "repository"."csg_path", "repository"."hf_path", "repository"."github_path", "repository"."lfs_objects_size", "repository"."star_count", "repository"."deleted_at", "repository"."migrated", "repository"."hashed", "repository"."org_inherit_blocked", "repository"."xnet_enabled", "repository"."current_xnet_migration_task_id", "repository"."xnet_migration_intent", "repository"."created_at", "repository"."updated_at" FROM "repositories" AS "repository" WHERE (path = 'concurrent-org/new-repository') AND "repository"."deleted_at" IS NULL)`,
		"deleteOrganizationTags_e946702":  `DELETE FROM "organization_tags" AS "organization_tag" WHERE (organization_id = 1)`,
		"selectOrganizations_cb12587":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (path = 'retained-org' AND organization.is_hierarchical = FALSE) ORDER BY organization.deleted_at IS NULL DESC, organization.id DESC LIMIT 1 FOR UPDATE`,
		"selectNamespaces_d290ef6":        `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (id = 1) FOR UPDATE`,
		"updateMembers_93bed5d":           `UPDATE "members" AS "member" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 1 AND deleted_at IS NULL) AND "member"."deleted_at" IS NULL`,
		"updateOrganizations_427f2d1":     `UPDATE "organizations" AS "organization" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 1 AND deleted_at IS NULL) AND "organization"."deleted_at" IS NULL`,
		"updateNamespaces_7edc5e3":        `UPDATE "namespaces" AS "namespace" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 1 AND deleted_at IS NULL) AND "namespace"."deleted_at" IS NULL`,
		"updateAccessTokens_8599980":      `UPDATE "access_tokens" AS "access_token" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT "namespace"."uuid" FROM "namespaces" AS "namespace" WHERE (id IN (1) AND namespace_type = 'organization'))) AND "access_token"."deleted_at" IS NULL`,
		"selectStatement_590586b":         `SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (1) ORDER BY organization.id ASC`,
		"selectStatement_6d2e7b3":         `SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (1) ORDER BY member.organization_id ASC, app_user.uuid ASC`,
		"selectNamespaces_5390266":        `SELECT "namespace"."id", "namespace"."path", "namespace"."user_id", "namespace"."namespace_type", "namespace"."mirrored", "namespace"."deleted_at", "namespace"."uuid", "namespace"."created_at", "namespace"."updated_at" FROM "namespaces" AS "namespace" WHERE (id = 1)`,
		"selectOrganizations_e4f0451":     `SELECT "organization"."id", "organization"."name", "organization"."path", "organization"."git_path", "organization"."description", "organization"."user_id", "organization"."homepage", "organization"."logo", "organization"."verified", "organization"."org_type", "organization"."is_root", "organization"."is_hierarchical", "organization"."namespace_id", "organization"."verify_status", "organization"."uuid", "organization"."deleted_at", "organization"."created_at", "organization"."updated_at" FROM "organizations" AS "organization" WHERE (organization.uuid = '8a3d9ef5-db23-568e-bc25-d2bf5b4afdc9') LIMIT 1`,
	},
	Columns: map[string][]string{
		"organizationsFields_b094c4f":            {"id", "verify_status", "deleted_at", "created_at", "updated_at"},
		"namespacesFields_1b4b6f6":               {"id", "deleted_at", "uuid", "created_at", "updated_at"},
		"organizationsFields_816a592":            {"id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "is_root", "is_hierarchical", "namespace_id", "verify_status", "uuid", "deleted_at", "created_at", "updated_at"},
		"tagsFields_e59c01e":                     {"id", "name", "category", "group", "scope", "built_in", "show_name", "i18n_key", "created_at", "updated_at"},
		"namespacesFields_8857af1":               {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at"},
		"statementFields_32e160f":                {"organization_id", "organization_uuid", "namespace_uuid"},
		"repositoryAuthorizationsFields_e94da0a": {"id", "repository_id", "subject_type", "subject_id", "subject_uuid", "role", "create_user_id", "created_at", "updated_at"},
		"organizationsFields_602a1da":            {"id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "is_root", "is_hierarchical", "namespace_id", "verify_status", "uuid", "deleted_at", "created_at", "updated_at", "namespace__id", "namespace__path", "namespace__user_id", "namespace__namespace_type", "namespace__mirrored", "namespace__deleted_at", "namespace__uuid", "namespace__created_at", "namespace__updated_at"},
		"namespacesFields_1669e14":               {"id", "deleted_at", "created_at", "updated_at"},
		"usersFields_4dde1b0":                    {"id", "email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"organizationsFields_f192896":            {"id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "namespace_id", "verify_status", "created_at", "updated_at", "uuid", "is_root", "is_hierarchical", "deleted_at", "role", "namespace__id", "namespace__path", "namespace__user_id", "namespace__namespace_type", "namespace__mirrored", "namespace__deleted_at", "namespace__uuid", "namespace__created_at", "namespace__updated_at"},
		"namespacesFields_5ba20a5":               {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"repositoriesFields_24577f2":             {"id", "description", "pending_publish", "labels", "license", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
		"repositoriesFields_acc79fa":             {"id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at"},
		"namespacesFields_14e5703":               {"id", "path", "user_id", "namespace_type", "created_at", "updated_at", "mirrored", "deleted_at", "uuid", "requested_path"},
		"usersFields_c304ed0":                    {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"organizationUnitsFields_9cbfca6":        {"id", "root_organization_id", "organization_id", "parent_unit_id", "sort_order", "created_at", "updated_at", "deleted_at", "root_organization_uuid", "organization_uuid", "parent_unit_uuid", "name", "nickname", "description", "homepage", "logo", "org_type", "verified", "user_id", "namespace_uuid", "depth"},
		"organizationUnitsFields_4815c4a":        {"id", "root_organization_id", "organization_id", "parent_unit_id", "sort_order", "created_at", "updated_at", "deleted_at"},
		"usersFields_c38f2e8":                    {"id", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"organizationsFields_bb961e3":            {"id", "name", "path", "git_path", "description", "user_id", "homepage", "logo", "verified", "org_type", "namespace_id", "verify_status", "created_at", "updated_at", "uuid", "is_root", "is_hierarchical", "deleted_at", "namespace__id", "namespace__path", "namespace__user_id", "namespace__namespace_type", "namespace__mirrored", "namespace__deleted_at", "namespace__uuid", "namespace__created_at", "namespace__updated_at"},
		"usersFields_c304ed0_personalNamespace":  {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at", "namespace__id", "namespace__path", "namespace__user_id", "namespace__namespace_type", "namespace__mirrored", "namespace__deleted_at", "namespace__uuid", "namespace__created_at", "namespace__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestOrganizationStore_Delete_CleansUpTags": {
			"default": `[
{"tx":"begin"},
{"rows":[[46,"none",null,{"clock_offset_us":-14276},{"clock_offset_us":-14276}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Del Org', 'del_org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'c7050067-a235-5fea-abb5-7ef709f175fc', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[75,null,null,{"clock_offset_us":-14276},{"clock_offset_us":-14276}]],"sql_ref":"insertNamespaces_59ed216","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Del Org', \"path\" = 'del_org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 75, \"verify_status\" = 'none', \"uuid\" = 'c7050067-a235-5fea-abb5-7ef709f175fc', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 46)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.58372+00:00"}]},
{"tx":"commit"},
{"rows":[[46,"Del Org","del_org","","",0,"","",false,"",true,false,75,"none",{"bytes":"YzcwNTAwNjctYTIzNS01ZmVhLWFiYjUtN2VmNzA5ZjE3NWZj"},null,{"clock_offset_us":-14276},{"time":"2026-11-13T15:40:24.58372Z"}]],"sql_ref":"selectOrganizations_dc0f0f9","columns_ref":"organizationsFields_816a592"},
{"rows":[[294,"internet","industry","industry","organization",true,"互联网","org_industry_internet",{"clock_offset_us":-287788765},{"clock_offset_us":-287788765}]],"sql_ref":"selectTags_93a75f3","columns_ref":"tagsFields_e59c01e"},
{"tx":"begin"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 46)"},
{"columns":["id","created_at","updated_at"],"rows":[[2,{"clock_offset_us":-14276},{"clock_offset_us":-14276}]],"sql":"INSERT INTO \"organization_tags\" (\"id\", \"organization_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 46, 294, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"commit"},
{"rows":[[294,"internet","industry","industry","organization",true,"互联网","org_industry_internet",{"clock_offset_us":-287788765},{"clock_offset_us":-287788765}]],"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" JOIN organization_tags AS ot ON ot.tag_id = tag.id WHERE (ot.organization_id = 46) ORDER BY \"tag\".\"id\" ASC","columns_ref":"tagsFields_e59c01e"},
{"tx":"begin"},
{"rows":[[46,"Del Org","del_org","","",0,"","",false,"",true,false,75,"none",{"bytes":"YzcwNTAwNjctYTIzNS01ZmVhLWFiYjUtN2VmNzA5ZjE3NWZj"},null,{"clock_offset_us":-14276},{"time":"2026-11-13T15:40:24.58372Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'del_org' AND organization.is_hierarchical = FALSE) ORDER BY organization.deleted_at IS NULL DESC, organization.id DESC LIMIT 1 FOR UPDATE","columns_ref":"organizationsFields_816a592"},
{"rows":[[75,"del_org",0,"organization",false,null,null,{"clock_offset_us":-14276},{"clock_offset_us":-14276}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 75) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE ((path LIKE 'del\\_org/%' ESCAPE '\\')) AND \"repository\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 46)"},
{"affected":0,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 46 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 46 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 75 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (75) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[46,"c7050067-a235-5fea-abb5-7ef709f175fc",""]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (46) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (46) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (46)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql":"SELECT EXISTS (SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path ='del_org') AND \"organization\".\"deleted_at\" IS NULL)"},
{"tx":"begin"},
{"rows":[[47,"none",null,{"clock_offset_us":-14276},{"clock_offset_us":-14276}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Del Org 2', 'del_org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'df8322bf-f9d0-584d-acac-698a4c392f8d', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[76,null,null,{"clock_offset_us":-14276},{"clock_offset_us":-14276}]],"sql_ref":"insertNamespaces_59ed216","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Del Org 2', \"path\" = 'del_org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 76, \"verify_status\" = 'none', \"uuid\" = 'df8322bf-f9d0-584d-acac-698a4c392f8d', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 47)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.589678+00:00"}]},
{"tx":"commit"},
{"rows":[[47,"Del Org 2","del_org","","",0,"","",false,"",true,false,76,"none",{"bytes":"ZGY4MzIyYmYtZjlkMC01ODRkLWFjYWMtNjk4YTRjMzkyZjhk"},null,{"clock_offset_us":-14276},{"time":"2026-11-13T15:40:24.589678Z"}]],"sql_ref":"selectOrganizations_dc0f0f9","columns_ref":"organizationsFields_816a592"},
{"rows":[],"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" JOIN organization_tags AS ot ON ot.tag_id = tag.id WHERE (ot.organization_id = 47) ORDER BY \"tag\".\"id\" ASC","columns_ref":"tagsFields_e59c01e"}
]`,
		},
		"TestOrganizationStore_FindByUUID": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test_org_nickname', 'test_org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'c5988a0f-92af-534a-959c-7384aac48bbd', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[10,"none",null,{"time":"2026-11-04T17:38:18.262515Z"},{"time":"2026-11-04T17:38:18.262515Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test_org', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[14,null,null,{"time":"2026-11-04T17:38:18.262515Z"},{"time":"2026-11-04T17:38:18.262515Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'test_org_nickname', \"path\" = 'test_org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 14, \"verify_status\" = 'none', \"uuid\" = 'c5988a0f-92af-534a-959c-7384aac48bbd', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 10)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.uuid = 'c5988a0f-92af-534a-959c-7384aac48bbd') AND \"organization\".\"deleted_at\" IS NULL","rows":[[10,"test_org_nickname","test_org","","",0,"","",false,"",true,false,14,"none",{"text":"c5988a0f-92af-534a-959c-7384aac48bbd"},null,{"time":"2026-11-04T17:38:18.262515Z"},{"time":"2026-11-04T17:38:18.264613Z"},14,"test_org",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.262515Z"},{"time":"2026-11-04T17:38:18.262515Z"}]],"columns_ref":"organizationsFields_602a1da"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.uuid = '88b063ff-2207-5d49-b71a-e74ba262dd40') AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_602a1da"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.uuid = 'invalid-uuid-format') AND \"organization\".\"deleted_at\" IS NULL","error":"ERROR: invalid input syntax for type uuid: \"invalid-uuid-format\" (SQLSTATE=22P02)"}
]`,
		},
		"TestOrganizationStore_FindByUUIDsFiltersByModeAndActiveRoot": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'legacy-org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'f19c2f70-48c5-555a-b2bf-70e128bf73c7', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[1,"none",null,{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.139805Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'legacy-org', 0, 'organization', FALSE, DEFAULT, 'f19c2f70-48c5-555a-b2bf-70e128bf73c7', DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[5,null,{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.139805Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'legacy-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 5, \"verify_status\" = 'none', \"uuid\" = 'f19c2f70-48c5-555a-b2bf-70e128bf73c7', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 1)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'legacy-child', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '7e74bf70-61a4-5984-922c-77e0f85405d6', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[2,"none",null,{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.139805Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'legacy-child', 0, 'organization', FALSE, DEFAULT, '7e74bf70-61a4-5984-922c-77e0f85405d6', DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[6,null,{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.139805Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'legacy-child', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 6, \"verify_status\" = 'none', \"uuid\" = '7e74bf70-61a4-5984-922c-77e0f85405d6', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 2)","affected":1},
{"tx":"commit"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET is_root = FALSE WHERE (id = 2) AND \"organization\".\"deleted_at\" IS NULL","affected":1},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'deleted-org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'b0c6e99b-bfcf-5ed4-a39b-3b283f056dc8', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[3,"none",null,{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.139805Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'deleted-org', 0, 'organization', FALSE, DEFAULT, 'b0c6e99b-bfcf-5ed4-a39b-3b283f056dc8', DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[7,null,{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.139805Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'deleted-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 7, \"verify_status\" = 'none', \"uuid\" = 'b0c6e99b-bfcf-5ed4-a39b-3b283f056dc8', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 3)","affected":1},
{"tx":"commit"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = '{{timestamp}}' WHERE (uuid = 'b0c6e99b-bfcf-5ed4-a39b-3b283f056dc8') AND \"organization\".\"deleted_at\" IS NULL","affected":1},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.uuid IN ('f19c2f70-48c5-555a-b2bf-70e128bf73c7', '7e74bf70-61a4-5984-922c-77e0f85405d6', 'b0c6e99b-bfcf-5ed4-a39b-3b283f056dc8')) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (organization.is_root = TRUE) AND \"organization\".\"deleted_at\" IS NULL","rows":[[1,"","legacy-org","","",0,"","",false,"",true,false,5,"none",{"text":"f19c2f70-48c5-555a-b2bf-70e128bf73c7"},null,{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.141937Z"},5,"legacy-org",0,"organization",false,null,"f19c2f70-48c5-555a-b2bf-70e128bf73c7",{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.139805Z"}]],"columns_ref":"organizationsFields_602a1da"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'hierarchy-child', '', '', 0, '', '', FALSE, '', TRUE, TRUE, 0, DEFAULT, 'd06de7ec-f502-51aa-80e1-7949cc21ba1b', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[4,"none",null,{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.139805Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'hierarchy-child', 0, 'organization', FALSE, DEFAULT, 'd06de7ec-f502-51aa-80e1-7949cc21ba1b', DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[8,null,{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.139805Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'hierarchy-child', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = TRUE, \"namespace_id\" = 8, \"verify_status\" = 'none', \"uuid\" = 'd06de7ec-f502-51aa-80e1-7949cc21ba1b', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 4)","affected":1},
{"tx":"commit"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET is_root = FALSE WHERE (id = 4) AND \"organization\".\"deleted_at\" IS NULL","affected":1},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.uuid IN ('f19c2f70-48c5-555a-b2bf-70e128bf73c7')) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_602a1da"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.uuid IN ('d06de7ec-f502-51aa-80e1-7949cc21ba1b')) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL","rows":[[4,"","hierarchy-child","","",0,"","",false,"",false,true,8,"none",{"text":"d06de7ec-f502-51aa-80e1-7949cc21ba1b"},null,{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.144951Z"},8,"hierarchy-child",0,"organization",false,null,"d06de7ec-f502-51aa-80e1-7949cc21ba1b",{"time":"2026-11-04T17:38:18.139805Z"},{"time":"2026-11-04T17:38:18.139805Z"}]],"columns_ref":"organizationsFields_602a1da"}
]`,
		},
		"TestOrganizationStore_GetOrgByUserIDs": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'org1_nickname', 'org1', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '424ea982-35dd-57bd-8327-35cb2e1f2dfe', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[8,"none",null,{"time":"2026-11-04T17:38:18.23352Z"},{"time":"2026-11-04T17:38:18.23352Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'org1', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[12,null,null,{"time":"2026-11-04T17:38:18.23352Z"},{"time":"2026-11-04T17:38:18.23352Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'org1_nickname', \"path\" = 'org1', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 12, \"verify_status\" = 'none', \"uuid\" = '424ea982-35dd-57bd-8327-35cb2e1f2dfe', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 8)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'org2_nickname', 'org2', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '7d3456c0-b54b-5fef-be23-49ad04c0ed42', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[9,"none",null,{"time":"2026-11-04T17:38:18.23352Z"},{"time":"2026-11-04T17:38:18.23352Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'org2', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[13,null,null,{"time":"2026-11-04T17:38:18.23352Z"},{"time":"2026-11-04T17:38:18.23352Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'org2_nickname', \"path\" = 'org2', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 13, \"verify_status\" = 'none', \"uuid\" = '7d3456c0-b54b-5fef-be23-49ad04c0ed42', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 9)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'org1') AND \"organization\".\"deleted_at\" IS NULL","rows":[[8,"org1_nickname","org1","","",0,"","",false,"",true,false,12,"none",{"text":"424ea982-35dd-57bd-8327-35cb2e1f2dfe"},null,{"time":"2026-11-04T17:38:18.23352Z"},{"time":"2026-11-04T17:38:18.235664Z"}]],"columns_ref":"organizationsFields_816a592"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'org2') AND \"organization\".\"deleted_at\" IS NULL","rows":[[9,"org2_nickname","org2","","",0,"","",false,"",true,false,13,"none",{"text":"7d3456c0-b54b-5fef-be23-49ad04c0ed42"},null,{"time":"2026-11-04T17:38:18.23352Z"},{"time":"2026-11-04T17:38:18.236658Z"}]],"columns_ref":"organizationsFields_816a592"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 8, 101, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[3,null,{"time":"2026-11-04T17:38:18.23352Z"},{"time":"2026-11-04T17:38:18.23352Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 8, 102, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[4,null,{"time":"2026-11-04T17:38:18.23352Z"},{"time":"2026-11-04T17:38:18.23352Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 9, 101, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[5,null,{"time":"2026-11-04T17:38:18.23352Z"},{"time":"2026-11-04T17:38:18.23352Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"SELECT \"organization\".\"id\" FROM \"organizations\" AS \"organization\" JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id IN (101, 102)) AND \"organization\".\"deleted_at\" IS NULL GROUP BY \"organization\".\"id\" HAVING (COUNT(DISTINCT member.user_id) = 2)","columns":["id"],"rows":[[8]]},
{"sql":"SELECT \"organization\".\"id\" FROM \"organizations\" AS \"organization\" JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id IN (101)) AND \"organization\".\"deleted_at\" IS NULL GROUP BY \"organization\".\"id\" HAVING (COUNT(DISTINCT member.user_id) = 1)","columns":["id"],"rows":[
  [8],
  [9]
]},
{"sql":"SELECT \"organization\".\"id\" FROM \"organizations\" AS \"organization\" JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id IN (999)) AND \"organization\".\"deleted_at\" IS NULL GROUP BY \"organization\".\"id\" HAVING (COUNT(DISTINCT member.user_id) = 1)","columns":["id"]}
]`,
		},
		"TestOrganizationStore_GetOrganizationTagsByOrgIDs": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Batch 1', 'tag_batch_org1', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '20d0a8a7-763e-5d36-a5e2-8cc7bedeebfe', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[16,"none",null,{"time":"2026-11-04T17:38:18.400685Z"},{"time":"2026-11-04T17:38:18.400685Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_batch_org1', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[20,null,null,{"time":"2026-11-04T17:38:18.400685Z"},{"time":"2026-11-04T17:38:18.400685Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Batch 1', \"path\" = 'tag_batch_org1', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 20, \"verify_status\" = 'none', \"uuid\" = '20d0a8a7-763e-5d36-a5e2-8cc7bedeebfe', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 16)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Batch 2', 'tag_batch_org2', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'd357eb50-8cde-58c2-a397-5499166bbd32', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[17,"none",null,{"time":"2026-11-04T17:38:18.400685Z"},{"time":"2026-11-04T17:38:18.400685Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_batch_org2', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[21,null,null,{"time":"2026-11-04T17:38:18.400685Z"},{"time":"2026-11-04T17:38:18.400685Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Batch 2', \"path\" = 'tag_batch_org2', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 21, \"verify_status\" = 'none', \"uuid\" = 'd357eb50-8cde-58c2-a397-5499166bbd32', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 17)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Batch 3', 'tag_batch_org3', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'df3975f1-e954-51fd-a005-e0298d0e6a83', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[18,"none",null,{"time":"2026-11-04T17:38:18.400685Z"},{"time":"2026-11-04T17:38:18.400685Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_batch_org3', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[22,null,null,{"time":"2026-11-04T17:38:18.400685Z"},{"time":"2026-11-04T17:38:18.400685Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Batch 3', \"path\" = 'tag_batch_org3', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 22, \"verify_status\" = 'none', \"uuid\" = 'df3975f1-e954-51fd-a005-e0298d0e6a83', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 18)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'tag_batch_org1') AND \"organization\".\"deleted_at\" IS NULL","rows":[[16,"Batch 1","tag_batch_org1","","",0,"","",false,"",true,false,20,"none",{"text":"20d0a8a7-763e-5d36-a5e2-8cc7bedeebfe"},null,{"time":"2026-11-04T17:38:18.400685Z"},{"time":"2026-11-04T17:38:18.403041Z"}]],"columns_ref":"organizationsFields_816a592"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'tag_batch_org2') AND \"organization\".\"deleted_at\" IS NULL","rows":[[17,"Batch 2","tag_batch_org2","","",0,"","",false,"",true,false,21,"none",{"text":"d357eb50-8cde-58c2-a397-5499166bbd32"},null,{"time":"2026-11-04T17:38:18.400685Z"},{"time":"2026-11-04T17:38:18.404015Z"}]],"columns_ref":"organizationsFields_816a592"},
{"rows":[[294,"internet","industry","industry","organization",true,"互联网","org_industry_internet",{"time":"2026-11-04T17:38:06.985126Z"},{"time":"2026-11-04T17:38:06.985126Z"}]],"sql_ref":"selectTags_93a75f3","columns_ref":"tagsFields_e59c01e"},
{"rows":[[295,"finance","industry","industry","organization",true,"金融","org_industry_finance",{"time":"2026-11-04T17:38:06.985854Z"},{"time":"2026-11-04T17:38:06.985854Z"}]],"sql_ref":"selectTags_b0e6683","columns_ref":"tagsFields_e59c01e"},
{"tx":"begin"},
{"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 16)","affected":0},
{"sql":"INSERT INTO \"organization_tags\" (\"id\", \"organization_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 16, 294, DEFAULT, DEFAULT), (DEFAULT, 16, 295, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[
  [4,{"time":"2026-11-04T17:38:18.400685Z"},{"time":"2026-11-04T17:38:18.400685Z"}],
  [5,{"time":"2026-11-04T17:38:18.400685Z"},{"time":"2026-11-04T17:38:18.400685Z"}]
]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 17)","affected":0},
{"sql":"INSERT INTO \"organization_tags\" (\"id\", \"organization_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 17, 295, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[6,{"time":"2026-11-04T17:38:18.400685Z"},{"time":"2026-11-04T17:38:18.400685Z"}]]},
{"tx":"commit"},
{"sql":"SELECT tag.*, ot.organization_id FROM \"tags\" AS \"tag\" JOIN organization_tags AS ot ON ot.tag_id = tag.id WHERE (ot.organization_id IN (16, 17, 1015)) ORDER BY \"tag\".\"id\" ASC","columns":["id","name","category","group","scope","built_in","show_name","created_at","updated_at","i18n_key","organization_id"],"rows":[
  [294,"internet","industry","industry","organization",true,"互联网",{"time":"2026-11-04T17:38:06.985126Z"},{"time":"2026-11-04T17:38:06.985126Z"},"org_industry_internet",16],
  [295,"finance","industry","industry","organization",true,"金融",{"time":"2026-11-04T17:38:06.985854Z"},{"time":"2026-11-04T17:38:06.985854Z"},"org_industry_finance",17],
  [295,"finance","industry","industry","organization",true,"金融",{"time":"2026-11-04T17:38:06.985854Z"},{"time":"2026-11-04T17:38:06.985854Z"},"org_industry_finance",16]
]}
]`,
		},
		"TestOrganizationStore_ModeFilters": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Legacy', 'mode-legacy', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '5cf38e5f-d2ec-504e-a491-936ea4116a89', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[5,"none",null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'mode-legacy', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[9,null,null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Legacy', \"path\" = 'mode-legacy', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 9, \"verify_status\" = 'none', \"uuid\" = '5cf38e5f-d2ec-504e-a491-936ea4116a89', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 5)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Hierarchy', 'mode-hierarchy', '', '', 0, '', '', FALSE, '', TRUE, TRUE, 0, DEFAULT, 'a3541ad6-6075-5fdf-a962-03aea8c57194', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[6,"none",null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'mode-hierarchy', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[10,null,null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Hierarchy', \"path\" = 'mode-hierarchy', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = TRUE, \"namespace_id\" = 10, \"verify_status\" = 'none', \"uuid\" = 'a3541ad6-6075-5fdf-a962-03aea8c57194', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 6)","affected":1},
{"tx":"commit"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'mode-filter-user', DEFAULT, '', DEFAULT, '6cc2b04c-0448-513a-9105-58ad148ddd88', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[15,null,"active",null,"none",null,false,null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 5, 15, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[1,null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 6, 15, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[2,null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"rows":[[5,"Legacy","mode-legacy","","",0,"","",false,"",true,false,9,"none",{"text":"5cf38e5f-d2ec-504e-a491-936ea4116a89"},null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.171385Z"}]],"sql_ref":"selectOrganizations_9be50cf","columns_ref":"organizationsFields_816a592"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (id = 6) AND \"organization\".\"deleted_at\" IS NULL","rows":[[6,"Hierarchy","mode-hierarchy","","",0,"","",false,"",true,true,10,"none",{"text":"a3541ad6-6075-5fdf-a962-03aea8c57194"},null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.172137Z"}]],"columns_ref":"organizationsFields_816a592"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.path ='mode-hierarchy') AND \"organization\".\"deleted_at\" IS NULL","rows":[[6,"Hierarchy","mode-hierarchy","","",0,"","",false,"",true,true,10,"none",{"text":"a3541ad6-6075-5fdf-a962-03aea8c57194"},null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.172137Z"},10,"mode-hierarchy",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"organizationsFields_602a1da"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.path ='mode-legacy') AND \"organization\".\"deleted_at\" IS NULL","rows":[[5,"Legacy","mode-legacy","","",0,"","",false,"",true,false,9,"none",{"text":"5cf38e5f-d2ec-504e-a491-936ea4116a89"},null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.171385Z"},9,"mode-legacy",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"organizationsFields_602a1da"},
{"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%mode-%' OR LOWER(organization.path) like '%mode-%') AND \"organization\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%mode-%' OR LOWER(organization.path) like '%mode-%') AND \"organization\".\"deleted_at\" IS NULL ORDER BY CASE WHEN LOWER(organization.path) = 'mode-' THEN 0 WHEN LOWER(organization.path) LIKE 'mode-%' THEN 1 WHEN LOWER(organization.name) = 'mode-' THEN 2 WHEN LOWER(organization.name) LIKE 'mode-%' THEN 3 ELSE 4 END , \"id\" asc LIMIT 20","rows":[[5,"Legacy","mode-legacy","","",0,"","",false,"",true,false,9,"none",{"text":"5cf38e5f-d2ec-504e-a491-936ea4116a89"},null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.171385Z"},9,"mode-legacy",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"organizationsFields_602a1da"},
{"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%mode-%' OR LOWER(organization.path) like '%mode-%') AND \"organization\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%mode-%' OR LOWER(organization.path) like '%mode-%') AND \"organization\".\"deleted_at\" IS NULL ORDER BY CASE WHEN LOWER(organization.path) = 'mode-' THEN 0 WHEN LOWER(organization.path) LIKE 'mode-%' THEN 1 WHEN LOWER(organization.name) = 'mode-' THEN 2 WHEN LOWER(organization.name) LIKE 'mode-%' THEN 3 ELSE 4 END , \"id\" asc LIMIT 20","rows":[[6,"Hierarchy","mode-hierarchy","","",0,"","",false,"",true,true,10,"none",{"text":"a3541ad6-6075-5fdf-a962-03aea8c57194"},null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.172137Z"},10,"mode-hierarchy",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"organizationsFields_602a1da"},
{"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 15) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%mode-%' OR LOWER(organization.path) like '%mode-%') AND \"organization\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 15) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%mode-%' OR LOWER(organization.path) like '%mode-%') AND \"organization\".\"deleted_at\" IS NULL ORDER BY CASE WHEN LOWER(organization.path) = 'mode-' THEN 0 WHEN LOWER(organization.path) LIKE 'mode-%' THEN 1 WHEN LOWER(organization.name) = 'mode-' THEN 2 WHEN LOWER(organization.name) LIKE 'mode-%' THEN 3 ELSE 4 END , \"organization\".\"id\" ASC LIMIT 20","rows":[[5,"Legacy","mode-legacy","","",0,"","",false,"",9,"none",{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.171385Z"},{"text":"5cf38e5f-d2ec-504e-a491-936ea4116a89"},true,false,null,"admin",9,"mode-legacy",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"organizationsFields_f192896"},
{"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 15) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%mode-%' OR LOWER(organization.path) like '%mode-%') AND \"organization\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 15) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%mode-%' OR LOWER(organization.path) like '%mode-%') AND \"organization\".\"deleted_at\" IS NULL ORDER BY CASE WHEN LOWER(organization.path) = 'mode-' THEN 0 WHEN LOWER(organization.path) LIKE 'mode-%' THEN 1 WHEN LOWER(organization.name) = 'mode-' THEN 2 WHEN LOWER(organization.name) LIKE 'mode-%' THEN 3 ELSE 4 END , \"organization\".\"id\" ASC LIMIT 20","rows":[[6,"Hierarchy","mode-hierarchy","","",0,"","",false,"",10,"none",{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.172137Z"},{"text":"a3541ad6-6075-5fdf-a962-03aea8c57194"},true,true,null,"admin",10,"mode-hierarchy",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.169402Z"},{"time":"2026-11-04T17:38:18.169402Z"}]],"columns_ref":"organizationsFields_f192896"}
]`,
		},
		"TestOrganizationStore_SearchFiltersByModeAndActiveState": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'legacy-search', 'legacy-search', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'e78784b2-690b-500b-bdb6-2ab1149ab46e', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[11,"none",null,{"time":"2026-11-04T17:38:18.291514Z"},{"time":"2026-11-04T17:38:18.291514Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'legacy-search', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[15,null,null,{"time":"2026-11-04T17:38:18.291514Z"},{"time":"2026-11-04T17:38:18.291514Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'legacy-search', \"path\" = 'legacy-search', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 15, \"verify_status\" = 'none', \"uuid\" = 'e78784b2-690b-500b-bdb6-2ab1149ab46e', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 11)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'hierarchy-search', 'hierarchy-search', '', '', 0, '', '', FALSE, '', TRUE, TRUE, 0, DEFAULT, '64ece4b8-e704-56d0-8da4-3312c68fd985', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[12,"none",null,{"time":"2026-11-04T17:38:18.291514Z"},{"time":"2026-11-04T17:38:18.291514Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'hierarchy-search', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[16,null,null,{"time":"2026-11-04T17:38:18.291514Z"},{"time":"2026-11-04T17:38:18.291514Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'hierarchy-search', \"path\" = 'hierarchy-search', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = TRUE, \"namespace_id\" = 16, \"verify_status\" = 'none', \"uuid\" = '64ece4b8-e704-56d0-8da4-3312c68fd985', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 12)","affected":1},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectOrganizations_583b8b4"},
{"rows":[[11,"legacy-search","legacy-search","","",0,"","",false,"",true,false,15,"none",{"text":"e78784b2-690b-500b-bdb6-2ab1149ab46e"},null,{"time":"2026-11-04T17:38:18.291514Z"},{"time":"2026-11-04T17:38:18.293665Z"},15,"legacy-search",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.291514Z"},{"time":"2026-11-04T17:38:18.291514Z"}]],"sql_ref":"selectOrganizations_b013308","columns_ref":"organizationsFields_602a1da"},
{"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"id\" asc LIMIT 10","rows":[[12,"hierarchy-search","hierarchy-search","","",0,"","",false,"",true,true,16,"none",{"text":"64ece4b8-e704-56d0-8da4-3312c68fd985"},null,{"time":"2026-11-04T17:38:18.291514Z"},{"time":"2026-11-04T17:38:18.294574Z"},16,"hierarchy-search",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.291514Z"},{"time":"2026-11-04T17:38:18.291514Z"}]],"columns_ref":"organizationsFields_602a1da"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP WHERE (path = 'legacy-search') AND \"organization\".\"deleted_at\" IS NULL","affected":1},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectOrganizations_583b8b4"},
{"sql_ref":"selectOrganizations_b013308","columns_ref":"organizationsFields_602a1da"}
]`,
		},
		"TestOrganizationStore_SearchOrderCaseInsensitive": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'display', 'SSS-Exact', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '4bf174bc-2827-5720-ad6f-d827f46c6a52', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[14,"none",null,{"time":"2026-11-04T17:38:18.367156Z"},{"time":"2026-11-04T17:38:18.367156Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'SSS-Exact', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[18,null,null,{"time":"2026-11-04T17:38:18.367156Z"},{"time":"2026-11-04T17:38:18.367156Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'display', \"path\" = 'SSS-Exact', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 18, \"verify_status\" = 'none', \"uuid\" = '4bf174bc-2827-5720-ad6f-d827f46c6a52', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 14)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'sss', 'other', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '865c1680-6e22-57a5-af89-6c5196981779', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[15,"none",null,{"time":"2026-11-04T17:38:18.367156Z"},{"time":"2026-11-04T17:38:18.367156Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'other', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[19,null,null,{"time":"2026-11-04T17:38:18.367156Z"},{"time":"2026-11-04T17:38:18.367156Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'sss', \"path\" = 'other', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 19, \"verify_status\" = 'none', \"uuid\" = '865c1680-6e22-57a5-af89-6c5196981779', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 15)","affected":1},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%sss-exact%' OR LOWER(organization.path) like '%sss-exact%') AND \"organization\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%sss-exact%' OR LOWER(organization.path) like '%sss-exact%') AND \"organization\".\"deleted_at\" IS NULL ORDER BY CASE WHEN LOWER(organization.path) = 'sss-exact' THEN 0 WHEN LOWER(organization.path) LIKE 'sss-exact%' THEN 1 WHEN LOWER(organization.name) = 'sss-exact' THEN 2 WHEN LOWER(organization.name) LIKE 'sss-exact%' THEN 3 ELSE 4 END , \"id\" asc LIMIT 10","rows":[[14,"display","SSS-Exact","","",0,"","",false,"",true,false,18,"none",{"text":"4bf174bc-2827-5720-ad6f-d827f46c6a52"},null,{"time":"2026-11-04T17:38:18.367156Z"},{"time":"2026-11-04T17:38:18.369504Z"},18,"SSS-Exact",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.367156Z"},{"time":"2026-11-04T17:38:18.367156Z"}]],"columns_ref":"organizationsFields_602a1da"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectOrganizations_c86fd04"},
{"sql_ref":"selectOrganizations_3d5c10c","columns_ref":"organizationsFields_602a1da","rows":[
  [14,"display","SSS-Exact","","",0,"","",false,"",true,false,18,"none",{"text":"4bf174bc-2827-5720-ad6f-d827f46c6a52"},null,{"time":"2026-11-04T17:38:18.367156Z"},{"time":"2026-11-04T17:38:18.369504Z"},18,"SSS-Exact",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.367156Z"},{"time":"2026-11-04T17:38:18.367156Z"}],
  [15,"sss","other","","",0,"","",false,"",true,false,19,"none",{"text":"865c1680-6e22-57a5-af89-6c5196981779"},null,{"time":"2026-11-04T17:38:18.367156Z"},{"time":"2026-11-04T17:38:18.370528Z"},19,"other",0,"organization",false,null,null,{"time":"2026-11-04T17:38:18.367156Z"},{"time":"2026-11-04T17:38:18.367156Z"}]
]}
]`,
		},
		"TestOrganizationStore_Tags": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_org_nickname', 'tag_org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '79a5a5b1-f2dc-59ca-a9c5-a9479feb7e1c', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[13,"none",null,{"time":"2026-11-04T17:38:18.321213Z"},{"time":"2026-11-04T17:38:18.321213Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_org', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[17,null,null,{"time":"2026-11-04T17:38:18.321213Z"},{"time":"2026-11-04T17:38:18.321213Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'tag_org_nickname', \"path\" = 'tag_org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 17, \"verify_status\" = 'none', \"uuid\" = '79a5a5b1-f2dc-59ca-a9c5-a9479feb7e1c', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 13)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'tag_org') AND \"organization\".\"deleted_at\" IS NULL","rows":[[13,"tag_org_nickname","tag_org","","",0,"","",false,"",true,false,17,"none",{"text":"79a5a5b1-f2dc-59ca-a9c5-a9479feb7e1c"},null,{"time":"2026-11-04T17:38:18.321213Z"},{"time":"2026-11-04T17:38:18.323357Z"}]],"columns_ref":"organizationsFields_816a592"},
{"rows":[[294,"internet","industry","industry","organization",true,"互联网","org_industry_internet",{"time":"2026-11-04T17:38:06.985126Z"},{"time":"2026-11-04T17:38:06.985126Z"}]],"sql_ref":"selectTags_93a75f3","columns_ref":"tagsFields_e59c01e"},
{"rows":[[295,"finance","industry","industry","organization",true,"金融","org_industry_finance",{"time":"2026-11-04T17:38:06.985854Z"},{"time":"2026-11-04T17:38:06.985854Z"}]],"sql_ref":"selectTags_b0e6683","columns_ref":"tagsFields_e59c01e"},
{"tx":"begin"},
{"affected":0,"sql_ref":"deleteOrganizationTags_75c1433"},
{"sql":"INSERT INTO \"organization_tags\" (\"id\", \"organization_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 13, 294, DEFAULT, DEFAULT), (DEFAULT, 13, 295, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[
  [1,{"time":"2026-11-04T17:38:18.321213Z"},{"time":"2026-11-04T17:38:18.321213Z"}],
  [2,{"time":"2026-11-04T17:38:18.321213Z"},{"time":"2026-11-04T17:38:18.321213Z"}]
]},
{"tx":"commit"},
{"sql_ref":"selectTags_5eb2985","columns_ref":"tagsFields_e59c01e","rows":[
  [294,"internet","industry","industry","organization",true,"互联网","org_industry_internet",{"time":"2026-11-04T17:38:06.985126Z"},{"time":"2026-11-04T17:38:06.985126Z"}],
  [295,"finance","industry","industry","organization",true,"金融","org_industry_finance",{"time":"2026-11-04T17:38:06.985854Z"},{"time":"2026-11-04T17:38:06.985854Z"}]
]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (name = 'healthcare' AND category = 'industry' AND scope = 'organization')","rows":[[296,"healthcare","industry","industry","organization",true,"医疗健康","org_industry_healthcare",{"time":"2026-11-04T17:38:06.986716Z"},{"time":"2026-11-04T17:38:06.986716Z"}]],"columns_ref":"tagsFields_e59c01e"},
{"tx":"begin"},
{"affected":2,"sql_ref":"deleteOrganizationTags_75c1433"},
{"sql":"INSERT INTO \"organization_tags\" (\"id\", \"organization_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 13, 296, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:38:18.321213Z"},{"time":"2026-11-04T17:38:18.321213Z"}]]},
{"tx":"commit"},
{"rows":[[296,"healthcare","industry","industry","organization",true,"医疗健康","org_industry_healthcare",{"time":"2026-11-04T17:38:06.986716Z"},{"time":"2026-11-04T17:38:06.986716Z"}]],"sql_ref":"selectTags_5eb2985","columns_ref":"tagsFields_e59c01e"},
{"tx":"begin"},
{"affected":1,"sql_ref":"deleteOrganizationTags_75c1433"},
{"tx":"commit"},
{"sql_ref":"selectTags_5eb2985","columns_ref":"tagsFields_e59c01e"}
]`,
		},
		"TestOrganization_CreateWithForceDelete": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'o1_nickname', 'o1', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '00000000-0000-0000-0000-000000000000', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[7,"none",null,{"time":"2026-11-04T17:38:18.20314Z"},{"time":"2026-11-04T17:38:18.20314Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'o1', 0, 'organization', FALSE, '{{timestamp}}', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"uuid\", \"created_at\", \"updated_at\"","columns":["id","uuid","created_at","updated_at"],"rows":[[11,null,{"time":"2026-11-04T17:38:18.20314Z"},{"time":"2026-11-04T17:38:18.20314Z"}]]},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'o1_nickname', \"path\" = 'o1', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 11, \"verify_status\" = 'none', \"uuid\" = '00000000-0000-0000-0000-000000000000', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 7)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[7,"o1_nickname","o1","","",0,"","",false,"",true,false,11,"none",{"text":"00000000-0000-0000-0000-000000000000"},null,{"time":"2026-11-04T17:38:18.20314Z"},{"time":"2026-11-04T17:38:18.205201Z"}]],"sql_ref":"selectOrganizations_2403983","columns_ref":"organizationsFields_816a592"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 11) FOR UPDATE","rows":[[11,"o1",0,"organization",false,{"time":"2026-11-04T17:38:18.203951Z"},null,{"time":"2026-11-04T17:38:18.20314Z"},{"time":"2026-11-04T17:38:18.20314Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"sql_ref":"selectRepositories_9651e15"},
{"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 7)","affected":0},
{"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 7 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL","affected":0},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 7 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL","affected":1},
{"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (7) ORDER BY organization.id ASC","rows":[[7,"00000000-0000-0000-0000-000000000000",""]],"columns_ref":"statementFields_32e160f"},
{"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (7) ORDER BY member.organization_id ASC, app_user.uuid ASC","columns":["organization_id","user_uuid"]},
{"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (7)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectOrganizations_0fec440"},
{"sql_ref":"selectOrganizations_7e3e6fe","columns_ref":"organizationsFields_602a1da"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('o1')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'o1') DESC, namespace.id ASC LIMIT 1","columns_ref":"namespacesFields_5ba20a5"}
]`,
		},
		"TestOrgStore_DeleteOwnedRepositories": {
			"default": `[
{"tx":"begin"},
{"rows":[[48,"none",null,{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'delete-repos', 'delete-repos', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'a61c499f-2c8c-5856-9a7d-e454e9a1701b', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[77,null,null,{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'delete-repos', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'delete-repos', \"path\" = 'delete-repos', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 77, \"verify_status\" = 'none', \"uuid\" = 'a61c499f-2c8c-5856-9a7d-e454e9a1701b', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 48)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.600085+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[49,"none",null,{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'delete-repos-similar', 'delete-repos-similar', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '460fbe0d-fd65-5846-963d-516d51d9d265', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[78,null,null,{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'delete-repos-similar', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'delete-repos-similar', \"path\" = 'delete-repos-similar', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 78, \"verify_status\" = 'none', \"uuid\" = '460fbe0d-fd65-5846-963d-516d51d9d265', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 49)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.601024+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[77,"delete-repos",0,"organization",false,null,null,{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql_ref":"selectNamespaces_87ab761","columns_ref":"namespacesFields_8857af1"},
{"rows":[[22,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'delete-repos/model', 'models_delete-repos/model', 'model', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","columns_ref":"repositoriesFields_24577f2"},
{"rows":[[77,"delete-repos",0,"organization",false,null,null,{"clock_offset_us":-19521},{"clock_offset_us":-19521},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_06f5220","columns_ref":"namespacesFields_5ba20a5"},
{"rows":[[48,"delete-repos","delete-repos","","",0,"","",false,"",true,false,77,"none",{"bytes":"YTYxYzQ5OWYtMmM4Yy01ODU2LTlhN2QtZTQ1NGU5YTE3MDFi"},null,{"clock_offset_us":-19521},{"time":"2026-11-13T15:40:24.600085Z"}]],"sql_ref":"selectOrganizations_c94b7b0","columns_ref":"organizationsFields_816a592"},
{"tx":"commit"},
{"columns":["id","created_at","updated_at"],"rows":[[11,{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"INSERT INTO \"models\" (\"id\", \"repository_id\", \"last_updated_at\", \"base_model\", \"report_url\", \"medium_risk_count\", \"high_risk_count\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 22, '0001-01-01 00:00:00+00:00', '', '', 0, 0, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"begin"},
{"rows":[[77,"delete-repos",0,"organization",false,null,null,{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql_ref":"selectNamespaces_87ab761","columns_ref":"namespacesFields_8857af1"},
{"rows":[[23,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'delete-repos/dataset', 'datasets_delete-repos/dataset', 'dataset', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'dataset', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","columns_ref":"repositoriesFields_24577f2"},
{"rows":[[77,"delete-repos",0,"organization",false,null,null,{"clock_offset_us":-19521},{"clock_offset_us":-19521},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_06f5220","columns_ref":"namespacesFields_5ba20a5"},
{"rows":[[48,"delete-repos","delete-repos","","",0,"","",false,"",true,false,77,"none",{"bytes":"YTYxYzQ5OWYtMmM4Yy01ODU2LTlhN2QtZTQ1NGU5YTE3MDFi"},null,{"clock_offset_us":-19521},{"time":"2026-11-13T15:40:24.600085Z"}]],"sql_ref":"selectOrganizations_c94b7b0","columns_ref":"organizationsFields_816a592"},
{"tx":"commit"},
{"columns":["id","dataset_type","forked","status","created_at","updated_at"],"rows":[[2,"normal",false,"normal",{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"INSERT INTO \"datasets\" (\"id\", \"repository_id\", \"last_updated_at\", \"dataset_type\", \"related_dataset_id\", \"price\", \"forked\", \"status\", \"current_application_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 23, '{{timestamp}}', DEFAULT, 0, 0, DEFAULT, DEFAULT, 0, DEFAULT, DEFAULT) RETURNING \"id\", \"dataset_type\", \"forked\", \"status\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.606057+00:00"}]},
{"tx":"begin"},
{"rows":[[78,"delete-repos-similar",0,"organization",false,null,null,{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('delete-repos-similar')) ORDER BY deleted_at IS NULL DESC, (path = 'delete-repos-similar') DESC, id ASC LIMIT 1 FOR KEY SHARE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id","description","pending_publish","labels","license","compliance_status","commercial_permission","readme","likes","download_count","http_clone_url","ssh_clone_url","source","sync_status","sensitive_check_status","ms_path","csg_path","hf_path","github_path","lfs_objects_size","star_count","deleted_at","org_inherit_blocked","xnet_migration_intent","created_at","updated_at"],"rows":[[24,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'delete-repos-similar/keep', 'codes_delete-repos-similar/keep', 'keep', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, 'code', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\""},
{"rows":[[78,"delete-repos-similar",0,"organization",false,null,null,{"clock_offset_us":-19521},{"clock_offset_us":-19521},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('delete-repos-similar')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'delete-repos-similar') DESC, namespace.id ASC LIMIT 1","columns_ref":"namespacesFields_5ba20a5"},
{"rows":[[49,"delete-repos-similar","delete-repos-similar","","",0,"","",false,"",true,false,78,"none",{"bytes":"NDYwZmJlMGQtZmQ2NS01ODQ2LTk2M2QtNTE2ZDUxZDlkMjY1"},null,{"clock_offset_us":-19521},{"time":"2026-11-13T15:40:24.601024Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (namespace_id = 78) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"tx":"commit"},
{"columns":["id","created_at","updated_at"],"rows":[[2,{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"INSERT INTO \"codes\" (\"id\", \"repository_id\", \"last_updated_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 24, '0001-01-01 00:00:00+00:00', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\""},
{"tx":"begin"},
{"rows":[[48,"delete-repos","delete-repos","","",0,"","",false,"",true,false,77,"none",{"bytes":"YTYxYzQ5OWYtMmM4Yy01ODU2LTlhN2QtZTQ1NGU5YTE3MDFi"},null,{"clock_offset_us":-19521},{"time":"2026-11-13T15:40:24.600085Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'delete-repos' AND organization.is_hierarchical = FALSE) ORDER BY organization.deleted_at IS NULL DESC, organization.id DESC LIMIT 1 FOR UPDATE","columns_ref":"organizationsFields_816a592"},
{"rows":[[77,"delete-repos",0,"organization",false,null,null,{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 77) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE ((path LIKE 'delete-repos/%' ESCAPE '\\')) AND \"repository\".\"deleted_at\" IS NULL","rows":[
  [23],
  [22]
]},
{"sql":"SELECT \"repository\".\"id\", \"repository\".\"user_id\", \"repository\".\"path\", \"repository\".\"git_path\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\", \"repository\".\"private\", \"repository\".\"pending_publish\", \"repository\".\"labels\", \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\", \"repository\".\"readme\", \"repository\".\"default_branch\", \"repository\".\"likes\", \"repository\".\"download_count\", \"repository\".\"repository_type\", \"repository\".\"http_clone_url\", \"repository\".\"ssh_clone_url\", \"repository\".\"source\", \"repository\".\"sync_status\", \"repository\".\"sensitive_check_status\", \"repository\".\"ms_path\", \"repository\".\"csg_path\", \"repository\".\"hf_path\", \"repository\".\"github_path\", \"repository\".\"lfs_objects_size\", \"repository\".\"star_count\", \"repository\".\"deleted_at\", \"repository\".\"migrated\", \"repository\".\"hashed\", \"repository\".\"org_inherit_blocked\", \"repository\".\"xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\", \"repository\".\"created_at\", \"repository\".\"updated_at\" FROM \"repositories\" AS \"repository\" WHERE (id IN (23, 22)) AND \"repository\".\"deleted_at\" IS NULL ORDER BY \"id\" ASC FOR UPDATE","columns_ref":"repositoriesFields_acc79fa","rows":[
  [22,0,"delete-repos/model","models_delete-repos/model","model","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"model",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"clock_offset_us":-19521},{"clock_offset_us":-19521}],
  [23,0,"delete-repos/dataset","datasets_delete-repos/dataset","dataset","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"dataset",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"clock_offset_us":-19521},{"clock_offset_us":-19521}]
]},
{"rows":[[77,"delete-repos",0,"organization",{"clock_offset_us":-19521},{"clock_offset_us":-19521},false,null,null,"delete-repos"]],"sql":"WITH \"requested\" (\"path\") AS (VALUES ('delete-repos'::VARCHAR), ('delete-repos'::VARCHAR)) SELECT DISTINCT namespace.*, requested.path AS requested_path FROM \"namespaces\" AS \"namespace\" CROSS JOIN requested WHERE (lower(namespace.path) = lower(requested.path) AND (namespace.path = requested.path OR NOT EXISTS (SELECT 1 FROM namespaces AS other WHERE lower(other.path) = lower(namespace.path) AND other.id <> namespace.id))) ORDER BY \"namespace\".\"id\" ASC","columns_ref":"namespacesFields_14e5703"},
{"rows":[[48,"delete-repos","delete-repos","","",0,"","",false,"",true,false,77,"none",{"bytes":"YTYxYzQ5OWYtMmM4Yy01ODU2LTlhN2QtZTQ1NGU5YTE3MDFi"},null,{"clock_offset_us":-19521},{"time":"2026-11-13T15:40:24.600085Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (namespace_id IN (77)) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (repository_id IN (22, 23)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":2,"sql":"UPDATE \"repositories\" AS \"repository\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id IN (22, 23)) AND \"repository\".\"deleted_at\" IS NULL","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.609756+00:00"}]},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 48)"},
{"affected":0,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 48 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 48 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 77 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (77) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[48,"a61c499f-2c8c-5856-9a7d-e454e9a1701b",""]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (48) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (48) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (48)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[[24,0,"delete-repos-similar/keep","codes_delete-repos-similar/keep","keep","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"code",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"clock_offset_us":-19521},{"clock_offset_us":-19521}]],"sql":"SELECT \"repository\".\"id\", \"repository\".\"user_id\", \"repository\".\"path\", \"repository\".\"git_path\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\", \"repository\".\"private\", \"repository\".\"pending_publish\", \"repository\".\"labels\", \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\", \"repository\".\"readme\", \"repository\".\"default_branch\", \"repository\".\"likes\", \"repository\".\"download_count\", \"repository\".\"repository_type\", \"repository\".\"http_clone_url\", \"repository\".\"ssh_clone_url\", \"repository\".\"source\", \"repository\".\"sync_status\", \"repository\".\"sensitive_check_status\", \"repository\".\"ms_path\", \"repository\".\"csg_path\", \"repository\".\"hf_path\", \"repository\".\"github_path\", \"repository\".\"lfs_objects_size\", \"repository\".\"star_count\", \"repository\".\"deleted_at\", \"repository\".\"migrated\", \"repository\".\"hashed\", \"repository\".\"org_inherit_blocked\", \"repository\".\"xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\", \"repository\".\"created_at\", \"repository\".\"updated_at\" FROM \"repositories\" AS \"repository\" WHERE \"repository\".\"deleted_at\" IS NULL ORDER BY \"id\" ASC","columns_ref":"repositoriesFields_acc79fa"}
]`,
		},
		"TestOrgStore_RecreatedNamespaceAllowsRepositoryCreation": {
			"default": `[
{"tx":"begin"},
{"rows":[[50,"none",null,{"clock_offset_us":-14898},{"clock_offset_us":-14898}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Recreated Org', 'recreated-org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '6e44a937-fee5-5d25-bf1b-5916384f5aa3', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[79,null,null,{"clock_offset_us":-14898},{"clock_offset_us":-14898}]],"sql_ref":"insertNamespaces_f8e9641","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Recreated Org', \"path\" = 'recreated-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 79, \"verify_status\" = 'none', \"uuid\" = '6e44a937-fee5-5d25-bf1b-5916384f5aa3', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 50)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.620338+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[50,"Recreated Org","recreated-org","","",0,"","",false,"",true,false,79,"none",{"bytes":"NmU0NGE5MzctZmVlNS01ZDI1LWJmMWItNTkxNjM4NGY1YWEz"},null,{"clock_offset_us":-14898},{"time":"2026-11-13T15:40:24.620338Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'recreated-org' AND organization.is_hierarchical = FALSE) ORDER BY organization.deleted_at IS NULL DESC, organization.id DESC LIMIT 1 FOR UPDATE","columns_ref":"organizationsFields_816a592"},
{"rows":[[79,"recreated-org",0,"organization",false,null,null,{"clock_offset_us":-14898},{"clock_offset_us":-14898}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 79) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE ((path LIKE 'recreated-org/%' ESCAPE '\\')) AND \"repository\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 50)"},
{"affected":0,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 50 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 50 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 79 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (79) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[50,"6e44a937-fee5-5d25-bf1b-5916384f5aa3",""]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (50) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (50) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (50)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[51,"none",null,{"clock_offset_us":-14898},{"clock_offset_us":-14898}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Recreated Org', 'recreated-org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '34ae2407-44c8-5c3d-823e-0a232a09389c', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[80,null,null,{"clock_offset_us":-14898},{"clock_offset_us":-14898}]],"sql_ref":"insertNamespaces_f8e9641","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Recreated Org', \"path\" = 'recreated-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 80, \"verify_status\" = 'none', \"uuid\" = '34ae2407-44c8-5c3d-823e-0a232a09389c', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 51)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.624654+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[80,"recreated-org",0,"organization",false,null,null,{"clock_offset_us":-14898},{"clock_offset_us":-14898}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('recreated-org')) ORDER BY deleted_at IS NULL DESC, (path = 'recreated-org') DESC, id ASC LIMIT 1 FOR KEY SHARE","columns_ref":"namespacesFields_8857af1"},
{"rows":[[25,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":-14898},{"clock_offset_us":-14898}]],"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'recreated-org/repository', 'models_recreated-org/repository', 'repository', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","columns_ref":"repositoriesFields_24577f2"},
{"rows":[[80,"recreated-org",0,"organization",false,null,null,{"clock_offset_us":-14898},{"clock_offset_us":-14898},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('recreated-org')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'recreated-org') DESC, namespace.id ASC LIMIT 1","columns_ref":"namespacesFields_5ba20a5"},
{"rows":[[51,"Recreated Org","recreated-org","","",0,"","",false,"",true,false,80,"none",{"bytes":"MzRhZTI0MDctNDRjOC01YzNkLTgyM2UtMGEyMzJhMDkzODlj"},null,{"clock_offset_us":-14898},{"time":"2026-11-13T15:40:24.624654Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (namespace_id = 80) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"tx":"commit"}
]`,
		},
		"TestOrganizationStore_CRUD": {
			"default": `[
{"tx":"begin"},
{"rows":[[41,"none",null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'o1_nickname', 'o1', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '851d458a-a81c-5125-af6e-cafd2907a975', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[70,null,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'o1', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'o1_nickname', \"path\" = 'o1', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 70, \"verify_status\" = 'none', \"uuid\" = '851d458a-a81c-5125-af6e-cafd2907a975', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 41)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.541673+00:00"}]},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectOrganizations_0fec440"},
{"rows":[[41,"o1_nickname","o1","","",0,"","",false,"",true,false,70,"none",{"bytes":"ODUxZDQ1OGEtYTgxYy01MTI1LWFmNmUtY2FmZDI5MDdhOTc1"},null,{"clock_offset_us":-21018},{"time":"2026-11-13T15:40:24.541673Z"},70,"o1",0,"organization",false,null,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql_ref":"selectOrganizations_7e3e6fe","columns_ref":"organizationsFields_602a1da"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectOrganizations_7d4a25d"},
{"rows":[[41,"o1_nickname","o1","","",0,"","",false,"",true,false,70,"none",{"bytes":"ODUxZDQ1OGEtYTgxYy01MTI1LWFmNmUtY2FmZDI5MDdhOTc1"},null,{"clock_offset_us":-21018},{"time":"2026-11-13T15:40:24.541673Z"},70,"o1",0,"organization",false,null,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%nickname%' OR LOWER(organization.path) like '%nickname%') AND \"organization\".\"deleted_at\" IS NULL ORDER BY CASE WHEN LOWER(organization.path) = 'nickname' THEN 0 WHEN LOWER(organization.path) LIKE 'nickname%' THEN 1 WHEN LOWER(organization.name) = 'nickname' THEN 2 WHEN LOWER(organization.name) LIKE 'nickname%' THEN 3 ELSE 4 END , \"id\" asc LIMIT 10","columns_ref":"organizationsFields_602a1da"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectOrganizations_7d4a25d"},
{"rows":[],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%nickname%' OR LOWER(organization.path) like '%nickname%') AND \"organization\".\"deleted_at\" IS NULL ORDER BY CASE WHEN LOWER(organization.path) = 'nickname' THEN 0 WHEN LOWER(organization.path) LIKE 'nickname%' THEN 1 WHEN LOWER(organization.name) = 'nickname' THEN 2 WHEN LOWER(organization.name) LIKE 'nickname%' THEN 3 ELSE 4 END , \"id\" asc LIMIT 10 OFFSET 10","columns_ref":"organizationsFields_602a1da"},
{"rows":[[41,"o1_nickname","o1","","",0,"","",false,"",true,false,70,"none",{"bytes":"ODUxZDQ1OGEtYTgxYy01MTI1LWFmNmUtY2FmZDI5MDdhOTc1"},null,{"clock_offset_us":-21018},{"time":"2026-11-13T15:40:24.541673Z"}]],"sql_ref":"selectOrganizations_c21f712","columns_ref":"organizationsFields_816a592"},
{"rows":[[70,"o1",0,"organization",false,null,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (path='o1') AND \"namespace\".\"deleted_at\" IS NULL","columns_ref":"namespacesFields_8857af1"},
{"rows":[[41,"o1_nickname","o1","","",0,"","",false,"",true,false,70,"none",{"bytes":"ODUxZDQ1OGEtYTgxYy01MTI1LWFmNmUtY2FmZDI5MDdhOTc1"},null,{"clock_offset_us":-21018},{"time":"2026-11-13T15:40:24.541673Z"},70,"o1",0,"organization",false,null,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.path ='o1') AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_602a1da"},
{"rows":[[41,"o1_nickname","o1","","",0,"","",false,"",true,false,70,"none",{"bytes":"ODUxZDQ1OGEtYTgxYy01MTI1LWFmNmUtY2FmZDI5MDdhOTc1"},null,{"clock_offset_us":-21018},{"time":"2026-11-13T15:40:24.541673Z"},70,"o1",0,"organization",false,null,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.uuid IN ('851d458a-a81c-5125-af6e-cafd2907a975')) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (organization.is_root = TRUE) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_602a1da"},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path ='o1') AND \"organization\".\"deleted_at\" IS NULL)"},
{"columns":["exists"],"rows":[[false]],"sql":"SELECT EXISTS (SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path ='bar') AND \"organization\".\"deleted_at\" IS NULL)"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'o1_nickname', \"path\" = 'o1', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = 'abc', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"verify_status\" = 'none', \"uuid\" = '851d458a-a81c-5125-af6e-cafd2907a975', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (organization.is_hierarchical = FALSE) AND \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 41)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.545209+00:00"}]},
{"rows":[[41,"o1_nickname","o1","","",0,"abc","",false,"",true,false,70,"none",{"bytes":"ODUxZDQ1OGEtYTgxYy01MTI1LWFmNmUtY2FmZDI5MDdhOTc1"},null,{"clock_offset_us":-21018},{"time":"2026-11-13T15:40:24.545209Z"}]],"sql_ref":"selectOrganizations_c21f712","columns_ref":"organizationsFields_816a592"},
{"rows":[[68,null,"active",null,"none",null,false,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'u1', DEFAULT, '', DEFAULT, '', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"tx":"begin"},
{"rows":[[42,"none",null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'o2_nickname', 'o2', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '00000000-0000-0000-0000-000000000000', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[71,null,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'o2', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'o2_nickname', \"path\" = 'o2', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 71, \"verify_status\" = 'none', \"uuid\" = '00000000-0000-0000-0000-000000000000', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 42)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.546869+00:00"}]},
{"tx":"commit"},
{"rows":[[42,"o2_nickname","o2","","",0,"","",false,"",true,false,71,"none",{"bytes":"MDAwMDAwMDAtMDAwMC0wMDAwLTAwMDAtMDAwMDAwMDAwMDAw"},null,{"clock_offset_us":-21018},{"time":"2026-11-13T15:40:24.546869Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path='o2') AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"rows":[[26,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 41, 321, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'o1_nickname', \"path\" = 'o1', \"git_path\" = '', \"description\" = '', \"user_id\" = 68, \"homepage\" = 'abc', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"verify_status\" = 'none', \"uuid\" = '851d458a-a81c-5125-af6e-cafd2907a975', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (organization.is_hierarchical = FALSE) AND \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 41)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.547558+00:00"}]},
{"columns":["id","created_at","updated_at"],"rows":[[27,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 42, 321, 'read', '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.547309+00:00"}]},
{"columns":["id","name","path","git_path","description","user_id","homepage","logo","verified","org_type","is_root","is_hierarchical","namespace_id","verify_status","uuid","deleted_at","created_at","updated_at","namespace__id","namespace__path","namespace__user_id","namespace__namespace_type","namespace__mirrored","namespace__deleted_at","namespace__uuid","namespace__created_at","namespace__updated_at","user__id","user__git_id","user__name","user__username","user__email","user__password","user__namespace_id","user__uuid","user__account_status","user__status_id","user__reg_provider","user__gender","user__role_mask","user__phone","user__phone_area","user__phone_verified","user__email_verified","user__last_login_at","user__avatar","user__company_verified","user__password_hash","user__homepage","user__bio","user__can_change_user_name","user__verify_status","user__labels","user__deleted_at","user__login_frozen","user__retain_data","user__created_at","user__updated_at"],"rows":[[41,"o1_nickname","o1","","",68,"abc","",false,"",true,false,70,"none",{"bytes":"ODUxZDQ1OGEtYTgxYy01MTI1LWFmNmUtY2FmZDI5MDdhOTc1"},null,{"clock_offset_us":-21018},{"time":"2026-11-13T15:40:24.547558Z"},70,"o1",0,"organization",false,null,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018},68,0,"","u1",null,"",0,"","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"organization\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL JOIN users AS u ON u.id = organization.user_id WHERE (u.username ='u1') AND \"organization\".\"deleted_at\" IS NULL"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectMembers_b929b7e"},
{"rows":[[28,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 41, 68, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectMembers_b929b7e"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:68', 0))"},
{"columns":["id"],"rows":[[41]],"sql":"SELECT \"organization\".\"id\" FROM \"organizations\" AS \"organization\" WHERE (id = 41) AND \"organization\".\"deleted_at\" IS NULL FOR UPDATE"},
{"columns":["exists"],"rows":[[true]],"sql":"SELECT EXISTS (SELECT \"member\".\"id\", \"member\".\"organization_id\", \"member\".\"user_id\", \"member\".\"role\", \"member\".\"deleted_at\", \"member\".\"created_at\", \"member\".\"updated_at\" FROM \"members\" AS \"member\" JOIN users AS target_user ON target_user.id = member.user_id AND target_user.deleted_at IS NULL AND NOT target_user.login_frozen JOIN organizations AS organization ON organization.id = member.organization_id AND organization.deleted_at IS NULL WHERE (member.deleted_at IS NULL) AND (member.role IN ('admin', 'owner')) AND (NOT EXISTS ( SELECT 1 FROM members AS other_member JOIN users AS other_user ON other_user.id = other_member.user_id AND other_user.deleted_at IS NULL AND NOT other_user.login_frozen WHERE other_member.organization_id = member.organization_id AND other_member.user_id <> member.user_id AND other_member.deleted_at IS NULL AND other_member.role IN ('admin', 'owner') )) AND (member.organization_id = 41 AND member.user_id = 68) AND \"member\".\"deleted_at\" IS NULL)"},
{"tx":"rollback"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectMembers_b929b7e"},
{"rows":[[41,"o1_nickname","o1","","",68,"abc","",false,"",70,"none",{"clock_offset_us":-21018},{"time":"2026-11-13T15:40:24.547558Z"},{"bytes":"ODUxZDQ1OGEtYTgxYy01MTI1LWFmNmUtY2FmZDI5MDdhOTc1"},true,false,null,"read",70,"o1",0,"organization",false,null,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 321) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_f192896"},
{"tx":"begin"},
{"rows":[[41,"o1_nickname","o1","","",68,"abc","",false,"",true,false,70,"none",{"bytes":"ODUxZDQ1OGEtYTgxYy01MTI1LWFmNmUtY2FmZDI5MDdhOTc1"},null,{"clock_offset_us":-21018},{"time":"2026-11-13T15:40:24.547558Z"}]],"sql_ref":"selectOrganizations_2403983","columns_ref":"organizationsFields_816a592"},
{"rows":[[70,"o1",0,"organization",false,null,null,{"clock_offset_us":-21018},{"clock_offset_us":-21018}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 70) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql_ref":"selectRepositories_9651e15"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 41)"},
{"affected":2,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 41 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 41 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 70 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (70) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[41,"851d458a-a81c-5125-af6e-cafd2907a975",""]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (41) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[[41,""]],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (41) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (41)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"members\" AS \"member\" WHERE (member.organization_id = 41) AND \"member\".\"deleted_at\" IS NULL"},
{"columns":["exists"],"rows":[[false]],"sql":"SELECT EXISTS (SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path ='foo') AND \"organization\".\"deleted_at\" IS NULL)"}
]`,
		},
		"TestOrganizationStore_CreateWithRelations": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 90001, '', 'atomic-owner', DEFAULT, 'test-password', DEFAULT, '640d8469-c3ce-50cb-9042-5b2e92efb4e0', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[64,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'atomic-owner', 64, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[71,null,null,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 71 WHERE (id = 64 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"users\" AS \"user\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"user\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (username = 'atomic-owner') AND \"user\".\"deleted_at\" IS NULL","rows":[[64,90001,"","atomic-owner",null,"test-password",71,"640d8469-c3ce-50cb-9042-5b2e92efb4e0","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"},71,"atomic-owner",64,"user",false,null,null,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"}]],"columns_ref":"usersFields_c304ed0_personalNamespace"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (64)) AND \"namespace\".\"deleted_at\" IS NULL","rows":[[71,"atomic-owner",64,"user",false,null,null,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (64)) AND \"ur\".\"deleted_at\" IS NULL","columns":["id","user_id","role_code","operator_user_id","created_at","deleted_at"]},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:64', 0))","affected":1},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Atomic Org', 'atomic-org', '', '', 64, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'ffa55090-acb3-5f47-93f8-8df1f0aca09f', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[12,"none",null,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'atomic-org', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[72,null,null,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Atomic Org', \"path\" = 'atomic-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 64, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 72, \"verify_status\" = 'none', \"uuid\" = 'ffa55090-acb3-5f47-93f8-8df1f0aca09f', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 12)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.904451+00:00"}],"affected":1},
{"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 12)","affected":0},
{"sql":"INSERT INTO \"organization_tags\" (\"id\", \"organization_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 12, 201, DEFAULT, DEFAULT), (DEFAULT, 12, 202, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[
  [1,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"}],
  [2,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"}]
]},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 12, 64, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[23,null,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 64) AND \"user\".\"deleted_at\" IS NULL","columns":["uuid"],"rows":[["640d8469-c3ce-50cb-9042-5b2e92efb4e0"]]},
{"tx":"commit"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.path ='atomic-org') AND \"organization\".\"deleted_at\" IS NULL","rows":[[12,"Atomic Org","atomic-org","","",64,"","",false,"",true,false,72,"none",{"text":"ffa55090-acb3-5f47-93f8-8df1f0aca09f"},null,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.904451Z"},72,"atomic-org",0,"organization",false,null,null,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"}]],"columns_ref":"organizationsFields_602a1da"},
{"sql":"SELECT \"member\".\"id\", \"member\".\"organization_id\", \"member\".\"user_id\", \"member\".\"role\", \"member\".\"deleted_at\", \"member\".\"created_at\", \"member\".\"updated_at\" FROM \"members\" AS \"member\" WHERE (organization_id = 12 AND user_id = 64) AND \"member\".\"deleted_at\" IS NULL","columns":["id","organization_id","user_id","role","deleted_at","created_at","updated_at"],"rows":[[23,12,64,"admin",null,{"time":"2026-11-05T13:58:22.899806Z"},{"time":"2026-11-05T13:58:22.899806Z"}]]},
{"sql":"SELECT count(*) FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_tag.organization_id = 12)","columns":["count"],"rows":[[2]]}
]`,
		},
		"TestOrganizationStore_GetUserRootOrganizationsReturnsHierarchyRoots": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock({{unixnano}})","bindings":[{"kind":"unixnano","value":"8030594745194475380"}],"affected":1},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectOrganizations_9d3cf76"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Unit Root user-root-orgs', 'unit-root-user-root-orgs', '', '', 0, '', '', FALSE, '', TRUE, TRUE, 0, DEFAULT, '313b9d2e-9ba7-5597-8828-4b3197587fb2', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[4,"none",null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'unit-root-user-root-orgs', 0, 'organization', FALSE, DEFAULT, '313b9d2e-9ba7-5597-8828-4b3197587fb2', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[59,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"namespace_id\" = 59 WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 4)","affected":1},
{"sql":"INSERT INTO \"organization_units\" (\"id\", \"root_organization_id\", \"organization_id\", \"parent_unit_id\", \"sort_order\", \"created_at\", \"updated_at\", \"deleted_at\") VALUES (DEFAULT, 4, 4, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"parent_unit_id\", \"created_at\", \"updated_at\", \"deleted_at\"","columns":["id","parent_unit_id","created_at","updated_at","deleted_at"],"rows":[[1,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},null]]},
{"sql":"INSERT INTO \"organization_unit_closure\" (\"root_organization_id\", \"ancestor_unit_id\", \"descendant_unit_id\", \"depth\", \"created_at\") VALUES (4, 1, 1, 0, DEFAULT) RETURNING \"created_at\"","columns":["created_at"],"rows":[[{"time":"2026-11-05T13:58:22.799114Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.uuid = '313b9d2e-9ba7-5597-8828-4b3197587fb2') AND \"organization\".\"deleted_at\" IS NULL","rows":[[4,"Unit Root user-root-orgs","unit-root-user-root-orgs","","",0,"","",false,"",true,true,59,"none",{"text":"313b9d2e-9ba7-5597-8828-4b3197587fb2"},null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},59,"unit-root-user-root-orgs",0,"organization",false,null,"313b9d2e-9ba7-5597-8828-4b3197587fb2",{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"organizationsFields_602a1da"},
{"tx":"begin"},
{"columns":["id"],"rows":[[4]],"sql_ref":"selectOrganizations_e28d4c8"},
{"columns":["is_root"],"rows":[[true]],"sql_ref":"selectOrganizations_4b486d8"},
{"sql":"SELECT \"ou\".\"id\" FROM \"organization_units\" AS \"ou\" WHERE (ou.root_organization_id = 4 AND ou.organization_id = 4 AND ou.parent_unit_id IS NULL AND ou.deleted_at IS NULL) AND \"ou\".\"deleted_at\" IS NULL","columns":["id"],"rows":[[1]]},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-root-orgs-research', 'unit-user-root-orgs-research-4c74571f', '', '', 0, '', '', FALSE, '', FALSE, TRUE, 0, DEFAULT, '743243ed-59c0-54c6-88bd-9cc49ff58c2d', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[5,"none",null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'unit-user-root-orgs-research-4c74571f', 0, 'organization', FALSE, DEFAULT, '743243ed-59c0-54c6-88bd-9cc49ff58c2d', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[60,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"namespace_id\" = 60 WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 5)","affected":1},
{"sql":"INSERT INTO \"organization_units\" (\"id\", \"root_organization_id\", \"organization_id\", \"parent_unit_id\", \"sort_order\", \"created_at\", \"updated_at\", \"deleted_at\") VALUES (DEFAULT, 4, 5, 1, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\", \"deleted_at\"","columns":["id","created_at","updated_at","deleted_at"],"rows":[[2,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},null]]},
{"sql":"INSERT INTO \"organization_unit_closure\" (\"root_organization_id\", \"ancestor_unit_id\", \"descendant_unit_id\", \"depth\", \"created_at\") VALUES (4, 2, 2, 0, DEFAULT) RETURNING \"created_at\"","columns":["created_at"],"rows":[[{"time":"2026-11-05T13:58:22.799114Z"}]]},
{"sql":"INSERT INTO organization_unit_closure (root_organization_id, ancestor_unit_id, descendant_unit_id, depth, created_at) SELECT root_organization_id, ancestor_unit_id, 2, depth + 1, CURRENT_TIMESTAMP FROM organization_unit_closure WHERE root_organization_id = 4 AND descendant_unit_id = 1","affected":1},
{"columns":["uuid"],"rows":[[{"text":"313b9d2e-9ba7-5597-8828-4b3197587fb2"}]],"sql_ref":"selectOrganizations_b296969"},
{"tx":"commit"},
{"rows":[[2,4,5,1,1,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},null,"313b9d2e-9ba7-5597-8828-4b3197587fb2","743243ed-59c0-54c6-88bd-9cc49ff58c2d","313b9d2e-9ba7-5597-8828-4b3197587fb2","unit-user-root-orgs-research-4c74571f","user-root-orgs-research","","","","",false,0,"743243ed-59c0-54c6-88bd-9cc49ff58c2d",1]],"sql_ref":"selectOrganizationUnits_123f57b","columns_ref":"organizationUnitsFields_9cbfca6"},
{"tx":"begin"},
{"columns":["id"],"rows":[[4]],"sql_ref":"selectOrganizations_e28d4c8"},
{"columns":["is_root"],"rows":[[true]],"sql_ref":"selectOrganizations_4b486d8"},
{"sql":"SELECT \"ou\".\"id\", \"ou\".\"root_organization_id\", \"ou\".\"organization_id\", \"ou\".\"parent_unit_id\", \"ou\".\"sort_order\", \"ou\".\"created_at\", \"ou\".\"updated_at\", \"ou\".\"deleted_at\" FROM \"organization_units\" AS \"ou\" JOIN organizations AS parent_organization ON parent_organization.id = ou.organization_id AND parent_organization.is_hierarchical = TRUE AND parent_organization.deleted_at IS NULL WHERE (parent_organization.uuid = '743243ed-59c0-54c6-88bd-9cc49ff58c2d' AND ou.root_organization_id = 4) AND \"ou\".\"deleted_at\" IS NULL FOR UPDATE","rows":[[2,4,5,1,1,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},null]],"columns_ref":"organizationUnitsFields_4815c4a"},
{"sql":"SELECT COALESCE(MAX(depth), 0) FROM \"organization_unit_closure\" AS \"ouc\" WHERE (root_organization_id = 4 AND descendant_unit_id = 2)","columns":["coalesce"],"rows":[[1]]},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-root-orgs-it', 'unit-user-root-orgs-it-dcf3b5eb', '', '', 0, '', '', FALSE, '', FALSE, TRUE, 0, DEFAULT, '33406b01-170d-51b5-996e-3a843b165baf', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[6,"none",null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'unit-user-root-orgs-it-dcf3b5eb', 0, 'organization', FALSE, DEFAULT, '33406b01-170d-51b5-996e-3a843b165baf', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[61,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"namespace_id\" = 61 WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 6)","affected":1},
{"sql":"INSERT INTO \"organization_units\" (\"id\", \"root_organization_id\", \"organization_id\", \"parent_unit_id\", \"sort_order\", \"created_at\", \"updated_at\", \"deleted_at\") VALUES (DEFAULT, 4, 6, 2, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\", \"deleted_at\"","columns":["id","created_at","updated_at","deleted_at"],"rows":[[3,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},null]]},
{"sql":"INSERT INTO \"organization_unit_closure\" (\"root_organization_id\", \"ancestor_unit_id\", \"descendant_unit_id\", \"depth\", \"created_at\") VALUES (4, 3, 3, 0, DEFAULT) RETURNING \"created_at\"","columns":["created_at"],"rows":[[{"time":"2026-11-05T13:58:22.799114Z"}]]},
{"sql":"INSERT INTO organization_unit_closure (root_organization_id, ancestor_unit_id, descendant_unit_id, depth, created_at) SELECT root_organization_id, ancestor_unit_id, 3, depth + 1, CURRENT_TIMESTAMP FROM organization_unit_closure WHERE root_organization_id = 4 AND descendant_unit_id = 2","affected":2},
{"tx":"commit"},
{"rows":[[3,4,6,2,1,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},null,"313b9d2e-9ba7-5597-8828-4b3197587fb2","33406b01-170d-51b5-996e-3a843b165baf","743243ed-59c0-54c6-88bd-9cc49ff58c2d","unit-user-root-orgs-it-dcf3b5eb","user-root-orgs-it","","","","",false,0,"33406b01-170d-51b5-996e-3a843b165baf",2]],"sql_ref":"selectOrganizationUnits_d9fd9bb","columns_ref":"organizationUnitsFields_9cbfca6"},
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user-root-orgs-a', 'user-root-orgs-a@example.com', 'test-password', DEFAULT, '399e2d45-9747-5b20-9899-78be59c02138', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[57,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-root-orgs-a', 57, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[62,null,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 62 WHERE (id = 57 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user-root-orgs-b', 'user-root-orgs-b@example.com', 'test-password', DEFAULT, '34118fff-8f8d-552b-8ec0-7a48b4bd537e', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[58,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-root-orgs-b', 58, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[63,null,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 63 WHERE (id = 58 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user-root-orgs-c', 'user-root-orgs-c@example.com', 'test-password', DEFAULT, '0c0f9b1d-2fbb-584a-9862-85ccd452665f', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[59,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-root-orgs-c', 59, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[64,null,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 64 WHERE (id = 59 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user-root-orgs-d', 'user-root-orgs-d@example.com', 'test-password', DEFAULT, '0de4f36f-d02c-5a9a-bc0d-39a88d0eb3f3', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[60,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"usersFields_c38f2e8"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-root-orgs-d', 60, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[65,null,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 65 WHERE (id = 60 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Legacy organization', 'user-root-orgs-legacy', '', '', 57, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'db7f289c-89e0-5f66-9637-36927e79591f', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[7,"none",null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-root-orgs-legacy', 0, 'organization', FALSE, DEFAULT, 'db7f289c-89e0-5f66-9637-36927e79591f', DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[66,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Legacy organization', \"path\" = 'user-root-orgs-legacy', \"git_path\" = '', \"description\" = '', \"user_id\" = 57, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 66, \"verify_status\" = 'none', \"uuid\" = 'db7f289c-89e0-5f66-9637-36927e79591f', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 7)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.813171+00:00"}],"affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:57', 0))","affected":1},
{"sql":"SELECT \"organization\".\"id\" FROM \"organizations\" AS \"organization\" WHERE (id = 7) AND \"organization\".\"deleted_at\" IS NULL FOR UPDATE","columns":["id"],"rows":[[7]]},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 7, 57, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[9,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"SELECT \"organization\".\"uuid\" FROM \"organizations\" AS \"organization\" WHERE (id = 7) AND \"organization\".\"deleted_at\" IS NULL","columns":["uuid"],"rows":[[{"text":"db7f289c-89e0-5f66-9637-36927e79591f"}]]},
{"columns":["uuid"],"rows":[["399e2d45-9747-5b20-9899-78be59c02138"]],"sql_ref":"selectUsers_ac65a27"},
{"tx":"commit"},
{"rows":[[2,4,5,1,1,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},null,"313b9d2e-9ba7-5597-8828-4b3197587fb2","743243ed-59c0-54c6-88bd-9cc49ff58c2d","313b9d2e-9ba7-5597-8828-4b3197587fb2","unit-user-root-orgs-research-4c74571f","user-root-orgs-research","","","","",false,0,"743243ed-59c0-54c6-88bd-9cc49ff58c2d",1]],"sql_ref":"selectOrganizationUnits_123f57b","columns_ref":"organizationUnitsFields_9cbfca6"},
{"rows":[[3,4,6,2,1,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},null,"313b9d2e-9ba7-5597-8828-4b3197587fb2","33406b01-170d-51b5-996e-3a843b165baf","743243ed-59c0-54c6-88bd-9cc49ff58c2d","unit-user-root-orgs-it-dcf3b5eb","user-root-orgs-it","","","","",false,0,"33406b01-170d-51b5-996e-3a843b165baf",2]],"sql_ref":"selectOrganizationUnits_d9fd9bb","columns_ref":"organizationUnitsFields_9cbfca6"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:57', 0))","affected":1},
{"columns":["id"],"rows":[[5]],"sql_ref":"selectOrganizations_6019092"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 5, 57, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[10,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"columns":["uuid"],"rows":[[{"text":"743243ed-59c0-54c6-88bd-9cc49ff58c2d"}]],"sql_ref":"selectOrganizations_7423080"},
{"columns":["uuid"],"rows":[["399e2d45-9747-5b20-9899-78be59c02138"]],"sql_ref":"selectUsers_ac65a27"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:58', 0))","affected":1},
{"columns":["id"],"rows":[[6]],"sql_ref":"selectOrganizations_7220335"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 6, 58, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[11,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"columns":["uuid"],"rows":[[{"text":"33406b01-170d-51b5-996e-3a843b165baf"}]],"sql_ref":"selectOrganizations_14f11f4"},
{"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 58) AND \"user\".\"deleted_at\" IS NULL","columns":["uuid"],"rows":[["34118fff-8f8d-552b-8ec0-7a48b4bd537e"]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:59', 0))","affected":1},
{"sql":"SELECT \"organization\".\"id\" FROM \"organizations\" AS \"organization\" WHERE (id = 4) AND \"organization\".\"deleted_at\" IS NULL FOR UPDATE","columns":["id"],"rows":[[4]]},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 4, 59, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[12,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"columns":["uuid"],"rows":[[{"text":"313b9d2e-9ba7-5597-8828-4b3197587fb2"}]],"sql_ref":"selectOrganizations_b296969"},
{"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 59) AND \"user\".\"deleted_at\" IS NULL","columns":["uuid"],"rows":[["0c0f9b1d-2fbb-584a-9862-85ccd452665f"]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:60', 0))","affected":1},
{"columns":["id"],"rows":[[5]],"sql_ref":"selectOrganizations_6019092"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 5, 60, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[13,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"columns":["uuid"],"rows":[[{"text":"743243ed-59c0-54c6-88bd-9cc49ff58c2d"}]],"sql_ref":"selectOrganizations_7423080"},
{"columns":["uuid"],"rows":[["0de4f36f-d02c-5a9a-bc0d-39a88d0eb3f3"]],"sql_ref":"selectUsers_66d6c1f"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:60', 0))","affected":1},
{"columns":["id"],"rows":[[6]],"sql_ref":"selectOrganizations_7220335"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 6, 60, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[14,null,{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"columns":["uuid"],"rows":[[{"text":"33406b01-170d-51b5-996e-3a843b165baf"}]],"sql_ref":"selectOrganizations_14f11f4"},
{"columns":["uuid"],"rows":[["0de4f36f-d02c-5a9a-bc0d-39a88d0eb3f3"]],"sql_ref":"selectUsers_66d6c1f"},
{"tx":"commit"},
{"sql":"SELECT organization.*, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL)AND((EXISTS ( SELECT 1 FROM members AS direct_member WHERE direct_member.organization_id = organization.id AND direct_member.user_id = 57 AND direct_member.deleted_at IS NULL )) OR (EXISTS ( SELECT 1 FROM members AS hierarchy_member INNER JOIN organizations AS hierarchy_member_organization ON hierarchy_member_organization.id = hierarchy_member.organization_id AND hierarchy_member_organization.is_hierarchical = TRUE AND hierarchy_member_organization.deleted_at IS NULL INNER JOIN organization_units AS unit ON unit.organization_id = hierarchy_member.organization_id AND unit.root_organization_id = organization.id AND unit.deleted_at IS NULL WHERE hierarchy_member.user_id = 57 AND hierarchy_member.deleted_at IS NULL ))) AND \"organization\".\"deleted_at\" IS NULL LIMIT 1","rows":[[4,"Unit Root user-root-orgs","unit-root-user-root-orgs","","",0,"","",false,"",59,"none",{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},{"text":"313b9d2e-9ba7-5597-8828-4b3197587fb2"},true,true,null,59,"unit-root-user-root-orgs",0,"organization",false,null,"313b9d2e-9ba7-5597-8828-4b3197587fb2",{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"organizationsFields_bb961e3"},
{"sql":"SELECT organization.*, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL)AND((EXISTS ( SELECT 1 FROM members AS direct_member WHERE direct_member.organization_id = organization.id AND direct_member.user_id = 58 AND direct_member.deleted_at IS NULL )) OR (EXISTS ( SELECT 1 FROM members AS hierarchy_member INNER JOIN organizations AS hierarchy_member_organization ON hierarchy_member_organization.id = hierarchy_member.organization_id AND hierarchy_member_organization.is_hierarchical = TRUE AND hierarchy_member_organization.deleted_at IS NULL INNER JOIN organization_units AS unit ON unit.organization_id = hierarchy_member.organization_id AND unit.root_organization_id = organization.id AND unit.deleted_at IS NULL WHERE hierarchy_member.user_id = 58 AND hierarchy_member.deleted_at IS NULL ))) AND \"organization\".\"deleted_at\" IS NULL LIMIT 1","rows":[[4,"Unit Root user-root-orgs","unit-root-user-root-orgs","","",0,"","",false,"",59,"none",{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},{"text":"313b9d2e-9ba7-5597-8828-4b3197587fb2"},true,true,null,59,"unit-root-user-root-orgs",0,"organization",false,null,"313b9d2e-9ba7-5597-8828-4b3197587fb2",{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"organizationsFields_bb961e3"},
{"sql":"SELECT organization.*, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL)AND((EXISTS ( SELECT 1 FROM members AS direct_member WHERE direct_member.organization_id = organization.id AND direct_member.user_id = 59 AND direct_member.deleted_at IS NULL )) OR (EXISTS ( SELECT 1 FROM members AS hierarchy_member INNER JOIN organizations AS hierarchy_member_organization ON hierarchy_member_organization.id = hierarchy_member.organization_id AND hierarchy_member_organization.is_hierarchical = TRUE AND hierarchy_member_organization.deleted_at IS NULL INNER JOIN organization_units AS unit ON unit.organization_id = hierarchy_member.organization_id AND unit.root_organization_id = organization.id AND unit.deleted_at IS NULL WHERE hierarchy_member.user_id = 59 AND hierarchy_member.deleted_at IS NULL ))) AND \"organization\".\"deleted_at\" IS NULL LIMIT 1","rows":[[4,"Unit Root user-root-orgs","unit-root-user-root-orgs","","",0,"","",false,"",59,"none",{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},{"text":"313b9d2e-9ba7-5597-8828-4b3197587fb2"},true,true,null,59,"unit-root-user-root-orgs",0,"organization",false,null,"313b9d2e-9ba7-5597-8828-4b3197587fb2",{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"organizationsFields_bb961e3"},
{"sql":"SELECT organization.*, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL)AND((EXISTS ( SELECT 1 FROM members AS direct_member WHERE direct_member.organization_id = organization.id AND direct_member.user_id = 60 AND direct_member.deleted_at IS NULL )) OR (EXISTS ( SELECT 1 FROM members AS hierarchy_member INNER JOIN organizations AS hierarchy_member_organization ON hierarchy_member_organization.id = hierarchy_member.organization_id AND hierarchy_member_organization.is_hierarchical = TRUE AND hierarchy_member_organization.deleted_at IS NULL INNER JOIN organization_units AS unit ON unit.organization_id = hierarchy_member.organization_id AND unit.root_organization_id = organization.id AND unit.deleted_at IS NULL WHERE hierarchy_member.user_id = 60 AND hierarchy_member.deleted_at IS NULL ))) AND \"organization\".\"deleted_at\" IS NULL LIMIT 1","rows":[[4,"Unit Root user-root-orgs","unit-root-user-root-orgs","","",0,"","",false,"",59,"none",{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"},{"text":"313b9d2e-9ba7-5597-8828-4b3197587fb2"},true,true,null,59,"unit-root-user-root-orgs",0,"organization",false,null,"313b9d2e-9ba7-5597-8828-4b3197587fb2",{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"organizationsFields_bb961e3"},
{"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 57) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC","rows":[[7,"Legacy organization","user-root-orgs-legacy","","",57,"","",false,"",66,"none",{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.813171Z"},{"text":"db7f289c-89e0-5f66-9637-36927e79591f"},true,false,null,"read",66,"user-root-orgs-legacy",0,"organization",false,null,"db7f289c-89e0-5f66-9637-36927e79591f",{"time":"2026-11-05T13:58:22.799114Z"},{"time":"2026-11-05T13:58:22.799114Z"}]],"columns_ref":"organizationsFields_f192896"},
{"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 58) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC","columns_ref":"organizationsFields_f192896"}
]`,
		},
		"TestOrganizationStore_IsLastOrganizationAdmin": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'last-admin-kng', 'last-admin-kng', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '970344bf-a3fe-52f0-a424-8542fc21b6a3', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[8,"none",null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'last-admin-kng', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[67,null,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'last-admin-kng', \"path\" = 'last-admin-kng', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 67, \"verify_status\" = 'none', \"uuid\" = '970344bf-a3fe-52f0-a424-8542fc21b6a3', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 8)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.855084+00:00"}],"affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'last-admin-dep', 'last-admin-dep', '', '', 0, '', '', FALSE, '', TRUE, TRUE, 0, DEFAULT, '62f5005a-9c68-59fc-81c9-9735e5ec82fc', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[9,"none",null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'last-admin-dep', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[68,null,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'last-admin-dep', \"path\" = 'last-admin-dep', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = TRUE, \"namespace_id\" = 68, \"verify_status\" = 'none', \"uuid\" = '62f5005a-9c68-59fc-81c9-9735e5ec82fc', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 9)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.857428+00:00"}],"affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'last-admin-qa', 'last-admin-qa', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'c4925547-ec37-57fd-9f75-f8465b975b24', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[10,"none",null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'last-admin-qa', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[69,null,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'last-admin-qa', \"path\" = 'last-admin-qa', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 69, \"verify_status\" = 'none', \"uuid\" = 'c4925547-ec37-57fd-9f75-f8465b975b24', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 10)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.859735+00:00"}],"affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'last-admin-ci', 'last-admin-ci', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '9632664a-d319-5404-824f-3127ffb46c24', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[11,"none",null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'last-admin-ci', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[70,null,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'last-admin-ci', \"path\" = 'last-admin-ci', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 70, \"verify_status\" = 'none', \"uuid\" = '9632664a-d319-5404-824f-3127ffb46c24', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 11)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.863632+00:00"}],"affected":1},
{"tx":"commit"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'last-admin-test', DEFAULT, 'test-password', DEFAULT, 'dedf25c2-08b7-554b-b3de-7a863b842615', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[61,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'last-admin-backup-one', DEFAULT, 'test-password', DEFAULT, 'e78ef5e8-74cb-5460-9a6f-0a47438a40d9', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[62,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'last-admin-backup-two', DEFAULT, 'test-password', DEFAULT, '55b927f1-03ab-5dda-991a-f0c1dc92a1be', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[63,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 8, 61, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[15,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 8, 62, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[16,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 8, 63, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[17,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 9, 61, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[18,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 9, 62, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[19,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 10, 61, 'write', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[20,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 11, 61, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[21,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectMembers_7fe08df"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectMembers_7fe08df"},
{"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 11, 63, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[22,null,{"time":"2026-11-05T13:58:22.852586Z"},{"time":"2026-11-05T13:58:22.852586Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectMembers_7fe08df"}
]`,
		},
		"TestOrganizationStore_SearchOrder": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'zzz org', 'sss', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'd3963302-0cd5-58e8-90fe-5273a217d53c', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[14,"none",null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'sss', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[75,null,null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'zzz org', \"path\" = 'sss', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 75, \"verify_status\" = 'none', \"uuid\" = 'd3963302-0cd5-58e8-90fe-5273a217d53c', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 14)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.982871+00:00"}],"affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'alpha org', 'sss-team', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '6574c50f-a0a6-51f7-b423-0d711c93c3e8', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[15,"none",null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'sss-team', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[76,null,null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'alpha org', \"path\" = 'sss-team', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 76, \"verify_status\" = 'none', \"uuid\" = '6574c50f-a0a6-51f7-b423-0d711c93c3e8', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 15)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.983961+00:00"}],"affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'sss', 'team-01', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '0ad6d5f5-8238-5f5b-97d3-cc15957b23aa', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[16,"none",null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'team-01', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[77,null,null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'sss', \"path\" = 'team-01', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 77, \"verify_status\" = 'none', \"uuid\" = '0ad6d5f5-8238-5f5b-97d3-cc15957b23aa', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 16)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.984905+00:00"}],"affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'sss group', 'team-02', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '0710ce0b-2c20-56f2-a2a6-e872450c431d', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[17,"none",null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'team-02', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[78,null,null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'sss group', \"path\" = 'team-02', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 78, \"verify_status\" = 'none', \"uuid\" = '0710ce0b-2c20-56f2-a2a6-e872450c431d', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 17)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.985799+00:00"}],"affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'group sss', 'team-03', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'cb7b2b32-d63a-59de-bbfa-b8bc338e8ebb', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[18,"none",null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'team-03', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","rows":[[79,null,null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}]],"columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'group sss', \"path\" = 'team-03', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 79, \"verify_status\" = 'none', \"uuid\" = 'cb7b2b32-d63a-59de-bbfa-b8bc338e8ebb', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 18)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.986661+00:00"}],"affected":1},
{"tx":"commit"},
{"columns":["count"],"rows":[[5]],"sql_ref":"selectOrganizations_c86fd04"},
{"sql_ref":"selectOrganizations_3d5c10c","columns_ref":"organizationsFields_602a1da","rows":[
  [14,"zzz org","sss","","",0,"","",false,"",true,false,75,"none",{"text":"d3963302-0cd5-58e8-90fe-5273a217d53c"},null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.982871Z"},75,"sss",0,"organization",false,null,null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}],
  [15,"alpha org","sss-team","","",0,"","",false,"",true,false,76,"none",{"text":"6574c50f-a0a6-51f7-b423-0d711c93c3e8"},null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.983961Z"},76,"sss-team",0,"organization",false,null,null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}],
  [16,"sss","team-01","","",0,"","",false,"",true,false,77,"none",{"text":"0ad6d5f5-8238-5f5b-97d3-cc15957b23aa"},null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.984905Z"},77,"team-01",0,"organization",false,null,null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}],
  [17,"sss group","team-02","","",0,"","",false,"",true,false,78,"none",{"text":"0710ce0b-2c20-56f2-a2a6-e872450c431d"},null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.985799Z"},78,"team-02",0,"organization",false,null,null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}],
  [18,"group sss","team-03","","",0,"","",false,"",true,false,79,"none",{"text":"cb7b2b32-d63a-59de-bbfa-b8bc338e8ebb"},null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.986661Z"},79,"team-03",0,"organization",false,null,null,{"time":"2026-11-05T13:58:22.980131Z"},{"time":"2026-11-05T13:58:22.980131Z"}]
]}
]`,
		},
		"TestOrganizationStore_SearchUserBelongOrgs/legacy": {
			"default": `[
{"rows":[[69,null,"active",null,"none",null,false,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'belong_user1', DEFAULT, '', DEFAULT, '0152b6f3-ddb0-5e0c-9b70-7613e7a2e024', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"rows":[[70,null,"active",null,"none",null,false,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'belong_user2', DEFAULT, '', DEFAULT, 'c274bcff-ae2c-55b5-a710-3a30ec837a8f', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"tx":"begin"},
{"rows":[[43,"none",null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Belong Org 1', 'belong_org1', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '94d1b02e-d0f7-599f-87cd-bccfdd364816', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[72,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'belong_org1', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Belong Org 1', \"path\" = 'belong_org1', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 72, \"verify_status\" = 'none', \"uuid\" = '94d1b02e-d0f7-599f-87cd-bccfdd364816', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 43)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.56384+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[44,"none",null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Belong Org 2', 'belong_org2', '', '', 0, '', '', FALSE, 'school', TRUE, FALSE, 0, DEFAULT, 'b5520775-1e2e-58e2-adc4-a5978b35aa87', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[73,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'belong_org2', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Belong Org 2', \"path\" = 'belong_org2', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = 'school', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 73, \"verify_status\" = 'none', \"uuid\" = 'b5520775-1e2e-58e2-adc4-a5978b35aa87', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 44)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.564821+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[45,"none",null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Belong Org 3', 'belong_org3', '', '', 69, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '9f40ae5c-3a24-5520-beb1-54cf5a19346b', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[74,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'belong_org3', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Belong Org 3', \"path\" = 'belong_org3', \"git_path\" = '', \"description\" = '', \"user_id\" = 69, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 74, \"verify_status\" = 'none', \"uuid\" = '9f40ae5c-3a24-5520-beb1-54cf5a19346b', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 45)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.565564+00:00"}]},
{"tx":"commit"},
{"rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",true,false,72,"none",{"bytes":"OTRkMWIwMmUtZDBmNy01OTlmLTg3Y2QtYmNjZmRkMzY0ODE2"},null,{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'belong_org1') AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"rows":[[44,"Belong Org 2","belong_org2","","",0,"","",false,"school",true,false,73,"none",{"bytes":"YjU1MjA3NzUtMWUyZS01OGUyLWFkYzQtYTU5NzhiMzVhYTg3"},null,{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.564821Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'belong_org2') AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"rows":[[45,"Belong Org 3","belong_org3","","",69,"","",false,"",true,false,74,"none",{"bytes":"OWY0MGFlNWMtM2EyNC01NTIwLWJlYjEtNTRjZjVhMTkzNDZi"},null,{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.565564Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'belong_org3') AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"rows":[[29,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 43, 69, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"rows":[[30,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 44, 69, 'write', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"rows":[[31,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 43, 70, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectOrganizations_a2c576d"},
{"sql_ref":"selectOrganizations_8a43f9b","columns_ref":"organizationsFields_f192896","rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",72,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"},{"bytes":"OTRkMWIwMmUtZDBmNy01OTlmLTg3Y2QtYmNjZmRkMzY0ODE2"},true,false,null,"admin",72,"belong_org1",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}],[44,"Belong Org 2","belong_org2","","",0,"","",false,"school",73,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.564821Z"},{"bytes":"YjU1MjA3NzUtMWUyZS01OGUyLWFkYzQtYTU5NzhiMzVhYTg3"},true,false,null,"write",73,"belong_org2",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]]},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectOrganizations_48fcd4e"},
{"rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",72,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"},{"bytes":"OTRkMWIwMmUtZDBmNy01OTlmLTg3Y2QtYmNjZmRkMzY0ODE2"},true,false,null,"admin",72,"belong_org1",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql_ref":"selectOrganizations_882a412","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (member.role = 'write') AND \"organization\".\"deleted_at\" IS NULL"},
{"rows":[[44,"Belong Org 2","belong_org2","","",0,"","",false,"school",73,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.564821Z"},{"bytes":"YjU1MjA3NzUtMWUyZS01OGUyLWFkYzQtYTU5NzhiMzVhYTg3"},true,false,null,"write",73,"belong_org2",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (member.role = 'write') AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC LIMIT 10","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 70) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",72,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"},{"bytes":"OTRkMWIwMmUtZDBmNy01OTlmLTg3Y2QtYmNjZmRkMzY0ODE2"},true,false,null,"read",72,"belong_org1",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 70) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC LIMIT 10","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectOrganizations_9470caf"},
{"rows":[],"sql_ref":"selectOrganizations_e727d7c","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (org_type = 'school') AND \"organization\".\"deleted_at\" IS NULL"},
{"rows":[[44,"Belong Org 2","belong_org2","","",0,"","",false,"school",73,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.564821Z"},{"bytes":"YjU1MjA3NzUtMWUyZS01OGUyLWFkYzQtYTU5NzhiMzVhYTg3"},true,false,null,"write",73,"belong_org2",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (org_type = 'school') AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC LIMIT 10","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%org1%' OR LOWER(organization.path) like '%org1%') AND \"organization\".\"deleted_at\" IS NULL"},
{"rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",72,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"},{"bytes":"OTRkMWIwMmUtZDBmNy01OTlmLTg3Y2QtYmNjZmRkMzY0ODE2"},true,false,null,"admin",72,"belong_org1",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%org1%' OR LOWER(organization.path) like '%org1%') AND \"organization\".\"deleted_at\" IS NULL ORDER BY CASE WHEN LOWER(organization.path) = 'org1' THEN 0 WHEN LOWER(organization.path) LIKE 'org1%' THEN 1 WHEN LOWER(organization.name) = 'org1' THEN 2 WHEN LOWER(organization.name) LIKE 'org1%' THEN 3 ELSE 4 END , \"organization\".\"id\" ASC LIMIT 10","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectOrganizations_48fcd4e"},
{"rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",72,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"},{"bytes":"OTRkMWIwMmUtZDBmNy01OTlmLTg3Y2QtYmNjZmRkMzY0ODE2"},true,false,null,"admin",72,"belong_org1",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql_ref":"selectOrganizations_882a412","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectOrganizations_a2c576d"},
{"rows":[[44,"Belong Org 2","belong_org2","","",0,"","",false,"school",73,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.564821Z"},{"bytes":"YjU1MjA3NzUtMWUyZS01OGUyLWFkYzQtYTU5NzhiMzVhYTg3"},true,false,null,"write",73,"belong_org2",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC LIMIT 1 OFFSET 1","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectOrganizations_9470caf"},
{"rows":[],"sql_ref":"selectOrganizations_e727d7c","columns_ref":"organizationsFields_f192896"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:69', 0))"},
{"columns":["id"],"rows":[[44]],"sql":"SELECT \"organization\".\"id\" FROM \"organizations\" AS \"organization\" WHERE (id = 44) AND \"organization\".\"deleted_at\" IS NULL FOR UPDATE"},
{"columns":["exists"],"rows":[[false]],"sql":"SELECT EXISTS (SELECT \"member\".\"id\", \"member\".\"organization_id\", \"member\".\"user_id\", \"member\".\"role\", \"member\".\"deleted_at\", \"member\".\"created_at\", \"member\".\"updated_at\" FROM \"members\" AS \"member\" JOIN users AS target_user ON target_user.id = member.user_id AND target_user.deleted_at IS NULL AND NOT target_user.login_frozen JOIN organizations AS organization ON organization.id = member.organization_id AND organization.deleted_at IS NULL WHERE (member.deleted_at IS NULL) AND (member.role IN ('admin', 'owner')) AND (NOT EXISTS ( SELECT 1 FROM members AS other_member JOIN users AS other_user ON other_user.id = other_member.user_id AND other_user.deleted_at IS NULL AND NOT other_user.login_frozen WHERE other_member.organization_id = member.organization_id AND other_member.user_id <> member.user_id AND other_member.deleted_at IS NULL AND other_member.role IN ('admin', 'owner') )) AND (member.organization_id = 44 AND member.user_id = 69) AND \"member\".\"deleted_at\" IS NULL)"},
{"affected":1,"sql":"DELETE FROM \"members\" AS \"member\" WHERE (organization_id=44 and user_id=69)"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (bound_user_uuid IN (SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 69))) AND (ns_uuid IN (SELECT n.uuid FROM organizations AS o JOIN namespaces AS n ON n.id = o.namespace_id AND n.namespace_type = 'organization' WHERE (o.id = 44))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"columns":["uuid"],"rows":[[{"bytes":"YjU1MjA3NzUtMWUyZS01OGUyLWFkYzQtYTU5NzhiMzVhYTg3"}]],"sql":"SELECT \"organization\".\"uuid\" FROM \"organizations\" AS \"organization\" WHERE (id = 44) AND \"organization\".\"deleted_at\" IS NULL"},
{"columns":["uuid"],"rows":[["0152b6f3-ddb0-5e0c-9b70-7613e7a2e024"]],"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 69)"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectOrganizations_a2c576d"},
{"rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",72,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"},{"bytes":"OTRkMWIwMmUtZDBmNy01OTlmLTg3Y2QtYmNjZmRkMzY0ODE2"},true,false,null,"admin",72,"belong_org1",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql_ref":"selectOrganizations_8a43f9b","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"rows":[],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC LIMIT 10","columns_ref":"organizationsFields_f192896"}
]`,
		},
		"TestOrganizationStore_SearchUserBelongOrgs/hierarchy": {
			"default": `[
{"rows":[[69,null,"active",null,"none",null,false,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'belong_user1', DEFAULT, '', DEFAULT, 'a9dd17b1-078d-5636-9086-6ef8bb99dca3', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"rows":[[70,null,"active",null,"none",null,false,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'belong_user2', DEFAULT, '', DEFAULT, '80f48b41-7b95-5f83-a7b8-2473c521c72b', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"tx":"begin"},
{"rows":[[43,"none",null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Belong Org 1', 'belong_org1', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '82621e81-9cde-51bb-9795-2db210a043ae', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[72,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'belong_org1', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Belong Org 1', \"path\" = 'belong_org1', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 72, \"verify_status\" = 'none', \"uuid\" = '82621e81-9cde-51bb-9795-2db210a043ae', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 43)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.56384+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[44,"none",null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Belong Org 2', 'belong_org2', '', '', 0, '', '', FALSE, 'school', TRUE, FALSE, 0, DEFAULT, 'c8cb3df7-f43e-5b30-b7b4-adf7074e8d6e', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[73,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'belong_org2', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Belong Org 2', \"path\" = 'belong_org2', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = 'school', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 73, \"verify_status\" = 'none', \"uuid\" = 'c8cb3df7-f43e-5b30-b7b4-adf7074e8d6e', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 44)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.564821+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[45,"none",null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Belong Org 3', 'belong_org3', '', '', 69, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '2409ff3c-bcb2-5da6-b75f-59c2fcbf55c5', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[74,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'belong_org3', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Belong Org 3', \"path\" = 'belong_org3', \"git_path\" = '', \"description\" = '', \"user_id\" = 69, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 74, \"verify_status\" = 'none', \"uuid\" = '2409ff3c-bcb2-5da6-b75f-59c2fcbf55c5', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 45)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.565564+00:00"}]},
{"tx":"commit"},
{"rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",true,false,72,"none",{"bytes":"ODI2MjFlODEtOWNkZS01MWJiLTk3OTUtMmRiMjEwYTA0M2Fl"},null,{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'belong_org1') AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"rows":[[44,"Belong Org 2","belong_org2","","",0,"","",false,"school",true,false,73,"none",{"bytes":"YzhjYjNkZjctZjQzZS01YjMwLWI3YjQtYWRmNzA3NGU4ZDZl"},null,{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.564821Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'belong_org2') AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"rows":[[45,"Belong Org 3","belong_org3","","",69,"","",false,"",true,false,74,"none",{"bytes":"MjQwOWZmM2MtYmNiMi01ZGE2LWI3NWYtNTljMmZjYmY1NWM1"},null,{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.565564Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'belong_org3') AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"rows":[[29,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 43, 69, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"rows":[[30,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 44, 69, 'write', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"rows":[[31,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 43, 70, 'read', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectOrganizations_a2c576d"},
{"sql_ref":"selectOrganizations_8a43f9b","columns_ref":"organizationsFields_f192896","rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",72,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"},{"bytes":"ODI2MjFlODEtOWNkZS01MWJiLTk3OTUtMmRiMjEwYTA0M2Fl"},true,false,null,"admin",72,"belong_org1",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}],[44,"Belong Org 2","belong_org2","","",0,"","",false,"school",73,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.564821Z"},{"bytes":"YzhjYjNkZjctZjQzZS01YjMwLWI3YjQtYWRmNzA3NGU4ZDZl"},true,false,null,"write",73,"belong_org2",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]]},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectOrganizations_48fcd4e"},
{"rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",72,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"},{"bytes":"ODI2MjFlODEtOWNkZS01MWJiLTk3OTUtMmRiMjEwYTA0M2Fl"},true,false,null,"admin",72,"belong_org1",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql_ref":"selectOrganizations_882a412","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (member.role = 'write') AND \"organization\".\"deleted_at\" IS NULL"},
{"rows":[[44,"Belong Org 2","belong_org2","","",0,"","",false,"school",73,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.564821Z"},{"bytes":"YzhjYjNkZjctZjQzZS01YjMwLWI3YjQtYWRmNzA3NGU4ZDZl"},true,false,null,"write",73,"belong_org2",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (member.role = 'write') AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC LIMIT 10","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 70) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",72,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"},{"bytes":"ODI2MjFlODEtOWNkZS01MWJiLTk3OTUtMmRiMjEwYTA0M2Fl"},true,false,null,"read",72,"belong_org1",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 70) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC LIMIT 10","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectOrganizations_9470caf"},
{"rows":[],"sql_ref":"selectOrganizations_e727d7c","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (org_type = 'school') AND \"organization\".\"deleted_at\" IS NULL"},
{"rows":[[44,"Belong Org 2","belong_org2","","",0,"","",false,"school",73,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.564821Z"},{"bytes":"YzhjYjNkZjctZjQzZS01YjMwLWI3YjQtYWRmNzA3NGU4ZDZl"},true,false,null,"write",73,"belong_org2",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (org_type = 'school') AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC LIMIT 10","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[1]],"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%org1%' OR LOWER(organization.path) like '%org1%') AND \"organization\".\"deleted_at\" IS NULL"},
{"rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",72,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"},{"bytes":"ODI2MjFlODEtOWNkZS01MWJiLTk3OTUtMmRiMjEwYTA0M2Fl"},true,false,null,"admin",72,"belong_org1",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = FALSE) AND (organization.deleted_at IS NULL) AND (LOWER(organization.name) like '%org1%' OR LOWER(organization.path) like '%org1%') AND \"organization\".\"deleted_at\" IS NULL ORDER BY CASE WHEN LOWER(organization.path) = 'org1' THEN 0 WHEN LOWER(organization.path) LIKE 'org1%' THEN 1 WHEN LOWER(organization.name) = 'org1' THEN 2 WHEN LOWER(organization.name) LIKE 'org1%' THEN 3 ELSE 4 END , \"organization\".\"id\" ASC LIMIT 10","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND (member.role = 'admin') AND \"organization\".\"deleted_at\" IS NULL"},
{"rows":[],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND (member.role = 'admin') AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC LIMIT 10","columns_ref":"organizationsFields_f192896"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:69', 0))"},
{"columns":["id"],"rows":[[44]],"sql":"SELECT \"organization\".\"id\" FROM \"organizations\" AS \"organization\" WHERE (id = 44) AND \"organization\".\"deleted_at\" IS NULL FOR UPDATE"},
{"columns":["exists"],"rows":[[false]],"sql":"SELECT EXISTS (SELECT \"member\".\"id\", \"member\".\"organization_id\", \"member\".\"user_id\", \"member\".\"role\", \"member\".\"deleted_at\", \"member\".\"created_at\", \"member\".\"updated_at\" FROM \"members\" AS \"member\" JOIN users AS target_user ON target_user.id = member.user_id AND target_user.deleted_at IS NULL AND NOT target_user.login_frozen JOIN organizations AS organization ON organization.id = member.organization_id AND organization.deleted_at IS NULL WHERE (member.deleted_at IS NULL) AND (member.role IN ('admin', 'owner')) AND (NOT EXISTS ( SELECT 1 FROM members AS other_member JOIN users AS other_user ON other_user.id = other_member.user_id AND other_user.deleted_at IS NULL AND NOT other_user.login_frozen WHERE other_member.organization_id = member.organization_id AND other_member.user_id <> member.user_id AND other_member.deleted_at IS NULL AND other_member.role IN ('admin', 'owner') )) AND (member.organization_id = 44 AND member.user_id = 69) AND \"member\".\"deleted_at\" IS NULL)"},
{"affected":1,"sql":"DELETE FROM \"members\" AS \"member\" WHERE (organization_id=44 and user_id=69)"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (bound_user_uuid IN (SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 69))) AND (ns_uuid IN (SELECT n.uuid FROM organizations AS o JOIN namespaces AS n ON n.id = o.namespace_id AND n.namespace_type = 'organization' WHERE (o.id = 44))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"columns":["uuid"],"rows":[[{"bytes":"YzhjYjNkZjctZjQzZS01YjMwLWI3YjQtYWRmNzA3NGU4ZDZl"}]],"sql":"SELECT \"organization\".\"uuid\" FROM \"organizations\" AS \"organization\" WHERE (id = 44) AND \"organization\".\"deleted_at\" IS NULL"},
{"columns":["uuid"],"rows":[["a9dd17b1-078d-5636-9086-6ef8bb99dca3"]],"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 69)"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectOrganizations_a2c576d"},
{"rows":[[43,"Belong Org 1","belong_org1","","",0,"","",false,"",72,"none",{"clock_offset_us":-19982},{"time":"2026-11-13T15:40:24.56384Z"},{"bytes":"ODI2MjFlODEtOWNkZS01MWJiLTk3OTUtMmRiMjEwYTA0M2Fl"},true,false,null,"admin",72,"belong_org1",0,"organization",false,null,null,{"clock_offset_us":-19982},{"clock_offset_us":-19982}]],"sql_ref":"selectOrganizations_8a43f9b","columns_ref":"organizationsFields_f192896"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT count(*) FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"rows":[],"sql":"SELECT organization.*, member.role AS role, \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL JOIN members AS member ON member.organization_id = organization.id AND member.deleted_at IS NULL WHERE (member.user_id = 69) AND (organization.is_root = TRUE) AND (organization.is_hierarchical = TRUE) AND (organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"organization\".\"id\" ASC LIMIT 10","columns_ref":"organizationsFields_f192896"}
]`,
		},
		"TestOrganizationUnitStore_DeleteSubtreeRetry": {
			"default": `[
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock({{unixnano}})","bindings":[{"kind":"unixnano","value":"8030594745194475380"}]},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectOrganizations_9d3cf76"},
{"rows":[[52,"none",null,{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Unit Root retained-subtree', 'unit-root-retained-subtree', '', '', 0, '', '', FALSE, '', TRUE, TRUE, 0, DEFAULT, '8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[81,null,{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'unit-root-retained-subtree', 0, 'organization', FALSE, DEFAULT, '8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"namespace_id\" = 81 WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 52)"},
{"columns":["id","parent_unit_id","created_at","updated_at","deleted_at"],"rows":[[30,null,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null]],"sql":"INSERT INTO \"organization_units\" (\"id\", \"root_organization_id\", \"organization_id\", \"parent_unit_id\", \"sort_order\", \"created_at\", \"updated_at\", \"deleted_at\") VALUES (DEFAULT, 52, 52, DEFAULT, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"parent_unit_id\", \"created_at\", \"updated_at\", \"deleted_at\""},
{"columns":["created_at"],"rows":[[{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"organization_unit_closure\" (\"root_organization_id\", \"ancestor_unit_id\", \"descendant_unit_id\", \"depth\", \"created_at\") VALUES (52, 30, 30, 0, DEFAULT) RETURNING \"created_at\""},
{"tx":"commit"},
{"rows":[[52,"Unit Root retained-subtree","unit-root-retained-subtree","","",0,"","",false,"",true,true,81,"none",{"bytes":"OGQyMTgwZmMtNWVjYy01ZTRjLTk2ZDAtNjFiYTVjZDVmYzAz"},null,{"clock_offset_us":-33076},{"clock_offset_us":-33076},81,"unit-root-retained-subtree",0,"organization",false,null,"8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03",{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.uuid = '8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03') AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_602a1da"},
{"tx":"begin"},
{"columns":["id"],"rows":[[52]],"sql_ref":"selectOrganizations_990aabd"},
{"columns":["is_root"],"rows":[[true]],"sql_ref":"selectOrganizations_008c827"},
{"columns":["id"],"rows":[[30]],"sql_ref":"selectOrganizationUnits_be46246"},
{"rows":[[53,"none",null,{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'child', 'unit-child-db87bce4', '', '', 0, '', '', FALSE, '', FALSE, TRUE, 0, DEFAULT, 'ed68537c-39ea-51d9-a9e5-ef4f63041342', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[82,null,{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'unit-child-db87bce4', 0, 'organization', FALSE, DEFAULT, 'ed68537c-39ea-51d9-a9e5-ef4f63041342', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"namespace_id\" = 82 WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 53)"},
{"columns":["id","created_at","updated_at","deleted_at"],"rows":[[31,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null]],"sql":"INSERT INTO \"organization_units\" (\"id\", \"root_organization_id\", \"organization_id\", \"parent_unit_id\", \"sort_order\", \"created_at\", \"updated_at\", \"deleted_at\") VALUES (DEFAULT, 52, 53, 30, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\", \"deleted_at\""},
{"columns":["created_at"],"rows":[[{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"organization_unit_closure\" (\"root_organization_id\", \"ancestor_unit_id\", \"descendant_unit_id\", \"depth\", \"created_at\") VALUES (52, 31, 31, 0, DEFAULT) RETURNING \"created_at\""},
{"affected":1,"sql":"INSERT INTO organization_unit_closure (root_organization_id, ancestor_unit_id, descendant_unit_id, depth, created_at) SELECT root_organization_id, ancestor_unit_id, 31, depth + 1, CURRENT_TIMESTAMP FROM organization_unit_closure WHERE root_organization_id = 52 AND descendant_unit_id = 30"},
{"columns":["uuid"],"rows":[[{"bytes":"OGQyMTgwZmMtNWVjYy01ZTRjLTk2ZDAtNjFiYTVjZDVmYzAz"}]],"sql_ref":"selectOrganizations_8e5890d"},
{"tx":"commit"},
{"rows":[[31,52,53,30,1,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null,"8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","ed68537c-39ea-51d9-a9e5-ef4f63041342","8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","unit-child-db87bce4","child","","","","",false,0,"ed68537c-39ea-51d9-a9e5-ef4f63041342",1]],"sql_ref":"selectOrganizationUnits_363e62c","columns_ref":"organizationUnitsFields_9cbfca6"},
{"tx":"begin"},
{"columns":["id"],"rows":[[52]],"sql_ref":"selectOrganizations_990aabd"},
{"columns":["is_root"],"rows":[[true]],"sql_ref":"selectOrganizations_008c827"},
{"rows":[[31,52,53,30,1,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null]],"sql":"SELECT \"ou\".\"id\", \"ou\".\"root_organization_id\", \"ou\".\"organization_id\", \"ou\".\"parent_unit_id\", \"ou\".\"sort_order\", \"ou\".\"created_at\", \"ou\".\"updated_at\", \"ou\".\"deleted_at\" FROM \"organization_units\" AS \"ou\" JOIN organizations AS parent_organization ON parent_organization.id = ou.organization_id AND parent_organization.is_hierarchical = TRUE AND parent_organization.deleted_at IS NULL WHERE (parent_organization.uuid = 'ed68537c-39ea-51d9-a9e5-ef4f63041342' AND ou.root_organization_id = 52) AND \"ou\".\"deleted_at\" IS NULL FOR UPDATE","columns_ref":"organizationUnitsFields_4815c4a"},
{"columns":["coalesce"],"rows":[[1]],"sql":"SELECT COALESCE(MAX(depth), 0) FROM \"organization_unit_closure\" AS \"ouc\" WHERE (root_organization_id = 52 AND descendant_unit_id = 31)"},
{"rows":[[54,"none",null,{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'grandchild', 'unit-grandchild-787a657e', '', '', 0, '', '', FALSE, '', FALSE, TRUE, 0, DEFAULT, '7b8bd2a4-1a95-5d6e-98c5-3612abb51d05', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[83,null,{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'unit-grandchild-787a657e', 0, 'organization', FALSE, DEFAULT, '7b8bd2a4-1a95-5d6e-98c5-3612abb51d05', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"namespace_id\" = 83 WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 54)"},
{"columns":["id","created_at","updated_at","deleted_at"],"rows":[[32,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null]],"sql":"INSERT INTO \"organization_units\" (\"id\", \"root_organization_id\", \"organization_id\", \"parent_unit_id\", \"sort_order\", \"created_at\", \"updated_at\", \"deleted_at\") VALUES (DEFAULT, 52, 54, 31, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\", \"deleted_at\""},
{"columns":["created_at"],"rows":[[{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"organization_unit_closure\" (\"root_organization_id\", \"ancestor_unit_id\", \"descendant_unit_id\", \"depth\", \"created_at\") VALUES (52, 32, 32, 0, DEFAULT) RETURNING \"created_at\""},
{"affected":2,"sql":"INSERT INTO organization_unit_closure (root_organization_id, ancestor_unit_id, descendant_unit_id, depth, created_at) SELECT root_organization_id, ancestor_unit_id, 32, depth + 1, CURRENT_TIMESTAMP FROM organization_unit_closure WHERE root_organization_id = 52 AND descendant_unit_id = 31"},
{"tx":"commit"},
{"rows":[[32,52,54,31,1,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null,"8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","7b8bd2a4-1a95-5d6e-98c5-3612abb51d05","ed68537c-39ea-51d9-a9e5-ef4f63041342","unit-grandchild-787a657e","grandchild","","","","",false,0,"7b8bd2a4-1a95-5d6e-98c5-3612abb51d05",2]],"sql_ref":"selectOrganizationUnits_f4c16ed","columns_ref":"organizationUnitsFields_9cbfca6"},
{"tx":"begin"},
{"columns":["id"],"rows":[[52]],"sql_ref":"selectOrganizations_990aabd"},
{"columns":["is_root"],"rows":[[true]],"sql_ref":"selectOrganizations_008c827"},
{"columns":["id"],"rows":[[30]],"sql_ref":"selectOrganizationUnits_be46246"},
{"rows":[[55,"none",null,{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'sibling', 'unit-sibling-45a0ef5e', '', '', 0, '', '', FALSE, '', FALSE, TRUE, 0, DEFAULT, '26398733-b491-5cef-bc95-d199f750cf0f', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[84,null,{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'unit-sibling-45a0ef5e', 0, 'organization', FALSE, DEFAULT, '26398733-b491-5cef-bc95-d199f750cf0f', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"namespace_id\" = 84 WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 55)"},
{"columns":["id","created_at","updated_at","deleted_at"],"rows":[[33,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null]],"sql":"INSERT INTO \"organization_units\" (\"id\", \"root_organization_id\", \"organization_id\", \"parent_unit_id\", \"sort_order\", \"created_at\", \"updated_at\", \"deleted_at\") VALUES (DEFAULT, 52, 55, 30, 2, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\", \"deleted_at\""},
{"columns":["created_at"],"rows":[[{"clock_offset_us":-33076}]],"sql":"INSERT INTO \"organization_unit_closure\" (\"root_organization_id\", \"ancestor_unit_id\", \"descendant_unit_id\", \"depth\", \"created_at\") VALUES (52, 33, 33, 0, DEFAULT) RETURNING \"created_at\""},
{"affected":1,"sql":"INSERT INTO organization_unit_closure (root_organization_id, ancestor_unit_id, descendant_unit_id, depth, created_at) SELECT root_organization_id, ancestor_unit_id, 33, depth + 1, CURRENT_TIMESTAMP FROM organization_unit_closure WHERE root_organization_id = 52 AND descendant_unit_id = 30"},
{"columns":["uuid"],"rows":[[{"bytes":"OGQyMTgwZmMtNWVjYy01ZTRjLTk2ZDAtNjFiYTVjZDVmYzAz"}]],"sql_ref":"selectOrganizations_8e5890d"},
{"tx":"commit"},
{"rows":[[33,52,55,30,2,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null,"8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","26398733-b491-5cef-bc95-d199f750cf0f","8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","unit-sibling-45a0ef5e","sibling","","","","",false,0,"26398733-b491-5cef-bc95-d199f750cf0f",1]],"sql_ref":"selectOrganizationUnits_93d68ff","columns_ref":"organizationUnitsFields_9cbfca6"},
{"rows":[[31,52,53,30,1,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null,"8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","ed68537c-39ea-51d9-a9e5-ef4f63041342","8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","unit-child-db87bce4","child","","","","",false,0,"ed68537c-39ea-51d9-a9e5-ef4f63041342",1]],"sql_ref":"selectOrganizationUnits_363e62c","columns_ref":"organizationUnitsFields_9cbfca6"},
{"rows":[[32,52,54,31,1,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null,"8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","7b8bd2a4-1a95-5d6e-98c5-3612abb51d05","ed68537c-39ea-51d9-a9e5-ef4f63041342","unit-grandchild-787a657e","grandchild","","","","",false,0,"7b8bd2a4-1a95-5d6e-98c5-3612abb51d05",2]],"sql_ref":"selectOrganizationUnits_f4c16ed","columns_ref":"organizationUnitsFields_9cbfca6"},
{"tx":"begin"},
{"rows":[[52,"Unit Root retained-subtree","unit-root-retained-subtree","","",0,"","",false,"",true,true,81,"none",{"bytes":"OGQyMTgwZmMtNWVjYy01ZTRjLTk2ZDAtNjFiYTVjZDVmYzAz"},null,{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql_ref":"selectOrganizations_a3da8eb","columns_ref":"organizationsFields_816a592"},
{"rows":[[32,52,54,31,1,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null]],"sql":"SELECT \"ou\".\"id\", \"ou\".\"root_organization_id\", \"ou\".\"organization_id\", \"ou\".\"parent_unit_id\", \"ou\".\"sort_order\", \"ou\".\"created_at\", \"ou\".\"updated_at\", \"ou\".\"deleted_at\" FROM \"organization_units\" AS \"ou\" WHERE (id = 32 AND root_organization_id = 52) FOR UPDATE","columns_ref":"organizationUnitsFields_4815c4a"},
{"columns":["descendant_unit_id"],"rows":[[32]],"sql":"SELECT \"ouc\".\"descendant_unit_id\" FROM \"organization_unit_closure\" AS \"ouc\" WHERE (root_organization_id = 52 AND ancestor_unit_id = 32) ORDER BY \"descendant_unit_id\" ASC"},
{"columns":["id"],"rows":[[32]],"sql":"WITH RECURSIVE subtree AS ( SELECT id FROM organization_units WHERE id = 32 AND root_organization_id = 52 AND deleted_at IS NULL UNION ALL SELECT child.id FROM organization_units AS child JOIN subtree AS parent ON child.parent_unit_id = parent.id WHERE child.root_organization_id = 52 AND child.deleted_at IS NULL ) SELECT id FROM subtree ORDER BY id"},
{"columns":["parent_organization_uuid","child_organization_uuid"],"rows":[["ed68537c-39ea-51d9-a9e5-ef4f63041342","7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]],"sql":"SELECT CAST(COALESCE(parent_organization.uuid, root_organization.uuid) AS TEXT) AS parent_organization_uuid, CAST(child_organization.uuid AS TEXT) AS child_organization_uuid FROM organization_units AS child_unit JOIN organizations AS child_organization ON child_organization.id = child_unit.organization_id JOIN organizations AS root_organization ON root_organization.id = child_unit.root_organization_id LEFT JOIN organization_units AS parent_unit ON parent_unit.id = child_unit.parent_unit_id LEFT JOIN organizations AS parent_organization ON parent_organization.id = parent_unit.organization_id WHERE (child_unit.root_organization_id = 52) AND (child_unit.parent_unit_id IS NOT NULL OR child_unit.organization_id <> child_unit.root_organization_id) AND (child_unit.deleted_at IS NULL) AND (child_organization.deleted_at IS NULL) AND (root_organization.deleted_at IS NULL) AND (parent_unit.id IS NULL OR parent_unit.deleted_at IS NULL) AND (parent_organization.id IS NULL OR parent_organization.deleted_at IS NULL) AND (child_unit.id IN (32)) ORDER BY child_unit.id ASC"},
{"columns":["organization_id"],"rows":[[54]],"sql":"SELECT \"ou\".\"organization_id\" FROM \"organization_units\" AS \"ou\" WHERE (root_organization_id = 52 AND id IN (32)) AND \"ou\".\"deleted_at\" IS NULL"},
{"columns":["uuid"],"rows":[["7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]],"sql":"SELECT CAST(organization.uuid AS TEXT) FROM \"organizations\" AS \"organization\" WHERE (organization.id IN (54) AND organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"id\" ASC"},
{"rows":[[54,"7b8bd2a4-1a95-5d6e-98c5-3612abb51d05","7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]],"sql_ref":"selectStatement_3aa5a16","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[],"sql_ref":"selectStatement_dd22ede"},
{"columns":["id","path","organization_uuid"],"rows":[[83,"unit-grandchild-787a657e","7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]],"sql":"SELECT organization.namespace_id AS id, namespace.path AS path, CAST(organization.uuid AS TEXT) AS organization_uuid FROM \"organizations\" AS \"organization\" JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE (organization.id IN (54) AND organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY namespace.path ASC"},
{"rows":[[83,"unit-grandchild-787a657e",0,"organization",false,null,"7b8bd2a4-1a95-5d6e-98c5-3612abb51d05",{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (path = 'unit-grandchild-787a657e' AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL LIMIT 1 FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE ((path LIKE 'unit-grandchild-787a657e/%' ESCAPE '\\')) AND \"repository\".\"deleted_at\" IS NULL"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT COUNT(DISTINCT member.user_id) FROM \"members\" AS \"member\" WHERE (member.organization_id IN (54) AND member.deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (member.organization_id IN (54) AND member.deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":3,"sql":"DELETE FROM \"organization_unit_closure\" AS \"ouc\" WHERE (root_organization_id = 52) AND (ancestor_unit_id IN (32) OR descendant_unit_id IN (32))"},
{"affected":1,"sql":"UPDATE \"organization_units\" AS \"ou\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (ou.root_organization_id = 52 AND ou.id IN (32) AND ou.deleted_at IS NULL) AND \"ou\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization.id IN (54) AND organization.is_root = FALSE AND organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (namespace.id IN (83) AND namespace.deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (83) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id IN (54))"},
{"columns":["id"],"rows":[[32]],"sql":"WITH RECURSIVE subtree AS ( SELECT id FROM organization_units WHERE id = 32 AND root_organization_id = 52 AND deleted_at IS NOT NULL UNION SELECT child.id FROM organization_units child JOIN subtree parent ON child.parent_unit_id = parent.id WHERE child.root_organization_id = 52 AND child.deleted_at IS NOT NULL ) SELECT id FROM subtree ORDER BY id"},
{"columns":["organization_id"],"rows":[[54]],"sql":"SELECT \"ou\".\"organization_id\" FROM \"organization_units\" AS \"ou\" WHERE (id IN (32)) ORDER BY \"id\" ASC"},
{"columns":["uuid"],"rows":[["7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]],"sql":"SELECT CAST(uuid AS TEXT) FROM \"organizations\" AS \"organization\" WHERE (id IN (54)) ORDER BY \"id\" ASC"},
{"columns":["parent_organization_uuid","child_organization_uuid"],"rows":[["ed68537c-39ea-51d9-a9e5-ef4f63041342","7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]],"sql":"SELECT CAST(COALESCE(parent_organization.uuid, root_organization.uuid) AS TEXT) AS parent_organization_uuid, CAST(child_organization.uuid AS TEXT) AS child_organization_uuid FROM organization_units AS child_unit JOIN organizations AS child_organization ON child_organization.id = child_unit.organization_id JOIN organizations AS root_organization ON root_organization.id = child_unit.root_organization_id LEFT JOIN organization_units AS parent_unit ON parent_unit.id = child_unit.parent_unit_id LEFT JOIN organizations AS parent_organization ON parent_organization.id = parent_unit.organization_id WHERE (child_unit.root_organization_id = 52) AND (child_unit.parent_unit_id IS NOT NULL OR child_unit.organization_id <> child_unit.root_organization_id) AND (child_unit.id IN (32)) ORDER BY child_unit.id ASC"},
{"rows":[[54,"7b8bd2a4-1a95-5d6e-98c5-3612abb51d05","7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]],"sql_ref":"selectStatement_3aa5a16","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[],"sql_ref":"selectStatement_dd22ede"},
{"affected":0,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id IN (SELECT namespace_id FROM organizations WHERE id IN (54)) AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (54)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[52,"Unit Root retained-subtree","unit-root-retained-subtree","","",0,"","",false,"",true,true,81,"none",{"bytes":"OGQyMTgwZmMtNWVjYy01ZTRjLTk2ZDAtNjFiYTVjZDVmYzAz"},null,{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql_ref":"selectOrganizations_a3da8eb","columns_ref":"organizationsFields_816a592"},
{"rows":[[31,52,53,30,1,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null]],"sql_ref":"selectOrganizationUnits_547ea8c","columns_ref":"organizationUnitsFields_4815c4a"},
{"columns":["descendant_unit_id"],"rows":[[31]],"sql":"SELECT \"ouc\".\"descendant_unit_id\" FROM \"organization_unit_closure\" AS \"ouc\" WHERE (root_organization_id = 52 AND ancestor_unit_id = 31) ORDER BY \"descendant_unit_id\" ASC"},
{"columns":["id"],"rows":[[31]],"sql":"WITH RECURSIVE subtree AS ( SELECT id FROM organization_units WHERE id = 31 AND root_organization_id = 52 AND deleted_at IS NULL UNION ALL SELECT child.id FROM organization_units AS child JOIN subtree AS parent ON child.parent_unit_id = parent.id WHERE child.root_organization_id = 52 AND child.deleted_at IS NULL ) SELECT id FROM subtree ORDER BY id"},
{"columns":["parent_organization_uuid","child_organization_uuid"],"rows":[["8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","ed68537c-39ea-51d9-a9e5-ef4f63041342"]],"sql":"SELECT CAST(COALESCE(parent_organization.uuid, root_organization.uuid) AS TEXT) AS parent_organization_uuid, CAST(child_organization.uuid AS TEXT) AS child_organization_uuid FROM organization_units AS child_unit JOIN organizations AS child_organization ON child_organization.id = child_unit.organization_id JOIN organizations AS root_organization ON root_organization.id = child_unit.root_organization_id LEFT JOIN organization_units AS parent_unit ON parent_unit.id = child_unit.parent_unit_id LEFT JOIN organizations AS parent_organization ON parent_organization.id = parent_unit.organization_id WHERE (child_unit.root_organization_id = 52) AND (child_unit.parent_unit_id IS NOT NULL OR child_unit.organization_id <> child_unit.root_organization_id) AND (child_unit.deleted_at IS NULL) AND (child_organization.deleted_at IS NULL) AND (root_organization.deleted_at IS NULL) AND (parent_unit.id IS NULL OR parent_unit.deleted_at IS NULL) AND (parent_organization.id IS NULL OR parent_organization.deleted_at IS NULL) AND (child_unit.id IN (31)) ORDER BY child_unit.id ASC"},
{"columns":["organization_id"],"rows":[[53]],"sql":"SELECT \"ou\".\"organization_id\" FROM \"organization_units\" AS \"ou\" WHERE (root_organization_id = 52 AND id IN (31)) AND \"ou\".\"deleted_at\" IS NULL"},
{"columns":["uuid"],"rows":[["ed68537c-39ea-51d9-a9e5-ef4f63041342"]],"sql":"SELECT CAST(organization.uuid AS TEXT) FROM \"organizations\" AS \"organization\" WHERE (organization.id IN (53) AND organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY \"id\" ASC"},
{"rows":[[53,"ed68537c-39ea-51d9-a9e5-ef4f63041342","ed68537c-39ea-51d9-a9e5-ef4f63041342"]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (53) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (53) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"columns":["id","path","organization_uuid"],"rows":[[82,"unit-child-db87bce4","ed68537c-39ea-51d9-a9e5-ef4f63041342"]],"sql":"SELECT organization.namespace_id AS id, namespace.path AS path, CAST(organization.uuid AS TEXT) AS organization_uuid FROM \"organizations\" AS \"organization\" JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE (organization.id IN (53) AND organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL ORDER BY namespace.path ASC"},
{"rows":[[82,"unit-child-db87bce4",0,"organization",false,null,"ed68537c-39ea-51d9-a9e5-ef4f63041342",{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (path = 'unit-child-db87bce4' AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL LIMIT 1 FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE ((path LIKE 'unit-child-db87bce4/%' ESCAPE '\\')) AND \"repository\".\"deleted_at\" IS NULL"},
{"columns":["count"],"rows":[[0]],"sql":"SELECT COUNT(DISTINCT member.user_id) FROM \"members\" AS \"member\" WHERE (member.organization_id IN (53) AND member.deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (member.organization_id IN (53) AND member.deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":2,"sql":"DELETE FROM \"organization_unit_closure\" AS \"ouc\" WHERE (root_organization_id = 52) AND (ancestor_unit_id IN (31) OR descendant_unit_id IN (31))"},
{"affected":1,"sql":"UPDATE \"organization_units\" AS \"ou\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (ou.root_organization_id = 52 AND ou.id IN (31) AND ou.deleted_at IS NULL) AND \"ou\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization.id IN (53) AND organization.is_root = FALSE AND organization.deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (namespace.id IN (82) AND namespace.deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (82) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id IN (53))"},
{"columns":["id"],"sql_ref":"withStatement_006bcda","rows":[
  [31],
  [32]
]},
{"columns":["organization_id"],"sql":"SELECT \"ou\".\"organization_id\" FROM \"organization_units\" AS \"ou\" WHERE (id IN (31, 32)) ORDER BY \"id\" ASC","rows":[
  [53],
  [54]
]},
{"columns":["uuid"],"sql":"SELECT CAST(uuid AS TEXT) FROM \"organizations\" AS \"organization\" WHERE (id IN (53, 54)) ORDER BY \"id\" ASC","rows":[
  ["ed68537c-39ea-51d9-a9e5-ef4f63041342"],
  ["7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]
]},
{"columns":["parent_organization_uuid","child_organization_uuid"],"sql_ref":"selectStatement_28dd24f","rows":[
  ["8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","ed68537c-39ea-51d9-a9e5-ef4f63041342"],
  ["ed68537c-39ea-51d9-a9e5-ef4f63041342","7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]
]},
{"sql_ref":"selectStatement_b3ae591","columns_ref":"statementFields_32e160f","rows":[
  [53,"ed68537c-39ea-51d9-a9e5-ef4f63041342","ed68537c-39ea-51d9-a9e5-ef4f63041342"],
  [54,"7b8bd2a4-1a95-5d6e-98c5-3612abb51d05","7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]
]},
{"columns":["organization_id","user_uuid"],"rows":[],"sql_ref":"selectStatement_2771be8"},
{"affected":0,"sql_ref":"updateNamespaces_bfc050c"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (53, 54)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[],"sql_ref":"selectOrganizationUnits_363e62c","columns_ref":"organizationUnitsFields_9cbfca6"},
{"columns":["id","root_organization_id","organization_id","parent_unit_id","sort_order","created_at","updated_at","deleted_at","organization_uuid"],"rows":[[31,52,53,30,1,{"clock_offset_us":-33076},{"clock_offset_us":-33076},{"clock_offset_us":-33076},"ed68537c-39ea-51d9-a9e5-ef4f63041342"]],"sql":"SELECT ou.*, CAST(organization.uuid AS TEXT) AS organization_uuid FROM \"organization_units\" AS \"ou\" JOIN organizations AS organization ON organization.id = ou.organization_id WHERE (organization.uuid = 'ed68537c-39ea-51d9-a9e5-ef4f63041342' AND organization.is_hierarchical = TRUE)"},
{"tx":"begin"},
{"rows":[[52,"Unit Root retained-subtree","unit-root-retained-subtree","","",0,"","",false,"",true,true,81,"none",{"bytes":"OGQyMTgwZmMtNWVjYy01ZTRjLTk2ZDAtNjFiYTVjZDVmYzAz"},null,{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql_ref":"selectOrganizations_a3da8eb","columns_ref":"organizationsFields_816a592"},
{"rows":[[31,52,53,30,1,{"clock_offset_us":-33076},{"clock_offset_us":-33076},{"clock_offset_us":-33076}]],"sql_ref":"selectOrganizationUnits_547ea8c","columns_ref":"organizationUnitsFields_4815c4a"},
{"columns":["id"],"sql_ref":"withStatement_006bcda","rows":[
  [31],
  [32]
]},
{"columns":["organization_id"],"sql":"SELECT \"ou\".\"organization_id\" FROM \"organization_units\" AS \"ou\" WHERE (id IN (31, 32)) ORDER BY \"id\" ASC","rows":[
  [53],
  [54]
]},
{"columns":["uuid"],"sql":"SELECT CAST(uuid AS TEXT) FROM \"organizations\" AS \"organization\" WHERE (id IN (53, 54)) ORDER BY \"id\" ASC","rows":[
  ["ed68537c-39ea-51d9-a9e5-ef4f63041342"],
  ["7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]
]},
{"columns":["parent_organization_uuid","child_organization_uuid"],"sql_ref":"selectStatement_28dd24f","rows":[
  ["8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","ed68537c-39ea-51d9-a9e5-ef4f63041342"],
  ["ed68537c-39ea-51d9-a9e5-ef4f63041342","7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]
]},
{"sql_ref":"selectStatement_b3ae591","columns_ref":"statementFields_32e160f","rows":[
  [53,"ed68537c-39ea-51d9-a9e5-ef4f63041342","ed68537c-39ea-51d9-a9e5-ef4f63041342"],
  [54,"7b8bd2a4-1a95-5d6e-98c5-3612abb51d05","7b8bd2a4-1a95-5d6e-98c5-3612abb51d05"]
]},
{"columns":["organization_id","user_uuid"],"rows":[],"sql_ref":"selectStatement_2771be8"},
{"affected":0,"sql_ref":"updateNamespaces_bfc050c"},
{"tx":"commit"},
{"rows":[[33,52,55,30,2,{"clock_offset_us":-33076},{"clock_offset_us":-33076},null,"8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","26398733-b491-5cef-bc95-d199f750cf0f","8d2180fc-5ecc-5e4c-96d0-61ba5cd5fc03","unit-sibling-45a0ef5e","sibling","","","","",false,0,"26398733-b491-5cef-bc95-d199f750cf0f",1]],"sql_ref":"selectOrganizationUnits_93d68ff","columns_ref":"organizationUnitsFields_9cbfca6"}
]`,
		},
		"TestOrganization_DeleteLocksAssociatedTombstoneWhenPathWasRecreated": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'recreated-delete', 'recreated-delete', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '65be4603-8c9b-5e3a-bd46-35607d22cffd', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[13,"none",null,{"time":"2026-11-05T13:58:22.939149Z"},{"time":"2026-11-05T13:58:22.939149Z"}]],"columns_ref":"organizationsFields_b094c4f"},
{"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'recreated-delete', 0, 'organization', FALSE, '{{timestamp}}', '737eb0fd-382f-55e7-a2f0-b9488e505268', DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.940041+00:00"}],"columns":["id","created_at","updated_at"],"rows":[[73,{"time":"2026-11-05T13:58:22.939149Z"},{"time":"2026-11-05T13:58:22.939149Z"}]]},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'recreated-delete', \"path\" = 'recreated-delete', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 73, \"verify_status\" = 'none', \"uuid\" = '65be4603-8c9b-5e3a-bd46-35607d22cffd', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 13)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:22.941445+00:00"}],"affected":1},
{"tx":"commit"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'recreated-delete', 0, '', FALSE, DEFAULT, 'cf4d5b9e-6d24-55db-a6aa-b5b7d121a056', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[74,null,{"time":"2026-11-05T13:58:22.939149Z"},{"time":"2026-11-05T13:58:22.939149Z"}]],"columns_ref":"namespacesFields_1669e14"},
{"tx":"begin"},
{"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'recreated-delete' AND organization.is_hierarchical = FALSE) ORDER BY organization.deleted_at IS NULL DESC, organization.id DESC LIMIT 1 FOR UPDATE","rows":[[13,"recreated-delete","recreated-delete","","",0,"","",false,"",true,false,73,"none",{"text":"65be4603-8c9b-5e3a-bd46-35607d22cffd"},null,{"time":"2026-11-05T13:58:22.939149Z"},{"time":"2026-11-05T13:58:22.941445Z"}]],"columns_ref":"organizationsFields_816a592"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 73) FOR UPDATE","rows":[[73,"recreated-delete",0,"organization",false,{"time":"2026-11-05T13:58:22.940041Z"},"737eb0fd-382f-55e7-a2f0-b9488e505268",{"time":"2026-11-05T13:58:22.939149Z"},{"time":"2026-11-05T13:58:22.939149Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE ((path LIKE 'recreated-delete/%' ESCAPE '\\')) AND \"repository\".\"deleted_at\" IS NULL","columns":["id"]},
{"affected":0,"sql_ref":"deleteOrganizationTags_75c1433"},
{"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 13 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL","affected":0},
{"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 13 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL","affected":1},
{"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (13) ORDER BY organization.id ASC","rows":[[13,"65be4603-8c9b-5e3a-bd46-35607d22cffd","737eb0fd-382f-55e7-a2f0-b9488e505268"]],"columns_ref":"statementFields_32e160f"},
{"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (13) ORDER BY member.organization_id ASC, app_user.uuid ASC","columns":["organization_id","user_uuid"]},
{"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (13)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 74) AND \"namespace\".\"deleted_at\" IS NULL","rows":[[74,"recreated-delete",0,"",false,null,"cf4d5b9e-6d24-55db-a6aa-b5b7d121a056",{"time":"2026-11-05T13:58:22.939149Z"},{"time":"2026-11-05T13:58:22.939149Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 73)","rows":[[73,"recreated-delete",0,"organization",false,{"time":"2026-11-05T13:58:22.940041Z"},"737eb0fd-382f-55e7-a2f0-b9488e505268",{"time":"2026-11-05T13:58:22.939149Z"},{"time":"2026-11-05T13:58:22.939149Z"}]],"columns_ref":"namespacesFields_8857af1"}
]`,
		},
		"TestOrganizationStore_EnsureOrganizationNamespace/missing_organization_returns_no_rows": {
			"saas": `[
{"tx":"begin"},
{"rows":[],"sql_ref":"selectOrganizations_2c9cc3a","columns_ref":"organizationsFields_816a592"},
{"tx":"rollback"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[],"sql_ref":"selectOrganizations_2c9cc3a","columns_ref":"organizationsFields_816a592"},
{"tx":"rollback"}
]`,
			"default": `[
{"tx":"begin"},
{"rows":[],"sql_ref":"selectOrganizations_2c9cc3a","columns_ref":"organizationsFields_816a592"},
{"tx":"rollback"}
]`,
		},
		"TestOrganizationStore_EnsureOrganizationNamespace/creates_missing_namespace_for_active_organization": {
			"saas": `[
{"rows":[[25,"none",null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"bindings":[{"kind":"uuid4","value":"59a8dcfd-ec3a-4735-a008-12b2b084e874"}],"sql_ref":"insertOrganizations_b8cde1e","columns_ref":"organizationsFields_b094c4f"},
{"tx":"begin"},
{"rows":[[25,"Ensure Legacy","ensure-legacy-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"NTlhOGRjZmQtZWMzYS00NzM1LWEwMDgtMTJiMmIwODRlODc0"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"sql_ref":"selectOrganizations_082a493","columns_ref":"organizationsFields_816a592"},
{"rows":[],"sql_ref":"selectNamespaces_6a181bc","columns_ref":"namespacesFields_8857af1"},
{"rows":[[68,null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"bindings":[{"kind":"uuid4","value":"59a8dcfd-ec3a-4735-a008-12b2b084e874"}],"sql_ref":"insertNamespaces_4094d96","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 68, updated_at = CURRENT_TIMESTAMP WHERE (id = 25) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[25,"Ensure Legacy","ensure-legacy-org","","",0,"","",false,"",false,false,68,"none",{"bytes":"NTlhOGRjZmQtZWMzYS00NzM1LWEwMDgtMTJiMmIwODRlODc0"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461},68,"ensure-legacy-org",0,"organization",false,null,"59a8dcfd-ec3a-4735-a008-12b2b084e874",{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"sql_ref":"selectOrganizations_5605c94","columns_ref":"organizationsFields_602a1da"}
]`,
			"ee": `[
{"rows":[[39,"none",null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"bindings":[{"kind":"uuid4","value":"2af95967-692d-4ff5-9148-af1771e5aeaf"}],"sql_ref":"insertOrganizations_b8cde1e","columns_ref":"organizationsFields_b094c4f"},
{"tx":"begin"},
{"rows":[[39,"Ensure Legacy","ensure-legacy-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"MmFmOTU5NjctNjkyZC00ZmY1LTkxNDgtYWYxNzcxZTVhZWFm"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"sql_ref":"selectOrganizations_082a493","columns_ref":"organizationsFields_816a592"},
{"rows":[],"sql_ref":"selectNamespaces_6a181bc","columns_ref":"namespacesFields_8857af1"},
{"rows":[[112,null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"bindings":[{"kind":"uuid4","value":"2af95967-692d-4ff5-9148-af1771e5aeaf"}],"sql_ref":"insertNamespaces_4094d96","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 112, updated_at = CURRENT_TIMESTAMP WHERE (id = 39) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[39,"Ensure Legacy","ensure-legacy-org","","",0,"","",false,"",false,false,112,"none",{"bytes":"MmFmOTU5NjctNjkyZC00ZmY1LTkxNDgtYWYxNzcxZTVhZWFm"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055},112,"ensure-legacy-org",0,"organization",false,null,"2af95967-692d-4ff5-9148-af1771e5aeaf",{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"sql_ref":"selectOrganizations_5605c94","columns_ref":"organizationsFields_602a1da"}
]`,
			"default": `[
{"rows":[[4,"none",null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"bindings":[{"kind":"uuid4","value":"f4e0077a-a66c-42a2-b73f-1d3331e842a4"}],"sql_ref":"insertOrganizations_b8cde1e","columns_ref":"organizationsFields_b094c4f"},
{"tx":"begin"},
{"rows":[[4,"Ensure Legacy","ensure-legacy-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"ZjRlMDA3N2EtYTY2Yy00MmEyLWI3M2YtMWQzMzMxZTg0MmE0"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"sql_ref":"selectOrganizations_082a493","columns_ref":"organizationsFields_816a592"},
{"rows":[],"sql_ref":"selectNamespaces_6a181bc","columns_ref":"namespacesFields_8857af1"},
{"rows":[[6,null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"bindings":[{"kind":"uuid4","value":"f4e0077a-a66c-42a2-b73f-1d3331e842a4"}],"sql_ref":"insertNamespaces_4094d96","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 6, updated_at = CURRENT_TIMESTAMP WHERE (id = 4) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[4,"Ensure Legacy","ensure-legacy-org","","",0,"","",false,"",false,false,6,"none",{"bytes":"ZjRlMDA3N2EtYTY2Yy00MmEyLWI3M2YtMWQzMzMxZTg0MmE0"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883},6,"ensure-legacy-org",0,"organization",false,null,"f4e0077a-a66c-42a2-b73f-1d3331e842a4",{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"sql_ref":"selectOrganizations_5605c94","columns_ref":"organizationsFields_602a1da"}
]`,
		},
		"TestOrganizationStore_EnsureOrganizationNamespace/case_variants_require_an_exact_or_unique_organization": {
			"saas": `[
{"rows":[[26,"none",null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"bindings":[{"kind":"uuid4","value":"0d63d461-4e9e-4a2a-b9b3-74d3c39b78fc"}],"sql_ref":"insertOrganizations_f555756","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[27,"none",null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"bindings":[{"kind":"uuid4","value":"5379e163-cc41-41bc-8109-a940a7b66274"}],"sql_ref":"insertOrganizations_91bbdf5","columns_ref":"organizationsFields_b094c4f"},
{"tx":"begin"},
{"sql_ref":"selectOrganizations_f002d44","columns_ref":"organizationsFields_816a592","rows":[[26,"","ensure-variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"MGQ2M2Q0NjEtNGU5ZS00YTJhLWI5YjMtNzRkM2MzOWI3OGZj"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}],[27,"","Ensure-Variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"NTM3OWUxNjMtY2M0MS00MWJjLTgxMDktYTk0MGE3YjY2Mjc0"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]]},
{"tx":"rollback"},
{"tx":"begin"},
{"sql_ref":"selectOrganizations_46c7499","columns_ref":"organizationsFields_816a592","rows":[[27,"","Ensure-Variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"NTM3OWUxNjMtY2M0MS00MWJjLTgxMDktYTk0MGE3YjY2Mjc0"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}],[26,"","ensure-variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"MGQ2M2Q0NjEtNGU5ZS00YTJhLWI5YjMtNzRkM2MzOWI3OGZj"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]]},
{"rows":[],"sql_ref":"selectNamespaces_369514a","columns_ref":"namespacesFields_8857af1"},
{"rows":[[69,null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"bindings":[{"kind":"uuid4","value":"5379e163-cc41-41bc-8109-a940a7b66274"}],"sql_ref":"insertNamespaces_a3dfd72","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 69, updated_at = CURRENT_TIMESTAMP WHERE (id = 27) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[26,"","ensure-variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"MGQ2M2Q0NjEtNGU5ZS00YTJhLWI5YjMtNzRkM2MzOWI3OGZj"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (id = 26) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"}
]`,
			"ee": `[
{"rows":[[40,"none",null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"bindings":[{"kind":"uuid4","value":"e950b66c-1f3f-4c7e-b528-3b9a1d4fee94"}],"sql_ref":"insertOrganizations_f555756","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[41,"none",null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"bindings":[{"kind":"uuid4","value":"3a3c60df-ea11-4a6c-908d-2c992ee17f6d"}],"sql_ref":"insertOrganizations_91bbdf5","columns_ref":"organizationsFields_b094c4f"},
{"tx":"begin"},
{"sql_ref":"selectOrganizations_f002d44","columns_ref":"organizationsFields_816a592","rows":[[40,"","ensure-variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"ZTk1MGI2NmMtMWYzZi00YzdlLWI1MjgtM2I5YTFkNGZlZTk0"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}],[41,"","Ensure-Variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"M2EzYzYwZGYtZWExMS00YTZjLTkwOGQtMmM5OTJlZTE3ZjZk"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]]},
{"tx":"rollback"},
{"tx":"begin"},
{"sql_ref":"selectOrganizations_46c7499","columns_ref":"organizationsFields_816a592","rows":[[41,"","Ensure-Variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"M2EzYzYwZGYtZWExMS00YTZjLTkwOGQtMmM5OTJlZTE3ZjZk"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}],[40,"","ensure-variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"ZTk1MGI2NmMtMWYzZi00YzdlLWI1MjgtM2I5YTFkNGZlZTk0"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]]},
{"rows":[],"sql_ref":"selectNamespaces_369514a","columns_ref":"namespacesFields_8857af1"},
{"rows":[[113,null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"bindings":[{"kind":"uuid4","value":"3a3c60df-ea11-4a6c-908d-2c992ee17f6d"}],"sql_ref":"insertNamespaces_a3dfd72","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 113, updated_at = CURRENT_TIMESTAMP WHERE (id = 41) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[40,"","ensure-variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"ZTk1MGI2NmMtMWYzZi00YzdlLWI1MjgtM2I5YTFkNGZlZTk0"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (id = 40) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"}
]`,
			"default": `[
{"rows":[[5,"none",null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"bindings":[{"kind":"uuid4","value":"59dcf068-86fd-4170-8129-68ee58b765d7"}],"sql_ref":"insertOrganizations_f555756","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[6,"none",null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"bindings":[{"kind":"uuid4","value":"462a365f-f54d-436f-bd24-72b02adf4c2a"}],"sql_ref":"insertOrganizations_91bbdf5","columns_ref":"organizationsFields_b094c4f"},
{"tx":"begin"},
{"sql_ref":"selectOrganizations_f002d44","columns_ref":"organizationsFields_816a592","rows":[[5,"","ensure-variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"NTlkY2YwNjgtODZmZC00MTcwLTgxMjktNjhlZTU4Yjc2NWQ3"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}],[6,"","Ensure-Variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"NDYyYTM2NWYtZjU0ZC00MzZmLWJkMjQtNzJiMDJhZGY0YzJh"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]]},
{"tx":"rollback"},
{"tx":"begin"},
{"sql_ref":"selectOrganizations_46c7499","columns_ref":"organizationsFields_816a592","rows":[[6,"","Ensure-Variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"NDYyYTM2NWYtZjU0ZC00MzZmLWJkMjQtNzJiMDJhZGY0YzJh"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}],[5,"","ensure-variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"NTlkY2YwNjgtODZmZC00MTcwLTgxMjktNjhlZTU4Yjc2NWQ3"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]]},
{"rows":[],"sql_ref":"selectNamespaces_369514a","columns_ref":"namespacesFields_8857af1"},
{"rows":[[7,null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"bindings":[{"kind":"uuid4","value":"462a365f-f54d-436f-bd24-72b02adf4c2a"}],"sql_ref":"insertNamespaces_a3dfd72","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 7, updated_at = CURRENT_TIMESTAMP WHERE (id = 6) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"rows":[[5,"","ensure-variant","","",0,"","",false,"",false,false,0,"none",{"bytes":"NTlkY2YwNjgtODZmZC00MTcwLTgxMjktNjhlZTU4Yjc2NWQ3"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"sql_ref":"selectOrganizations_9be50cf","columns_ref":"organizationsFields_816a592"}
]`,
		},
		"TestOrganizationStore_EnsureOrganizationNamespace/revives_soft-deleted_namespace": {
			"saas": `[
{"rows":[[28,"none",null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"bindings":[{"kind":"uuid4","value":"8ea68b87-a54e-44be-81f3-f52617a88c6a"}],"sql_ref":"insertOrganizations_62a8e38","columns_ref":"organizationsFields_b094c4f"},
{"columns":["id","created_at","updated_at"],"rows":[[70,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.539118+00:00"},{"kind":"uuid4","value":"d27329b7-434d-486a-ab8e-715dce2bfeba"}],"sql_ref":"insertNamespaces_c3b9ad7"},
{"tx":"begin"},
{"rows":[[28,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"OGVhNjhiODctYTU0ZS00NGJlLTgxZjMtZjUyNjE3YTg4YzZh"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"sql_ref":"selectOrganizations_73c0d37","columns_ref":"organizationsFields_816a592"},
{"rows":[[70,"ensure-deleted-org",0,"organization",false,{"time":"2026-11-13T16:56:19.539118Z"},"d27329b7-434d-486a-ab8e-715dce2bfeba",{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"sql_ref":"selectNamespaces_0fb29ab","columns_ref":"namespacesFields_8857af1"},
{"tx":"rollback"},
{"rows":[[28,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"OGVhNjhiODctYTU0ZS00NGJlLTgxZjMtZjUyNjE3YTg4YzZh"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461},null,null,null,null,null,null,null,null,null]],"sql_ref":"selectOrganizations_33ae1ff","columns_ref":"organizationsFields_602a1da"},
{"rows":[[71,null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"bindings":[{"kind":"uuid4","value":"8ea68b87-a54e-44be-81f3-f52617a88c6a"}],"sql_ref":"insertNamespaces_d55aa7f","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP WHERE (id = 71) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 71 WHERE (id = 28) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"begin"},
{"rows":[[28,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,71,"none",{"bytes":"OGVhNjhiODctYTU0ZS00NGJlLTgxZjMtZjUyNjE3YTg4YzZh"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"sql_ref":"selectOrganizations_73c0d37","columns_ref":"organizationsFields_816a592"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(namespace.path) = LOWER('ensure-deleted-org') OR namespace.id = 71) ORDER BY namespace.id ASC FOR UPDATE","columns_ref":"namespacesFields_8857af1","rows":[[70,"ensure-deleted-org",0,"organization",false,{"time":"2026-11-13T16:56:19.539118Z"},"d27329b7-434d-486a-ab8e-715dce2bfeba",{"clock_offset_us":-12461},{"clock_offset_us":-12461}],[71,"ensure-deleted-org",0,"organization",false,{"clock_offset_us":-12461},"8ea68b87-a54e-44be-81f3-f52617a88c6a",{"clock_offset_us":-12461},{"clock_offset_us":-12461}]]},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = NULL, user_id = 0, uuid = '{{uuid4}}', updated_at = CURRENT_TIMESTAMP WHERE (id = 71) AND \"namespace\".\"deleted_at\" IS NOT NULL","bindings":[{"kind":"uuid4","value":"8ea68b87-a54e-44be-81f3-f52617a88c6a"}]},
{"tx":"commit"},
{"rows":[[71,"ensure-deleted-org",0,"organization",false,null,"8ea68b87-a54e-44be-81f3-f52617a88c6a",{"clock_offset_us":-12461},{"clock_offset_us":-12461},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_0d75723","columns_ref":"namespacesFields_5ba20a5"},
{"rows":[[28,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,71,"none",{"bytes":"OGVhNjhiODctYTU0ZS00NGJlLTgxZjMtZjUyNjE3YTg4YzZh"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461},71,"ensure-deleted-org",0,"organization",false,null,"8ea68b87-a54e-44be-81f3-f52617a88c6a",{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"sql_ref":"selectOrganizations_33ae1ff","columns_ref":"organizationsFields_602a1da"}
]`,
			"ee": `[
{"rows":[[42,"none",null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"bindings":[{"kind":"uuid4","value":"20e39e45-f4e0-48b4-8bab-cabeec34831c"}],"sql_ref":"insertOrganizations_62a8e38","columns_ref":"organizationsFields_b094c4f"},
{"columns":["id","created_at","updated_at"],"rows":[[114,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:34.422707+00:00"},{"kind":"uuid4","value":"587e999f-b627-4f51-82fd-d92953a6e105"}],"sql_ref":"insertNamespaces_c3b9ad7"},
{"tx":"begin"},
{"rows":[[42,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"MjBlMzllNDUtZjRlMC00OGI0LThiYWItY2FiZWVjMzQ4MzFj"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"sql_ref":"selectOrganizations_73c0d37","columns_ref":"organizationsFields_816a592"},
{"rows":[[114,"ensure-deleted-org",0,"organization",false,{"time":"2026-11-13T16:49:34.422707Z"},"587e999f-b627-4f51-82fd-d92953a6e105",{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"sql_ref":"selectNamespaces_0fb29ab","columns_ref":"namespacesFields_8857af1"},
{"tx":"rollback"},
{"rows":[[42,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"MjBlMzllNDUtZjRlMC00OGI0LThiYWItY2FiZWVjMzQ4MzFj"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055},null,null,null,null,null,null,null,null,null]],"sql_ref":"selectOrganizations_33ae1ff","columns_ref":"organizationsFields_602a1da"},
{"rows":[[115,null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"bindings":[{"kind":"uuid4","value":"20e39e45-f4e0-48b4-8bab-cabeec34831c"}],"sql_ref":"insertNamespaces_d55aa7f","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP WHERE (id = 115) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 115 WHERE (id = 42) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"begin"},
{"rows":[[42,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,115,"none",{"bytes":"MjBlMzllNDUtZjRlMC00OGI0LThiYWItY2FiZWVjMzQ4MzFj"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"sql_ref":"selectOrganizations_73c0d37","columns_ref":"organizationsFields_816a592"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(namespace.path) = LOWER('ensure-deleted-org') OR namespace.id = 115) ORDER BY namespace.id ASC FOR UPDATE","columns_ref":"namespacesFields_8857af1","rows":[[114,"ensure-deleted-org",0,"organization",false,{"time":"2026-11-13T16:49:34.422707Z"},"587e999f-b627-4f51-82fd-d92953a6e105",{"clock_offset_us":-15055},{"clock_offset_us":-15055}],[115,"ensure-deleted-org",0,"organization",false,{"clock_offset_us":-15055},"20e39e45-f4e0-48b4-8bab-cabeec34831c",{"clock_offset_us":-15055},{"clock_offset_us":-15055}]]},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = NULL, user_id = 0, uuid = '{{uuid4}}', updated_at = CURRENT_TIMESTAMP WHERE (id = 115) AND \"namespace\".\"deleted_at\" IS NOT NULL","bindings":[{"kind":"uuid4","value":"20e39e45-f4e0-48b4-8bab-cabeec34831c"}]},
{"tx":"commit"},
{"rows":[[115,"ensure-deleted-org",0,"organization",false,null,"20e39e45-f4e0-48b4-8bab-cabeec34831c",{"clock_offset_us":-15055},{"clock_offset_us":-15055},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_0d75723","columns_ref":"namespacesFields_5ba20a5"},
{"rows":[[42,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,115,"none",{"bytes":"MjBlMzllNDUtZjRlMC00OGI0LThiYWItY2FiZWVjMzQ4MzFj"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055},115,"ensure-deleted-org",0,"organization",false,null,"20e39e45-f4e0-48b4-8bab-cabeec34831c",{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"sql_ref":"selectOrganizations_33ae1ff","columns_ref":"organizationsFields_602a1da"}
]`,
			"default": `[
{"rows":[[7,"none",null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"bindings":[{"kind":"uuid4","value":"5507b8a2-d52d-42a9-8990-aded13ffd02c"}],"sql_ref":"insertOrganizations_62a8e38","columns_ref":"organizationsFields_b094c4f"},
{"columns":["id","created_at","updated_at"],"rows":[[8,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.123836+00:00"},{"kind":"uuid4","value":"8762cb36-09ba-4d89-93d6-f5c86f64d1d4"}],"sql_ref":"insertNamespaces_c3b9ad7"},
{"tx":"begin"},
{"rows":[[7,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"NTUwN2I4YTItZDUyZC00MmE5LTg5OTAtYWRlZDEzZmZkMDJj"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"sql_ref":"selectOrganizations_73c0d37","columns_ref":"organizationsFields_816a592"},
{"rows":[[8,"ensure-deleted-org",0,"organization",false,{"time":"2026-11-13T16:54:04.123836Z"},"8762cb36-09ba-4d89-93d6-f5c86f64d1d4",{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"sql_ref":"selectNamespaces_0fb29ab","columns_ref":"namespacesFields_8857af1"},
{"tx":"rollback"},
{"rows":[[7,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"NTUwN2I4YTItZDUyZC00MmE5LTg5OTAtYWRlZDEzZmZkMDJj"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883},null,null,null,null,null,null,null,null,null]],"sql_ref":"selectOrganizations_33ae1ff","columns_ref":"organizationsFields_602a1da"},
{"rows":[[9,null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"bindings":[{"kind":"uuid4","value":"5507b8a2-d52d-42a9-8990-aded13ffd02c"}],"sql_ref":"insertNamespaces_d55aa7f","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP WHERE (id = 9) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 9 WHERE (id = 7) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"begin"},
{"rows":[[7,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,9,"none",{"bytes":"NTUwN2I4YTItZDUyZC00MmE5LTg5OTAtYWRlZDEzZmZkMDJj"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"sql_ref":"selectOrganizations_73c0d37","columns_ref":"organizationsFields_816a592"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(namespace.path) = LOWER('ensure-deleted-org') OR namespace.id = 9) ORDER BY namespace.id ASC FOR UPDATE","columns_ref":"namespacesFields_8857af1","rows":[[8,"ensure-deleted-org",0,"organization",false,{"time":"2026-11-13T16:54:04.123836Z"},"8762cb36-09ba-4d89-93d6-f5c86f64d1d4",{"clock_offset_us":-12883},{"clock_offset_us":-12883}],[9,"ensure-deleted-org",0,"organization",false,{"clock_offset_us":-12883},"5507b8a2-d52d-42a9-8990-aded13ffd02c",{"clock_offset_us":-12883},{"clock_offset_us":-12883}]]},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = NULL, user_id = 0, uuid = '{{uuid4}}', updated_at = CURRENT_TIMESTAMP WHERE (id = 9) AND \"namespace\".\"deleted_at\" IS NOT NULL","bindings":[{"kind":"uuid4","value":"5507b8a2-d52d-42a9-8990-aded13ffd02c"}]},
{"tx":"commit"},
{"rows":[[9,"ensure-deleted-org",0,"organization",false,null,"5507b8a2-d52d-42a9-8990-aded13ffd02c",{"clock_offset_us":-12883},{"clock_offset_us":-12883},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_0d75723","columns_ref":"namespacesFields_5ba20a5"},
{"rows":[[7,"Ensure Deleted","ensure-deleted-org","","",0,"","",false,"",false,false,9,"none",{"bytes":"NTUwN2I4YTItZDUyZC00MmE5LTg5OTAtYWRlZDEzZmZkMDJj"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883},9,"ensure-deleted-org",0,"organization",false,null,"5507b8a2-d52d-42a9-8990-aded13ffd02c",{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"sql_ref":"selectOrganizations_33ae1ff","columns_ref":"organizationsFields_602a1da"}
]`,
		},
		"TestOrganizationStore_EnsureOrganizationNamespace/returns_existing_active_namespace": {
			"saas": `[
{"rows":[[29,"none",null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"bindings":[{"kind":"uuid4","value":"e4beeb89-4a83-43f3-937c-d3dc7096ea2c"}],"sql_ref":"insertOrganizations_4dc4a52","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[72,null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"bindings":[{"kind":"uuid4","value":"e4beeb89-4a83-43f3-937c-d3dc7096ea2c"}],"sql_ref":"insertNamespaces_f1d0265","columns_ref":"namespacesFields_1669e14"},
{"tx":"begin"},
{"rows":[[29,"Ensure Active","ensure-active-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"ZTRiZWViODktNGE4My00M2YzLTkzN2MtZDNkYzcwOTZlYTJj"},null,{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"sql_ref":"selectOrganizations_865fb0f","columns_ref":"organizationsFields_816a592"},
{"rows":[[72,"ensure-active-org",0,"organization",false,null,"e4beeb89-4a83-43f3-937c-d3dc7096ea2c",{"clock_offset_us":-12461},{"clock_offset_us":-12461}]],"sql_ref":"selectNamespaces_1a8b0e8","columns_ref":"namespacesFields_8857af1"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 72, updated_at = CURRENT_TIMESTAMP WHERE (id = 29) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"commit"}
]`,
			"ee": `[
{"rows":[[43,"none",null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"bindings":[{"kind":"uuid4","value":"56d61fc8-5a37-4235-b72d-d77a40ab30f6"}],"sql_ref":"insertOrganizations_4dc4a52","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[116,null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"bindings":[{"kind":"uuid4","value":"56d61fc8-5a37-4235-b72d-d77a40ab30f6"}],"sql_ref":"insertNamespaces_f1d0265","columns_ref":"namespacesFields_1669e14"},
{"tx":"begin"},
{"rows":[[43,"Ensure Active","ensure-active-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"NTZkNjFmYzgtNWEzNy00MjM1LWI3MmQtZDc3YTQwYWIzMGY2"},null,{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"sql_ref":"selectOrganizations_865fb0f","columns_ref":"organizationsFields_816a592"},
{"rows":[[116,"ensure-active-org",0,"organization",false,null,"56d61fc8-5a37-4235-b72d-d77a40ab30f6",{"clock_offset_us":-15055},{"clock_offset_us":-15055}]],"sql_ref":"selectNamespaces_1a8b0e8","columns_ref":"namespacesFields_8857af1"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 116, updated_at = CURRENT_TIMESTAMP WHERE (id = 43) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"commit"}
]`,
			"default": `[
{"rows":[[8,"none",null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"bindings":[{"kind":"uuid4","value":"b05b0033-2d05-49fa-938a-f72cf2653c1d"}],"sql_ref":"insertOrganizations_4dc4a52","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[10,null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"bindings":[{"kind":"uuid4","value":"b05b0033-2d05-49fa-938a-f72cf2653c1d"}],"sql_ref":"insertNamespaces_f1d0265","columns_ref":"namespacesFields_1669e14"},
{"tx":"begin"},
{"rows":[[8,"Ensure Active","ensure-active-org","","",0,"","",false,"",false,false,0,"none",{"bytes":"YjA1YjAwMzMtMmQwNS00OWZhLTkzOGEtZjcyY2YyNjUzYzFk"},null,{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"sql_ref":"selectOrganizations_865fb0f","columns_ref":"organizationsFields_816a592"},
{"rows":[[10,"ensure-active-org",0,"organization",false,null,"b05b0033-2d05-49fa-938a-f72cf2653c1d",{"clock_offset_us":-12883},{"clock_offset_us":-12883}]],"sql_ref":"selectNamespaces_1a8b0e8","columns_ref":"namespacesFields_8857af1"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET namespace_id = 10, updated_at = CURRENT_TIMESTAMP WHERE (id = 8) AND \"organization\".\"deleted_at\" IS NULL"},
{"tx":"commit"}
]`,
		},
		"TestOrgStore_DeleteIncludesRepositoryCreation": {
			"default": `[
{"tx":"begin"},
{"rows":[[42,"none",null,{"clock_offset_us":3062},{"clock_offset_us":3062}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Concurrent Org', 'concurrent-org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '9d657963-445e-52f9-8bc3-cfe4016bbcce', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[104,null,null,{"clock_offset_us":3062},{"clock_offset_us":3062}]],"sql_ref":"insertNamespaces_0ab1a01","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Concurrent Org', \"path\" = 'concurrent-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 104, \"verify_status\" = 'none', \"uuid\" = '9d657963-445e-52f9-8bc3-cfe4016bbcce', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 42)","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.459207+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[104,"concurrent-org",0,"organization",false,null,null,{"clock_offset_us":3062},{"clock_offset_us":3062}]],"sql_ref":"selectNamespaces_6ff6a7e","columns_ref":"namespacesFields_8857af1"},
{"rows":[[11,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":3062},{"clock_offset_us":3062}]],"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'concurrent-org/new-repository', 'models_concurrent-org/new-repository', 'new-repository', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","columns_ref":"repositoriesFields_24577f2"},
{"rows":[[104,"concurrent-org",0,"organization",false,null,null,{"clock_offset_us":3062},{"clock_offset_us":3062},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_e096ce1","columns_ref":"namespacesFields_5ba20a5"},
{"rows":[[42,"Concurrent Org","concurrent-org","","",0,"","",false,"",true,false,104,"none",{"bytes":"OWQ2NTc5NjMtNDQ1ZS01MmY5LThiYzMtY2ZlNDAxNmJiY2Nl"},null,{"clock_offset_us":3062},{"time":"2026-11-14T06:00:00.459207Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (namespace_id = 104) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[42,"Concurrent Org","concurrent-org","","",0,"","",false,"",true,false,104,"none",{"bytes":"OWQ2NTc5NjMtNDQ1ZS01MmY5LThiYzMtY2ZlNDAxNmJiY2Nl"},null,{"clock_offset_us":3062},{"time":"2026-11-14T06:00:00.459207Z"}]],"sql_ref":"selectOrganizations_105dee4","columns_ref":"organizationsFields_816a592"},
{"rows":[[104,"concurrent-org",0,"organization",false,null,null,{"clock_offset_us":3062},{"clock_offset_us":3062}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 104) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[[11]],"sql_ref":"selectRepositories_8f5e3e5"},
{"rows":[[11,0,"concurrent-org/new-repository","models_concurrent-org/new-repository","new-repository","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"model",null,null,"local",null,0,null,null,null,null,null,null,null,true,true,false,false,0,"inactive",{"clock_offset_us":3062},{"clock_offset_us":3062}]],"sql":"SELECT \"repository\".\"id\", \"repository\".\"user_id\", \"repository\".\"path\", \"repository\".\"git_path\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\", \"repository\".\"private\", \"repository\".\"pending_publish\", \"repository\".\"labels\", \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\", \"repository\".\"readme\", \"repository\".\"default_branch\", \"repository\".\"likes\", \"repository\".\"download_count\", \"repository\".\"repository_type\", \"repository\".\"http_clone_url\", \"repository\".\"ssh_clone_url\", \"repository\".\"source\", \"repository\".\"sync_status\", \"repository\".\"sensitive_check_status\", \"repository\".\"ms_path\", \"repository\".\"csg_path\", \"repository\".\"hf_path\", \"repository\".\"github_path\", \"repository\".\"lfs_objects_size\", \"repository\".\"star_count\", \"repository\".\"deleted_at\", \"repository\".\"migrated\", \"repository\".\"hashed\", \"repository\".\"org_inherit_blocked\", \"repository\".\"xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\", \"repository\".\"created_at\", \"repository\".\"updated_at\" FROM \"repositories\" AS \"repository\" WHERE (id IN (11)) AND \"repository\".\"deleted_at\" IS NULL ORDER BY \"id\" ASC FOR UPDATE","columns_ref":"repositoriesFields_acc79fa"},
{"rows":[[104,"concurrent-org",0,"organization",{"clock_offset_us":3062},{"clock_offset_us":3062},false,null,null,"concurrent-org"]],"sql_ref":"withNamespaces_44b5948","columns_ref":"namespacesFields_14e5703"},
{"rows":[[42,"Concurrent Org","concurrent-org","","",0,"","",false,"",true,false,104,"none",{"bytes":"OWQ2NTc5NjMtNDQ1ZS01MmY5LThiYzMtY2ZlNDAxNmJiY2Nl"},null,{"clock_offset_us":3062},{"time":"2026-11-14T06:00:00.459207Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (namespace_id IN (104)) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (repository_id IN (11)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":1,"sql":"UPDATE \"repositories\" AS \"repository\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id IN (11)) AND \"repository\".\"deleted_at\" IS NULL","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.464118+00:00"}]},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 42)"},
{"affected":0,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 42 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 42 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 104 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (104) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[42,"9d657963-445e-52f9-8bc3-cfe4016bbcce",""]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (42) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (42) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (42)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRepositories_4b2fb31"},
{"tx":"begin"},
{"rows":[[104,"concurrent-org",0,"organization",false,{"clock_offset_us":3062},null,{"clock_offset_us":3062},{"clock_offset_us":3062}]],"sql_ref":"selectNamespaces_6ff6a7e","columns_ref":"namespacesFields_8857af1"},
{"tx":"rollback"}
]`,
		},
		"TestOrgStore_DeleteIncludesRepositoryUpsert": {
			"default": `[
{"tx":"begin"},
{"rows":[[43,"none",null,{"clock_offset_us":2786},{"clock_offset_us":2786}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Concurrent Org', 'concurrent-org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '8589c152-3dff-583a-939f-586a7be9b4fc', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[105,null,null,{"clock_offset_us":2786},{"clock_offset_us":2786}]],"sql_ref":"insertNamespaces_0ab1a01","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Concurrent Org', \"path\" = 'concurrent-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 105, \"verify_status\" = 'none', \"uuid\" = '8589c152-3dff-583a-939f-586a7be9b4fc', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 43)","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.474134+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[105,"concurrent-org",0,"organization",false,null,null,{"clock_offset_us":2786},{"clock_offset_us":2786}]],"sql_ref":"selectNamespaces_6ff6a7e","columns_ref":"namespacesFields_8857af1"},
{"columns":["license","compliance_status","commercial_permission"],"rows":[],"sql":"SELECT \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\" FROM \"repositories\" AS \"repository\" WHERE (LOWER(path) = LOWER('concurrent-org/new-repository') and repository_type = 'model') AND \"repository\".\"deleted_at\" IS NULL FOR UPDATE"},
{"columns":["id","user_id","path","git_path","name","nickname","description","private","labels","license","readme","default_branch","likes","download_count","repository_type","http_clone_url","ssh_clone_url","star_count","created_at","updated_at","source","sync_status","sensitive_check_status","search_vector","csg_path","hf_path","ms_path","lfs_objects_size","github_path","deleted_at","migrated","hashed","xnet_enabled","current_xnet_migration_task_id","org_inherit_blocked","compliance_status","commercial_permission","xnet_migration_intent","pending_publish"],"rows":[],"sql":"UPDATE \"repositories\" AS \"repository\" SET \"user_id\" = 0, \"path\" = 'concurrent-org/new-repository', \"git_path\" = 'models_concurrent-org/new-repository', \"name\" = 'new-repository', \"nickname\" = '', \"description\" = NULL, \"labels\" = NULL, \"license\" = NULL, \"compliance_status\" = 'pending_review', \"commercial_permission\" = 'custom_terms', \"readme\" = NULL, \"default_branch\" = '', \"likes\" = NULL, \"download_count\" = NULL, \"repository_type\" = 'model', \"http_clone_url\" = NULL, \"ssh_clone_url\" = NULL, \"source\" = NULL, \"ms_path\" = NULL, \"csg_path\" = NULL, \"hf_path\" = NULL, \"github_path\" = NULL, \"lfs_objects_size\" = NULL, \"star_count\" = NULL, \"deleted_at\" = NULL, \"migrated\" = FALSE, \"hashed\" = FALSE, \"org_inherit_blocked\" = FALSE, \"xnet_enabled\" = FALSE, \"current_xnet_migration_task_id\" = 0, \"updated_at\" = '{{timestamp}}' WHERE (LOWER(path) = LOWER('concurrent-org/new-repository') and repository_type = 'model') AND \"repository\".\"deleted_at\" IS NULL RETURNING *","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.474507+00:00"}]},
{"columns":["id","description","pending_publish","labels","license","readme","likes","download_count","http_clone_url","ssh_clone_url","source","sync_status","sensitive_check_status","ms_path","csg_path","hf_path","github_path","lfs_objects_size","star_count","deleted_at","org_inherit_blocked","xnet_migration_intent","created_at"],"rows":[[12,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"clock_offset_us":2786}]],"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'concurrent-org/new-repository', 'models_concurrent-org/new-repository', 'new-repository', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, '{{timestamp}}') RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.474507+00:00"}]},
{"rows":[[105,"concurrent-org",0,"organization",false,null,null,{"clock_offset_us":2786},{"clock_offset_us":2786},null,null,null,null,null,null,0,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectNamespaces_e096ce1","columns_ref":"namespacesFields_5ba20a5"},
{"rows":[[43,"Concurrent Org","concurrent-org","","",0,"","",false,"",true,false,105,"none",{"bytes":"ODU4OWMxNTItM2RmZi01ODNhLTkzOWYtNTg2YTdiZTliNGZj"},null,{"clock_offset_us":2786},{"time":"2026-11-14T06:00:00.474134Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (namespace_id = 105) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[43,"Concurrent Org","concurrent-org","","",0,"","",false,"",true,false,105,"none",{"bytes":"ODU4OWMxNTItM2RmZi01ODNhLTkzOWYtNTg2YTdiZTliNGZj"},null,{"clock_offset_us":2786},{"time":"2026-11-14T06:00:00.474134Z"}]],"sql_ref":"selectOrganizations_105dee4","columns_ref":"organizationsFields_816a592"},
{"rows":[[105,"concurrent-org",0,"organization",false,null,null,{"clock_offset_us":2786},{"clock_offset_us":2786}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 105) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[[12]],"sql_ref":"selectRepositories_8f5e3e5"},
{"rows":[[12,0,"concurrent-org/new-repository","models_concurrent-org/new-repository","new-repository","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"model",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"inactive",{"clock_offset_us":2786},{"time":"2026-11-14T06:00:00.474507Z"}]],"sql":"SELECT \"repository\".\"id\", \"repository\".\"user_id\", \"repository\".\"path\", \"repository\".\"git_path\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\", \"repository\".\"private\", \"repository\".\"pending_publish\", \"repository\".\"labels\", \"repository\".\"license\", \"repository\".\"compliance_status\", \"repository\".\"commercial_permission\", \"repository\".\"readme\", \"repository\".\"default_branch\", \"repository\".\"likes\", \"repository\".\"download_count\", \"repository\".\"repository_type\", \"repository\".\"http_clone_url\", \"repository\".\"ssh_clone_url\", \"repository\".\"source\", \"repository\".\"sync_status\", \"repository\".\"sensitive_check_status\", \"repository\".\"ms_path\", \"repository\".\"csg_path\", \"repository\".\"hf_path\", \"repository\".\"github_path\", \"repository\".\"lfs_objects_size\", \"repository\".\"star_count\", \"repository\".\"deleted_at\", \"repository\".\"migrated\", \"repository\".\"hashed\", \"repository\".\"org_inherit_blocked\", \"repository\".\"xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\", \"repository\".\"created_at\", \"repository\".\"updated_at\" FROM \"repositories\" AS \"repository\" WHERE (id IN (12)) AND \"repository\".\"deleted_at\" IS NULL ORDER BY \"id\" ASC FOR UPDATE","columns_ref":"repositoriesFields_acc79fa"},
{"rows":[[105,"concurrent-org",0,"organization",{"clock_offset_us":2786},{"clock_offset_us":2786},false,null,null,"concurrent-org"]],"sql_ref":"withNamespaces_44b5948","columns_ref":"namespacesFields_14e5703"},
{"rows":[[43,"Concurrent Org","concurrent-org","","",0,"","",false,"",true,false,105,"none",{"bytes":"ODU4OWMxNTItM2RmZi01ODNhLTkzOWYtNTg2YTdiZTliNGZj"},null,{"clock_offset_us":2786},{"time":"2026-11-14T06:00:00.474134Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (namespace_id IN (105)) AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_816a592"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (repository_id IN (12)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"affected":1,"sql":"UPDATE \"repositories\" AS \"repository\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id IN (12)) AND \"repository\".\"deleted_at\" IS NULL","bindings":[{"kind":"timestamp","value":"2026-11-14 06:00:00.479207+00:00"}]},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 43)"},
{"affected":0,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 43 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 43 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 105 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (105) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[43,"8589c152-3dff-583a-939f-586a7be9b4fc",""]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (43) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (43) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (43)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectRepositories_4b2fb31"},
{"tx":"begin"},
{"rows":[[105,"concurrent-org",0,"organization",false,{"clock_offset_us":2786},null,{"clock_offset_us":2786},{"clock_offset_us":2786}]],"sql_ref":"selectNamespaces_6ff6a7e","columns_ref":"namespacesFields_8857af1"},
{"tx":"rollback"}
]`,
		},
		"TestOrganizationStore_CreatePropagatesRelationFailure": {
			"default": `[
{"tx":"begin"},
{"rows":[[13,null,"active",null,"none",null,false,null,{"clock_offset_us":4596},{"clock_offset_us":4596}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 90002, '', 'rollback-owner', DEFAULT, 'test-password', DEFAULT, '9739badc-0f36-510a-82bb-94527fd4183b', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"rows":[[13,null,null,{"clock_offset_us":4596},{"clock_offset_us":4596}]],"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'rollback-owner', 13, 'user', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"sql":"UPDATE \"users\" AS \"user\" SET namespace_id = 13 WHERE (id = 13 AND namespace_id = 0) AND \"user\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"rows":[[13,90002,"","rollback-owner",null,"test-password",13,"9739badc-0f36-510a-82bb-94527fd4183b","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"bytes":"bnVsbA=="},null,false,null,{"clock_offset_us":4596},{"clock_offset_us":4596},13,"rollback-owner",13,"user",false,null,null,{"clock_offset_us":4596},{"clock_offset_us":4596}]],"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"users\" AS \"user\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"user\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (username = 'rollback-owner') AND \"user\".\"deleted_at\" IS NULL","columns_ref":"usersFields_c304ed0_personalNamespace"},
{"rows":[[13,"rollback-owner",13,"user",false,null,null,{"clock_offset_us":4596},{"clock_offset_us":4596}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (\"namespace\".\"user_id\" IN (13)) AND \"namespace\".\"deleted_at\" IS NULL","columns_ref":"namespacesFields_8857af1"},
{"columns":["id","user_id","role_code","operator_user_id","created_at","deleted_at"],"rows":[],"sql":"SELECT \"ur\".\"id\", \"ur\".\"user_id\", \"ur\".\"role_code\", \"ur\".\"operator_user_id\", \"ur\".\"created_at\", \"ur\".\"deleted_at\" FROM \"user_roles\" AS \"ur\" WHERE (\"ur\".\"user_id\" IN (13)) AND \"ur\".\"deleted_at\" IS NULL"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:13', 0))"},
{"rows":[[3,"none",null,{"clock_offset_us":4596},{"clock_offset_us":4596}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'Rollback Org', 'rollback-org', '', '', 13, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '5ad9d259-f357-5041-ab4f-822742e9c383', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[14,null,null,{"clock_offset_us":4596},{"clock_offset_us":4596}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'rollback-org', 0, 'organization', FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1b4b6f6"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = 'Rollback Org', \"path\" = 'rollback-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 13, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 14, \"verify_status\" = 'none', \"uuid\" = '5ad9d259-f357-5041-ab4f-822742e9c383', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 3)","bindings":[{"kind":"timestamp","value":"2026-11-14 08:28:23.229336+00:00"}]},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 3)"},
{"columns":["error"],"error":"ERROR: duplicate key value violates unique constraint \"organization_tags_organization_id_tag_id_key\" (SQLSTATE=23505)","sql":"INSERT INTO \"organization_tags\" (\"id\", \"organization_id\", \"tag_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 301, DEFAULT, DEFAULT), (DEFAULT, 3, 301, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","pg_error":{"S":"ERROR","C":"23505","M":"duplicate key value violates unique constraint \"organization_tags_organization_id_tag_id_key\"","t":"organization_tags","n":"organization_tags_organization_id_tag_id_key"}},
{"tx":"rollback"}
]`,
		},
		"TestOrgStore_DeletePropagatesOrganizationJobFailure": {
			"default": `[
{"tx":"begin"},
{"rows":[[4,"none",null,{"clock_offset_us":5992},{"clock_offset_us":5992}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'organization-job-rollback', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, 'f3b8d2ce-01cc-542b-9f8c-d05b4ed0a9ba', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[15,null,{"clock_offset_us":5992},{"clock_offset_us":5992}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'organization-job-rollback', 0, 'organization', FALSE, DEFAULT, 'c5e8dcc9-cdb0-5423-a38c-c35dedec9dfb', DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'organization-job-rollback', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 15, \"verify_status\" = 'none', \"uuid\" = 'f3b8d2ce-01cc-542b-9f8c-d05b4ed0a9ba', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 4)","bindings":[{"kind":"timestamp","value":"2026-11-14 08:28:23.242612+00:00"}]},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[4,"","organization-job-rollback","","",0,"","",false,"",true,false,15,"none",{"bytes":"ZjNiOGQyY2UtMDFjYy01NDJiLTlmOGMtZDA1YjRlZDBhOWJh"},null,{"clock_offset_us":5992},{"time":"2026-11-14T08:28:23.242612Z"}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (path = 'organization-job-rollback' AND organization.is_hierarchical = FALSE) ORDER BY organization.deleted_at IS NULL DESC, organization.id DESC LIMIT 1 FOR UPDATE","columns_ref":"organizationsFields_816a592"},
{"rows":[[15,"organization-job-rollback",0,"organization",false,null,"c5e8dcc9-cdb0-5423-a38c-c35dedec9dfb",{"clock_offset_us":5992},{"clock_offset_us":5992}]],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (id = 15) FOR UPDATE","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE ((path LIKE 'organization-job-rollback/%' ESCAPE '\\')) AND \"repository\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"DELETE FROM \"organization_tags\" AS \"organization_tag\" WHERE (organization_id = 4)"},
{"affected":0,"sql":"UPDATE \"members\" AS \"member\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (organization_id = 4 AND deleted_at IS NULL) AND \"member\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 4 AND deleted_at IS NULL) AND \"organization\".\"deleted_at\" IS NULL"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 15 AND deleted_at IS NULL) AND \"namespace\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP WHERE (bound_user_uuid IS NOT NULL AND app = 'aigateway') AND (ns_uuid IN (SELECT \"namespace\".\"uuid\" FROM \"namespaces\" AS \"namespace\" WHERE (id IN (15) AND namespace_type = 'organization'))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"rows":[[4,"f3b8d2ce-01cc-542b-9f8c-d05b4ed0a9ba","c5e8dcc9-cdb0-5423-a38c-c35dedec9dfb"]],"sql":"SELECT organization.id AS organization_id, CAST(organization.uuid AS TEXT) AS organization_uuid, COALESCE(namespace.uuid, '') AS namespace_uuid FROM organizations AS organization LEFT JOIN namespaces AS namespace ON namespace.id = organization.namespace_id WHERE organization.id IN (4) ORDER BY organization.id ASC","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[],"sql":"SELECT member.organization_id, CAST(app_user.uuid AS TEXT) AS user_uuid FROM members AS member JOIN users AS app_user ON app_user.id = member.user_id WHERE member.organization_id IN (4) ORDER BY member.organization_id ASC, app_user.uuid ASC"},
{"tx":"rollback"}
]`,
		},
		"TestOrgStore_DeletionRetryKeepsOriginalIdentitySnapshot": {
			"default": `[
{"rows":[[1,null,"active",null,"none",null,false,null,{"clock_offset_us":46003},{"clock_offset_us":46003}]],"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'retained-admin', DEFAULT, '', DEFAULT, 'f723c46d-3435-5f69-8fc8-52a1740a92ae', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","columns_ref":"usersFields_4dde1b0"},
{"tx":"begin"},
{"affected":1,"sql":"SELECT pg_advisory_xact_lock(hashtextextended('rebac:user_repository_grants:1', 0))"},
{"rows":[[1,"none",null,{"clock_offset_us":49321},{"clock_offset_us":49321}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'retained-org', '', '', 1, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '8a3d9ef5-db23-568e-bc25-d2bf5b4afdc9', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[1,null,{"clock_offset_us":49321},{"clock_offset_us":49321}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'retained-org', 0, 'organization', FALSE, DEFAULT, 'cf46a52d-caa7-5129-a21e-0fb43b7c9dc3', DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'retained-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 1, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 1, \"verify_status\" = 'none', \"uuid\" = '8a3d9ef5-db23-568e-bc25-d2bf5b4afdc9', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-14 09:16:42.118887+00:00"}]},
{"affected":0,"sql_ref":"deleteOrganizationTags_e946702"},
{"rows":[[1,null,{"clock_offset_us":49321},{"clock_offset_us":49321}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 1, 'admin', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"columns":["uuid"],"rows":[["f723c46d-3435-5f69-8fc8-52a1740a92ae"]],"sql":"SELECT \"user\".\"uuid\" FROM \"users\" AS \"user\" WHERE (id = 1) AND \"user\".\"deleted_at\" IS NULL"},
{"tx":"commit"},
{"columns":["id","created_at","updated_at"],"rows":[[2,{"clock_offset_us":53270},{"clock_offset_us":53270}]],"sql":"INSERT INTO \"members\" (\"id\", \"organization_id\", \"user_id\", \"role\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 101, 'admin', '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","bindings":[{"kind":"timestamp","value":"2026-11-14 08:16:42.121166+00:00"}]},
{"tx":"begin"},
{"rows":[[1,"","retained-org","","",1,"","",false,"",true,false,1,"none",{"bytes":"OGEzZDllZjUtZGIyMy01NjhlLWJjMjUtZDJiZjViNGFmZGM5"},null,{"clock_offset_us":49321},{"time":"2026-11-14T09:16:42.118887Z"}]],"sql_ref":"selectOrganizations_cb12587","columns_ref":"organizationsFields_816a592"},
{"rows":[[1,"retained-org",0,"organization",false,null,"cf46a52d-caa7-5129-a21e-0fb43b7c9dc3",{"clock_offset_us":49321},{"clock_offset_us":49321}]],"sql_ref":"selectNamespaces_d290ef6","columns_ref":"namespacesFields_8857af1"},
{"columns":["id"],"rows":[],"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE ((path LIKE 'retained-org/%' ESCAPE '\\')) AND \"repository\".\"deleted_at\" IS NULL"},
{"affected":0,"sql_ref":"deleteOrganizationTags_e946702"},
{"affected":1,"sql_ref":"updateMembers_93bed5d"},
{"affected":1,"sql_ref":"updateOrganizations_427f2d1"},
{"affected":1,"sql_ref":"updateNamespaces_7edc5e3"},
{"affected":0,"sql_ref":"updateAccessTokens_8599980"},
{"rows":[[1,"8a3d9ef5-db23-568e-bc25-d2bf5b4afdc9","cf46a52d-caa7-5129-a21e-0fb43b7c9dc3"]],"sql_ref":"selectStatement_590586b","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[[1,"f723c46d-3435-5f69-8fc8-52a1740a92ae"]],"sql_ref":"selectStatement_6d2e7b3"},
{"rows":[],"sql":"SELECT \"repository_authorization\".\"id\", \"repository_authorization\".\"repository_id\", \"repository_authorization\".\"subject_type\", \"repository_authorization\".\"subject_id\", \"repository_authorization\".\"subject_uuid\", \"repository_authorization\".\"role\", \"repository_authorization\".\"create_user_id\", \"repository_authorization\".\"created_at\", \"repository_authorization\".\"updated_at\" FROM \"repository_authorizations\" AS \"repository_authorization\" WHERE (subject_type = 'organization' AND subject_id IN (1)) ORDER BY \"id\" ASC","columns_ref":"repositoryAuthorizationsFields_e94da0a"},
{"tx":"commit"},
{"rows":[],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\", \"namespace\".\"id\" AS \"namespace__id\", \"namespace\".\"path\" AS \"namespace__path\", \"namespace\".\"user_id\" AS \"namespace__user_id\", \"namespace\".\"namespace_type\" AS \"namespace__namespace_type\", \"namespace\".\"mirrored\" AS \"namespace__mirrored\", \"namespace\".\"deleted_at\" AS \"namespace__deleted_at\", \"namespace\".\"uuid\" AS \"namespace__uuid\", \"namespace\".\"created_at\" AS \"namespace__created_at\", \"namespace\".\"updated_at\" AS \"namespace__updated_at\" FROM \"organizations\" AS \"organization\" LEFT JOIN \"namespaces\" AS \"namespace\" ON (\"namespace\".\"id\" = \"organization\".\"namespace_id\") AND \"namespace\".\"deleted_at\" IS NULL WHERE (organization.path ='retained-org') AND \"organization\".\"deleted_at\" IS NULL","columns_ref":"organizationsFields_602a1da"},
{"rows":[],"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('retained-org')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'retained-org') DESC, namespace.id ASC LIMIT 1","columns_ref":"namespacesFields_5ba20a5"},
{"rows":[[1,"","retained-org","","",1,"","",false,"",true,false,1,"none",{"bytes":"OGEzZDllZjUtZGIyMy01NjhlLWJjMjUtZDJiZjViNGFmZGM5"},{"clock_offset_us":53436},{"clock_offset_us":49321},{"clock_offset_us":53436}]],"sql":"SELECT \"organization\".\"id\", \"organization\".\"name\", \"organization\".\"path\", \"organization\".\"git_path\", \"organization\".\"description\", \"organization\".\"user_id\", \"organization\".\"homepage\", \"organization\".\"logo\", \"organization\".\"verified\", \"organization\".\"org_type\", \"organization\".\"is_root\", \"organization\".\"is_hierarchical\", \"organization\".\"namespace_id\", \"organization\".\"verify_status\", \"organization\".\"uuid\", \"organization\".\"deleted_at\", \"organization\".\"created_at\", \"organization\".\"updated_at\" FROM \"organizations\" AS \"organization\" WHERE (organization.path = 'retained-org' AND organization.is_hierarchical = FALSE) ORDER BY organization.deleted_at IS NULL DESC, organization.id DESC LIMIT 1","columns_ref":"organizationsFields_816a592"},
{"rows":[[1,"retained-org",0,"organization",false,{"clock_offset_us":53436},"cf46a52d-caa7-5129-a21e-0fb43b7c9dc3",{"clock_offset_us":49321},{"clock_offset_us":53436}]],"sql_ref":"selectNamespaces_5390266","columns_ref":"namespacesFields_8857af1"},
{"tx":"begin"},
{"rows":[[1,"","retained-org","","",1,"","",false,"",true,false,1,"none",{"bytes":"OGEzZDllZjUtZGIyMy01NjhlLWJjMjUtZDJiZjViNGFmZGM5"},{"clock_offset_us":53436},{"clock_offset_us":49321},{"clock_offset_us":53436}]],"sql_ref":"selectOrganizations_cb12587","columns_ref":"organizationsFields_816a592"},
{"rows":[[1,"retained-org",0,"organization",false,{"clock_offset_us":53436},"cf46a52d-caa7-5129-a21e-0fb43b7c9dc3",{"clock_offset_us":49321},{"clock_offset_us":53436}]],"sql_ref":"selectNamespaces_d290ef6","columns_ref":"namespacesFields_8857af1"},
{"affected":0,"sql_ref":"deleteOrganizationTags_e946702"},
{"affected":0,"sql_ref":"updateMembers_93bed5d"},
{"affected":0,"sql_ref":"updateOrganizations_427f2d1"},
{"rows":[[1,"8a3d9ef5-db23-568e-bc25-d2bf5b4afdc9","cf46a52d-caa7-5129-a21e-0fb43b7c9dc3"]],"sql_ref":"selectStatement_590586b","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[[1,"f723c46d-3435-5f69-8fc8-52a1740a92ae"]],"sql_ref":"selectStatement_6d2e7b3"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE \"namespaces\" AS \"namespace\" SET deleted_at = NULL WHERE (id = 1)"},
{"tx":"begin"},
{"rows":[[1,"","retained-org","","",1,"","",false,"",true,false,1,"none",{"bytes":"OGEzZDllZjUtZGIyMy01NjhlLWJjMjUtZDJiZjViNGFmZGM5"},{"clock_offset_us":53436},{"clock_offset_us":49321},{"clock_offset_us":53436}]],"sql_ref":"selectOrganizations_cb12587","columns_ref":"organizationsFields_816a592"},
{"rows":[[1,"retained-org",0,"organization",false,null,"cf46a52d-caa7-5129-a21e-0fb43b7c9dc3",{"clock_offset_us":49321},{"clock_offset_us":53436}]],"sql_ref":"selectNamespaces_d290ef6","columns_ref":"namespacesFields_8857af1"},
{"affected":0,"sql_ref":"deleteOrganizationTags_e946702"},
{"affected":0,"sql_ref":"updateMembers_93bed5d"},
{"affected":0,"sql_ref":"updateOrganizations_427f2d1"},
{"affected":1,"sql_ref":"updateNamespaces_7edc5e3"},
{"affected":0,"sql_ref":"updateAccessTokens_8599980"},
{"rows":[[1,"8a3d9ef5-db23-568e-bc25-d2bf5b4afdc9","cf46a52d-caa7-5129-a21e-0fb43b7c9dc3"]],"sql_ref":"selectStatement_590586b","columns_ref":"statementFields_32e160f"},
{"columns":["organization_id","user_uuid"],"rows":[[1,"f723c46d-3435-5f69-8fc8-52a1740a92ae"]],"sql_ref":"selectStatement_6d2e7b3"},
{"tx":"commit"},
{"rows":[[1,"","retained-org","","",1,"","",false,"",true,false,1,"none",{"bytes":"OGEzZDllZjUtZGIyMy01NjhlLWJjMjUtZDJiZjViNGFmZGM5"},{"clock_offset_us":53436},{"clock_offset_us":49321},{"clock_offset_us":53436}]],"sql_ref":"selectOrganizations_e4f0451","columns_ref":"organizationsFields_816a592"},
{"rows":[[1,"retained-org",0,"organization",false,{"clock_offset_us":60132},"cf46a52d-caa7-5129-a21e-0fb43b7c9dc3",{"clock_offset_us":49321},{"clock_offset_us":60132}]],"sql_ref":"selectNamespaces_5390266","columns_ref":"namespacesFields_8857af1"},
{"tx":"begin"},
{"rows":[[2,"none",null,{"clock_offset_us":62575},{"clock_offset_us":62575}]],"sql":"INSERT INTO \"organizations\" (\"id\", \"name\", \"path\", \"git_path\", \"description\", \"user_id\", \"homepage\", \"logo\", \"verified\", \"org_type\", \"is_root\", \"is_hierarchical\", \"namespace_id\", \"verify_status\", \"uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'retained-org', '', '', 0, '', '', FALSE, '', TRUE, FALSE, 0, DEFAULT, '48d45f1d-31a4-5d15-afba-72672ce3039b', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"verify_status\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"organizationsFields_b094c4f"},
{"rows":[[2,null,{"clock_offset_us":62575},{"clock_offset_us":62575}]],"sql":"INSERT INTO \"namespaces\" AS \"namespace\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'retained-org', 0, 'organization', FALSE, DEFAULT, '27b1e07b-4081-592e-8db1-8db793e9c7e2', DEFAULT, DEFAULT) ON CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE SET deleted_at = NULL, namespace_type = 'organization' WHERE (namespace.namespace_type = 'organization') AND (NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"namespacesFields_1669e14"},
{"affected":1,"sql":"UPDATE \"organizations\" AS \"organization\" SET \"name\" = '', \"path\" = 'retained-org', \"git_path\" = '', \"description\" = '', \"user_id\" = 0, \"homepage\" = '', \"logo\" = '', \"verified\" = FALSE, \"org_type\" = '', \"is_root\" = TRUE, \"is_hierarchical\" = FALSE, \"namespace_id\" = 2, \"verify_status\" = 'none', \"uuid\" = '48d45f1d-31a4-5d15-afba-72672ce3039b', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"organization\".\"deleted_at\" IS NULL AND (\"organization\".\"id\" = 2)","bindings":[{"kind":"timestamp","value":"2026-11-14 09:16:42.131007+00:00"}]},
{"tx":"commit"},
{"rows":[[1,"","retained-org","","",1,"","",false,"",true,false,1,"none",{"bytes":"OGEzZDllZjUtZGIyMy01NjhlLWJjMjUtZDJiZjViNGFmZGM5"},{"clock_offset_us":53436},{"clock_offset_us":49321},{"clock_offset_us":53436}]],"sql_ref":"selectOrganizations_e4f0451","columns_ref":"organizationsFields_816a592"},
{"rows":[[1,"retained-org",0,"organization",false,{"clock_offset_us":60132},"cf46a52d-caa7-5129-a21e-0fb43b7c9dc3",{"clock_offset_us":49321},{"clock_offset_us":60132}]],"sql_ref":"selectNamespaces_5390266","columns_ref":"namespacesFields_8857af1"}
]`,
		},
	},
})

// expectAssociationOrganizationCreate pins the namespace upsert guards and authoritative ID link.
func expectAssociationOrganizationCreate(h namespaceAssociationMock, org database.Organization, ns database.Namespace, namespaceRejected bool) {
	core := h.db.BunDB
	org.IsRoot = true
	h.mock.ExpectBegin()
	h.mock.ExpectQuery(core.NewInsert().Model(&org).String()).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(44))
	ns.NamespaceType = database.OrgNamespace
	query := core.NewInsert().Model(&ns).On("CONFLICT (path) WHERE deleted_at IS NULL DO UPDATE").Set("deleted_at = NULL, namespace_type = ?", database.OrgNamespace).
		Where("namespace.namespace_type = ?", database.OrgNamespace).Where("NOT EXISTS (SELECT 1 FROM organizations AS existing WHERE existing.namespace_id = namespace.id)").String()
	rows := sqlmock.NewRows([]string{"id"})
	if !namespaceRejected {
		rows.AddRow(55)
	}
	h.mock.ExpectQuery(query).WillReturnRows(rows)
	if namespaceRejected {
		h.mock.ExpectRollback()
		return
	}
	org.ID = 44
	org.NamespaceID = 55
	org.UpdatedAt = time.Now()
	h.mock.ExpectExec(core.NewUpdate().Model(&org).WherePK().String()).WillReturnResult(sqlmock.NewResult(0, 1))
	h.mock.ExpectCommit()
}

// TestOrganizationStoreNamespaceAssociation verifies ID joins, immutable bindings and guarded namespace reuse.
func TestOrganizationStoreNamespaceAssociation(t *testing.T) {
	runNamespaceAssociationTest(t, func(t *testing.T, h namespaceAssociationMock) {
		setOrgStoreTestDB(t, h.db)
		store := database.NewOrgStore(false, nil)
		core := h.db.BunDB
		org := &database.Organization{Name: "linked-org", UUID: uuid.MustParse("c1dd738c-ff85-4b94-bab4-3fb56e21d2fe")}
		ns := &database.Namespace{Path: "LINKED-ORG", UUID: "independent-organization-namespace"}
		expectAssociationOrganizationCreate(h, *org, *ns, false)
		require.NoError(t, store.Create(t.Context(), org, ns))
		require.Equal(t, ns.ID, org.NamespaceID)
		query := core.NewSelect().Model((*database.Organization)(nil)).Relation("Namespace").Where("organization.uuid = ?", org.UUID.String()).String()
		h.mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"id", "uuid", "namespace_id", "namespace__id", "namespace__uuid"}).AddRow(org.ID, org.UUID.String(), ns.ID, ns.ID, ns.UUID))
		loaded, err := store.FindByUUID(t.Context(), org.UUID.String())
		require.NoError(t, err)
		require.NotNil(t, loaded.Namespace)
		require.Equal(t, ns.ID, loaded.Namespace.ID)
		require.NotEqual(t, loaded.UUID.String(), loaded.Namespace.UUID)
		loaded.NamespaceID = 0
		loaded.Description = "changed"
		loaded.UpdatedAt = time.Now()
		h.mock.ExpectExec(core.NewUpdate().Model(loaded).ExcludeColumn("namespace_id").Where("organization.is_hierarchical = ?", false).WherePK().String()).WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, store.Update(t.Context(), loaded))
	})
}

// TestNamespaceAssociationConcurrentBinding verifies contention errors and ordered guarded writes.
// It does not claim that sqlmock proves PostgreSQL serialization or unique constraints.
func TestNamespaceAssociationConcurrentBinding(t *testing.T) {
	runNamespaceAssociationTest(t, func(t *testing.T, h namespaceAssociationMock) {
		setOrgStoreTestDB(t, h.db)
		store := database.NewOrgStore(false, nil)
		ns := database.Namespace{Path: "shared-namespace", UUID: "orphan-namespace-uuid"}
		for i := range 2 {
			org := &database.Organization{Name: fmt.Sprintf("owner-%d", i), UUID: uuid.New()}
			expectAssociationOrganizationCreate(h, *org, ns, i == 1)
			err := store.Create(t.Context(), org, &ns)
			if i == 0 {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		}
	})
}
