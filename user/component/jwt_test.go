package component

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func newTestMiniRedis(t *testing.T) (*miniredis.Miniredis, cache.RedisClient) {
	t.Helper()
	mr := miniredis.RunT(t)
	rc, err := cache.NewCache(context.Background(), cache.RedisConfig{Addr: mr.Addr()})
	require.NoError(t, err)
	return mr, rc
}

func jwtTestRedis(t *testing.T) cache.RedisClient {
	t.Helper()
	_, rc := newTestMiniRedis(t)
	return rc
}

func jwtTestUserStore(t *testing.T) *mockdb.MockUserStore {
	t.Helper()
	users := mockdb.NewMockUserStore(t)
	users.EXPECT().CheckTokenIdentity(mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	return users
}

func TestJwtComponent_GenerateToken(t *testing.T) {
	mockus := jwtTestUserStore(t)
	jwt := &jwtComponentImpl{
		SigningKey: []byte("test-signing-key"),
		us:         mockus, rc: jwtTestRedis(t),
		ValidTime: time.Hour,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	user := &database.User{
		UUID:     uuid.NewString(),
		Username: "test_user_name",
	}
	mockus.EXPECT().FindByUUID(ctx, user.UUID, types.UserWithAdminPermissions).Return(user, nil).Once()

	claims, token, err := jwt.GenerateLoginToken(ctx, types.CreateJWTReq{
		UUID: user.UUID,
	})
	require.NoError(t, err)

	require.Equal(t, user.Username, claims.CurrentUser)

	renamed := *user
	renamed.Username = "renamed-after-token-was-issued"
	mockus.EXPECT().FindByUUID(ctx, user.UUID, types.UserWithAdminPermissions).Return(&renamed, nil).Once()
	parseUser, err := jwt.ParseToken(ctx, token)
	require.NoError(t, err)
	require.Equal(t, user.UUID, parseUser.UUID)
	require.Equal(t, renamed.Username, parseUser.Username)
}

func TestJwtComponent_NonAdminRefreshKeepsSlidingExpiration(t *testing.T) {
	mockus := jwtTestUserStore(t)
	jwtc := &jwtComponentImpl{
		SigningKey: []byte("test-signing-key"),
		us:         mockus, rc: jwtTestRedis(t),
		ValidTime: 24 * time.Hour,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	user := &database.User{
		UUID:     uuid.NewString(),
		Username: "normal_user",
	}
	mockus.EXPECT().FindByUUID(ctx, user.UUID, types.UserWithAdminPermissions).Return(user, nil).Once()

	old, err := jwtc.signClaims(jwtc.buildClaims(user, time.Now().Add(time.Minute)))
	require.NoError(t, err)
	claims, token, err := jwtc.RefreshToken(ctx, types.RefreshJWTReq{
		UUID:     user.UUID,
		OldToken: old,
	})
	require.NoError(t, err)
	require.NotEmpty(t, token)
	require.WithinDuration(t, time.Now().Add(24*time.Hour), claims.ExpiresAt.Time, 3*time.Second)
}

// TestJwtComponent_ParseToken_RoleAssignments verifies token verification returns current database role facts.
func TestJwtComponent_ParseToken_RoleAssignments(t *testing.T) {
	for _, tt := range userRoleOutputCases() {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			us := jwtTestUserStore(t)
			us.EXPECT().FindByUUID(ctx, tt.user.UUID, types.UserWithAdminPermissions).Return(&tt.user, nil).Once()
			const sessionID = "role-assignment-test-session"
			jwtc := &jwtComponentImpl{SigningKey: []byte("test-signing-key"), us: us, rc: newTestAdminIdleRedis(t, &tt.user, sessionID)}
			claims := jwtc.buildClaims(&tt.user, time.Now().Add(time.Hour))
			if tt.user.HasAdminRole() {
				claims.ID = sessionID
			}
			token, err := jwtc.signClaims(claims)
			require.NoError(t, err)

			user, err := jwtc.ParseToken(ctx, token)
			require.NoError(t, err)
			require.Equal(t, tt.user.UUID, user.UUID)
			require.Equal(t, tt.user.Username, user.Username)
			require.ElementsMatch(t, tt.wantRoles, user.Roles)
			require.Equal(t, tt.wantAdmin, user.Admin)
			require.Equal(t, tt.wantSuperAdmin, user.SuperAdmin)
		})
	}
}

// TestJwtComponentRejectsMissingUUID prevents username reuse from selecting another account.
func TestJwtComponentRejectsMissingUUID(t *testing.T) {
	users := jwtTestUserStore(t)
	component := &jwtComponentImpl{us: users, SigningKey: []byte("signing-key")}
	token, err := component.signClaims(component.buildClaims(&database.User{Username: "reused-name"}, time.Now().Add(time.Hour)))
	require.NoError(t, err)
	user, err := component.ParseToken(context.Background(), token)
	require.ErrorIs(t, err, errorx.ErrInvalidJWT)
	require.Nil(t, user)
}

// TestJwtComponentFrozenAccount rejects issuance, refresh and verification for closed accounts.
func TestJwtComponentFrozenAccount(t *testing.T) {
	ctx := context.Background()
	user := &database.User{UUID: "frozen-user", Username: "owner", LoginFrozen: true}
	users := jwtTestUserStore(t)
	users.EXPECT().FindByUUID(ctx, user.UUID, types.UserWithAdminPermissions).Return(user, nil).Times(3)
	component := &jwtComponentImpl{us: users, rc: jwtTestRedis(t), SigningKey: []byte("signing-key"), ValidTime: time.Hour}
	token, err := component.signClaims(component.buildClaims(user, time.Now().Add(time.Hour)))
	require.NoError(t, err)
	_, _, err = component.GenerateLoginToken(ctx, types.CreateJWTReq{UUID: user.UUID})
	require.ErrorIs(t, err, errorx.ErrForbidden)
	_, _, err = component.GenerateToken(ctx, types.CreateJWTReq{UUID: user.UUID})
	require.ErrorIs(t, err, errorx.ErrNeedOldToken)
	_, _, err = component.RefreshToken(ctx, types.RefreshJWTReq{UUID: user.UUID, OldToken: token})
	require.ErrorIs(t, err, errorx.ErrInvalidJWT)
	_, err = component.ParseToken(ctx, token)
	require.ErrorIs(t, err, errorx.ErrInvalidJWT)
}

// TestJwtComponent_ParseToken_RenamedIdentity keeps old signed sessions bound to the same UUID after name reuse.
func TestJwtComponent_ParseToken_RenamedIdentity(t *testing.T) {
	ctx := context.Background()
	us := jwtTestUserStore(t)
	current := &database.User{UUID: "original-uuid", Username: "APPLE_abcd"}
	us.EXPECT().FindByUUID(ctx, current.UUID, types.UserWithAdminPermissions).Return(current, nil).Once()
	jwtc := &jwtComponentImpl{SigningKey: []byte("test-signing-key"), us: us, rc: jwtTestRedis(t)}
	old := &database.User{UUID: current.UUID, Username: "APPLE"}
	token, err := jwtc.signClaims(jwtc.buildClaims(old, time.Now().Add(time.Hour)))
	require.NoError(t, err)
	user, err := jwtc.ParseToken(ctx, token)
	require.NoError(t, err)
	require.Equal(t, current.UUID, user.UUID)
	require.Equal(t, current.Username, user.Username)
	us.AssertNotCalled(t, "FindByUsername", mock.Anything, mock.Anything, mock.Anything)
}

// TestJwtComponent_ParseToken_RejectsUnboundIdentity forbids username fallback for missing or unavailable UUIDs.
func TestJwtComponent_ParseToken_RejectsUnboundIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, uuid string
		result     *database.User
		failure    error
	}{
		{name: "missing UUID"},
		{name: "missing user", uuid: "gone", failure: fmt.Errorf("user not found")},
		{name: "nil user", uuid: "gone"},
		{name: "different UUID", uuid: "source", result: &database.User{UUID: "other", Username: "APPLE"}},
		{name: "frozen user", uuid: "source", result: &database.User{UUID: "source", Username: "APPLE_abcd", LoginFrozen: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			us := jwtTestUserStore(t)
			if tc.uuid != "" {
				us.EXPECT().FindByUUID(ctx, tc.uuid, types.UserWithAdminPermissions).Return(tc.result, tc.failure).Once()
			}
			jwtc := &jwtComponentImpl{SigningKey: []byte("test-signing-key"), us: us, rc: jwtTestRedis(t)}
			token, err := jwtc.signClaims(jwtc.buildClaims(&database.User{UUID: tc.uuid, Username: "APPLE"}, time.Now().Add(time.Hour)))
			require.NoError(t, err)
			_, err = jwtc.ParseToken(ctx, token)
			require.Error(t, err)
			us.AssertNotCalled(t, "FindByUsername", mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

// TestJwtComponent_GenerateGitReadToken verifies the fixed 72-hour lifetime regardless of login configuration, and account checks.
func TestJwtComponent_GenerateGitReadToken(t *testing.T) {
	for _, tc := range []struct {
		name, key, uuid, repository  string
		hours                        int
		frozen, lookupError, invalid bool
	}{
		{"default", "user-key", "user", "/models/ns/repo.git", 24, false, false, false},
		{"override", "user-key", "user", "/datasets/ns/repo.git", 6, false, false, false},
		{"zero duration", "user-key", "user", "/models/ns/repo.git", 0, false, false, false},
		{"negative duration", "user-key", "user", "/models/ns/repo.git", -1, false, false, false},
		{"overflow", "user-key", "user", "/models/ns/repo.git", int((1<<63-1)/time.Hour) + 1, false, false, false},
		{"invalid repository", "user-key", "user", "/models/../repo.git", 24, false, false, true},
		{"missing key", "", "user", "/models/ns/repo.git", 24, false, false, true},
		{"missing identity", "user-key", "", "/models/ns/repo.git", 24, false, false, true},
		{"frozen", "user-key", "user", "/models/ns/repo.git", 24, true, false, false},
		{"lookup error", "user-key", "user", "/models/ns/repo.git", 24, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewJwtComponent(tc.key, tc.hours).(*jwtComponentImpl)
			users := jwtTestUserStore(t)
			c.us = users
			if !tc.invalid {
				u := &database.User{UUID: tc.uuid, Username: "remote-user", LoginFrozen: tc.frozen}
				var lookupErr error
				if tc.lookupError {
					lookupErr = fmt.Errorf("lookup unavailable")
				}
				users.EXPECT().FindByUUID(mock.Anything, tc.uuid, types.UserWithAdminPermissions).Return(u, lookupErr).Once()
			}
			credential, err := c.GenerateGitReadToken(context.Background(), tc.uuid, tc.repository)
			if tc.invalid || tc.frozen || tc.lookupError {
				require.Error(t, err)
				require.Nil(t, credential)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "remote-user", credential.Username)
			require.WithinDuration(t, time.Now().Add(72*time.Hour), credential.ExpiresAt, 2*time.Second)
			claims := new(types.GitReadJWTClaims)
			_, err = jwt.ParseWithClaims(credential.Token, claims, func(*jwt.Token) (interface{}, error) { return []byte(tc.key), nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("OpenCSG"), jwt.WithAudience(types.GitReadJWTAudience), jwt.WithExpirationRequired())
			require.NoError(t, err)
			require.Equal(t, tc.uuid, claims.Subject)
			require.Equal(t, jwt.ClaimStrings{"repo_read"}, claims.Audience)
			require.Equal(t, tc.repository, claims.Repository)
			require.Equal(t, credential.ExpiresAt.Unix(), claims.ExpiresAt.Unix())
			require.Equal(t, 72*time.Hour, claims.ExpiresAt.Sub(claims.IssuedAt.Time))
			_, err = c.ParseToken(context.Background(), credential.Token)
			require.Error(t, err, "scoped credentials cannot authenticate as login JWTs")
		})
	}
}

// TestGitReadJWTRepositoryValidation preserves canonical repository bindings after moving the shared claims.
func TestGitReadJWTRepositoryValidation(t *testing.T) {
	for _, tc := range []struct {
		path  string
		valid bool
	}{
		{"/models/ns/repo.git", true},
		{"/datasets/ns/repo.git", true},
		{"", false},
		{"models/ns/repo.git", false},
		{"//models/ns/repo.git", false},
		{"/codes/ns/repo.git", false},
		{"/models/ns/repo", false},
		{"/models/ns/.git", false},
		{"/models//repo.git", false},
		{"/models/./repo.git", false},
		{"/models/../repo.git", false},
		{"/models/ns/sub/repo.git", false},
		{"/models/ns/repo.git/", false},
		{"/models/%2e%2e/repo.git", false},
		{"/models/ns?query/repo.git", false},
		{"/models/ns#fragment/repo.git", false},
		{`/models/ns\/repo.git`, false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			claims := types.GitReadJWTClaims{Repository: tc.path}
			err := claims.ValidateRepository()
			if tc.valid {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}
