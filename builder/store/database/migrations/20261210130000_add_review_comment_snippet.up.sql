SET statement_timeout = 0;

--bun:split

ALTER TABLE pull_request_review_comments ADD COLUMN code_snippet TEXT NOT NULL DEFAULT '';
