ALTER TABLE agent_substrate_actors
    ADD COLUMN IF NOT EXISTS caller_service text NOT NULL DEFAULT 'direct',
    ADD COLUMN IF NOT EXISTS request_key_hash varchar(64),
    ADD COLUMN IF NOT EXISTS request_fingerprint varchar(64);

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS agent_substrate_actors_owner_request_key_idx
    ON agent_substrate_actors (owner, caller_service, request_key_hash)
    WHERE request_key_hash IS NOT NULL;
