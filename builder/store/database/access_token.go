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

type accessTokenStoreImpl struct {
	db *DB
}

type AccessTokenStore interface {
	Create(ctx context.Context, token *AccessToken, quota []AccountAccessTokenQuota) error
	// Refresh disables the old secret and issues a new one with the selected expiry.
	// A zero expiry stores NULL, including when replacing a previously dated token.
	Refresh(ctx context.Context, token *AccessToken, newTokenValue string, newExpiredAt time.Time) (*AccessToken, error)
	FindByID(ctx context.Context, id int64) (token *AccessToken, err error)
	// FindByIDs returns the tokens for the given ids, keyed by id; unknown ids
	// are simply absent from the map.
	FindByIDs(ctx context.Context, ids []int64) (map[int64]AccessToken, error)
	Delete(ctx context.Context, username, tkName, app string) (err error)
	IsExist(ctx context.Context, username, tkName, app string) (exists bool, err error)
	FindByUID(ctx context.Context, uid int64) (token *AccessToken, err error)
	GetUserGitToken(ctx context.Context, username string) (*AccessToken, error)
	FindByToken(ctx context.Context, tokenValue, app string) (*AccessToken, error)
	FindByTokenName(ctx context.Context, username, tokenName, app string) (*AccessToken, error)
	FindByUser(ctx context.Context, username, app string) ([]AccessToken, error)
	GetByID(ctx context.Context, id int64) (*AccessToken, error)
	IsExistByUUID(ctx context.Context, uuid string, tkName, app string) (exists bool, err error)
	// UpdateTokenAndQuota persists a token and its quota in a single transaction.
	UpdateTokenAndQuota(ctx context.Context, key *AccessToken, quota *AccountAccessTokenQuota) (*AccessToken, error)
	// UpdateTokenAndQuotas updates a gateway API key and its multiple quota
	// records in a single transaction.
	UpdateTokenAndQuotas(ctx context.Context, key *AccessToken, quotas []*AccountAccessTokenQuota) (*AccessToken, error)
	// DeleteByID soft-deletes an API key by ID and succeeds if it is already revoked.
	DeleteByID(ctx context.Context, id int64) error
	// SetActiveByID changes the active state, returns the persisted state and timestamp,
	// and rejects enabling a revoked key.
	SetActiveByID(ctx context.Context, id int64, active bool) (AccessTokenActiveState, error)
	// FindByNsUUID finds gateway API keys by namespace uuid
	FindByNsUUID(ctx context.Context, nsUUID string, app string) ([]AccessToken, error)
	// FindBuiltinByNsUUID finds first builtin API key by namespace uuid
	FindBuiltinByNsUUID(ctx context.Context, nsUUID string, app string) (*AccessToken, error)
	// UpdateToken updates a gateway API key token value
	UpdateToken(ctx context.Context, token *AccessToken) error
}

func NewAccessTokenStoreWithDB(db *DB) AccessTokenStore {
	return &accessTokenStoreImpl{db: db}
}

func NewAccessTokenStore() AccessTokenStore {
	return &accessTokenStoreImpl{
		db: defaultDB,
	}
}

type AccessToken struct {
	ID    int64  `bun:",pk,autoincrement" json:"id"`
	GitID int64  `bun:",notnull" json:"git_id"`
	Name  string `bun:",notnull" json:"name"`
	// Token stays plaintext only in memory; EncryptedToken owns the database column.
	Token             string `bun:"-" json:"token"`
	EncryptedToken    string `bun:"column:token,notnull" json:"-"`
	TokenLookupHash   string `bun:",nullzero" json:"-"`
	CredentialVersion int    `bun:",notnull,default:0" json:"-"`
	CredentialKind    string `bun:",notnull,default:''" json:"-"`
	UserID            int64  `bun:",notnull" json:"user_id"`
	User              *User  `bun:"rel:belongs-to,join:user_id=id" json:"user"`
	//example: csghub, starship
	Application types.AccessTokenApp `bun:"column:app," json:"application"`
	Permission  string               `bun:"," json:"permission"`
	IsActive    bool                 `bun:",default:true" json:"is_active"`
	ExpiredAt   time.Time            `bun:",nullzero" json:"expired_at"`
	DeletedAt   time.Time            `bun:",soft_delete,nullzero"`
	// namespace uuid for gateway api key
	NsUUID    string                `bun:",nullzero" json:"ns_uuid"` // ns uuid
	TokenType types.AccessTokenType `bun:",notnull,default:''" json:"token_type"`
	// BoundUserUUID is independent of the creator and empty for unbound keys.
	BoundUserUUID string `bun:",nullzero" json:"bound_user_uuid,omitempty"`
	// BoundUser is loaded only for namespace lists; it is not the key creator.
	BoundUser *User `bun:"rel:belongs-to,join:bound_user_uuid=uuid" json:"-"`
	times

	// CreationLimit is an optional, non-persisted creation cap enforced atomically; nil leaves creation unrestricted.
	CreationLimit *uint `bun:"-" json:"-"`
	// ClearExpiration distinguishes a deliberate removal from an omitted API key edit.
	ClearExpiration bool `bun:"-" json:"-"`
}

