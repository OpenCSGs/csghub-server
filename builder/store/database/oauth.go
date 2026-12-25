package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type OAuthClient struct {
	bun.BaseModel    `bun:"table:oauth_clients"`
	ID               int64    `bun:",pk,autoincrement" json:"id"`
	ClientID         string   `bun:",notnull,unique" json:"client_id"`
	Name             string   `bun:",notnull" json:"name"`
	ClientType       string   `bun:",notnull,default:'public'" json:"client_type"`
	ClientSecretHash string   `bun:",nullzero" json:"-"`
	RedirectURIs     []string `bun:"redirect_uris,type:jsonb,notnull,default:'[]'" json:"redirect_uris"`
	AllowedScopes    []string `bun:"allowed_scopes,type:jsonb,notnull,default:'[]'" json:"allowed_scopes"`
	// Omit default:true on the runtime model so Bun never turns Go bool zero-value false into SQL DEFAULT;
	// schema default true is enforced by the migration and component layer.
	IsActive bool `bun:",notnull" json:"is_active"`
	times
}

type OAuthSession struct {
	bun.BaseModel `bun:"table:oauth_sessions"`
	ID            string    `bun:",pk" json:"id"`
	UserUUID      string    `bun:",notnull" json:"user_uuid"`
	ClientID      string    `bun:",notnull" json:"client_id"`
	NamespaceUUID string    `bun:",nullzero" json:"namespace_uuid,omitempty"`
	Scopes        string    `bun:",notnull,default:'*'" json:"scopes"`
	Resource      string    `bun:",nullzero" json:"resource,omitempty"`
	Status        string    `bun:",notnull,default:'active'" json:"status"`
	RevokedReason string    `bun:",nullzero" json:"revoked_reason,omitempty"`
	LastUsedAt    time.Time `bun:",nullzero" json:"last_used_at,omitempty"`
	ExpiresAt     time.Time `bun:",notnull" json:"expires_at"`
	times
}

type OAuthRefreshToken struct {
	bun.BaseModel  `bun:"table:oauth_refresh_tokens"`
	ID             int64     `bun:",pk,autoincrement" json:"id"`
	TokenHash      string    `bun:",notnull,unique" json:"-"`
	SessionID      string    `bun:",notnull" json:"session_id"`
	ParentID       int64     `bun:",nullzero" json:"parent_id,omitempty"`
	Status         string    `bun:",notnull,default:'active'" json:"status"`
	RotatedAt      time.Time `bun:",nullzero" json:"rotated_at,omitempty"`
	UsedAt         time.Time `bun:",nullzero" json:"used_at,omitempty"`
	IdempPayload   []byte    `bun:"type:bytea,nullzero" json:"-"`
	IdempExpiresAt time.Time `bun:",nullzero" json:"-"`
	ExpiresAt      time.Time `bun:",notnull" json:"expires_at"`
	CreatedAt      time.Time `bun:",notnull,default:current_timestamp" json:"created_at"`
}

// OAuthRefreshRotationState captures the locked database snapshot for a refresh attempt.
type OAuthRefreshRotationState struct {
	Now                 time.Time
	Session             *OAuthSession
	Token               *OAuthRefreshToken
	LatestActiveTokenID int64
	ChildUsed           bool
}

// OAuthRefreshCommitParams carries the outputs written atomically inside the rotation transaction.
type OAuthRefreshCommitParams struct {
	NewTokenHash   string
	NewExpiresAt   time.Time
	IdempPayload   []byte
	IdempExpiresAt time.Time
}

type OAuthStore interface {
	FindClientByClientID(ctx context.Context, clientID string) (*OAuthClient, error)
	ListClients(ctx context.Context, keyword string, per, page int) ([]OAuthClient, int, error)
	CreateClient(ctx context.Context, client *OAuthClient) error
	UpdateClient(ctx context.Context, client *OAuthClient) error
	UpdateClientSecretHash(ctx context.Context, clientID, secretHash string) error
	CreateSessionWithRefreshToken(ctx context.Context, session *OAuthSession, refresh *OAuthRefreshToken) error
	FindSessionByID(ctx context.Context, sessionID string) (*OAuthSession, error)
	FindRefreshTokenByHash(ctx context.Context, tokenHash string) (*OAuthRefreshToken, error)
	RunRefreshTx(ctx context.Context, tokenHash string, fn func(ctx context.Context, state *OAuthRefreshRotationState, ops OAuthRefreshTxOps) error) error
	RevokeSession(ctx context.Context, sessionID, reason string) (bool, error)
	RevokeUserSessions(ctx context.Context, userUUID, reason string) ([]string, error)
	CleanupExpiredRefreshTokens(ctx context.Context, retention time.Duration) error
}

