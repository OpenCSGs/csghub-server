package component

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrebac "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rebac"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/user/component"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// Built-in key access has two separate entries (issue 3929):
//   - GetOrCreateBuiltinAPIKey stays namespace-admin only (its long-standing
//     contract is unchanged);
//   - GetPlaygroundBuiltinKey is the internal server-to-server entry used by
//     the API playground proxy. It returns the raw key (never to a browser)
//     and re-checks membership on every call, so a removed member loses
//     access immediately even though the shared key stays valid.

type builtinKeyMocks struct {
	tokenStore *mockdb.MockAccessTokenStore
	nsStore    *mockdb.MockNamespaceStore
	userStore  *mockdb.MockUserStore
	member     *mockcomp.MockMemberComponent
	authorizer *mockrebac.MockAuthorizer
}

func newBuiltinKeyMocks(t *testing.T) *builtinKeyMocks {
	t.Helper()
	return &builtinKeyMocks{
		tokenStore: mockdb.NewMockAccessTokenStore(t),
		nsStore:    mockdb.NewMockNamespaceStore(t),
		userStore:  mockdb.NewMockUserStore(t),
		member:     mockcomp.NewMockMemberComponent(t),
		authorizer: mockrebac.NewMockAuthorizer(t),
	}
}

func (m *builtinKeyMocks) component() *accessTokenComponentImpl {
	return &accessTokenComponentImpl{
		ts:      m.tokenStore,
		us:      m.userStore,
		nsStore: m.nsStore,
		mc:      m.member,
		rebac:   m.authorizer,
	}
}

func playgroundKeyRequest(namespaceType, nsUUID string) *types.GetAccessTokenRequest {
	return &types.GetAccessTokenRequest{
		Username:      "member1",
		OpUUID:        "member-uuid",
		NamespaceType: namespaceType,
		NSUUID:        nsUUID,
		Application:   types.AccessTokenAppAIGateway,
	}
}

func builtinKeyRequest(nsUUID string) *types.GetAccessTokenRequest {
	return &types.GetAccessTokenRequest{
		Username:    "member1",
		OpUUID:      "member-uuid",
		NSUUID:      nsUUID,
		Application: types.AccessTokenAppAIGateway,
	}
}

func builtinToken(nsUUID string) *database.AccessToken {
	return &database.AccessToken{
		ID:          1,
		Token:       "gk_builtin",
		Name:        string(types.AccessTokenTypeBuiltIn),
		NsUUID:      nsUUID,
		Application: types.AccessTokenAppAIGateway,
		TokenType:   types.AccessTokenTypeBuiltIn,
		IsActive:    true,
	}
}

func (m *builtinKeyMocks) expectExistingBuiltinKey(t *testing.T, nsUUID string) {
	t.Helper()
	m.tokenStore.EXPECT().FindBuiltinByNsUUID(mock.Anything, nsUUID, string(types.AccessTokenAppAIGateway)).
		Return(builtinToken(nsUUID), nil).Once()
}

// expectAuthUser binds the playground key resolution to the authenticated UUID
// from the internal request.
func (m *builtinKeyMocks) expectAuthUser(t *testing.T, user database.User) {
	t.Helper()
	m.userStore.EXPECT().FindByUUID(mock.Anything, "member-uuid").Return(&user, nil).Once()
}

func builtinKeyUser() database.User {
	return database.User{ID: 7, Username: "member1", UUID: "member-uuid"}
}

func TestGetPlaygroundBuiltinKey_PersonalAllowed(t *testing.T) {
	user := builtinKeyUser()
	// The user relation also contains organizations the user created; only the
	// type=user row may be selected. The path deliberately differs from the
	// username to prove the lookup does not depend on path==username.
	user.Namespaces = []database.Namespace{
		{ID: 3, Path: "member1-org", UUID: "org-ns-uuid", NamespaceType: database.OrgNamespace, UserID: user.ID},
		{ID: 9, Path: "renamed-member", UUID: "user-ns-uuid", NamespaceType: database.UserNamespace, UserID: user.ID},
	}
	m := newBuiltinKeyMocks(t)
	m.expectAuthUser(t, user)
	m.expectExistingBuiltinKey(t, "user-ns-uuid")

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), playgroundKeyRequest("user", ""))
	require.NoError(t, err)
	// The internal entry returns the raw bearer: it never reaches a browser.
	require.Equal(t, "gk_builtin", resp.Token)
	require.Equal(t, "user-ns-uuid", resp.NSUUID)
}

