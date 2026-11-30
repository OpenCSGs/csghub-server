CREATE TABLE IF NOT EXISTS moderation_policy_rows (
    id bigint PRIMARY KEY CHECK (id = 1),
    revision bigint NOT NULL CHECK (revision > 0),
    settings jsonb NOT NULL,
    models jsonb NOT NULL
);
