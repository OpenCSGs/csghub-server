package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

type utcTrigger struct {
	Relation   string  `bun:"relation"`
	Name       string  `bun:"tgname"`
	Definition string  `bun:"definition"`
	Enabled    string  `bun:"enabled"`
	Comment    *string `bun:"description"`
}

// A WHEN expression (including the legacy closed-wallet guard) or UPDATE OF
// can depend on a column even when the trigger is disabled. Leave unrelated
// and system-maintained triggers intact. Never cascade into other objects.
func detachUTCTriggers(ctx context.Context, tx bun.Tx, plan utcAlterPlan) ([]utcTrigger, error) {
	const query = `SELECT format('%I.%I',n.nspname,c.relname) AS relation,t.tgname,
 pg_get_triggerdef(t.oid,false) AS definition,t.tgenabled::text AS enabled,
 obj_description(t.oid,'pg_trigger') AS description
 FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE t.tgrelid=?::oid AND NOT t.tgisinternal AND t.tgparentid=0
 AND EXISTS (SELECT 1 FROM pg_depend d JOIN pg_attribute a
 ON a.attrelid=d.refobjid AND a.attnum=d.refobjsubid
 WHERE d.classid='pg_trigger'::regclass AND d.objid=t.oid
 AND d.refclassid='pg_class'::regclass AND d.refobjid=t.tgrelid
 AND a.attname IN (?)) ORDER BY t.tgname`
	var triggers []utcTrigger
	if err := tx.NewRaw(query, plan.oid, bun.In(plan.typeChanges)).Scan(ctx, &triggers); err != nil {
		return nil, fmt.Errorf("discover dependent triggers: %w", err)
	}
	for _, t := range triggers {
		if _, err := tx.ExecContext(ctx, "DROP TRIGGER "+utcQuoteIdent(t.Name)+" ON "+t.Relation); err != nil {
			return nil, fmt.Errorf("drop trigger %s: %w", t.Name, err)
		}
	}
	return triggers, nil
}

func restoreUTCTriggers(ctx context.Context, tx bun.Tx, triggers []utcTrigger) error {
	for _, t := range triggers {
		if err := t.restore(ctx, tx); err != nil {
			return fmt.Errorf("restore trigger %s on %s: %w", t.Name, t.Relation, err)
		}
	}
	return nil
}

func (t utcTrigger) restore(ctx context.Context, tx bun.Tx) error {
	if _, err := tx.ExecContext(ctx, t.Definition); err != nil {
		return err
	}
	name := utcQuoteIdent(t.Name)
	if t.Enabled != "O" {
		mode := map[string]string{"D": "DISABLE", "R": "ENABLE REPLICA", "A": "ENABLE ALWAYS"}[t.Enabled]
		if mode == "" {
			return fmt.Errorf("unsupported trigger mode %q", t.Enabled)
		}
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+t.Relation+" "+mode+" TRIGGER "+name); err != nil {
			return err
		}
	}
	if t.Comment != nil {
		_, err := tx.ExecContext(ctx, "COMMENT ON TRIGGER "+name+" ON "+t.Relation+" IS ?", *t.Comment)
		return err
	}
	return nil
}
