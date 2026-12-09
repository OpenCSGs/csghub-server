package migrations

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// AtomicAuditRowsUp installs the row capture mechanism in every edition. Only
// EE/SaaS application connections with auditing enabled supply its context.
const AtomicAuditRowsUp = `
SET LOCAL lock_timeout = '1s';
SET LOCAL statement_timeout = '60s';

` + originalAuditRowFunction + `CREATE FUNCTION public.csghub_refresh_audit_triggers() RETURNS void
LANGUAGE plpgsql SET search_path = pg_catalog, public AS $audit$
DECLARE target record;
BEGIN
    FOR target IN
        SELECT c.oid, n.nspname, c.relname FROM pg_class c
        JOIN pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND NOT c.relispartition
          AND c.relname NOT LIKE 'audit_logs%' AND c.relname NOT LIKE 'bun_migration%'
          AND NOT EXISTS (SELECT 1 FROM pg_trigger t WHERE t.tgrelid = c.oid
                          AND t.tgname = 'csghub_audit_row' AND NOT t.tgisinternal)
    LOOP
        EXECUTE format('CREATE TRIGGER csghub_audit_row AFTER INSERT OR UPDATE OR DELETE ON %I.%I FOR EACH ROW EXECUTE FUNCTION public.csghub_audit_row()', target.nspname, target.relname);
    END LOOP;
    -- SaaS cutover renames/promotes these relations. Protect every topology,
    -- including direct writes to an archive or a promoted partitioned parent.
    FOR target IN
        SELECT n.nspname, c.relname FROM pg_class c
        JOIN pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND NOT c.relispartition
          AND c.relname LIKE 'audit_logs%'
          AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'bearer_token' AND NOT a.attisdropped)
          AND NOT EXISTS (SELECT 1 FROM pg_trigger t WHERE t.tgrelid = c.oid AND t.tgname = 'csghub_audit_clear_bearer')
    LOOP
        EXECUTE format('CREATE TRIGGER csghub_audit_clear_bearer BEFORE INSERT OR UPDATE ON %I.%I FOR EACH ROW EXECUTE FUNCTION public.csghub_audit_clear_bearer()', target.nspname, target.relname);
    END LOOP;
END;
$audit$;

CREATE FUNCTION public.csghub_set_audit_context(payload text) RETURNS void
LANGUAGE plpgsql SET search_path = pg_catalog, public AS $audit$
DECLARE target regclass;
BEGIN
    target := to_regclass(payload::jsonb->>'table');
    IF target IS NULL OR NOT EXISTS (
        SELECT 1 FROM pg_trigger WHERE tgrelid = target
        AND tgname = 'csghub_audit_row' AND tgenabled IN ('O', 'A')
    ) THEN
        RAISE EXCEPTION 'audit row trigger is missing or disabled; run migrations';
    END IF;
    PERFORM set_config('csghub.audit', payload, false);
END;
$audit$;

-- Protect direct/manual inserts and older application instances too. Existing
-- stored credentials are hidden by the API; historical erasure is a separate
-- batched maintenance operation, not an unbounded UPDATE during deployment.
CREATE FUNCTION public.csghub_audit_clear_bearer() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, public AS $audit$
BEGIN
    NEW.bearer_token := NULL;
    RETURN NEW;
END;
$audit$;

SELECT public.csghub_refresh_audit_triggers();
`

const AtomicAuditRowsDown = `
SET LOCAL lock_timeout = '1s';
SET LOCAL statement_timeout = '60s';
DO $audit$
DECLARE target record;
BEGIN
    FOR target IN SELECT n.nspname, c.relname, t.tgname FROM pg_trigger t
        JOIN pg_class c ON c.oid = t.tgrelid
        JOIN pg_namespace n ON n.oid = c.relnamespace
        WHERE t.tgname IN ('csghub_audit_row', 'csghub_audit_clear_bearer') AND NOT c.relispartition
    LOOP
        EXECUTE format('DROP TRIGGER %I ON %I.%I', target.tgname, target.nspname, target.relname);
    END LOOP;
END;
$audit$;
DROP FUNCTION public.csghub_set_audit_context(text);
DROP FUNCTION public.csghub_refresh_audit_triggers();
DROP FUNCTION public.csghub_audit_row();
DROP FUNCTION public.csghub_audit_clear_bearer();
`

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return applyAtomicAuditRows(ctx, db, AtomicAuditRowsUp)
	}, func(ctx context.Context, db *bun.DB) error {
		return applyAtomicAuditRows(ctx, db, AtomicAuditRowsDown)
	})
}

