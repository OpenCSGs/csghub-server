package database

import (
	"context"
	"time"

	"opencsg.com/csghub-server/common/errorx"

	"github.com/uptrace/bun"
)

const (
	// FederationOAuthCipherSaltHex is the fixed 32-byte HKDF salt for FedAP OAuth token encryption.
	FederationOAuthCipherSaltHex = "90c949d42f0ce37ca156e21672e6c2a49a57708c44809ca81cf4d4bad31070b2"
	// FederationOAuthCipherInfoPrefix namespaces cryptox key derivation for FedAP OAuth token encryption.
	FederationOAuthCipherInfoPrefix = "fedap/oauth/token/"
)

// FederationAdapterOAuthToken represents a persisted OAuth2 token obtained from a remote federation site's
// Casdoor authorization server. The (UserUUID, SiteID) pair uniquely identifies a token record,
// allowing different users to independently authorize against the same site.
// The access_token and refresh_token fields are stored as cryptox versioned ciphertexts
// scoped by user_uuid and site_id (see fedap/component/oauth_saas.go).
type FederationAdapterOAuthToken struct {
	bun.BaseModel `bun:"table:federation_adapter_oauth_tokens"`
	// Version fences writes from an earlier authorization or refresh, independently of Redis lease ownership.
	Version              int64     `bun:",notnull,default:1" json:"-"`
	ID                   int64     `bun:",pk,autoincrement" json:"id"`
	UserUUID             string    `bun:",notnull" json:"user_uuid"`
	SiteID               string    `bun:",notnull" json:"site_id"`
	AccessToken          string    `bun:",notnull,type:text" json:"access_token"`
	RefreshToken         string    `bun:",nullzero,type:text" json:"refresh_token"`
	TokenType            string    `bun:",notnull" json:"token_type"`
	Sub                  string    `bun:",nullzero,type:text" json:"sub"`
	Name                 string    `bun:",nullzero,type:text" json:"name"`
	PreferredUsername    string    `bun:",nullzero,type:text" json:"preferred_username"`
	Picture              string    `bun:",nullzero,type:text" json:"picture"`
	Scope                string    `bun:",nullzero" json:"scope"`
	Status               int       `bun:",notnull,default:1" json:"status"`
	AccessTokenExpiresAt time.Time `bun:",notnull" json:"access_token_expires_at"`
	CreatedAt            time.Time `bun:",notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt            time.Time `bun:",notnull,default:current_timestamp" json:"updated_at"`
}

// FederationAdapterOAuthTokenStore defines the persistence interface for federation OAuth tokens.
// Each (user_uuid, site_id) pair maps to exactly one token record; Upsert handles both insert and update.
type FederationAdapterOAuthTokenStore interface {
	// Upsert inserts a new token or updates the existing one for the same (user_uuid, site_id).
	Upsert(ctx context.Context, token *FederationAdapterOAuthToken) error
	// UpdateCredentialsIfVersion commits a refresh only if the original row and version still exist.
	UpdateCredentialsIfVersion(ctx context.Context, token *FederationAdapterOAuthToken) (bool, error)
	// UpdateStatusIfVersion changes status only for the authorization snapshot supplied by the caller.
	UpdateStatusIfVersion(ctx context.Context, token *FederationAdapterOAuthToken, status int) (bool, error)
	// GetByUserAndSite retrieves the token record for the given user and site.
	// Returns ErrDatabaseNoRows (wrapped via HandleDBError) if no record exists.
	GetByUserAndSite(ctx context.Context, userUUID, siteID string) (*FederationAdapterOAuthToken, error)
	// ListByUser returns all token records for the given user.
	ListByUser(ctx context.Context, userUUID string) ([]FederationAdapterOAuthToken, error)
	// UpdateStatusByUserAndSite unconditionally changes status and advances the version.
	// Callers acting on a snapshot must use UpdateStatusIfVersion instead.
	UpdateStatusByUserAndSite(ctx context.Context, userUUID, siteID string, status int) error
	// DeleteByUserAndSite removes the token record for the given user and site.
	DeleteByUserAndSite(ctx context.Context, userUUID, siteID string) error
}

// federationAdapterOAuthTokenStoreImpl is the bun-based implementation of FederationAdapterOAuthTokenStore.
type federationAdapterOAuthTokenStoreImpl struct {
	db *DB
}

// NewFederationAdapterOAuthTokenStore returns a FederationAdapterOAuthTokenStore backed by the default database connection.
func NewFederationAdapterOAuthTokenStore() FederationAdapterOAuthTokenStore {
	return &federationAdapterOAuthTokenStoreImpl{db: defaultDB}
}

// NewFederationAdapterOAuthTokenStoreWithDB returns a FederationAdapterOAuthTokenStore backed by the given database connection.
// This is primarily used in tests to inject a test database.
func NewFederationAdapterOAuthTokenStoreWithDB(db *DB) FederationAdapterOAuthTokenStore {
	return &federationAdapterOAuthTokenStoreImpl{db: db}
}

// Upsert inserts a new token record or updates the existing record with the same (user_uuid, site_id).
// Every replacement advances Version; timestamps are not used as concurrency guards.
func (s *federationAdapterOAuthTokenStoreImpl) Upsert(ctx context.Context, token *FederationAdapterOAuthToken) error {
	token.UpdatedAt = time.Now()
	token.Version = 1
	_, err := s.db.Core.NewInsert().
		Model(token).
		On("CONFLICT (user_uuid, site_id) DO UPDATE").
		Set("version = ?TableAlias.version + 1").
		Set("access_token = EXCLUDED.access_token").
		Set("refresh_token = EXCLUDED.refresh_token").
		Set("token_type = EXCLUDED.token_type").
		Set("sub = EXCLUDED.sub").
		Set("name = EXCLUDED.name").
		Set("preferred_username = EXCLUDED.preferred_username").
		Set("picture = EXCLUDED.picture").
		Set("scope = EXCLUDED.scope").
		Set("status = EXCLUDED.status").
		Set("access_token_expires_at = EXCLUDED.access_token_expires_at").
		Set("updated_at = EXCLUDED.updated_at").
		Returning("id, version").
		Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

// GetByUserAndSite retrieves the OAuth token record for the specified user and site.
func (s *federationAdapterOAuthTokenStoreImpl) GetByUserAndSite(ctx context.Context, userUUID, siteID string) (*FederationAdapterOAuthToken, error) {
	token := new(FederationAdapterOAuthToken)
	err := s.db.Core.NewSelect().Model(token).
		Where("user_uuid = ?", userUUID).
		Where("site_id = ?", siteID).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return token, nil
}

// ListByUser returns all OAuth token records for the given user.
func (s *federationAdapterOAuthTokenStoreImpl) ListByUser(ctx context.Context, userUUID string) ([]FederationAdapterOAuthToken, error) {
	var tokens []FederationAdapterOAuthToken
	err := s.db.Core.NewSelect().
		Model(&tokens).
		Where("user_uuid = ?", userUUID).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}

	return tokens, nil
}

// UpdateStatusByUserAndSite performs an unconditional status replacement and fences older snapshots.
func (s *federationAdapterOAuthTokenStoreImpl) UpdateStatusByUserAndSite(ctx context.Context, userUUID, siteID string, status int) error {
	_, err := s.db.Core.NewUpdate().
		Model((*FederationAdapterOAuthToken)(nil)).
		Set("status = ?", status).
		Set("version = version + 1").
		Set("updated_at = ?", time.Now()).
		Where("user_uuid = ?", userUUID).
		Where("site_id = ?", siteID).
		Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

// DeleteByUserAndSite removes the OAuth token record for the specified user and site.
func (s *federationAdapterOAuthTokenStoreImpl) DeleteByUserAndSite(ctx context.Context, userUUID, siteID string) error {
	_, err := s.db.Core.NewDelete().Model((*FederationAdapterOAuthToken)(nil)).
		Where("user_uuid = ?", userUUID).
		Where("site_id = ?", siteID).
		Exec(ctx)
	return errorx.HandleDBError(err, nil)
}

// versionedOAuthUpdate fences both refresh and status writes by row identity and version.
// Checking ID also prevents a deleted and recreated authorization from matching an old snapshot.
func (s *federationAdapterOAuthTokenStoreImpl) versionedOAuthUpdate(token *FederationAdapterOAuthToken) *bun.UpdateQuery {
	return s.db.Core.NewUpdate().Model((*FederationAdapterOAuthToken)(nil)).
		Set("version = version + 1").
		Set("updated_at = ?", time.Now()).
		Where("id = ?", token.ID).
		Where("user_uuid = ?", token.UserUUID).
		Where("site_id = ?", token.SiteID).
		Where("version = ?", token.Version)
}

// UpdateCredentialsIfVersion never inserts a missing record or overwrites newer authorization metadata.
func (s *federationAdapterOAuthTokenStoreImpl) UpdateCredentialsIfVersion(ctx context.Context, token *FederationAdapterOAuthToken) (bool, error) {
	result, err := s.versionedOAuthUpdate(token).
		Set("access_token = ?", token.AccessToken).
		Set("refresh_token = ?", token.RefreshToken).
		Set("token_type = ?", token.TokenType).
		Set("access_token_expires_at = ?", token.AccessTokenExpiresAt).
		Set("status = ?", token.Status).
		Exec(ctx)
	if err != nil {
		return false, errorx.HandleDBError(err, nil)
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

// UpdateStatusIfVersion prevents an old refresh failure or revocation from changing a newer grant.
func (s *federationAdapterOAuthTokenStoreImpl) UpdateStatusIfVersion(ctx context.Context, token *FederationAdapterOAuthToken, status int) (bool, error) {
	result, err := s.versionedOAuthUpdate(token).Set("status = ?", status).Exec(ctx)
	if err != nil {
		return false, errorx.HandleDBError(err, nil)
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}
