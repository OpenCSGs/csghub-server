SET statement_timeout = 0;

--bun:split

ALTER TABLE pull_requests ADD COLUMN merge_base_sha VARCHAR(64);

--bun:split

CREATE TABLE pull_request_activities (
    id BIGSERIAL PRIMARY KEY,
    pull_request_id BIGINT NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL,
    kind VARCHAR(24) NOT NULL CHECK (kind IN ('comment', 'approve', 'request_changes')),
    body TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

--bun:split

CREATE INDEX idx_pull_request_activities_pr_id ON pull_request_activities (pull_request_id, id);
