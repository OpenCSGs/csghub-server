ALTER TABLE repository_upload_reviews ADD COLUMN model_safety JSONB;

--bun:split

ALTER TABLE repository_upload_pushes ADD COLUMN model_safety JSONB;
