SET statement_timeout = 0;

--bun:split

ALTER TABLE pull_request_activities ADD COLUMN base_sha VARCHAR(64), ADD COLUMN head_sha VARCHAR(64);

--bun:split

-- Existing installations may already have the later review table migration.
ALTER TABLE IF EXISTS pull_request_reviews ADD COLUMN IF NOT EXISTS base_sha VARCHAR(64);
