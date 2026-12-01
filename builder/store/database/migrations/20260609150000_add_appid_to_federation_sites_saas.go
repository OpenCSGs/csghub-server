package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/uptrace/bun"
)

// federationSitesScopesTypeQuery reports the PostgreSQL type of
// federation_sites.scopes so the rollback can skip an already converted column.
// to_regclass resolves the relation through search_path, exactly like the
// unqualified ALTER TABLE statements below, so the probe never inspects a
// different schema than the one the DDL modifies. A missing relation or column
// yields no rows.
const federationSitesScopesTypeQuery = `SELECT format_type(a.atttypid, a.atttypmod) FROM pg_attribute a WHERE a.attrelid = to_regclass('federation_sites') AND a.attname = 'scopes' AND a.attnum > 0 AND NOT a.attisdropped`

// isFederationSitesScopesTextArray reports whether format_type already
// returned a text[] spelling, so the rollback can skip a conversion that would
// otherwise fail.
func isFederationSitesScopesTextArray(dataType string) bool {
	switch dataType {
	case "text[]", "ARRAY", "_text":
		return true
	default:
		return false
	}
}

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		// Add app_id column
		_, err := db.ExecContext(ctx, `ALTER TABLE federation_sites ADD COLUMN IF NOT EXISTS app_id TEXT`)
		if err != nil {
			return err
		}

		// Change scopes from text[] to jsonb to support structured OAuthScope objects
		_, err = db.ExecContext(ctx, `ALTER TABLE federation_sites ALTER COLUMN scopes TYPE jsonb USING CASE WHEN scopes IS NULL THEN '[]'::jsonb ELSE array_to_json(scopes)::jsonb END`)
		if err != nil {
			return err
		}

		return nil
	}, func(ctx context.Context, db *bun.DB) error {
		// Bun runs Go migrations outside a transaction, so a timeout between
		// statements would leave the column converted while the migration stays
		// applied. Keep the whole rollback atomic so a retry starts from jsonb.
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			var scopesDataType string
			err := tx.QueryRowContext(ctx, federationSitesScopesTypeQuery).Scan(&scopesDataType)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				// Neither the relation nor the column resolves through
				// search_path, so there is nothing to convert. The IF EXISTS
				// drops below still clean up any leftovers.
			case err != nil:
				return fmt.Errorf("inspecting federation_sites.scopes type: %w", err)
			case !isFederationSitesScopesTextArray(scopesDataType):
				if err := revertFederationSitesScopesToTextArray(ctx, tx); err != nil {
					return err
				}
			}

			if _, err := tx.ExecContext(ctx, `ALTER TABLE federation_sites DROP COLUMN IF EXISTS scopes_text`); err != nil {
				return err
			}

			// Drop app_id column
			_, err = tx.ExecContext(ctx, `ALTER TABLE federation_sites DROP COLUMN IF EXISTS app_id`)
			return err
		})
	})
}

// revertFederationSitesScopesToTextArray converts jsonb scopes back to text[].
// PostgreSQL rejects a subquery inside ALTER COLUMN ... TYPE ... USING, so the
// values are staged in a temporary column and the type change references only
// that column. It is skipped when scopes is no longer jsonb, which keeps a
// partially applied rollback retryable.
func revertFederationSitesScopesToTextArray(ctx context.Context, tx bun.Tx) error {
	if _, err := tx.ExecContext(ctx, `ALTER TABLE federation_sites ADD COLUMN IF NOT EXISTS scopes_text text[]`); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `UPDATE federation_sites SET scopes_text = CASE WHEN scopes IS NULL THEN ARRAY[]::text[] ELSE ARRAY(SELECT jsonb_array_elements_text(scopes)) END`); err != nil {
		return err
	}

	_, err := tx.ExecContext(ctx, `ALTER TABLE federation_sites ALTER COLUMN scopes TYPE text[] USING scopes_text`)
	return err
}
