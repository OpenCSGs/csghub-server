package database

import (
	"context"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// TestPersonalAccessTokenLifecycle checks persistence and auth lookups for two retained
// tokens while exercising an old rotation row and a different owner.
func TestPersonalAccessTokenLifecycle(t *testing.T) {
	ctx := context.Background()
	db, err := NewDB(ctx, DBConfig{Dialect: DialectSQLite, DSN: "file:personal-token-lifecycle?mode=memory&cache=shared", DisableAuditHook: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, model := range []any{(*AccessToken)(nil), (*User)(nil), (*Namespace)(nil)} {
		_, err = db.Core.NewCreateTable().Model(model).Exec(ctx)
		require.NoError(t, err)
	}
	store := &accessTokenStoreImpl{db: db}
	seed := func(owner int64, name, secret string, active bool) *AccessToken {
		token := &AccessToken{UserID: owner, Name: name, Token: secret, Application: types.AccessTokenAppGit, IsActive: active}
		require.NoError(t, token.encryptCredentials())
		_, err := db.Core.NewInsert().Model(token).Exec(ctx)
		require.NoError(t, err)
		if !active {
			_, err = db.Core.NewUpdate().Model(token).Set("is_active = FALSE").WherePK().Exec(ctx)
			require.NoError(t, err)
		}
		return token
	}
	first := seed(1, "build", "first-secret", true)
	other := seed(1, "import", "other-secret", true)
	legacyRotation := seed(1, "build", "previously-revoked", false)
	foreign := seed(2, "build", "other-owner-secret", true)

	list, err := store.ListPersonal(ctx, 1)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.ErrorIs(t, store.SetPersonalActive(ctx, 1, legacyRotation.ID, true), errorx.ErrNotFound)
	require.ErrorIs(t, store.DeletePersonal(ctx, 1, foreign.ID), errorx.ErrNotFound)

	require.NoError(t, store.SetPersonalActive(ctx, 1, first.ID, false))
	_, err = store.FindByToken(ctx, first.Token, "git")
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	list, err = store.ListPersonal(ctx, 1)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.NoError(t, store.SetPersonalActive(ctx, 1, first.ID, true))
	_, err = store.FindByToken(ctx, first.Token, "git")
	require.NoError(t, err)

	require.NoError(t, store.RotatePersonal(ctx, 1, first.ID, "replacement-secret"))
	_, err = store.FindByToken(ctx, first.Token, "git")
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	current, err := store.FindByToken(ctx, "replacement-secret", "git")
	require.NoError(t, err)
	require.Equal(t, first.ID, current.ID)
	require.Equal(t, first.Name, current.Name)
	require.NotEqual(t, current.Token, current.EncryptedToken)

	require.NoError(t, store.DeletePersonal(ctx, 1, first.ID))
	_, err = store.FindByToken(ctx, "replacement-secret", "git")
	require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
	_, err = store.FindByToken(ctx, other.Token, "git")
	require.NoError(t, err)
	list, err = store.ListPersonal(ctx, 1)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, other.ID, list[0].ID)
}

// TestPersonalAccessTokenCreationLimit verifies the owner lock, count and
// the circumstances under which an insert can execute.
func TestPersonalAccessTokenCreationLimit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		count     int
		duplicate bool
		want      error
	}{
		{name: "at limit", count: 10, want: errorx.ErrAccessTokenLimitReached},
		{name: "after delete", count: 9},
		{name: "duplicate", count: 9, duplicate: true, want: errorx.ErrAccessTokenNameExists},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := mockPersonalAccessTokenDB(t)
			const owner = 42
			const scope = "user_id = 42 AND app = 'git' AND COALESCE(ns_uuid, '') = '' AND (is_active = TRUE OR token_type = 'personal')"
			limit := uint(10)
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT .* FROM \"users\".*id = 42.*FOR UPDATE$").
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(owner))
			count := fmt.Sprintf("SELECT count(*) FROM (SELECT 1 FROM \"access_tokens\" AS \"access_token\" WHERE (%s) AND \"access_token\".\"deleted_at\" IS NULL LIMIT 10) AS limited_tokens", scope)
			mock.ExpectQuery(regexp.QuoteMeta(count) + "$").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(tc.count))
			if tc.count < int(limit) {
				mock.ExpectQuery("SELECT EXISTS .*" + regexp.QuoteMeta(scope) + ".*name = 'automation'").
					WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(tc.duplicate))
			}
			if tc.want == nil {
				mock.ExpectQuery("INSERT INTO \"access_tokens\"").
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			err := store.Create(context.Background(), &AccessToken{
				Name: "automation", Token: "new-secret", UserID: owner, Application: types.AccessTokenAppGit,
				CreationLimit: &limit, IsActive: true,
			}, nil)
			require.ErrorIs(t, err, tc.want)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// TestPersonalAccessTokenEditSQL verifies that edits leave omitted fields untouched.
func TestPersonalAccessTokenEditSQL(t *testing.T) {
	name := "renamed"
	expiry := time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		edit types.PersonalAccessTokenEdit
		set  string
	}{
		{"rename only", types.PersonalAccessTokenEdit{Name: &name}, "name = 'renamed'"},
		{"clear expiry only", types.PersonalAccessTokenEdit{ExpirationProvided: true}, "expired_at = NULL"},
		{"set expiry only", types.PersonalAccessTokenEdit{ExpirationProvided: true, ExpiredAt: &expiry}, "expired_at = '2028-01-01[^']*'"},
		{"rename and clear expiry", types.PersonalAccessTokenEdit{Name: &name, ExpirationProvided: true}, "name = 'renamed', expired_at = NULL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := mockPersonalAccessTokenDB(t)
			mock.ExpectBegin()
			if tc.edit.Name != nil {
				mock.ExpectQuery("SELECT .* FROM \"users\".*id = 42.*FOR UPDATE$").
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(42))
				mock.ExpectQuery("SELECT EXISTS .*id != 17 AND name = 'renamed'").
					WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
			}
			mock.ExpectExec("UPDATE \"access_tokens\" AS \"access_token\" SET updated_at = CURRENT_TIMESTAMP, " + tc.set + " WHERE .*user_id = 42.*id = 17").
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			require.NoError(t, store.EditPersonal(context.Background(), 42, 17, tc.edit))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// mockPersonalAccessTokenDB creates a Postgres query mock without a database server.
func mockPersonalAccessTokenDB(t *testing.T) (*accessTokenStoreImpl, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	bunDB := bun.NewDB(sqlDB, pgdialect.New())
	t.Cleanup(func() { _ = bunDB.Close() })
	return &accessTokenStoreImpl{db: &DB{Operator: Operator{Core: bunDB}}}, mock
}

// TestLegacyPersonalAccessTokenRefresh verifies that rotation and duplicate
// revocation either commit together or roll back together.
func TestLegacyPersonalAccessTokenRefresh(t *testing.T) {
	for _, name := range []string{"revoke duplicate", "rollback on revocation failure"} {
		t.Run(name, func(t *testing.T) {
			store, mock := mockPersonalAccessTokenDB(t)
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT .* FROM \"users\".*id = 42.*FOR UPDATE$").
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(42))
			mock.ExpectQuery("SELECT .* FROM \"access_tokens\".*user_id = 42.*is_active = TRUE AND name = 'original'.*ORDER BY \"id\" DESC LIMIT 1 FOR UPDATE$").
				WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "name", "app", "is_active"}).
					AddRow(17, 42, "original", "git", true))
			mock.ExpectExec("UPDATE \"access_tokens\" AS \"access_token\" SET updated_at = CURRENT_TIMESTAMP, token = .*WHERE .*user_id = 42.*id = 17").
				WillReturnResult(sqlmock.NewResult(0, 1))
			revoke := mock.ExpectExec("UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, token_type = '', updated_at = CURRENT_TIMESTAMP WHERE .*user_id = 42.*is_active = TRUE AND name = 'original' AND id <> 17")
			if name == "revoke duplicate" {
				revoke.WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			} else {
				revoke.WillReturnError(fmt.Errorf("update failed"))
				mock.ExpectRollback()
			}
			token, err := store.RefreshActivePersonalByName(context.Background(), 42, "original", "new-secret", time.Time{})
			if name == "revoke duplicate" {
				require.NoError(t, err)
				require.EqualValues(t, 17, token.ID)
				require.Equal(t, "new-secret", token.Token)
			} else {
				require.ErrorContains(t, err, "update failed")
				require.Nil(t, token)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
