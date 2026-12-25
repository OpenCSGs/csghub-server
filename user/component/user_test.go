package component

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrebac "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rebac"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	mockphone "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/user/component"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// superAdminRoleAssignments builds the stored global grant used by administrator mocks.
func superAdminRoleAssignments() []database.UserRole {
	return []database.UserRole{{RoleCode: "super_admin", Role: &database.Role{IsAdmin: true,
		RoleCode: "super_admin", Permissions: []database.AdminRolePermission{{PermissionCode: types.AdminPermissionAll}},
	}}}
}

// userRoleOutputCase describes the authorization facts expected in a full user response.
type userRoleOutputCase struct {
	name           string
	user           database.User
	wantRoles      []string
	wantAdmin      bool
	wantSuperAdmin bool
}

// userRoleOutputCases keeps user and JWT response tests aligned on role assignments rather than legacy role names.
func userRoleOutputCases() []userRoleOutputCase {
	globalRole := &database.Role{IsAdmin: true,
		RoleCode: "owner",
		Permissions: []database.AdminRolePermission{
			{RoleCode: "owner", PermissionCode: types.AdminPermissionAll},
		},
	}
	cases := []userRoleOutputCase{
		{
			name:      "global grant on a custom role",
			user:      database.User{RoleAssignments: []database.UserRole{{RoleCode: "owner", Role: globalRole}}},
			wantRoles: []string{"owner"}, wantAdmin: true, wantSuperAdmin: true,
		},
		{
			name: "scoped administrator and ordinary role",
			user: database.User{RoleAssignments: []database.UserRole{
				{RoleCode: "personal_user"},
				{RoleCode: "content_operator", Role: &database.Role{IsAdmin: true,
					RoleCode: "content_operator",
					Permissions: []database.AdminRolePermission{
						{RoleCode: "content_operator", PermissionCode: types.AdminAssetModel},
					},
				}},
			}},
			wantRoles: []string{"personal_user", "content_operator"}, wantAdmin: true,
		},
		{
			name:      "administrator role name has no implicit grant",
			user:      database.User{RoleAssignments: []database.UserRole{{RoleCode: "super_admin"}}},
			wantRoles: []string{"super_admin"},
		},
		{
			name: "revoked administrator assignment",
			user: database.User{RoleAssignments: []database.UserRole{
				{RoleCode: "owner", Role: globalRole, DeletedAt: time.Unix(1, 0)},
				{RoleCode: "personal_user"},
			}},
			wantRoles: []string{"personal_user"},
		},
		{name: "legacy roles are not a fallback", wantRoles: []string{}},
	}
	for i := range cases {
		cases[i].user.ID = 1
		cases[i].user.UUID = "test-user-uuid"
		cases[i].user.Username = "testuser"
		cases[i].user.RoleMask = "admin,super_user"
	}
	return cases
}

func TestUserComponent_CheckIfUserIsLastOrgAdmin(t *testing.T) {
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockOrgStore.EXPECT().IsLastOrganizationAdmin(context.TODO(), "user1").Return(false, nil)
	mockOrgStore.EXPECT().IsLastOrganizationAdmin(context.TODO(), "user2").Return(true, nil)
	uc := &userComponentImpl{
		orgStore: mockOrgStore,
	}

	has, err := uc.CheckIfUserIsLastOrgAdmin(context.TODO(), "user1")
	require.Nil(t, err)
	require.False(t, has)

	has, err = uc.CheckIfUserIsLastOrgAdmin(context.TODO(), "user2")
	require.Nil(t, err)
	require.True(t, has)
}
func TestUserComponent_FindByUUIDs(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)

	uuids := []string{"uuid1", "uuid2"}

	mockUserStore.EXPECT().FindByUUIDs(context.TODO(), uuids).Return([]*database.User{
		{
			ID:       1,
			Username: "user1",
		},
		{
			ID:       2,
			Username: "user2",
		},
	}, nil)

	uc := &userComponentImpl{
		userStore: mockUserStore,
	}

	users, err := uc.FindByUUIDs(context.TODO(), uuids)

	require.Nil(t, err)
	require.Len(t, users, 2)

	require.Equal(t, int64(1), users[0].ID)
	require.Equal(t, "user1", users[0].Username)
	require.Empty(t, users[0].Email)

	require.Equal(t, int64(2), users[1].ID)
	require.Equal(t, "user2", users[1].Username)
	require.Empty(t, users[1].Email)
}

func TestUserComponent_GetAdminUserUUIDs(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		ctx := context.Background()
		expectedUUIDs := []string{"admin-uuid", "super-user-uuid"}
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().GetAdminUserUUIDs(ctx).Return(expectedUUIDs, nil)
		uc := &userComponentImpl{userStore: mockUserStore}

		adminUUIDs, err := uc.GetAdminUserUUIDs(ctx)

		require.NoError(t, err)
		require.Equal(t, expectedUUIDs, adminUUIDs)
	})

	t.Run("store error", func(t *testing.T) {
		ctx := context.Background()
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().GetAdminUserUUIDs(ctx).Return(nil, errors.New("database error"))
		uc := &userComponentImpl{userStore: mockUserStore}

		adminUUIDs, err := uc.GetAdminUserUUIDs(ctx)

		require.Nil(t, adminUUIDs)
		require.ErrorContains(t, err, "failed to get admin user uuids")
	})
}

func TestUserComponent_GetAdminEmails(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		ctx := context.Background()
		expectedEmails := []string{"admin@example.com", "super-user@example.com"}
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().GetAdminEmails(ctx).Return(expectedEmails, nil)
		uc := &userComponentImpl{userStore: mockUserStore}

		adminEmails, err := uc.GetAdminEmails(ctx)

		require.NoError(t, err)
		require.Equal(t, expectedEmails, adminEmails)
	})

	t.Run("store error", func(t *testing.T) {
		ctx := context.Background()
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().GetAdminEmails(ctx).Return(nil, errors.New("database error"))
		uc := &userComponentImpl{userStore: mockUserStore}

		adminEmails, err := uc.GetAdminEmails(ctx)

		require.Nil(t, adminEmails)
		require.ErrorContains(t, err, "failed to get admin emails")
	})
}

func TestUserComponent_SoftDelete(t *testing.T) {
	ctx := context.Background()
	user := database.User{ID: 1, Username: "user1", UUID: "user1-uuid"}
	store := mockdb.NewMockUserStore(t)
	audit := mockdb.NewMockAuditLogStore(t)
	authorizer := mockrebac.NewMockAuthorizer(t)
	store.EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Once()
	store.EXPECT().SoftDeleteUserAndRelations(ctx, user, types.CloseAccountReq{}).Return(nil).Once()
	store.EXPECT().FindByUsernameWithDeleted(ctx, user.Username).Return(user, nil).Once()
	audit.EXPECT().Create(ctx, mock.Anything).Return(nil).Once()
	c := &userComponentImpl{userStore: store, audit: audit, rebac: authorizer}
	require.Error(t, c.SoftDelete(ctx, "other", user.Username, types.CloseAccountReq{}))
	require.NoError(t, c.SoftDelete(ctx, user.Username, user.Username, types.CloseAccountReq{}))
	authorizer.AssertNotCalled(t, "Write", mock.Anything, mock.Anything)
	authorizer.AssertNotCalled(t, "Delete", mock.Anything, mock.Anything)
}

func TestUserComponent_ResetUserTags(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		Username: "user1",
		UUID:     "uuid1",
	}
	tagIds := []int64{1, 2}
	mockUserStore.EXPECT().FindByUUID(context.TODO(), user.UUID).Return(user, nil)
	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), tagIds).Return(nil)
	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), user.ID, mock.Anything).Return(nil)
	uc := &userComponentImpl{
		userStore: mockUserStore,
		ts:        mockTagStore,
		uts:       mockUserTagStore,
	}

	err := uc.ResetUserTags(context.TODO(), user.UUID, tagIds)
	require.Nil(t, err)
}

func TestVisibleProfileTags(t *testing.T) {
	rows := []*database.Tag{
		{ID: 1, Name: "low_priority", Category: "user", Group: "user", Scope: types.UserTagScope},
		{ID: 2, Name: "priority:100", Category: "user", Group: "user", Scope: types.UserTagScope},
		{ID: 3, Name: "Automotive", Category: "industry", Scope: types.ModelTagScope},
		{ID: 4, Name: "priority:99", Category: "topic", Scope: types.ModelTagScope},
	}
	tags := visibleProfileTags(rows)
	ids := make([]int64, 0, len(tags))
	for _, tag := range tags {
		ids = append(ids, tag.ID)
	}
	// Operator routing tags stay out of the public profile; an ordinary tag
	// that merely shares the naming from another scope remains visible.
	require.ElementsMatch(t, []int64{3, 4}, ids)
}

func TestUserComponent_AdminGetUserTags(t *testing.T) {
	t.Run("by uuid without falling back to username", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		target := database.User{ID: 11, Username: "target", UUID: "target-uuid"}
		mockUserStore.EXPECT().FindByUUID(context.TODO(), "target-uuid").Return(&target, nil)
		mockUserTagStore := mockdb.NewMockUserTagStore(t)
		mockUserTagStore.EXPECT().GetUserTags(context.TODO(), target.ID).Return([]*database.Tag{
			{ID: 1, Name: "low_priority", Category: "user", Group: "user", Scope: types.UserTagScope},
			{ID: 2, Name: "Automotive", Category: "industry", Scope: types.ModelTagScope},
		}, nil)
		uc := &userComponentImpl{userStore: mockUserStore, uts: mockUserTagStore}

		tags, err := uc.AdminGetUserTags(context.TODO(), "target-uuid")
		require.Nil(t, err)
		// Administrators see the routing tag; only user-scope tags are returned.
		require.Len(t, tags, 1)
		require.Equal(t, "low_priority", tags[0].Name)
		require.Equal(t, "user", string(tags[0].Scope))
	})

	t.Run("by username falls back after a uuid miss", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		target := database.User{ID: 12, Username: "target2", UUID: "target2-uuid"}
		mockUserStore.EXPECT().FindByUUID(context.TODO(), "target2").Return(nil, errorx.ErrDatabaseNoRows)
		mockUserStore.EXPECT().FindByUsername(context.TODO(), "target2").Return(target, nil)
		mockUserTagStore := mockdb.NewMockUserTagStore(t)
		mockUserTagStore.EXPECT().GetUserTags(context.TODO(), target.ID).Return([]*database.Tag{
			{ID: 3, Name: "priority:50", Category: "user", Group: "user", Scope: types.UserTagScope},
		}, nil)
		uc := &userComponentImpl{userStore: mockUserStore, uts: mockUserTagStore}

		tags, err := uc.AdminGetUserTags(context.TODO(), "target2")
		require.Nil(t, err)
		require.Len(t, tags, 1)
		require.Equal(t, "priority:50", tags[0].Name)
	})
}

