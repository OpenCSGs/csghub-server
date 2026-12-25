package migrations

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/uptrace/bun"

	"opencsg.com/csghub-server/builder/store/database"
)

// This migration normalizes every CSGHub managed absolute-instant column to
// `timestamp without time zone` holding the UTC wall clock of the instant, as
// described in docs/agent/utc-timestamps.md.
//
// It is discovery driven because installations disagree about the current type
// of the same logical column: tables created by a Go migration through Bun
// received `timestamptz`, while hand written SQL migrations created plain
// `timestamp` columns. The migration converts whatever it finds, records the
// exact prior definition of every column it touched, and restores that
// definition on rollback.
const (
	// utcColumnConversionsTable records one row per normalized column. It is
	// both the retry journal (state=pending) and the input for Down.
	utcColumnConversionsTable = "utc_timestamp_column_conversions"
	// utcSavedViewsTable keeps dependent view definitions while their base
	// column is converted, so a retry can always restore them.
	utcSavedViewsTable = "utc_timestamp_saved_views"

	utcTimestampTargetType  = "timestamp without time zone"
	utcTimestampDefaultExpr = database.UTCNowDefaultSQL
	utcLockTimeout          = "3s"
)

// utcTimestampExcludedTables are tables whose schema is owned by an upstream
// project (River queue, OpenFGA). They keep their upstream types on every
// installation so that editions and deployment shapes stay identical.
var utcTimestampExcludedTables = map[string]struct{}{
	// OpenFGA storage schema (created by 20260812185410_create_openfga_schema).
	"assertion":           {},
	"authorization_model": {},
	"changelog":           {},
	"store":               {},
	"tuple":               {},
}

// utcTimestampHypertableTables are TimescaleDB hypertables. A hypertable's
// time-dimension column cannot be retyped in place, so the whole table keeps its
// upstream types. The exclusion is applied on every installation, with or
// without the extension, so all deployment shapes converge on the same catalog;
// TestUTCTimestampHypertablesAreExcluded keeps the list in sync with the
// create_hypertable calls in this package.
var utcTimestampHypertableTables = map[string]struct{}{
	"aigateway_metrics_minute":  {},
	"aigateway_metrics_events":  {},
	"aigateway_security_events": {},
}

// utcTimestampExcludedTablePrefixes are table name prefixes owned by another
// project.
var utcTimestampExcludedTablePrefixes = []string{"river_"}

// utcTimestampBookkeepingTables are created by this migration and must never be
// treated as conversion candidates.
var utcTimestampBookkeepingTables = map[string]struct{}{
	utcColumnConversionsTable: {},
	utcSavedViewsTable:        {},
}

// utcColumnTarget is one column discovered by the migration.
type utcColumnTarget struct {
	Schema       string
	Table        string
	Column       string
	DataType     string
	DefaultExpr  string
	NeedsType    bool
	NeedsDefault bool
}

// utcColumnRecord is a persisted row of utcColumnConversionsTable.
type utcColumnRecord struct {
	Schema          string `bun:"schema_name"`
	Table           string `bun:"table_name"`
	Column          string `bun:"column_name"`
	OriginalType    string `bun:"original_type"`
	OriginalDefault string `bun:"original_default"`
}

// utcViewRef identifies a view or materialized view that depends on a target
// column.
type utcViewRef struct {
	OID    int64  `bun:"oid"`
	Schema string `bun:"schema_name"`
	Name   string `bun:"view_name"`
	Kind   string `bun:"relkind"`
}

// utcSavedView is a persisted view definition.
type utcSavedView struct {
	Schema     string   `bun:"schema_name"`
	Name       string   `bun:"view_name"`
	Kind       string   `bun:"relkind"`
	Definition string   `bun:"definition"`
	Owner      string   `bun:"owner_name"`
	IndexDefs  []string `bun:"index_defs,array"`
	GrantDefs  []string `bun:"grant_defs,array"`
	RelOptions []string `bun:"reloptions,array"`
	// Populated is false for a materialized view created WITH NO DATA, which must
	// be recreated without an expensive, unrequested full build.
	Populated bool `bun:"populated"`
}