// Create checks name and count restrictions before atomically inserting encrypted tokens and quotas.
// Read Committed lets checks see writes committed while waiting for the relevant lock.
func (s *accessTokenStoreImpl) Create(ctx context.Context, token *AccessToken, quotas []AccountAccessTokenQuota) error {
	if err := token.prepareCredentialKind(ctx, s.db.Core); err != nil {
		return err
	}
	err := s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		if token.BoundUserUUID != "" {
			if err := validateBoundAPIKeyMember(ctx, tx, token); err != nil {
				return err
			}
		}
		if err := lockIssuingAccount(ctx, tx, token); err != nil {
			return fmt.Errorf("lock credential owner: %w", err)
		}
		if token.CreationLimit != nil && token.Application == types.AccessTokenAppGit && token.NsUUID == "" {
			if err := checkPersonalTokenCreation(ctx, tx, token); err != nil {
				return err
			}
		}
		if err := checkAccessTokenCreation(ctx, tx, token); err != nil {
			return err
		}
		// Prepare ciphertext only after the creation limit admits this token.
		if err := token.encryptCredentials(); err != nil {
			return err
		}
		// Insert access token
		err := tx.NewInsert().Model(token).Scan(ctx)
		if err != nil {
			return fmt.Errorf("failed to create access token, err:%w", err)
		}

		// Insert quota records
		if len(quotas) > 0 {
			// token.ID is populated by the insert above; backfill it into
			// each quota so token_id is written instead of falling back to
			// the column DEFAULT 0.
			for i := range quotas {
				quotas[i].TokenID = token.ID
				if err := quotas[i].encryptCredentials(); err != nil {
					return err
				}
			}
			err = tx.NewInsert().Model(&quotas).Scan(ctx)
			if err != nil {
				return fmt.Errorf("failed to create access token quota, err:%w", err)
			}
		}

		return nil
	})
	if errors.Is(err, errorx.ErrAPIKeyLimitReached) || errors.Is(err, errorx.ErrAPIKeyNameConflict) || errors.Is(err, errorx.ErrAPIKeyEditConflict) ||
		errors.Is(err, errorx.ErrAccessTokenLimitReached) || errors.Is(err, errorx.ErrAccessTokenNameExists) ||
		errors.Is(err, errorx.ErrReqParamInvalid) {
		return err
	}
	return errorx.HandleDBError(err, nil)
}

// validateBoundAPIKeyMember serializes key creation with membership removal, account bans, and closure.
func validateBoundAPIKeyMember(ctx context.Context, tx bun.Tx, token *AccessToken) error {
	invalidMember := errorx.ReqParamInvalid(errors.New("bound user must be an active, unbanned direct member of the API key organization"), nil)
	if token.Application != types.AccessTokenAppAIGateway || token.TokenType != types.AccessTokenTypeOwner || token.CredentialKind != "organization-api-key" {
		return invalidMember
	}

	var user User
	err := tx.NewSelect().Model(&user).Column("id").Where("uuid = ?", token.BoundUserUUID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return invalidMember
	}
	if err != nil {
		return fmt.Errorf("find bound API key user: %w", err)
	}
	if err := lockUserRebacTx(ctx, tx, user.ID); err != nil {
		return err
	}

	// Key-share on the user conflicts with ChangeAccountStatus's FOR UPDATE lock.
	// Lock the active namespace to also serialize with organization deletion.
	var namespaceID int64
	err = tx.NewSelect().Model((*Member)(nil)).ColumnExpr("n.id").
		Join("JOIN users AS u ON u.id = member.user_id AND u.deleted_at IS NULL AND u.login_frozen IS NOT TRUE AND u.account_status = ?", types.AccountStatusActive).
		Join("JOIN organizations AS o ON o.id = member.organization_id AND o.deleted_at IS NULL").
		Join("JOIN namespaces AS n ON n.id = o.namespace_id AND n.deleted_at IS NULL").
		Where("member.user_id = ? AND n.uuid = ? AND n.namespace_type = ?", user.ID, token.NsUUID, OrgNamespace).
		Limit(1).For("KEY SHARE OF u FOR UPDATE OF n").Scan(ctx, &namespaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return invalidMember
	}
	if err != nil {
		return fmt.Errorf("check bound API key membership: %w", err)
	}
	return nil
}

