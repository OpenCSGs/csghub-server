SET statement_timeout = 0;

--bun:split

CREATE TABLE aigateway_reasoning_profiles (
    id BIGSERIAL PRIMARY KEY,
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    profile JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT aigateway_reasoning_profiles_provider_model_key UNIQUE (provider, model)
);

--bun:split

ALTER TABLE ai_gateway_upstreams ADD COLUMN IF NOT EXISTS reasoning_config jsonb;