var utcIndexNamePattern = regexp.MustCompile(`(?i)^CREATE (?:UNIQUE )?INDEX (\S+) ON `)

func init() {
	Migrations.MustRegister(normalizeTimestampsToUTCUp, normalizeTimestampsToUTCDown)
}

// ResumeUTCTimestamps repairs installations where the migration was marked
// applied before conversion finished. The caller must hold the migration lock.
func ResumeUTCTimestamps(ctx context.Context, db *bun.DB) error {
	var applied bool
	if err := db.NewRaw("SELECT EXISTS (SELECT 1 FROM bun_migrations WHERE name = '20261215083528')").Scan(ctx, &applied); err != nil {
		return fmt.Errorf("check UTC migration history: %w", err)
	}
	if !applied {
		return fmt.Errorf("migration 20261215083528 is pending, run migration migrate")
	}
	return normalizeTimestampsToUTCUp(ctx, db)
}

// Repair leftovers from a pre-atomic run before attempting new changes.
func normalizeTimestampsToUTCUp(ctx context.Context, db *bun.DB) error {
	if err := ensureUTCTimestampBookkeeping(ctx, db); err != nil {
		return err
	}
	if err := repairUTCDependencies(ctx, db); err != nil {
		return err
	}
	if err := assertNoUTCTimestampArrays(ctx, db); err != nil {
		return err
	}
	targets, err := discoverUTCTimestampColumns(ctx, db)
	if err != nil {
		return err
	}
	if err := recordUTCTimestampColumns(ctx, db, targets); err != nil {
		return err
	}
	records, err := loadUTCPendingColumns(ctx, db)
	if err != nil {
		return err
	}
	return applyUTCTables(ctx, db, records, false)
}

func normalizeTimestampsToUTCDown(ctx context.Context, db *bun.DB) error {
	exists, err := utcTableExists(ctx, db, utcColumnConversionsTable)
	if err != nil || !exists {
		return err
	}
	if err := repairUTCDependencies(ctx, db); err != nil {
		return err
	}
	records, err := loadUTCConvertedColumns(ctx, db)
	if err != nil {
		return err
	}
	return applyUTCTables(ctx, db, records, true)
}

// ensureUTCTimestampBookkeeping creates the two bookkeeping tables. Both use
// time zone independent types so the migration never targets them.
func ensureUTCTimestampBookkeeping(ctx context.Context, db *bun.DB) error {
	statements := []string{
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %[1]s (
				id bigserial PRIMARY KEY,
				schema_name text NOT NULL,
				table_name text NOT NULL,
				column_name text NOT NULL,
				original_type text NOT NULL DEFAULT '',
				original_default text NOT NULL DEFAULT '',
				state text NOT NULL DEFAULT 'pending',
				created_at timestamp NOT NULL DEFAULT %[3]s,
				converted_at timestamp,
				CONSTRAINT %[1]s_key UNIQUE (schema_name, table_name, column_name),
				CONSTRAINT %[1]s_state_check CHECK (state IN ('pending', 'converted'))
			)`, utcColumnConversionsTable, utcSavedViewsTable, utcTimestampDefaultExpr),
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %[1]s (
				id bigserial PRIMARY KEY,
				schema_name text NOT NULL,
				view_name text NOT NULL,
				relkind text NOT NULL,
				definition text NOT NULL,
				owner_name text NOT NULL DEFAULT '',
				index_defs text[] NOT NULL DEFAULT '{}'::text[],
				grant_defs text[] NOT NULL DEFAULT '{}'::text[],
				reloptions text[] NOT NULL DEFAULT '{}'::text[],
				populated boolean NOT NULL DEFAULT true,
				created_at timestamp NOT NULL DEFAULT %[2]s,
				CONSTRAINT %[1]s_key UNIQUE (schema_name, view_name)
			)`, utcSavedViewsTable, utcTimestampDefaultExpr),
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("create UTC timestamp bookkeeping: %w", err)
		}
	}
	return nil
}

