package migrations

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// FederationAdapterOAuthToken defines the schema for the federation_adapter_oauth_tokens table.
// This table stores OAuth2 tokens obtained from remote federation sites' Casdoor servers.
// The (user_uuid, site_id) pair uniquely identifies a token record, supporting multiple
// users authorizing against the same site independently.
// The access_token and refresh_token are stored encrypted (AES-256-GCM) using
// per-user/site keys derived from Config.Credential.MasterKeyBase64.
// The table is created in CE, EE and SaaS so edition-scoped column migrations
// have their prerequisite; the feature code using it remains SaaS-only.
// Keep the _saas file name: bun records migrations by name and renaming would
// re-run this migration on existing SaaS databases.
type FederationAdapterOAuthToken struct {
	bun.BaseModel        `bun:"table:federation_adapter_oauth_tokens"`
	ID                   int64     `bun:",pk,autoincrement"`
	UserUUID             string    `bun:",notnull"`
	SiteID               string    `bun:",notnull"`
	AccessToken          string    `bun:",notnull,type:text"`
	RefreshToken         string    `bun:",nullzero,type:text"`
	TokenType            string    `bun:",notnull"`
	Sub                  string    `bun:",nullzero,type:text"`
	Name                 string    `bun:",nullzero,type:text"`
	PreferredUsername    string    `bun:",nullzero,type:text"`
	Picture              string    `bun:",nullzero,type:text"`
	Scope                string    `bun:",nullzero"`
	Status               int       `bun:",notnull,default:1"`
	AccessTokenExpiresAt time.Time `bun:",notnull"`
	CreatedAt            time.Time `bun:",notnull,default:current_timestamp"`
	UpdatedAt            time.Time `bun:",notnull,default:current_timestamp"`
}

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		if err := createTables(ctx, db, FederationAdapterOAuthToken{}); err != nil {
			return err
		}
		// unique index on (user_uuid, site_id)
		_, err := db.NewCreateIndex().
			Model((*FederationAdapterOAuthToken)(nil)).
			Index("idx_federation_adapter_oauth_tokens_user_site").
			Column("user_uuid", "site_id").
			Unique().
			IfNotExists().
			Exec(ctx)
		return err
	}, func(ctx context.Context, db *bun.DB) error {
		return dropTables(ctx, db, FederationAdapterOAuthToken{})
	})
}