// revokeBoundOrganizationAPIKeys permanently disables keys in one organization,
// or across all organizations for account bans, closure, and deletion (organizationID == 0).
// The caller holds the bound user's lock and commits this with the lifecycle change.
func revokeBoundOrganizationAPIKeys(ctx context.Context, tx bun.Tx, userID, organizationID int64) error {
	userUUID := tx.NewSelect().Model((*User)(nil)).Column("uuid").
		WhereAllWithDeleted().Where("id = ?", userID)
	query := boundAPIKeyRevocation(tx).Where("bound_user_uuid IN (?)", userUUID)
	if organizationID != 0 {
		namespace := tx.NewSelect().TableExpr("organizations AS o").
			ColumnExpr("n.uuid").
			Join("JOIN namespaces AS n ON n.id = o.namespace_id AND n.namespace_type = ?", OrgNamespace).
			Where("o.id = ?", organizationID)
		query.Where("ns_uuid IN (?)", namespace)
	}
	if _, err := query.Exec(ctx); err != nil {
		return fmt.Errorf("revoke bound organization API keys: %w", err)
	}
	return nil
}

// revokeDeletedOrganizationAPIKeys revokes member-bound keys after deleting their namespaces.
func revokeDeletedOrganizationAPIKeys(ctx context.Context, tx bun.Tx, namespaceIDs []int64) error {
	if len(namespaceIDs) == 0 {
		return nil
	}
	namespaces := tx.NewSelect().Model((*Namespace)(nil)).Column("uuid").WhereAllWithDeleted().
		Where("id IN (?) AND namespace_type = ?", bun.In(namespaceIDs), OrgNamespace)
	_, err := boundAPIKeyRevocation(tx).Where("ns_uuid IN (?)", namespaces).Exec(ctx)
	return err
}

// boundAPIKeyRevocation permanently disables only keys with an explicit member association.
func boundAPIKeyRevocation(tx bun.Tx) *bun.UpdateQuery {
	return tx.NewUpdate().Model((*AccessToken)(nil)).
		Set("is_active = FALSE").Set("deleted_at = CURRENT_TIMESTAMP").
		Where("bound_user_uuid IS NOT NULL AND app = ?", types.AccessTokenAppAIGateway)
}

// checkAccessTokenCreation shares the namespace lock between name and capacity checks.
func checkAccessTokenCreation(ctx context.Context, tx bun.Tx, token *AccessToken) error {
	if token.Application != types.AccessTokenAppAIGateway || token.NsUUID == "" {
		return nil
	}
	if token.TokenType == types.AccessTokenTypeBuiltIn {
		return checkBuiltinCreation(ctx, tx, token.NsUUID)
	}
	organizationKey := token.CredentialKind == "organization-api-key"
	limit := token.CreationLimit
	// Membership validation has already locked the namespace for bound keys.
	if token.BoundUserUUID == "" && (organizationKey || (limit != nil && *limit > 0)) {
		if err := lockAPIKeyNamespace(ctx, tx, token.NsUUID); err != nil {
			return err
		}
	}
	if organizationKey {
		if err := checkOrganizationAPIKeyName(ctx, tx, token, 0); err != nil {
			return err
		}
	}
	if limit == nil {
		return nil
	}
	if *limit == 0 {
		return errorx.ErrAPIKeyLimitReached
	}
	count, err := tx.NewSelect().TableExpr("(? LIMIT ?) AS limited_keys",
		customAPIKeysInNamespace(tx, token.NsUUID).ColumnExpr("1"), *limit).Count(ctx)
	if err != nil {
		return fmt.Errorf("count namespace API keys: %w", err)
	}
	if uint(count) >= *limit {
		return errorx.ErrAPIKeyLimitReached
	}
	return nil
}

// The namespace row exists even on first use. At READ COMMITTED, a separate
// query after the lock also sees a competing insert that just committed.
func checkBuiltinCreation(ctx context.Context, tx bun.Tx, namespace string) error {
	if err := lockAPIKeyNamespace(ctx, tx, namespace); err != nil {
		return err
	}
	exists, err := builtinKeyQuery(tx, namespace, string(types.AccessTokenAppAIGateway)).ColumnExpr("1").Exists(ctx)
	if err != nil {
		return err
	}
	if exists {
		return errorx.ErrAPIKeyEditConflict
	}
	return nil
}