func applyAtomicAuditRows(ctx context.Context, db *bun.DB, statement string) error {
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewRaw(statement).Exec(ctx); err != nil {
			return fmt.Errorf("apply atomic audit row migration: %w", err)
		}
		return nil
	})
}

// RefreshAuditTriggers runs after every migration batch, including batches with
// no new versions. This covers newly-created tables without DDL in requests.
func RefreshAuditTriggers(ctx context.Context, db *bun.DB) error {
	var installed bool
	if err := db.NewRaw("SELECT to_regprocedure('public.csghub_refresh_audit_triggers()') IS NOT NULL").Scan(ctx, &installed); err != nil {
		return err
	}
	if !installed {
		return nil
	}
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewRaw("SET LOCAL lock_timeout = '1s'").Exec(ctx); err != nil {
			return err
		}
		_, err := tx.NewRaw("SELECT public.csghub_refresh_audit_triggers()").Exec(ctx)
		return err
	})
}

// originalAuditRowFunction is retained for rollback of later optimizations.
const originalAuditRowFunction = `CREATE FUNCTION public.csghub_audit_row() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, public AS $audit$
DECLARE
    metadata jsonb;
    before_row jsonb;
    after_row jsonb;
    row_id text;
    identity_row jsonb;
    ignored_columns text[];
BEGIN
    metadata := NULLIF(current_setting('csghub.audit', true), '')::jsonb;
    IF metadata IS NULL OR to_regclass(metadata->>'table') IS DISTINCT FROM COALESCE(pg_partition_root(TG_RELID), TG_RELID::regclass) THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'INSERT' AND NOT COALESCE((metadata->>'record_insert')::boolean, false) THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'UPDATE' THEN
        SELECT ARRAY(SELECT jsonb_array_elements_text(metadata->'ignore_changes')) INTO ignored_columns;
        -- Compare actual columns, including hidden credential material, without
        -- persisting that material. Secret-only rotations must remain auditable.
        IF (to_jsonb(OLD) - ignored_columns) = (to_jsonb(NEW) - ignored_columns) THEN RETURN NULL; END IF;
    END IF;
    before_row := 'null'::jsonb;
    after_row := 'null'::jsonb;
    IF TG_OP <> 'INSERT' THEN
        SELECT COALESCE(jsonb_object_agg(f.value, to_jsonb(OLD)->f.key), '{}'::jsonb)
          INTO before_row FROM jsonb_each_text(metadata->'fields') f
          WHERE to_jsonb(OLD) ? f.key;
        identity_row := to_jsonb(OLD);
    END IF;
    IF TG_OP <> 'DELETE' THEN
        SELECT COALESCE(jsonb_object_agg(f.value, to_jsonb(NEW)->f.key), '{}'::jsonb)
          INTO after_row FROM jsonb_each_text(metadata->'fields') f
          WHERE to_jsonb(NEW) ? f.key;
        identity_row := to_jsonb(NEW);
    END IF;
    IF jsonb_array_length(metadata->'primary_keys') = 1 THEN
        row_id := identity_row->>(metadata->'primary_keys'->>0);
    ELSE
        SELECT jsonb_object_agg(k, identity_row->k)::text INTO row_id
          FROM jsonb_array_elements_text(metadata->'primary_keys') k;
    END IF;
    INSERT INTO public.audit_logs
        (table_name, action, operator_id, "before", "after", user_name,
         ip_address, auth_type, resource_id, created_at, updated_at)
    VALUES
        (metadata->>'table', CASE TG_OP WHEN 'INSERT' THEN 'creation' WHEN 'DELETE' THEN 'deletion' ELSE 'update' END,
         COALESCE(metadata->>'operator_id', ''), before_row, after_row,
         metadata->>'user_name', metadata->>'ip_address', metadata->>'auth_type',
         row_id, clock_timestamp(), clock_timestamp());
    RETURN NULL;
END;
$audit$;

`
