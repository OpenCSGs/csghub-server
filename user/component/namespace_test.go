package component

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestNamespaceComponent_GetInfo(t *testing.T) {
	t.Run("user namespace", func(t *testing.T) {
		user := database.User{
			ID:       1,
			Username: "user1",
			Avatar:   "user_avatar",
		}
		namespace := database.Namespace{
			ID:            1,
			Path:          user.Username,
			UserID:        user.ID,
			User:          user,
			NamespaceType: database.UserNamespace,
			Mirrored:      false,
		}
		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNamespaceStore.EXPECT().FindByPath(mock.Anything, user.Username).Return(namespace, nil).Once()

		mc := &namespaceComponentImpl{
			ns: mockNamespaceStore,
		}
		actual, err := mc.GetInfo(context.Background(), user.Username)
		require.Empty(t, err)

		expected := &types.Namespace{
			Path:   user.Username,
			Type:   "user",
			Avatar: user.Avatar,
			NSType: "user",
			User:   types.User{ID: user.ID, Username: user.Username},
		}
		require.EqualValues(t, expected, actual)
	})

	t.Run("org namespace", func(t *testing.T) {
		user := database.User{
			ID:       1,
			Username: "user1",
			Avatar:   "user_avatar",
		}
		org := database.Organization{
			ID:      1,
			Name:    "org1",
			Logo:    "org_logo",
			OrgType: "school",
		}
		namespace := database.Namespace{
			ID:            1,
			Path:          org.Name,
			UserID:        user.ID,
			User:          user,
			NamespaceType: database.OrgNamespace,
			Mirrored:      false,
		}
		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNamespaceStore.EXPECT().FindByPath(mock.Anything, org.Name).Return(namespace, nil).Once()

		mockOrgStore := mockdb.NewMockOrgStore(t)
		mockOrgStore.EXPECT().FindByPath(mock.Anything, org.Name).Return(org, nil).Once()

		mc := &namespaceComponentImpl{
			ns: mockNamespaceStore,
			os: mockOrgStore,
		}
		actual, err := mc.GetInfo(context.Background(), org.Name)
		require.Empty(t, err)

		expected := &types.Namespace{
			Path:   org.Name,
			Type:   org.OrgType,
			Avatar: org.Logo,
			NSType: "organization",
			User:   types.User{ID: user.ID, Username: user.Username},
		}
		require.EqualValues(t, expected, actual)

	})
}

func TestNamespaceComponent_GetInfoByUUID(t *testing.T) {
	t.Run("user namespace by uuid", func(t *testing.T) {
		namespaceUUID := "test-namespace-uuid"
		user := database.User{
			ID:       1,
			Username: "user1",
			Avatar:   "user_avatar",
		}
		namespace := database.Namespace{
			ID:            1,
			Path:          user.Username,
			UUID:          namespaceUUID,
			UserID:        user.ID,
			User:          user,
			NamespaceType: database.UserNamespace,
			Mirrored:      false,
		}
		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNamespaceStore.EXPECT().FindByUUID(mock.Anything, namespaceUUID).Return(namespace, nil).Once()

		mc := &namespaceComponentImpl{
			ns: mockNamespaceStore,
		}
		actual, err := mc.GetInfoByUUID(context.Background(), namespaceUUID)
		require.Empty(t, err)

		expected := &types.Namespace{
			Path:   user.Username,
			Type:   "user",
			UUID:   namespaceUUID,
			Avatar: user.Avatar,
			NSType: "user",
			User:   types.User{ID: user.ID, Username: user.Username},
		}
		require.EqualValues(t, expected, actual)
	})

	t.Run("org namespace by uuid", func(t *testing.T) {
		namespaceUUID := "test-namespace-uuid"
		user := database.User{
			ID:       1,
			Username: "user1",
			Avatar:   "user_avatar",
		}
		org := database.Organization{
			ID:      1,
			Name:    "org1",
			Logo:    "org_logo",
			OrgType: "school",
		}
		namespace := database.Namespace{
			ID:            1,
			Path:          org.Name,
			UUID:          namespaceUUID,
			UserID:        user.ID,
			User:          user,
			NamespaceType: database.OrgNamespace,
			Mirrored:      false,
		}
		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNamespaceStore.EXPECT().FindByUUID(mock.Anything, namespaceUUID).Return(namespace, nil).Once()

		mockOrgStore := mockdb.NewMockOrgStore(t)
		mockOrgStore.EXPECT().FindByPath(mock.Anything, org.Name).Return(org, nil).Once()

		mc := &namespaceComponentImpl{
			ns: mockNamespaceStore,
			os: mockOrgStore,
		}
		actual, err := mc.GetInfoByUUID(context.Background(), namespaceUUID)
		require.Empty(t, err)

		expected := &types.Namespace{
			Path:   org.Name,
			Type:   org.OrgType,
			UUID:   namespaceUUID,
			Avatar: org.Logo,
			NSType: "organization",
			User:   types.User{ID: user.ID, Username: user.Username},
		}
		require.EqualValues(t, expected, actual)
	})
}

