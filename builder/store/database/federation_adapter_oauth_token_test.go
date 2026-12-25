package database_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// TestFederationOAuthPersistedStatusValues preserves the values stored by all editions.
func TestFederationOAuthPersistedStatusValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status types.OAuthAuthorizationStatus
		value  int
	}{
		{types.OAuthAuthorizationStatusValid, 1},
		{types.OAuthAuthorizationStatusInvalid, 2},
		{types.OAuthAuthorizationStatusActivelyRevoked, 3},
		{types.OAuthAuthorizationStatusPassivelyRevoked, 4},
	} {
		require.Equal(t, tc.value, int(tc.status))
	}
}

func TestFederationAdapterOAuthTokenStore_UpsertAndUpdateStatus(t *testing.T) {
	t.Parallel()
	db, sql := newMockStoreDB(t)

	ctx := context.Background()
	store := database.NewFederationAdapterOAuthTokenStoreWithDB(db)

	token := &database.FederationAdapterOAuthToken{
		UserUUID:             "user-1",
		SiteID:               "site-1",
		AccessToken:          "access-token",
		RefreshToken:         "refresh-token",
		TokenType:            "Bearer",
		Sub:                  "sub-1",
		Name:                 "User One",
		PreferredUsername:    "user-one",
		Picture:              "https://example.com/u1.png",
		Scope:                "openid profile",
		Status:               int(types.OAuthAuthorizationStatusValid),
		AccessTokenExpiresAt: time.Now().Add(1 * time.Hour),
	}

	expectOAuthUpsert(sql, 1, 1)
	err := store.Upsert(ctx, token)
	require.NoError(t, err)

	expectOAuthRead(sql, token)
	stored, err := store.GetByUserAndSite(ctx, "user-1", "site-1")
	require.NoError(t, err)
	require.Equal(t, int(types.OAuthAuthorizationStatusValid), stored.Status)
	require.Equal(t, "sub-1", stored.Sub)
	require.Equal(t, "User One", stored.Name)
	require.Equal(t, "user-one", stored.PreferredUsername)
	require.Equal(t, "https://example.com/u1.png", stored.Picture)

	sql.ExpectExec(`UPDATE "federation_adapter_oauth_tokens".*SET status = 3, version = version \+ 1, updated_at = .* WHERE \(user_uuid = 'user-1'\) AND \(site_id = 'site-1'\)$`).WillReturnResult(sqlmock.NewResult(0, 1))
	err = store.UpdateStatusByUserAndSite(ctx, "user-1", "site-1", int(types.OAuthAuthorizationStatusActivelyRevoked))
	require.NoError(t, err)

	updatedToken := *token
	updatedToken.Status, updatedToken.Version = int(types.OAuthAuthorizationStatusActivelyRevoked), token.Version+1
	expectOAuthRead(sql, &updatedToken)
	updated, err := store.GetByUserAndSite(ctx, "user-1", "site-1")
	require.NoError(t, err)
	require.Equal(t, int(types.OAuthAuthorizationStatusActivelyRevoked), updated.Status)
	require.Equal(t, stored.Version+1, updated.Version)
}

