SET statement_timeout = 0;

--bun:split

ALTER TABLE pull_requests DROP COLUMN merge_attempt;