// assertNoUTCTimestampArrays rejects zone-carrying timestamp arrays. The
// conversion expression AT TIME ZONE is not defined for arrays, and silently
// leaving them behind would make a converted installation disagree with a fresh
// install, whose dialect creates TIMESTAMP[]. No such column exists today, so a
// clear failure is better than an invisible divergence.
func assertNoUTCTimestampArrays(ctx context.Context, db *bun.DB) error {
	const query = `
		SELECT n.nspname AS schema_name, c.relname AS table_name, a.attname AS column_name
		FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema()
		  AND c.relkind IN ('r', 'p')
		  AND NOT c.relispartition
		  AND a.attnum > 0
		  AND NOT a.attisdropped
		  AND a.atttypid = 'timestamptz[]'::regtype
		ORDER BY n.nspname, c.relname, a.attname`
	var rows []struct {
		Schema string `bun:"schema_name"`
		Table  string `bun:"table_name"`
		Column string `bun:"column_name"`
	}
	if err := db.NewRaw(query).Scan(ctx, &rows); err != nil {
		return fmt.Errorf("discover timestamp array columns: %w", err)
	}
	managed := make([]string, 0, len(rows))
	for _, row := range rows {
		if utcTimestampTableExcluded(row.Table) {
			continue
		}
		managed = append(managed, row.Schema+"."+row.Table+"."+row.Column)
	}
	if len(managed) > 0 {
		return fmt.Errorf(
			"timestamp with time zone array columns are not supported and must be converted manually before this migration: %s",
			strings.Join(managed, ", "),
		)
	}
	return nil
}

// discoverUTCTimestampColumns returns the columns that still need normalization
// in the current schema.
func discoverUTCTimestampColumns(ctx context.Context, db *bun.DB) ([]utcColumnTarget, error) {
	const query = `
		SELECT n.nspname,
		       c.relname,
		       a.attname,
		       format_type(a.atttypid, a.atttypmod) AS data_type,
		       coalesce(pg_get_expr(d.adbin, d.adrelid), '') AS default_expr
		FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE n.nspname = current_schema()
		  AND c.relkind IN ('r', 'p')
		  AND NOT c.relispartition
		  AND a.attnum > 0
		  AND NOT a.attisdropped
		  AND a.attgenerated = ''
		  AND a.attndims = 0
		  AND NOT EXISTS (
		        SELECT 1 FROM pg_partitioned_table pt
		        WHERE pt.partrelid = c.oid AND a.attnum = ANY (pt.partattrs)
		  )
		  AND (
		        a.atttypid = 'timestamptz'::regtype
		     OR (a.atttypid = 'timestamp'::regtype AND d.adbin IS NOT NULL)
		  )
		ORDER BY n.nspname, c.relname, a.attname`

	var rows []struct {
		Schema   string `bun:"nspname"`
		Table    string `bun:"relname"`
		Column   string `bun:"attname"`
		DataType string `bun:"data_type"`
		Default  string `bun:"default_expr"`
	}
	if err := db.NewRaw(query).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("discover timestamp columns: %w", err)
	}

	targets := make([]utcColumnTarget, 0, len(rows))
	for _, row := range rows {
		if utcTimestampTableExcluded(row.Table) {
			continue
		}
		target := utcColumnTarget{

			Schema:      row.Schema,
			Table:       row.Table,
			Column:      row.Column,
			DataType:    row.DataType,
			DefaultExpr: row.Default,
		}
		target.NeedsType = utcTypeHasTimeZone(row.DataType)
		target.NeedsDefault = utcDefaultNeedsUTC(row.Default)
		if !target.NeedsType && !target.NeedsDefault {
			continue
		}
		targets = append(targets, target)
	}
	return targets, nil
}

