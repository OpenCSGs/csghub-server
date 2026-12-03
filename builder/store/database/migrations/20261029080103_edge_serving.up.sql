SET statement_timeout = 0;

--bun:split

-- edge_nodes are CSGLite installs that serve inference to the AI gateway
-- through an outbound tunnel. A node belongs to the user who registered it.
CREATE TABLE IF NOT EXISTS edge_nodes (
    id BIGSERIAL PRIMARY KEY,
    node_uuid VARCHAR(64) NOT NULL,
    owner_uuid VARCHAR(64) NOT NULL,
    owner_username VARCHAR(255) NOT NULL DEFAULT '',
    name VARCHAR(255) NOT NULL DEFAULT '',
    hostname VARCHAR(255) NOT NULL DEFAULT '',
    os VARCHAR(64) NOT NULL DEFAULT '',
    arch VARCHAR(64) NOT NULL DEFAULT '',
    lite_version VARCHAR(64) NOT NULL DEFAULT '',
    hardware JSONB DEFAULT NULL,
    token_hash VARCHAR(128) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'offline',
    disabled BOOLEAN NOT NULL DEFAULT false,
    disabled_reason TEXT NOT NULL DEFAULT '',
    last_seen_at TIMESTAMPTZ DEFAULT NULL,
    last_online_at TIMESTAMPTZ DEFAULT NULL,
    last_offline_at TIMESTAMPTZ DEFAULT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp
);

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS idx_edge_nodes_node_uuid ON edge_nodes (node_uuid);

--bun:split

CREATE INDEX IF NOT EXISTS idx_edge_nodes_owner_uuid ON edge_nodes (owner_uuid);

--bun:split

CREATE INDEX IF NOT EXISTS idx_edge_nodes_status ON edge_nodes (status);

--bun:split

-- edge_node_sessions records every tunnel connection, for uptime and audit.
CREATE TABLE IF NOT EXISTS edge_node_sessions (
    id BIGSERIAL PRIMARY KEY,
    node_id BIGINT NOT NULL,
    relay_addr VARCHAR(255) NOT NULL DEFAULT '',
    remote_addr VARCHAR(255) NOT NULL DEFAULT '',
    connected_at TIMESTAMPTZ NOT NULL,
    disconnected_at TIMESTAMPTZ DEFAULT NULL,
    disconnect_reason VARCHAR(255) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp
);

--bun:split

CREATE INDEX IF NOT EXISTS idx_edge_node_sessions_node_id ON edge_node_sessions (node_id, connected_at DESC);

--bun:split

-- edge_serving_applications are requests to serve one local model of one
-- node through the AI gateway. Nothing is served before an approval.
CREATE TABLE IF NOT EXISTS edge_serving_applications (
    id BIGSERIAL PRIMARY KEY,
    node_id BIGINT NOT NULL,
    owner_uuid VARCHAR(64) NOT NULL,
    owner_username VARCHAR(255) NOT NULL DEFAULT '',
    model_name VARCHAR(255) NOT NULL,
    public_model_id VARCHAR(512) NOT NULL,
    local_model_id VARCHAR(512) NOT NULL,
    file_sha256 VARCHAR(128) NOT NULL DEFAULT '',
    quantization VARCHAR(64) NOT NULL DEFAULT '',
    context_length INT NOT NULL DEFAULT 0,
    description TEXT NOT NULL DEFAULT '',
    prompt_price BIGINT NOT NULL DEFAULT 0,
    completion_price BIGINT NOT NULL DEFAULT 0,
    currency VARCHAR(16) NOT NULL DEFAULT 'CNY',
    max_concurrency INT NOT NULL DEFAULT 0,
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    commission_rate DOUBLE PRECISION NOT NULL DEFAULT 0,
    reviewer_uuid VARCHAR(64) NOT NULL DEFAULT '',
    reviewer_username VARCHAR(255) NOT NULL DEFAULT '',
    review_msg TEXT NOT NULL DEFAULT '',
    reviewed_at TIMESTAMPTZ DEFAULT NULL,
    llm_config_id BIGINT NOT NULL DEFAULT 0,
    precheck JSONB DEFAULT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp
);

--bun:split

CREATE INDEX IF NOT EXISTS idx_edge_serving_applications_owner ON edge_serving_applications (owner_uuid, created_at DESC);

--bun:split

CREATE INDEX IF NOT EXISTS idx_edge_serving_applications_status ON edge_serving_applications (status, created_at DESC);

--bun:split

-- One live application per node and local model: a new one may be filed
-- only after the previous was rejected, revoked or withdrawn.
CREATE UNIQUE INDEX IF NOT EXISTS idx_edge_serving_applications_live
    ON edge_serving_applications (node_id, local_model_id)
    WHERE status IN ('pending', 'approved', 'suspended');

--bun:split

-- edge_serving_usages holds one row per metered request served by a node.
-- amount and owner_earning are frozen at request time (cents), so later
-- price or commission changes never rewrite history.
CREATE TABLE IF NOT EXISTS edge_serving_usages (
    id BIGSERIAL PRIMARY KEY,
    event_uuid VARCHAR(64) NOT NULL,
    application_id BIGINT NOT NULL,
    node_id BIGINT NOT NULL,
    owner_uuid VARCHAR(64) NOT NULL,
    caller_uuid VARCHAR(64) NOT NULL DEFAULT '',
    upstream_id BIGINT NOT NULL DEFAULT 0,
    public_model_id VARCHAR(512) NOT NULL DEFAULT '',
    prompt_tokens BIGINT NOT NULL DEFAULT 0,
    completion_tokens BIGINT NOT NULL DEFAULT 0,
    amount DOUBLE PRECISION NOT NULL DEFAULT 0,
    commission_rate DOUBLE PRECISION NOT NULL DEFAULT 0,
    owner_earning DOUBLE PRECISION NOT NULL DEFAULT 0,
    currency VARCHAR(16) NOT NULL DEFAULT 'CNY',
    created_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp
);

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS idx_edge_serving_usages_event_uuid ON edge_serving_usages (event_uuid);

--bun:split

CREATE INDEX IF NOT EXISTS idx_edge_serving_usages_owner_created ON edge_serving_usages (owner_uuid, created_at);

--bun:split

CREATE INDEX IF NOT EXISTS idx_edge_serving_usages_application_created ON edge_serving_usages (application_id, created_at);

--bun:split

-- One gateway upstream per approved application.
CREATE UNIQUE INDEX IF NOT EXISTS idx_ai_gateway_upstreams_lite_source_id
    ON ai_gateway_upstreams (source, source_id) WHERE source = 'lite';

--bun:split

-- Many nodes may serve one public model with the same local model, so lite
-- upstreams are exempt from the one-(model, provider)-per-config rule; each
-- is already unique per application (idx_ai_gateway_upstreams_lite_source_id).
DROP INDEX IF EXISTS idx_ai_gateway_upstreams_llm_config_model_provider;

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS idx_ai_gateway_upstreams_llm_config_model_provider
    ON ai_gateway_upstreams (llm_config_id, model_name, provider) WHERE source <> 'lite';
