-- A failed concurrent build can leave a catalog entry that IF NOT EXISTS
-- would skip. Only drop invalid indexes owned by the expected tables.
DO $$
DECLARE
    invalid_index regclass;
BEGIN
    SET LOCAL lock_timeout = '1s';
    FOR invalid_index IN
        SELECT indexrelid::regclass FROM pg_index
        WHERE NOT indisvalid AND (indrelid, indexrelid) IN (
            ('lfs_meta_objects'::regclass, to_regclass('idx_lfs_meta_objects_oid_repository_id')),
            ('mirrors'::regclass, to_regclass('idx_mirrors_schedule_order'))
        )
    LOOP
        EXECUTE format('DROP INDEX %s', invalid_index);
    END LOOP;
END
$$;

--bun:split

-- The Go table creator used timestamptz on newer installations, while
-- 20250218084513 added timestamp on older ones. Match the UTC wall time
-- expected by both the partial index and ToBeScheduled. The UTC cast is
-- scoped to this block and preserves the instant across session time zones.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_attribute
        WHERE attrelid = 'mirrors'::regclass AND attname = 'remote_updated_at'
          AND NOT attisdropped AND atttypid = 'timestamptz'::regtype
    ) THEN
        SET LOCAL lock_timeout = '1s';
        SET LOCAL TIME ZONE 'UTC';
        ALTER TABLE mirrors ALTER COLUMN remote_updated_at TYPE timestamp without time zone
            USING remote_updated_at::timestamp without time zone;
    END IF;
END
$$;

--bun:split

-- Repository deletion checks whether an LFS object is still referenced by another
-- active repository before removing it from object storage. That EXISTS probe
-- filters by oid alone, which cannot use the leading repository_id of the unique
-- (repository_id, oid) index. Index oid first so the probe stays an index lookup.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_lfs_meta_objects_oid_repository_id ON lfs_meta_objects (oid, repository_id);

-- Mirror scheduling selects pending mirrors with a column comparison or the
-- legacy queued predicate, then orders by the CASE expressions below. The
-- scheduling index for that predicate is created by the UTC timestamp
-- normalization migration (20261215083528_normalize_timestamps_to_utc) instead of
-- here.
--
-- remote_updated_at is a naive timestamp holding the upstream update instant in
-- UTC. updated_at carries a time zone on installations created before the
-- normalization and is zone-less on installations created afterwards, and the
-- predicate PostgreSQL accepts as IMMUTABLE depends on that type:
--
--   updated_at timestamptz -> remote_updated_at > (updated_at AT TIME ZONE 'UTC')
--   updated_at timestamp   -> remote_updated_at > updated_at
--
-- CREATE INDEX validates the predicate before it checks IF NOT EXISTS, so this
-- file cannot create one fixed expression for both shapes. The normalization
-- migration drops and recreates the index with the matching predicate on every
-- installation, so the index still exists after the migration sequence.
