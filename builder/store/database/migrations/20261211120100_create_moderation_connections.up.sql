SET statement_timeout = 0;

--bun:split

CREATE TABLE IF NOT EXISTS moderation_connections (
    id                 BIGSERIAL PRIMARY KEY,
    name               TEXT NOT NULL,
    url                TEXT NOT NULL,
    model              TEXT NOT NULL,
    protocols          JSONB NOT NULL DEFAULT '[]'::jsonb,
    enabled            BOOLEAN NOT NULL DEFAULT true,
    encrypted_token    TEXT NOT NULL DEFAULT '',
    credential_version INTEGER NOT NULL DEFAULT 0,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

--bun:split

CREATE INDEX IF NOT EXISTS idx_moderation_connections_enabled ON moderation_connections(id) WHERE enabled;
