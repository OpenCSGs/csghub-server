SET statement_timeout = 0;

--bun:split

ALTER TABLE pull_requests ADD COLUMN merge_attempt JSONB;
