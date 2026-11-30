SET statement_timeout = 0;

--bun:split

-- Additive daily serving counters of every gateway model (llm_config), the
-- figures the API market shows: requests, success, time to first token,
-- decode speed and online time. Rows are upserted by adding deltas;
-- online_seconds is credited once a minute while the model is routable.
CREATE TABLE IF NOT EXISTS aigateway_model_daily_stats (
    llm_config_id BIGINT NOT NULL,
    day DATE NOT NULL,
    model_name VARCHAR(512) NOT NULL DEFAULT '',
    requests BIGINT NOT NULL DEFAULT 0,
    failed BIGINT NOT NULL DEFAULT 0,
    prompt_tokens BIGINT NOT NULL DEFAULT 0,
    completion_tokens BIGINT NOT NULL DEFAULT 0,
    ttft_count BIGINT NOT NULL DEFAULT 0,
    ttft_ms_sum BIGINT NOT NULL DEFAULT 0,
    ttft_le_500 BIGINT NOT NULL DEFAULT 0,
    ttft_le_1000 BIGINT NOT NULL DEFAULT 0,
    ttft_le_2000 BIGINT NOT NULL DEFAULT 0,
    ttft_le_5000 BIGINT NOT NULL DEFAULT 0,
    ttft_gt_5000 BIGINT NOT NULL DEFAULT 0,
    latency_ms_sum BIGINT NOT NULL DEFAULT 0,
    gen_ms_sum BIGINT NOT NULL DEFAULT 0,
    gen_tokens BIGINT NOT NULL DEFAULT 0,
    online_seconds BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT current_timestamp,
    PRIMARY KEY (llm_config_id, day)
);

--bun:split

CREATE INDEX IF NOT EXISTS idx_aigateway_model_daily_stats_day
    ON aigateway_model_daily_stats (day);
