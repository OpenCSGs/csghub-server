package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// PersonalAccessTokenStore manages a user's unscoped Git access tokens.
type PersonalAccessTokenStore interface {
	ListPersonal(ctx context.Context, userID int64) ([]AccessToken, error)
	EditPersonal(ctx context.Context, userID, id int64, edit types.PersonalAccessTokenEdit) error
	SetPersonalActive(ctx context.Context, userID, id int64, active bool) error
	RotatePersonal(ctx context.Context, userID, id int64, rotation types.PersonalTokenRotation) error
	RefreshActivePersonalByName(ctx context.Context, userID int64, name string, rotation types.PersonalTokenRotation) (*AccessToken, error)
	DeletePersonal(ctx context.Context, userID, id int64) error
}

// NewPersonalAccessTokenStore uses the writer so each management read sees committed changes.
func NewPersonalAccessTokenStore() PersonalAccessTokenStore {
	return &accessTokenStoreImpl{db: defaultDB}
}

// personalTokenPredicate includes active legacy tokens and explicitly managed
// tokens. Inactive legacy rows are previous rotations and must stay revoked.
const personalTokenPredicate = "user_id = ? AND app = ? AND COALESCE(ns_uuid, '') = '' AND (is_active = TRUE OR token_type = ?)"

// personalTokenArgs scopes all operations to a single user's personal tokens.
func personalTokenArgs(userID int64) []any {
	return []any{userID, types.AccessTokenAppGit, types.AccessTokenTypePersonal}
}

// ListPersonal restores the credentials for the component to mask before responding.
func (s *accessTokenStoreImpl) ListPersonal(ctx context.Context, userID int64) ([]AccessToken, error) {
	var tokens []AccessToken
	err := s.db.Core.NewSelect().Model(&tokens).
		Where(personalTokenPredicate, personalTokenArgs(userID)...).
		Order("created_at DESC", "id DESC").Scan(ctx)
	if err == nil {
		err = decryptAccessTokens(tokens)
	}
	return tokens, errorx.HandleDBError(err, nil)
}

// Personal API keys belong to the namespace owner, including keys provisioned
// by an administrator. Acquire the user lock before any namespace/token locks.
func lockPersonalTokenOwner(ctx context.Context, tx bun.Tx, userID int64, namespace string) error {
	var owner User
	q := tx.NewSelect().Model(&owner).Column("id")
	if namespace == "" {
		q.Where("id = ?", userID)
	} else {
		q.Where("id = (SELECT user_id FROM namespaces WHERE uuid = ? AND namespace_type = ? AND deleted_at IS NULL)", namespace, UserNamespace)
	}
	q.Where("NOT login_frozen AND account_status <> ?", types.AccountStatusBanned)
	if tx.Dialect().Name() != dialect.SQLite {
		q.For("UPDATE")
	}
	return q.Scan(ctx)
}

func lockIssuingAccount(ctx context.Context, tx bun.Tx, token *AccessToken) error {
	if token.Application == types.AccessTokenAppAIGateway {
		if token.CredentialKind == "organization-api-key" {
			return nil
		}
		return lockPersonalTokenOwner(ctx, tx, token.UserID, token.NsUUID)
	}
	return lockPersonalTokenOwner(ctx, tx, token.UserID, "")
}

// checkPersonalTokenName tests name uniqueness across enabled and disabled personal tokens.
func checkPersonalTokenName(ctx context.Context, tx bun.Tx, userID, excludeID int64, name string) error {
	exists, err := tx.NewSelect().Model((*AccessToken)(nil)).
		Where(personalTokenPredicate, personalTokenArgs(userID)...).
		Where("id != ? AND name = ?", excludeID, name).Exists(ctx)
	if err != nil {
		return err
	}
	if exists {
		return errorx.ErrAccessTokenNameExists
	}
	return nil
}

// checkPersonalTokenCreation checks the cap and name while holding the owner's row lock.
func checkPersonalTokenCreation(ctx context.Context, tx bun.Tx, token *AccessToken) error {
	limit := *token.CreationLimit
	if limit == 0 {
		return errorx.ErrAccessTokenLimitReached
	}
	tokens := tx.NewSelect().Model((*AccessToken)(nil)).ColumnExpr("1").
		Where(personalTokenPredicate, personalTokenArgs(token.UserID)...)
	count, err := tx.NewSelect().TableExpr("(? LIMIT ?) AS limited_tokens", tokens, limit).Count(ctx)
	if err != nil {
		return fmt.Errorf("count personal access tokens: %w", err)
	}
	if uint(count) >= limit {
		return errorx.ErrAccessTokenLimitReached
	}
	return checkPersonalTokenName(ctx, tx, token.UserID, 0, token.Name)
}

// EditPersonal updates only supplied columns and serializes renames with creation.
func (s *accessTokenStoreImpl) EditPersonal(ctx context.Context, userID, id int64, edit types.PersonalAccessTokenEdit) error {
	if edit.ExpirationProvided && edit.ExpiredAt != nil && edit.ExpiredAt.IsZero() {
		return errorx.ErrReqParamInvalid
	}
	err := s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		query := personalTokenUpdate(tx, userID, id)
		if edit.Name != nil {
			if err := lockPersonalTokenOwner(ctx, tx, userID, ""); err != nil {
				return err
			}
			if err := checkPersonalTokenName(ctx, tx, userID, id, *edit.Name); err != nil {
				return err
			}
			query.Set("name = ?", *edit.Name)
		}
		if edit.ExpirationProvided {
			row := tx.NewSelect().Model((*AccessToken)(nil)).
				Where(personalTokenPredicate, personalTokenArgs(userID)...).Where("id = ?", id)
			var next time.Time
			if edit.ExpiredAt != nil {
				next = *edit.ExpiredAt
			}
			if err := checkExpirationEdit(ctx, row, next); err != nil {
				return err
			}
			query.Set("expired_at = ?", edit.ExpiredAt)
		}
		return execPersonalTokenChange(ctx, query)
	})
	return personalTokenError(err)
}

