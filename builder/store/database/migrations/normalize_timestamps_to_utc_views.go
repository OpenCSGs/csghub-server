package migrations

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/uptrace/bun"
)

// This file contains the dependent-object handling for the timestamp
// normalization migration. PostgreSQL refuses an ALTER COLUMN TYPE while a view
// or rule references the column, so the migration saves every dependent view
// definition (plus its indexes, grants, owner and options), drops the view, and
// recreates it after the columns are converted. DDL and the journal are transactional.
// Legacy backups from interrupted non-atomic conversions are also restored.

// discoverUTCDependentViews returns the transitive closure of views and
// materialized views that depend on one of the given relations.
func discoverUTCDependentViews(ctx context.Context, db bun.IDB, relationOIDs []int64) ([]utcViewRef, error) {
	if len(relationOIDs) == 0 {
		return nil, nil
	}
	const query = `
		SELECT DISTINCT c.oid::int8 AS oid, n.nspname AS schema_name, c.relname AS view_name, c.relkind::text AS relkind
		FROM pg_depend d
		JOIN pg_rewrite rw ON rw.oid = d.objid AND d.classid = 'pg_rewrite'::regclass
		JOIN pg_class c ON c.oid = rw.ev_class
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE d.refclassid = 'pg_class'::regclass AND d.refobjid::int8 IN (?)
		  AND c.relkind IN ('v', 'm')
		  AND c.oid::int8 NOT IN (?)
		ORDER BY schema_name, view_name`

	found := make(map[int64]struct{}, 8)
	var result []utcViewRef
	pending := relationOIDs
	for len(pending) > 0 {
		var rows []utcViewRef
		if err := db.NewRaw(query, bun.In(pending), bun.In(relationOIDs)).Scan(ctx, &rows); err != nil {
			return nil, fmt.Errorf("discover dependent views: %w", err)
		}
		pending = nil
		for _, row := range rows {
			if _, ok := found[row.OID]; ok {
				continue
			}
			found[row.OID] = struct{}{}
			result = append(result, row)
			pending = append(pending, row.OID)
		}
	}
	return result, nil
}

// saveAndDropUTCDependentViews stores the definition of every view that depends
// on one of the given relations. Legacy backups must be restored first.
func saveAndDropUTCDependentViews(ctx context.Context, db bun.Tx, relationOIDs []int64) error {
	views, err := discoverUTCDependentViews(ctx, db, relationOIDs)
	if err != nil {
		return err
	}
	if len(views) == 0 {
		return nil
	}
	for _, view := range views {
		definition, err := readUTCSavedView(ctx, db, view)
		if err != nil {
			return err
		}
		if err := insertUTCSavedView(ctx, db, definition); err != nil {
			return err
		}
	}
	// Drop children first. A view can also reference an ancestor directly,
	// so reverse discovery order alone is not sufficient for every graph.
	slices.Reverse(views)
	return applyUTCViews(ctx, db, views, "2BP01", dropUTCView)
}

// applyUTCViews retries only dependency errors. A nested Bun transaction
// isolates each attempt with a savepoint so a PostgreSQL statement error
// cannot poison the enclosing table conversion. Each pass must make progress.
func applyUTCViews[T any](ctx context.Context, tx bun.Tx, remaining []T, retryState string, apply func(context.Context, bun.IDB, T) error) error {
	for len(remaining) > 0 {
		var blocked []T
		var lastErr error
		for _, view := range remaining {
			err := tx.RunInTx(ctx, nil, func(ctx context.Context, sp bun.Tx) error {
				return apply(ctx, sp, view)
			})
			if err == nil {
				continue
			}
			var pgErr interface{ SQLState() string }
			if !errors.As(err, &pgErr) || pgErr.SQLState() != retryState {
				return err
			}
			lastErr = err
			blocked = append(blocked, view)
		}
		if len(blocked) == len(remaining) {
			return lastErr
		}
		remaining = blocked
	}
	return nil
}

// loadUTCSavedViews reads pending definitions in a deterministic order.
func loadUTCSavedViews(ctx context.Context, db bun.IDB) ([]utcSavedView, error) {
	const query = `
		SELECT schema_name, view_name, relkind, definition, owner_name, index_defs, grant_defs, reloptions, populated
		FROM %s
		ORDER BY schema_name, view_name`
	var rows []utcSavedView
	if err := db.NewRaw(fmt.Sprintf(query, utcSavedViewsTable)).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("load saved views: %w", err)
	}
	return rows, nil
}

