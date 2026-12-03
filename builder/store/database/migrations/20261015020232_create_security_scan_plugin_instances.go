package migrations

import (
	"context"

	"github.com/uptrace/bun"
)

type SecurityScanPluginInstance struct {
	bun.BaseModel    `bun:"table:security_scan_plugin_instances"`
	ID               int64  `bun:",pk,autoincrement"`
	Name             string `bun:",notnull,unique"`
	Version          string `bun:",notnull"`
	PackageDigest    string `bun:",notnull"`
	InstallSource    string `bun:",notnull"`
	Verification     string `bun:",notnull"`
	ConfigJSON       string `bun:"type:jsonb,notnull"`
	Enabled          bool   `bun:",notnull,default:false"`
	ConfigVersion    int64  `bun:",notnull,default:1"`
	ProtocolVersion  string `bun:",notnull"`
	CapabilitiesJSON string `bun:"type:jsonb,notnull"`
	times
}

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return createTables(ctx, db, SecurityScanPluginInstance{})
	}, func(ctx context.Context, db *bun.DB) error {
		return dropTables(ctx, db, SecurityScanPluginInstance{})
	})
}
