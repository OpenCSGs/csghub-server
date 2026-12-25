ALTER TABLE repository_upload_reviews
    ADD COLUMN check_failures INTEGER NOT NULL DEFAULT 0 CHECK (check_failures >= 0),
    ADD COLUMN next_check_at TIMESTAMP WITHOUT TIME ZONE;