func TestUserComponent_AdminResetUserTags(t *testing.T) {
	t.Run("writes user-scope tags and passes audit metadata to the store", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		user := database.User{ID: 7, Username: "target", UUID: "target-uuid"}
		tagIds := []int64{1, 2}
		mockUserStore.EXPECT().FindByUUID(context.TODO(), "target").Return(&user, nil)
		mockTagStore := mockdb.NewMockTagStore(t)
		mockTagStore.EXPECT().CheckTagIDsExistInScope(context.TODO(), tagIds, types.UserTagScope, "").Return(nil)
		mockUserTagStore := mockdb.NewMockUserTagStore(t)
		mockUserTagStore.EXPECT().ResetUserTagsAsOperator(context.TODO(), database.UserTagOperatorResetRequest{
			UserID: user.ID, TagIDs: tagIds, OperatorID: "operator-uuid", UserUUID: user.UUID, UserName: "operator-name",
		}).
			Return([]*database.Tag{{ID: 11, Name: "low_priority"}}, nil)
		uc := &userComponentImpl{userStore: mockUserStore, ts: mockTagStore, uts: mockUserTagStore}

		require.Nil(t, uc.AdminResetUserTags(context.TODO(), "target", tagIds, "operator-uuid", "operator-name"))
	})

	t.Run("resolves a username after a uuid miss", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		user := database.User{ID: 13, Username: "target5", UUID: "target5-uuid"}
		mockUserStore.EXPECT().FindByUUID(context.TODO(), "target5").Return(nil, errorx.ErrDatabaseNoRows)
		mockUserStore.EXPECT().FindByUsername(context.TODO(), "target5").Return(user, nil)
		mockTagStore := mockdb.NewMockTagStore(t)
		mockTagStore.EXPECT().CheckTagIDsExistInScope(context.TODO(), []int64{5}, types.UserTagScope, "").Return(nil)
		mockUserTagStore := mockdb.NewMockUserTagStore(t)
		mockUserTagStore.EXPECT().ResetUserTagsAsOperator(context.TODO(), database.UserTagOperatorResetRequest{
			UserID: user.ID, TagIDs: []int64{5}, OperatorID: "operator-uuid", UserUUID: user.UUID, UserName: "operator-name",
		}).Return(nil, nil)
		uc := &userComponentImpl{userStore: mockUserStore, ts: mockTagStore, uts: mockUserTagStore}

		require.Nil(t, uc.AdminResetUserTags(context.TODO(), "target5", []int64{5}, "operator-uuid", "operator-name"))
	})

	t.Run("deduplicates ids before validating and writing", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		user := database.User{ID: 8, Username: "target2", UUID: "target2-uuid"}
		mockUserStore.EXPECT().FindByUUID(context.TODO(), "target2").Return(&user, nil)
		mockTagStore := mockdb.NewMockTagStore(t)
		mockTagStore.EXPECT().CheckTagIDsExistInScope(context.TODO(), []int64{3}, types.UserTagScope, "").Return(nil)
		mockUserTagStore := mockdb.NewMockUserTagStore(t)
		mockUserTagStore.EXPECT().ResetUserTagsAsOperator(context.TODO(), database.UserTagOperatorResetRequest{
			UserID: user.ID, TagIDs: []int64{3}, OperatorID: "operator-uuid", UserUUID: user.UUID, UserName: "operator-name",
		}).Return(nil, nil)
		uc := &userComponentImpl{userStore: mockUserStore, ts: mockTagStore, uts: mockUserTagStore}

		require.Nil(t, uc.AdminResetUserTags(context.TODO(), "target2", []int64{3, 3}, "operator-uuid", "operator-name"))
	})

	t.Run("rejects non-positive ids instead of clearing the set", func(t *testing.T) {
		for _, ids := range [][]int64{{0}, {-1}, {3, 0}} {
			mockUserStore := mockdb.NewMockUserStore(t)
			user := database.User{ID: 12, Username: "target4", UUID: "target4-uuid"}
			mockUserStore.EXPECT().FindByUUID(context.TODO(), "target4").Return(&user, nil)
			uc := &userComponentImpl{userStore: mockUserStore}

			err := uc.AdminResetUserTags(context.TODO(), "target4", ids, "operator-uuid", "operator-name")
			require.ErrorIs(t, err, ErrInvalidUserTagIDs, "ids %v must be rejected", ids)
		}
	})

	t.Run("rejects tags outside the user scope", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		user := database.User{ID: 10, Username: "target3", UUID: "target3-uuid"}
		mockUserStore.EXPECT().FindByUUID(context.TODO(), "target3").Return(&user, nil)
		mockTagStore := mockdb.NewMockTagStore(t)
		mockTagStore.EXPECT().CheckTagIDsExistInScope(context.TODO(), []int64{129}, types.UserTagScope, "").
			Return(database.ErrTagIDsNotFoundInScope)
		uc := &userComponentImpl{userStore: mockUserStore, ts: mockTagStore}

		err := uc.AdminResetUserTags(context.TODO(), "target3", []int64{129}, "operator-uuid", "operator-name")
		require.ErrorIs(t, err, ErrInvalidUserTagIDs)
	})

	t.Run("propagates non-miss lookup errors", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUUID(context.TODO(), "broken").Return(nil, errors.New("db down"))
		uc := &userComponentImpl{userStore: mockUserStore}

		err := uc.AdminResetUserTags(context.TODO(), "broken", []int64{1}, "operator-uuid", "operator-name")
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrInvalidUserTagIDs)
		require.NotErrorIs(t, err, errorx.ErrUserNotFound)
	})

	t.Run("missing username maps to user not found", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUUID(context.TODO(), "ghost").Return(nil, errorx.ErrDatabaseNoRows)
		mockUserStore.EXPECT().FindByUsername(context.TODO(), "ghost").Return(database.User{}, errorx.ErrDatabaseNoRows)
		uc := &userComponentImpl{userStore: mockUserStore}

		err := uc.AdminResetUserTags(context.TODO(), "ghost", []int64{1}, "operator-uuid", "operator-name")
		require.ErrorIs(t, err, errorx.ErrUserNotFound)
	})
}

func TestUserComponent_Delete(t *testing.T) {
	ctx := context.Background()
	user := database.User{ID: 2, Username: "user2", UUID: "user2-uuid"}
	operator := database.User{ID: 1, Username: "operator"}
	store := mockdb.NewMockUserStore(t)
	audit := mockdb.NewMockAuditLogStore(t)
	authorizer := mockrebac.NewMockAuthorizer(t)
	store.EXPECT().FindByUsernameWithDeleted(ctx, user.Username).Return(user, nil).Once()
	store.EXPECT().FindByUsername(ctx, operator.Username).Return(operator, nil).Once()
	store.EXPECT().DeleteUserAndRelations(ctx, user, types.CloseAccountReq{}).Return(nil).Once()
	audit.EXPECT().Create(ctx, mock.Anything).Return(nil).Once()
	c := &userComponentImpl{userStore: store, audit: audit, rebac: authorizer, config: &config.Config{}}
	require.NoError(t, c.Delete(ctx, operator.Username, user.Username))
	authorizer.AssertNotCalled(t, "Write", mock.Anything, mock.Anything)
	authorizer.AssertNotCalled(t, "Delete", mock.Anything, mock.Anything)
}

// TestUserComponent_UpdateByUUID_UpdateUserName keeps explicit local renames independent of SSO login names.
func TestUserComponent_UpdateByUUID_UpdateUserName(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:                1,
		UUID:              "user1",
		Username:          "user1",
		Phone:             "13626487789",
		PhoneArea:         "+86",
		RegProvider:       "casdoor",
		CanChangeUserName: true,
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().FindByUUID(context.TODO(), mock.Anything).Return(user, nil)

	mockUserStore.EXPECT().FindByUsername(mock.Anything, "new_user1").Return(database.User{}, nil)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, user.ID, "user1", map[string]string{"username": "new_user1"}).Return(nil)

	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().FindByPath(mock.Anything, "new_user1").Return(database.Namespace{}, sql.ErrNoRows)

	ssomock := mockrpc.NewMockSSOInterface(t)
	ssomock.EXPECT().IsExistByName(mock.Anything, "new_user1").Return(false, nil)

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)
	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(false)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		nsStore:    mockNamespaceStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var newUserName = "new_user1"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:        &userUUID,
		OpUser:      "user1",
		NewUserName: &newUserName,
	})
	require.Nil(t, err)
	ssomock.AssertNotCalled(t, "UpdateUserInfo", mock.Anything, mock.Anything)
}

// TestUserComponent_canChangeUserName_NamespaceConflict rejects a rename into a
// name already reserved by an active namespace (for example an organization),
// instead of failing later on the namespace path unique index.
func TestUserComponent_canChangeUserName_NamespaceConflict(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := database.User{ID: 1, UUID: "user1", Username: "user1", CanChangeUserName: true}
	mockUserStore.EXPECT().FindByUsername(mock.Anything, "taken-org").Return(database.User{}, sql.ErrNoRows)

	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().FindByPath(mock.Anything, "taken-org").Return(database.Namespace{
		ID: 7, Path: "taken-org", UserID: 99, NamespaceType: database.OrgNamespace,
	}, nil)

	uc := &userComponentImpl{
		userStore: mockUserStore,
		nsStore:   mockNamespaceStore,
	}

	can, reason := uc.canChangeUserName(context.TODO(), user, user, "taken-org")
	require.False(t, can)
	require.Contains(t, reason, "new username 'taken-org' already exists")
}

// TestUserComponent_canChangeUserName_CaseOnlySelfRename allows a case-only
// rename whose lookup resolves to the user's own personal namespace: the
// case-insensitive namespace match must not reject APPLE -> Apple.
func TestUserComponent_canChangeUserName_CaseOnlySelfRename(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := database.User{ID: 1, UUID: "user1", Username: "APPLE", CanChangeUserName: true}
	mockUserStore.EXPECT().FindByUsername(mock.Anything, "Apple").Return(database.User{}, sql.ErrNoRows)

	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().FindByPath(mock.Anything, "Apple").Return(database.Namespace{
		ID: 7, Path: "APPLE", UserID: 1, NamespaceType: database.UserNamespace,
	}, nil)

	uc := &userComponentImpl{
		userStore: mockUserStore,
		nsStore:   mockNamespaceStore,
	}

	can, reason := uc.canChangeUserName(context.TODO(), user, user, "Apple")
	require.True(t, can)
	require.Empty(t, reason)
}

// TestUserComponent_canChangeUserName_CaseVariantOwnedByOther rejects a rename
// whose name only differs in case from another entity's active namespace.
func TestUserComponent_canChangeUserName_CaseVariantOwnedByOther(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := database.User{ID: 1, UUID: "user1", Username: "APPLE", CanChangeUserName: true}
	mockUserStore.EXPECT().FindByUsername(mock.Anything, "Apple").Return(database.User{}, sql.ErrNoRows)

	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().FindByPath(mock.Anything, "Apple").Return(database.Namespace{
		ID: 7, Path: "apple", UserID: 99, NamespaceType: database.OrgNamespace,
	}, nil)

	uc := &userComponentImpl{
		userStore: mockUserStore,
		nsStore:   mockNamespaceStore,
	}

	can, reason := uc.canChangeUserName(context.TODO(), user, user, "Apple")
	require.False(t, can)
	require.Contains(t, reason, "new username 'Apple' already exists")
}

// TestUserComponent_canChangeUserName_NamespaceLookupError fails closed when
// the namespace ownership lookup errors, instead of allowing a conflicting
// rename to fail later on the namespace path unique index.
func TestUserComponent_canChangeUserName_NamespaceLookupError(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := database.User{ID: 1, UUID: "user1", Username: "user1", CanChangeUserName: true}
	mockUserStore.EXPECT().FindByUsername(mock.Anything, "new_name").Return(database.User{}, sql.ErrNoRows)

	mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
	mockNamespaceStore.EXPECT().FindByPath(mock.Anything, "new_name").Return(database.Namespace{}, errors.New("database connection error"))

	uc := &userComponentImpl{
		userStore: mockUserStore,
		nsStore:   mockNamespaceStore,
	}

	can, reason := uc.canChangeUserName(context.TODO(), user, user, "new_name")
	require.False(t, can)
	require.Contains(t, reason, "failed to check new username existence in namespaces")
}

// TestUserComponent_UpdateByUUID_UpdateEmail updates only email even when unchanged local identity and phone are submitted.
func TestUserComponent_UpdateByUUID_UpdateEmail(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "APPLE_abcd",
		Phone:       "13626487789",
		PhoneArea:   "+86",
		Gender:      "male",
		Email:       "old@example.com",
		RegProvider: "casdoor",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().FindByEmail(mock.Anything, "new@example.com").Return(database.User{ID: 0}, sql.ErrNoRows)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)

	ssomock := mockrpc.NewMockSSOInterface(t)
	ssomock.EXPECT().IsExistByEmail(mock.Anything, "new@example.com").Return(false, nil)
	ssomock.EXPECT().UpdateUserInfo(mock.Anything, mock.MatchedBy(func(params *rpc.SSOUpdateUserInfo) bool {
		return *params == (rpc.SSOUpdateUserInfo{UUID: "user1", Email: "new@example.com"})
	})).Return(nil)

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	mockCache := mockVerifiedEmail(t, user.UUID)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(true)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		cache:      mockCache,
		userPhonec: phonec,
	}
	waitForUpdate := expectProfileUpdate(t, uc)
	var userUUID = "user1"
	var newEmail = "new@example.com"
	var code = "123456"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:                  &userUUID,
		OpUser:                "APPLE_abcd",
		NewUserName:           &user.Username,
		Phone:                 &user.Phone,
		Email:                 &newEmail,
		EmailVerificationCode: &code,
	})
	require.Nil(t, err)
	waitForUpdate()
}

// TestUserComponent_UpdateByUUID_NoSyncWhenUsernameNotChanged excludes an echoed name from both local and SSO writes.
func TestUserComponent_UpdateByUUID_NoSyncWhenUsernameNotChanged(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "user1",
		RegProvider: "casdoor",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, user.ID, user.Username, map[string]string{}).Return(nil).Once()

	ssomock := mockrpc.NewMockSSOInterface(t)
	// SSO sync should NOT be called when username doesn't change

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(false)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var sameUserName = "user1" // same as current username
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:        &userUUID,
		OpUser:      "user1",
		NewUserName: &sameUserName,
	})
	require.Nil(t, err)
}

