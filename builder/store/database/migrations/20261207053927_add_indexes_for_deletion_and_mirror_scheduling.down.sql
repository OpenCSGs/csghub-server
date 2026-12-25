DROP INDEX CONCURRENTLY IF EXISTS idx_mirrors_schedule_order;

--bun:split

DROP INDEX CONCURRENTLY IF EXISTS idx_lfs_meta_objects_oid_repository_id;
