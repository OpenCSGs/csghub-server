SET statement_timeout = 0;

--bun:split

CREATE TABLE pull_request_reviews (
    id BIGSERIAL PRIMARY KEY,
    pull_request_id BIGINT NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL,
    kind VARCHAR(24) NOT NULL CHECK (kind IN ('comment')),
    body TEXT NOT NULL DEFAULT '',
    base_sha VARCHAR(64),
    head_sha VARCHAR(64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

--bun:split

CREATE INDEX idx_pull_request_reviews_pr_id ON pull_request_reviews (pull_request_id, id);

--bun:split

CREATE TABLE pull_request_review_comments (
    id BIGSERIAL PRIMARY KEY,
    review_id BIGINT NOT NULL REFERENCES pull_request_reviews(id) ON DELETE CASCADE,
    pull_request_id BIGINT NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
    file_path TEXT NOT NULL,
    side VARCHAR(8) NOT NULL CHECK (side IN ('old', 'new')),
    line INTEGER NOT NULL CHECK (line > 0),
    body TEXT NOT NULL,
    user_id BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

--bun:split

CREATE INDEX idx_pull_request_review_comments_pr_id ON pull_request_review_comments (pull_request_id, id);