// Record discovery in one round trip. A retry preserves the original definitions.
func recordUTCTimestampColumns(ctx context.Context, db *bun.DB, targets []utcColumnTarget) error {
	if len(targets) == 0 {
		return nil
	}
	rows := make([][]string, 0, len(targets))
	for _, t := range targets {
		rows = append(rows, []string{t.Schema, t.Table, t.Column, t.DataType, t.DefaultExpr, "pending"})
	}
	_, err := db.ExecContext(ctx, `INSERT INTO utc_timestamp_column_conversions
 (schema_name,table_name,column_name,original_type,original_default,state) VALUES ?
 ON CONFLICT (schema_name,table_name,column_name) DO UPDATE SET state='pending', converted_at=NULL`, bun.In(rows))
	if err != nil {
		return fmt.Errorf("record timestamp columns: %w", err)
	}
	return nil
}

// loadUTCPendingColumns returns the journal entries that still need work.
func loadUTCPendingColumns(ctx context.Context, db *bun.DB) ([]utcColumnRecord, error) {
	const query = `
		SELECT schema_name, table_name, column_name, original_type, original_default
		FROM %s
		WHERE state = 'pending'
		ORDER BY schema_name, table_name, id`
	var records []utcColumnRecord
	if err := db.NewRaw(fmt.Sprintf(query, utcColumnConversionsTable)).Scan(ctx, &records); err != nil {
		return nil, fmt.Errorf("load pending timestamp columns: %w", err)
	}
	return records, nil
}

// loadUTCConvertedColumns returns every journal entry, newest first, so Down
// restores in reverse order.
func loadUTCConvertedColumns(ctx context.Context, db *bun.DB) ([]utcColumnRecord, error) {
	const query = `
		SELECT schema_name, table_name, column_name, original_type, original_default
		FROM %s
		ORDER BY schema_name DESC, table_name DESC, id DESC`
	var records []utcColumnRecord
	if err := db.NewRaw(fmt.Sprintf(query, utcColumnConversionsTable)).Scan(ctx, &records); err != nil {
		return nil, fmt.Errorf("load converted timestamp columns: %w", err)
	}
	return records, nil
}

// utcTypeHasTimeZone reports whether a PostgreSQL formatted type carries a time
// zone.
func utcTypeHasTimeZone(dataType string) bool {
	normalized := strings.ToLower(strings.TrimSpace(dataType))
	return strings.Contains(normalized, "with time zone") || strings.Contains(normalized, "timestamptz")
}

// utcDefaultNeedsUTC reports whether a default expression is a session dependent
// current-time expression. The rule is shared with the UTC dialect so fresh DDL
// and converted columns produce the same default.
func utcDefaultNeedsUTC(expression string) bool {
	_, ok := database.UTCTimestampDefaultSQL(expression)
	return ok
}

// utcTimestampTableExcluded reports whether a table's schema is owned by another
// project or by TimescaleDB and must keep its upstream column types.
func utcTimestampTableExcluded(table string) bool {
	if _, ok := utcTimestampBookkeepingTables[table]; ok {
		return true
	}
	if _, ok := utcTimestampExcludedTables[table]; ok {
		return true
	}
	if _, ok := utcTimestampHypertableTables[table]; ok {
		return true
	}
	for _, prefix := range utcTimestampExcludedTablePrefixes {
		if strings.HasPrefix(table, prefix) {
			return true
		}
	}
	return false
}

// utcQuoteIdent quotes a PostgreSQL identifier.
func utcQuoteIdent(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

// utcQualifiedName quotes a schema qualified relation name.
func utcQualifiedName(schema, name string) string {
	return utcQuoteIdent(schema) + "." + utcQuoteIdent(name)
}

func utcTableExists(ctx context.Context, db *bun.DB, table string) (bool, error) {
	var exists bool
	if err := db.NewRaw("SELECT to_regclass(?) IS NOT NULL", table).Scan(ctx, &exists); err != nil {
		return false, fmt.Errorf("check table %s: %w", table, err)
	}
	return exists, nil
}
