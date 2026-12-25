package migrations

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
)

// Pin the cast in both directions. With UTC, PostgreSQL 12+ can use its
// binary-compatible cast instead of rewriting each row via a timezone function.
func utcTransaction(ctx context.Context, db *bun.DB, fn func(context.Context, bun.Tx) error) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		for _, stmt := range []string{"SET LOCAL lock_timeout = '" + utcLockTimeout + "'", "SET LOCAL TIME ZONE 'UTC'"} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("configure timestamp migration: %w", err)
			}
		}
		return fn(ctx, tx)
	})
}

func repairUTCDependencies(ctx context.Context, db *bun.DB) error {
	if err := utcTransaction(ctx, db, restoreUTCDependentViews); err != nil {
		return err
	}
	return utcTransaction(ctx, db, func(ctx context.Context, tx bun.Tx) error {
		return ensureUTCMirrorScheduleIndex(ctx, tx)
	})
}

// Both journal queries order by schema and table, including rows from earlier attempts.
func applyUTCTables(ctx context.Context, db *bun.DB, records []utcColumnRecord, down bool) error {
	for len(records) > 0 {
		first := records[0]
		n := 1
		for n < len(records) && records[n].Schema == first.Schema && records[n].Table == first.Table {
			n++
		}
		batch := utcTableBatch{relation: utcQualifiedName(first.Schema, first.Table), records: records[:n], down: down}
		started := time.Now()
		err := utcTransaction(ctx, db, batch.apply)
		slog.Info("UTC timestamp migration", "table", batch.relation, "columns", n, "rollback", down, "elapsed", time.Since(started), "error", err)
		if err != nil {
			return fmt.Errorf("normalize timestamps on %s: %w", batch.relation, err)
		}
		records = records[n:]
	}
	return nil
}

type utcTableBatch struct {
	relation string
	records  []utcColumnRecord
	down     bool
}

type utcColumnState struct {
	OID      int64  `bun:"oid"`
	Name     string `bun:"attname"`
	DataType string `bun:"data_type"`
	Default  string `bun:"default_expr"`
}

type utcAlterPlan struct {
	oid         int64
	typeChanges []string
	clauses     []string
}

func (b utcTableBatch) apply(ctx context.Context, tx bun.Tx) error {
	names := make([]string, 0, len(b.records))
	for _, r := range b.records {
		names = append(names, r.Column)
	}
	plan, err := b.plan(ctx, tx, names)
	if err != nil {
		return err
	}
	if len(plan.clauses) > 0 {
		if err := b.alter(ctx, tx, plan); err != nil {
			return err
		}
	}
	first := b.records[0]
	stmt := "UPDATE utc_timestamp_column_conversions SET state='converted', converted_at=" + utcTimestampDefaultExpr
	if b.down {
		stmt = "DELETE FROM utc_timestamp_column_conversions"
	}
	_, err = tx.ExecContext(ctx, stmt+" WHERE schema_name = ? AND table_name = ? AND column_name IN (?)", first.Schema, first.Table, bun.In(names))
	return err
}

func (b utcTableBatch) plan(ctx context.Context, tx bun.Tx, names []string) (utcAlterPlan, error) {
	var rows []utcColumnState
	err := tx.NewRaw(`SELECT a.attrelid::int8 AS oid, a.attname, format_type(a.atttypid,a.atttypmod) AS data_type,
 coalesce(pg_get_expr(d.adbin,d.adrelid),'') AS default_expr
 FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid=a.attrelid AND d.adnum=a.attnum
 WHERE a.attrelid=to_regclass(?) AND a.attname IN (?) AND a.attnum>0 AND NOT a.attisdropped`, b.relation, bun.In(names)).Scan(ctx, &rows)
	var plan utcAlterPlan
	if err != nil {
		return plan, fmt.Errorf("inspect timestamp columns: %w", err)
	}
	current := make(map[string]utcColumnState, len(rows))
	for _, row := range rows {
		current[row.Name] = row
	}
	for _, record := range b.records {
		if col, ok := current[record.Column]; ok {
			plan.add(col, record, b.down)
		}
	}
	return plan, nil
}

func (p *utcAlterPlan) add(col utcColumnState, r utcColumnRecord, down bool) {
	prefix := "ALTER COLUMN " + utcQuoteIdent(col.Name)
	typ, def := col.DataType, col.Default
	if down {
		typ, def = r.OriginalType, r.OriginalDefault
	} else {
		if utcTypeHasTimeZone(typ) {
			typ = utcTimestampTargetType
		}
		if replacement, ok := database.UTCTimestampDefaultSQL(def); ok {
			def = replacement
		}
	}
	if typ != "" && typ != col.DataType {
		p.oid = col.OID
		p.typeChanges = append(p.typeChanges, col.Name)
		p.clauses = append(p.clauses, prefix+" TYPE "+typ)
	}
	if def != col.Default {
		clause := " DROP DEFAULT"
		if def != "" {
			clause = " SET DEFAULT " + def
		}
		p.clauses = append(p.clauses, prefix+clause)
	}
}

func (b utcTableBatch) alter(ctx context.Context, tx bun.Tx, plan utcAlterPlan) error {
	statement := "ALTER TABLE " + b.relation + " " + strings.Join(plan.clauses, ", ")
	if len(plan.typeChanges) == 0 {
		_, err := tx.ExecContext(ctx, statement)
		return err
	}
	if _, err := tx.ExecContext(ctx, "LOCK TABLE "+b.relation+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		return err
	}
	triggers, err := detachUTCTriggers(ctx, tx, plan)
	if err != nil {
		return err
	}
	if err := saveAndDropUTCDependentViews(ctx, tx, []int64{plan.oid}); err != nil {
		return err
	}
	mirror := b.records[0].Table == utcMirrorTable
	if mirror {
		if err := dropUTCMirrorScheduleIndex(ctx, tx); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("alter %v: %w", plan.typeChanges, err)
	}
	if mirror {
		if err := ensureUTCMirrorScheduleIndex(ctx, tx); err != nil {
			return err
		}
	}
	if err := restoreUTCDependentViews(ctx, tx); err != nil {
		return err
	}
	return restoreUTCTriggers(ctx, tx, triggers)
}
