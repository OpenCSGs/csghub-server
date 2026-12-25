package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/types/enum"
)

// CheckTokenIdentity reads the writer on every admission. Comparing Unix
// seconds rejects credentials issued in the same second as the cutoff.
func (s *UserStoreImpl) CheckTokenIdentity(ctx context.Context, uuid string, issuedAt int64) error {
	if uuid == "" {
		return errorx.ErrInvalidJWT
	}
	if s.db == nil {
		return errors.New("credential state store unavailable")
	}
	var state struct {
		AccountStatus    types.AccountStatus
		LoginFrozen      bool
		TokensValidAfter sql.NullTime
	}
	err := s.db.Core.NewSelect().Model((*User)(nil)).
		ColumnExpr("account_status, login_frozen, tokens_valid_after").
		Where("uuid = ?", uuid).Scan(ctx, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return errorx.ErrInvalidJWT
	}
	if err != nil {
		return fmt.Errorf("read credential validity: %w", err)
	}
	if state.LoginFrozen || state.AccountStatus == types.AccountStatusBanned ||
		(state.TokensValidAfter.Valid && issuedAt <= state.TokensValidAfter.Time.Unix()) {
		return errorx.ErrInvalidJWT
	}
	return nil
}

// CheckAgentTokenIdentity validates the account state and cutoff for an agent
// token and returns the current username so callers do not trust a stale name.
func (s *UserStoreImpl) CheckAgentTokenIdentity(ctx context.Context, uuid string, issuedAt int64) (string, error) {
	if uuid == "" {
		return "", errorx.ErrInvalidJWT
	}
	if s.db == nil {
		return "", errors.New("credential state store unavailable")
	}
	var state struct {
		Username         string
		AccountStatus    types.AccountStatus
		LoginFrozen      bool
		TokensValidAfter sql.NullTime
	}
	err := s.db.Core.NewSelect().Model((*User)(nil)).
		ColumnExpr("username, account_status, login_frozen, tokens_valid_after").
		Where("uuid = ?", uuid).Scan(ctx, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errorx.ErrInvalidJWT
	}
	if err != nil {
		return "", fmt.Errorf("read agent credential validity: %w", err)
	}
	if state.LoginFrozen || state.AccountStatus == types.AccountStatusBanned ||
		(state.TokensValidAfter.Valid && issuedAt <= state.TokensValidAfter.Time.Unix()) {
		return "", errorx.ErrInvalidJWT
	}
	username := strings.TrimSpace(state.Username)
	if username == "" {
		return "", errorx.ErrInvalidJWT
	}
	return username, nil
}