func TestNamespaceComponent_GetInfoByUUIDs(t *testing.T) {
	t.Run("user and org namespaces by uuids", func(t *testing.T) {
		userNamespaceUUID := "11111111-1111-4111-8111-111111111111"
		orgNamespaceUUID := "22222222-2222-4222-8222-222222222222"
		user := database.User{
			ID:       1,
			Username: "user1",
			Avatar:   "user_avatar",
		}
		org := database.Organization{
			ID:      1,
			Name:    "org1",
			Logo:    "org_logo",
			OrgType: "enterprise",
		}
		userNamespace := database.Namespace{
			ID:            1,
			Path:          user.Username,
			UUID:          userNamespaceUUID,
			UserID:        user.ID,
			User:          user,
			NamespaceType: database.UserNamespace,
			Mirrored:      false,
		}
		orgNamespace := database.Namespace{
			ID:            2,
			Path:          org.Name,
			UUID:          orgNamespaceUUID,
			UserID:        user.ID,
			User:          user,
			NamespaceType: database.OrgNamespace,
			Mirrored:      false,
		}

		mockNamespaceStore := mockdb.NewMockNamespaceStore(t)
		mockNamespaceStore.EXPECT().FindByUUIDs(mock.Anything, []string{userNamespaceUUID, orgNamespaceUUID}).
			Return([]database.Namespace{userNamespace, orgNamespace}, nil).Once()
		mockOrgStore := mockdb.NewMockOrgStore(t)
		mockOrgStore.EXPECT().FindByPath(mock.Anything, org.Name).Return(org, nil).Once()

		mc := &namespaceComponentImpl{
			ns: mockNamespaceStore,
			os: mockOrgStore,
		}
		actual, err := mc.GetInfoByUUIDs(context.Background(), []string{userNamespaceUUID, orgNamespaceUUID})
		require.NoError(t, err)

		require.Equal(t, []*types.Namespace{
			{
				Path:   user.Username,
				Type:   string(database.UserNamespace),
				UUID:   userNamespaceUUID,
				Avatar: user.Avatar,
				NSType: string(database.UserNamespace),
				User:   types.User{ID: user.ID, Username: user.Username},
			},
			{
				Path:   org.Name,
				Type:   org.OrgType,
				UUID:   orgNamespaceUUID,
				Avatar: org.Logo,
				NSType: string(database.OrgNamespace),
				User:   types.User{ID: user.ID, Username: user.Username},
			},
		}, actual)
	})
}