func TestGetPlaygroundBuiltinKey_PersonalNamespaceOfAnotherUserForbidden(t *testing.T) {
	user := builtinKeyUser()
	user.Namespaces = []database.Namespace{
		{ID: 9, Path: "member1", UUID: "user-ns-uuid", NamespaceType: database.UserNamespace, UserID: 99},
	}
	m := newBuiltinKeyMocks(t)
	m.expectAuthUser(t, user)

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), playgroundKeyRequest("user", ""))
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, resp)
}

func TestGetPlaygroundBuiltinKey_OrgMemberAllowed(t *testing.T) {
	user := builtinKeyUser()
	orgNs := database.Namespace{ID: 3, Path: "org1", UUID: "org-ns-uuid", NamespaceType: database.OrgNamespace}
	m := newBuiltinKeyMocks(t)
	m.expectAuthUser(t, user)
	m.nsStore.EXPECT().FindByUUID(mock.Anything, orgNs.UUID).Return(orgNs, nil).Once()
	m.member.EXPECT().GetMemberRole(mock.Anything, "org1", "member1").Return(types.UserRead, nil).Once()
	m.expectExistingBuiltinKey(t, orgNs.UUID)

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), playgroundKeyRequest("organization", orgNs.UUID))
	require.NoError(t, err)
	require.Equal(t, "gk_builtin", resp.Token)
	require.Equal(t, orgNs.UUID, resp.NSUUID)
}

func TestGetPlaygroundBuiltinKey_NonMemberForbidden(t *testing.T) {
	user := builtinKeyUser()
	orgNs := database.Namespace{ID: 3, Path: "org1", UUID: "org-ns-uuid", NamespaceType: database.OrgNamespace}
	m := newBuiltinKeyMocks(t)
	m.expectAuthUser(t, user)
	m.nsStore.EXPECT().FindByUUID(mock.Anything, orgNs.UUID).Return(orgNs, nil).Once()
	// Empty role means no membership row.
	m.member.EXPECT().GetMemberRole(mock.Anything, "org1", "member1").Return(types.UserRole(""), nil).Once()

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), playgroundKeyRequest("organization", orgNs.UUID))
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, resp)
}

func TestGetPlaygroundBuiltinKey_NamespaceLookupFailureIsNotForbidden(t *testing.T) {
	user := builtinKeyUser()
	m := newBuiltinKeyMocks(t)
	m.expectAuthUser(t, user)
	m.nsStore.EXPECT().FindByUUID(mock.Anything, "org-ns-uuid").
		Return(database.Namespace{}, errors.New("database unavailable")).Once()

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), playgroundKeyRequest("organization", "org-ns-uuid"))
	require.Error(t, err)
	require.False(t, errors.Is(err, errorx.ErrForbidden))
	require.Nil(t, resp)
}

func TestGetPlaygroundBuiltinKey_MembershipLookupFailureIsNotForbidden(t *testing.T) {
	user := builtinKeyUser()
	orgNs := database.Namespace{ID: 3, Path: "org1", UUID: "org-ns-uuid", NamespaceType: database.OrgNamespace}
	m := newBuiltinKeyMocks(t)
	m.expectAuthUser(t, user)
	m.nsStore.EXPECT().FindByUUID(mock.Anything, orgNs.UUID).Return(orgNs, nil).Once()
	m.member.EXPECT().GetMemberRole(mock.Anything, "org1", "member1").
		Return(types.UserRole(""), errors.New("membership store unavailable")).Once()

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), playgroundKeyRequest("organization", orgNs.UUID))
	require.Error(t, err)
	require.False(t, errors.Is(err, errorx.ErrForbidden))
	require.Nil(t, resp)
}

func TestGetPlaygroundBuiltinKey_PersonalNamespaceAsOrgForbidden(t *testing.T) {
	user := builtinKeyUser()
	userNs := database.Namespace{ID: 9, Path: "member1", UUID: "user-ns-uuid", NamespaceType: database.UserNamespace}
	m := newBuiltinKeyMocks(t)
	m.expectAuthUser(t, user)
	m.nsStore.EXPECT().FindByUUID(mock.Anything, userNs.UUID).Return(userNs, nil).Once()
	// No GetMemberRole expectation: a personal namespace is never an org scope.

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), playgroundKeyRequest("organization", userNs.UUID))
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, resp)
}

func TestGetPlaygroundBuiltinKey_UnknownTypeForbidden(t *testing.T) {
	user := builtinKeyUser()
	m := newBuiltinKeyMocks(t)
	m.expectAuthUser(t, user)

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), playgroundKeyRequest("team", "any-uuid"))
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, resp)
}

