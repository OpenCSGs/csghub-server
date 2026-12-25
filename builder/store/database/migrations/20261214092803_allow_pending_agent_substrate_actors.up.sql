SET statement_timeout = 0;

--bun:split

-- Replace the full unique index on actor_uid with a partial unique index so
-- concurrent pending creates (actor_uid = '', keyed by create_id) do not
-- collide before Runner returns the created Actor UID.
DROP INDEX IF EXISTS agent_substrate_actors_uid_idx;

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS agent_substrate_actors_uid_idx
    ON agent_substrate_actors (actor_uid) WHERE actor_uid <> '';

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS agent_substrate_actors_pending_create_id_idx
    ON agent_substrate_actors (create_id)
    WHERE actor_uid = '' AND deleted_at IS NULL AND create_id <> '';