// SetPersonalActive marks intentional disables so legacy rotations remain hidden.
func (s *accessTokenStoreImpl) SetPersonalActive(ctx context.Context, userID, id int64, active bool) error {
	return execPersonalTokenChange(ctx, personalTokenUpdate(s.db.Core, userID, id).
		Set("is_active = ?", active).Set("token_type = ?", types.AccessTokenTypePersonal))
}

// RotatePersonal preserves permanent and future deadlines. Only the new
// secret may replace an expired one with a permanent credential.
func (s *accessTokenStoreImpl) RotatePersonal(ctx context.Context, userID, id int64, rotation types.PersonalTokenRotation) error {
	token := &AccessToken{UserID: userID, Application: types.AccessTokenAppGit, Token: rotation.Value}
	query := personalTokenUpdate(s.db.Core, userID, id).
		Set("expired_at = CASE WHEN expired_at > ? THEN expired_at ELSE NULL END", time.Now())
	return rotatePersonalToken(ctx, query, token)
}

// DeletePersonal soft-deletes the selected token and immediately removes it from authentication.
func (s *accessTokenStoreImpl) DeletePersonal(ctx context.Context, userID, id int64) error {
	return execPersonalTokenChange(ctx, s.db.Core.NewDelete().Model((*AccessToken)(nil)).
		Where(personalTokenPredicate, personalTokenArgs(userID)...).Where("id = ?", id))
}

// personalTokenUpdate scopes an update and leaves unrelated columns intact.
func personalTokenUpdate(db bun.IDB, userID, id int64) *bun.UpdateQuery {
	return db.NewUpdate().Model((*AccessToken)(nil)).
		Where(personalTokenPredicate, personalTokenArgs(userID)...).
		Where("id = ?", id).Set("updated_at = CURRENT_TIMESTAMP")
}

// rotatePersonalToken reuses the credential storage format and swaps both columns atomically.
func rotatePersonalToken(ctx context.Context, query *bun.UpdateQuery, token *AccessToken) error {
	if err := token.encryptCredentials(); err != nil {
		return err
	}
	return execPersonalTokenChange(ctx, query.
		Set("token = ?", token.EncryptedToken).
		Set("token_lookup_hash = ?", token.TokenLookupHash).
		Set("credential_version = ?", token.CredentialVersion).
		Set("credential_kind = ?", token.CredentialKind))
}

// personalTokenWrite is satisfied by the scoped Bun update and delete queries.
type personalTokenWrite interface {
	Exec(context.Context, ...any) (sql.Result, error)
}

// execPersonalTokenChange reports missing or out-of-scope IDs without falling back to another row.
func execPersonalTokenChange(ctx context.Context, query personalTokenWrite) error {
	result, err := query.Exec(ctx)
	if err != nil {
		return personalTokenError(err)
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return errorx.ErrNotFound
	}
	return personalTokenError(err)
}

// personalTokenError preserves domain failures while translating SQL failures.
func personalTokenError(err error) error {
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, errorx.ErrNotFound):
		return errorx.ErrNotFound
	case errors.Is(err, errorx.ErrAccessTokenNameExists), errors.Is(err, errorx.ErrReqParamInvalid):
		return err
	default:
		return errorx.HandleDBError(err, nil)
	}
}

// RefreshActivePersonalByName rotates the newest active matching credential and
// revokes older active credentials with the same name in the same transaction.
func (s *accessTokenStoreImpl) RefreshActivePersonalByName(ctx context.Context, userID int64, name string, rotation types.PersonalTokenRotation) (*AccessToken, error) {
	var token AccessToken
	err := s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		if err := lockPersonalTokenOwner(ctx, tx, userID, ""); err != nil {
			return err
		}
		if err := tx.NewSelect().Model(&token).
			Where(personalTokenPredicate, personalTokenArgs(userID)...).
			Where("is_active = TRUE AND name = ?", name).
			Order("id DESC").Limit(1).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		token.Token = rotation.Value
		token.UpdatedAt = time.Now()
		if !rotation.RequestedExpiry.IsZero() {
			if !rotation.RequestedExpiry.After(token.UpdatedAt) {
				return errorx.ErrReqParamInvalid
			}
			token.ExpiredAt = rotation.RequestedExpiry
		} else if rotation.ClearExpiration || !token.ExpiredAt.After(token.UpdatedAt) {
			token.ExpiredAt = time.Time{}
		}
		query := personalTokenUpdate(tx, userID, token.ID).Set("expired_at = ?", bun.NullZero(token.ExpiredAt))
		if err := rotatePersonalToken(ctx, query, &token); err != nil {
			return err
		}

		// Retire duplicates like earlier rotations so they cannot be re-enabled.
		_, err := tx.NewUpdate().Model((*AccessToken)(nil)).
			Set("is_active = FALSE").Set("token_type = ''").Set("updated_at = CURRENT_TIMESTAMP").
			Where(personalTokenPredicate, personalTokenArgs(userID)...).
			Where("is_active = TRUE AND name = ? AND id <> ?", name, token.ID).Exec(ctx)
		return err
	})
	if err != nil {
		return nil, personalTokenError(err)
	}
	return &token, nil
}
