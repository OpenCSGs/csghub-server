SET statement_timeout = 0;

--bun:split

ALTER TABLE pull_request_review_comments DROP COLUMN code_snippet;
