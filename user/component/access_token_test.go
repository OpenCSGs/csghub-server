package component

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrebac "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rebac"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestAccessComponent_Create(t *testing.T) {
	t.Run("create duplicate token", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1").Return(database.User{
			Username: "user1",
		}, nil).Once()

		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().Create(mock.Anything, mock.Anything, mock.Anything).
			Return(errorx.ErrAccessTokenNameExists).Once()

		ac := &accessTokenComponentImpl{
			us:     mockUserStore,
			ts:     mockTokenStore,
			config: &config.Config{},
		}
		dbtoken, err := ac.Create(context.Background(), &types.CreateUserTokenRequest{
			Username:    "user1",
			TokenName:   "test_token_name",
			Application: "git",
			Permission:  "",
			ExpiredAt:   time.Now().Add(time.Hour),
		})
		require.ErrorIs(t, err, errorx.ErrAccessTokenNameExists)
		require.Nil(t, dbtoken)
	})

	t.Run("create git token for user", func(t *testing.T) {
		user := database.User{
			ID:       1,
			Username: "user1",
			UUID:     uuid.NewString(),
		}
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1").Return(user, nil).Once()

		mockTokenStore := mockdb.NewMockAccessTokenStore(t)

		token := &database.AccessToken{
			ID:          1,
			UserID:      1,
			Name:        "new_token_name",
			Application: "git",
			Permission:  "",
			ExpiredAt:   time.Now().Add(time.Hour),
		}
		mockTokenStore.EXPECT().Create(mock.Anything, mock.MatchedBy(func(token *database.AccessToken) bool {
			return token.CreationLimit != nil && *token.CreationLimit == 10
		}), mock.Anything).Return(nil).Once()
		cfg := &config.Config{}
		cfg.User.PersonalAccessTokenLimit = 10

		ac := &accessTokenComponentImpl{
			us:     mockUserStore,
			ts:     mockTokenStore,
			config: cfg,
		}
		dbtoken, err := ac.Create(context.Background(), &types.CreateUserTokenRequest{
			Username:    "user1",
			TokenName:   token.Name,
			Application: token.Application,
			Permission:  token.Permission,
			ExpiredAt:   token.ExpiredAt,
		})
		require.NoError(t, err)
		require.NotNil(t, dbtoken)
		require.Equal(t, "new_token_name", dbtoken.Name)
	})

}

// TestAccessTokenMemberBinding rejects CE associations and preserves namespace policy in EE/SaaS.
func TestAccessTokenMemberBinding(t *testing.T) {
	for _, boundUUID := range []string{"", "direct-member"} {
		t.Run("bound="+boundUUID, func(t *testing.T) {
			ctx := context.Background()
			if boundUUID != "" && !(*config.Config)(nil).SupportsOrganizationKeyBinding() {
				// CE rejects direct API callers before touching any dependency.
				for _, cfg := range []*config.Config{nil, {}} {
					c := &accessTokenComponentImpl{config: cfg}
					require.NoError(t, c.validateMemberBinding(""))
					require.ErrorIs(t, c.validateMemberBinding(boundUUID), errorx.ErrReqParamInvalid)
					key, err := c.Create(ctx, &types.CreateUserTokenRequest{
						Application: types.AccessTokenAppAIGateway, NSUUID: "organization", BoundUserUUID: boundUUID,
					})
					require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
					require.Nil(t, key)
				}
				return
			}
			user := database.User{ID: 17, UUID: "creator", Username: "creator"}
			ns := database.Namespace{UUID: "org-namespace", NamespaceType: database.OrgNamespace}
			users := mockdb.NewMockUserStore(t)
			users.EXPECT().FindByUsername(ctx, user.Username, types.UserWithAdminPermissions).Return(user, nil).Once()
			namespaces := mockdb.NewMockNamespaceStore(t)
			namespaces.EXPECT().FindByUUID(ctx, ns.UUID).Return(ns, nil)
			authorizer := mockrebac.NewMockAuthorizer(t)
			authorizer.EXPECT().Check(ctx, rebac.CheckRequest{Subject: rebac.UserSubject(user.UUID), Relation: rebac.NamespaceCanAdmin, Object: rebac.NamespaceObject(ns.UUID), Consistency: rebac.ConsistencyHigher}).Return(rebac.Decision{Allowed: true}, nil).Once()
			store := mockdb.NewMockAccessTokenStore(t)
			store.EXPECT().Create(ctx, mock.MatchedBy(func(key *database.AccessToken) bool {
				return key.BoundUserUUID == boundUUID && key.UserID == user.ID && key.NsUUID == ns.UUID && key.TokenType == types.AccessTokenTypeOwner
			}), mock.Anything).Return(nil).Once()
			c := &accessTokenComponentImpl{us: users, nsStore: namespaces, rebac: authorizer, ts: store, config: &config.Config{}}
			key, err := c.Create(ctx, &types.CreateUserTokenRequest{Username: user.Username, NSUUID: ns.UUID, TokenName: "bound-key", Application: types.AccessTokenAppAIGateway, BoundUserUUID: boundUUID})
			require.NoError(t, err)
			require.Equal(t, boundUUID, key.BoundUserUUID)
		})
	}
}

func TestAccessTokenComponentImpl_Delete(t *testing.T) {
	t.Run("delete token for non-existent user", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().IsExist(mock.Anything, "user1").Return(false, nil).Once()

		ac := &accessTokenComponentImpl{
			us: mockUserStore,
		}

		err := ac.Delete(context.Background(), &types.DeleteUserTokenRequest{
			Username:    "user1",
			TokenName:   "test_token_name",
			Application: "git",
		})

		require.Error(t, err)
		require.Contains(t, err.Error(), "user does not exists")
	})

	t.Run("delete non-existent token", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().IsExist(mock.Anything, "user1").Return(true, nil).Once()

		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().IsExist(mock.Anything, "user1", "test_token_name", "git").
			Return(false, nil).Once()

		ac := &accessTokenComponentImpl{
			us: mockUserStore,
			ts: mockTokenStore,
		}

		err := ac.Delete(context.Background(), &types.DeleteUserTokenRequest{
			Username:    "user1",
			TokenName:   "test_token_name",
			Application: "git",
		})

		require.Error(t, err)
		require.ErrorIs(t, err, errorx.ErrNotFound)
	})

	t.Run("success delete token", func(t *testing.T) {
		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().IsExist(mock.Anything, "user1").Return(true, nil).Once()

		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().IsExist(mock.Anything, "user1", "test_token_name", "git").
			Return(true, nil).Once()
		mockTokenStore.EXPECT().Delete(mock.Anything, "user1", "test_token_name", "git").
			Return(nil).Once()

		ac := &accessTokenComponentImpl{
			us: mockUserStore,
			ts: mockTokenStore,
		}

		err := ac.Delete(context.Background(), &types.DeleteUserTokenRequest{
			Username:    "user1",
			TokenName:   "test_token_name",
			Application: "git",
		})

		require.NoError(t, err)
	})
}

func TestAccessTokenComponentImpl_Check(t *testing.T) {
	t.Run("organization key rejects a frozen creator", func(t *testing.T) {
		store := mockdb.NewMockAccessTokenStore(t)
		store.EXPECT().FindByToken(mock.Anything, "shared", "").Return(&database.AccessToken{
			Application: types.AccessTokenAppAIGateway, NsUUID: "organization",
			User: &database.User{Username: "alice", UUID: "creator", LoginFrozen: true},
		}, nil).Once()
		namespaces := mockdb.NewMockNamespaceStore(t)
		namespaces.EXPECT().FindByUUID(mock.Anything, "organization").Return(database.Namespace{NamespaceType: database.OrgNamespace}, nil).Maybe()
		response, err := (&accessTokenComponentImpl{ts: store, nsStore: namespaces}).Check(context.Background(), &types.CheckAccessTokenReq{Token: "shared"})
		require.ErrorIs(t, err, errorx.ErrInvalidAuthHeader)
		require.Empty(t, response.NSUUID)
		require.Empty(t, response.Username)
		require.Empty(t, response.UserUUID)
	})
	t.Run("token not found", func(t *testing.T) {
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().FindByToken(mock.Anything, "invalid-token", "git").
			Return(nil, errorx.ErrDatabaseNoRows).Once()

		ac := &accessTokenComponentImpl{
			ts: mockTokenStore,
		}

		resp, err := ac.Check(context.Background(), &types.CheckAccessTokenReq{
			Token:       "invalid-token",
			Application: "git",
		})

		require.Error(t, err)
		require.ErrorIs(t, err, errorx.ErrNotFound)
		require.Empty(t, resp.Token)
	})

	t.Run("success check token", func(t *testing.T) {
		mockToken := &database.AccessToken{
			Token:       "valid-token",
			Name:        "test_token_name",
			Application: "git",
			Permission:  "read",
			User:        &database.User{Username: "user1", UUID: "user-uuid"},
			ExpiredAt:   time.Now().Add(time.Hour),
		}

		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().FindByToken(mock.Anything, "valid-token", "git").
			Return(mockToken, nil).Once()

		ac := &accessTokenComponentImpl{
			ts: mockTokenStore,
		}

		resp, err := ac.Check(context.Background(), &types.CheckAccessTokenReq{
			Token:       "valid-token",
			Application: "git",
		})

		require.NoError(t, err)
		require.Equal(t, "valid-token", resp.Token)
		require.Equal(t, "test_token_name", resp.TokenName)
		require.Equal(t, "git", string(resp.Application))
		require.Equal(t, "read", resp.Permission)
		require.Equal(t, "user1", resp.Username)
		require.Equal(t, "user-uuid", resp.UserUUID)
	})
}