// TestUserComponent_ChangedProfileFields covers partial edits, explicit clearing and exact-case username changes.
func TestUserComponent_ChangedProfileFields(t *testing.T) {
	before := &database.User{
		ID: 42, UUID: "stable-uuid", Username: "APPLE", CanChangeUserName: true,
		NickName: "Old name", Email: "old@example.com", Avatar: "old-avatar", Bio: "old bio",
		Homepage: "old-homepage", Phone: "123", PhoneArea: "+86", RoleMask: "personal_user",
	}
	changedName, empty, sameName, caseChange := "New name", "", "APPLE", "Apple"
	newEmail, newAvatar, newHome, newPhone, newArea := "new@example.com", "new-avatar", "new-homepage", "456", "1"
	for _, tc := range []struct {
		name string
		req  types.UpdateUserRequest
		want map[string]string
	}{
		{name: "no fields", want: map[string]string{}},
		{name: "nickname and clear bio with echoed stale username", req: types.UpdateUserRequest{NewUserName: &sameName, Nickname: &changedName, Bio: &empty}, want: map[string]string{"name": "New name", "bio": ""}},
		{name: "unchanged email", req: types.UpdateUserRequest{Email: &before.Email}, want: map[string]string{}},
		{name: "case-only explicit rename", req: types.UpdateUserRequest{NewUserName: &caseChange}, want: map[string]string{"username": "Apple"}},
		{name: "all remaining profile fields", req: types.UpdateUserRequest{Email: &newEmail, Avatar: &newAvatar, Homepage: &newHome, Phone: &newPhone, PhoneArea: &newArea}, want: map[string]string{"email": newEmail, "avatar": newAvatar, "homepage": newHome, "phone": newPhone, "phone_area": "+1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := (&userComponentImpl{}).setChangedProps(before, &tc.req)
			require.Equal(t, tc.want, changedProfileFields(before, after))
			require.Equal(t, before.Username == after.Username, after.CanChangeUserName)
			require.Equal(t, "APPLE", before.Username, "the read snapshot must remain unchanged")
			require.True(t, before.CanChangeUserName)
		})
	}
}

// TestUserComponent_UpdateByUUID_NoSyncWhenEmailNotChanged avoids SSO contact writes when the submitted email is unchanged.
func TestUserComponent_UpdateByUUID_NoSyncWhenEmailNotChanged(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "user1",
		Email:       "user1@example.com",
		RegProvider: "casdoor",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)

	ssomock := mockrpc.NewMockSSOInterface(t)
	// SSO sync should NOT be called when email doesn't change

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(false)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var sameEmail = "user1@example.com" // same as current email
	var code = "123456"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:                  &userUUID,
		OpUser:                "user1",
		Email:                 &sameEmail,
		EmailVerificationCode: &code,
	})
	require.Nil(t, err)
}

// TestUserComponent_UpdateByUUID_NoSyncForNonSSOUser persists local contact changes without calling SSO.
func TestUserComponent_UpdateByUUID_NoSyncForNonSSOUser(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "user1",
		Email:       "old@example.com",
		RegProvider: "default", // non-SSO user
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().FindByEmail(mock.Anything, "new@example.com").Return(database.User{ID: 0}, sql.ErrNoRows)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)

	ssomock := mockrpc.NewMockSSOInterface(t)
	// SSO sync should NOT be called for non-SSO users

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	mockCache := mockVerifiedEmail(t, user.UUID)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(false)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		cache:      mockCache,
		userPhonec: phonec,
	}
	waitForUpdate := expectProfileUpdate(t, uc)
	var userUUID = "user1"
	var newEmail = "new@example.com"
	var code = "123456"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:                  &userUUID,
		OpUser:                "user1",
		Email:                 &newEmail,
		EmailVerificationCode: &code,
	})
	require.Nil(t, err)
	waitForUpdate()
}

// TestUserComponent_UpdateByUUID_NoSyncWhenOnlyOtherFieldsChanged keeps ordinary profile edits independent of SSO.
func TestUserComponent_UpdateByUUID_NoSyncWhenOnlyOtherFieldsChanged(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "user1",
		Email:       "user1@example.com",
		RegProvider: "casdoor",
		Avatar:      "https://example.com/avatar.jpg",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)

	ssomock := mockrpc.NewMockSSOInterface(t)
	// SSO sync should NOT be called when only other fields (like avatar, bio) change

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(false)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var avatar = "https://example.com/avatar.jpg"
	var bio = "New bio"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:   &userUUID,
		OpUser: "user1",
		Avatar: &avatar,
		Bio:    &bio,
	})
	require.Nil(t, err)
}

// TestUserComponent_UpdateByUUID_IgnoresLegacyRoles verifies profile updates cannot change stored roles through JSON input.
func TestUserComponent_UpdateByUUID_IgnoresLegacyRoles(t *testing.T) {
	for _, tt := range []struct {
		name         string
		operator     string
		payload      string
		wantNickname string
	}{
		{"self adds roles", "user1", `{"name":"Updated name","roles":["admin","super_admin"]}`, "Updated name"},
		{"self clears roles", "user1", `{"name":"Updated name","roles":[]}`, "Updated name"},
		{"admin adds roles for another user", "admin", `{"name":"Updated name","roles":["admin","super_admin"]}`, "Updated name"},
		{"admin clears roles for another user", "admin", `{"name":"Updated name","roles":[]}`, "Updated name"},
		{"self sends only roles", "user1", `{"roles":["super_admin"]}`, "Original name"},
		{"admin sends only roles for another user", "admin", `{"roles":[]}`, "Original name"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.operator == "admin" {
				ctx = types.WithAdminAuthorization(ctx)
			}
			user := &database.User{
				ID:       1,
				UUID:     "user1",
				Username: "user1",
				NickName: "Original name",
				RoleMask: "personal_user,custom_role",
			}
			var req types.UpdateUserRequest
			require.NoError(t, json.Unmarshal([]byte(tt.payload), &req))
			req.UUID = &user.UUID
			req.OpUser = tt.operator

			mockUserStore := mockdb.NewMockUserStore(t)
			mockUserStore.EXPECT().FindByUUID(ctx, user.UUID).Return(user, nil)
			if tt.operator != user.Username {
				mockUserStore.EXPECT().FindByUsername(ctx, tt.operator, types.UserWithAdminPermissions).Return(database.User{
					ID: 2, Username: tt.operator, RoleAssignments: superAdminRoleAssignments(),
				}, nil).Once()
			}
			expectedChanges := map[string]string{}
			if tt.wantNickname != user.NickName {
				expectedChanges["name"] = tt.wantNickname
			}
			mockUserStore.EXPECT().UpdateProfile(ctx, user.ID, user.Username, expectedChanges).Return(nil).Once()

			mockTagStore := mockdb.NewMockTagStore(t)
			mockTagStore.EXPECT().CheckTagIDsExist(ctx, req.TagIDs).Return(nil)
			mockUserTagStore := mockdb.NewMockUserTagStore(t)
			mockUserTagStore.EXPECT().ResetUserTags(ctx, user.ID, req.TagIDs).Return(nil)
			phonec := mockphone.NewMockUserPhoneComponent(t)
			phonec.EXPECT().NeedPhoneChange().Return(false)
			uc := &userComponentImpl{
				userStore:  mockUserStore,
				sso:        mockrpc.NewMockSSOInterface(t),
				config:     &config.Config{},
				once:       &sync.Once{},
				ts:         mockTagStore,
				uts:        mockUserTagStore,
				userPhonec: phonec,
			}

			require.NoError(t, uc.UpdateByUUID(ctx, &req))
			require.Equal(t, "personal_user,custom_role", user.RoleMask)
		})
	}
}

// TestUserComponent_UpdateByUUID_RollbackWhenDBUpdateFails restores only email after a failed local write for a renamed user.
func TestUserComponent_UpdateByUUID_RollbackWhenDBUpdateFails(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "APPLE_abcd",
		Phone:       "13626487789",
		PhoneArea:   "+86",
		Gender:      "male",
		Email:       "old@example.com",
		RegProvider: "casdoor",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().FindByEmail(mock.Anything, "new@example.com").Return(database.User{ID: 0}, sql.ErrNoRows)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(errors.New("database error"))

	ssomock := mockrpc.NewMockSSOInterface(t)
	ssomock.EXPECT().IsExistByEmail(mock.Anything, "new@example.com").Return(false, nil)
	// First SSO update should succeed
	ssomock.EXPECT().UpdateUserInfo(mock.Anything, mock.MatchedBy(func(params *rpc.SSOUpdateUserInfo) bool {
		return *params == (rpc.SSOUpdateUserInfo{UUID: "user1", Email: "new@example.com"})
	})).Return(nil)
	// Rollback should be called when DB update fails
	ssomock.EXPECT().UpdateUserInfo(mock.Anything, mock.MatchedBy(func(params *rpc.SSOUpdateUserInfo) bool {
		return *params == (rpc.SSOUpdateUserInfo{UUID: "user1", Email: "old@example.com"})
	})).Return(nil)

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	mockCache := mockVerifiedEmail(t, user.UUID)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(true)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		cache:      mockCache,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var newEmail = "new@example.com"
	var code = "123456"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:                  &userUUID,
		OpUser:                "APPLE_abcd",
		NewUserName:           &user.Username,
		Phone:                 &user.Phone,
		Email:                 &newEmail,
		EmailVerificationCode: &code,
	})
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "failed to update user in db")
}

// TestUserComponent_UpdateByUUID_CombinedContactChanges keeps forward and compensating fields symmetric.
func TestUserComponent_UpdateByUUID_CombinedContactChanges(t *testing.T) {
	for _, failDB := range []bool{false, true} {
		t.Run(fmt.Sprintf("database_failure_%t", failDB), func(t *testing.T) {
			ctx := context.Background()
			user := &database.User{ID: 1, UUID: "u1", Username: "APPLE_abcd", Email: "old@example.com", Phone: "13626487789", PhoneArea: "+86", Gender: "male", RegProvider: "casdoor"}
			store := mockdb.NewMockUserStore(t)
			store.EXPECT().FindByUUID(mock.Anything, user.UUID).Return(user, nil)
			store.EXPECT().FindByEmail(mock.Anything, "new@example.com").Return(database.User{}, sql.ErrNoRows)
			var dbErr error
			if failDB {
				dbErr = errors.New("database error")
			}
			store.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(dbErr).Once()
			sso := mockrpc.NewMockSSOInterface(t)
			sso.EXPECT().IsExistByEmail(mock.Anything, "new@example.com").Return(false, nil)
			sso.EXPECT().UpdateUserInfo(mock.Anything, &rpc.SSOUpdateUserInfo{UUID: "u1", Email: "new@example.com", Phone: "13800138000", PhoneArea: "+86"}).Return(nil).Once()
			if failDB {
				sso.EXPECT().UpdateUserInfo(mock.Anything, &rpc.SSOUpdateUserInfo{UUID: "u1", Email: "old@example.com", Phone: "13626487789", PhoneArea: "+86"}).Return(nil).Once()
			}
			tags := mockdb.NewMockTagStore(t)
			tags.EXPECT().CheckTagIDsExist(mock.Anything, mock.Anything).Return(nil)
			userTags := mockdb.NewMockUserTagStore(t)
			userTags.EXPECT().ResetUserTags(mock.Anything, mock.Anything, mock.Anything).Return(nil)
			cache := mockVerifiedEmail(t, user.UUID)
			phone := mockphone.NewMockUserPhoneComponent(t)
			phone.EXPECT().NeedPhoneChange().Return(true)
			phone.EXPECT().CanChangePhone(mock.Anything, mock.Anything, "13800138000").Return(true, nil)
			cfg := &config.Config{}
			cfg.SSOType = "casdoor"
			uc := &userComponentImpl{userStore: store, sso: sso, config: cfg, once: &sync.Once{}, ts: tags, uts: userTags, cache: cache, userPhonec: phone}
			waitForUpdate := func() {}
			if !failDB {
				waitForUpdate = expectProfileUpdate(t, uc)
			}
			email, number, area, code := "new@example.com", "13800138000", "+86", "123456"
			err := uc.UpdateByUUID(ctx, &types.UpdateUserRequest{UUID: &user.UUID, OpUser: user.Username, NewUserName: &user.Username, Email: &email, Phone: &number, PhoneArea: &area, EmailVerificationCode: &code})
			if failDB {
				require.ErrorIs(t, err, dbErr)
			} else {
				require.NoError(t, err)
				waitForUpdate()
			}
		})
	}
}

