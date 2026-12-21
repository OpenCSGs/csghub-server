package migrations

import (
	"context"
	"github.com/uptrace/bun"
	"strings"
)

// Materialize each row once before comparing or projecting its fields.
// Raw snapshots remain local to the trigger; only allowed fields are persisted.
const optimizedAuditRowFunction = `CREATE OR REPLACE FUNCTION public.csghub_audit_row() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, public AS $audit$
DECLARE
    metadata jsonb;
    raw_before jsonb;
    raw_after jsonb;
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
    IF TG_OP <> 'INSERT' THEN raw_before := to_jsonb(OLD); END IF;
    IF TG_OP <> 'DELETE' THEN raw_after := to_jsonb(NEW); END IF;
    IF TG_OP = 'UPDATE' THEN
        SELECT ARRAY(SELECT jsonb_array_elements_text(metadata->'ignore_changes')) INTO ignored_columns;
        -- Compare actual columns, including hidden credential material, without
        -- persisting that material. Secret-only rotations must remain auditable.
        IF (raw_before - ignored_columns) = (raw_after - ignored_columns) THEN RETURN NULL; END IF;
    END IF;
    before_row := 'null'::jsonb;
    after_row := 'null'::jsonb;
    IF TG_OP <> 'INSERT' THEN
        SELECT COALESCE(jsonb_object_agg(f.value, raw_before->f.key), '{}'::jsonb)
          INTO before_row FROM jsonb_each_text(metadata->'fields') f
          WHERE raw_before ? f.key;
        identity_row := raw_before;
    END IF;
    IF TG_OP <> 'DELETE' THEN
        SELECT COALESCE(jsonb_object_agg(f.value, raw_after->f.key), '{}'::jsonb)
          INTO after_row FROM jsonb_each_text(metadata->'fields') f
          WHERE raw_after ? f.key;
        identity_row := raw_after;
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

func init() {
	Migrations.MustRegister(func(ctx context.Context, db *bun.DB) error {
		return applyAtomicAuditRows(ctx, db, optimizedAuditRowFunction)
	}, func(ctx context.Context, db *bun.DB) error {
		return applyAtomicAuditRows(ctx, db, strings.Replace(originalAuditRowFunction, "CREATE FUNCTION", "CREATE OR REPLACE FUNCTION", 1))
	})
}