func TestNamespaceComponent_ResolveNotificationRecipients(t *testing.T) {
	ctx := context.Background()

	t.Run("personal namespace resolves user via namespace_id when U != N", func(t *testing.T) {
		mockNS := mockdb.NewMockNamespaceStore(t)
		mockUser := mockdb.NewMockUserStore(t)

		mockNS.EXPECT().FindByUUID(ctx, "personal-ns-uuid").Return(database.Namespace{
			ID:            10,
			UUID:          "personal-ns-uuid",
			NamespaceType: database.UserNamespace,
		}, nil).Once()
		mockUser.EXPECT().FindByNamespaceID(ctx, int64(10)).Return(&database.User{
			ID:   100,
			UUID: "user-uuid-100",
		}, nil).Once()

		mc := &namespaceComponentImpl{ns: mockNS, us: mockUser}
		recipients, err := mc.ResolveNotificationRecipients(ctx, "personal-ns-uuid", "")
		require.NoError(t, err)
		require.Equal(t, []string{"user-uuid-100"}, recipients)
	})

	t.Run("personal namespace skips frozen or banned user", func(t *testing.T) {
		mockNS := mockdb.NewMockNamespaceStore(t)
		mockUser := mockdb.NewMockUserStore(t)

		mockNS.EXPECT().FindByUUID(ctx, "frozen-ns-uuid").Return(database.Namespace{
			ID:            12,
			UUID:          "frozen-ns-uuid",
			NamespaceType: database.UserNamespace,
		}, nil).Once()
		mockUser.EXPECT().FindByNamespaceID(ctx, int64(12)).Return(&database.User{
			ID:          102,
			UUID:        "frozen-user-uuid",
			LoginFrozen: true,
		}, nil).Once()
		mockNS.EXPECT().FindByUUID(ctx, "banned-ns-uuid").Return(database.Namespace{
			ID:            13,
			UUID:          "banned-ns-uuid",
			NamespaceType: database.UserNamespace,
		}, nil).Once()
		mockUser.EXPECT().FindByNamespaceID(ctx, int64(13)).Return(&database.User{
			ID:            103,
			UUID:          "banned-user-uuid",
			AccountStatus: types.AccountStatusBanned,
		}, nil).Once()

		mc := &namespaceComponentImpl{ns: mockNS, us: mockUser}
		recipients, err := mc.ResolveNotificationRecipients(ctx, "frozen-ns-uuid", "")
		require.NoError(t, err)
		require.Empty(t, recipients)

		recipients, err = mc.ResolveNotificationRecipients(ctx, "banned-ns-uuid", "")
		require.NoError(t, err)
		require.Empty(t, recipients)
	})

	t.Run("personal namespace resolves legacy U == N", func(t *testing.T) {
		mockNS := mockdb.NewMockNamespaceStore(t)
		mockUser := mockdb.NewMockUserStore(t)

		mockNS.EXPECT().FindByUUID(ctx, "legacy-uuid").Return(database.Namespace{
			ID:            11,
			UUID:          "legacy-uuid",
			NamespaceType: database.UserNamespace,
		}, nil).Once()
		mockUser.EXPECT().FindByNamespaceID(ctx, int64(11)).Return(&database.User{
			ID:   101,
			UUID: "legacy-uuid",
		}, nil).Once()

		mc := &namespaceComponentImpl{ns: mockNS, us: mockUser}
		recipients, err := mc.ResolveNotificationRecipients(ctx, "legacy-uuid", "")
		require.NoError(t, err)
		require.Equal(t, []string{"legacy-uuid"}, recipients)
	})

	t.Run("org namespace resolves active admin recipients when O != N and deduplicates", func(t *testing.T) {
		mockNS := mockdb.NewMockNamespaceStore(t)
		mockOrg := mockdb.NewMockOrgStore(t)
		mockMember := mockdb.NewMockMemberStore(t)

		mockNS.EXPECT().FindByUUID(ctx, "org-ns-uuid").Return(database.Namespace{
			ID:            20,
			UUID:          "org-ns-uuid",
			NamespaceType: database.OrgNamespace,
		}, nil).Once()
		mockOrg.EXPECT().FindByNamespaceID(ctx, int64(20)).Return(&database.Organization{
			ID:          200,
			Name:        "acme",
			NamespaceID: 20,
		}, nil).Once()
		mockMember.EXPECT().AdminUserUUIDsByOrganizationID(ctx, int64(200)).Return(
			[]string{"admin-a", " admin-b ", "admin-a", ""}, nil,
		).Once()

		mc := &namespaceComponentImpl{ns: mockNS, os: mockOrg, ms: mockMember}
		recipients, err := mc.ResolveNotificationRecipients(ctx, "org-ns-uuid", "")
		require.NoError(t, err)
		require.Equal(t, []string{"admin-a", "admin-b"}, recipients)
	})

	t.Run("org namespace resolves active admin recipients when legacy O == N and members U != N", func(t *testing.T) {
		sharedOrgNSUUID := uuid.MustParse("33333333-3333-4333-8333-333333333333")
		mockNS := mockdb.NewMockNamespaceStore(t)
		mockOrg := mockdb.NewMockOrgStore(t)
		mockMember := mockdb.NewMockMemberStore(t)

		mockNS.EXPECT().FindByUUID(ctx, sharedOrgNSUUID.String()).Return(database.Namespace{
			ID:            22,
			UUID:          sharedOrgNSUUID.String(),
			NamespaceType: database.OrgNamespace,
		}, nil).Once()
		mockOrg.EXPECT().FindByNamespaceID(ctx, int64(22)).Return(&database.Organization{
			ID:          202,
			UUID:        sharedOrgNSUUID,
			Name:        "legacy-org",
			NamespaceID: 22,
		}, nil).Once()
		mockMember.EXPECT().AdminUserUUIDsByOrganizationID(ctx, int64(202)).Return(
			[]string{"member-admin-1", "member-admin-2"}, nil,
		).Once()

		mc := &namespaceComponentImpl{ns: mockNS, os: mockOrg, ms: mockMember}
		recipients, err := mc.ResolveNotificationRecipients(ctx, sharedOrgNSUUID.String(), "")
		require.NoError(t, err)
		require.Equal(t, []string{"member-admin-1", "member-admin-2"}, recipients)
		require.NotContains(t, recipients, sharedOrgNSUUID.String())
	})

	t.Run("org namespace returns operator when still active member and falls back to admins when exited", func(t *testing.T) {
		mockNS := mockdb.NewMockNamespaceStore(t)
		mockOrg := mockdb.NewMockOrgStore(t)
		mockMember := mockdb.NewMockMemberStore(t)

		mockNS.EXPECT().FindByUUID(ctx, "org-ns-uuid").Return(database.Namespace{
			ID:            20,
			UUID:          "org-ns-uuid",
			NamespaceType: database.OrgNamespace,
		}, nil).Twice()
		mockOrg.EXPECT().FindByNamespaceID(ctx, int64(20)).Return(&database.Organization{
			ID:          200,
			Name:        "acme",
			NamespaceID: 20,
		}, nil).Twice()
		mockMember.EXPECT().IsActiveMemberByUserUUID(ctx, int64(200), "op-active").Return(true, nil).Once()
		mockMember.EXPECT().IsActiveMemberByUserUUID(ctx, int64(200), "op-exited").Return(false, nil).Once()
		mockMember.EXPECT().AdminUserUUIDsByOrganizationID(ctx, int64(200)).Return([]string{"admin-a"}, nil).Once()

		mc := &namespaceComponentImpl{ns: mockNS, os: mockOrg, ms: mockMember}
		recipients, err := mc.ResolveNotificationRecipients(ctx, "org-ns-uuid", "op-active")
		require.NoError(t, err)
		require.Equal(t, []string{"op-active"}, recipients)

		recipients, err = mc.ResolveNotificationRecipients(ctx, "org-ns-uuid", "op-exited")
		require.NoError(t, err)
		require.Equal(t, []string{"admin-a"}, recipients)
	})

	t.Run("missing namespace or deleted org returns empty recipients", func(t *testing.T) {
		mockNS := mockdb.NewMockNamespaceStore(t)
		mockNS.EXPECT().FindByUUID(ctx, "missing-ns").Return(database.Namespace{}, errorx.ErrDatabaseNoRows).Once()

		mc := &namespaceComponentImpl{ns: mockNS}
		recipients, err := mc.ResolveNotificationRecipients(ctx, "missing-ns", "")
		require.NoError(t, err)
		require.Empty(t, recipients)

		mockNS2 := mockdb.NewMockNamespaceStore(t)
		mockOrg2 := mockdb.NewMockOrgStore(t)
		mockMember2 := mockdb.NewMockMemberStore(t)
		mockNS2.EXPECT().FindByUUID(ctx, "deleted-org-ns").Return(database.Namespace{
			ID:            21,
			UUID:          "deleted-org-ns",
			NamespaceType: database.OrgNamespace,
		}, nil).Once()
		mockOrg2.EXPECT().FindByNamespaceID(ctx, int64(21)).Return(nil, sql.ErrNoRows).Once()

		mc2 := &namespaceComponentImpl{ns: mockNS2, os: mockOrg2, ms: mockMember2}
		recipients, err = mc2.ResolveNotificationRecipients(ctx, "deleted-org-ns", "")
		require.NoError(t, err)
		require.Empty(t, recipients)
	})

	t.Run("propagates store error and guards nil dependencies", func(t *testing.T) {
		mockNS := mockdb.NewMockNamespaceStore(t)
		mockNS.EXPECT().FindByUUID(ctx, "err-ns").Return(database.Namespace{}, errors.New("db down")).Once()

		mc := &namespaceComponentImpl{ns: mockNS}
		_, err := mc.ResolveNotificationRecipients(ctx, "err-ns", "")
		require.Error(t, err)

		emptyComp := &namespaceComponentImpl{}
		_, err = emptyComp.ResolveNotificationRecipients(ctx, "any-ns", "")
		require.Error(t, err)
	})
}
