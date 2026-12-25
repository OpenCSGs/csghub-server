package component

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestTokenExpirationRejectsBeforeWrites(t *testing.T) {
	c := &accessTokenComponentImpl{config: &config.Config{}}
	ctx := t.Context()
	expiry := time.Now().Add(-time.Hour)
	_, err := c.CreatePersonal(ctx, "owner", types.PersonalAccessTokenSettings{Name: "git", ExpiredAt: &expiry})
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
	err = c.EditPersonal(ctx, "owner", 1, types.PersonalAccessTokenEdit{ExpirationProvided: true, ExpiredAt: &expiry})
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
	_, err = c.Update(ctx, &types.UpdateAPIKeyRequest{ExpiredAt: &expiry})
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
	for _, app := range []types.AccessTokenApp{types.AccessTokenAppGit, "starship", types.AccessTokenAppAIGateway} {
		_, err = c.Create(ctx, &types.CreateUserTokenRequest{Application: app, ExpiredAt: expiry})
		require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
		_, err = c.RefreshToken(ctx, &types.RefreshTokenReq{App: string(app), NewExpiredAt: expiry})
		require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
	}
}

func TestTokenExpirationRenewal(t *testing.T) {
	future := time.Now().AddDate(4, 0, 0)
	for _, tc := range []struct {
		name                     string
		current, requested, want time.Time
		clear                    bool
	}{
		{name: "preserve permanent"},
		{name: "keep long expiry", current: future, want: future},
		{name: "set long expiry", requested: future, want: future},
		{name: "clear expiry", current: future, clear: true},
		{name: "replace expired secret", current: time.Now().Add(-time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockAccessTokenStore(t)
			c := &accessTokenComponentImpl{ts: store}
			token := &database.AccessToken{User: &database.User{Username: "owner"}, Application: types.AccessTokenAppStarship, Token: "old", ExpiredAt: tc.current}
			req := &types.RefreshTokenReq{Username: "owner", App: string(token.Application), TokenName: "ide", NewExpiredAt: tc.requested, ClearExpiration: tc.clear}
			store.EXPECT().FindByTokenName(t.Context(), "owner", "ide", req.App).Return(token, nil).Once()
			store.EXPECT().Refresh(t.Context(), token, mock.Anything, tc.want).Return(&database.AccessToken{Token: "replacement", User: token.User, ExpiredAt: tc.want}, nil).Once()
			result, err := c.RefreshToken(t.Context(), req)
			require.NoError(t, err)
			require.Equal(t, tc.want, result.ExpireAt)
			require.Equal(t, "replacement", result.Token)
		})
	}
}

func TestTokenExpirationBuiltinRotation(t *testing.T) {
	ctx := t.Context()
	store := mockdb.NewMockAccessTokenStore(t)
	c := &accessTokenComponentImpl{ts: store, config: &config.Config{}}
	req := &types.GetAccessTokenRequest{Username: "owner", NSUUID: "ns"}
	owner := database.User{ID: 2, Username: "owner"}
	app := types.AccessTokenAppAIGateway
	unavailable := errors.New("lookup unavailable")
	store.EXPECT().FindBuiltinByNsUUID(ctx, "ns", string(app)).Return(nil, unavailable).Once()
	key, err := c.checkOrCreateBuiltinAPIKey(ctx, req, owner)
	require.ErrorIs(t, err, unavailable)
	require.Nil(t, key)
	for _, writeErr := range []error{errorx.ErrAPIKeyEditConflict, nil} {
		start := time.Now()
		expired := &database.AccessToken{ID: 11, Token: "expired", UserID: 2, NsUUID: "ns", TokenType: types.AccessTokenTypeBuiltIn, Application: app, ExpiredAt: start.Add(-time.Hour), IsActive: true}
		store.EXPECT().FindBuiltinByNsUUID(ctx, "ns", string(app)).Return(expired, nil).Once()
		store.EXPECT().UpdateToken(ctx, mock.MatchedBy(func(k *database.AccessToken) bool {
			return k.ID == 11 && k.UserID == 2 && k.IsActive && k.NsUUID == "ns" && k.Token != "" && k.Token != "expired" &&
				k.ExpiredAt.IsZero()
		})).Return(writeErr).Once()
		key, err = c.checkOrCreateBuiltinAPIKey(ctx, req, owner)
		require.ErrorIs(t, err, writeErr)
		if writeErr != nil {
			require.Nil(t, key)
		} else {
			require.Same(t, expired, key)
		}
	}
}