func TestFederationAdapterOAuthTokenStore_ListByUser_ReturnsAllRecords(t *testing.T) {
	t.Parallel()
	db, sql := newMockStoreDB(t)

	ctx := context.Background()
	store := database.NewFederationAdapterOAuthTokenStoreWithDB(db)

	tokens := []*database.FederationAdapterOAuthToken{
		{
			UserUUID:             "user-1",
			SiteID:               "site-1",
			AccessToken:          "access-token-1",
			RefreshToken:         "refresh-token-1",
			TokenType:            "Bearer",
			Sub:                  "sub-1",
			Name:                 "User One",
			PreferredUsername:    "user-one",
			Picture:              "https://example.com/u1.png",
			Scope:                "openid profile",
			Status:               int(types.OAuthAuthorizationStatusValid),
			AccessTokenExpiresAt: time.Now().Add(1 * time.Hour),
		},
		{
			UserUUID:             "user-1",
			SiteID:               "site-2",
			AccessToken:          "access-token-2",
			RefreshToken:         "refresh-token-2",
			TokenType:            "Bearer",
			Sub:                  "sub-2",
			Name:                 "User Two",
			PreferredUsername:    "user-two",
			Picture:              "https://example.com/u2.png",
			Scope:                "openid",
			Status:               int(types.OAuthAuthorizationStatusValid),
			AccessTokenExpiresAt: time.Now().Add(1 * time.Hour),
		},
	}

	for i, token := range tokens {
		expectOAuthUpsert(sql, int64(i+1), 1)
		err := store.Upsert(ctx, token)
		require.NoError(t, err)
	}

	sql.ExpectQuery(`SELECT .* FROM "federation_adapter_oauth_tokens".* WHERE \(user_uuid = 'user-1'\)$`).WillReturnRows(sqlmock.NewRows([]string{"id", "version", "sub"}).AddRow(1, 1, "sub-1").AddRow(2, 1, "sub-2"))
	result, err := store.ListByUser(ctx, "user-1")
	require.NoError(t, err)
	require.Len(t, result, 2)
	require.Equal(t, "sub-1", result[0].Sub)
	require.Equal(t, "sub-2", result[1].Sub)
}

// expectOAuthUpsert verifies version advancement and the identity returned from an authorization replacement.
func expectOAuthUpsert(sql sqlmock.Sqlmock, id, version int64) {
	sql.ExpectQuery(`INSERT INTO "federation_adapter_oauth_tokens".*\("version", "id",.*ON CONFLICT \(user_uuid, site_id\) DO UPDATE SET version = "federation_adapter_o_auth_token".version \+ 1,.* RETURNING id, version$`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "version"}).AddRow(id, version))
}

// expectOAuthRead supplies a database row including the persisted authorization version.
func expectOAuthRead(sql sqlmock.Sqlmock, token *database.FederationAdapterOAuthToken) {
	where := fmt.Sprintf("WHERE (user_uuid = '%s') AND (site_id = '%s')", token.UserUUID, token.SiteID)
	sql.ExpectQuery(`SELECT "federation_adapter_o_auth_token"\."version",.* FROM "federation_adapter_oauth_tokens".*` + regexp.QuoteMeta(where) + `$`).
		WillReturnRows(sqlmock.NewRows([]string{"version", "id", "user_uuid", "site_id", "access_token", "refresh_token", "token_type", "sub", "name", "preferred_username", "picture", "scope", "status", "access_token_expires_at"}).
			AddRow(token.Version, token.ID, token.UserUUID, token.SiteID, token.AccessToken, token.RefreshToken, token.TokenType, token.Sub, token.Name, token.PreferredUsername, token.Picture, token.Scope, token.Status, token.AccessTokenExpiresAt))
}

// oauthVersionPredicate requires every immutable row selector and the expected authorization version.
func oauthVersionPredicate(token *database.FederationAdapterOAuthToken) string {
	return regexp.QuoteMeta(fmt.Sprintf("WHERE (id = %d) AND (user_uuid = '%s') AND (site_id = '%s') AND (version = %d)", token.ID, token.UserUUID, token.SiteID, token.Version)) + `$`
}