func TestListNamespaceAPIKeys(t *testing.T) {
	t.Run("rejects a missing namespace without falling back to personal tokens", func(t *testing.T) {
		result, err := (&accessTokenComponentImpl{}).ListNamespaceAPIKeys(context.Background(), &types.GetAccessTokenRequest{Username: "user", Application: types.AccessTokenAppAIGateway})
		require.Error(t, err)
		require.Nil(t, result)
	})
	t.Run("denied namespace returns no list or limit", func(t *testing.T) {
		ctx := context.Background()
		users := mockdb.NewMockUserStore(t)
		users.EXPECT().FindByUsername(ctx, "user", types.UserWithAdminPermissions).Return(database.User{UUID: "user"}, nil).Once()
		namespaces := mockdb.NewMockNamespaceStore(t)
		namespaces.EXPECT().FindByUUID(ctx, "ns").Return(database.Namespace{UUID: "ns", NamespaceType: database.UserNamespace}, nil).Once()
		auth := mockrebac.NewMockAuthorizer(t)
		auth.EXPECT().Check(ctx, mock.Anything).Return(rebac.Decision{Allowed: false}, nil).Once()
		c := &accessTokenComponentImpl{us: users, nsStore: namespaces, rebac: auth}
		result, err := c.ListNamespaceAPIKeys(ctx, &types.GetAccessTokenRequest{Username: "user", NSUUID: "ns", Application: types.AccessTokenAppAIGateway})
		require.Error(t, err)
		require.Nil(t, result)
	})

}

func TestAccessTokenComponentImpl_GetTokens(t *testing.T) {
	t.Run("namespace binding display is separate from creator", func(t *testing.T) {
		ctx := context.Background()
		creator := database.User{Username: "creator", UUID: "creator-uuid"}
		users := mockdb.NewMockUserStore(t)
		users.EXPECT().FindByUsername(ctx, creator.Username, types.UserWithAdminPermissions).Return(creator, nil).Once()
		namespaces := mockdb.NewMockNamespaceStore(t)
		namespaces.EXPECT().FindByUUID(ctx, "org-ns").Return(database.Namespace{UUID: "org-ns", NamespaceType: database.OrgNamespace}, nil).Once()
		authorizer := mockrebac.NewMockAuthorizer(t)
		authorizer.EXPECT().Check(ctx, mock.Anything).Return(rebac.Decision{Allowed: true}, nil).Once()
		store := mockdb.NewMockAccessTokenStore(t)
		keys := []database.AccessToken{
			{ID: 1, Token: "secret-bound-key", User: &creator, BoundUserUUID: "member-uuid", BoundUser: &database.User{UUID: "member-uuid", NickName: "Member Name", Username: "member"}},
			{ID: 2, TokenType: types.AccessTokenTypeOwner, User: &creator},
			{ID: 3, TokenType: types.AccessTokenTypeBuiltIn, User: &creator},
			{ID: 4, BoundUserUUID: "unavailable-member", User: &creator},
		}
		store.EXPECT().FindBuiltinByNsUUID(ctx, "org-ns", "aigateway").Return(&keys[2], nil).Once()
		store.EXPECT().FindByNsUUID(ctx, "org-ns", "aigateway").Return(keys, nil).Once()
		quotas := mockdb.NewMockAccountAccessTokenQuotaStore(t)
		for _, key := range keys {
			quotas.EXPECT().FindByTokenID(ctx, key.ID).Return(nil, nil).Once()
		}
		c := &accessTokenComponentImpl{us: users, nsStore: namespaces, rebac: authorizer, ts: store, tokenQuotaStore: quotas}
		result, err := c.GetTokens(ctx, &types.GetAccessTokenRequest{Username: creator.Username, NSUUID: "org-ns", Application: types.AccessTokenAppAIGateway})
		require.NoError(t, err)
		require.Len(t, result, 4)
		require.Equal(t, "member-uuid", result[0].BoundUserUUID)
		require.Equal(t, "Member Name", result[0].BoundUserName)
		require.Equal(t, "member", result[0].BoundUserUsername)
		require.Equal(t, creator.Username, result[0].Username)
		require.Equal(t, creator.UUID, result[0].UserUUID)
		require.NotEqual(t, keys[0].Token, result[0].Token)
		for _, item := range result[1:3] {
			require.Empty(t, item.BoundUserUUID)
			require.Empty(t, item.BoundUserName)
			require.Empty(t, item.BoundUserUsername)
		}
		require.Equal(t, "unavailable-member", result[3].BoundUserUUID)
		require.Empty(t, result[3].BoundUserUsername)
	})

	t.Run("no tokens found", func(t *testing.T) {
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().FindByUser(mock.Anything, "user1", "git").
			Return([]database.AccessToken{}, nil).Once()

		ac := &accessTokenComponentImpl{
			ts: mockTokenStore,
		}

		tokens, err := ac.GetTokens(context.Background(), &types.GetAccessTokenRequest{
			Username:    "user1",
			Application: "git",
		})

		require.NoError(t, err)
		require.Empty(t, tokens)
	})

	t.Run("success get tokens", func(t *testing.T) {
		mockTokens := []database.AccessToken{
			{
				ID:          101,
				Token:       "token1",
				Name:        "token_name1",
				Application: "git",
				Permission:  "read",
				User:        &database.User{Username: "user1", UUID: "user-uuid1"},
				ExpiredAt:   time.Now().Add(time.Hour),
			},
			{
				ID:          102,
				Token:       "token2",
				Name:        "token_name2",
				Application: "git",
				Permission:  "write",
				User:        &database.User{Username: "user1", UUID: "user-uuid2"},
				ExpiredAt:   time.Now().Add(time.Hour),
			},
		}

		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().FindByUser(mock.Anything, "user1", "git").
			Return(mockTokens, nil).Once()

		mockTokenQuotaStore := mockdb.NewMockAccountAccessTokenQuotaStore(t)
		mockTokenQuotaStore.EXPECT().FindByTokenID(mock.Anything, int64(101)).
			Return([]database.AccountAccessTokenQuota{}, nil).Once()
		mockTokenQuotaStore.EXPECT().FindByTokenID(mock.Anything, int64(102)).
			Return([]database.AccountAccessTokenQuota{}, nil).Once()

		ac := &accessTokenComponentImpl{
			ts:              mockTokenStore,
			tokenQuotaStore: mockTokenQuotaStore,
		}

		tokens, err := ac.GetTokens(context.Background(), &types.GetAccessTokenRequest{
			Username:    "user1",
			Application: "git",
		})

		require.NoError(t, err)
		require.Len(t, tokens, 2)
		require.Equal(t, "token1", tokens[0].Token)
		require.Equal(t, "token_name1", tokens[0].TokenName)
		require.Equal(t, "read", tokens[0].Permission)
		require.Equal(t, "token2", tokens[1].Token)
		require.Equal(t, "token_name2", tokens[1].TokenName)
		require.Equal(t, "write", tokens[1].Permission)
	})
}

func TestAccessTokenComponentImpl_RefreshToken(t *testing.T) {
	t.Run("token not found", func(t *testing.T) {
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().FindByTokenName(mock.Anything, "user1", "test_token_name", "starship").
			Return(nil, errorx.ErrDatabaseNoRows).Once()

		ac := &accessTokenComponentImpl{
			ts: mockTokenStore,
		}
		req := &types.RefreshTokenReq{
			Username:     "user1",
			TokenName:    "test_token_name",
			App:          "starship",
			NewExpiredAt: time.Now().Add(time.Hour),
		}
		resp, err := ac.RefreshToken(context.Background(), req)
		require.Error(t, err)
		require.ErrorIs(t, err, errorx.ErrNotFound)
		require.Empty(t, resp)
	})

	t.Run("success refresh token", func(t *testing.T) {
		mockToken := &database.AccessToken{
			Token:       "old-token",
			Name:        "test_token_name",
			Application: "starship",
			Permission:  "read",
			User:        &database.User{Username: "user1", UUID: "user-uuid"},
			ExpiredAt:   time.Now(),
		}
		newTokenValue := "new-token"

		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().FindByTokenName(mock.Anything, "user1", "test_token_name", "starship").
			Return(mockToken, nil).Once()

		newToken := new(database.AccessToken)
		*newToken = *mockToken
		newToken.Token = newTokenValue
		newToken.ExpiredAt = time.Now().Add(time.Hour)
		mockTokenStore.EXPECT().Refresh(mock.Anything, mockToken, mock.Anything, newToken.ExpiredAt).
			Return(newToken, nil).Once()

		ac := &accessTokenComponentImpl{
			ts: mockTokenStore,
		}

		req := &types.RefreshTokenReq{
			Username:     "user1",
			TokenName:    "test_token_name",
			App:          "starship",
			NewExpiredAt: newToken.ExpiredAt,
		}

		resp, err := ac.RefreshToken(context.Background(), req)
		require.NoError(t, err)
		require.Equal(t, newTokenValue, resp.Token)
		require.Equal(t, "test_token_name", resp.TokenName)
		require.Equal(t, newToken.ExpiredAt, resp.ExpireAt)
	})
}

