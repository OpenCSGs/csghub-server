package database

import (
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func credentialRevocationDB(t *testing.T) *DB {
	t.Helper()
	db := newUserRoleRelationTestDB(t)
	ctx := t.Context()
	for _, model := range []any{(*AccessToken)(nil), (*AuditLog)(nil), (*OAuthSession)(nil), (*OAuthRefreshToken)(nil)} {
		_, err := db.Core.NewCreateTable().Model(model).Exec(ctx)
		require.NoError(t, err)
	}
	for _, stmt := range []string{
		"ALTER TABLE users ADD COLUMN tokens_valid_after TIMESTAMP",
		`INSERT INTO namespaces (path, uuid, user_id, namespace_type, mirrored) VALUES
         ('owner', 'owner-ns', 1, 'user', false), ('other', 'other-ns', 2, 'user', false), ('org', 'org-ns', 2, 'organization', false)`,
		`INSERT INTO access_tokens (id, name, user_id, git_id, app, ns_uuid, token, token_type, bound_user_uuid, is_active) VALUES
         (1, 'git', 1, 0, 'git', NULL, 'private-1', '', NULL, true),
         (2, 'disabled', 1, 0, 'starship', NULL, 'private-2', '', NULL, false),
         (3, 'builtin', 2, 0, 'aigateway', 'owner-ns', 'private-3', 'builtin', NULL, true),
         (4, 'builtin', 1, 0, 'aigateway', 'other-ns', 'private-4', 'builtin', NULL, true),
         (5, 'builtin', 1, 0, 'aigateway', 'org-ns', 'private-5', 'builtin', NULL, true),
         (6, 'bound', 2, 0, 'aigateway', 'org-ns', 'private-6', 'owner', 'role-uuid-one', true)`,
		`INSERT INTO oauth_sessions (id, user_uuid, client_id, scopes, status, last_used_at, expires_at, created_at, updated_at) VALUES
         ('oauth-sess-1', 'role-uuid-one', 'cli-1', '*', 'active', CURRENT_TIMESTAMP, '2099-01-01 00:00:00', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
         ('oauth-sess-2', 'role-uuid-two', 'cli-1', '*', 'active', CURRENT_TIMESTAMP, '2099-01-01 00:00:00', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
		`INSERT INTO oauth_refresh_tokens (id, token_hash, session_id, status, expires_at, created_at) VALUES
         (1, 'hash-1', 'oauth-sess-1', 'active', '2099-01-01 00:00:00', CURRENT_TIMESTAMP),
         (2, 'hash-2', 'oauth-sess-2', 'active', '2099-01-01 00:00:00', CURRENT_TIMESTAMP)`,
	} {
		_, err := db.Core.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}
	return db
}

func TestRevokeUserTokensOwnershipAndAudit(t *testing.T) {
	db := credentialRevocationDB(t)
	ctx := t.Context()
	s := NewUserStoreWithDB(db)
	req := types.UserTokenRevocationRequest{UserUUID: "role-uuid-one", OperatorUUID: "role-uuid-two"}
	result, err := s.RevokeUserTokens(ctx, req)
	require.NoError(t, err)
	require.EqualValues(t, 3, result.Revoked)
	require.EqualValues(t, 2, result.OrganizationKeys)
	require.Equal(t, []string{"oauth-sess-1"}, result.RevokedOAuthSessionIDs)
	var oauthSessStatus, oauthTokenStatus, otherSessStatus string
	require.NoError(t, db.Core.NewRaw("SELECT status FROM oauth_sessions WHERE id = 'oauth-sess-1'").Scan(ctx, &oauthSessStatus))
	require.NoError(t, db.Core.NewRaw("SELECT status FROM oauth_refresh_tokens WHERE session_id = 'oauth-sess-1'").Scan(ctx, &oauthTokenStatus))
	require.NoError(t, db.Core.NewRaw("SELECT status FROM oauth_sessions WHERE id = 'oauth-sess-2'").Scan(ctx, &otherSessStatus))
	require.Equal(t, types.OAuthSessionStatusRevoked, oauthSessStatus)
	require.Equal(t, types.OAuthRefreshTokenStatusRevoked, oauthTokenStatus)
	require.Equal(t, types.OAuthSessionStatusActive, otherSessStatus)
	require.ErrorIs(t, s.CheckTokenIdentity(ctx, req.UserUUID, result.ValidAfter.Unix()), errorx.ErrInvalidJWT)
	var active, retired []int64
	require.NoError(t, db.Core.NewRaw("SELECT id FROM access_tokens WHERE is_active AND deleted_at IS NULL ORDER BY id").Scan(ctx, &active))
	require.NoError(t, db.Core.NewRaw("SELECT id FROM access_tokens WHERE NOT is_active AND deleted_at IS NOT NULL ORDER BY id").Scan(ctx, &retired))
	require.Equal(t, []int64{4, 5, 6}, active)
	require.Equal(t, []int64{1, 2, 3}, retired)

	var events []string
	require.NoError(t, db.Core.NewRaw(`SELECT "after" FROM audit_logs WHERE operator_id = ? ORDER BY resource_id`, req.OperatorUUID).Scan(ctx, &events))
	require.Len(t, events, 3)
	require.JSONEq(t, `{"event":"revoke","user_uuid":"role-uuid-one","namespace_uuid":"org-ns","kind":"builtin","creator":1,"bound":0}`, events[0])
	require.JSONEq(t, `{"event":"revoke","user_uuid":"role-uuid-one","namespace_uuid":"org-ns","kind":"owner","creator":0,"bound":1}`, events[1])
	require.Contains(t, events[2], `"revoked_personal_tokens":3`)
	require.NotContains(t, events[2], "private-")
	repeated, err := s.RevokeUserTokens(ctx, req)
	require.NoError(t, err)
	require.Zero(t, repeated.Revoked)
	require.False(t, repeated.ValidAfter.Before(result.ValidAfter))
}

func TestRevokeUserTokensSummaryFailureRollsBack(t *testing.T) {
	db := credentialRevocationDB(t)
	ctx := t.Context()
	_, err := db.Core.ExecContext(ctx, `CREATE TRIGGER fail_summary BEFORE INSERT ON audit_logs WHEN NEW.table_name = 'user_credentials'
        BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END;`)
	require.NoError(t, err)
	s := NewUserStoreWithDB(db)
	req := types.UserTokenRevocationRequest{UserUUID: "role-uuid-one", OperatorUUID: "role-uuid-two"}
	result, err := s.RevokeUserTokens(ctx, req)
	require.ErrorContains(t, err, "audit unavailable")
	require.Nil(t, result)
	require.NoError(t, s.CheckTokenIdentity(ctx, req.UserUUID, 0))
	count, err := db.Core.NewSelect().Model((*AccessToken)(nil)).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 6, count)
	count, err = db.Core.NewSelect().Model((*AuditLog)(nil)).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, count)
	var sessStatus string
	require.NoError(t, db.Core.NewRaw("SELECT status FROM oauth_sessions WHERE id = 'oauth-sess-1'").Scan(ctx, &sessStatus))
	require.Equal(t, types.OAuthSessionStatusActive, sessStatus)
}
