CREATE TABLE repository_upload_pushes (
    repository_id BIGINT PRIMARY KEY REFERENCES repositories(id) ON DELETE CASCADE,
    version TEXT NOT NULL,
    branch TEXT NOT NULL,
    old_oid TEXT NOT NULL,
    new_oid TEXT NOT NULL,
    was_public BOOLEAN NOT NULL,
    was_pending BOOLEAN NOT NULL,
    created_at TIMESTAMP WITHOUT TIME ZONE NOT NULL DEFAULT (NOW() AT TIME ZONE 'UTC')
);

--bun:split

ALTER TABLE repository_upload_reviews ADD COLUMN needs_check BOOLEAN NOT NULL DEFAULT FALSE;

--bun:split

ALTER TABLE repository_files ADD COLUMN upload_commit TEXT;
