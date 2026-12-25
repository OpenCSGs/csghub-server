SET statement_timeout = 0;

--bun:split

DROP TABLE pull_request_activities;

--bun:split

ALTER TABLE pull_requests DROP COLUMN merge_base_sha;
