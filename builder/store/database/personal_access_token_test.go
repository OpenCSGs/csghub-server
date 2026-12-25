package database

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/extra/bundebug"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/cryptox"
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

	require.NoError(t, store.RotatePersonal(ctx, 1, first.ID, types.PersonalTokenRotation{Value: "replacement-secret"}))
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
	expiry := time.Now().UTC().Add(24 * time.Hour)
	for _, tc := range []struct {
		name string
		edit types.PersonalAccessTokenEdit
		set  string
	}{
		{"rename only", types.PersonalAccessTokenEdit{Name: &name}, "name = 'renamed'"},
		{"clear expiry only", types.PersonalAccessTokenEdit{ExpirationProvided: true}, "expired_at = NULL"},
		{"set expiry only", types.PersonalAccessTokenEdit{ExpirationProvided: true, ExpiredAt: &expiry}, "expired_at = '" + expiry.Format(time.DateOnly) + "[^']*'"},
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
			if tc.edit.ExpirationProvided {
				mock.ExpectQuery("SELECT .*expired_at.* FROM .*access_tokens.*user_id = 42.*id = 17.*FOR UPDATE$").
					WillReturnRows(sqlmock.NewRows([]string{"expired_at"}).AddRow(nil))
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
			mock.ExpectExec("UPDATE \"access_tokens\" AS \"access_token\" SET updated_at = CURRENT_TIMESTAMP, expired_at = .*token = .*WHERE .*user_id = 42.*id = 17").
				WillReturnResult(sqlmock.NewResult(0, 1))
			revoke := mock.ExpectExec("UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, token_type = '', updated_at = CURRENT_TIMESTAMP WHERE .*user_id = 42.*is_active = TRUE AND name = 'original' AND id <> 17")
			if name == "revoke duplicate" {
				revoke.WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			} else {
				revoke.WillReturnError(fmt.Errorf("update failed"))
				mock.ExpectRollback()
			}
			token, err := store.RefreshActivePersonalByName(context.Background(), 42, "original", types.PersonalTokenRotation{Value: "new-secret"})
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

func TestCredentialKeySetRotationAndLookupHashes(t *testing.T) {
	v1Key := []byte("opencsg-credential-dev-key-00001")
	v2Key := []byte("22222222222222222222222222222222")

	// Simulate an existing production row encrypted with the legacy v1 single-key cipher.
	legacyCipher, err := cryptox.NewCipher(cryptox.Config{
		MasterKey:  v1Key,
		Salt:       []byte(CredentialStorageSalt),
		InfoPrefix: CredentialStorageInfoPrefix,
	})
	require.NoError(t, err)
	legacyCiphertext, err := legacyCipher.EncryptString("pat-legacy-secret", "access-token/git", "42", "")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(legacyCiphertext, "v1:"))
	legacyLookupHash := ComputeCredentialLookupDigest(DeriveCredentialLookupKey(v1Key), "pat-legacy-secret")

	rotatedRing, err := (config.CredentialConfig{
		MasterKeyID:     "v2",
		MasterKeyBase64: base64.StdEncoding.EncodeToString(v2Key),
		PreviousMasterKeys: map[string]string{
			"v1": base64.StdEncoding.EncodeToString(v1Key),
		},
	}).MasterKeyRing()
	require.NoError(t, err)
	defer rotatedRing.Zero()

	keySet, err := buildCredentialKeySet(rotatedRing)
	require.NoError(t, err)

	// Decrypt legacy v1 ciphertext under the rotated keyring.
	plain, err := keySet.decrypt(legacyCiphertext, "access-token/git", "42", "")
	require.NoError(t, err)
	require.Equal(t, "pat-legacy-secret", plain)

	// New writes use v2:<activeID>: envelope.
	newCiphertext, err := keySet.encrypt("pat-new-secret", "access-token/git", "42", "")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(newCiphertext, "v2:v2:"))
	plain, err = keySet.decrypt(newCiphertext, "access-token/git", "42", "")
	require.NoError(t, err)
	require.Equal(t, "pat-new-secret", plain)

	// Lookup hashes return active v2 digest first, then previous v1 digest matching legacy rows.
	digests := keySet.lookupHashes("pat-legacy-secret")
	require.Len(t, digests, 2)
	require.Equal(t, ComputeCredentialLookupDigest(DeriveCredentialLookupKey(v2Key), "pat-legacy-secret"), digests[0])
	require.Equal(t, legacyLookupHash, digests[1])
}