// OAuthRefreshTxOps exposes the atomic persistence transitions inside a locked refresh transaction.
type OAuthRefreshTxOps interface {
	CommitRotation(ctx context.Context, params OAuthRefreshCommitParams) error
	RevokeSession(ctx context.Context, reason string) error
}

type OAuthStoreImpl struct {
	db *DB
}

func NewOAuthStore() OAuthStore {
	return &OAuthStoreImpl{db: defaultDB}
}

func NewOAuthStoreWithDB(db *DB) OAuthStore {
	return &OAuthStoreImpl{db: db}
}

func (s *OAuthStoreImpl) FindClientByClientID(ctx context.Context, clientID string) (*OAuthClient, error) {
	var client OAuthClient
	err := s.db.Core.NewSelect().Model(&client).Where("client_id = ?", clientID).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &client, nil
}

func (s *OAuthStoreImpl) ListClients(ctx context.Context, keyword string, per, page int) ([]OAuthClient, int, error) {
	if per <= 0 || per > 100 {
		per = 20
	}
	if page <= 0 {
		page = 1
	}
	var clients []OAuthClient
	q := s.db.Core.NewSelect().Model(&clients)
	if kw := strings.TrimSpace(keyword); kw != "" {
		pattern := "%" + strings.ToLower(kw) + "%"
		q = q.Where("LOWER(client_id) LIKE ? OR LOWER(name) LIKE ?", pattern, pattern)
	}
	total, err := q.OrderExpr("id DESC").Limit(per).Offset((page - 1) * per).ScanAndCount(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}
	return clients, total, nil
}

func (s *OAuthStoreImpl) CreateClient(ctx context.Context, client *OAuthClient) error {
	// Explicitly bind is_active so false is always persisted verbatim rather than falling back to column DEFAULT.
	if _, err := s.db.Core.NewInsert().Model(client).Value("is_active", "?", client.IsActive).Exec(ctx); err != nil {
		return errorx.HandleDBError(err, nil)
	}
	return nil
}

func (s *OAuthStoreImpl) UpdateClient(ctx context.Context, client *OAuthClient) error {
	now := time.Now().UTC()
	res, err := s.db.Core.NewUpdate().Model((*OAuthClient)(nil)).
		Set("name = ?", client.Name).
		Set("redirect_uris = ?", client.RedirectURIs).
		Set("allowed_scopes = ?", client.AllowedScopes).
		Set("is_active = ?", client.IsActive).
		Set("updated_at = ?", now).
		Where("client_id = ?", client.ClientID).
		Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, nil)
	}
	if affected, aErr := res.RowsAffected(); aErr == nil && affected == 0 {
		return errorx.ErrDatabaseNoRows
	}
	client.UpdatedAt = now
	return nil
}

func (s *OAuthStoreImpl) UpdateClientSecretHash(ctx context.Context, clientID, secretHash string) error {
	res, err := s.db.Core.NewUpdate().Model((*OAuthClient)(nil)).
		Set("client_secret_hash = ?", secretHash).
		Set("updated_at = ?", time.Now().UTC()).
		Where("client_id = ?", clientID).
		Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, nil)
	}
	if affected, aErr := res.RowsAffected(); aErr == nil && affected == 0 {
		return errorx.ErrDatabaseNoRows
	}
	return nil
}

func (s *OAuthStoreImpl) CreateSessionWithRefreshToken(ctx context.Context, session *OAuthSession, refresh *OAuthRefreshToken) error {
	return s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().Model(session).Exec(ctx); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		if _, err := tx.NewInsert().Model(refresh).Exec(ctx); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		return nil
	})
}

func (s *OAuthStoreImpl) FindSessionByID(ctx context.Context, sessionID string) (*OAuthSession, error) {
	var session OAuthSession
	err := s.db.Core.NewSelect().Model(&session).Where("id = ?", sessionID).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &session, nil
}

func (s *OAuthStoreImpl) FindRefreshTokenByHash(ctx context.Context, tokenHash string) (*OAuthRefreshToken, error) {
	var token OAuthRefreshToken
	err := s.db.Core.NewSelect().Model(&token).Where("token_hash = ?", tokenHash).Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &token, nil
}

