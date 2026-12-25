package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// init copies legacy asset/resource_price grants to accounting/resource_price
// (preserving legacy rows for zero-downtime rolling upgrades while old replicas
// drain; new replicas normalize asset/resource_price in listings, accept it for
// accounting/resource_price checks, and dual-write it on custom role saves)
// and grants the single accounting/resource_price permission to built-in infra_admin.
func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			// Copy existing custom/stored asset/resource_price grants idempotently
			// without deleting legacy rows so already-running old pods keep serving
			// requests during rolling deployment.
			if _, err := tx.ExecContext(ctx, `INSERT INTO admin_role_permissions (role_code, permission_code, created_at)
				SELECT role_code, 'accounting/resource_price', created_at
				FROM admin_role_permissions
				WHERE permission_code = 'asset/resource_price'
				ON CONFLICT (role_code, permission_code) DO NOTHING`); err != nil {
				return fmt.Errorf("copy asset/resource_price grants to accounting/resource_price: %w", err)
			}
			// Grant the single resource price permission to built-in infra_admin if present.
			if _, err := tx.ExecContext(ctx, `INSERT INTO admin_role_permissions (role_code, permission_code, created_at)
				SELECT role_code, 'accounting/resource_price', CURRENT_TIMESTAMP
				FROM roles
				WHERE role_code = 'infra_admin' AND is_builtin = TRUE
				ON CONFLICT (role_code, permission_code) DO NOTHING`); err != nil {
				return fmt.Errorf("grant accounting/resource_price to infra_admin: %w", err)
			}
			return nil
		})
	}, func(ctx context.Context, db *bun.DB) error {
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			// Restore any newly created non-infra_admin accounting/resource_price grants
			// to asset/resource_price. Any pre-existing asset/resource_price row (including
			// one manually granted to infra_admin before upgrade) was kept intact by Up.
			if _, err := tx.ExecContext(ctx, `INSERT INTO admin_role_permissions (role_code, permission_code, created_at)
				SELECT role_code, 'asset/resource_price', created_at
				FROM admin_role_permissions
				WHERE permission_code = 'accounting/resource_price'
				  AND role_code NOT IN (SELECT role_code FROM roles WHERE role_code = 'infra_admin' AND is_builtin = TRUE)
				ON CONFLICT (role_code, permission_code) DO NOTHING`); err != nil {
				return fmt.Errorf("restore asset/resource_price grants: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM admin_role_permissions
				WHERE permission_code = 'accounting/resource_price'`); err != nil {
				return fmt.Errorf("delete accounting/resource_price grants: %w", err)
			}
			return nil
		})
	})
}