func TestCredentialLookupPredicate(t *testing.T) {
	sqlSingle, argsSingle := credentialLookupPredicate("", []string{"h1"})
	require.Equal(t, "token_lookup_hash = ?", sqlSingle)
	require.Equal(t, []any{"h1"}, argsSingle)

	sqlMulti, argsMulti := credentialLookupPredicate("t.", []string{"h2", "h1"})
	require.Equal(t, "t.token_lookup_hash IN (?)", sqlMulti)
	require.Len(t, argsMulti, 1)
}

func TestCredentialAuthQueriesNeverLogOrTracePlaintextToken(t *testing.T) {
	ctx := context.Background()

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prevTP := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		_ = tp.Shutdown(context.Background())
	})

	db, err := NewDB(ctx, DBConfig{
		Dialect:          DialectSQLite,
		DSN:              "file:" + uuid.NewString() + "?mode=memory&cache=shared",
		DisableAuditHook: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	var debugBuf bytes.Buffer
	db.BunDB.AddQueryHook(bundebug.NewQueryHook(
		bundebug.WithEnabled(true),
		bundebug.WithVerbose(true),
		bundebug.WithWriter(&debugBuf),
	))

	for _, model := range []any{(*AccessToken)(nil), (*User)(nil), (*UserRole)(nil), (*Namespace)(nil)} {
		_, err = db.Core.NewCreateTable().Model(model).Exec(ctx)
		require.NoError(t, err)
	}

	user := &User{Username: "trace-owner", UUID: "trace-owner-uuid", Email: "trace@example.com"}
	_, err = db.Core.NewInsert().Model(user).Exec(ctx)
	require.NoError(t, err)

	const secretToken = "sk-plaintext-bearer-never-log-987654321"
	tokenStore := NewAccessTokenStoreWithDB(db)
	userStore := NewUserStoreWithDB(db)

	created := &AccessToken{
		Name:        "trace-git-token",
		Token:       secretToken,
		UserID:      user.ID,
		Application: types.AccessTokenAppGit,
		IsActive:    true,
		ExpiredAt:   time.Now().Add(time.Hour),
	}
	require.NoError(t, tokenStore.Create(ctx, created, nil))

	// Verify Create did not leak plaintext into debug logs or OTel spans, then reset to focus on auth lookups.
	require.NotContains(t, debugBuf.String(), secretToken)
	for _, sp := range exporter.GetSpans() {
		require.NotContains(t, sp.Name, secretToken)
		for _, attr := range sp.Attributes {
			require.NotContains(t, attr.Value.String(), secretToken)
		}
	}
	debugBuf.Reset()
	exporter.Reset()

	gotToken, err := tokenStore.FindByToken(ctx, secretToken, string(types.AccessTokenAppGit))
	require.NoError(t, err)
	require.Equal(t, secretToken, gotToken.Token)

	gotUser, err := userStore.FindByGitAccessToken(ctx, secretToken)
	require.NoError(t, err)
	require.Equal(t, user.ID, gotUser.ID)

	debugOutput := debugBuf.String()
	require.Contains(t, debugOutput, "token_lookup_hash")
	require.NotContains(t, debugOutput, secretToken)
	require.NotContains(t, debugOutput, "credential_version = 0")

	spans := exporter.GetSpans()
	require.NotEmpty(t, spans)
	foundLookupSpan := false
	for _, sp := range spans {
		require.NotContains(t, sp.Name, secretToken)
		for _, attr := range sp.Attributes {
			val := attr.Value.String()
			require.NotContains(t, val, secretToken, "OTel span attribute %s must not contain plaintext token", attr.Key)
			if strings.Contains(val, "token_lookup_hash") {
				foundLookupSpan = true
				require.NotContains(t, val, created.TokenLookupHash, "OTel db.statement must remain unformatted without literal values")
			}
		}
	}
	require.True(t, foundLookupSpan, "expected OTel query span for token_lookup_hash lookup")
}