// readUTCSavedView captures everything needed to recreate one view.
func readUTCSavedView(ctx context.Context, db bun.IDB, view utcViewRef) (utcSavedView, error) {
	const query = `
		SELECT c.relkind::text AS relkind,
           (EXISTS (SELECT FROM pg_trigger WHERE tgrelid = c.oid)
            OR EXISTS (SELECT FROM pg_rewrite WHERE ev_class = c.oid AND rulename <> '_RETURN')
            OR EXISTS (SELECT FROM pg_attribute WHERE attrelid = c.oid AND (attacl IS NOT NULL OR atthasdef))
           ) AS unsupported,
		       pg_get_viewdef(c.oid, true) AS definition,
		       coalesce(pg_get_userbyid(c.relowner), '') AS owner_name,
		       coalesce(c.reloptions, '{}'::text[]) AS reloptions,
		       c.relispopulated AS populated,
		       coalesce((
		           SELECT array_agg(pg_get_indexdef(i.indexrelid) ORDER BY i.indexrelid)
		           FROM pg_index i
		           WHERE i.indrelid = c.oid
		       ), '{}'::text[]) AS index_defs,
		       coalesce((
		           SELECT array_agg(format(
		                     'GRANT %s ON %I.%I TO %s%s',
		                     a.privilege_type,
		                     n.nspname,
		                     c.relname,
		                     CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE quote_ident(pg_get_userbyid(a.grantee)) END,
		                     CASE WHEN a.is_grantable THEN ' WITH GRANT OPTION' ELSE '' END
		                  ) ORDER BY a.grantee, a.privilege_type)
		           FROM aclexplode(c.relacl) AS a
		       ), '{}'::text[]) AS grant_defs
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.oid = ?`

	var rows []struct {
		Unsupported bool     `bun:"unsupported"`
		Kind        string   `bun:"relkind"`
		Definition  string   `bun:"definition"`
		Owner       string   `bun:"owner_name"`
		RelOptions  []string `bun:"reloptions,array"`
		IndexDefs   []string `bun:"index_defs,array"`
		GrantDefs   []string `bun:"grant_defs,array"`
		Populated   bool     `bun:"populated"`
	}
	if err := db.NewRaw(query, view.OID).Scan(ctx, &rows); err != nil {
		return utcSavedView{}, fmt.Errorf("read view %s.%s: %w", view.Schema, view.Name, err)
	}
	if len(rows) == 0 {
		return utcSavedView{}, fmt.Errorf("read view %s.%s: view disappeared", view.Schema, view.Name)
	}
	row := rows[0]
	if row.Unsupported {
		return utcSavedView{}, fmt.Errorf("cannot safely recreate view %s.%s with triggers, custom rules, column privileges or defaults", view.Schema, view.Name)
	}
	return utcSavedView{
		Schema:     view.Schema,
		Name:       view.Name,
		Kind:       row.Kind,
		Definition: row.Definition,
		Owner:      row.Owner,
		IndexDefs:  row.IndexDefs,
		GrantDefs:  row.GrantDefs,
		RelOptions: row.RelOptions,
		Populated:  row.Populated,
	}, nil
}

func insertUTCSavedView(ctx context.Context, db bun.IDB, view utcSavedView) error {
	const query = `
		INSERT INTO %s (schema_name, view_name, relkind, definition, owner_name, index_defs, grant_defs, reloptions, populated)
		VALUES (?, ?, ?, ?, ?, ?::text[], ?::text[], ?::text[], ?)`
	if _, err := db.ExecContext(ctx, fmt.Sprintf(query, utcSavedViewsTable),
		view.Schema, view.Name, view.Kind, view.Definition, view.Owner,
		utcTextArrayLiteral(view.IndexDefs), utcTextArrayLiteral(view.GrantDefs), utcTextArrayLiteral(view.RelOptions),
		view.Populated,
	); err != nil {
		return fmt.Errorf("save view %s.%s: %w", view.Schema, view.Name, err)
	}
	return nil
}