func TestTokenRotationRequiresNamespace(t *testing.T) {
	store := mockdb.NewMockAccessTokenStore(t)
	c := &accessTokenComponentImpl{ts: store}
	req := &types.RefreshTokenReq{Username: "creator", App: string(types.AccessTokenAppAIGateway), TokenName: "builtin"}
	store.EXPECT().FindByTokenName(t.Context(), req.Username, req.TokenName, req.App).Return(&database.AccessToken{NsUUID: "org-ns"}, nil).Once()
	result, err := c.RefreshToken(t.Context(), req)
	require.ErrorIs(t, err, errorx.ErrNotFound)
	require.Empty(t, result.Token)
}

func TestCredentialRevisionBuiltinConflict(t *testing.T) {
	for _, scenario := range []string{"winner", "expired", "wrong namespace", "lookup error"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			store := mockdb.NewMockAccessTokenStore(t)
			c := &accessTokenComponentImpl{ts: store, config: &config.Config{}}
			req := &types.GetAccessTokenRequest{Username: "owner", NSUUID: "ns"}
			winner := &database.AccessToken{ID: 7, Token: "persisted", NsUUID: "ns", TokenType: types.AccessTokenTypeBuiltIn,
				Application: types.AccessTokenAppAIGateway, IsActive: true, ExpiredAt: time.Now().Add(time.Hour)}
			app := string(winner.Application)
			store.EXPECT().FindBuiltinByNsUUID(ctx, req.NSUUID, app).Return(nil, errorx.ErrDatabaseNoRows).Once()
			store.EXPECT().Create(ctx, mock.Anything, mock.Anything).Return(errorx.ErrAPIKeyEditConflict).Once()
			var readErr error
			switch scenario {
			case "expired":
				winner.ExpiredAt = time.Now().Add(-time.Hour)
			case "wrong namespace":
				winner.NsUUID = "other"
			case "lookup error":
				readErr = errors.New("read error")
			}
			store.EXPECT().FindBuiltinByNsUUID(ctx, req.NSUUID, app).Return(winner, readErr).Once()
			got, err := c.checkOrCreateBuiltinAPIKey(ctx, req, database.User{ID: 42, Username: req.Username})
			if scenario == "winner" {
				require.NoError(t, err)
				require.Same(t, winner, got)
			} else {
				require.Error(t, err)
				require.Nil(t, got)
			}
		})
	}
}

func TestCredentialRevisionIDELogin(t *testing.T) {
	for _, name := range []string{"codesouler-vscode", "codesouler-jetbrains"} {
		for _, scenario := range []string{"live", "expired", "concurrent", "other owner", "other namespace", "disabled", "revoked"} {
			t.Run(name+"/"+scenario, func(t *testing.T) {
				ctx := t.Context()
				store := mockdb.NewMockAccessTokenStore(t)
				users := mockdb.NewMockUserStore(t)
				c := &accessTokenComponentImpl{ts: store, us: users, config: &config.Config{}}
				now := time.Now()
				app := string(types.AccessTokenAppStarship)
				key := database.AccessToken{ID: 6, Name: name, Token: "old", UserID: 42, Application: types.AccessTokenAppStarship,
					ExpiredAt: now.Add(-time.Hour), IsActive: true}
				want := ""
				switch scenario {
				case "live":
					key.ExpiredAt = now.Add(time.Hour)
					want = key.Token
				case "expired":
					store.EXPECT().Refresh(ctx, &key, mock.Anything, mock.Anything).RunAndReturn(
						func(_ context.Context, _ *database.AccessToken, secret string, expiry time.Time) (*database.AccessToken, error) {
							require.NotEmpty(t, secret)
							require.NotEqual(t, key.Token, secret)
							require.True(t, expiry.IsZero())
							want = secret
							return &database.AccessToken{Token: secret, ExpiredAt: expiry}, nil
						}).Once()
				case "concurrent", "other owner":
					store.EXPECT().Refresh(ctx, &key, mock.Anything, mock.Anything).Return(nil, errors.New("lost race")).Once()
					winner := key
					winner.ID, winner.Token, winner.ExpiredAt = 7, "winner", time.Time{}
					if scenario == "other owner" {
						winner.UserID++
					} else {
						want = winner.Token
					}
					store.EXPECT().FindByTokenName(ctx, "owner", name, app).Return(&winner, nil).Once()
				default:
					switch scenario {
					case "disabled":
						key.IsActive = false
					case "revoked":
						key.DeletedAt = now
					case "other namespace":
						key.NsUUID = "other"
					}
					users.EXPECT().FindByUsername(ctx, "owner").Return(database.User{ID: 42, Username: "owner"}, nil).Once()
					store.EXPECT().IsExist(ctx, "owner", name, app).Return(true, nil).Once()
				}
				store.EXPECT().FindByUser(ctx, "owner", app).Return([]database.AccessToken{key}, nil).Once()
				got, err := c.GetOrCreateFirstAvaiToken(ctx, "owner", app, name)
				require.Equal(t, want, got)
				if want == "" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
			})
		}
	}
}
