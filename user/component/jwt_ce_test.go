//go:build !ee && !saas

package component

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func newTestAdminIdleRedis(t *testing.T, _ *database.User, _ string) cache.RedisClient {
	return jwtTestRedis(t)
}

// TestCEAdminJWTKeepsGlobalLifetimeAndSkipsIdleTracking preserves existing CE behavior for administrators.
func TestCEAdminJWTKeepsGlobalLifetimeAndSkipsIdleTracking(t *testing.T) {
	ctx := context.Background()
	admin := &database.User{
		UUID:            "ce-super-admin",
		Username:        "ce-super-admin",
		RoleAssignments: superAdminRoleAssignments(),
	}
	store := jwtTestUserStore(t)
	store.EXPECT().FindByUUID(ctx, admin.UUID, types.UserWithAdminPermissions).Return(admin, nil).Times(3)
	jwtc := &jwtComponentImpl{
		SigningKey: []byte("signing-key"),
		ValidTime:  24 * time.Hour,
		us:         store, rc: jwtTestRedis(t),
	}

	claims, token, err := jwtc.GenerateLoginToken(ctx, types.CreateJWTReq{UUID: admin.UUID})
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(24*time.Hour), claims.ExpiresAt.Time, 3*time.Second)

	refreshed, replacement, err := jwtc.RefreshToken(ctx, types.RefreshJWTReq{UUID: admin.UUID, OldToken: token})
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(24*time.Hour), refreshed.ExpiresAt.Time, 3*time.Second)

	parsed, err := jwtc.ParseToken(ctx, replacement)
	require.NoError(t, err)
	require.Equal(t, admin.UUID, parsed.UUID)
}