func dropUTCView(ctx context.Context, db bun.IDB, view utcViewRef) error {
	kind := "VIEW"
	if view.Kind == "m" {
		kind = "MATERIALIZED VIEW"
	}
	statement := fmt.Sprintf("DROP %s %s RESTRICT", kind, utcQualifiedName(view.Schema, view.Name))
	if _, err := db.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("drop dependent %s %s.%s: %w", kind, view.Schema, view.Name, err)
	}
	return nil
}

// restoreUTCDependentViews recreates every saved view. Creation order is
// resolved by retrying: a view that still misses a dependency is deferred to the
// next pass, and the loop stops when a full pass makes no progress.
func restoreUTCDependentViews(ctx context.Context, db bun.Tx) error {
	saved, err := loadUTCSavedViews(ctx, db)
	if err != nil {
		return err
	}
	if err := applyUTCViews(ctx, db, saved, "42P01", createUTCSavedView); err != nil {
		return err
	}

	for _, view := range saved {
		if _, err := db.ExecContext(ctx,
			fmt.Sprintf("DELETE FROM %s WHERE schema_name = ? AND view_name = ?", utcSavedViewsTable),
			view.Schema, view.Name,
		); err != nil {
			return fmt.Errorf("clear saved view %s.%s: %w", view.Schema, view.Name, err)
		}
	}
	return nil
}

// createUTCSavedView recreates one view, its indexes, grants, owner and options.
func createUTCSavedView(ctx context.Context, db bun.IDB, view utcSavedView) error {
	relation := utcQualifiedName(view.Schema, view.Name)
	var existing []utcViewRef
	if err := db.NewRaw("SELECT relkind::text, oid::int8 AS oid FROM pg_class WHERE oid = to_regclass(?)", relation).Scan(ctx, &existing); err != nil {
		return fmt.Errorf("check view %s: %w", relation, err)
	}
	if (view.Kind != "v" && view.Kind != "m") || (len(existing) > 0 && existing[0].Kind != view.Kind) {
		return fmt.Errorf("unexpected relation kind for saved view %s", relation)
	}
	if len(existing) == 0 {
		kind := "VIEW"
		suffix := ""
		if view.Kind == "m" {
			kind = "MATERIALIZED VIEW"
			suffix = " WITH NO DATA"
			if view.Populated {
				suffix = " WITH DATA"
			}
		}
		statement := fmt.Sprintf("CREATE %s %s AS %s%s", kind, relation,
			strings.TrimSuffix(strings.TrimSpace(view.Definition), ";"), suffix)
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("recreate %s: %w", relation, err)
		}
	}
	if view.Kind == "m" {
		if err := createUTCSavedIndexes(ctx, db, view); err != nil {
			return err
		}
	}
	if len(view.RelOptions) > 0 {
		kind := "VIEW"
		if view.Kind == "m" {
			kind = "MATERIALIZED VIEW"
		}
		statement := fmt.Sprintf("ALTER %s %s SET (%s)", kind, relation, strings.Join(view.RelOptions, ", "))
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("restore %s options: %w", relation, err)
		}
	}
	if err := utcRestoreViewOwner(ctx, db, view); err != nil {
		return err
	}
	return restoreUTCViewGrants(ctx, db, view, existing)
}

func restoreUTCViewGrants(ctx context.Context, db bun.IDB, view utcSavedView, existing []utcViewRef) error {
	relation := utcQualifiedName(view.Schema, view.Name)
	if len(existing) == 0 {
		if err := clearUTCViewDefaultGrants(ctx, db, relation); err != nil {
			return err
		}
	}
	for _, grant := range view.GrantDefs {
		if _, err := db.ExecContext(ctx, grant); err != nil {
			return fmt.Errorf("restore grant on %s: %w", relation, err)
		}
	}
	if len(existing) == 0 {
		return nil
	}
	// A previous migration may have committed CREATE before restoring the ACL.
	// Never guess whether an additional grant was inherited or intentional.
	ref := existing[0]
	ref.Schema, ref.Name = view.Schema, view.Name
	current, err := readUTCSavedView(ctx, db, ref)
	if err != nil {
		return err
	}
	for _, grant := range current.GrantDefs {
		if !slices.Contains(view.GrantDefs, grant) {
			return fmt.Errorf("unexpected grant on existing view %s: %s; reconcile privileges before retrying", relation, grant)
		}
	}
	for _, grant := range view.GrantDefs {
		if !slices.Contains(current.GrantDefs, grant) {
			return fmt.Errorf("missing grant on existing view %s: %s", relation, grant)
		}
	}
	return nil
}

