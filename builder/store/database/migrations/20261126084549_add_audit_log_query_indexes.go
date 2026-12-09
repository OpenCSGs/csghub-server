package migrations

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/uptrace/bun"
)

type auditQueryIndex struct{ name, definition string }

var auditQueryIndexes = []auditQueryIndex{
	{"idx_audit_logs_created_id", "USING btree (created_at DESC, id DESC)"},
	{"idx_audit_logs_table_created_id", "USING btree (table_name, created_at DESC, id DESC)"},
	{"idx_audit_logs_table_action_created_id", "USING btree (table_name, action, created_at DESC, id DESC)"},
	{"idx_audit_logs_user_name_trgm", "USING gin (lower(user_name) gin_trgm_ops)"},
}

type auditIndexTable struct {
	Schema string
	Name   string
	Kind   string
}

func init() { Migrations.MustRegister(addAuditQueryIndexes, dropAuditQueryIndexes) }

// Go migrations are not wrapped in a transaction: CONCURRENTLY requires this.
func addAuditQueryIndexes(ctx context.Context, db *bun.DB) error {
	if _, err := db.ExecContext(ctx, "CREATE EXTENSION IF NOT EXISTS pg_trgm"); err != nil {
		return err
	}
	tables, err := auditIndexRoots(ctx, db, false)
	if err != nil {
		return err
	}
	for _, table := range tables {
		for _, index := range auditQueryIndexes {
			if _, err := ensureAuditQueryIndex(ctx, db, table, index); err != nil {
				return fmt.Errorf("index audit table %s.%s: %w", table.Schema, table.Name, err)
			}
		}
	}
	return nil
}

func auditIndexRoots(ctx context.Context, db *bun.DB, includeBackup bool) ([]auditIndexTable, error) {
	var tables []auditIndexTable
	err := db.NewRaw(`SELECT n.nspname AS schema, c.relname AS name, c.relkind::text AS kind
 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='public' AND (c.relname IN ('audit_logs','audit_logs_partitioned') OR (? AND c.relname IN ('audit_logs_back','audit_logs_failed_partitioned'))) AND c.relkind IN ('r','p') ORDER BY c.relname`, includeBackup).Scan(ctx, &tables)
	return tables, err
}

func auditIndexChildren(ctx context.Context, db *bun.DB, table auditIndexTable) ([]auditIndexTable, error) {
	var tables []auditIndexTable
	err := db.NewRaw(`SELECT n.nspname AS schema, c.relname AS name, c.relkind::text AS kind
 FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE h.inhparent=to_regclass(?) ORDER BY n.nspname,c.relname`, table.Schema+"."+table.Name).Scan(ctx, &tables)
	return tables, err
}

func auditQueryIndexName(table auditIndexTable, index auditQueryIndex) string {
	if table.Schema == "public" && table.Name == "audit_logs" {
		return index.name
	}
	return auditQueryHashedIndexName(table, index)
}

func auditQueryHashedIndexName(table auditIndexTable, index auditQueryIndex) string {
	// Stable bounded identifiers avoid PostgreSQL's 63-byte truncation collisions.
	return fmt.Sprintf("%s_%x", index.name, sha256.Sum256([]byte(table.Schema+"."+table.Name)))[:len(index.name)+17]
}

type auditIndexState struct {
	Name  string
	Valid bool
}

// Relation ownership survives ALTER TABLE RENAME. Names alone do not: after
// cutover the original fixed names still belong to audit_logs_back.
func ownedAuditQueryIndexes(ctx context.Context, db *bun.DB, table auditIndexTable, index auditQueryIndex) ([]auditIndexState, error) {
	var indexes []auditIndexState
	err := db.NewRaw(`SELECT c.relname AS name, i.indisvalid AS valid
 FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
 WHERE i.indrelid=to_regclass(?) AND c.relname ~ ? ORDER BY c.relname`,
		table.Schema+"."+table.Name, "^"+index.name+"(_[0-9a-f]{16})?$").Scan(ctx, &indexes)
	return indexes, err
}

func resolveAuditQueryIndex(ctx context.Context, db *bun.DB, table auditIndexTable, index auditQueryIndex) (auditIndexState, bool, error) {
	indexes, err := ownedAuditQueryIndexes(ctx, db, table, index)
	if err != nil {
		return auditIndexState{}, false, err
	}
	if len(indexes) > 1 {
		return auditIndexState{}, false, fmt.Errorf("multiple managed indexes for %s on %s.%s", index.name, table.Schema, table.Name)
	}
	if len(indexes) == 1 {
		return indexes[0], true, nil
	}
	name := auditQueryIndexName(table, index)
	for attempt := 0; attempt < 2; attempt++ {
		var occupied bool
		if err := db.NewRaw(`SELECT to_regclass(?) IS NOT NULL`, table.Schema+"."+name).Scan(ctx, &occupied); err != nil {
			return auditIndexState{}, false, err
		}
		if !occupied {
			return auditIndexState{Name: name}, false, nil
		}
		// A fixed name can belong to the pre-cutover backup. Never drop that index.
		name = auditQueryHashedIndexName(table, index)
	}
	return auditIndexState{}, false, fmt.Errorf("audit index name collision on %s.%s", table.Schema, table.Name)
}

