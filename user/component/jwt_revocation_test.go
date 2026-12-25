package component

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/types/enum"
)

func TestAccountStatusJWTLifecycle(t *testing.T) {
	ctx := context.Background()
	user := &database.User{UUID: "jwt-owner", Username: "owner", AccountStatus: types.AccountStatusBanned}
	store := mockdb.NewMockUserStore(t)
	store.EXPECT().FindByUUID(ctx, user.UUID, types.UserWithAdminPermissions).Return(user, nil)
	cutoff := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	now := cutoff.Add(-time.Second)
	c := &jwtComponentImpl{us: store, rc: jwtTestRedis(t), SigningKey: []byte("signing-key"), ValidTime: time.Hour, now: func() time.Time { return now }}
	old, err := c.signClaims(c.buildClaims(user, now.Add(time.Hour)))
	require.NoError(t, err)
	login := types.CreateJWTReq{UUID: user.UUID}
	refresh := types.RefreshJWTReq{UUID: user.UUID, OldToken: old}
	_, _, err = c.GenerateLoginToken(ctx, login)
	require.ErrorIs(t, err, errorx.ErrAccountBanned)
	_, _, err = c.GenerateToken(ctx, login)
	require.ErrorIs(t, err, errorx.ErrNeedOldToken)
	_, _, err = c.RefreshToken(ctx, refresh)
	require.ErrorIs(t, err, errorx.ErrInvalidJWT)
	_, err = c.ParseToken(ctx, old)
	require.ErrorIs(t, err, errorx.ErrInvalidJWT)

	user.AccountStatus = types.AccountStatusActive
	store.EXPECT().CheckTokenIdentity(ctx, user.UUID, now.Unix()).Return(errorx.ErrInvalidJWT).Twice()
	_, err = c.ParseToken(ctx, old)
	require.ErrorIs(t, err, errorx.ErrInvalidJWT)
	_, _, err = c.RefreshToken(ctx, refresh)
	require.ErrorIs(t, err, errorx.ErrInvalidJWT)
	now = cutoff
	store.EXPECT().CheckTokenIdentity(ctx, user.UUID, now.Unix()).Return(errorx.ErrInvalidJWT).Once()
	_, blocked, err := c.GenerateLoginToken(ctx, login)
	require.ErrorIs(t, err, errorx.ErrInvalidJWT)
	require.Empty(t, blocked)
	now = now.Add(time.Second)
	store.EXPECT().CheckTokenIdentity(ctx, user.UUID, now.Unix()).Return(nil).Once()
	_, fresh, err := c.GenerateLoginToken(ctx, login)
	require.NoError(t, err)
	require.NotEqual(t, old, fresh)
}