func TestGetPlaygroundBuiltinKey_UserNotFoundForbidden(t *testing.T) {
	m := newBuiltinKeyMocks(t)
	m.userStore.EXPECT().FindByUUID(mock.Anything, "member-uuid").
		Return(nil, errorx.ErrDatabaseNoRows).Once()

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), playgroundKeyRequest("user", ""))
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, resp)
}

func TestGetPlaygroundBuiltinKey_MissingAuthenticatedUUIDForbidden(t *testing.T) {
	m := newBuiltinKeyMocks(t)
	req := playgroundKeyRequest("user", "")
	req.OpUUID = ""

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), req)
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, resp)
}

// A session minted before a rename carries the old username but the same UUID.
// Resolution must follow the authenticated UUID and the DB user's current
// username: an old username that now belongs to somebody else must never
// redirect the request (and its quota) to the new holder.
func TestGetPlaygroundBuiltinKey_StaleUsernameUsesAuthenticatedUUID(t *testing.T) {
	user := builtinKeyUser()
	user.Namespaces = []database.Namespace{
		{ID: 9, Path: "member1", UUID: "user-ns-uuid", NamespaceType: database.UserNamespace, UserID: user.ID},
	}
	m := newBuiltinKeyMocks(t)
	m.expectAuthUser(t, user)
	m.expectExistingBuiltinKey(t, "user-ns-uuid")
	req := playgroundKeyRequest("user", "")
	req.Username = "name-before-rename"

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, "gk_builtin", resp.Token)
	require.Equal(t, "user-ns-uuid", resp.NSUUID)
}

func TestGetPlaygroundBuiltinKey_MismatchedAuthenticatedUUIDForbidden(t *testing.T) {
	user := builtinKeyUser()
	user.UUID = "other-uuid"
	m := newBuiltinKeyMocks(t)
	m.userStore.EXPECT().FindByUUID(mock.Anything, "member-uuid").Return(&user, nil).Once()

	resp, err := m.component().GetPlaygroundBuiltinKey(context.Background(), playgroundKeyRequest("user", ""))
	require.ErrorIs(t, err, errorx.ErrForbidden)
	require.Nil(t, resp)
}

func TestGetOrCreateBuiltinAPIKey_MemberRelaxationDoesNotLeak(t *testing.T) {
	// The admin-only entry keeps its contract: a regular organization member
	// without NamespaceCanAdmin is still rejected.
	orgNs := database.Namespace{ID: 3, Path: "org1", UUID: "org-ns-uuid", NamespaceType: database.OrgNamespace}
	m := newBuiltinKeyMocks(t)
	m.nsStore.EXPECT().FindByUUID(mock.Anything, orgNs.UUID).Return(orgNs, nil).Once()
	m.userStore.EXPECT().FindByUsername(mock.Anything, "member1", types.UserWithAdminPermissions).
		Return(database.User{ID: 7, Username: "member1", UUID: "member-uuid"}, nil).Once()
	m.authorizer.EXPECT().Check(mock.Anything, mock.MatchedBy(func(r rebac.CheckRequest) bool {
		return r.Relation == rebac.NamespaceCanAdmin
	})).Return(rebac.Decision{Allowed: false}, nil).Once()

	resp, err := m.component().GetOrCreateBuiltinAPIKey(context.Background(), builtinKeyRequest(orgNs.UUID))
	require.Error(t, err)
	require.Nil(t, resp)
	require.Contains(t, err.Error(), "does not have permission")
}

func TestGetOrCreateBuiltinAPIKey_AdminPathUnchanged(t *testing.T) {
	orgNs := database.Namespace{ID: 3, Path: "org1", UUID: "org-ns-uuid", NamespaceType: database.OrgNamespace}
	m := newBuiltinKeyMocks(t)
	m.nsStore.EXPECT().FindByUUID(mock.Anything, orgNs.UUID).Return(orgNs, nil).Once()
	m.userStore.EXPECT().FindByUsername(mock.Anything, "member1", types.UserWithAdminPermissions).
		Return(database.User{ID: 7, Username: "member1", UUID: "member-uuid"}, nil).Once()
	m.authorizer.EXPECT().Check(mock.Anything, mock.MatchedBy(func(r rebac.CheckRequest) bool {
		return r.Relation == rebac.NamespaceCanAdmin
	})).Return(rebac.Decision{Allowed: true}, nil).Once()
	m.expectExistingBuiltinKey(t, orgNs.UUID)

	resp, err := m.component().GetOrCreateBuiltinAPIKey(context.Background(), builtinKeyRequest(orgNs.UUID))
	require.NoError(t, err)
	require.Equal(t, "gk_builtin", resp.Token)
}