func TestAccessTokenComponentImpl_GetOrCreateFirstAvaiToken(t *testing.T) {
	t.Run("get existing token", func(t *testing.T) {
		mockTokens := []database.AccessToken{
			{
				ID:          201,
				Token:       "existing-token",
				Name:        "first_token",
				Application: "git",
				Permission:  "read",
				User:        &database.User{Username: "user1", UUID: "user-uuid"},
				ExpiredAt:   time.Now().Add(time.Hour),
			},
		}

		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().FindByUser(mock.Anything, "user1", "git").
			Return(mockTokens, nil).Once()

		mockQuotaStore := mockdb.NewMockAccountAccessTokenQuotaStore(t)
		mockQuotaStore.EXPECT().FindByTokenID(mock.Anything, int64(201)).
			Return([]database.AccountAccessTokenQuota{}, nil).Once()

		ac := &accessTokenComponentImpl{
			ts:              mockTokenStore,
			tokenQuotaStore: mockQuotaStore,
		}

		token, err := ac.GetOrCreateFirstAvaiToken(context.Background(), "user1", "git", "first_token")
		require.NoError(t, err)
		require.Equal(t, "existing-token", token)
	})
}

// TestAccessTokenComponentImpl_Update checks the expected user query options.
func TestAccessTokenComponentImpl_Update(t *testing.T) {
	t.Run("token not found", func(t *testing.T) {
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(nil, errorx.ErrDatabaseNoRows).Once()

		ac := &accessTokenComponentImpl{
			ts: mockTokenStore,
		}

		resp, err := ac.Update(context.Background(), &types.UpdateAPIKeyRequest{
			ID:          1,
			NSUUID:      "test-ns-uuid",
			CurrentUser: "user1",
		})
		require.Error(t, err)
		require.Nil(t, resp)
	})

	t.Run("nsuuid mismatch", func(t *testing.T) {
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(&database.AccessToken{
				ID:       1,
				NsUUID:   "other-ns-uuid",
				IsActive: true,
			}, nil).Once()

		ac := &accessTokenComponentImpl{
			ts: mockTokenStore,
		}

		resp, err := ac.Update(context.Background(), &types.UpdateAPIKeyRequest{
			ID:          1,
			NSUUID:      "test-ns-uuid",
			CurrentUser: "user1",
		})
		require.Error(t, err)
		require.ErrorIs(t, err, errorx.ErrNotFound)
		require.Nil(t, resp)
	})

	t.Run("token is inactive", func(t *testing.T) {
		nsUUID := "test-ns-uuid"
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(&database.AccessToken{
				ID:          1,
				NsUUID:      nsUUID,
				IsActive:    false,
				Application: types.AccessTokenAppAIGateway,
			}, nil).Once()

		mockNsStore := mockdb.NewMockNamespaceStore(t)
		mockNsStore.EXPECT().FindByUUID(mock.Anything, nsUUID).
			Return(database.Namespace{
				UUID:          nsUUID,
				NamespaceType: database.UserNamespace,
				Path:          "user1",
			}, nil).Once()

		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1", types.UserWithAdminPermissions).
			Return(database.User{Username: "user1", UUID: "user1-uuid"}, nil).Once()

		mockAuthorizer := mockrebac.NewMockAuthorizer(t)
		mockAuthorizer.EXPECT().Check(mock.Anything, rebac.CheckRequest{
			Subject:     rebac.UserSubject("user1-uuid"),
			Relation:    rebac.NamespaceCanAdmin,
			Object:      rebac.NamespaceObject(nsUUID),
			Consistency: rebac.ConsistencyHigher,
		}).Return(rebac.Decision{Allowed: true}, nil).Once()

		ac := &accessTokenComponentImpl{
			ts:      mockTokenStore,
			nsStore: mockNsStore,
			us:      mockUserStore,
			rebac:   mockAuthorizer,
		}

		resp, err := ac.Update(context.Background(), &types.UpdateAPIKeyRequest{
			ID:          1,
			NSUUID:      nsUUID,
			CurrentUser: "user1",
		})
		require.Error(t, err)
		require.ErrorIs(t, err, errorx.ErrAPIKeyEditConflict)
		require.Nil(t, resp)
	})

	t.Run("success update with user namespace", func(t *testing.T) {
		nsUUID := "test-ns-uuid"
		tokenValue := "test-token-value"
		keyName := "updated-key-name"
		expiredAt := time.Now().Add(48 * time.Hour)
		quotaType := types.AccountingQuotaTypeMonthly
		valueType := types.AccountingQuotaValueTypeFee
		quota := float64(200.0)

		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(&database.AccessToken{
				ID:          1,
				Token:       tokenValue,
				NsUUID:      nsUUID,
				IsActive:    true,
				Application: types.AccessTokenAppAIGateway,
				Name:        "old-key-name",
			}, nil).Once()

		mockNsStore := mockdb.NewMockNamespaceStore(t)
		mockNsStore.EXPECT().FindByUUID(mock.Anything, nsUUID).
			Return(database.Namespace{
				UUID:          nsUUID,
				NamespaceType: database.UserNamespace,
				Path:          "user1",
			}, nil).Once()

		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1", types.UserWithAdminPermissions).
			Return(database.User{Username: "user1", UUID: "user1-uuid"}, nil).Once()

		mockAuthorizer := mockrebac.NewMockAuthorizer(t)
		mockAuthorizer.EXPECT().Check(mock.Anything, rebac.CheckRequest{
			Subject:     rebac.UserSubject("user1-uuid"),
			Relation:    rebac.NamespaceCanAdmin,
			Object:      rebac.NamespaceObject(nsUUID),
			Consistency: rebac.ConsistencyHigher,
		}).Return(rebac.Decision{Allowed: true}, nil).Once()

		mockQuotaStore := mockdb.NewMockAccountAccessTokenQuotaStore(t)
		// FindByTokenID is called twice: once inside updateAccessTokenQuotas
		// to reconcile the requested quota with existing rows, and once at the
		// end of Update to build the response.
		mockQuotaStore.EXPECT().FindByTokenID(mock.Anything, mock.AnythingOfType("int64")).
			Return([]database.AccountAccessTokenQuota{
				{
					ID:        1,
					APIKey:    tokenValue,
					QuotaType: quotaType,
					ValueType: valueType,
					Quota:     quota,
				},
			}, nil).Twice()

		mockBillStore := mockdb.NewMockAccountBillStore(t)
		mockBillStore.EXPECT().SumValueByAPIKeyBetween(mock.Anything, mock.AnythingOfType("int64"), mock.Anything, mock.Anything).
			Return(float64(50.0), nil).Maybe()

		mockTokenStore.EXPECT().UpdateTokenAndQuotas(mock.Anything, mock.AnythingOfType("*database.AccessToken"), mock.AnythingOfType("[]*database.AccountAccessTokenQuota")).
			Return(&database.AccessToken{
				ID:          1,
				Token:       tokenValue,
				NsUUID:      nsUUID,
				IsActive:    true,
				Application: types.AccessTokenAppAIGateway,
				Name:        keyName,
				ExpiredAt:   expiredAt,
			}, nil).Once()

		ac := &accessTokenComponentImpl{
			ts:               mockTokenStore,
			nsStore:          mockNsStore,
			us:               mockUserStore,
			rebac:            mockAuthorizer,
			tokenQuotaStore:  mockQuotaStore,
			accountBillStore: mockBillStore,
		}

		resp, err := ac.Update(context.Background(), &types.UpdateAPIKeyRequest{
			ID:          1,
			NSUUID:      nsUUID,
			CurrentUser: "user1",
			KeyName:     &keyName,
			ExpiredAt:   &expiredAt,
			Quotas: []types.UpdateAPIKeyQuotaItem{
				{QuotaType: quotaType, ValueType: valueType, Quota: quota},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.Equal(t, keyName, resp.TokenName)
		require.Len(t, resp.Quotas, 1)
		require.Equal(t, quotaType, resp.Quotas[0].QuotaType)
		require.Equal(t, valueType, resp.Quotas[0].QuotaValueType)
		require.Equal(t, quota, resp.Quotas[0].Quota)
	})

	t.Run("success update with org namespace and admin user", func(t *testing.T) {
		nsUUID := "org-ns-uuid"
		tokenValue := "org-token-value"
		keyName := "updated-org-key"

		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(&database.AccessToken{
				ID:          1,
				Token:       tokenValue,
				NsUUID:      nsUUID,
				IsActive:    true,
				Application: types.AccessTokenAppAIGateway,
				Name:        "old-org-key",
			}, nil).Once()

		mockNsStore := mockdb.NewMockNamespaceStore(t)
		mockNsStore.EXPECT().FindByUUID(mock.Anything, nsUUID).
			Return(database.Namespace{
				UUID:          nsUUID,
				NamespaceType: database.OrgNamespace,
				Path:          "test-org",
			}, nil).Once()

		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUsername(mock.Anything, "admin", types.UserWithAdminPermissions).
			Return(database.User{Username: "admin", UUID: "admin-uuid"}, nil).Once()

		mockAuthorizer := mockrebac.NewMockAuthorizer(t)
		mockAuthorizer.EXPECT().Check(mock.Anything, rebac.CheckRequest{
			Subject:     rebac.UserSubject("admin-uuid"),
			Relation:    rebac.NamespaceCanAdmin,
			Object:      rebac.NamespaceObject(nsUUID),
			Consistency: rebac.ConsistencyHigher,
		}).Return(rebac.Decision{Allowed: true}, nil).Once()

		mockQuotaStore := mockdb.NewMockAccountAccessTokenQuotaStore(t)
		// FindByTokenID is called twice (reconcile + response building).
		mockQuotaStore.EXPECT().FindByTokenID(mock.Anything, mock.AnythingOfType("int64")).
			Return([]database.AccountAccessTokenQuota{}, nil).Twice()

		mockBillStore := mockdb.NewMockAccountBillStore(t)

		mockTokenStore.EXPECT().UpdateTokenAndQuotas(mock.Anything, mock.AnythingOfType("*database.AccessToken"), mock.AnythingOfType("[]*database.AccountAccessTokenQuota")).
			Return(&database.AccessToken{
				ID:          1,
				Token:       tokenValue,
				NsUUID:      nsUUID,
				IsActive:    true,
				Application: types.AccessTokenAppAIGateway,
				Name:        keyName,
			}, nil).Once()

		ac := &accessTokenComponentImpl{
			ts:               mockTokenStore,
			nsStore:          mockNsStore,
			us:               mockUserStore,
			rebac:            mockAuthorizer,
			tokenQuotaStore:  mockQuotaStore,
			accountBillStore: mockBillStore,
		}

		resp, err := ac.Update(context.Background(), &types.UpdateAPIKeyRequest{
			ID:          1,
			NSUUID:      nsUUID,
			CurrentUser: "admin",
			KeyName:     &keyName,
			Quotas: []types.UpdateAPIKeyQuotaItem{
				{QuotaType: types.AccountingQuotaTypeUnlimited, ValueType: types.AccountingQuotaValueTypeFee, Quota: 0},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.Equal(t, keyName, resp.TokenName)
	})
}

// TestAccessTokenComponentImpl_SetActive checks the expected user query options.
func TestAccessTokenComponentImpl_SetActive(t *testing.T) {
	nsUUID := "test-ns-uuid"
	tokenValue := "test-token-value"

	t.Run("token not found", func(t *testing.T) {
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(nil, errorx.ErrDatabaseNoRows).Once()

		ac := &accessTokenComponentImpl{ts: mockTokenStore}

		isActive := false
		resp, err := ac.SetActive(context.Background(), &types.UpdateAPIKeyStatusRequest{
			ID:          1,
			NSUUID:      nsUUID,
			CurrentUser: "user1",
			IsActive:    &isActive,
		})
		require.Error(t, err)
		require.ErrorIs(t, err, errorx.ErrNotFound)
		require.Nil(t, resp)
	})

	t.Run("nsuuid mismatch", func(t *testing.T) {
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(&database.AccessToken{ID: 1, NsUUID: "other-ns-uuid"}, nil).Once()

		ac := &accessTokenComponentImpl{ts: mockTokenStore}

		isActive := false
		resp, err := ac.SetActive(context.Background(), &types.UpdateAPIKeyStatusRequest{
			ID:          1,
			NSUUID:      nsUUID,
			CurrentUser: "user1",
			IsActive:    &isActive,
		})
		require.Error(t, err)
		require.ErrorIs(t, err, errorx.ErrNotFound)
		require.Nil(t, resp)
	})

	t.Run("builtin token cannot be disabled", func(t *testing.T) {
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(&database.AccessToken{
				ID:          1,
				NsUUID:      nsUUID,
				TokenType:   types.AccessTokenTypeBuiltIn,
				Application: types.AccessTokenAppAIGateway,
			}, nil).Once()

		ac := &accessTokenComponentImpl{ts: mockTokenStore}

		isActive := false
		resp, err := ac.SetActive(context.Background(), &types.UpdateAPIKeyStatusRequest{
			ID:          1,
			NSUUID:      nsUUID,
			CurrentUser: "user1",
			IsActive:    &isActive,
		})
		require.Error(t, err)
		require.ErrorIs(t, err, errorx.ErrUnauthorized)
		require.Nil(t, resp)
	})

	t.Run("forbidden namespace permission", func(t *testing.T) {
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(&database.AccessToken{
				ID:          1,
				Token:       tokenValue,
				NsUUID:      nsUUID,
				TokenType:   types.AccessTokenTypeOwner,
				Application: types.AccessTokenAppAIGateway,
			}, nil).Once()

		mockNsStore := mockdb.NewMockNamespaceStore(t)
		mockNsStore.EXPECT().FindByUUID(mock.Anything, nsUUID).
			Return(database.Namespace{UUID: nsUUID, Path: "user1", NamespaceType: database.UserNamespace}, nil).Once()

		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1", types.UserWithAdminPermissions).
			Return(database.User{Username: "user1", UUID: "user1-uuid"}, nil).Once()

		mockAuthorizer := mockrebac.NewMockAuthorizer(t)
		mockAuthorizer.EXPECT().Check(mock.Anything, rebac.CheckRequest{
			Subject:     rebac.UserSubject("user1-uuid"),
			Relation:    rebac.NamespaceCanAdmin,
			Object:      rebac.NamespaceObject(nsUUID),
			Consistency: rebac.ConsistencyHigher,
		}).Return(rebac.Decision{Allowed: false}, nil).Once()

		ac := &accessTokenComponentImpl{
			ts:      mockTokenStore,
			nsStore: mockNsStore,
			us:      mockUserStore,
			rebac:   mockAuthorizer,
		}

		isActive := false
		resp, err := ac.SetActive(context.Background(), &types.UpdateAPIKeyStatusRequest{
			ID:          1,
			NSUUID:      nsUUID,
			CurrentUser: "user1",
			IsActive:    &isActive,
		})
		require.Error(t, err)
		require.ErrorIs(t, err, errorx.ErrForbidden)
		require.Nil(t, resp)
	})

	t.Run("success disable", func(t *testing.T) {
		beforeAt := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
		afterAt := beforeAt.Add(time.Minute)
		stored := &database.AccessToken{
			ID:          1,
			Token:       tokenValue,
			Name:        "test-key",
			Application: types.AccessTokenAppAIGateway,
			NsUUID:      nsUUID,
			TokenType:   types.AccessTokenTypeOwner,
			IsActive:    true,
		}
		stored.UpdatedAt = beforeAt
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(stored, nil).Once()

		mockNsStore := mockdb.NewMockNamespaceStore(t)
		mockNsStore.EXPECT().FindByUUID(mock.Anything, nsUUID).
			Return(database.Namespace{UUID: nsUUID, Path: "user1", NamespaceType: database.UserNamespace}, nil).Once()

		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1", types.UserWithAdminPermissions).
			Return(database.User{Username: "user1", UUID: "user1-uuid", RoleAssignments: superAdminRoleAssignments()}, nil).Once()

		mockTokenStore.EXPECT().SetActiveByID(mock.Anything, int64(1), false).
			Return(database.AccessTokenActiveState{IsActive: false, UpdatedAt: afterAt}, nil).Once()

		authorizer := mockrebac.NewMockAuthorizer(t)
		authorizer.EXPECT().Check(mock.Anything, rebac.CheckRequest{Subject: rebac.UserSubject("user1-uuid"), Relation: rebac.NamespaceCanAdmin, Object: rebac.NamespaceObject(nsUUID), Consistency: rebac.ConsistencyHigher}).Return(rebac.Decision{Allowed: true}, nil).Once()
		ac := &accessTokenComponentImpl{
			rebac:   authorizer,
			ts:      mockTokenStore,
			nsStore: mockNsStore,
			us:      mockUserStore,
		}

		isActive := false
		resp, err := ac.SetActive(context.Background(), &types.UpdateAPIKeyStatusRequest{
			ID:          1,
			NSUUID:      nsUUID,
			CurrentUser: "user1",
			IsActive:    &isActive,
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.False(t, resp.IsActive)
		require.Equal(t, int64(1), resp.ID)
		require.True(t, resp.UpdatedAt.Equal(afterAt))
	})

	t.Run("success enable", func(t *testing.T) {
		beforeAt := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
		afterAt := beforeAt.Add(time.Minute)
		stored := &database.AccessToken{
			ID:          1,
			Token:       tokenValue,
			Name:        "test-key",
			Application: types.AccessTokenAppAIGateway,
			NsUUID:      nsUUID,
			TokenType:   types.AccessTokenTypeOwner,
			IsActive:    false,
		}
		stored.UpdatedAt = beforeAt
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(stored, nil).Once()

		mockNsStore := mockdb.NewMockNamespaceStore(t)
		mockNsStore.EXPECT().FindByUUID(mock.Anything, nsUUID).
			Return(database.Namespace{UUID: nsUUID, Path: "user1", NamespaceType: database.UserNamespace}, nil).Once()

		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1", types.UserWithAdminPermissions).
			Return(database.User{Username: "user1", UUID: "user1-uuid", RoleAssignments: superAdminRoleAssignments()}, nil).Once()

		mockTokenStore.EXPECT().SetActiveByID(mock.Anything, int64(1), true).
			Return(database.AccessTokenActiveState{IsActive: true, UpdatedAt: afterAt}, nil).Once()

		authorizer := mockrebac.NewMockAuthorizer(t)
		authorizer.EXPECT().Check(mock.Anything, rebac.CheckRequest{Subject: rebac.UserSubject("user1-uuid"), Relation: rebac.NamespaceCanAdmin, Object: rebac.NamespaceObject(nsUUID), Consistency: rebac.ConsistencyHigher}).Return(rebac.Decision{Allowed: true}, nil).Once()
		ac := &accessTokenComponentImpl{
			rebac:   authorizer,
			ts:      mockTokenStore,
			nsStore: mockNsStore,
			us:      mockUserStore,
		}

		isActive := true
		resp, err := ac.SetActive(context.Background(), &types.UpdateAPIKeyStatusRequest{
			ID:          1,
			NSUUID:      nsUUID,
			CurrentUser: "user1",
			IsActive:    &isActive,
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.True(t, resp.IsActive)
		require.Equal(t, int64(1), resp.ID)
		require.True(t, resp.UpdatedAt.Equal(afterAt))
	})

	t.Run("repeated same state preserves updated_at", func(t *testing.T) {
		unchangedAt := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
		stored := &database.AccessToken{
			ID:          1,
			Token:       tokenValue,
			Name:        "test-key",
			Application: types.AccessTokenAppAIGateway,
			NsUUID:      nsUUID,
			TokenType:   types.AccessTokenTypeOwner,
			IsActive:    false,
		}
		stored.UpdatedAt = unchangedAt
		mockTokenStore := mockdb.NewMockAccessTokenStore(t)
		mockTokenStore.EXPECT().GetByID(mock.Anything, int64(1)).
			Return(stored, nil).Once()

		mockNsStore := mockdb.NewMockNamespaceStore(t)
		mockNsStore.EXPECT().FindByUUID(mock.Anything, nsUUID).
			Return(database.Namespace{UUID: nsUUID, Path: "user1", NamespaceType: database.UserNamespace}, nil).Once()

		mockUserStore := mockdb.NewMockUserStore(t)
		mockUserStore.EXPECT().FindByUsername(mock.Anything, "user1", types.UserWithAdminPermissions).
			Return(database.User{Username: "user1", UUID: "user1-uuid", RoleAssignments: superAdminRoleAssignments()}, nil).Once()

		mockTokenStore.EXPECT().SetActiveByID(mock.Anything, int64(1), false).
			Return(database.AccessTokenActiveState{IsActive: false, UpdatedAt: unchangedAt}, nil).Once()

		authorizer := mockrebac.NewMockAuthorizer(t)
		authorizer.EXPECT().Check(mock.Anything, rebac.CheckRequest{Subject: rebac.UserSubject("user1-uuid"), Relation: rebac.NamespaceCanAdmin, Object: rebac.NamespaceObject(nsUUID), Consistency: rebac.ConsistencyHigher}).Return(rebac.Decision{Allowed: true}, nil).Once()
		ac := &accessTokenComponentImpl{
			rebac:   authorizer,
			ts:      mockTokenStore,
			nsStore: mockNsStore,
			us:      mockUserStore,
		}

		isActive := false
		resp, err := ac.SetActive(context.Background(), &types.UpdateAPIKeyStatusRequest{
			ID:          1,
			NSUUID:      nsUUID,
			CurrentUser: "user1",
			IsActive:    &isActive,
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.False(t, resp.IsActive)
		require.True(t, resp.UpdatedAt.Equal(unchangedAt))
	})
}

// TestAccessTokenComponentImpl_RevokedKey authorizes idempotent retries against
// the original namespace and prevents editing an already revoked key.
func TestAccessTokenComponentImpl_RevokedKey(t *testing.T) {
	ctx := t.Context()
	const nsUUID = "org-namespace"
	const id int64 = 42
	revokedUpdatedAt := time.Date(2026, 11, 27, 8, 30, 0, 0, time.UTC)
	token := &database.AccessToken{
		ID: id, Application: types.AccessTokenAppAIGateway, NsUUID: nsUUID, DeletedAt: time.Now(),
	}
	token.UpdatedAt = revokedUpdatedAt
	store := mockdb.NewMockAccessTokenStore(t)
	store.EXPECT().GetByID(ctx, id).Return(token, nil).Times(4)
	store.EXPECT().DeleteByID(ctx, id).Return(nil).Twice()
	store.EXPECT().SetActiveByID(ctx, id, false).Return(database.AccessTokenActiveState{IsActive: false}, nil).Once()
	namespaces := mockdb.NewMockNamespaceStore(t)
	namespaces.EXPECT().FindByUUID(ctx, nsUUID).Return(database.Namespace{UUID: nsUUID, NamespaceType: database.OrgNamespace}, nil).Times(4)
	users := mockdb.NewMockUserStore(t)
	users.EXPECT().FindByUsername(ctx, "admin", types.UserWithAdminPermissions).
		Return(database.User{Username: "admin", UUID: "operator-uuid"}, nil).Times(4)
	authorizer := mockrebac.NewMockAuthorizer(t)
	authorizer.EXPECT().Check(ctx, rebac.CheckRequest{
		Subject: rebac.UserSubject("operator-uuid"), Relation: rebac.NamespaceCanAdmin,
		Object: rebac.NamespaceObject(nsUUID), Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil).Times(4)
	component := &accessTokenComponentImpl{ts: store, nsStore: namespaces, us: users, rebac: authorizer}

	deleteReq := &types.DeleteUserTokenRequest{ID: id, NSUUID: nsUUID, Username: "admin"}
	require.NoError(t, component.Delete(ctx, deleteReq))
	require.NoError(t, component.Delete(ctx, deleteReq))
	active := false
	disabled, err := component.SetActive(ctx, &types.UpdateAPIKeyStatusRequest{ID: id, NSUUID: nsUUID, CurrentUser: "admin", IsActive: &active})
	require.NoError(t, err)
	require.False(t, disabled.IsActive)
	require.True(t, disabled.UpdatedAt.Equal(revokedUpdatedAt))
	_, err = component.Update(ctx, &types.UpdateAPIKeyRequest{ID: id, NSUUID: nsUUID, CurrentUser: "admin"})
	require.ErrorIs(t, err, errorx.ErrNotFound)
}

func TestAccessTokenComponentImpl_UpdateAccessTokenQuotas_CreateWhenMissing(t *testing.T) {
	mockQuotaStore := mockdb.NewMockAccountAccessTokenQuotaStore(t)
	mockBillStore := mockdb.NewMockAccountBillStore(t)
	mockQuotaStore.EXPECT().FindByTokenID(mock.Anything, int64(42)).
		Return([]database.AccountAccessTokenQuota{}, nil).Once()
	mockBillStore.EXPECT().SumValueByAPIKeyBetween(mock.Anything, int64(42), mock.Anything, mock.Anything).
		Return(float64(0), nil).Maybe()

	ac := &accessTokenComponentImpl{
		tokenQuotaStore:  mockQuotaStore,
		accountBillStore: mockBillStore,
	}

	token := &database.AccessToken{
		ID:    42,
		Token: "test-api-key",
	}

	result, err := ac.updateAccessTokenQuotas(context.Background(), token, []types.UpdateAPIKeyQuotaItem{
		{QuotaType: types.AccountingQuotaTypeMonthly, ValueType: types.AccountingQuotaValueTypeFee, Quota: 100},
	})
	require.NoError(t, err)
	require.Len(t, result, 1)
	require.Equal(t, int64(0), result[0].ID)
	require.Equal(t, int64(42), result[0].TokenID)
	require.Equal(t, "test-api-key", result[0].APIKey)
}

// TestAccessTokenComponentImpl_UpdateWithMultipleQuotas checks the expected user query options.
func TestAccessTokenComponentImpl_UpdateWithMultipleQuotas(t *testing.T) {
	nsUUID := "org-ns-uuid"
	tokenValue := "org-token-value"
	tokenID := int64(1)

	mockTokenStore := mockdb.NewMockAccessTokenStore(t)
	mockTokenStore.EXPECT().GetByID(mock.Anything, tokenID).
		Return(&database.AccessToken{
			ID:          tokenID,
			Token:       tokenValue,
			NsUUID:      nsUUID,
			IsActive:    true,
			Application: types.AccessTokenAppAIGateway,
		}, nil).Once()

	mockNsStore := mockdb.NewMockNamespaceStore(t)
	mockNsStore.EXPECT().FindByUUID(mock.Anything, nsUUID).
		Return(database.Namespace{Path: "admin", UUID: nsUUID, NamespaceType: database.UserNamespace}, nil).Maybe()

	mockUserStore := mockdb.NewMockUserStore(t)
	mockUserStore.EXPECT().FindByUsername(mock.Anything, "admin", types.UserWithAdminPermissions).
		Return(database.User{Username: "admin", UUID: "admin-uuid"}, nil).Once()

	mockAuthorizer := mockrebac.NewMockAuthorizer(t)
	mockAuthorizer.EXPECT().Check(mock.Anything, mock.MatchedBy(func(r rebac.CheckRequest) bool {
		return r.Relation == rebac.NamespaceCanAdmin
	})).Return(rebac.Decision{Allowed: true}, nil).Once()

	mockQuotaStore := mockdb.NewMockAccountAccessTokenQuotaStore(t)
	// FindByTokenID is called twice: the first call reads the pre-update rows
	// for reconciliation, the second re-reads the rows to build the response.
	mockQuotaStore.EXPECT().FindByTokenID(mock.Anything, tokenID).
		Return([]database.AccountAccessTokenQuota{
			{ID: 10, APIKey: tokenValue, TokenID: tokenID, QuotaType: types.AccountingQuotaTypeMonthly, ValueType: types.AccountingQuotaValueTypeFee, Quota: 50},
		}, nil).Once()
	mockQuotaStore.EXPECT().FindByTokenID(mock.Anything, tokenID).
		Return([]database.AccountAccessTokenQuota{
			{ID: 10, APIKey: tokenValue, TokenID: tokenID, QuotaType: types.AccountingQuotaTypeMonthly, ValueType: types.AccountingQuotaValueTypeFee, Quota: 100},
			{ID: 11, APIKey: tokenValue, TokenID: tokenID, QuotaType: types.AccountingQuotaTotal, ValueType: types.AccountingQuotaValueTypeFee, Quota: 500},
		}, nil).Once()

	mockBillStore := mockdb.NewMockAccountBillStore(t)
	mockBillStore.EXPECT().SumValueByAPIKeyBetween(mock.Anything, mock.AnythingOfType("int64"), mock.Anything, mock.Anything).
		Return(float64(10), nil).Maybe()
	mockBillStore.EXPECT().SumValueByAPIKey(mock.Anything, mock.AnythingOfType("int64")).
		Return(float64(10), nil).Maybe()

	// Expect a single UpdateTokenAndQuotas call with a 2-element quota slice.
	mockTokenStore.EXPECT().UpdateTokenAndQuotas(
		mock.Anything,
		mock.AnythingOfType("*database.AccessToken"),
		mock.MatchedBy(func(qs []*database.AccountAccessTokenQuota) bool { return len(qs) == 2 }),
	).Return(&database.AccessToken{
		ID:          tokenID,
		Token:       tokenValue,
		NsUUID:      nsUUID,
		IsActive:    true,
		Application: types.AccessTokenAppAIGateway,
	}, nil).Once()

	ac := &accessTokenComponentImpl{
		ts:               mockTokenStore,
		nsStore:          mockNsStore,
		us:               mockUserStore,
		rebac:            mockAuthorizer,
		tokenQuotaStore:  mockQuotaStore,
		accountBillStore: mockBillStore,
	}

	quotaTypeMonthly := types.AccountingQuotaTypeMonthly
	valueTypeFee := types.AccountingQuotaValueTypeFee
	quotaMonthly := 100.0
	quotaTypeTotal := types.AccountingQuotaTotal
	quotaTotal := 500.0

	resp, err := ac.Update(context.Background(), &types.UpdateAPIKeyRequest{
		ID:          tokenID,
		NSUUID:      nsUUID,
		CurrentUser: "admin",
		Quotas: []types.UpdateAPIKeyQuotaItem{
			// ID 10 matches the pre-existing monthly/fee row, so this item
			// updates that row in place under the ID-matching semantics.
			{ID: 10, QuotaType: quotaTypeMonthly, ValueType: valueTypeFee, Quota: quotaMonthly},
			{QuotaType: quotaTypeTotal, ValueType: valueTypeFee, Quota: quotaTotal},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Len(t, resp.Quotas, 2)
}

// TestAccessTokenComponentImpl_UpdateAccessTokenQuotas_MatchesByID pins the
// unified quota reconciliation semantics shared by CE and EE: a request item
// matches an existing quota row by ID, so retyping a quota (e.g. monthly/fee
// to daily/fee on the same row) updates that row instead of inserting a
// duplicate that would violate the (token_id, quota_type, value_type) unique
// index at commit time.
func TestAccessTokenComponentImpl_UpdateAccessTokenQuotas_MatchesByID(t *testing.T) {
	mockQuotaStore := mockdb.NewMockAccountAccessTokenQuotaStore(t)
	mockBillStore := mockdb.NewMockAccountBillStore(t)
	mockQuotaStore.EXPECT().FindByTokenID(mock.Anything, int64(42)).
		Return([]database.AccountAccessTokenQuota{
			{ID: 1, APIKey: "test-api-key", TokenID: 42, QuotaType: types.AccountingQuotaTypeMonthly, ValueType: types.AccountingQuotaValueTypeFee, Quota: 100},
		}, nil).Once()
	mockBillStore.EXPECT().SumValueByAPIKeyBetween(mock.Anything, int64(42), mock.Anything, mock.Anything).
		Return(float64(0), nil).Maybe()

	ac := &accessTokenComponentImpl{
		tokenQuotaStore:  mockQuotaStore,
		accountBillStore: mockBillStore,
	}

	token := &database.AccessToken{
		ID:    42,
		Token: "test-api-key",
	}

	result, err := ac.updateAccessTokenQuotas(context.Background(), token, []types.UpdateAPIKeyQuotaItem{
		{ID: 1, QuotaType: types.AccountingQuotaTypeDaily, ValueType: types.AccountingQuotaValueTypeFee, Quota: 50},
	})
	require.NoError(t, err)
	require.Len(t, result, 1)
	require.Equal(t, int64(1), result[0].ID, "must reuse the existing row matched by ID")
	require.Equal(t, types.AccountingQuotaTypeDaily, result[0].QuotaType)
	require.Equal(t, types.AccountingQuotaValueTypeFee, result[0].ValueType)
	require.Equal(t, float64(50), result[0].Quota)
}

// TestAccessTokenComponentImpl_UpdateAccessTokenQuotas_ZeroIDCreatesNewRow
// ensures a request item without an ID (ID 0) is treated as an insertion and
// never silently matches an existing row.
func TestAccessTokenComponentImpl_UpdateAccessTokenQuotas_ZeroIDCreatesNewRow(t *testing.T) {
	mockQuotaStore := mockdb.NewMockAccountAccessTokenQuotaStore(t)
	mockBillStore := mockdb.NewMockAccountBillStore(t)
	mockQuotaStore.EXPECT().FindByTokenID(mock.Anything, int64(42)).
		Return([]database.AccountAccessTokenQuota{
			{ID: 1, APIKey: "test-api-key", TokenID: 42, QuotaType: types.AccountingQuotaTypeMonthly, ValueType: types.AccountingQuotaValueTypeFee, Quota: 100},
		}, nil).Once()
	mockBillStore.EXPECT().SumValueByAPIKey(mock.Anything, int64(42)).
		Return(float64(0), nil).Maybe()

	ac := &accessTokenComponentImpl{
		tokenQuotaStore:  mockQuotaStore,
		accountBillStore: mockBillStore,
	}

	token := &database.AccessToken{
		ID:    42,
		Token: "test-api-key",
	}

	result, err := ac.updateAccessTokenQuotas(context.Background(), token, []types.UpdateAPIKeyQuotaItem{
		{ID: 0, QuotaType: types.AccountingQuotaTotal, ValueType: types.AccountingQuotaValueTypeFee, Quota: 500},
	})
	require.NoError(t, err)
	require.Len(t, result, 1)
	require.Equal(t, int64(0), result[0].ID, "zero ID must insert a new row, not reuse an existing one")
	require.Equal(t, int64(42), result[0].TokenID)
	require.Equal(t, types.AccountingQuotaTotal, result[0].QuotaType)
}

// TestAccessTokenComponent_BuiltinDisplay verifies namespace authorization,
// read-only missing/error handling, and masking without mutating the stored key.
func TestAccessTokenComponent_BuiltinDisplay(t *testing.T) {
	cases := []struct {
		name      string
		nsType    database.NamespaceType
		allowed   bool
		lookupErr error
	}{
		{"personal", database.UserNamespace, true, nil},
		{"organization", database.OrgNamespace, true, nil},
		{"missing", database.UserNamespace, true, errorx.ErrDatabaseNoRows},
		{"lookup failure", database.UserNamespace, true, context.DeadlineExceeded},
		{"forbidden", database.OrgNamespace, false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tokens := mockdb.NewMockAccessTokenStore(t)
			namespaces := mockdb.NewMockNamespaceStore(t)
			users := mockdb.NewMockUserStore(t)
			authorizer := mockrebac.NewMockAuthorizer(t)
			namespaces.EXPECT().FindByUUID(ctx, "namespace-uuid").Return(database.Namespace{UUID: "namespace-uuid", NamespaceType: tc.nsType}, nil).Once()
			users.EXPECT().FindByUsername(ctx, "alice", types.UserWithAdminPermissions).Return(database.User{Username: "alice", UUID: "user-uuid"}, nil).Once()
			authorizer.EXPECT().Check(ctx, rebac.CheckRequest{Subject: rebac.UserSubject("user-uuid"), Relation: rebac.NamespaceCanAdmin, Object: rebac.NamespaceObject("namespace-uuid"), Consistency: rebac.ConsistencyHigher}).Return(rebac.Decision{Allowed: tc.allowed}, nil).Once()
			original := &database.AccessToken{ID: 42, Token: "original-gateway-key", Name: "builtin", Application: types.AccessTokenAppAIGateway, NsUUID: "namespace-uuid", TokenType: types.AccessTokenTypeBuiltIn, IsActive: true}
			if tc.allowed {
				tokens.EXPECT().FindBuiltinByNsUUID(ctx, "namespace-uuid", "aigateway").Return(original, tc.lookupErr).Once()
			}
			c := &accessTokenComponentImpl{ts: tokens, nsStore: namespaces, us: users, rebac: authorizer}
			resp, err := c.GetBuiltinAPIKeyDisplay(ctx, &types.GetAccessTokenRequest{Username: "alice", OpUUID: "user-uuid", NSUUID: "namespace-uuid"})
			switch {
			case !tc.allowed:
				require.Error(t, err)
				require.Nil(t, resp)
			case errors.Is(tc.lookupErr, errorx.ErrDatabaseNoRows):
				require.NoError(t, err)
				require.Nil(t, resp)
			case tc.lookupErr != nil:
				require.ErrorIs(t, err, tc.lookupErr)
				require.Nil(t, resp)
			default:
				require.NoError(t, err)
				require.Equal(t, &types.CheckAccessTokenResp{ID: 42, Token: "or********ey", TokenName: "builtin", Application: types.AccessTokenAppAIGateway, NSUUID: "namespace-uuid", TokenType: string(types.AccessTokenTypeBuiltIn), IsActive: true}, resp)
			}
			require.Equal(t, "original-gateway-key", original.Token)
			tokens.AssertNotCalled(t, "Create", mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

// TestAccessTokenComponent_BuiltinRawCreation preserves automatic creation and
// the plaintext response on the original runtime resolver.
func TestAccessTokenComponent_BuiltinRawCreation(t *testing.T) {
	ctx := context.Background()
	tokens := mockdb.NewMockAccessTokenStore(t)
	namespaces := mockdb.NewMockNamespaceStore(t)
	users := mockdb.NewMockUserStore(t)
	authorizer := mockrebac.NewMockAuthorizer(t)
	namespaces.EXPECT().FindByUUID(ctx, "namespace-uuid").Return(database.Namespace{UUID: "namespace-uuid", NamespaceType: database.UserNamespace}, nil).Once()
	users.EXPECT().FindByUsername(ctx, "alice", types.UserWithAdminPermissions).Return(database.User{ID: 1, Username: "alice", UUID: "user-uuid"}, nil).Once()
	authorizer.EXPECT().Check(ctx, mock.Anything).Return(rebac.Decision{Allowed: true}, nil).Once()
	tokens.EXPECT().FindBuiltinByNsUUID(ctx, "namespace-uuid", "aigateway").Return(nil, errorx.ErrDatabaseNoRows).Once()
	var created string
	tokens.EXPECT().Create(ctx, mock.Anything, mock.Anything).Run(func(_ context.Context, token *database.AccessToken, quotas []database.AccountAccessTokenQuota) {
		created = token.Token
		require.Len(t, quotas, 1)
		require.Equal(t, created, quotas[0].APIKey)
	}).Return(nil).Once()
	c := &accessTokenComponentImpl{ts: tokens, nsStore: namespaces, us: users, rebac: authorizer}
	resp, err := c.GetOrCreateBuiltinAPIKey(ctx, &types.GetAccessTokenRequest{Username: "alice", OpUUID: "user-uuid", NSUUID: "namespace-uuid"})
	require.NoError(t, err)
	require.NotEmpty(t, created)
	require.Equal(t, created, resp.Token)
	require.NotContains(t, resp.Token, "*")
}

// TestAccessTokenComponentImpl_GetOrCreateFirstUsableTokenInNs pins the
// credential-resolution contract through the real component: the returned
// value is the RAW secret, never the masked display form GetTokens
// produces for namespace-scoped list queries (review finding on
// 5f8dcee22: the provider used to route through GetTokens and hand the
// egress gateway a masked string, failing downstream authentication).
func TestAccessTokenComponentImpl_GetOrCreateFirstUsableTokenInNs(t *testing.T) {
	ctx := context.Background()
	req := &types.GetAccessTokenRequest{
		Username:    "leida",
		NSUUID:      "leida-ns",
		Application: types.AccessTokenAppAIGateway,
	}

	t.Run("returns the raw secret, not the masked display form", func(t *testing.T) {
		raw := "gk_real_secret_value"
		store := mockdb.NewMockAccessTokenStore(t)
		// FindByNsUUID decrypts at the store layer; the component must not
		// mask on the resolution path.
		store.EXPECT().FindByNsUUID(ctx, "leida-ns", string(types.AccessTokenAppAIGateway)).
			Return([]database.AccessToken{{
				ID: 1, Token: raw, IsActive: true,
				ExpiredAt: time.Now().Add(time.Hour),
			}}, nil).Once()
		c := &accessTokenComponentImpl{ts: store}

		got, err := c.GetOrCreateFirstUsableTokenInNs(ctx, req, "agent-sandbox-access-token")
		require.NoError(t, err)
		require.Equal(t, raw, got)

		// Contrast with the list API on the same data: GetTokens masks
		// whenever NSUUID is set, and the two paths must stay different.
		users := mockdb.NewMockUserStore(t)
		users.EXPECT().FindByUsername(ctx, "leida", types.UserWithAdminPermissions).Return(database.User{Username: "leida"}, nil).Once()
		namespaces := mockdb.NewMockNamespaceStore(t)
		namespaces.EXPECT().FindByUUID(ctx, "leida-ns").Return(database.Namespace{UUID: "leida-ns", NamespaceType: database.UserNamespace}, nil).Once()
		authorizer := mockrebac.NewMockAuthorizer(t)
		authorizer.EXPECT().Check(ctx, mock.Anything).Return(rebac.Decision{Allowed: true}, nil).Once()
		store.EXPECT().FindBuiltinByNsUUID(ctx, "leida-ns", "aigateway").Return(&database.AccessToken{}, nil).Once()
		store.EXPECT().FindByNsUUID(ctx, "leida-ns", "aigateway").
			Return([]database.AccessToken{{ID: 1, Token: raw, IsActive: true}}, nil).Once()
		quotas := mockdb.NewMockAccountAccessTokenQuotaStore(t)
		quotas.EXPECT().FindByTokenID(ctx, int64(1)).Return(nil, nil).Once()
		listed, err := (&accessTokenComponentImpl{
			us: users, nsStore: namespaces, rebac: authorizer, ts: store, tokenQuotaStore: quotas,
		}).GetTokens(ctx, req)
		require.NoError(t, err)
		require.Len(t, listed, 1)
		require.NotEqual(t, raw, listed[0].Token)
	})

	t.Run("skips expired and disabled, picks the older valid key", func(t *testing.T) {
		store := mockdb.NewMockAccessTokenStore(t)
		store.EXPECT().FindByNsUUID(ctx, "leida-ns", "aigateway").
			Return([]database.AccessToken{
				{ID: 3, Token: "newest-expired", IsActive: true, ExpiredAt: time.Now().Add(-time.Hour)},
				{ID: 2, Token: "disabled", IsActive: false},
				{ID: 1, Token: "older-valid", IsActive: true, ExpiredAt: time.Now().Add(time.Hour)},
				// Zero ExpiredAt means no expiry and must stay selectable.
				{ID: 4, Token: "never-expires", IsActive: true},
			}, nil).Once()
		c := &accessTokenComponentImpl{ts: store}

		got, err := c.GetOrCreateFirstUsableTokenInNs(ctx, req, "agent-sandbox-access-token")
		require.NoError(t, err)
		require.Equal(t, "older-valid", got)
	})

	t.Run("requires the namespace scope", func(t *testing.T) {
		c := &accessTokenComponentImpl{}
		_, err := c.GetOrCreateFirstUsableTokenInNs(ctx, &types.GetAccessTokenRequest{Username: "leida"}, "x")
		require.ErrorContains(t, err, "namespace UUID is required")
	})

	t.Run("mints the dedicated token when no usable key exists", func(t *testing.T) {
		users := mockdb.NewMockUserStore(t)
		users.EXPECT().FindByUsername(ctx, "leida", types.UserWithAdminPermissions).Return(database.User{Username: "leida"}, nil).Once()
		namespaces := mockdb.NewMockNamespaceStore(t)
		namespaces.EXPECT().FindByUUID(ctx, "leida-ns").Return(database.Namespace{UUID: "leida-ns", NamespaceType: database.UserNamespace}, nil).Maybe()
		authorizer := mockrebac.NewMockAuthorizer(t)
		authorizer.EXPECT().Check(ctx, mock.Anything).Return(rebac.Decision{Allowed: true}, nil).Once()
		store := mockdb.NewMockAccessTokenStore(t)
		// Resolution query: nothing usable.
		store.EXPECT().FindByNsUUID(ctx, "leida-ns", "aigateway").
			Return([]database.AccessToken{{ID: 9, Token: "only-expired", IsActive: true, ExpiredAt: time.Now().Add(-time.Hour)}}, nil).Once()
		// Create path: name free, then persisted.
		store.EXPECT().IsExistByUUID(ctx, "leida-ns", "agent-sandbox-access-token", "aigateway").Return(false, nil).Once()
		store.EXPECT().Create(ctx, mock.Anything, mock.Anything).RunAndReturn(
			func(ctx context.Context, token *database.AccessToken, quotas []database.AccountAccessTokenQuota) error {
				token.Token = "minted-raw-token"
				return nil
			}).Once()
		// setAccessTokenCreationLimit resolves the namespace again for the quota check.
		quotas := mockdb.NewMockAccountAccessTokenQuotaStore(t)
		_ = quotas
		c := &accessTokenComponentImpl{
			us: users, nsStore: namespaces, rebac: authorizer, ts: store, config: &config.Config{},
		}

		got, err := c.GetOrCreateFirstUsableTokenInNs(ctx, req, "agent-sandbox-access-token")
		require.NoError(t, err)
		require.Equal(t, "minted-raw-token", got)
	})
}

// TestGetOrCreateFirstUsableTokenInNs_RefreshesStaleReservedToken covers the
// review finding on 290e5d895: when the only record carrying the fallback
// name is expired (or disabled), Create's duplicate check (IsExistByUUID
// matches stale records too) used to reject every retry. The resolver now
// revives that record in place — fresh secret, cleared expiry, active —
// and a later resolution must find the SAME record usable and return the
// SAME secret, proving stable reuse rather than per-request minting.
func TestGetOrCreateFirstUsableTokenInNs_RefreshesStaleReservedToken(t *testing.T) {
	ctx := context.Background()
	req := &types.GetAccessTokenRequest{
		Username:    "leida",
		NSUUID:      "leida-ns",
		Application: types.AccessTokenAppAIGateway,
	}

	t.Run("only an expired same-name record exists", func(t *testing.T) {
		store := mockdb.NewMockAccessTokenStore(t)
		stale := &database.AccessToken{
			ID: 9, Name: "agent-sandbox-access-token", Token: "old-expired-value",
			IsActive: true, ExpiredAt: time.Now().Add(-time.Hour),
			Application: types.AccessTokenAppAIGateway, NsUUID: "leida-ns",
		}
		store.EXPECT().FindByNsUUID(ctx, "leida-ns", "aigateway").
			Return([]database.AccessToken{*stale}, nil).Once()
		var persisted database.AccessToken
		store.EXPECT().UpdateToken(ctx, mock.Anything).RunAndReturn(
			func(ctx context.Context, token *database.AccessToken) error {
				persisted = *token
				return nil
			}).Once()
		c := &accessTokenComponentImpl{ts: store}

		got, err := c.GetOrCreateFirstUsableTokenInNs(ctx, req, "agent-sandbox-access-token")
		require.NoError(t, err)
		require.NotEqual(t, "old-expired-value", got)
		require.NotEmpty(t, got)
		require.True(t, strings.HasPrefix(got, "gk_"), "replacement must be a real gk_ credential, got %q", got)
		// The record is revived in place: same identity, usable again.
		require.Equal(t, int64(9), persisted.ID)
		require.True(t, persisted.IsActive)
		require.True(t, persisted.ExpiredAt.IsZero())

		// Second resolution: the same record is now usable and the value
		// is stable — no per-request minting.
		store.EXPECT().FindByNsUUID(ctx, "leida-ns", "aigateway").
			Return([]database.AccessToken{persisted}, nil).Once()
		again, err := c.GetOrCreateFirstUsableTokenInNs(ctx, req, "agent-sandbox-access-token")
		require.NoError(t, err)
		require.Equal(t, got, again)
	})

	t.Run("disabled same-name record is revived too", func(t *testing.T) {
		store := mockdb.NewMockAccessTokenStore(t)
		store.EXPECT().FindByNsUUID(ctx, "leida-ns", "aigateway").
			Return([]database.AccessToken{{
				ID: 9, Name: "agent-sandbox-access-token", Token: "disabled-value",
				IsActive: false, Application: types.AccessTokenAppAIGateway,
			}}, nil).Once()
		store.EXPECT().UpdateToken(ctx, mock.Anything).Return(nil).Once()
		c := &accessTokenComponentImpl{ts: store}

		got, err := c.GetOrCreateFirstUsableTokenInNs(ctx, req, "agent-sandbox-access-token")
		require.NoError(t, err)
		require.NotEqual(t, "disabled-value", got)
	})

	t.Run("a stale foreign-name record never blocks the create fallback", func(t *testing.T) {
		// A stale record with a DIFFERENT name must not be refreshed; the
		// normal mint path runs instead.
		users := mockdb.NewMockUserStore(t)
		users.EXPECT().FindByUsername(ctx, "leida", types.UserWithAdminPermissions).Return(database.User{Username: "leida"}, nil).Once()
		namespaces := mockdb.NewMockNamespaceStore(t)
		namespaces.EXPECT().FindByUUID(ctx, "leida-ns").Return(database.Namespace{UUID: "leida-ns", NamespaceType: database.UserNamespace}, nil).Maybe()
		authorizer := mockrebac.NewMockAuthorizer(t)
		authorizer.EXPECT().Check(ctx, mock.Anything).Return(rebac.Decision{Allowed: true}, nil).Once()
		store := mockdb.NewMockAccessTokenStore(t)
		store.EXPECT().FindByNsUUID(ctx, "leida-ns", "aigateway").
			Return([]database.AccessToken{{
				ID: 3, Name: "some-other-name", Token: "other-expired",
				IsActive: true, ExpiredAt: time.Now().Add(-time.Hour),
			}}, nil).Once()
		store.EXPECT().IsExistByUUID(ctx, "leida-ns", "agent-sandbox-access-token", "aigateway").Return(false, nil).Once()
		store.EXPECT().Create(ctx, mock.Anything, mock.Anything).RunAndReturn(
			func(ctx context.Context, token *database.AccessToken, quotas []database.AccountAccessTokenQuota) error {
				token.Token = "minted-raw-token"
				return nil
			}).Once()
		c := &accessTokenComponentImpl{
			us: users, nsStore: namespaces, rebac: authorizer, ts: store, config: &config.Config{},
		}

		got, err := c.GetOrCreateFirstUsableTokenInNs(ctx, req, "agent-sandbox-access-token")
		require.NoError(t, err)
		require.Equal(t, "minted-raw-token", got)
	})
}
