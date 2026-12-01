package migrations

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// FederationSite represents a federation site
//
// The table is created in CE, EE and SaaS so the edition-scoped column
// migrations that alter it have their prerequisite in every edition. The
// federation feature code using this schema remains SaaS-only.
// Keep the _saas file name: bun records migrations by name and renaming would
// re-run this migration on existing SaaS databases.
type FederationSite struct {
	ID               int64     `bun:",pk,autoincrement" json:"id"`
	SiteID           string    `bun:",notnull,unique" json:"site_id"`
	Type             string    `bun:",notnull,default:'site'" json:"type"`
	Name             string    `bun:",notnull" json:"name"`
	Description      string    `bun:",nullzero" json:"description"`
	Logo             string    `bun:",nullzero" json:"logo"`
	BaseURL          string    `bun:",notnull" json:"base_url"`
	AuthURL          string    `bun:",notnull" json:"auth_url"`
	OAuthProviderURL string    `bun:",nullzero" json:"oauth_provider_url"`
	ClientID         string    `bun:",nullzero" json:"client_id"`
	ClientSecret     string    `bun:",nullzero" json:"client_secret"`
	Scopes           []string  `bun:",array" json:"scopes"`
	OwnerOrg         string    `bun:",nullzero" json:"owner_org"`
	Status           string    `bun:",notnull,default:'active'" json:"status"`
	CreatedAt        time.Time `bun:",notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt        time.Time `bun:",notnull,default:current_timestamp" json:"updated_at"`
}

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return createTables(ctx, db,
			FederationSite{},
		)
	}, func(ctx context.Context, db *bun.DB) error {
		return dropTables(ctx, db,
			FederationSite{},
		)
	})
}
