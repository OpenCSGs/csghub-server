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

// personalListStore isolates the management projection from the raw legacy API.
type personalListStore struct {
	database.PersonalAccessTokenStore
	tokens []database.AccessToken
	owner  int64
}

// ListPersonal records the numeric owner selected by the component.
func (s *personalListStore) ListPersonal(_ context.Context, owner int64) ([]database.AccessToken, error) {
	s.owner = owner
	return s.tokens, nil
}

// TestPersonalAccessTokenProjection verifies masking, disabled state, and nullable expiry.
func TestPersonalAccessTokenProjection(t *testing.T) {
	ctx := context.Background()
	users := mockdb.NewMockUserStore(t)
	users.EXPECT().FindByUsername(ctx, "alice").Return(database.User{ID: 42}, nil).Once()
	personal := &personalListStore{tokens: []database.AccessToken{
		{ID: 17, Name: "build", Token: "only-once-secret", IsActive: false},
	}}
	c := &accessTokenComponentImpl{us: users, personal: personal}

	result, err := c.ListPersonal(ctx, "alice")
	require.NoError(t, err)
	require.EqualValues(t, 42, personal.owner)
	require.Equal(t, []types.PersonalAccessToken{{ID: 17, Name: "build", Token: "on********et"}}, result)
}

// TestPersonalAccessTokenExpiredAuth ensures the shared authentication path rejects
// expiry in every edition, including CE's account-status implementation.
func TestPersonalAccessTokenExpiredAuth(t *testing.T) {
	ctx := context.Background()
	store := mockdb.NewMockAccessTokenStore(t)
	store.EXPECT().FindByToken(ctx, "expired", "git").Return(&database.AccessToken{
		Application: types.AccessTokenAppGit, ExpiredAt: time.Now().Add(-time.Hour), IsActive: true,
	}, nil)
	c := &accessTokenComponentImpl{ts: store}
	_, err := c.Check(ctx, &types.CheckAccessTokenReq{Token: "expired", Application: "git"})
	require.ErrorIs(t, err, errorx.ErrNotFound)
}

// TestPersonalAccessTokenCreateValidation rejects invalid metadata before any credential write.
func TestPersonalAccessTokenCreateValidation(t *testing.T) {
	c := &accessTokenComponentImpl{}
	past := time.Now().Add(-time.Hour)
	for _, input := range []types.PersonalAccessTokenSettings{
		{Name: "  "},
		{Name: "line\nbreak"},
		{Name: "valid", ExpiredAt: &past},
	} {
		secret, err := c.CreatePersonal(context.Background(), "alice", input)
		require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
		require.Empty(t, secret.Token)
	}
}

// TestLegacyGitTokenCreateExpiration checks permanent defaults and explicit dates.
func TestLegacyGitTokenCreateExpiration(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	future := now.AddDate(3, 0, 0)
	for _, tc := range []struct {
		name  string
		input time.Time
		want  time.Time
	}{
		{name: "omitted"},
		{name: "past", input: now.Add(-time.Hour)},
		{name: "future", input: future, want: future},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "past" {
				_, err := (&accessTokenComponentImpl{}).Create(ctx, &types.CreateUserTokenRequest{ExpiredAt: tc.input})
				require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
				return
			}
			users := mockdb.NewMockUserStore(t)
			users.EXPECT().FindByUsername(ctx, "alice").Return(database.User{ID: 42}, nil).Once()
			store := mockdb.NewMockAccessTokenStore(t)
			store.EXPECT().Create(ctx, mock.MatchedBy(func(token *database.AccessToken) bool {
				return token.ExpiredAt.Equal(tc.want)
			}), mock.Anything).Return(nil).Once()
			c := &accessTokenComponentImpl{us: users, ts: store, config: &config.Config{}}
			token, err := c.Create(ctx, &types.CreateUserTokenRequest{
				Username: "alice", TokenName: "build", Application: types.AccessTokenAppGit, ExpiredAt: tc.input,
			})
			require.NoError(t, err)
			require.NotEmpty(t, token.Token)
			require.Equal(t, tc.want, token.ExpiredAt)
		})
	}
}

// TestRuntimeGitTokenNameConflict covers a reserved name, a racing creator and the quota.
func TestRuntimeGitTokenNameConflict(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		active bool
		retry  error
	}{
		{name: "disabled name"},
		{name: "expired name", active: true},
		{name: "concurrent caller", retry: errorx.ErrAccessTokenNameExists},
		{name: "cap reached", retry: errorx.ErrAccessTokenLimitReached},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reserved := database.AccessToken{
				ID: 17, Name: "dataflow", Token: "retained-secret", IsActive: tc.active,
				ExpiredAt: time.Now().Add(-time.Hour),
			}
			users := mockdb.NewMockUserStore(t)
			users.EXPECT().FindByUsername(ctx, "alice").Return(database.User{ID: 42}, nil).Times(3)
			store := mockdb.NewMockAccessTokenStore(t)
			personal := mockdb.NewMockPersonalAccessTokenStore(t)
			quotas := mockdb.NewMockAccountAccessTokenQuotaStore(t)
			if tc.active {
				store.EXPECT().FindByUser(ctx, "alice", "git").Return([]database.AccessToken{reserved}, nil).Once()
				quotas.EXPECT().FindByTokenID(ctx, reserved.ID).Return(nil, nil).Once()
			} else {
				store.EXPECT().FindByUser(ctx, "alice", "git").Return(nil, nil).Once()
			}
			store.EXPECT().Create(ctx, mock.MatchedBy(func(token *database.AccessToken) bool {
				return token.Name == "dataflow"
			}), mock.Anything).Return(errorx.ErrAccessTokenNameExists).Once()
			personal.EXPECT().ListPersonal(ctx, int64(42)).Return([]database.AccessToken{reserved}, nil).Once()
			var generated string
			store.EXPECT().Create(ctx, mock.MatchedBy(func(token *database.AccessToken) bool {
				return token.Name == "dataflow-2" && token.IsActive && token.ExpiredAt.IsZero()
			}), mock.Anything).Run(func(_ context.Context, token *database.AccessToken, _ []database.AccountAccessTokenQuota) {
				generated = token.Token
			}).Return(tc.retry).Once()
			switch {
			case errors.Is(tc.retry, errorx.ErrAccessTokenNameExists):
				personal.EXPECT().ListPersonal(ctx, int64(42)).Return([]database.AccessToken{
					{Name: "dataflow-2", Token: "winner-secret", IsActive: true}, reserved,
				}, nil).Once()
			case errors.Is(tc.retry, errorx.ErrAccessTokenLimitReached):
				personal.EXPECT().ListPersonal(ctx, int64(42)).Return([]database.AccessToken{reserved}, nil).Once()
			}
			cfg := &config.Config{}
			cfg.User.PersonalAccessTokenLimit = 10
			c := &accessTokenComponentImpl{us: users, ts: store, personal: personal, tokenQuotaStore: quotas, config: cfg}
			token, err := c.GetOrCreateFirstAvaiToken(ctx, "alice", "git", "dataflow")
			switch {
			case errors.Is(tc.retry, errorx.ErrAccessTokenNameExists):
				require.NoError(t, err)
				require.Equal(t, "winner-secret", token)
			case errors.Is(tc.retry, errorx.ErrAccessTokenLimitReached):
				require.ErrorIs(t, err, tc.retry)
				require.Empty(t, token)
			default:
				require.NoError(t, err)
				require.NotEmpty(t, generated)
				require.Equal(t, generated, token)
			}
		})
	}
}