// TestUserComponent_UpdateByUUID_NoRollbackWhenNoSync does not compensate SSO when no contact was synchronized.
func TestUserComponent_UpdateByUUID_NoRollbackWhenNoSync(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "user1",
		Email:       "user1@example.com",
		RegProvider: "casdoor",
		Avatar:      "https://example.com/avatar.jpg",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(errors.New("database error"))

	ssomock := mockrpc.NewMockSSOInterface(t)
	// No SSO sync should be called since no username/email change

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(false)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var avatar = "https://example.com/avatar.jpg"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:   &userUUID,
		OpUser: "user1",
		Avatar: &avatar,
	})
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "failed to update user in db")
}

// TestUserComponent_UpdateByUUID_UpdatePhoneWithPhoneArea preserves phone and area synchronization through partial profile writes.
func TestUserComponent_UpdateByUUID_UpdatePhoneWithPhoneArea(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "user1",
		Phone:       "13626487789",
		PhoneArea:   "+86",
		RegProvider: "casdoor",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)

	ssomock := mockrpc.NewMockSSOInterface(t)
	ssomock.EXPECT().UpdateUserInfo(mock.Anything, mock.MatchedBy(func(params *rpc.SSOUpdateUserInfo) bool {
		return params.UUID == "user1" && params.Phone == "13800138000" && params.PhoneArea == "+86"
	})).Return(nil)

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(true)
	phonec.EXPECT().CanChangePhone(mock.Anything, mock.Anything, "13800138000").Return(true, nil)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var newPhone = "13800138000"
	var phoneArea = "+86"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:      &userUUID,
		OpUser:    "user1",
		Phone:     &newPhone,
		PhoneArea: &phoneArea,
	})
	require.Nil(t, err)
}

// TestUserComponent_UpdateByUUID_UpdatePhoneWithPhoneAreaNormalization preserves phone area normalization for local and remote writes.
func TestUserComponent_UpdateByUUID_UpdatePhoneWithPhoneAreaNormalization(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "user1",
		Phone:       "13626487789",
		PhoneArea:   "+86",
		RegProvider: "casdoor",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)

	ssomock := mockrpc.NewMockSSOInterface(t)
	// phoneArea "86" should be normalized to "+86"
	ssomock.EXPECT().UpdateUserInfo(mock.Anything, mock.MatchedBy(func(params *rpc.SSOUpdateUserInfo) bool {
		return params.UUID == "user1" && params.Phone == "13800138000" && params.PhoneArea == "+86"
	})).Return(nil)

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(true)
	phonec.EXPECT().CanChangePhone(mock.Anything, mock.Anything, "13800138000").Return(true, nil)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var newPhone = "13800138000"
	var phoneArea = "86" // without + prefix, should be normalized
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:      &userUUID,
		OpUser:    "user1",
		Phone:     &newPhone,
		PhoneArea: &phoneArea,
	})
	require.Nil(t, err)
}

// TestUserComponent_UpdateByUUID_UpdatePhoneWithoutPhoneArea preserves the existing area when only the phone changes.
func TestUserComponent_UpdateByUUID_UpdatePhoneWithoutPhoneArea(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "user1",
		Phone:       "13626487789",
		PhoneArea:   "+86",
		RegProvider: "casdoor",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)

	ssomock := mockrpc.NewMockSSOInterface(t)
	// When phoneArea is not provided, should use existing phoneArea from user
	ssomock.EXPECT().UpdateUserInfo(mock.Anything, mock.MatchedBy(func(params *rpc.SSOUpdateUserInfo) bool {
		return params.UUID == "user1" && params.Phone == "13800138000" && params.PhoneArea == "+86"
	})).Return(nil)

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(true)
	phonec.EXPECT().CanChangePhone(mock.Anything, mock.Anything, "13800138000").Return(true, nil)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var newPhone = "13800138000"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:   &userUUID,
		OpUser: "user1",
		Phone:  &newPhone,
		// PhoneArea is nil, should use existing user.PhoneArea
	})
	require.Nil(t, err)
}

// TestUserComponent_UpdateByUUID_UpdatePhoneWithEmptyPhoneArea preserves the existing empty-area normalization behavior.
func TestUserComponent_UpdateByUUID_UpdatePhoneWithEmptyPhoneArea(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "user1",
		Phone:       "13626487789",
		PhoneArea:   "", // empty phoneArea in DB
		RegProvider: "casdoor",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)

	ssomock := mockrpc.NewMockSSOInterface(t)
	// When user.PhoneArea is empty and req.PhoneArea is not provided, should send empty phoneArea
	ssomock.EXPECT().UpdateUserInfo(mock.Anything, mock.MatchedBy(func(params *rpc.SSOUpdateUserInfo) bool {
		return params.UUID == "user1" && params.Phone == "13800138000" && params.PhoneArea == ""
	})).Return(nil)

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(true)
	phonec.EXPECT().CanChangePhone(mock.Anything, mock.Anything, "13800138000").Return(true, nil)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var newPhone = "13800138000"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:   &userUUID,
		OpUser: "user1",
		Phone:  &newPhone,
		// PhoneArea is nil, user.PhoneArea is empty, so phoneArea will be empty
	})
	require.Nil(t, err)
}

// TestUserComponent_UpdateByUUID_UpdatePhoneWithNewPhoneArea persists the new phone and normalized area.
func TestUserComponent_UpdateByUUID_UpdatePhoneWithNewPhoneArea(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "user1",
		Phone:       "13626487789",
		PhoneArea:   "+86",
		RegProvider: "casdoor",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)

	ssomock := mockrpc.NewMockSSOInterface(t)
	// When new phoneArea is provided and different from existing, should use new normalized phoneArea
	ssomock.EXPECT().UpdateUserInfo(mock.Anything, mock.MatchedBy(func(params *rpc.SSOUpdateUserInfo) bool {
		return params.UUID == "user1" && params.Phone == "13800138000" && params.PhoneArea == "+1"
	})).Return(nil)

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(true)
	phonec.EXPECT().CanChangePhone(mock.Anything, mock.Anything, "13800138000").Return(true, nil)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var newPhone = "13800138000"
	var newPhoneArea = "1" // will be normalized to "+1"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:      &userUUID,
		OpUser:    "user1",
		Phone:     &newPhone,
		PhoneArea: &newPhoneArea,
	})
	require.Nil(t, err)
}

// TestUserComponent_UpdateByUUID_RollbackPhoneUpdateWhenDBUpdateFails restores only phone fields without synchronizing local names or unchanged email.
func TestUserComponent_UpdateByUUID_RollbackPhoneUpdateWhenDBUpdateFails(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	user := &database.User{
		ID:          1,
		UUID:        "user1",
		Username:    "APPLE_abcd",
		Email:       "old@example.com",
		Gender:      "male",
		Phone:       "13626487789",
		PhoneArea:   "+86",
		RegProvider: "casdoor",
	}
	mockUserStore.EXPECT().FindByUUID(mock.Anything, "user1").Return(user, nil)
	mockUserStore.EXPECT().UpdateProfile(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(errors.New("database error"))

	ssomock := mockrpc.NewMockSSOInterface(t)
	// First SSO update should succeed with new phone and phoneArea
	ssomock.EXPECT().UpdateUserInfo(mock.Anything, mock.MatchedBy(func(params *rpc.SSOUpdateUserInfo) bool {
		return *params == (rpc.SSOUpdateUserInfo{UUID: "user1", Phone: "13800138000", PhoneArea: "+86"})
	})).Return(nil)
	// Rollback should restore old phone and phoneArea
	ssomock.EXPECT().UpdateUserInfo(mock.Anything, mock.MatchedBy(func(params *rpc.SSOUpdateUserInfo) bool {
		return *params == (rpc.SSOUpdateUserInfo{UUID: "user1", Phone: "13626487789", PhoneArea: "+86"})
	})).Return(nil)

	mockTagStore := mockdb.NewMockTagStore(t)
	mockTagStore.EXPECT().CheckTagIDsExist(context.TODO(), mock.Anything).Return(nil)

	mockUserTagStore := mockdb.NewMockUserTagStore(t)
	mockUserTagStore.EXPECT().ResetUserTags(context.TODO(), mock.Anything, mock.Anything).Return(nil)

	config := &config.Config{}
	config.SSOType = "casdoor"

	once := sync.Once{}
	phonec := mockphone.NewMockUserPhoneComponent(t)
	phonec.EXPECT().NeedPhoneChange().Return(true)
	phonec.EXPECT().CanChangePhone(mock.Anything, mock.Anything, "13800138000").Return(true, nil)
	uc := &userComponentImpl{
		userStore:  mockUserStore,
		sso:        ssomock,
		config:     config,
		once:       &once,
		ts:         mockTagStore,
		uts:        mockUserTagStore,
		userPhonec: phonec,
	}
	var userUUID = "user1"
	var newPhone = "13800138000"
	var phoneArea = "+86"
	err := uc.UpdateByUUID(context.TODO(), &types.UpdateUserRequest{
		UUID:        &userUUID,
		OpUser:      "APPLE_abcd",
		NewUserName: &user.Username,
		Email:       &user.Email,
		Phone:       &newPhone,
		PhoneArea:   &phoneArea,
	})
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "failed to update user in db")
}

