package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func expectCredentialRetirement(mockSQL sqlmock.Sqlmock) {
	mockSQL.ExpectQuery("UPDATE .*users.*tokens_valid_after = GREATEST.*RETURNING tokens_valid_after").
		WillReturnRows(sqlmock.NewRows([]string{"tokens_valid_after"}).AddRow(time.Unix(100, 0)))
	mockSQL.ExpectExec("UPDATE .*access_tokens.*is_active = FALSE.*deleted_at = CURRENT_TIMESTAMP.*user_id.*namespaces.*namespace_type = 'user'").
		WillReturnResult(sqlmock.NewResult(0, 3))
	mockSQL.ExpectQuery("UPDATE .*oauth_sessions.*status = 'revoked'.*RETURNING id").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("sess-1"))
	mockSQL.ExpectExec("UPDATE .*oauth_refresh_tokens.*status = 'revoked'.*session_id IN").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mockSQL.ExpectExec("INSERT INTO audit_logs.*jsonb_build_object.*bound_user_uuid.*namespace_type = 'organization'").
		WillReturnResult(sqlmock.NewResult(0, 2))
	mockSQL.ExpectExec("INSERT INTO .*audit_logs.*user_credentials.*affected_organization_keys").
		WillReturnResult(sqlmock.NewResult(0, 1))
}

func TestRevokeUserTokens(t *testing.T) {
	db, mockSQL := testutil.NewMockBunDB(t)
	store := database.NewUserStoreWithDB(&database.DB{Operator: database.Operator{Core: db}, BunDB: db})
	req := types.UserTokenRevocationRequest{UserUUID: "owner", OperatorUUID: "security-admin"}
	mockSQL.ExpectBegin()
	mockSQL.ExpectQuery("SELECT.*uuid = 'owner'.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "uuid"}).AddRow(7, "owner"))
	expectCredentialRetirement(mockSQL)
	mockSQL.ExpectCommit()
	result, err := store.RevokeUserTokens(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, "owner", result.UserUUID)
	require.EqualValues(t, 3, result.Revoked)
	require.EqualValues(t, 2, result.OrganizationKeys)
	require.EqualValues(t, 100, result.ValidAfter.Unix())
	require.Equal(t, []string{"sess-1"}, result.RevokedOAuthSessionIDs)

	failed := errors.New("audit unavailable")
	mockSQL.ExpectBegin()
	mockSQL.ExpectQuery("SELECT.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "uuid"}).AddRow(7, "owner"))
	mockSQL.ExpectQuery("UPDATE .*users.*RETURNING tokens_valid_after").
		WillReturnRows(sqlmock.NewRows([]string{"tokens_valid_after"}).AddRow(time.Unix(101, 0)))
	mockSQL.ExpectExec("UPDATE .*access_tokens").WillReturnResult(sqlmock.NewResult(0, 0))
	mockSQL.ExpectQuery("UPDATE .*oauth_sessions.*RETURNING id").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mockSQL.ExpectExec("INSERT INTO audit_logs").WillReturnError(failed)
	mockSQL.ExpectRollback()
	result, err = store.RevokeUserTokens(context.Background(), req)
	require.ErrorIs(t, err, failed)
	require.Nil(t, result)
}

func TestCheckAgentTokenIdentityReturnsCurrentUsername(t *testing.T) {
	db, mockSQL := testutil.NewMockBunDB(t)
	store := database.NewUserStoreWithDB(&database.DB{Operator: database.Operator{Core: db}, BunDB: db})
	checker, ok := store.(interface {
		CheckAgentTokenIdentity(context.Context, string, int64) (string, error)
	})
	require.True(t, ok, "UserStore must expose CheckAgentTokenIdentity")
	for _, tc := range []struct {
		name     string
		status   string
		frozen   bool
		issuedAt int64
		username string
		want     string
		wantErr  error
	}{
		{name: "active returns current username", status: "active", issuedAt: 101, username: "new-alice", want: "new-alice"},
		{name: "cutoff rejects", status: "active", issuedAt: 100, username: "alice", wantErr: errorx.ErrInvalidJWT},
		{name: "frozen rejects", status: "active", frozen: true, issuedAt: 101, username: "alice", wantErr: errorx.ErrInvalidJWT},
		{name: "banned rejects", status: "banned", issuedAt: 101, username: "alice", wantErr: errorx.ErrInvalidJWT},
		{name: "blank username rejects", status: "active", issuedAt: 101, username: " ", wantErr: errorx.ErrInvalidJWT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockSQL.ExpectQuery("SELECT username, account_status, login_frozen, tokens_valid_after FROM .*uuid = 'owner'.*deleted_at.*IS NULL").
				WillReturnRows(sqlmock.NewRows([]string{"username", "account_status", "login_frozen", "tokens_valid_after"}).
					AddRow(tc.username, tc.status, tc.frozen, time.Unix(100, 900000000)))
			got, err := checker.CheckAgentTokenIdentity(context.Background(), "owner", tc.issuedAt)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.Empty(t, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestCheckTokenIdentityCutoff(t *testing.T) {
	db, mockSQL := testutil.NewMockBunDB(t)
	store := database.NewUserStoreWithDB(&database.DB{Operator: database.Operator{Core: db}, BunDB: db})
	for _, tc := range []struct {
		status   string
		frozen   bool
		issuedAt int64
		want     error
	}{
		{"active", false, 0, errorx.ErrInvalidJWT}, {"active", false, 100, errorx.ErrInvalidJWT},
		{"active", false, 101, nil}, {"active", true, 101, errorx.ErrInvalidJWT}, {"banned", false, 101, errorx.ErrInvalidJWT},
	} {
		mockSQL.ExpectQuery("SELECT account_status, login_frozen, tokens_valid_after FROM .*uuid = 'owner'.*deleted_at.*IS NULL").
			WillReturnRows(sqlmock.NewRows([]string{"account_status", "login_frozen", "tokens_valid_after"}).
				AddRow(tc.status, tc.frozen, time.Unix(100, 900000000)))
		require.ErrorIs(t, store.CheckTokenIdentity(context.Background(), "owner", tc.issuedAt), tc.want)
	}
}
