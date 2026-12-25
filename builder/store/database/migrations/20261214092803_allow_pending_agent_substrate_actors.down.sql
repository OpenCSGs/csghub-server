SET statement_timeout = 0;

--bun:split

DROP INDEX IF EXISTS agent_substrate_actors_pending_create_id_idx;

--bun:split

DROP INDEX IF EXISTS agent_substrate_actors_uid_idx;

--bun:split

-- Pending rows (actor_uid = '') are only understood by the new version; remove
-- them so restoring UNIQUE (actor_uid) cannot fail on duplicate empty UIDs.
DELETE FROM agent_substrate_actors WHERE actor_uid = '';

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS agent_substrate_actors_uid_idx
    ON agent_substrate_actors (actor_uid);
