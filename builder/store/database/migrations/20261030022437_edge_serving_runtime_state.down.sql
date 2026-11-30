SET statement_timeout = 0;

--bun:split

ALTER TABLE edge_serving_applications DROP COLUMN IF EXISTS runtime_state_at;

--bun:split

ALTER TABLE edge_serving_applications DROP COLUMN IF EXISTS runtime_state;