// RevokeUserTokens is the credential-only administrator action. Ban and
// closure call the same helper under their existing owner locks.
func (s *UserStoreImpl) RevokeUserTokens(ctx context.Context, req types.UserTokenRevocationRequest) (*types.UserTokenRevocation, error) {
	if req.UserUUID == "" || req.OperatorUUID == "" || req.OperatorUUID == req.UserUUID {
		return nil, errorx.ErrForbidden
	}
	var result *types.UserTokenRevocation
	err := s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		var user User
		if err := tx.NewSelect().Model(&user).Column("id", "uuid").Where("uuid = ?", req.UserUUID).For("UPDATE").Scan(ctx); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		var err error
		result, err = revokePersonalCredentials(ctx, tx, &user, req.OperatorUUID, "revoke")
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Namespace ownership overrides the creator ID for personal gateway keys.
// Include disabled rows so a later enable cannot restore any revoked secret.
func retirePersonalCredentials(ctx context.Context, tx bun.Tx, userID int64) (int64, error) {
	personal := tx.NewSelect().TableExpr("namespaces").Column("uuid").
		Where("namespace_type = ? AND user_id = ?", UserNamespace, userID)
	result, err := tx.NewUpdate().Model((*AccessToken)(nil)).
		Set("is_active = FALSE").Set("deleted_at = CURRENT_TIMESTAMP").Set("updated_at = CURRENT_TIMESTAMP").
		Where("((app <> ? OR COALESCE(ns_uuid, '') = '') AND user_id = ?) OR (app = ? AND ns_uuid IN (?))",
			types.AccessTokenAppAIGateway, userID, types.AccessTokenAppAIGateway, personal).
		Exec(ctx)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// Record organization exposure before revoking explicitly member-bound keys.
// Use INSERT SELECT so secret columns and unbounded key lists never leave SQL.
func auditOrganizationCredentials(ctx context.Context, tx bun.Tx, user *User, operator, event string) (int64, error) {
	object := bun.Safe("jsonb_build_object")
	if tx.Dialect().Name() == dialect.SQLite {
		object = bun.Safe("json_object")
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO audit_logs
        (table_name, action, operator_id, resource_id, "after", created_at, updated_at)
        SELECT 'access_tokens', 'update', ?, CAST(t.id AS TEXT),
               ? ('event', CAST(? AS TEXT), 'user_uuid', CAST(? AS TEXT),
               'namespace_uuid', t.ns_uuid, 'kind', t.token_type,
               'creator', t.user_id = ?, 'bound', COALESCE(t.bound_user_uuid = ?, false)),
               CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
          FROM access_tokens t JOIN namespaces n ON n.uuid = t.ns_uuid
         WHERE n.namespace_type = ? AND t.app = ? AND t.deleted_at IS NULL
           AND (t.user_id = ? OR t.bound_user_uuid = ?)`,
		operator, object, event, user.UUID, user.ID, user.UUID, OrgNamespace, types.AccessTokenAppAIGateway, user.ID, user.UUID)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func revokePersonalCredentials(ctx context.Context, tx bun.Tx, user *User, operator, event string) (*types.UserTokenRevocation, error) {
	result := &types.UserTokenRevocation{UserUUID: user.UUID}
	now := bun.Safe("GREATEST(tokens_valid_after, clock_timestamp())")
	if tx.Dialect().Name() == dialect.SQLite {
		now = bun.Safe("MAX(COALESCE(tokens_valid_after,CURRENT_TIMESTAMP),CURRENT_TIMESTAMP)")
	}
	if err := tx.NewUpdate().Model((*User)(nil)).
		Set("tokens_valid_after = ?", now).
		Where("id = ?", user.ID).Returning("tokens_valid_after").Scan(ctx, &result.ValidAfter); err != nil {
		return nil, fmt.Errorf("set credential cutoff: %w", err)
	}
	result.ValidAfter = result.ValidAfter.UTC()
	var err error
	result.Revoked, err = retirePersonalCredentials(ctx, tx, user.ID)
	if err != nil {
		return nil, fmt.Errorf("revoke personal credentials: %w", err)
	}
	result.RevokedOAuthSessionIDs, err = revokeUserOAuthSessionsInTx(ctx, tx, user.UUID, event)
	if err != nil {
		return nil, fmt.Errorf("revoke oauth sessions: %w", err)
	}
	result.OrganizationKeys, err = auditOrganizationCredentials(ctx, tx, user, operator, event)
	if err != nil {
		return nil, fmt.Errorf("audit affected organization keys: %w", err)
	}
	metadata, err := json.Marshal(struct {
		Event string `json:"event"`
		*types.UserTokenRevocation
	}{event, result})
	if err != nil {
		return nil, err
	}
	log := &AuditLog{TableName: "user_credentials", Action: enum.AuditActionUpdate, OperatorID: operator, ResourceID: user.UUID, After: metadata}
	if _, err = tx.NewInsert().Model(log).Column("table_name", "action", "operator_id", "resource_id", "after").Returning("NULL").Exec(ctx); err != nil {
		return nil, fmt.Errorf("audit credential revocation: %w", err)
	}
	return result, nil
}
