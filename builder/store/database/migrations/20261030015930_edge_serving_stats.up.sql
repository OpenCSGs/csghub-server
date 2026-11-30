SET statement_timeout = 0;

--bun:split

-- edge_serving_stats keeps one row of additive counters per edge serving
-- application per day: how fast and how reliably the node served, and how
-- long it was online. Callers compare edge models on these figures; new
-- metrics go into extra (or new columns) without reshaping the table.
CREATE TABLE IF NOT EXISTS edge_serving_stats (
    application_id BIGINT NOT NULL,
    day DATE NOT NULL,
    node_id BIGINT NOT NULL,
    public_model_id VARCHAR(512) NOT NULL DEFAULT '',
    requests BIGINT NOT NULL DEFAULT 0,
    failed BIGINT NOT NULL DEFAULT 0,
    prompt_tokens BIGINT NOT NULL DEFAULT 0,
    completion_tokens BIGINT NOT NULL DEFAULT 0,
    -- time to first token of successful streaming requests
    ttft_count BIGINT NOT NULL DEFAULT 0,
    ttft_ms_sum BIGINT NOT NULL DEFAULT 0,
    ttft_le_500 BIGINT NOT NULL DEFAULT 0,
    ttft_le_1000 BIGINT NOT NULL DEFAULT 0,
    ttft_le_2000 BIGINT NOT NULL DEFAULT 0,
    ttft_le_5000 BIGINT NOT NULL DEFAULT 0,
    ttft_gt_5000 BIGINT NOT NULL DEFAULT 0,
    -- total latency of successful requests
    latency_ms_sum BIGINT NOT NULL DEFAULT 0,
    -- generation phase (after the first token) of successful streaming
    -- requests: completion tokens over generation time is the decode speed
    gen_ms_sum BIGINT NOT NULL DEFAULT 0,
    gen_tokens BIGINT NOT NULL DEFAULT 0,
    online_seconds BIGINT NOT NULL DEFAULT 0,
    extra JSONB DEFAULT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    PRIMARY KEY (application_id, day)
);

--bun:split

CREATE INDEX IF NOT EXISTS idx_edge_serving_stats_day ON edge_serving_stats (day);