// lockAPIKeyNamespace serializes creates and renames even when no keys exist yet.
// Take it before token row locks, matching organization deletion's lock order.
func lockAPIKeyNamespace(ctx context.Context, tx bun.Tx, uuid string) error {
	var ns Namespace
	query := tx.NewSelect().Model(&ns).Column("id").Where("uuid = ?", uuid)
	if tx.Dialect().Name() != dialect.SQLite {
		query.For("UPDATE")
	}
	if err := query.Scan(ctx); err != nil {
		return fmt.Errorf("lock API key namespace: %w", err)
	}
	return nil
}

// customAPIKeysInNamespace includes disabled and expired keys and excludes revoked and builtin keys.
func customAPIKeysInNamespace(tx bun.Tx, uuid string) *bun.SelectQuery {
	return tx.NewSelect().Model((*AccessToken)(nil)).
		Where("app = ?", types.AccessTokenAppAIGateway).
		Where("token_type IS DISTINCT FROM ?", types.AccessTokenTypeBuiltIn).
		Where("ns_uuid = ?", uuid)
}

// checkOrganizationAPIKeyName runs under the namespace lock. Unchanged names
// can still be edited on pre-existing duplicate rows so callers can resolve them.
func checkOrganizationAPIKeyName(ctx context.Context, tx bun.Tx, key *AccessToken, currentID int64) error {
	query := customAPIKeysInNamespace(tx, key.NsUUID).ColumnExpr("1").Where("name = ?", key.Name)
	if currentID != 0 {
		renamed := tx.NewSelect().Model((*AccessToken)(nil)).ColumnExpr("1").
			Where("id = ? AND name IS DISTINCT FROM ?", currentID, key.Name)
		query.Where("id != ? AND EXISTS (?)", currentID, renamed)
	}
	exists, err := query.Exists(ctx)
	if err != nil {
		return fmt.Errorf("check organization API key name: %w", err)
	}
	if exists {
		return errorx.ErrAPIKeyNameConflict
	}
	return nil
}

// Refresh disables the old secret and issues a new one with the selected expiry.
// A zero expiry stores NULL, including when replacing a previously dated token.
func (s *accessTokenStoreImpl) Refresh(ctx context.Context, token *AccessToken, newTokenValue string, newExpiredAt time.Time) (*AccessToken, error) {
	if err := token.prepareCredentialKind(ctx, s.db.Core); err != nil {
		return nil, err
	}
	var newToken *AccessToken
	err := s.db.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if err := lockIssuingAccount(ctx, tx, token); err != nil {
			return fmt.Errorf("lock credential owner: %w", err)
		}
		err := assertAffectedOneRow(tx.NewUpdate().Model(token).
			Set("is_active = false").
			Where("id = ? AND user_id = ? AND app = ? AND is_active = TRUE", token.ID, token.UserID, token.Application).
			Exec(ctx))
		if err != nil {
			return fmt.Errorf("failed to disable old token, err:%w", err)
		}

		// make a copy
		newToken = &AccessToken{
			CredentialKind: token.CredentialKind,
			Name:           token.Name,
			Token:          newTokenValue,
			UserID:         token.UserID,
			Application:    token.Application,
			Permission:     token.Permission,
			IsActive:       true,
		}
		if !newExpiredAt.IsZero() && !newExpiredAt.After(time.Now()) {
			return errorx.ErrReqParamInvalid
		}
		newToken.ExpiredAt = newExpiredAt
		if err := newToken.encryptCredentials(); err != nil {
			return err
		}
		_, err = tx.NewInsert().Model(newToken).Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed insert new token, err:%w", err)
		}

		return nil
	})

	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	newToken.User = token.User
	return newToken, nil
}