// Newly created views inherit today's default grants, including grant options.
// Clear them before replaying the saved ACL. Never revoke on an existing view
// encountered during legacy recovery.
func clearUTCViewDefaultGrants(ctx context.Context, db bun.IDB, relation string) error {
	const query = `
        SELECT DISTINCT CASE WHEN a.grantee = 0 THEN 'PUBLIC'
                             ELSE quote_ident(pg_get_userbyid(a.grantee)) END AS recipient
        FROM pg_class c CROSS JOIN LATERAL aclexplode(c.relacl) a
        WHERE c.oid = to_regclass(?) AND a.grantee <> c.relowner`
	var recipients []string
	if err := db.NewRaw(query, relation).Scan(ctx, &recipients); err != nil {
		return fmt.Errorf("inspect default grants on %s: %w", relation, err)
	}
	for _, recipient := range recipients {
		if _, err := db.ExecContext(ctx, "REVOKE ALL PRIVILEGES ON "+relation+" FROM "+recipient); err != nil {
			return fmt.Errorf("clear default grants on %s for %s: %w", relation, recipient, err)
		}
	}
	return nil
}

func createUTCSavedIndexes(ctx context.Context, db bun.IDB, view utcSavedView) error {
	for _, definition := range view.IndexDefs {
		name := utcIndexName(definition)
		if name == "" {
			return fmt.Errorf("cannot parse saved index for %s.%s", view.Schema, view.Name)
		}
		exists, err := utcRelationExists(ctx, db, utcQuoteIdent(view.Schema)+"."+name)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err := db.ExecContext(ctx, definition); err != nil {
			return fmt.Errorf("recreate index %s: %w", name, err)
		}
	}
	return nil
}

// utcRestoreViewOwner restores the recorded owner when the migration role is not
// already the owner.
func utcRestoreViewOwner(ctx context.Context, db bun.IDB, view utcSavedView) error {
	if view.Owner == "" {
		return nil
	}
	relation := utcQualifiedName(view.Schema, view.Name)
	var owners []string
	if err := db.NewRaw(`
		SELECT coalesce(pg_get_userbyid(c.relowner), '')
		FROM pg_class c
		WHERE c.oid = to_regclass(?)`, relation).Scan(ctx, &owners); err != nil {
		return fmt.Errorf("read owner of %s: %w", relation, err)
	}
	if len(owners) == 0 || owners[0] == "" || owners[0] == view.Owner {
		return nil
	}
	kind := "VIEW"
	if view.Kind == "m" {
		kind = "MATERIALIZED VIEW"
	}
	statement := fmt.Sprintf("ALTER %s %s OWNER TO %s", kind, relation, utcQuoteIdent(view.Owner))
	if _, err := db.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("restore owner of %s: %w", relation, err)
	}
	return nil
}

func utcRelationExists(ctx context.Context, db bun.IDB, relation string) (bool, error) {
	var exists []bool
	if err := db.NewRaw("SELECT to_regclass(?) IS NOT NULL", relation).Scan(ctx, &exists); err != nil {
		return false, fmt.Errorf("check relation %s: %w", relation, err)
	}
	return len(exists) > 0 && exists[0], nil
}

// utcIndexName extracts the index name from a CREATE INDEX statement.
func utcIndexName(definition string) string {
	match := utcIndexNamePattern.FindStringSubmatch(strings.TrimSpace(definition))
	if len(match) != 2 {
		return ""
	}
	return match[1]
}

// utcTextArrayLiteral renders a []string as a PostgreSQL text array literal so
// the value is sent as a string and cast by the statement, independent of how a
// driver encodes []string parameters.
func utcTextArrayLiteral(values []string) string {
	var builder strings.Builder
	builder.WriteString("{")
	for index, value := range values {
		if index > 0 {
			builder.WriteString(",")
		}
		builder.WriteString(`"`)
		value = strings.ReplaceAll(value, `\`, `\\`)
		value = strings.ReplaceAll(value, `"`, `\"`)
		builder.WriteString(value)
		builder.WriteString(`"`)
	}
	builder.WriteString("}")
	return builder.String()
}