func TestUserComponent_checkUserConflictsInDB(t *testing.T) {
	tests := []struct {
		name          string
		username      string
		email         string
		mockSetup     func(*mockdb.MockUserStore, *mockdb.MockNamespaceStore)
		expectedError error
		expectError   bool
	}{
		{
			name:     "no conflicts - username and email available",
			username: "newuser",
			email:    "newuser@example.com",
			mockSetup: func(mockUserStore *mockdb.MockUserStore, mockNamespaceStore *mockdb.MockNamespaceStore) {
				mockUserStore.EXPECT().IsExist(mock.Anything, "newuser").Return(false, nil)
				mockNamespaceStore.EXPECT().Exists(mock.Anything, "newuser").Return(false, nil)
				mockUserStore.EXPECT().FindByEmail(mock.Anything, "newuser@example.com").Return(database.User{ID: 0}, sql.ErrNoRows)
			},
			expectedError: nil,
			expectError:   false,
		},
		{
			name:     "no conflicts - username available, no email provided",
			username: "newuser",
			email:    "",
			mockSetup: func(mockUserStore *mockdb.MockUserStore, mockNamespaceStore *mockdb.MockNamespaceStore) {
				mockUserStore.EXPECT().IsExist(mock.Anything, "newuser").Return(false, nil)
				mockNamespaceStore.EXPECT().Exists(mock.Anything, "newuser").Return(false, nil)
			},
			expectedError: nil,
			expectError:   false,
		},
		{
			name:     "username conflict",
			username: "existinguser",
			email:    "newuser@example.com",
			mockSetup: func(mockUserStore *mockdb.MockUserStore, _ *mockdb.MockNamespaceStore) {
				mockUserStore.EXPECT().IsExist(mock.Anything, "existinguser").Return(true, nil)
			},
			expectedError: errorx.UsernameExists("existinguser"),
			expectError:   true,
		},
		{
			name:     "namespace conflict - name reserved by an active namespace",
			username: "existingorg",
			email:    "newuser@example.com",
			mockSetup: func(mockUserStore *mockdb.MockUserStore, mockNamespaceStore *mockdb.MockNamespaceStore) {
				mockUserStore.EXPECT().IsExist(mock.Anything, "existingorg").Return(false, nil)
				mockNamespaceStore.EXPECT().Exists(mock.Anything, "existingorg").Return(true, nil)
			},
			expectedError: errorx.UsernameExists("existingorg"),
			expectError:   true,
		},
		{
			name:     "namespace check database error",
			username: "newuser",
			email:    "newuser@example.com",
			mockSetup: func(mockUserStore *mockdb.MockUserStore, mockNamespaceStore *mockdb.MockNamespaceStore) {
				mockUserStore.EXPECT().IsExist(mock.Anything, "newuser").Return(false, nil)
				mockNamespaceStore.EXPECT().Exists(mock.Anything, "newuser").Return(false, errors.New("database connection error"))
			},
			expectedError: nil,
			expectError:   true,
		},
		{
			name:     "email conflict",
			username: "newuser",
			email:    "existing@example.com",
			mockSetup: func(mockUserStore *mockdb.MockUserStore, mockNamespaceStore *mockdb.MockNamespaceStore) {
				mockUserStore.EXPECT().IsExist(mock.Anything, "newuser").Return(false, nil)
				mockNamespaceStore.EXPECT().Exists(mock.Anything, "newuser").Return(false, nil)
				mockUserStore.EXPECT().FindByEmail(mock.Anything, "existing@example.com").Return(database.User{ID: 123}, nil)
			},
			expectedError: errorx.EmailExists("existing@example.com"),
			expectError:   true,
		},
		{
			name:     "username check database error",
			username: "newuser",
			email:    "newuser@example.com",
			mockSetup: func(mockUserStore *mockdb.MockUserStore, _ *mockdb.MockNamespaceStore) {
				mockUserStore.EXPECT().IsExist(mock.Anything, "newuser").Return(false, errors.New("database connection error"))
			},
			expectedError: nil,
			expectError:   true,
		},
		{
			name:     "email check database error",
			username: "newuser",
			email:    "newuser@example.com",
			mockSetup: func(mockUserStore *mockdb.MockUserStore, mockNamespaceStore *mockdb.MockNamespaceStore) {
				mockUserStore.EXPECT().IsExist(mock.Anything, "newuser").Return(false, nil)
				mockNamespaceStore.EXPECT().Exists(mock.Anything, "newuser").Return(false, nil)
				mockUserStore.EXPECT().FindByEmail(mock.Anything, "newuser@example.com").Return(database.User{}, errors.New("database connection error"))
			},
			expectedError: nil,
			expectError:   true,
		},
		{
			name:     "email check returns ErrNoRows - no conflict",
			username: "newuser",
			email:    "newuser@example.com",
			mockSetup: func(mockUserStore *mockdb.MockUserStore, mockNamespaceStore *mockdb.MockNamespaceStore) {
				mockUserStore.EXPECT().IsExist(mock.Anything, "newuser").Return(false, nil)
				mockNamespaceStore.EXPECT().Exists(mock.Anything, "newuser").Return(false, nil)
				mockUserStore.EXPECT().FindByEmail(mock.Anything, "newuser@example.com").Return(database.User{ID: 0}, sql.ErrNoRows)
			},
			expectedError: nil,
			expectError:   false,
		},
		{
			name:     "email check returns user with ID 0 - no conflict",
			username: "newuser",
			email:    "newuser@example.com",
			mockSetup: func(mockUserStore *mockdb.MockUserStore, mockNamespaceStore *mockdb.MockNamespaceStore) {
				mockUserStore.EXPECT().IsExist(mock.Anything, "newuser").Return(false, nil)
				mockNamespaceStore.EXPECT().Exists(mock.Anything, "newuser").Return(false, nil)
				mockUserStore.EXPECT().FindByEmail(mock.Anything, "newuser@example.com").Return(database.User{ID: 0}, nil)
			},
			expectedError: nil,
			expectError:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockUserStore := mockdb.NewMockUserStore(t)
			mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
			tt.mockSetup(mockUserStore, mockNamespaceStore)

			uc := &userComponentImpl{
				userStore: mockUserStore,
				nsStore:   mockNamespaceStore,
			}

			err := uc.checkUserConflictsInDB(context.Background(), tt.username, tt.email)

			if tt.expectError {
				require.Error(t, err)
				if tt.expectedError != nil {
					// Check if the error is the expected custom error type
					var customErr errorx.CustomError
					if errors.As(err, &customErr) {
						require.True(t, customErr.Is(tt.expectedError), "Expected error type %v, got %v", tt.expectedError, err)
					} else {
						require.Contains(t, err.Error(), "failed to check", "Expected database error message")
					}
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestUserComponent_StreamExportUsers checks the expected user query options.
func TestUserComponent_StreamExportUsers(t *testing.T) {
	ctx := context.Background()
	req := types.UserIndexReq{
		Search: "u-foo",
		Per:    10,
	}

	data := make(chan database.Wrapper)
	go func() {
		defer close(data)
		data <- database.Wrapper{
			Users: []database.User{
				{Username: "u-foo"},
			},
		}
	}()
	us := mockdb.NewMockUserStore(t)
	us.EXPECT().IndexWithCursor(mock.Anything, req, types.UserWithAdminPermissions).Return(data, nil)

	uc := &userComponentImpl{
		userStore: us,
	}

	ch, err := uc.StreamExportUsers(ctx, req)
	require.NoError(t, err)

	total := 0
	for resp := range ch {
		require.NoError(t, resp.Error)
		for _, u := range resp.Users {
			require.Equal(t, "u-foo", u.Username)
		}
		total += len(resp.Users)
	}

	require.Equal(t, 1, total)
}

// TestUserComponent_StreamExportUsers_RoleAssignments verifies exports use active assignments and derived administrator flags.
func TestUserComponent_StreamExportUsers_RoleAssignments(t *testing.T) {
	for _, tt := range userRoleOutputCases() {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := types.UserIndexReq{Per: 10}
			data := make(chan database.Wrapper, 1)
			data <- database.Wrapper{Users: []database.User{tt.user}}
			close(data)
			us := mockdb.NewMockUserStore(t)
			us.EXPECT().IndexWithCursor(ctx, req, types.UserWithAdminPermissions).Return(data, nil).Once()
			uc := &userComponentImpl{userStore: us}

			ch, err := uc.StreamExportUsers(ctx, req)
			require.NoError(t, err)
			var users []*types.User
			for response := range ch {
				require.NoError(t, response.Error)
				users = append(users, response.Users...)
			}
			require.Len(t, users, 1)
			require.ElementsMatch(t, tt.wantRoles, users[0].Roles)
			require.Equal(t, tt.wantAdmin, users[0].Admin)
			require.Equal(t, tt.wantSuperAdmin, users[0].SuperAdmin)
		})
	}
}

// TestUserComponent_GetInternal_AccountStatus verifies real profile conversion and JSON preserve stored status.
func TestUserComponent_GetInternal_AccountStatus(t *testing.T) {
	lookupErr := errors.New("user lookup failed")
	profileErr := errors.New("user tags unavailable")
	for _, tt := range []struct {
		name       string
		status     types.AccountStatus
		useUUID    bool
		lookupErr  error
		profileErr error
	}{
		{name: "active UUID", status: types.AccountStatusActive, useUUID: true},
		{name: "banned UUID", status: types.AccountStatusBanned, useUUID: true},
		{name: "active username", status: types.AccountStatusActive},
		{name: "banned username", status: types.AccountStatusBanned},
		{name: "lookup failure", useUUID: true, lookupErr: lookupErr},
		{name: "profile failure", status: types.AccountStatusBanned, useUUID: true, profileErr: profileErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			stored := database.User{ID: 42, UUID: "owner-uuid", Username: "owner", AccountStatus: tt.status}
			users := mockdb.NewMockUserStore(t)
			tags := mockdb.NewMockUserTagStore(t)
			orgs := mockdb.NewMockOrgStore(t)
			identifier := stored.Username
			if tt.useUUID {
				identifier = stored.UUID
				users.EXPECT().FindByUUID(ctx, identifier, types.UserWithAdminPermissions).Return(&stored, tt.lookupErr).Once()
			} else {
				users.EXPECT().FindByUsername(ctx, identifier, types.UserWithAdminPermissions).Return(stored, tt.lookupErr).Once()
			}
			if tt.lookupErr == nil {
				tags.EXPECT().GetUserTags(ctx, stored.ID).Return(nil, tt.profileErr).Once()
				if tt.profileErr == nil {
					orgs.EXPECT().GetUserRootOrganizations(ctx, stored.ID).Return(nil, nil).Once()
				}
			}
			uc := &userComponentImpl{userStore: users, uts: tags, orgStore: orgs}
			user, err := uc.GetInternal(ctx, identifier, tt.useUUID)
			if tt.lookupErr != nil || tt.profileErr != nil {
				wantErr := tt.lookupErr
				if wantErr == nil {
					wantErr = tt.profileErr
				}
				require.ErrorIs(t, err, wantErr)
				require.Nil(t, user)
				return
			}
			require.NoError(t, err)
			encoded, err := json.Marshal(user)
			require.NoError(t, err)
			var decoded types.User
			require.NoError(t, json.Unmarshal(encoded, &decoded))
			require.Equal(t, stored.UUID, decoded.UUID)
			require.Equal(t, stored.Username, decoded.Username)
			require.Equal(t, tt.status, decoded.AccountStatus)
		})
	}
}

// TestUserComponent_Get_RoleAssignments verifies role visibility and keeps account status internal.
func TestUserComponent_Get_RoleAssignments(t *testing.T) {
	for _, tt := range userRoleOutputCases() {
		t.Run(tt.name, func(t *testing.T) {
			tt.user.AccountStatus = types.AccountStatusBanned
			ctx := context.Background()
			us := mockdb.NewMockUserStore(t)
			us.EXPECT().FindByUsername(ctx, tt.user.Username, types.UserWithAdminPermissions).Return(tt.user, nil).Twice()
			us.EXPECT().FindByUsername(ctx, tt.user.Username).Return(tt.user, nil).Once()
			uts := mockdb.NewMockUserTagStore(t)
			uts.EXPECT().GetUserTags(ctx, tt.user.ID).Return(nil, nil)
			orgs := mockdb.NewMockOrgStore(t)
			orgs.EXPECT().GetUserRootOrganizations(ctx, tt.user.ID).Return(nil, nil)
			uc := &userComponentImpl{userStore: us, uts: uts, orgStore: orgs}

			full, err := uc.Get(ctx, tt.user.Username, tt.user.Username, false)
			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantRoles, full.Roles)
			require.Equal(t, tt.wantAdmin, full.Admin)
			require.Equal(t, tt.wantSuperAdmin, full.SuperAdmin)
			require.Empty(t, full.AccountStatus)

			internal, err := uc.GetInternal(ctx, tt.user.Username, false)
			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantRoles, internal.Roles)
			require.Equal(t, tt.wantAdmin, internal.Admin)
			require.Equal(t, tt.wantSuperAdmin, internal.SuperAdmin)
			require.Equal(t, types.AccountStatusBanned, internal.AccountStatus)

			basic, err := uc.Get(ctx, tt.user.Username, "", false)
			require.NoError(t, err)
			require.Empty(t, basic.Roles)
			require.False(t, basic.Admin)
			require.False(t, basic.SuperAdmin)
			encoded, err := json.Marshal(basic)
			require.NoError(t, err)
			require.NotContains(t, string(encoded), `"is_admin"`)
			require.NotContains(t, string(encoded), `"is_super_admin"`)
			require.NotContains(t, string(encoded), `"account_status"`)
		})
	}
}

// TestUserComponent_Get_AdminPermissionLoading verifies target grants are loaded only for full profiles.
func TestUserComponent_Get_AdminPermissionLoading(t *testing.T) {
	for _, tt := range []struct {
		name       string
		visitor    string
		useUUID    bool
		authorized bool
		wantFull   bool
	}{
		{name: "anonymous username"},
		{name: "anonymous UUID", useUUID: true},
		{name: "own username", visitor: "alice", wantFull: true},
		{name: "own UUID", visitor: "alice", useUUID: true, wantFull: true},
		{name: "other username", visitor: "bob"},
		{name: "other UUID", visitor: "bob", useUUID: true},
		{name: "unmarked administrator request", visitor: "admin"},
		{name: "user management username", visitor: "operator", authorized: true, wantFull: true},
		{name: "user management UUID", visitor: "operator", useUUID: true, authorized: true, wantFull: true},
		{name: "missing visitor with authorization", authorized: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.authorized {
				ctx = types.WithAdminAuthorization(ctx)
			}
			target := database.User{
				ID: 42, Username: "alice", UUID: "alice-uuid", Email: "alice@example.com",
				RoleAssignments: []database.UserRole{{RoleCode: "super_admin"}},
				Namespaces:      []database.Namespace{{Path: "alice", NamespaceType: database.UserNamespace}},
			}
			permissions := database.User{RoleAssignments: superAdminRoleAssignments()}
			us := mockdb.NewMockUserStore(t)
			namedSelf := !tt.useUUID && tt.visitor == target.Username
			identifier := target.Username
			switch {
			case tt.useUUID:
				identifier = target.UUID
				us.EXPECT().FindByUUID(ctx, identifier).Return(&target, nil).Once()
			case namedSelf:
				target.RoleAssignments = permissions.RoleAssignments
				us.EXPECT().FindByUsername(ctx, identifier, types.UserWithAdminPermissions).Return(target, nil).Once()
			default:
				us.EXPECT().FindByUsername(ctx, identifier).Return(target, nil).Once()
			}
			if tt.wantFull && !namedSelf {
				us.EXPECT().FindByID(ctx, target.ID, types.UserWithAdminPermissions).Return(permissions, nil).Once()
			}
			uts := mockdb.NewMockUserTagStore(t)
			uts.EXPECT().GetUserTags(ctx, target.ID).Return(nil, nil).Once()
			orgs := mockdb.NewMockOrgStore(t)
			orgs.EXPECT().GetUserRootOrganizations(ctx, target.ID).Return(nil, nil).Once()
			uc := &userComponentImpl{userStore: us, uts: uts, orgStore: orgs}

			user, err := uc.Get(ctx, identifier, tt.visitor, tt.useUUID)
			require.NoError(t, err)
			require.Equal(t, target.Username, user.Username)
			require.Len(t, user.Namespaces, 1)
			require.Equal(t, "alice", user.Namespaces[0].Path)
			if tt.wantFull {
				require.Equal(t, target.ID, user.ID)
				require.Equal(t, target.Email, user.Email)
				require.Equal(t, []string{"super_admin"}, user.Roles)
				require.True(t, user.Admin)
				require.True(t, user.SuperAdmin)
			} else {
				require.Zero(t, user.ID)
				require.Empty(t, user.Email)
				require.Empty(t, user.Roles)
				require.False(t, user.Admin)
				require.False(t, user.SuperAdmin)
			}
		})
	}
}

