SET statement_timeout = 0;

--bun:split

CREATE TABLE IF NOT EXISTS pull_requests (
    id BIGSERIAL PRIMARY KEY,
    repository_id BIGINT NOT NULL,
    number BIGINT NOT NULL,
    user_id BIGINT NOT NULL,
    title TEXT NOT NULL,
    description TEXT NULL,
    source_branch VARCHAR(255) NOT NULL,
    target_branch VARCHAR(255) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'open',
    merge_commit_sha VARCHAR(64) NULL,
    merged_by_user_id BIGINT NULL,
    merged_at TIMESTAMPTZ NULL,
    merge_strategy VARCHAR(32) NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT idx_pull_request_repo_number UNIQUE (repository_id, number)
);

--bun:split

CREATE UNIQUE INDEX IF NOT EXISTS idx_pull_request_open_source
    ON pull_requests (repository_id, source_branch)
    WHERE status = 'open';

--bun:split

CREATE INDEX IF NOT EXISTS idx_pull_request_repo_status
    ON pull_requests (repository_id, status, created_at);