// TestFederationOAuthVersionFencesStaleWrites verifies guarded SQL and zero-row handling without a database server.
func TestFederationOAuthVersionFencesStaleWrites(t *testing.T) {
	t.Parallel()
	db, sql := newMockStoreDB(t)
	ctx := context.Background()
	store := database.NewFederationAdapterOAuthTokenStoreWithDB(db)
	grant := &database.FederationAdapterOAuthToken{UserUUID: "version-user", SiteID: "site", AccessToken: "original", TokenType: "Bearer", Status: 1, Sub: "original-user", AccessTokenExpiresAt: time.Now().Add(time.Hour)}
	expectOAuthUpsert(sql, 1, 1)
	require.NoError(t, store.Upsert(ctx, grant))
	require.EqualValues(t, 1, grant.Version)
	old := *grant
	grant.AccessToken, grant.Sub = "new-authorization", "new-user"
	expectOAuthUpsert(sql, 1, 2)
	require.NoError(t, store.Upsert(ctx, grant))
	require.EqualValues(t, 2, grant.Version)
	sql.ExpectExec(`UPDATE .* SET version = version \+ 1,.*access_token = 'original',.*` + oauthVersionPredicate(&old)).WillReturnResult(sqlmock.NewResult(0, 0))
	updated, err := store.UpdateCredentialsIfVersion(ctx, &old)
	require.NoError(t, err)
	require.False(t, updated)
	for _, status := range []int{int(types.OAuthAuthorizationStatusInvalid), int(types.OAuthAuthorizationStatusPassivelyRevoked), int(types.OAuthAuthorizationStatusActivelyRevoked)} {
		sql.ExpectExec(`UPDATE .* SET version = version \+ 1,.*` + regexp.QuoteMeta(fmt.Sprintf("status = %d ", status)) + oauthVersionPredicate(&old)).WillReturnResult(sqlmock.NewResult(0, 0))
		updated, err = store.UpdateStatusIfVersion(ctx, &old, status)
		require.NoError(t, err)
		require.False(t, updated)
	}
	// A recreated authorization may have the same version, but a different row ID.
	sql.ExpectExec(`DELETE FROM .* WHERE \(user_uuid = 'version-user'\) AND \(site_id = 'site'\)$`).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.DeleteByUserAndSite(ctx, grant.UserUUID, grant.SiteID))
	expectOAuthUpsert(sql, 2, 1)
	grant.ID = 0
	require.NoError(t, store.Upsert(ctx, grant))
	require.NotEqual(t, old.ID, grant.ID)
	require.EqualValues(t, 1, grant.Version)
	sql.ExpectExec(`UPDATE .* SET version = version \+ 1,.*` + oauthVersionPredicate(&old)).WillReturnResult(sqlmock.NewResult(0, 0))
	updated, err = store.UpdateCredentialsIfVersion(ctx, &old)
	require.NoError(t, err)
	require.False(t, updated)
}

// TestFederationOAuthVersionedUpdateResults verifies success, stale results and database failures for both guarded writes.
func TestFederationOAuthVersionedUpdateResults(t *testing.T) {
	t.Parallel()
	for _, credentials := range []bool{false, true} {
		for _, outcome := range []string{"updated", "stale", "execution error", "affected rows error"} {
			t.Run(fmt.Sprintf("credentials=%t/%s", credentials, outcome), func(t *testing.T) {
				db, sql := newMockStoreDB(t)
				store := database.NewFederationAdapterOAuthTokenStoreWithDB(db)
				token := &database.FederationAdapterOAuthToken{ID: 42, Version: 7, UserUUID: "user", SiteID: "site", AccessToken: "refreshed", RefreshToken: "rotated", TokenType: "Bearer", Status: 1, AccessTokenExpiresAt: time.Now().Add(time.Hour)}
				fields := `status = 3 `
				if credentials {
					fields = `access_token = 'refreshed', refresh_token = 'rotated', token_type = 'Bearer', access_token_expires_at = .*, status = 1 `
				}
				expect := sql.ExpectExec(`UPDATE "federation_adapter_oauth_tokens".* SET version = version \+ 1, updated_at = .*, ` + fields + oauthVersionPredicate(token))
				switch outcome {
				case "updated":
					expect.WillReturnResult(sqlmock.NewResult(0, 1))
				case "stale":
					expect.WillReturnResult(sqlmock.NewResult(0, 0))
				case "execution error":
					expect.WillReturnError(errors.New("database unavailable"))
				case "affected rows error":
					expect.WillReturnResult(sqlmock.NewErrorResult(errors.New("rows unavailable")))
				}
				var updated bool
				var err error
				if credentials {
					updated, err = store.UpdateCredentialsIfVersion(context.Background(), token)
				} else {
					updated, err = store.UpdateStatusIfVersion(context.Background(), token, 3)
				}
				if outcome == "execution error" || outcome == "affected rows error" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, outcome == "updated", updated)
			})
		}
	}
}