// TestUserComponent_Get_AdminPermissionErrors verifies failed lookups never produce a partial full profile.
func TestUserComponent_Get_AdminPermissionErrors(t *testing.T) {
	for _, tt := range []struct {
		name    string
		visitor string
		useUUID bool
		stage   string
	}{
		{name: "target username lookup", stage: "target"},
		{name: "target UUID lookup", useUUID: true, stage: "target"},
		{name: "target permission lookup", visitor: "alice", useUUID: true, stage: "permissions"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			lookupErr := errors.New("lookup failed")
			target := database.User{ID: 42, Username: "alice", UUID: "alice-uuid"}
			us := mockdb.NewMockUserStore(t)
			var targetErr error
			if tt.stage == "target" {
				targetErr = lookupErr
			}
			identifier := target.Username
			if tt.useUUID {
				identifier = target.UUID
				us.EXPECT().FindByUUID(ctx, identifier).Return(&target, targetErr).Once()
			} else {
				us.EXPECT().FindByUsername(ctx, identifier).Return(target, targetErr).Once()
			}
			if tt.stage == "permissions" {
				us.EXPECT().FindByID(ctx, target.ID, types.UserWithAdminPermissions).Return(database.User{}, lookupErr).Once()
			}
			uc := &userComponentImpl{userStore: us}

			user, err := uc.Get(ctx, identifier, tt.visitor, tt.useUUID)
			require.ErrorIs(t, err, lookupErr)
			require.Nil(t, user)
		})
	}
}

// TestUserComponent_Index_RoleAssignments verifies only authorized routes expose private fields and roles.
func TestUserComponent_Index_RoleAssignments(t *testing.T) {
	for _, tt := range userRoleOutputCases() {
		t.Run(tt.name, func(t *testing.T) {
			for _, fullInfo := range []bool{true, false} {
				ctx := context.Background()
				req := types.UserListReq{VisitorName: "visitor", Per: 10, Page: 1}
				target := tt.user
				target.Email, target.Phone = "target@example.com", "123456"
				us := mockdb.NewMockUserStore(t)
				if fullInfo {
					ctx = types.WithAdminAuthorization(ctx)
					us.EXPECT().IndexWithSearch(ctx, req, types.UserWithAdminPermissions).Return([]database.User{target}, 1, nil).Once()
				} else {
					us.EXPECT().IndexWithSearch(ctx, req).Return([]database.User{target}, 1, nil).Once()
				}
				uc := &userComponentImpl{userStore: us}

				users, total, err := uc.Index(ctx, req)
				require.NoError(t, err)
				require.Equal(t, 1, total)
				require.Len(t, users, 1)
				if fullInfo {
					require.Equal(t, tt.user.ID, users[0].ID)
					require.ElementsMatch(t, tt.wantRoles, users[0].Roles)
					require.Equal(t, tt.wantAdmin, users[0].Admin)
					require.Equal(t, tt.wantSuperAdmin, users[0].SuperAdmin)
				} else {
					require.Zero(t, users[0].ID)
					require.Empty(t, users[0].Email)
					require.Empty(t, users[0].Phone)
					require.Empty(t, users[0].Roles)
					require.False(t, users[0].Admin)
					require.False(t, users[0].SuperAdmin)
				}
			}
		})
	}
}

// TestUserComponent_Get_WithFullInfo preserves user fields and verification status without identity details.
func TestUserComponent_Get_WithFullInfo(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockUserTagStore := mockdb.NewMockUserTagStore(t)

	dbUser := database.User{
		ID:           1,
		UUID:         "user-uuid-123",
		Username:     "testuser",
		NickName:     "Test User",
		Avatar:       "https://example.com/avatar.png",
		Email:        "test@example.com",
		Bio:          "Test bio",
		Homepage:     "https://test.com",
		PhoneArea:    "+86",
		Phone:        "13612345678",
		VerifyStatus: types.VerifyStatusApproved,
		Namespaces: []database.Namespace{
			{
				ID:            1,
				Path:          "testuser",
				NamespaceType: database.UserNamespace,
				UUID:          "ns-uuid-123",
			},
		},
	}

	mockUserStore.EXPECT().FindByUsername(mock.Anything, "testuser", types.UserWithAdminPermissions).Return(dbUser, nil)
	mockUserTagStore.EXPECT().GetUserTags(mock.Anything, dbUser.ID).Return([]*database.Tag{}, nil)
	mockOrgStore.EXPECT().GetUserRootOrganizations(mock.Anything, dbUser.ID).Return([]database.Organization{}, nil)

	uc := &userComponentImpl{
		userStore: mockUserStore,
		orgStore:  mockOrgStore,
		uts:       mockUserTagStore,
	}

	user, err := uc.Get(context.Background(), "testuser", "testuser", false)
	require.NoError(t, err)
	require.Equal(t, "testuser", user.Username)
	require.Equal(t, "Test User", user.Nickname)
	require.Equal(t, "https://example.com/avatar.png", user.Avatar)
	require.Equal(t, int64(1), user.ID)
	require.Equal(t, "test@example.com", user.Email)
	require.Equal(t, "user-uuid-123", user.UUID)
	require.Equal(t, "Test bio", user.Bio)
	require.Equal(t, "https://test.com", user.Homepage)
	require.Equal(t, "+86", user.PhoneArea)
	require.Equal(t, "13612345678", user.Phone)
	require.Len(t, user.Namespaces, 1)
	require.Equal(t, "testuser", user.Namespaces[0].Path)
	encoded, err := json.Marshal(user)
	require.NoError(t, err)
	var profile map[string]any
	require.NoError(t, json.Unmarshal(encoded, &profile))
	for _, field := range []string{"verify_provider", "real_name", "id_number"} {
		require.NotContains(t, profile, field)
	}
	require.Equal(t, "approved", user.VerifyStatus)
	require.Equal(t, "approved", profile["verify_status"])
}

// TestUserComponent_Get_WithAnonymousVisitor checks the expected user query options.
func TestUserComponent_Get_WithAnonymousVisitor(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockUserTagStore := mockdb.NewMockUserTagStore(t)

	dbUser := database.User{
		ID:        1,
		UUID:      "user-uuid-123",
		Username:  "testuser",
		NickName:  "Test User",
		Avatar:    "https://example.com/avatar.png",
		Email:     "test@example.com",
		Bio:       "Test bio",
		Homepage:  "https://test.com",
		PhoneArea: "+86",
		Phone:     "13612345678",
		Namespaces: []database.Namespace{
			{
				ID:            1,
				Path:          "testuser",
				NamespaceType: database.UserNamespace,
				UUID:          "ns-uuid-123",
			},
		},
	}

	mockUserStore.EXPECT().FindByUsername(mock.Anything, "testuser").Return(dbUser, nil).Once()
	mockUserTagStore.EXPECT().GetUserTags(mock.Anything, dbUser.ID).Return([]*database.Tag{}, nil)
	mockOrgStore.EXPECT().GetUserRootOrganizations(mock.Anything, dbUser.ID).Return([]database.Organization{}, nil)

	uc := &userComponentImpl{
		userStore: mockUserStore,
		orgStore:  mockOrgStore,
		uts:       mockUserTagStore,
	}

	user, err := uc.Get(context.Background(), "testuser", "", false)
	require.NoError(t, err)
	require.Equal(t, "testuser", user.Username)
	require.Equal(t, "Test User", user.Nickname)
	require.Equal(t, "https://example.com/avatar.png", user.Avatar)
	require.Equal(t, int64(0), user.ID)
	require.Empty(t, user.Email)
	require.Empty(t, user.UUID)
	require.Empty(t, user.Bio)
	require.Empty(t, user.Homepage)
	require.Empty(t, user.PhoneArea)
	require.Empty(t, user.Phone)
}

// TestUserComponent_Get_WithOnlyBasicInfo checks the expected user query options.
func TestUserComponent_Get_WithOnlyBasicInfo(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockUserTagStore := mockdb.NewMockUserTagStore(t)

	dbUser := database.User{
		ID:        1,
		UUID:      "user-uuid-123",
		Username:  "testuser",
		NickName:  "Test User",
		Avatar:    "https://example.com/avatar.png",
		Email:     "test@example.com",
		Bio:       "Test bio",
		Homepage:  "https://test.com",
		PhoneArea: "+86",
		Phone:     "13612345678",
		Namespaces: []database.Namespace{
			{
				ID:            1,
				Path:          "testuser",
				NamespaceType: database.UserNamespace,
				UUID:          "ns-uuid-123",
			},
		},
	}

	mockUserStore.EXPECT().FindByUsername(mock.Anything, "testuser").Return(dbUser, nil).Once()
	mockUserTagStore.EXPECT().GetUserTags(mock.Anything, dbUser.ID).Return([]*database.Tag{}, nil)
	mockOrgStore.EXPECT().GetUserRootOrganizations(mock.Anything, dbUser.ID).Return([]database.Organization{}, nil)

	uc := &userComponentImpl{
		userStore: mockUserStore,
		orgStore:  mockOrgStore,
		uts:       mockUserTagStore,
	}

	user, err := uc.Get(context.Background(), "testuser", "otheruser", false)
	require.NoError(t, err)
	require.Equal(t, "testuser", user.Username)
	require.Equal(t, "Test User", user.Nickname)
	require.Equal(t, "https://example.com/avatar.png", user.Avatar)
	require.Equal(t, int64(0), user.ID)
	require.Empty(t, user.Email)
	require.Empty(t, user.UUID)
	require.Empty(t, user.Bio)
	require.Empty(t, user.Homepage)
	require.Empty(t, user.PhoneArea)
	require.Empty(t, user.Phone)
}

// TestUserComponent_Get_WithOrgs checks the expected user query options.
func TestUserComponent_Get_WithOrgs(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockUserTagStore := mockdb.NewMockUserTagStore(t)

	dbUser := database.User{
		ID:       1,
		UUID:     "user-uuid-123",
		Username: "testuser",
		NickName: "Test User",
		Avatar:   "https://example.com/avatar.png",
		Namespaces: []database.Namespace{
			{
				ID:            1,
				Path:          "testuser",
				NamespaceType: database.UserNamespace,
				UUID:          "ns-uuid-123",
			},
		},
	}

	dbOrgs := []database.Organization{
		{
			ID:       1,
			UUID:     uuid.MustParse("11111111-1111-1111-1111-111111111111"),
			Homepage: "https://org1.com",
			Logo:     "https://org1.com/logo.png",
			OrgType:  "company",
			Verified: true,
			Namespace: &database.Namespace{
				ID:            2,
				Path:          "org_path_1",
				NamespaceType: database.OrgNamespace,
				UUID:          "ns-org-1",
			},
		},
		{
			ID:       2,
			UUID:     uuid.MustParse("22222222-2222-2222-2222-222222222222"),
			Homepage: "https://org2.com",
			Logo:     "https://org2.com/logo.png",
			OrgType:  "school",
			Verified: false,
		},
	}

	mockUserStore.EXPECT().FindByUsername(mock.Anything, "testuser", types.UserWithAdminPermissions).Return(dbUser, nil)
	mockUserTagStore.EXPECT().GetUserTags(mock.Anything, dbUser.ID).Return([]*database.Tag{}, nil)
	mockOrgStore.EXPECT().GetUserRootOrganizations(mock.Anything, dbUser.ID).Return(dbOrgs, nil)

	uc := &userComponentImpl{
		userStore: mockUserStore,
		orgStore:  mockOrgStore,
		uts:       mockUserTagStore,
	}

	user, err := uc.Get(context.Background(), "testuser", "testuser", false)
	require.NoError(t, err)
	require.Len(t, user.Orgs, 2)

	require.Equal(t, "https://org1.com", user.Orgs[0].Homepage)
	require.Equal(t, "https://org1.com/logo.png", user.Orgs[0].Logo)
	require.Equal(t, "company", user.Orgs[0].OrgType)
	require.True(t, user.Orgs[0].Verified)

	require.Equal(t, "https://org2.com", user.Orgs[1].Homepage)
	require.Equal(t, "school", user.Orgs[1].OrgType)
	require.False(t, user.Orgs[1].Verified)
}