func ensureAuditQueryIndex(ctx context.Context, db *bun.DB, table auditIndexTable, index auditQueryIndex) (string, error) {
	state, exists, err := resolveAuditQueryIndex(ctx, db, table, index)
	if err != nil {
		return "", err
	}
	if state.Valid {
		return state.Name, nil
	}
	qualified := table.Schema + "." + state.Name
	if table.Kind != "p" {
		if exists {
			if _, err := db.NewRaw(`DROP INDEX CONCURRENTLY ?`, bun.Ident(qualified)).Exec(ctx); err != nil {
				return "", err
			}
		}
		_, err := db.NewRaw(`CREATE INDEX CONCURRENTLY ? ON ? `+index.definition, bun.Ident(state.Name), bun.Ident(table.Schema+"."+table.Name)).Exec(ctx)
		return state.Name, err
	}
	if !exists {
		if _, err := db.NewRaw(`CREATE INDEX ? ON ONLY ? `+index.definition, bun.Ident(state.Name), bun.Ident(table.Schema+"."+table.Name)).Exec(ctx); err != nil {
			return "", err
		}
	}
	if err := attachAuditQueryPartitions(ctx, db, table, index, state.Name); err != nil {
		return "", err
	}
	return state.Name, nil
}

func attachAuditQueryPartitions(ctx context.Context, db *bun.DB, table auditIndexTable, index auditQueryIndex, name string) error {
	qualified := table.Schema + "." + name
	children, err := auditIndexChildren(ctx, db, table)
	if err != nil {
		return err
	}
	for _, child := range children {
		var attached bool
		if err := db.NewRaw(`SELECT EXISTS (SELECT 1 FROM pg_inherits h JOIN pg_index i ON i.indexrelid=h.inhrelid WHERE h.inhparent=to_regclass(?) AND i.indrelid=to_regclass(?) AND i.indisvalid)`, qualified, child.Schema+"."+child.Name).Scan(ctx, &attached); err != nil {
			return err
		}
		if attached {
			continue
		}
		childName, err := ensureAuditQueryIndex(ctx, db, child, index)
		if err != nil {
			return err
		}
		if _, err := db.NewRaw(`ALTER INDEX ? ATTACH PARTITION ?`, bun.Ident(qualified), bun.Ident(child.Schema+"."+childName)).Exec(ctx); err != nil {
			return err
		}
	}
	if len(children) == 0 {
		if _, err := db.NewRaw(`DROP INDEX ?`, bun.Ident(qualified)).Exec(ctx); err != nil {
			return err
		}
		_, err = db.NewRaw(`CREATE INDEX ? ON ? `+index.definition, bun.Ident(name), bun.Ident(table.Schema+"."+table.Name)).Exec(ctx)
		return err
	}
	var valid bool
	if err := db.NewRaw(`SELECT indisvalid FROM pg_index WHERE indexrelid=to_regclass(?)`, qualified).Scan(ctx, &valid); err != nil {
		return err
	}
	if !valid {
		return fmt.Errorf("index %s remains invalid; retry migration after partition changes settle", qualified)
	}
	return nil
}

func dropAuditQueryIndexes(ctx context.Context, db *bun.DB) error {
	tables, err := auditIndexRoots(ctx, db, true)
	if err != nil {
		return err
	}
	for _, table := range tables {
		for _, index := range auditQueryIndexes {
			if err := dropAuditQueryIndex(ctx, db, table, index); err != nil {
				return err
			}
		}
	}
	// pg_trgm may be used by other features; never remove the shared extension.
	return nil
}

func dropAuditQueryIndex(ctx context.Context, db *bun.DB, table auditIndexTable, index auditQueryIndex) error {
	command := "DROP INDEX CONCURRENTLY IF EXISTS ?"
	if table.Kind == "p" {
		command = "DROP INDEX IF EXISTS ?"
	}
	indexes, err := ownedAuditQueryIndexes(ctx, db, table, index)
	if err != nil {
		return err
	}
	for _, owned := range indexes {
		if _, err := db.NewRaw(command, bun.Ident(table.Schema+"."+owned.Name)).Exec(ctx); err != nil {
			return err
		}
	}
	if table.Kind != "p" {
		return nil
	}
	children, err := auditIndexChildren(ctx, db, table)
	if err != nil {
		return err
	}
	// Also remove standalone child indexes left by an interrupted up migration.
	for _, child := range children {
		if err := dropAuditQueryIndex(ctx, db, child, index); err != nil {
			return err
		}
	}
	return nil
}
