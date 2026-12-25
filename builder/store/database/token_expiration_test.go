package database

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func credentialRevisionStore(t *testing.T, kind NamespaceType) *accessTokenStoreImpl {
	t.Helper()
	ctx := t.Context()
	db, err := NewDB(ctx, DBConfig{Dialect: DialectSQLite, DSN: ":memory:", DisableAuditHook: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.BunDB.SetMaxOpenConns(1)
	for _, model := range []any{(*AccessToken)(nil), (*User)(nil), (*Namespace)(nil), (*AccountAccessTokenQuota)(nil)} {
		_, err = db.Core.NewCreateTable().Model(model).Exec(ctx)
		require.NoError(t, err)
	}
	_, err = db.Core.NewInsert().Model(&User{ID: 42, Username: "owner", UUID: "owner", AccountStatus: types.AccountStatusActive}).Exec(ctx)
	require.NoError(t, err)
	_, err = db.Core.NewInsert().Model(&Namespace{UserID: 42, Path: "owner", UUID: "ns", NamespaceType: kind}).Exec(ctx)
	require.NoError(t, err)
	return &accessTokenStoreImpl{db: db}
}

func TestCredentialRevisionExpiredMetadata(t *testing.T) {
	ctx := t.Context()
	store := credentialRevisionStore(t, UserNamespace)
	old := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	next := old.Add(2 * time.Hour)
	name := "metadata"
	pat := &AccessToken{UserID: 42, Name: "git", Token: "old-git", Application: types.AccessTokenAppGit, IsActive: true, ExpiredAt: old}
	require.NoError(t, store.Create(ctx, pat, nil))
	edit := types.PersonalAccessTokenEdit{ExpirationProvided: true}
	require.ErrorIs(t, store.EditPersonal(ctx, 42, pat.ID, edit), errorx.ErrReqParamInvalid)
	edit.ExpiredAt = &next
	require.ErrorIs(t, store.EditPersonal(ctx, 42, pat.ID, edit), errorx.ErrReqParamInvalid)
	require.NoError(t, store.EditPersonal(ctx, 42, pat.ID, types.PersonalAccessTokenEdit{Name: &name}))
	check, err := store.GetByID(ctx, pat.ID)
	require.NoError(t, err)
	require.Equal(t, name, check.Name)
	require.True(t, old.Equal(check.ExpiredAt))
	require.NoError(t, store.RotatePersonal(ctx, 42, pat.ID, types.PersonalTokenRotation{Value: "new-git"}))
	_, err = store.FindByToken(ctx, "old-git", "git")
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	check, err = store.FindByToken(ctx, "new-git", "git")
	require.NoError(t, err)
	require.True(t, check.ExpiredAt.IsZero())
	short := next.Add(-time.Minute)
	edit.ExpiredAt = &short
	require.NoError(t, store.EditPersonal(ctx, 42, pat.ID, edit))
	edit.ExpiredAt = nil
	require.NoError(t, store.EditPersonal(ctx, 42, pat.ID, edit))
	check, err = store.GetByID(ctx, pat.ID)
	require.NoError(t, err)
	require.True(t, check.ExpiredAt.IsZero())

	key := &AccessToken{UserID: 42, Name: "api", Token: "old-key", Application: types.AccessTokenAppAIGateway,
		NsUUID: "ns", TokenType: types.AccessTokenTypeOwner, IsActive: true, ExpiredAt: old}
	// Use the ORM's timestamp encoding for optimistic comparisons. SQLite's
	// CURRENT_TIMESTAMP default stores a different text representation.
	key.UpdatedAt = old
	require.NoError(t, store.Create(ctx, key, nil))
	key.ExpiredAt = next
	_, err = store.UpdateTokenAndQuotas(ctx, key, []*AccountAccessTokenQuota{{TokenID: key.ID, APIKey: key.Token}})
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
	count, err := store.db.Core.NewSelect().Model((*AccountAccessTokenQuota)(nil)).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, count)
	check, err = store.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.True(t, old.Equal(check.ExpiredAt))
	check.Name = name
	_, err = store.UpdateTokenAndQuota(ctx, check, nil)
	require.NoError(t, err)
	check, err = store.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.True(t, old.Equal(check.ExpiredAt))
	require.Equal(t, name, check.Name)
	check.ExpiredAt = time.Time{}
	_, err = store.UpdateTokenAndQuota(ctx, check, nil)
	require.NoError(t, err)
	check, err = store.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.True(t, old.Equal(check.ExpiredAt))
	check.ExpiredAt, check.ClearExpiration = time.Time{}, true
	_, err = store.UpdateTokenAndQuota(ctx, check, nil)
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
	check.ExpiredAt, check.Token, check.ClearExpiration = next, "rotated", false
	require.NoError(t, store.UpdateToken(ctx, check))
	_, err = store.FindByToken(ctx, "old-key", string(types.AccessTokenAppAIGateway))
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	check, err = store.FindByToken(ctx, "rotated", string(types.AccessTokenAppAIGateway))
	require.NoError(t, err)
	check.ExpiredAt = short
	_, err = store.UpdateTokenAndQuota(ctx, check, nil)
	require.NoError(t, err)
	check, err = store.GetByID(ctx, key.ID)
	require.NoError(t, err)
	check.ExpiredAt, check.ClearExpiration = time.Time{}, true
	_, err = store.UpdateTokenAndQuota(ctx, check, nil)
	require.NoError(t, err)
	check, err = store.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.True(t, check.ExpiredAt.IsZero())
}

func TestCredentialRevisionDeadlineAfterLock(t *testing.T) {
	for _, app := range []types.AccessTokenApp{types.AccessTokenAppGit, types.AccessTokenAppAIGateway} {
		t.Run(string(app), func(t *testing.T) {
			ctx := t.Context()
			store, db := mockPersonalAccessTokenDB(t)
			// The caller saw a live credential. The row returned after waiting
			// for the lock has already reached its deadline. No update may follow.
			db.ExpectBegin()
			db.ExpectQuery("SELECT .*expired_at.* FROM .*access_tokens.*id = 17.*deleted_at.*FOR UPDATE$").
				WillReturnRows(sqlmock.NewRows([]string{"expired_at"}).AddRow(time.Now().Add(-time.Second)))
			db.ExpectRollback()
			next := time.Now().Add(time.Hour)
			var err error
			if app == types.AccessTokenAppGit {
				err = store.EditPersonal(ctx, 42, 17, types.PersonalAccessTokenEdit{ExpirationProvided: true, ExpiredAt: &next})
			} else {
				key := &AccessToken{ID: 17, Application: app, CredentialKind: "personal-api-key", ExpiredAt: next}
				_, err = store.UpdateTokenAndQuotas(ctx, key, nil)
			}
			require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
			require.NoError(t, db.ExpectationsWereMet())
		})
	}
}

func TestCredentialRevisionBuiltinCreation(t *testing.T) {
	for _, kind := range []NamespaceType{UserNamespace, OrgNamespace} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			store := credentialRevisionStore(t, kind)
			for round := 1; round <= 2; round++ {
				// Both callers have already observed absence before either insert.
				for range 2 {
					_, err := store.FindBuiltinByNsUUID(ctx, "ns", string(types.AccessTokenAppAIGateway))
					require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
				}
				done := make(chan error, 2)
				for _, secret := range []string{"first", "second"} {
					go func() { done <- createRevisionBuiltin(ctx, store, secret) }()
				}
				one, two := <-done, <-done
				if one != nil {
					one, two = two, one
				}
				require.NoError(t, one)
				require.ErrorIs(t, two, errorx.ErrAPIKeyEditConflict)
				count, err := store.db.Core.NewSelect().Model((*AccessToken)(nil)).Count(ctx)
				require.NoError(t, err)
				require.Equal(t, 1, count)
				count, err = store.db.Core.NewSelect().Model((*AccountAccessTokenQuota)(nil)).Count(ctx)
				require.NoError(t, err)
				require.Equal(t, round, count)
				key, err := store.FindBuiltinByNsUUID(ctx, "ns", string(types.AccessTokenAppAIGateway))
				require.NoError(t, err)
				key.Token = "rotated"
				require.NoError(t, store.UpdateToken(ctx, key))
				quotas, err := NewAccountAccessTokenQuotaStoreWithDB(store.db).FindByTokenID(ctx, key.ID)
				require.NoError(t, err)
				require.Len(t, quotas, 1)
				require.Equal(t, "rotated", quotas[0].APIKey)
				require.NoError(t, store.DeleteByID(ctx, key.ID))
			}
		})
	}
}

func createRevisionBuiltin(ctx context.Context, store *accessTokenStoreImpl, secret string) error {
	key := &AccessToken{UserID: 42, Name: "builtin", Token: secret, Application: types.AccessTokenAppAIGateway,
		NsUUID: "ns", TokenType: types.AccessTokenTypeBuiltIn, IsActive: true, ExpiredAt: time.Now().Add(time.Hour)}
	key.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	return store.Create(ctx, key, []AccountAccessTokenQuota{{APIKey: secret, QuotaType: types.AccountingQuotaTypeUnlimited, ValueType: types.AccountingQuotaValueTypeFee}})
}