// TestUserComponent_Get_WithTags checks the expected user query options.
func TestUserComponent_Get_WithTags(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	mockOrgStore := mockdb.NewMockOrgStore(t)
	mockUserTagStore := mockdb.NewMockUserTagStore(t)

	dbUser := database.User{
		ID:       1,
		Username: "testuser",
		NickName: "Test User",
		Avatar:   "https://example.com/avatar.png",
	}

	tags := []*database.Tag{
		{ID: 1, Name: "vip", Category: "label", Group: "user", BuiltIn: true, Scope: "user", I18nKey: "tag.vip"},
		{ID: 2, Name: "developer", Category: "role", Group: "user", BuiltIn: false, Scope: "user", I18nKey: "tag.developer"},
	}

	mockUserStore.EXPECT().FindByUsername(mock.Anything, "testuser", types.UserWithAdminPermissions).Return(dbUser, nil)
	mockUserTagStore.EXPECT().GetUserTags(mock.Anything, dbUser.ID).Return(tags, nil)
	mockOrgStore.EXPECT().GetUserRootOrganizations(mock.Anything, dbUser.ID).Return([]database.Organization{}, nil)

	uc := &userComponentImpl{
		userStore: mockUserStore,
		orgStore:  mockOrgStore,
		uts:       mockUserTagStore,
	}

	user, err := uc.Get(context.Background(), "testuser", "testuser", false)
	require.NoError(t, err)
	require.Len(t, user.Tags, 2)
	require.Equal(t, "vip", user.Tags[0].Name)
	require.Equal(t, "label", user.Tags[0].Category)
	require.Equal(t, "developer", user.Tags[1].Name)
	require.Equal(t, "role", user.Tags[1].Category)
}

// TestUserComponent_Get_RoleVisibility checks the expected user query options.
func TestUserComponent_Get_RoleVisibility(t *testing.T) {
	t.Run("self_user_can_see_role", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockOrgStore := mockdb.NewMockOrgStore(t)
		mockUserTagStore := mockdb.NewMockUserTagStore(t)

		dbUser := database.User{
			ID:       1,
			UUID:     "user-uuid-123",
			Username: "testuser",
			NickName: "Test User",
			Avatar:   "https://example.com/avatar.png",
			Namespaces: []database.Namespace{
				{
					ID:            1,
					Path:          "testuser",
					NamespaceType: database.UserNamespace,
					UUID:          "ns-uuid-123",
				},
			},
		}

		dbOrgs := []database.Organization{
			{
				ID:       1,
				UUID:     uuid.MustParse("11111111-1111-1111-1111-111111111111"),
				Homepage: "https://org1.com",
				OrgType:  "company",
				Verified: true,
				Role:     string(types.UserAdmin),
				Namespace: &database.Namespace{
					ID:            2,
					Path:          "org_path_1",
					NamespaceType: database.OrgNamespace,
					UUID:          "ns-org-1",
				},
			},
			{
				ID:       2,
				UUID:     uuid.MustParse("22222222-2222-2222-2222-222222222222"),
				Homepage: "https://org2.com",
				OrgType:  "school",
				Verified: false,
				Role:     "member",
			},
		}

		mockUserStore.EXPECT().FindByUsername(mock.Anything, "testuser", types.UserWithAdminPermissions).Return(dbUser, nil)
		mockUserTagStore.EXPECT().GetUserTags(mock.Anything, dbUser.ID).Return([]*database.Tag{}, nil)
		mockOrgStore.EXPECT().GetUserRootOrganizations(mock.Anything, dbUser.ID).Return(dbOrgs, nil)

		uc := &userComponentImpl{
			userStore: mockUserStore,
			orgStore:  mockOrgStore,
			uts:       mockUserTagStore,
		}

		user, err := uc.Get(context.Background(), "testuser", "testuser", false)
		require.NoError(t, err)
		require.Len(t, user.Orgs, 2)

		require.Equal(t, "admin", user.Orgs[0].Role)
		require.Equal(t, "member", user.Orgs[1].Role)
	})

	t.Run("user_management_request_can_see_role", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockOrgStore := mockdb.NewMockOrgStore(t)
		mockUserTagStore := mockdb.NewMockUserTagStore(t)

		dbUser := database.User{
			ID:       1,
			UUID:     "user-uuid-123",
			Username: "testuser",
			NickName: "Test User",
			Avatar:   "https://example.com/avatar.png",
			Namespaces: []database.Namespace{
				{
					ID:            1,
					Path:          "testuser",
					NamespaceType: database.UserNamespace,
					UUID:          "ns-uuid-123",
				},
			},
		}

		dbOrgs := []database.Organization{
			{
				ID:       1,
				UUID:     uuid.MustParse("11111111-1111-1111-1111-111111111111"),
				Homepage: "https://org1.com",
				OrgType:  "company",
				Verified: true,
				Role:     string(types.UserAdmin),
			},
		}

		mockUserStore.EXPECT().FindByUsername(mock.Anything, "testuser").Return(dbUser, nil).Once()
		mockUserStore.EXPECT().FindByID(mock.Anything, dbUser.ID, types.UserWithAdminPermissions).Return(dbUser, nil).Once()
		mockUserTagStore.EXPECT().GetUserTags(mock.Anything, dbUser.ID).Return([]*database.Tag{}, nil)
		mockOrgStore.EXPECT().GetUserRootOrganizations(mock.Anything, dbUser.ID).Return(dbOrgs, nil)

		uc := &userComponentImpl{
			userStore: mockUserStore,
			orgStore:  mockOrgStore,
			uts:       mockUserTagStore,
		}

		user, err := uc.Get(types.WithAdminAuthorization(context.Background()), "testuser", "adminuser", false)
		require.NoError(t, err)
		require.Len(t, user.Orgs, 1)

		require.Equal(t, "admin", user.Orgs[0].Role)
	})

	t.Run("non_admin_other_user_cannot_see_role", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockOrgStore := mockdb.NewMockOrgStore(t)
		mockUserTagStore := mockdb.NewMockUserTagStore(t)

		dbUser := database.User{
			ID:       1,
			UUID:     "user-uuid-123",
			Username: "testuser",
			NickName: "Test User",
			Avatar:   "https://example.com/avatar.png",
			Namespaces: []database.Namespace{
				{
					ID:            1,
					Path:          "testuser",
					NamespaceType: database.UserNamespace,
					UUID:          "ns-uuid-123",
				},
			},
		}

		dbOrgs := []database.Organization{
			{
				ID:       1,
				UUID:     uuid.MustParse("11111111-1111-1111-1111-111111111111"),
				Homepage: "https://org1.com",
				OrgType:  "company",
				Verified: true,
				Role:     string(types.UserAdmin),
			},
		}

		mockUserStore.EXPECT().FindByUsername(mock.Anything, "testuser").Return(dbUser, nil).Once()
		mockUserTagStore.EXPECT().GetUserTags(mock.Anything, dbUser.ID).Return([]*database.Tag{}, nil)
		mockOrgStore.EXPECT().GetUserRootOrganizations(mock.Anything, dbUser.ID).Return(dbOrgs, nil)

		uc := &userComponentImpl{
			userStore: mockUserStore,
			orgStore:  mockOrgStore,
			uts:       mockUserTagStore,
		}

		user, err := uc.Get(context.Background(), "testuser", "otheruser", false)
		require.NoError(t, err)
		require.Len(t, user.Orgs, 1)

		require.Empty(t, user.Orgs[0].Role)
	})
}

// TestUserComponent_AdminAuthorizedProfiles verifies request grants expose the existing management response without changing role facts.
func TestUserComponent_AdminAuthorizedProfiles(t *testing.T) {
	for _, tt := range userRoleOutputCases() {
		t.Run(tt.name, func(t *testing.T) {
			ctx := types.WithAdminAuthorization(context.Background())
			target := tt.user
			target.Email = "target@example.com"
			us := mockdb.NewMockUserStore(t)
			us.EXPECT().FindByUsername(ctx, target.Username).Return(target, nil).Once()
			us.EXPECT().FindByID(ctx, target.ID, types.UserWithAdminPermissions).Return(target, nil).Once()
			orgs := mockdb.NewMockOrgStore(t)
			orgs.EXPECT().GetUserRootOrganizations(ctx, target.ID).Return(nil, nil).Once()
			tags := mockdb.NewMockUserTagStore(t)
			tags.EXPECT().GetUserTags(ctx, target.ID).Return(nil, nil).Once()
			uc := &userComponentImpl{userStore: us, orgStore: orgs, uts: tags}
			result, err := uc.Get(ctx, target.Username, "module-admin", false)
			require.NoError(t, err)
			require.Equal(t, target.UUID, result.UUID)
			require.Equal(t, target.Email, result.Email)
			require.ElementsMatch(t, tt.wantRoles, result.Roles)
			require.Equal(t, tt.wantAdmin, result.Admin)
			require.Equal(t, tt.wantSuperAdmin, result.SuperAdmin)

			req := types.UserListReq{VisitorName: "module-admin", Page: 2, Per: 20, Search: "alice", VerifyStatus: "approved", ExactMatch: true, SortBy: "last_login_at", SortOrder: "desc"}
			us.EXPECT().IndexWithSearch(ctx, req, types.UserWithAdminPermissions).Return([]database.User{target}, 41, nil).Once()
			list, total, err := uc.Index(ctx, req)
			require.NoError(t, err)
			require.Equal(t, 41, total)
			require.Len(t, list, 1)
			require.Equal(t, target.ID, list[0].ID)
			require.Equal(t, target.UUID, list[0].UUID)
			require.ElementsMatch(t, tt.wantRoles, list[0].Roles)
			require.Equal(t, tt.wantSuperAdmin, list[0].SuperAdmin)
		})
	}
}

// TestUserComponent_UpdateByUUIDAdminAuthorization requires a request grant for cross-user updates.
func TestUserComponent_UpdateByUUIDAdminAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		authorized, superAdmin, allowed bool
	}{
		{name: "authorized module administrator", authorized: true, allowed: true},
		{name: "unmarked module administrator"},
		{name: "legacy global administrator", superAdmin: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.authorized {
				ctx = types.WithAdminAuthorization(ctx)
			}
			target := &database.User{ID: 1, UUID: "target-uuid", Username: "target", NickName: "Original", RoleMask: "personal_user"}
			actor := database.User{ID: 2, Username: "operator", RoleAssignments: []database.UserRole{{RoleCode: "operator", Role: &database.Role{IsAdmin: true, Permissions: []database.AdminRolePermission{{PermissionCode: types.AdminAccountUser}}}}}}
			if tc.superAdmin {
				actor.RoleAssignments = superAdminRoleAssignments()
			}
			us := mockdb.NewMockUserStore(t)
			lookups := 1
			if tc.allowed {
				lookups++
			}
			us.EXPECT().FindByUUID(ctx, target.UUID).Return(target, nil).Times(lookups)
			us.EXPECT().FindByUsername(ctx, actor.Username, types.UserWithAdminPermissions).Return(actor, nil).Once()
			tags := mockdb.NewMockTagStore(t)
			userTags := mockdb.NewMockUserTagStore(t)
			phone := mockphone.NewMockUserPhoneComponent(t)
			name := "Updated"
			req := &types.UpdateUserRequest{UUID: &target.UUID, OpUser: actor.Username, Nickname: &name}
			if tc.allowed {
				us.EXPECT().UpdateProfile(ctx, target.ID, target.Username, map[string]string{"name": name}).Return(nil).Once()
				tags.EXPECT().CheckTagIDsExist(ctx, req.TagIDs).Return(nil).Once()
				userTags.EXPECT().ResetUserTags(ctx, target.ID, req.TagIDs).Return(nil).Once()
				phone.EXPECT().NeedPhoneChange().Return(false).Once()
			}
			uc := &userComponentImpl{userStore: us, ts: tags, uts: userTags, userPhonec: phone, once: &sync.Once{}, config: &config.Config{}, sso: mockrpc.NewMockSSOInterface(t)}
			err := uc.UpdateByUUID(ctx, req)
			if tc.allowed {
				require.NoError(t, err)
				require.Equal(t, "personal_user", target.RoleMask)
			} else {
				require.ErrorIs(t, err, errorx.ErrForbidden)
			}
		})
	}
}

