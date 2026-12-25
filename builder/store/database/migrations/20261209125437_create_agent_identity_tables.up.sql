SET statement_timeout = 0;

--bun:split

CREATE TABLE IF NOT EXISTS agent_identities (
    id              BIGSERIAL PRIMARY KEY,
    agent_id        VARCHAR(64)  NOT NULL,
    owner_user_uuid VARCHAR(64)  NOT NULL,
    agent_name      VARCHAR(128) NOT NULL,
    agent_type      VARCHAR(64)  NOT NULL DEFAULT '',
    identity_type   VARCHAR(32)  NOT NULL DEFAULT 'external',
    description     TEXT         NOT NULL DEFAULT '',
    status          VARCHAR(32)  NOT NULL DEFAULT 'active',
    tags            JSONB        NOT NULL DEFAULT '[]'::jsonb,
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at      TIMESTAMPTZ  NULL
);

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS uidx_agent_identities_agent_id
    ON agent_identities (agent_id);

--bun:split

CREATE INDEX IF NOT EXISTS idx_agent_identities_owner_active
    ON agent_identities (owner_user_uuid, status)
    WHERE deleted_at IS NULL;

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS uidx_agent_identities_owner_external_name_active
    ON agent_identities (owner_user_uuid, agent_name)
    WHERE deleted_at IS NULL AND identity_type = 'external';

--bun:split

CREATE INDEX IF NOT EXISTS idx_agent_identities_owner_type_active
    ON agent_identities (owner_user_uuid, identity_type, status)
    WHERE deleted_at IS NULL;

--bun:split

CREATE TABLE IF NOT EXISTS agent_public_keys (
    id               BIGSERIAL PRIMARY KEY,
    agent_id         VARCHAR(64)  NOT NULL,
    owner_user_uuid  VARCHAR(64)  NOT NULL,
    kid              VARCHAR(128) NOT NULL,
    public_key_jwk   JSONB        NOT NULL,
    fingerprint      VARCHAR(128) NOT NULL,
    status           VARCHAR(32)  NOT NULL DEFAULT 'active',
    revoked_at       TIMESTAMPTZ  NULL,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at       TIMESTAMPTZ  NULL
);

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS uidx_agent_public_keys_agent_kid_active
    ON agent_public_keys (agent_id, kid)
    WHERE deleted_at IS NULL AND status = 'active';

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS uidx_agent_public_keys_fingerprint_active
    ON agent_public_keys (owner_user_uuid, fingerprint)
    WHERE deleted_at IS NULL AND status = 'active';

--bun:split

CREATE INDEX IF NOT EXISTS idx_agent_public_keys_agent_status_active
    ON agent_public_keys (agent_id, status)
    WHERE deleted_at IS NULL;
