package component

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database"
	commontypes "opencsg.com/csghub-server/common/types"
)

// resolveNamespaceSelection validates the namespace a personal caller picked
// once per request: a user selection keeps own-namespace matching, an
// organization selection is resolved against the caller's memberships and
// becomes a direct namespace-uuid equality, and anything unverifiable fails
// closed to public-only visibility (user uuid cleared).

func newSelectionComponent(t *testing.T) (*openaiComponentImpl, *mockdb.MockUserStore, *mockdb.MockOrgStore) {
	t.Helper()
	userStore := mockdb.NewMockUserStore(t)
	orgStore := mockdb.NewMockOrgStore(t)
	return &openaiComponentImpl{userStore: userStore, organStore: orgStore}, userStore, orgStore
}

func TestResolveNamespaceSelection(t *testing.T) {
	ctx := context.Background()

	t.Run("user selection needs no lookup", func(t *testing.T) {
		comp, _, _ := newSelectionComponent(t)
		caller := &commontypes.GatewayWhitelistCaller{
			NsUUID: "user-uuid", UserUUID: "user-uuid", SelectedNamespaceType: "user",
		}
		resolved := comp.resolveNamespaceSelection(ctx, caller)
		require.Equal(t, "user-uuid", resolved.UserUUID)
		require.Empty(t, resolved.NamespaceUUID)
		require.Empty(t, resolved.SelectedNamespaceType)
	})

	t.Run("organization selection of a member becomes a direct uuid match", func(t *testing.T) {
		comp, userStore, orgStore := newSelectionComponent(t)
		userStore.EXPECT().FindByUUID(ctx, "user-uuid").Return(&database.User{ID: 7}, nil).Once()
		orgStore.EXPECT().GetUserBelongOrgs(ctx, int64(7)).Return([]database.Organization{
			{ID: 3, Namespace: &database.Namespace{UUID: "other-ns"}},
			{ID: 4, Namespace: &database.Namespace{UUID: "org-ns-uuid"}},
		}, nil).Once()
		caller := &commontypes.GatewayWhitelistCaller{
			NsUUID: "user-uuid", UserUUID: "user-uuid",
			SelectedNamespaceType: "organization", SelectedNamespaceUUID: "org-ns-uuid",
		}
		resolved := comp.resolveNamespaceSelection(ctx, caller)
		require.Equal(t, "org-ns-uuid", resolved.NamespaceUUID)
		require.Len(t, resolved.SelectedNamespaceType, 0)
	})

	t.Run("non-member organization selection fails closed", func(t *testing.T) {
		comp, userStore, orgStore := newSelectionComponent(t)
		userStore.EXPECT().FindByUUID(ctx, "user-uuid").Return(&database.User{ID: 7}, nil).Once()
		orgStore.EXPECT().GetUserBelongOrgs(ctx, int64(7)).Return([]database.Organization{
			{ID: 3, Namespace: &database.Namespace{UUID: "other-ns"}},
		}, nil).Once()
		caller := &commontypes.GatewayWhitelistCaller{
			NsUUID: "user-uuid", UserUUID: "user-uuid",
			SelectedNamespaceType: "organization", SelectedNamespaceUUID: "forged-ns-uuid",
		}
		resolved := comp.resolveNamespaceSelection(ctx, caller)
		require.Empty(t, resolved.NamespaceUUID)
		require.Empty(t, resolved.UserUUID, "unverifiable selection must not fall back to own grants")
		require.Equal(t, "user-uuid", resolved.NsUUID, "owner visibility keeps the caller identity")
	})

	t.Run("membership lookup failure fails closed", func(t *testing.T) {
		comp, userStore, _ := newSelectionComponent(t)
		userStore.EXPECT().FindByUUID(ctx, "user-uuid").Return(nil, errors.New("db down")).Once()
		caller := &commontypes.GatewayWhitelistCaller{
			NsUUID: "user-uuid", UserUUID: "user-uuid",
			SelectedNamespaceType: "organization", SelectedNamespaceUUID: "org-ns-uuid",
		}
		resolved := comp.resolveNamespaceSelection(ctx, caller)
		require.Empty(t, resolved.UserUUID)
	})

	t.Run("api key identity ignores the selection", func(t *testing.T) {
		comp, _, _ := newSelectionComponent(t)
		caller := &commontypes.GatewayWhitelistCaller{
			NsUUID: "key-ns", NamespaceUUID: "key-ns",
			SelectedNamespaceType: "organization", SelectedNamespaceUUID: "org-ns-uuid",
		}
		resolved := comp.resolveNamespaceSelection(ctx, caller)
		require.Equal(t, "key-ns", resolved.NamespaceUUID)
		require.Empty(t, resolved.SelectedNamespaceUUID)
	})

	t.Run("unknown selection type fails closed", func(t *testing.T) {
		comp, _, _ := newSelectionComponent(t)
		caller := &commontypes.GatewayWhitelistCaller{
			NsUUID: "user-uuid", UserUUID: "user-uuid", SelectedNamespaceType: "team",
		}
		resolved := comp.resolveNamespaceSelection(ctx, caller)
		require.Empty(t, resolved.UserUUID)
	})
}
