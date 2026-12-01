SET statement_timeout = 0;

--bun:split

DROP TABLE IF EXISTS aigateway_reasoning_profiles;

--bun:split

ALTER TABLE ai_gateway_upstreams DROP COLUMN IF EXISTS reasoning_config;
