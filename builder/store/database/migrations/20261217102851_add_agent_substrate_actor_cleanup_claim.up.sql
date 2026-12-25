SET statement_timeout = 0;

--bun:split

-- cleanup_claimed_at fences abandoned pending-create cleanup from retries:
-- the sweeper atomically claims a stale pending row before deleting by create
-- ID, and a retry must neither start nor finalize a claimed create.
ALTER TABLE agent_substrate_actors
    ADD COLUMN IF NOT EXISTS cleanup_claimed_at timestamp;