func TestCredentialRevisionJWTRefreshKeepsLoginBoundary(t *testing.T) {
	for _, scenario := range []string{"pending revocation", "later revocation", "rollback", "legacy without iat"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
			user := &database.User{UUID: uuid.NewString(), Username: "owner"}
			store := mockdb.NewMockUserStore(t)
			store.EXPECT().FindByUUID(ctx, user.UUID, types.UserWithAdminPermissions).Return(user, nil)
			c := &jwtComponentImpl{us: store, rc: jwtTestRedis(t), now: func() time.Time { return now },
				SigningKey: []byte("signing-key"), ValidTime: time.Hour}
			original := c.loginClaims(user)
			if scenario == "legacy without iat" {
				original.IssuedAt = nil
			}
			token, err := c.signClaims(original)
			require.NoError(t, err)
			cutoff := now.Add(time.Second)
			committed := false
			store.EXPECT().CheckTokenIdentity(ctx, user.UUID, mock.Anything).RunAndReturn(func(_ context.Context, _ string, issued int64) error {
				if committed && issued <= cutoff.Unix() {
					return errorx.ErrInvalidJWT
				}
				return nil
			})
			// Both refresh checks see only the previously committed account.
			for range 2 {
				now = now.Add(2 * time.Second)
				next, signed, err := c.RefreshToken(ctx, types.RefreshJWTReq{UUID: user.UUID, OldToken: token})
				require.NoError(t, err)
				require.Equal(t, original.IssuedAtUnix(), next.IssuedAtUnix())
				require.Equal(t, now.Add(time.Hour).Unix(), next.ExpiresAt.Unix())
				require.NotEqual(t, signed, token)
				token = signed
			}
			if scenario == "later revocation" {
				cutoff = now.Add(time.Second)
			}
			now = now.Add(2 * time.Second)
			committed = scenario != "rollback"
			_, err = c.ParseToken(ctx, token)
			if committed {
				require.ErrorIs(t, err, errorx.ErrInvalidJWT)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestJWTConcurrentRefreshAndAudit(t *testing.T) {
	ctx := context.Background()
	mr, rc := newTestMiniRedis(t)
	store := mockdb.NewMockUserStore(t)
	user := &database.User{UUID: uuid.NewString(), Username: "owner"}
	fixed := time.Now().UTC().Truncate(time.Second)
	c := &jwtComponentImpl{us: store, rc: rc, SigningKey: []byte("signing-key"), ValidTime: time.Hour, now: func() time.Time { return fixed }}
	old, err := c.signClaims(c.buildClaims(user, fixed.Add(time.Hour)))
	require.NoError(t, err)

	// Both candidates must pass the read checks before either can consume the marker.
	ready := make(chan struct{}, 2)
	proceed := make(chan struct{})
	store.EXPECT().FindByUUID(ctx, user.UUID, types.UserWithAdminPermissions).Run(func(context.Context, string, ...types.UserQueryOption) {
		ready <- struct{}{}
		<-proceed
	}).Return(user, nil).Twice()
	store.EXPECT().CheckTokenIdentity(ctx, user.UUID, fixed.Unix()).Return(nil).Times(3)
	audit := mockdb.NewMockAuditLogStore(t)
	c.audit = audit
	req := types.CreateJWTReq{UUID: user.UUID, OldToken: old, AuthType: "system", IPAddress: "127.0.0.1"}
	for _, outcome := range []string{"issued", "denied"} {
		audit.EXPECT().Create(ctx, mock.MatchedBy(func(log *database.AuditLog) bool {
			return log.TableName == "jwt_issuance" && log.ResourceID == req.UUID && log.AuthType == req.AuthType &&
				log.Action == enum.AuditActionCreation && log.IPAddress == req.IPAddress && log.OperatorID == "" &&
				log.BearerToken == "" && string(log.After) == `{"outcome":"`+outcome+`"}`
		})).Return(nil).Once()
	}
	type result struct {
		token string
		err   error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			_, token, err := c.GenerateToken(ctx, req)
			results <- result{token, err}
		}()
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for range 2 {
		select {
		case <-ready:
		case <-timer.C:
			close(proceed)
			t.Fatal("both refresh attempts must reach the same validation point")
		}
	}
	close(proceed)
	var issued int
	for range 2 {
		var r result
		select {
		case r = <-results:
		case <-timer.C:
			t.Fatal("concurrent refresh did not return")
		}
		if r.err != nil {
			require.ErrorIs(t, r.err, errorx.ErrInvalidJWT)
			require.Empty(t, r.token)
			continue
		}
		issued++
		require.NotEmpty(t, r.token)
		require.NotEqual(t, old, r.token)
		require.NoError(t, cache.CheckJWTRevocation(ctx, rc, r.token))
	}
	require.Equal(t, 1, issued)
	require.Len(t, mr.Keys(), 1)
	require.NotContains(t, mr.Keys()[0], old)
	require.Positive(t, mr.TTL(mr.Keys()[0]))
	_, err = c.ParseToken(ctx, old)
	require.ErrorIs(t, err, errorx.ErrInvalidJWT)
}

func TestJWTRejectsRevokedAndMalformedCredentials(t *testing.T) {
	ctx := context.Background()
	mr, rc := newTestMiniRedis(t)
	c := &jwtComponentImpl{us: mockdb.NewMockUserStore(t), rc: rc, SigningKey: []byte("signing-key"), ValidTime: time.Hour}
	user := &database.User{UUID: "owner", Username: "owner"}
	check := func(raw string, want error) {
		_, err := c.ParseToken(ctx, raw)
		require.ErrorIs(t, err, want)
		_, signed, err := c.RefreshToken(ctx, types.RefreshJWTReq{UUID: user.UUID, OldToken: raw})
		require.ErrorIs(t, err, want)
		require.Empty(t, signed)
	}
	claims := c.buildClaims(user, time.Now().Add(time.Hour))
	token, err := c.signClaims(claims)
	require.NoError(t, err)
	_, err = mr.SAdd("jwt_blacklist", token)
	require.NoError(t, err)
	check(token, errorx.ErrInvalidJWT)
	mr.SetError("ERR offline")
	check(token, cache.ErrJWTRevocationUnavailable)
	c.rc = nil
	check(token, cache.ErrJWTRevocationUnavailable)
	wrong, err := jwt.NewWithClaims(jwt.SigningMethodHS384, claims).SignedString(c.SigningKey)
	require.NoError(t, err)
	check(wrong, errorx.ErrInvalidJWT)
	claims.ExpiresAt = nil
	missing, err := c.signClaims(claims)
	require.NoError(t, err)
	check(missing, errorx.ErrInvalidJWT)
	claims = c.buildClaims(user, time.Now().Add(time.Hour))
	claims.IssuedAt = jwt.NewNumericDate(time.Now().Add(time.Minute))
	future, err := c.signClaims(claims)
	require.NoError(t, err)
	check(future, errorx.ErrInvalidJWT)
}

func TestJWTRevocationDuringRefreshAndAuditFailure(t *testing.T) {
	for _, race := range []bool{false, true} {
		ctx := context.Background()
		store := mockdb.NewMockUserStore(t)
		audit := mockdb.NewMockAuditLogStore(t)
		user := &database.User{UUID: uuid.NewString(), Username: "owner"}
		c := &jwtComponentImpl{us: store, rc: jwtTestRedis(t), audit: audit, SigningKey: []byte("signing-key"), ValidTime: time.Hour}
		claims := c.buildClaims(user, time.Now().Add(time.Hour))
		token, err := c.signClaims(claims)
		require.NoError(t, err)
		req := types.CreateJWTReq{UUID: user.UUID, OldToken: token, AuthType: "system"}
		store.EXPECT().FindByUUID(ctx, user.UUID, types.UserWithAdminPermissions).Return(user, nil).Once()
		store.EXPECT().CheckTokenIdentity(ctx, user.UUID, claims.IssuedAtUnix()).Return(nil).Once()
		var secondCheck error
		if race {
			secondCheck = errorx.ErrInvalidJWT
		}
		store.EXPECT().CheckTokenIdentity(ctx, user.UUID, claims.IssuedAtUnix()).Return(secondCheck).Once()
		audit.EXPECT().Create(ctx, mock.Anything).Return(errors.New("audit unavailable")).Once()
		_, signed, err := c.GenerateToken(ctx, req)
		require.Error(t, err)
		if race {
			require.ErrorIs(t, err, errorx.ErrInvalidJWT)
		}
		require.Empty(t, signed)
		require.ErrorIs(t, cache.CheckJWTRevocation(ctx, c.rc, token), errorx.ErrInvalidJWT)
	}
}
