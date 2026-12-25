package component

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockacct "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/accounting"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestAccessTokenComponent_MultiSyncReadOnlyAccountCredentialRestrictions(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{}
	cfg.MultiSync.ReadOnlyAccounts = []string{"multisync", "sync-ro"}

	t.Run("Create rejects non-mirror applications for multisync and configured read-only accounts", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			username string
			app      types.AccessTokenApp
		}{
			{name: "multisync git", username: "multisync", app: types.AccessTokenAppGit},
			{name: "MultiSync mixed-case git", username: "MultiSync", app: types.AccessTokenAppGit},
			{name: "multisync aigateway", username: "multisync", app: types.AccessTokenAppAIGateway},
			{name: "multisync starship", username: "multisync", app: types.AccessTokenAppStarship},
			{name: "configured sync-ro git", username: "sync-ro", app: types.AccessTokenAppGit},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ac := &accessTokenComponentImpl{config: cfg}
				tok, err := ac.Create(ctx, &types.CreateUserTokenRequest{
					Username:    tc.username,
					TokenName:   "blocked-token",
					Application: tc.app,
					ExpiredAt:   time.Now().Add(time.Hour),
				})
				require.ErrorIs(t, err, errorx.ErrForbidden)
				require.Nil(t, tok)
			})
		}
	})

	t.Run("CreatePersonal rejects multisync", func(t *testing.T) {
		ac := &accessTokenComponentImpl{config: cfg}
		secret, err := ac.CreatePersonal(ctx, "multisync", types.PersonalAccessTokenSettings{Name: "my-pat"})
		require.ErrorIs(t, err, errorx.ErrForbidden)
		require.Empty(t, secret.Token)
	})

	t.Run("GetOrCreateFirstAvaiToken rejects non-mirror apps for multisync", func(t *testing.T) {
		ac := &accessTokenComponentImpl{config: cfg}
		tok, err := ac.GetOrCreateFirstAvaiToken(ctx, "MultiSync", string(types.AccessTokenAppGit), "default")
		require.ErrorIs(t, err, errorx.ErrForbidden)
		require.Empty(t, tok)
	})

	t.Run("GetOrCreateFirstUsableTokenInNs rejects non-mirror apps for multisync", func(t *testing.T) {
		ac := &accessTokenComponentImpl{config: cfg}
		tok, err := ac.GetOrCreateFirstUsableTokenInNs(ctx, &types.GetAccessTokenRequest{
			Username:    "multisync",
			NSUUID:      "ns-uuid",
			Application: types.AccessTokenAppAIGateway,
		}, "fallback")
		require.ErrorIs(t, err, errorx.ErrForbidden)
		require.Empty(t, tok)
	})

	t.Run("checkOrCreateBuiltinAPIKey rejects multisync", func(t *testing.T) {
		ac := &accessTokenComponentImpl{config: cfg}
		tok, err := ac.checkOrCreateBuiltinAPIKey(ctx, &types.GetAccessTokenRequest{
			Username:    "multisync",
			NSUUID:      "ns-uuid",
			Application: types.AccessTokenAppAIGateway,
		}, database.User{ID: 7, Username: "multisync"})
		require.ErrorIs(t, err, errorx.ErrForbidden)
		require.Nil(t, tok)
	})

	t.Run("Create still allows AccessTokenAppMirror for multisync", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUsername(mock.Anything, "multisync").Return(database.User{
			ID:       99,
			Username: "multisync",
			UUID:     "multisync-uuid",
		}, nil).Once()

		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().IsExist(mock.Anything, "multisync", "mirror-default", string(types.AccessTokenAppMirror)).Return(false, nil).Once()
		mockTokenStore.EXPECT().Create(mock.Anything, mock.MatchedBy(func(tok *database.AccessToken) bool {
			return tok.UserID == 99 && tok.Application == types.AccessTokenAppMirror && tok.Name == "mirror-default"
		}), mock.Anything).Return(nil).Once()

		mockAcct := mockacct.NewMockAccountingClient(t)
		mockAcct.EXPECT().GetQuotaByID("multisync").Return(map[string]any{"repo_count_limit": 10}, nil).Once()

		ac := &accessTokenComponentImpl{
			us:         mockUserStore,
			ts:         mockTokenStore,
			acctClient: mockAcct,
			config:     cfg,
		}
		tok, err := ac.Create(ctx, &types.CreateUserTokenRequest{
			Username:    "multisync",
			TokenName:   "mirror-default",
			Application: types.AccessTokenAppMirror,
		})
		require.NoError(t, err)
		require.NotNil(t, tok)
		require.Equal(t, types.AccessTokenAppMirror, tok.Application)
	})
}
