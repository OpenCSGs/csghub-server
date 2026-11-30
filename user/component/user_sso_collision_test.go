package component

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
)

// TestUserComponent_EnsureLocalUserFromSSO_RejectsCrossSourceBind covers the
// case where an SSO subject collides with a local user created by a different
// identity source. The external subject is only unique within its own issuer,
// so the lookup must confirm the stored provider matches the incoming one
// before reusing the account.
func TestUserComponent_EnsureLocalUserFromSSO_RejectsCrossSourceBind(t *testing.T) {
	tests := []struct {
		name              string
		storedRegProvider string
		incomingProvider  string
	}{
		{
			name:              "portico subject collides with casdoor user",
			storedRegProvider: rpc.SSOTypeCasdoor,
			incomingProvider:  rpc.SSOTypePortico,
		},
		{
			name:              "casdoor subject collides with portico user",
			storedRegProvider: rpc.SSOTypePortico,
			incomingProvider:  rpc.SSOTypeCasdoor,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockUserStore := mockdb.NewMockUserStore(t)
			uc := &userComponentImpl{
				userStore: mockUserStore,
			}

			const collidingUUID = "colliding-sub"
			mockUserStore.EXPECT().
				IsExistByUUID(mock.Anything, collidingUUID).
				Return(true, nil)
			mockUserStore.EXPECT().
				FindByUUID(mock.Anything, collidingUUID).
				Return(&database.User{
					UUID:        collidingUUID,
					Username:    "victim",
					RegProvider: tt.storedRegProvider,
				}, nil)

			cu := &rpc.SSOUserInfo{
				UUID:        collidingUUID,
				RegProvider: tt.incomingProvider,
			}

			got, err := uc.ensureLocalUserFromSSO(context.Background(), cu)

			require.Error(t, err)
			assert.Nil(t, got)
			assert.Contains(t, err.Error(), "cross-source bind")
		})
	}
}

// TestUserComponent_EnsureLocalUserFromSSO_AllowsSameProvider guards the
// legitimate path: a returning SSO login whose provider matches the stored
// account must still resolve to the existing user.
func TestUserComponent_EnsureLocalUserFromSSO_AllowsSameProvider(t *testing.T) {
	mockUserStore := mockdb.NewMockUserStore(t)
	uc := &userComponentImpl{
		userStore: mockUserStore,
	}

	const uuidStr = "sub-1"
	mockUserStore.EXPECT().
		IsExistByUUID(mock.Anything, uuidStr).
		Return(true, nil)
	mockUserStore.EXPECT().
		FindByUUID(mock.Anything, uuidStr).
		Return(&database.User{
			ID:          42,
			UUID:        uuidStr,
			Username:    "alice",
			RegProvider: rpc.SSOTypePortico,
		}, nil)
	updated := make(chan struct{}, 1)
	mockUserStore.EXPECT().UpdateLastLogin(mock.Anything, int64(42), mock.Anything).
		Run(func(context.Context, int64, time.Time) { updated <- struct{}{} }).Return(nil).Once()

	cu := &rpc.SSOUserInfo{
		UUID:        uuidStr,
		RegProvider: rpc.SSOTypePortico,
	}

	got, err := uc.ensureLocalUserFromSSO(context.Background(), cu)

	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, uuidStr, got.UUID)
	select {
	case <-updated:
	case <-time.After(time.Second):
		t.Fatal("login metadata update did not finish")
	}
}

// TestUserComponent_EnsureLocalUserFromSSO_PreservesRenamedUsername keeps Casdoor's login name independent of the local name.
func TestUserComponent_EnsureLocalUserFromSSO_PreservesRenamedUsername(t *testing.T) {
	store := mockdb.NewMockUserStore(t)
	local := &database.User{ID: 42, UUID: "stable-uuid", Username: "APPLE_abcd", RegProvider: rpc.SSOTypeCasdoor}
	store.EXPECT().IsExistByUUID(mock.Anything, local.UUID).Return(true, nil).Once()
	store.EXPECT().FindByUUID(mock.Anything, local.UUID).Return(local, nil).Once()
	updated := make(chan struct{}, 1)
	store.EXPECT().UpdateLastLogin(mock.Anything, int64(42), mock.Anything).RunAndReturn(func(context.Context, int64, time.Time) error { updated <- struct{}{}; return nil }).Once()
	component := &userComponentImpl{userStore: store}
	user, err := component.ensureLocalUserFromSSO(context.Background(), &rpc.SSOUserInfo{UUID: "stable-uuid", Name: "APPLE", RegProvider: rpc.SSOTypeCasdoor})
	require.NoError(t, err)
	require.Equal(t, "APPLE_abcd", user.Username)
	select {
	case <-updated:
	case <-time.After(time.Second):
		t.Fatal("login metadata update did not finish")
	}
}

// TestUserComponent_UpdateUserLastLoginAsync verifies field-scoped writes without mutating the login snapshot.
func TestUserComponent_UpdateUserLastLoginAsync(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "success"
		var updateErr error
		if fail {
			name = "database_failure"
			updateErr = errors.New("database unavailable")
		}
		t.Run(name, func(t *testing.T) {
			store := mockdb.NewMockUserStore(t)
			snapshot := &database.User{ID: 42, UUID: "stable-uuid", Username: "APPLE", LastLoginAt: "old-time"}
			before := *snapshot
			updated := make(chan struct{}, 1)
			store.EXPECT().UpdateLastLogin(mock.Anything, int64(42), mock.MatchedBy(func(at time.Time) bool {
				return !at.IsZero()
			})).RunAndReturn(func(ctx context.Context, _ int64, _ time.Time) error {
				assert.NoError(t, ctx.Err(), "request cancellation must not cancel the login update")
				_, hasDeadline := ctx.Deadline()
				assert.True(t, hasDeadline)
				updated <- struct{}{}
				return updateErr
			}).Once()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			component := &userComponentImpl{userStore: store}
			component.updateUserLastLoginAsync(ctx, snapshot)
			select {
			case <-updated:
			case <-time.After(time.Second):
				t.Fatal("login metadata update did not finish")
			}
			require.Equal(t, before, *snapshot)
			store.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
		})
	}
}
