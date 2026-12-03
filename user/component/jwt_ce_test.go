//go:build !ee && !saas

package component

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// TestAccountStatusCEJWTLifecycle keeps CE JWT issuance and verification independent of stored restrictions.
func TestAccountStatusCEJWTLifecycle(t *testing.T) {
	ctx := context.Background()
	user := &database.User{UUID: "ce-owner", Username: "ce-owner", AccountStatus: types.AccountStatusBanned}
	store := mockdb.NewMockUserStore(t)
	store.EXPECT().FindByUUID(ctx, user.UUID, types.UserWithAdminPermissions).Return(user, nil).Times(4)
	component := &jwtComponentImpl{us: store, SigningKey: []byte("signing-key"), ValidTime: time.Hour}
	_, token, err := component.GenerateLoginToken(ctx, types.CreateJWTReq{UUID: user.UUID})
	require.NoError(t, err)
	require.NotEmpty(t, token)
	_, generated, err := component.GenerateToken(ctx, types.CreateJWTReq{UUID: user.UUID})
	require.NoError(t, err)
	require.NotEmpty(t, generated)
	_, refreshed, err := component.RefreshToken(ctx, types.RefreshJWTReq{UUID: user.UUID, OldToken: token})
	require.NoError(t, err)
	require.NotEmpty(t, refreshed)
	parsed, err := component.ParseToken(ctx, token)
	require.NoError(t, err)
	require.Equal(t, user.UUID, parsed.UUID)
}
