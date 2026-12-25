DROP INDEX IF EXISTS agent_substrate_actors_owner_request_key_idx;

--bun:split

ALTER TABLE agent_substrate_actors
    DROP COLUMN IF EXISTS request_fingerprint,
    DROP COLUMN IF EXISTS request_key_hash,
    DROP COLUMN IF EXISTS caller_service;
