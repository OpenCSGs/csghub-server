package migrations

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/uptrace/bun"
)

// init registers a one-time, resumable user namespace association migration.
// Stop business writes before running it. Each batch commits independently;
// committed batches survive interruptions.
func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		// Add the column before data work; this statement commits independently.
		if _, err := db.ExecContext(ctx, `ALTER TABLE users ADD COLUMN IF NOT EXISTS namespace_id BIGINT NOT NULL DEFAULT 0`); err != nil {
			return err
		}

		// Build indexes with business writes stopped; each statement commits independently.
		if _, err := db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_users_namespace_id ON users (namespace_id) WHERE namespace_id > 0`); err != nil {
			return fmt.Errorf("create namespace association index idx_users_namespace_id: %w", err)
		}
		if _, err := db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_organizations_namespace_id ON organizations (namespace_id) WHERE namespace_id > 0`); err != nil {
			return fmt.Errorf("create namespace association index idx_organizations_namespace_id: %w", err)
		}
		if _, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_namespaces_association_owner ON namespaces (user_id, (deleted_at IS NOT NULL), id) WHERE namespace_type = 'user'`); err != nil {
			return fmt.Errorf("create namespace association index idx_namespaces_association_owner: %w", err)
		}
		if _, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_namespaces_association_path ON namespaces (lower(path), namespace_type, (deleted_at IS NOT NULL), id)`); err != nil {
			return fmt.Errorf("create namespace association index idx_namespaces_association_path: %w", err)
		}

		// Bound memory and transaction size for the batch backfill.
		const batchSize = 1000
		// userRow contains the user fields needed for matching.
		// Path is normalized by PostgreSQL LOWER, preserving database case semantics.
		type userRow struct {
			ID, NamespaceID int64
			Path            string
		}

		// candidate summarizes a group without loading every duplicate.
		// A count other than one is rejected before any binding is written.
		type candidate struct {
			ID, Count, UserID int64
			Path              string
		}

		// Read and commit one user batch at a time; organization links are already stored.
		for cursor := int64(0); ; {
			var users []userRow
			err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
				if _, err := tx.ExecContext(ctx, "SET LOCAL lock_timeout = '5s'"); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, "SET LOCAL statement_timeout = '60s'"); err != nil {
					return err
				}
				if err := tx.NewRaw(`SELECT id, namespace_id, lower(username) AS path
                        FROM users WHERE id > ? ORDER BY id LIMIT ?`,
					cursor, batchSize).Scan(ctx, &users); err != nil {
					return err
				}
				if len(users) == 0 {
					return nil
				}

				// Match existing IDs first, then personal ownership, then paths.
				// Include soft-deleted rows without changing their deletion state.
				// Grouped queries load candidates for the entire batch at once.
				var unbound []int64
				for _, entity := range users {
					if entity.NamespaceID < 0 {
						return fmt.Errorf("negative namespace associations: user id=%d", entity.ID)
					}
					if entity.NamespaceID == 0 {
						unbound = append(unbound, entity.ID)
					}
				}
				owned := make(map[int64]candidate)
				if len(unbound) > 0 {
					var matches []candidate
					if err := tx.NewRaw(`SELECT user_id, MIN(id) AS id, COUNT(*) AS count
            FROM namespaces WHERE namespace_type = 'user' AND user_id IN (?)
            GROUP BY user_id`, bun.In(unbound)).Scan(ctx, &matches); err != nil {
						return err
					}
					for _, match := range matches {
						owned[match.UserID] = match
					}
				}
				var paths []string
				for _, entity := range users {
					if entity.NamespaceID == 0 && owned[entity.ID].Count == 0 {
						paths = append(paths, entity.Path)
					}
				}
				named := make(map[string]candidate)
				if len(paths) > 0 {
					var matches []candidate
					if err := tx.NewRaw(`SELECT lower(path) AS path, MIN(id) AS id, COUNT(*) AS count
            FROM namespaces WHERE namespace_type = 'user' AND lower(path) IN (?)
            GROUP BY lower(path)`, bun.In(paths)).Scan(ctx, &matches); err != nil {
						return err
					}
					for _, match := range matches {
						named[match.Path] = match
					}
				}
				for i, entity := range users {
					if entity.NamespaceID != 0 {
						continue
					}
					match := owned[entity.ID]
					if match.Count == 0 {
						match = named[entity.Path]
					}
					if match.Count != 1 {
						return fmt.Errorf("missing or ambiguous namespace associations: user id=%d candidates=%d", entity.ID, match.Count)
					}
					users[i].NamespaceID = match.ID
				}

				// Validate every selected target before writing this batch.
				type target struct {
					ID, UserID int64
					Kind       string
				}
				ids := make([]int64, len(users))
				for i, entity := range users {
					ids[i] = entity.NamespaceID
				}
				var targets []target
				if err := tx.NewRaw(`SELECT id, user_id, namespace_type AS kind
        FROM namespaces WHERE id IN (?)`, bun.In(ids)).Scan(ctx, &targets); err != nil {
					return err
				}
				byID := make(map[int64]target, len(targets))
				for _, ns := range targets {
					byID[ns.ID] = ns
				}
				owners := make(map[int64]int64, len(ids))
				for _, entity := range users {
					ns, exists := byID[entity.NamespaceID]
					if !exists || ns.ID <= 0 || ns.Kind != "user" ||
						(ns.UserID != 0 && ns.UserID != entity.ID) {
						return fmt.Errorf("missing or conflicting namespace associations: user id=%d namespace_id=%d", entity.ID, entity.NamespaceID)
					}
					if previous, exists := owners[ns.ID]; exists {
						return fmt.Errorf("duplicate namespace associations: namespace_id=%d owners=%d,%d", ns.ID, previous, entity.ID)
					}
					owners[ns.ID] = entity.ID
				}

				// Write the validated batch without overwriting existing links.
				bindings := make([][]int64, len(users))
				for i, entity := range users {
					bindings[i] = []int64{entity.ID, entity.NamespaceID}
				}
				if _, err := tx.NewRaw(`UPDATE namespaces AS n SET user_id = m.entity_id
            FROM (VALUES ?) AS m(entity_id, namespace_id)
            WHERE n.id = m.namespace_id AND n.user_id = 0`, bun.In(bindings)).Exec(ctx); err != nil {
					return err
				}
				_, err := tx.NewRaw(`UPDATE users AS e SET namespace_id = m.namespace_id
        FROM (VALUES ?) AS m(entity_id, namespace_id)
        WHERE e.id = m.entity_id AND e.namespace_id = 0`, bun.In(bindings)).Exec(ctx)
				return err
			})
			if err != nil {
				return fmt.Errorf("namespace associations users after id=%d: %w", cursor, err)
			}
			if len(users) == 0 {
				break
			}
			cursor = users[len(users)-1].ID
			slog.InfoContext(ctx, "namespace association batch committed", "through_id", cursor)
		}
		return nil
	}, func(ctx context.Context, db *bun.DB) error {
		// Remove schema additions; existing organization bindings remain unchanged.
		if _, err := db.ExecContext(ctx, `DROP INDEX IF EXISTS idx_users_namespace_id`); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, `DROP INDEX IF EXISTS idx_organizations_namespace_id`); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, `DROP INDEX IF EXISTS idx_namespaces_association_owner`); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, `DROP INDEX IF EXISTS idx_namespaces_association_path`); err != nil {
			return err
		}
		_, err := db.ExecContext(ctx, `ALTER TABLE users DROP COLUMN IF EXISTS namespace_id`)
		return err
	})
}