func dbCurrentTimestamp(ctx context.Context, tx bun.Tx) (time.Time, error) {
	var now time.Time
	query := "SELECT NOW()"
	if tx.Dialect().Name() == dialect.SQLite {
		query = "SELECT CURRENT_TIMESTAMP"
	}
	if err := tx.NewRaw(query).Scan(ctx, &now); err != nil {
		return time.Time{}, err
	}
	return now.UTC(), nil
}

type oauthRefreshTxOps struct {
	tx      bun.Tx
	session *OAuthSession
	token   *OAuthRefreshToken
	now     time.Time
}

func (o *oauthRefreshTxOps) CommitRotation(ctx context.Context, params OAuthRefreshCommitParams) error {
	res, err := o.tx.NewUpdate().Model((*OAuthRefreshToken)(nil)).
		Set("status = ?", types.OAuthRefreshTokenStatusRotated).
		Set("rotated_at = ?", o.now).
		Set("used_at = ?", o.now).
		Set("idemp_payload = ?", params.IdempPayload).
		Set("idemp_expires_at = ?", params.IdempExpiresAt).
		Where("id = ? AND status = ?", o.token.ID, types.OAuthRefreshTokenStatusActive).
		Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, nil)
	}
	if affected, err := res.RowsAffected(); err == nil && affected != 1 {
		return errors.New("refresh token is no longer active")
	}
	if o.token.ParentID > 0 {
		if _, err := o.tx.NewUpdate().Model((*OAuthRefreshToken)(nil)).
			Set("idemp_payload = NULL").
			Set("idemp_expires_at = NULL").
			Where("id = ?", o.token.ParentID).
			Exec(ctx); err != nil {
			return errorx.HandleDBError(err, nil)
		}
	}
	nextToken := &OAuthRefreshToken{
		TokenHash: params.NewTokenHash,
		SessionID: o.session.ID,
		ParentID:  o.token.ID,
		Status:    types.OAuthRefreshTokenStatusActive,
		ExpiresAt: params.NewExpiresAt,
		CreatedAt: o.now,
	}
	if _, err := o.tx.NewInsert().Model(nextToken).Exec(ctx); err != nil {
		return errorx.HandleDBError(err, nil)
	}
	if _, err := o.tx.NewUpdate().Model((*OAuthSession)(nil)).
		Set("last_used_at = ?", o.now).
		Set("updated_at = ?", o.now).
		Where("id = ?", o.session.ID).
		Exec(ctx); err != nil {
		return errorx.HandleDBError(err, nil)
	}
	return nil
}

func (o *oauthRefreshTxOps) RevokeSession(ctx context.Context, reason string) error {
	return revokeOAuthSessionInTx(ctx, o.tx, o.session.ID, reason, o.now)
}

func (s *OAuthStoreImpl) RunRefreshTx(ctx context.Context, tokenHash string, fn func(ctx context.Context, state *OAuthRefreshRotationState, ops OAuthRefreshTxOps) error) error {
	return s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		var token OAuthRefreshToken
		if err := tx.NewSelect().Model(&token).Where("token_hash = ?", tokenHash).Scan(ctx); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		var session OAuthSession
		sessionQuery := tx.NewSelect().Model(&session).Where("id = ?", token.SessionID)
		if tx.Dialect().Name() != dialect.SQLite {
			sessionQuery = sessionQuery.For("UPDATE")
		}
		if err := sessionQuery.Scan(ctx); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		// Reload token after acquiring session row lock so concurrent rotation state is visible.
		if err := tx.NewSelect().Model(&token).Where("id = ?", token.ID).Scan(ctx); err != nil {
			return errorx.HandleDBError(err, nil)
		}
		now, err := dbCurrentTimestamp(ctx, tx)
		if err != nil {
			return fmt.Errorf("read database timestamp: %w", err)
		}
		state := &OAuthRefreshRotationState{
			Now:     now,
			Session: &session,
			Token:   &token,
		}
		if token.Status == types.OAuthRefreshTokenStatusRotated {
			var child OAuthRefreshToken
			err := tx.NewSelect().Model(&child).
				Where("session_id = ? AND parent_id = ?", session.ID, token.ID).
				OrderExpr("id DESC").
				Limit(1).
				Scan(ctx)
			if err == nil {
				if child.Status == types.OAuthRefreshTokenStatusActive {
					state.LatestActiveTokenID = child.ID
				} else {
					state.ChildUsed = true
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return errorx.HandleDBError(err, nil)
			}
		}
		ops := &oauthRefreshTxOps{tx: tx, session: &session, token: &token, now: now}
		return fn(ctx, state, ops)
	})
}