// TestUserComponent_AdminAuthorizedUpdateKeepsValidation preserves target existence and self-only username/email changes.
func TestUserComponent_AdminAuthorizedUpdateKeepsValidation(t *testing.T) {
	for _, field := range []string{"missing target", "username", "email", "avatar"} {
		t.Run(field, func(t *testing.T) {
			ctx := types.WithAdminAuthorization(context.Background())
			target := &database.User{ID: 1, UUID: "target-uuid", Username: "target", Email: "target@example.com"}
			us := mockdb.NewMockUserStore(t)
			req := &types.UpdateUserRequest{UUID: &target.UUID, OpUser: "operator"}
			uc := &userComponentImpl{userStore: us, once: &sync.Once{}, config: &config.Config{}, sso: mockrpc.NewMockSSOInterface(t)}
			if field == "missing target" {
				us.EXPECT().FindByUUID(ctx, target.UUID).Return(nil, nil).Once()
				require.ErrorIs(t, uc.UpdateByUUID(ctx, req), errorx.ErrUserNotFound)
				return
			}
			us.EXPECT().FindByUUID(ctx, target.UUID).Return(target, nil).Once()
			if field == "avatar" {
				value := "invalid-image-url"
				req.Avatar = &value
				require.ErrorIs(t, uc.UpdateByUUID(ctx, req), errorx.ErrReqParamInvalid)
				return
			}
			us.EXPECT().FindByUsername(ctx, "operator", types.UserWithAdminPermissions).Return(database.User{ID: 2, Username: "operator"}, nil).Once()
			value := "changed"
			if field == "username" {
				req.NewUserName = &value
			} else {
				req.Email = &value
			}
			err := uc.UpdateByUUID(ctx, req)
			require.Error(t, err)
			require.Contains(t, err.Error(), "can only be changed by the user itself")
		})
	}
}

// TestUserComponent_AdminOperatorAuthorization keeps target protection separate from operator grants.
func TestUserComponent_AdminOperatorAuthorization(t *testing.T) {
	for _, authorized := range []bool{false, true} {
		for _, protected := range []bool{false, true} {
			t.Run(fmt.Sprintf("authorized=%v/protected=%v", authorized, protected), func(t *testing.T) {
				ctx := context.Background()
				if authorized {
					ctx = types.WithAdminAuthorization(ctx)
				}
				store := mockdb.NewMockUserStore(t)
				target := database.User{Username: "target"}
				if protected {
					target.RoleAssignments = superAdminRoleAssignments()
				}
				store.EXPECT().FindByUsername(ctx, "operator", types.UserWithAdminPermissions).Return(database.User{Username: "operator"}, nil)
				store.EXPECT().FindByUsernameWithDeleted(ctx, "target", types.UserWithAdminPermissions).Return(target, nil)
				c := &userComponentImpl{userStore: store}
				serverError, err := c.CheckOperatorAndUser(ctx, "operator", "target")
				require.False(t, serverError)
				if authorized && !protected {
					require.NoError(t, err)
				} else {
					require.Error(t, err)
				}
			})
		}
	}
}

// TestUserComponent_AdminDeletionProtection rejects module administrators and self-deletion without depending on role names.
func TestUserComponent_AdminDeletionProtection(t *testing.T) {
	for _, tc := range []struct {
		name       string
		permission types.AdminPermission
		isAdmin    bool
		revoked    bool
		self       bool
	}{
		{name: "account administrator", permission: types.AdminAccountAdmin, isAdmin: true},
		{name: "account wildcard", permission: "account/*", isAdmin: true},
		{name: "other module administrator", permission: types.AdminAssetModel, isAdmin: true},
		{name: "administrator without grants", isAdmin: true},
		{name: "self deletion with both account permissions", permission: types.AdminAccountAdmin, isAdmin: true, self: true},
		{name: "revoked administrator", permission: types.AdminAccountAdmin, isAdmin: true, revoked: true},
		{name: "ordinary role with wildcard", permission: types.AdminPermissionAll},
		{name: "ordinary user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := types.WithAdminAuthorization(context.Background())
			store := mockdb.NewMockUserStore(t)
			target := database.User{Username: "target", RoleAssignments: []database.UserRole{{
				RoleCode: "arbitrary", Role: &database.Role{RoleCode: "arbitrary", IsAdmin: tc.isAdmin},
			}}}
			if tc.permission != "" {
				target.RoleAssignments[0].Role.Permissions = []database.AdminRolePermission{{PermissionCode: tc.permission}}
			}
			if tc.revoked {
				target.RoleAssignments[0].DeletedAt = time.Now()
			}
			operator := database.User{Username: "operator"}
			if tc.self {
				target.RoleAssignments = append(target.RoleAssignments, database.UserRole{RoleCode: "users", Role: &database.Role{IsAdmin: true,
					Permissions: []database.AdminRolePermission{{PermissionCode: types.AdminAccountUser}},
				}})
				operator = target
			}
			store.EXPECT().FindByUsername(ctx, operator.Username, types.UserWithAdminPermissions).Return(operator, nil).Once()
			store.EXPECT().FindByUsernameWithDeleted(ctx, target.Username, types.UserWithAdminPermissions).Return(target, nil).Once()
			c := &userComponentImpl{userStore: store}
			serverError, err := c.CheckOperatorAndUser(ctx, operator.Username, target.Username)
			require.False(t, serverError)
			if tc.isAdmin && !tc.revoked {
				require.ErrorIs(t, err, errorx.ErrAdminUserCannotBeDeleted)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestUserComponent_AdminLabels verifies that only authorized requests write labels.
func TestUserComponent_AdminLabels(t *testing.T) {
	for _, authorized := range []bool{false, true} {
		t.Run(fmt.Sprint(authorized), func(t *testing.T) {
			ctx := context.Background()
			if authorized {
				ctx = types.WithAdminAuthorization(ctx)
			}
			store := mockdb.NewMockUserStore(t)
			c := &userComponentImpl{userStore: store}
			req := &types.UserLabelsRequest{OpUser: "operator", UUID: "target", Labels: []string{"vip"}}
			if authorized {
				store.EXPECT().UpdateLabels(ctx, req.UUID, req.Labels).Return(nil).Once()
			}
			err := c.UpdateUserLabels(ctx, req)
			if authorized {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "permission denied")
			}
		})
	}
}

// TestUserComponent_SearchAdminCandidates uses the identity-only store even with administrator authorization.
func TestUserComponent_SearchAdminCandidates(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	store := mockdb.NewMockUserStore(t)
	req := types.AdminCandidateSearch{Search: "alice", Page: 1, Per: 20}
	want := []types.UserChoice{{ID: 42, Username: "alice", Nickname: "Alice"}}
	store.EXPECT().SearchAdminCandidates(ctx, req).Return(want, 1, nil).Once()
	got, total, err := (&userComponentImpl{userStore: store}).SearchAdminCandidates(ctx, req)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, 1, total)
}

// TestUserComponent_UserChoices excludes private account fields even under administrator authorization.
func TestUserComponent_UserChoices(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	req := types.UserListReq{VisitorName: "model-admin", Search: "alice", Per: 10, Page: 2, ExactMatch: true}
	user := database.User{
		ID: 42, UUID: "alice-uuid", Username: "alice", NickName: "Alice", Avatar: "avatar.png",
		Email: "private@example.com", Phone: "123456", PhoneArea: "+86", Bio: "private bio",
		Homepage: "private homepage", Labels: []string{"private-label"}, LastLoginAt: "yesterday",
		VerifyStatus: types.VerifyStatus("verified"), RoleAssignments: superAdminRoleAssignments(),
	}
	for _, tc := range []struct {
		name  string
		users []database.User
		err   error
	}{
		{name: "populated", users: []database.User{user}},
		{name: "empty", users: []database.User{}},
		{name: "store error", err: errors.New("store unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockUserStore(t)
			// No UserWithAdminPermissions option or visitor permission lookup is needed by selectors.
			store.EXPECT().IndexWithSearch(ctx, req).Return(tc.users, len(tc.users), tc.err).Once()
			choices, total, err := (&userComponentImpl{userStore: store}).UserChoices(ctx, req)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, len(tc.users), total)
			require.NotNil(t, choices)
			if len(tc.users) == 0 {
				require.Empty(t, choices)
				return
			}
			encoded, err := json.Marshal(choices)
			require.NoError(t, err)
			require.JSONEq(t, `[{"id":42,"uuid":"alice-uuid","username":"alice","nickname":"Alice","avatar":"avatar.png"}]`, string(encoded))
		})
	}
}

// TestUserComponent_Index_AdminAuthorization retains full account data for an authorized account-list request.
func TestUserComponent_Index_AdminAuthorization(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	req := types.UserListReq{VisitorName: "account-admin", Per: 10, Page: 1}
	user := database.User{ID: 42, Username: "alice", Email: "private@example.com", Phone: "123456", AccountStatus: types.AccountStatusBanned, RoleAssignments: superAdminRoleAssignments()}
	store := mockdb.NewMockUserStore(t)
	store.EXPECT().IndexWithSearch(ctx, req, types.UserWithAdminPermissions).Return([]database.User{user}, 1, nil).Once()
	users, total, err := (&userComponentImpl{userStore: store}).Index(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, users, 1)
	require.Equal(t, user.Email, users[0].Email)
	require.Equal(t, user.Phone, users[0].Phone)
	require.Equal(t, types.AccountStatusBanned, users[0].AccountStatus)
	require.Equal(t, user.Roles(), users[0].Roles)
	require.True(t, users[0].Admin)
	require.True(t, users[0].SuperAdmin)
}

// TestUserComponent_IndexAll_RequiresAdmin verifies non-admin requests are forbidden.
func TestUserComponent_IndexAll_RequiresAdmin(t *testing.T) {
	ctx := context.Background()
	req := types.UserListReq{Per: 10, Page: 1}

	store := mockdb.NewMockUserStore(t)
	users, total, err := (&userComponentImpl{userStore: store}).IndexAll(ctx, req)

	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, users)
	require.Zero(t, total)
}

// TestUserComponent_IndexAll_AdminAuthorization verifies admins can query all retained users.
func TestUserComponent_IndexAll_AdminAuthorization(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	req := types.UserListReq{Per: 10, Page: 1}

	deletedAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	user := database.User{
		ID:        42,
		Username:  "alice",
		Email:     "alice@example.com",
		DeletedAt: deletedAt,
	}

	store := mockdb.NewMockUserStore(t)
	store.EXPECT().
		IndexAllWithSearch(ctx, req, types.UserWithAdminPermissions).
		Return([]database.User{user}, 1, nil).
		Once()

	users, total, err := (&userComponentImpl{userStore: store}).IndexAll(ctx, req)

	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, users, 1)
	require.Equal(t, user.ID, users[0].ID)
	require.Equal(t, user.Username, users[0].Username)
	require.Equal(t, user.Email, users[0].Email)
	require.NotNil(t, users[0].DeletedAt)
	require.Equal(t, deletedAt, *users[0].DeletedAt)
}

// TestUserComponent_UserChoice limits another user's voucher detail to identity and active personal namespaces.
func TestUserComponent_UserChoice(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	personal := database.Namespace{Path: "alice", UUID: "personal-ns", NamespaceType: database.UserNamespace}
	deleted := personal
	deleted.UUID, deleted.DeletedAt = "deleted-ns", time.Now()
	user := database.User{ID: 42, UUID: "user-uuid", Username: "alice", NickName: "Alice", Avatar: "avatar.png",
		Email: "private@example.com", Phone: "123456", RoleAssignments: superAdminRoleAssignments(),
		Namespaces: []database.Namespace{personal, {Path: "org", UUID: "org-ns", NamespaceType: database.OrgNamespace}, deleted},
	}
	for _, tc := range []struct {
		name string
		user database.User
		err  error
	}{
		{name: "another user", user: user},
		{name: "no namespace", user: database.User{Username: "alice"}},
		{name: "missing user", err: sql.ErrNoRows},
		{name: "store failure", err: errors.New("store unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockUserStore(t)
			store.EXPECT().FindByUsername(ctx, "alice").Return(tc.user, tc.err).Once()
			choice, err := (&userComponentImpl{userStore: store}).UserChoice(ctx, "alice")
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			encoded, err := json.Marshal(choice)
			require.NoError(t, err)
			if tc.name == "no namespace" {
				require.JSONEq(t, `{"id":0,"uuid":"","username":"alice","nickname":"","avatar":"","namespaces":[]}`, string(encoded))
			} else {
				require.JSONEq(t, `{"id":42,"uuid":"user-uuid","username":"alice","nickname":"Alice","avatar":"avatar.png","namespaces":[{"Path":"alice","Type":"user","UUID":"personal-ns"}]}`, string(encoded))
			}
		})
	}
}