// FindByID explicitly restores access token credentials after database reads.
func (s *accessTokenStoreImpl) FindByID(ctx context.Context, id int64) (*AccessToken, error) {
	var token AccessToken
	err := s.db.Operator.Core.
		NewSelect().
		Model(&token).
		Relation("User").
		Where("access_token.id = ?", id).
		Scan(ctx)
	if err == nil {
		err = token.decryptCredentials()
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &token, nil
}

// FindByIDs returns the tokens for the given ids, keyed by id; unknown ids are
// simply absent from the map.
func (s *accessTokenStoreImpl) FindByIDs(ctx context.Context, ids []int64) (map[int64]AccessToken, error) {
	result := make(map[int64]AccessToken, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	var tokens []AccessToken
	err := s.db.Operator.Core.
		NewSelect().
		Model(&tokens).
		Where("access_token.id IN (?)", bun.In(ids)).
		Scan(ctx)
	if err == nil {
		err = decryptAccessTokens(tokens)
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	for _, token := range tokens {
		result[token.ID] = token
	}
	return result, nil
}

func (s *accessTokenStoreImpl) Delete(ctx context.Context, username, tkName, app string) (err error) {
	var token AccessToken
	query := s.db.Operator.Core.
		NewDelete().
		Model(&token).
		TableExpr("users AS u").
		Where("access_token.user_id = u.id").
		Where("u.username = ?", username).
		Where("access_token.name = ? and app = ?", tkName, app)
	if app == string(types.AccessTokenAppGit) {
		// A namespace token may use the same name as a personal token.
		query.Where("COALESCE(access_token.ns_uuid, '') = ''")
	}
	_, err = query.ForceDelete().Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

func (s *accessTokenStoreImpl) IsExist(ctx context.Context, username, tkName, app string) (exists bool, err error) {
	var token AccessToken
	query := s.db.Operator.Core.
		NewSelect().
		Model(&token).
		Join("JOIN users AS u ON u.id = access_token.user_id").
		Where("u.username = ?", username).
		Where("access_token.name = ? and app = ?", tkName, app)
	if app == string(types.AccessTokenAppGit) {
		query.Where("COALESCE(access_token.ns_uuid, '') = ''")
	}
	exists, err = query.Exists(ctx)
	return exists, errorx.HandleDBError(err, nil)
}

// FindByUID explicitly restores access token credentials after database reads.
func (s *accessTokenStoreImpl) FindByUID(ctx context.Context, uid int64) (token *AccessToken, err error) {
	var tokens []AccessToken
	err = s.db.Operator.Core.
		NewSelect().
		Model(&tokens).
		Relation("User").
		Where("user_id = ?", uid).
		Where("app = ?", "git").
		Where("is_active = true and (expired_at is null or expired_at > ?)", time.Now()).
		Order("created_at DESC").
		Limit(1).
		Scan(ctx)
	if err == nil {
		err = decryptAccessTokens(tokens)
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	if len(tokens) == 0 {
		return nil, errorx.HandleDBError(sql.ErrNoRows, nil)
	}
	token = &tokens[0]
	return
}

// GetUserGitToken explicitly restores access token credentials after database reads.
func (s *accessTokenStoreImpl) GetUserGitToken(ctx context.Context, username string) (*AccessToken, error) {
	var token AccessToken
	err := s.db.Operator.Core.
		NewSelect().
		Model(&token).
		Join("JOIN users AS u ON u.id = access_token.user_id").
		Where("u.username = ?", username).
		Where("access_token.app = ?", "git").
		Where("is_active = true and (access_token.expired_at is null or access_token.expired_at > ?)", time.Now()).
		Order("created_at DESC").
		Limit(1).
		Scan(ctx)
	if err == nil {
		err = token.decryptCredentials()
	}
	if err != nil {
		return nil, err
	}
	return &token, nil
}

const organizationAPIKeyPredicate = `app = ? AND (credential_kind = 'organization-api-key' OR EXISTS (
	SELECT 1 FROM namespaces AS n WHERE n.uuid = access_token.ns_uuid AND n.namespace_type = ?
))`

// FindByToken explicitly restores access token credentials after database reads.
func (s *accessTokenStoreImpl) FindByToken(ctx context.Context, tokenValue, app string) (*AccessToken, error) {
	digests, err := CredentialLookupHashes(tokenValue)
	if err != nil {
		return nil, err
	}
	predicate, predicateArgs := credentialLookupPredicate("", digests)
	var token AccessToken
	q := s.db.Operator.Core.
		NewSelect().
		Model(&token).
		Relation("User").
		Where(predicate+" AND is_active = true", predicateArgs...).
		Where(`"user".login_frozen IS NOT TRUE OR (`+organizationAPIKeyPredicate+")", types.AccessTokenAppAIGateway, OrgNamespace)
	if len(app) > 0 {
		q = q.Where("app = ?", app)
	}
	err = q.Scan(ctx)
	if err == nil {
		err = token.decryptCredentials()
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &token, nil
}

// FindByTokenName explicitly restores access token credentials after database reads.
func (s *accessTokenStoreImpl) FindByTokenName(ctx context.Context, username, tokenName, app string) (*AccessToken, error) {
	var token AccessToken
	q := s.db.Operator.Core.
		NewSelect().
		Model(&token).
		Relation("User").
		Where("access_token.name = ? and app = ? and is_active = true and username = ?", tokenName, app, username)
	err := q.Scan(ctx)
	if err == nil {
		err = token.decryptCredentials()
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &token, nil
}

// FindByUser explicitly restores access token credentials after database reads.
func (s *accessTokenStoreImpl) FindByUser(ctx context.Context, username, app string) ([]AccessToken, error) {
	var tokens []AccessToken
	q := s.db.Operator.Core.
		NewSelect().
		Model(&tokens).
		Relation("User").
		Where("is_active = true and username = ?", username).
		Order("created_at DESC")
	if len(app) > 0 {
		q = q.Where("app = ?", app)
	}
	err := q.Scan(ctx)
	if err == nil {
		err = decryptAccessTokens(tokens)
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return tokens, nil
}

// GetByID explicitly restores access token credentials after database reads.
func (s *accessTokenStoreImpl) GetByID(ctx context.Context, id int64) (*AccessToken, error) {
	token := &AccessToken{}
	err := s.db.Operator.Core.NewSelect().Model(token).WhereAllWithDeleted().Where("id = ?", id).Scan(ctx, token)
	if err == nil {
		err = token.decryptCredentials()
	}
	return token, errorx.HandleDBError(err, nil)
}

func (s *accessTokenStoreImpl) IsExistByUUID(ctx context.Context, uuid string, tkName, app string) (exists bool, err error) {
	var token AccessToken
	exists, err = s.db.Operator.Core.
		NewSelect().
		Model(&token).
		Where("ns_uuid = ?", uuid).
		Where("name = ? and app = ?", tkName, app).
		Exists(ctx)
	return exists, errorx.HandleDBError(err, nil)
}

// UpdateTokenAndQuota persists a token and its quota in one transaction.
func (s *accessTokenStoreImpl) UpdateTokenAndQuota(ctx context.Context, key *AccessToken, quota *AccountAccessTokenQuota) (*AccessToken, error) {
	if err := key.prepareCredentialKind(ctx, s.db.Core); err != nil {
		return nil, err
	}
	err := s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		if err := updateAccessTokenRow(ctx, tx, key); err != nil {
			return err
		}

		// Update quota record
		if quota != nil {
			if err := quota.encryptCredentials(); err != nil {
				return err
			}
			_, err := tx.NewUpdate().Model(quota).WherePK().Exec(ctx)
			if err != nil {
				return fmt.Errorf("failed to update api key quota, err:%w", err)
			}
		}

		return nil
	})

	return key, accessTokenEditError(err)
}

// UpdateTokenAndQuotas updates an access token and multiple quota records in
// a single transaction. Each quota must carry its own primary key (ID).
func (s *accessTokenStoreImpl) UpdateTokenAndQuotas(ctx context.Context, key *AccessToken, quotas []*AccountAccessTokenQuota) (*AccessToken, error) {
	if err := key.prepareCredentialKind(ctx, s.db.Core); err != nil {
		return nil, err
	}
	err := s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		if err := updateAccessTokenRow(ctx, tx, key); err != nil {
			return err
		}

		for _, quota := range quotas {
			if quota == nil {
				continue
			}
			if err := quota.encryptCredentials(); err != nil {
				return err
			}
			if quota.ID == 0 {
				if err := tx.NewInsert().Model(quota).Scan(ctx); err != nil {
					return fmt.Errorf("failed to create api key quota, err:%w", err)
				}
			} else {
				_, err := tx.NewUpdate().Model(quota).WherePK().Exec(ctx)
				if err != nil {
					return fmt.Errorf("failed to update api key quota, err:%w", err)
				}
			}
		}
		var tokenQuotas []AccountAccessTokenQuota
		err := tx.NewSelect().Model(&tokenQuotas).Where("token_id = ?", key.ID).Scan(ctx)
		if err == nil {
			err = decryptQuotaCredentials(tokenQuotas)
		}
		if err != nil {
			return fmt.Errorf("failed to get api key quotas, err:%w", err)
		}
		if len(tokenQuotas) < 1 {
			return nil
		}
		var quotaItems []types.UpdateAPIKeyQuotaItem
		for _, quota := range tokenQuotas {
			quotaItems = append(quotaItems, types.UpdateAPIKeyQuotaItem{
				QuotaType: types.AccountingQuotaType(quota.QuotaType),
				ValueType: types.AccountingQuotaValueType(quota.ValueType),
			})
		}
		if err := types.CheckQuotaSet(quotaItems); err != nil {
			return err
		}

		return nil
	})

	return key, accessTokenEditError(err)
}

// updateAccessTokenRow checks the current state before writing a token and its quotas.
// Bun excludes soft-deleted rows. PostgreSQL rechecks the predicates after waiting
// for a concurrent row update, so a losing edit never reaches the quota writes.
func updateAccessTokenRow(ctx context.Context, tx bun.Tx, key *AccessToken) error {
	gatewayKey := key.Application == types.AccessTokenAppAIGateway
	if gatewayKey && key.CredentialKind == "organization-api-key" && key.NsUUID != "" && key.TokenType != types.AccessTokenTypeBuiltIn {
		if err := lockAPIKeyNamespace(ctx, tx, key.NsUUID); err != nil {
			return err
		}
		if err := checkOrganizationAPIKeyName(ctx, tx, key, key.ID); err != nil {
			return err
		}
	}
	editExpiry := (key.ClearExpiration || !key.ExpiredAt.IsZero()) && key.TokenType != types.AccessTokenTypeBuiltIn
	if gatewayKey && editExpiry {
		row := tx.NewSelect().Model((*AccessToken)(nil)).Where("id = ? AND app = ? AND is_active = TRUE", key.ID, key.Application)
		if err := checkExpirationEdit(ctx, row, key.ExpiredAt); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errorx.ErrAPIKeyEditConflict
			}
			return err
		}
	}
	if err := key.encryptCredentials(); err != nil {
		return err
	}
	query := tx.NewUpdate().Model(key).WherePK()
	if gatewayKey {
		// Omission and Builtin quota changes leave the stored deadline alone.
		if !editExpiry {
			query.ExcludeColumn("expired_at")
		}
		query.Where("is_active = TRUE")
		if !key.UpdatedAt.IsZero() {
			query.Where("updated_at = ?", key.UpdatedAt)
		}
	}
	return checkAccessTokenWrite(query.Exec(ctx))
}

// accessTokenEditError preserves API errors for the handler's conflict response.
func accessTokenEditError(err error) error {
	if errors.Is(err, errorx.ErrAPIKeyNameConflict) || errors.Is(err, errorx.ErrAPIKeyEditConflict) || errors.Is(err, errorx.ErrReqParamInvalid) {
		return err
	}
	return errorx.HandleDBError(err, nil)
}

// checkAccessTokenWrite distinguishes a skipped row update from a successful write.
func checkAccessTokenWrite(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return errorx.ErrAPIKeyEditConflict
	}
	return nil
}

// DeleteByID soft-deletes a live token and leaves an existing revocation intact.
func (s *accessTokenStoreImpl) DeleteByID(ctx context.Context, id int64) error {
	_, err := s.db.Operator.Core.
		NewUpdate().
		Model(&AccessToken{}).
		Set("is_active = false").
		Set("deleted_at = ?", time.Now()).
		Where("id = ?", id).
		Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

// AccessTokenActiveState holds the active flag and updated_at timestamp after a status update.
type AccessTokenActiveState struct {
	IsActive  bool
	UpdatedAt time.Time
}

// SetActiveByID enables (active=true) or disables (active=false) an API key by
// id and returns the persisted active state and updated_at timestamp.
// A disable also succeeds after revocation. Enabling must match a live row.
func (s *accessTokenStoreImpl) SetActiveByID(ctx context.Context, id int64, active bool) (AccessTokenActiveState, error) {
	var state AccessTokenActiveState
	err := s.db.Operator.Core.
		NewUpdate().
		Model(&AccessToken{}).
		Set("is_active = ?", active).
		Set("updated_at = CASE WHEN is_active IS DISTINCT FROM ? THEN clock_timestamp() ELSE updated_at END", active).
		Where("id = ?", id).
		Returning("is_active, updated_at").
		Scan(ctx, &state.IsActive, &state.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		if active {
			return AccessTokenActiveState{}, errorx.ErrNotFound
		}
		return AccessTokenActiveState{IsActive: false}, nil
	}
	if err != nil {
		return AccessTokenActiveState{}, errorx.HandleDBError(err, nil)
	}
	return state, nil
}

// FindByNsUUID lists namespace keys with bound member display fields in one query.
func (s *accessTokenStoreImpl) FindByNsUUID(ctx context.Context, nsUUID string, app string) ([]AccessToken, error) {
	var tokens []AccessToken
	err := s.db.Operator.Core.
		NewSelect().
		Model(&tokens).
		Relation("BoundUser", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.Column("uuid", "name", "username")
		}).
		Where("access_token.app = ? and access_token.ns_uuid = ?", app, nsUUID).
		Order("access_token.token_type ASC").
		Order("access_token.id DESC").
		Scan(ctx)
	if err == nil {
		err = decryptAccessTokens(tokens)
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return tokens, nil
}

func builtinKeyQuery(db bun.IDB, nsUUID, app string) *bun.SelectQuery {
	return db.NewSelect().Model((*AccessToken)(nil)).
		Where("app = ? and ns_uuid = ? and token_type = ? and is_active = true", app, nsUUID, types.AccessTokenTypeBuiltIn)
}

// FindBuiltinByNsUUID also finds an expired key so authorized callers can rotate it.
func (s *accessTokenStoreImpl) FindBuiltinByNsUUID(ctx context.Context, nsUUID string, app string) (*AccessToken, error) {
	var token AccessToken
	err := builtinKeyQuery(s.db.Operator.Core, nsUUID, app).Limit(1).Scan(ctx, &token)
	if err == nil {
		err = token.decryptCredentials()
	}
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &token, nil
}

// UpdateToken refreshes a gateway API key and its quota credential copies in
// one transaction. Quotas remain associated through the stable token_id; only
// credential columns are synchronized so concurrent usage, settings and timestamps
// cannot be overwritten by the quota snapshots read during refresh.
func (s *accessTokenStoreImpl) UpdateToken(ctx context.Context, token *AccessToken) error {
	if err := token.prepareCredentialKind(ctx, s.db.Core); err != nil {
		return err
	}
	err := s.db.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if err := token.encryptCredentials(); err != nil {
			return err
		}
		query := tx.NewUpdate().Model(token).WherePK()
		if token.Application == types.AccessTokenAppAIGateway {
			query.Column("token", "token_lookup_hash", "credential_version", "credential_kind", "expired_at", "is_active", "updated_at")
			if token.CredentialKind == "organization-api-key" && token.TokenType == types.AccessTokenTypeBuiltIn {
				// The authenticated organization administrator becomes the new
				// issuer. Encryption and the persisted issuer must change together.
				query.Column("user_id")
			}
			if !token.UpdatedAt.IsZero() {
				query.Where("updated_at = ?", token.UpdatedAt)
			}
		}
		if err := checkAccessTokenWrite(query.Exec(ctx)); err != nil {
			return fmt.Errorf("failed to update access token, err:%w", err)
		}

		// Sync the api_key on quota rows so they stay joined to the refreshed
		// key value. token_id is the stable join key and never changes here.
		var quotas []AccountAccessTokenQuota
		err := tx.NewSelect().Model(&quotas).Where("token_id = ?", token.ID).Scan(ctx)
		if err == nil {
			err = decryptQuotaCredentials(quotas)
		}
		if err == nil {
			for i := range quotas {
				quotas[i].APIKey = token.Token
				if err = quotas[i].encryptCredentials(); err != nil {
					break
				}
				// Persist only credentials, preserving concurrently updated quota
				// business fields and timestamps.
				_, err = tx.NewUpdate().Model(&quotas[i]).
					Column("api_key", "credential_version").
					WherePK().Exec(ctx)
				if err != nil {
					break
				}
			}
		}
		if err != nil {
			return fmt.Errorf("failed to sync api_key on access token quota, err:%w", err)
		}

		return nil
	})
	return accessTokenEditError(err)
}

