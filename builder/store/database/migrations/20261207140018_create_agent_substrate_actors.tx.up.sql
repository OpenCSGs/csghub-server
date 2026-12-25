SET statement_timeout = 0;

--bun:split

CREATE TABLE IF NOT EXISTS agent_substrate_actors (
    id bigserial PRIMARY KEY,
    cluster_id varchar NOT NULL,
    atespace varchar NOT NULL DEFAULT '',
    actor_name varchar NOT NULL,
    actor_uid varchar NOT NULL,
    template_ref varchar NOT NULL DEFAULT '',
    create_id varchar NOT NULL DEFAULT '',
    owner varchar NOT NULL,
    resource_id bigint,
    deleted_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS agent_substrate_actors_live_name_idx
    ON agent_substrate_actors (actor_name) WHERE deleted_at IS NULL;

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS agent_substrate_actors_uid_idx
    ON agent_substrate_actors (actor_uid);

--bun:split

CREATE INDEX IF NOT EXISTS agent_substrate_actors_live_owner_idx
    ON agent_substrate_actors (owner) WHERE deleted_at IS NULL;

--bun:split

ALTER TABLE agent_allocations ADD COLUMN IF NOT EXISTS runtime_ref varchar;

--bun:split

ALTER TABLE agent_allocations
    ADD CONSTRAINT agent_allocations_one_runtime_check
        CHECK (deploy_id IS NULL OR runtime_ref IS NULL);

--bun:split

CREATE INDEX IF NOT EXISTS agent_allocations_runtime_ref_idx
    ON agent_allocations (runtime_ref) WHERE runtime_ref IS NOT NULL;

--bun:split

-- Standalone actors recorded before this table: their reference lives in the
-- instance metadata. The atespace was not recorded and stays empty.
INSERT INTO agent_substrate_actors (cluster_id, atespace, actor_name, actor_uid, template_ref, create_id, owner)
SELECT metadata->'substrate'->>'cluster_id', '', metadata->'substrate'->>'actor_name',
       metadata->'substrate'->>'uid', COALESCE(metadata->'substrate'->>'template_ref', ''),
       COALESCE(metadata->'substrate'->>'create_id', ''), user_uuid
FROM agent_instances
WHERE deleted_at IS NULL
  AND kind = 'runtime'
  AND sandbox_provider = 'agent_substrate'
  AND COALESCE(metadata->'substrate'->>'cluster_id', '') <> ''
  AND COALESCE(metadata->'substrate'->>'actor_name', '') <> ''
  AND COALESCE(metadata->'substrate'->>'uid', '') <> ''
ON CONFLICT DO NOTHING;
