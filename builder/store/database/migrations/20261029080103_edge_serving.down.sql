SET statement_timeout = 0;

--bun:split

DELETE FROM ai_gateway_upstreams WHERE source = 'lite';

--bun:split

DROP INDEX IF EXISTS idx_ai_gateway_upstreams_llm_config_model_provider;

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS idx_ai_gateway_upstreams_llm_config_model_provider
    ON ai_gateway_upstreams (llm_config_id, model_name, provider);

--bun:split

DROP INDEX IF EXISTS idx_ai_gateway_upstreams_lite_source_id;

--bun:split

DROP TABLE IF EXISTS edge_serving_usages;

--bun:split

DROP TABLE IF EXISTS edge_serving_applications;

--bun:split

DROP TABLE IF EXISTS edge_node_sessions;

--bun:split

DROP TABLE IF EXISTS edge_nodes;