// prepareCredentialKind persists the personal/organization distinction so later
// membership or namespace changes cannot change the key needed for decryption.
func (t *AccessToken) prepareCredentialKind(ctx context.Context, db bun.IDB) error {
	if t.CredentialKind != "" {
		return nil
	}
	t.CredentialKind = string(t.Application)
	if t.Application != types.AccessTokenAppAIGateway {
		return nil
	}
	t.CredentialKind = "personal-api-key"
	if t.NsUUID == "" {
		return nil
	}
	var ns Namespace
	err := db.NewSelect().Model(&ns).WhereAllWithDeleted().Where("uuid = ?", t.NsUUID).Limit(1).Scan(ctx)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if err == nil && ns.NamespaceType == OrgNamespace {
		t.CredentialKind = "organization-api-key"
	}
	return nil
}

// encryptCredentials prepares storage fields explicitly before a credential write.
// Plaintext remains available in memory for existing callers and create responses.
func (t *AccessToken) encryptCredentials() error {
	if t.Token == "" {
		return nil
	}
	if t.CredentialKind == "" {
		t.CredentialKind = string(t.Application)
	}
	var err error
	t.EncryptedToken, err = encryptStoredCredential(t.Token, CredentialPurposeAccessTokenPrefix+t.CredentialKind, credentialOwner(t.UserID), t.NsUUID)
	if err != nil {
		return err
	}
	t.TokenLookupHash, err = CredentialLookupHash(t.Token)
	if err != nil {
		return err
	}
	t.CredentialVersion = credentialEncryptionVersion
	return nil
}

// decryptCredentials restores stored values explicitly after a successful query.
func (t *AccessToken) decryptCredentials() error {
	var err error
	t.Token, err = decryptStoredCredential(t.EncryptedToken, t.CredentialVersion, CredentialPurposeAccessTokenPrefix+t.CredentialKind, credentialOwner(t.UserID), t.NsUUID)
	return err
}

// decryptAccessTokens restores credentials in the rows loaded by an explicit store query.
func decryptAccessTokens(rows []AccessToken) error {
	for i := range rows {
		if err := rows[i].decryptCredentials(); err != nil {
			return err
		}
	}
	return nil
}
