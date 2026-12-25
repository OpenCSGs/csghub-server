SET statement_timeout = 0;

--bun:split

ALTER TABLE IF EXISTS pull_request_reviews DROP COLUMN IF EXISTS base_sha;

--bun:split

ALTER TABLE pull_request_activities DROP COLUMN head_sha, DROP COLUMN base_sha;
