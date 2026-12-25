SET statement_timeout = 0;

--bun:split

CREATE TABLE IF NOT EXISTS protected_branches (
    id BIGSERIAL PRIMARY KEY,
    repository_id BIGINT NOT NULL,
    pattern VARCHAR(255) NOT NULL,
    allow_owner_push BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT idx_protected_branch_repo_pattern UNIQUE (repository_id, pattern)
);

--bun:split

CREATE INDEX IF NOT EXISTS idx_protected_branches_repository_id
    ON protected_branches (repository_id);