func (s *OAuthStoreImpl) RevokeSession(ctx context.Context, sessionID, reason string) (bool, error) {
	var existed bool
	err := s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		var session OAuthSession
		q := tx.NewSelect().Model(&session).Where("id = ?", sessionID)
		if tx.Dialect().Name() != dialect.SQLite {
			q = q.For("UPDATE")
		}
		if err := q.Scan(ctx); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return errorx.HandleDBError(err, nil)
		}
		existed = true
		now, err := dbCurrentTimestamp(ctx, tx)
		if err != nil {
			return fmt.Errorf("read database timestamp: %w", err)
		}
		return revokeOAuthSessionInTx(ctx, tx, sessionID, reason, now)
	})
	return existed, err
}

func (s *OAuthStoreImpl) RevokeUserSessions(ctx context.Context, userUUID, reason string) ([]string, error) {
	var sessionIDs []string
	err := s.db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		var err error
		sessionIDs, err = revokeUserOAuthSessionsInTx(ctx, tx, userUUID, reason)
		return err
	})
	return sessionIDs, err
}

func (s *OAuthStoreImpl) CleanupExpiredRefreshTokens(ctx context.Context, retention time.Duration) error {
	now := time.Now().UTC()
	if _, err := s.db.Core.NewUpdate().Model((*OAuthRefreshToken)(nil)).
		Set("idemp_payload = NULL").
		Set("idemp_expires_at = NULL").
		Where("idemp_payload IS NOT NULL AND idemp_expires_at < ?", now).
		Exec(ctx); err != nil {
		return errorx.HandleDBError(err, nil)
	}
	cutoff := now.Add(-retention)
	if _, err := s.db.Core.NewDelete().Model((*OAuthRefreshToken)(nil)).
		Where("expires_at < ? OR (status = ? AND created_at < ?)", cutoff, types.OAuthRefreshTokenStatusRevoked, cutoff).
		Exec(ctx); err != nil {
		return errorx.HandleDBError(err, nil)
	}
	return nil
}

func revokeOAuthSessionInTx(ctx context.Context, tx bun.Tx, sessionID, reason string, now time.Time) error {
	if _, err := tx.NewUpdate().Model((*OAuthSession)(nil)).
		Set("status = ?", types.OAuthSessionStatusRevoked).
		Set("revoked_reason = ?", reason).
		Set("updated_at = ?", now).
		Where("id = ?", sessionID).
		Exec(ctx); err != nil {
		return errorx.HandleDBError(err, nil)
	}
	if _, err := tx.NewUpdate().Model((*OAuthRefreshToken)(nil)).
		Set("status = ?", types.OAuthRefreshTokenStatusRevoked).
		Set("idemp_payload = NULL").
		Set("idemp_expires_at = NULL").
		Where("session_id = ?", sessionID).
		Exec(ctx); err != nil {
		return errorx.HandleDBError(err, nil)
	}
	return nil
}

// revokeUserOAuthSessionsInTx locks oauth_sessions before oauth_refresh_tokens
// to match RunRefreshTx and revokeOAuthSessionInTx lock order and prevent PostgreSQL deadlocks.
func revokeUserOAuthSessionsInTx(ctx context.Context, tx bun.Tx, userUUID, reason string) ([]string, error) {
	if userUUID == "" {
		return nil, nil
	}
	var sessionIDs []string
	if _, err := tx.NewUpdate().Model((*OAuthSession)(nil)).
		Set("status = ?", types.OAuthSessionStatusRevoked).
		Set("revoked_reason = ?", reason).
		Set("updated_at = CURRENT_TIMESTAMP").
		Where("user_uuid = ? AND status = ?", userUUID, types.OAuthSessionStatusActive).
		Returning("id").
		Exec(ctx, &sessionIDs); err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	if len(sessionIDs) == 0 {
		return nil, nil
	}
	if _, err := tx.NewUpdate().Model((*OAuthRefreshToken)(nil)).
		Set("status = ?", types.OAuthRefreshTokenStatusRevoked).
		Set("idemp_payload = NULL").
		Set("idemp_expires_at = NULL").
		Where("session_id IN (?)", bun.In(sessionIDs)).
		Exec(ctx); err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return sessionIDs, nil
}
