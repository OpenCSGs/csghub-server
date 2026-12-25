package migrations

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

type OAuthClient struct {
	bun.BaseModel    `bun:"table:oauth_clients"`
	ID               int64    `bun:",pk,autoincrement"`
	ClientID         string   `bun:",notnull,unique"`
	Name             string   `bun:",notnull"`
	ClientType       string   `bun:",notnull,default:'public'"`
	ClientSecretHash string   `bun:",nullzero"`
	RedirectURIs     []string `bun:"redirect_uris,type:jsonb,notnull,default:'[]'"`
	AllowedScopes    []string `bun:"allowed_scopes,type:jsonb,notnull,default:'[]'"`
	IsActive         bool     `bun:",notnull,default:true"`
	times
}

type OAuthSession struct {
	bun.BaseModel `bun:"table:oauth_sessions"`
	ID            string    `bun:",pk"`
	UserUUID      string    `bun:",notnull"`
	ClientID      string    `bun:",notnull"`
	NamespaceUUID string    `bun:",nullzero"`
	Scopes        string    `bun:",notnull,default:'*'"`
	Resource      string    `bun:",nullzero"`
	Status        string    `bun:",notnull,default:'active'"`
	RevokedReason string    `bun:",nullzero"`
	LastUsedAt    time.Time `bun:",nullzero"`
	ExpiresAt     time.Time `bun:",notnull"`
	times
}

type OAuthRefreshToken struct {
	bun.BaseModel  `bun:"table:oauth_refresh_tokens"`
	ID             int64     `bun:",pk,autoincrement"`
	TokenHash      string    `bun:",notnull,unique"`
	SessionID      string    `bun:",notnull"`
	ParentID       int64     `bun:",nullzero"`
	Status         string    `bun:",notnull,default:'active'"`
	RotatedAt      time.Time `bun:",nullzero"`
	UsedAt         time.Time `bun:",nullzero"`
	IdempPayload   []byte    `bun:"type:bytea,nullzero"`
	IdempExpiresAt time.Time `bun:",nullzero"`
	ExpiresAt      time.Time `bun:",notnull"`
	CreatedAt      time.Time `bun:",notnull,default:current_timestamp"`
}

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		if err := createTables(ctx, db, OAuthClient{}, OAuthSession{}, OAuthRefreshToken{}); err != nil {
			return err
		}
		indexes := []string{
			`CREATE INDEX IF NOT EXISTS idx_oauth_sessions_user_status ON oauth_sessions (user_uuid, status)`,
			`CREATE INDEX IF NOT EXISTS idx_oauth_sessions_client_id ON oauth_sessions (client_id)`,
			`CREATE INDEX IF NOT EXISTS idx_oauth_sessions_expires_at ON oauth_sessions (expires_at)`,
			`CREATE INDEX IF NOT EXISTS idx_oauth_refresh_tokens_session_status ON oauth_refresh_tokens (session_id, status)`,
			`CREATE INDEX IF NOT EXISTS idx_oauth_refresh_tokens_expires_at ON oauth_refresh_tokens (expires_at)`,
		}
		for _, stmt := range indexes {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	}, func(ctx context.Context, db *bun.DB) error {
		return dropTables(ctx, db, OAuthRefreshToken{}, OAuthSession{}, OAuthClient{})
	})
}
