ALTER TABLE repository_upload_reviews DROP COLUMN model_safety;

--bun:split

ALTER TABLE repository_upload_pushes DROP COLUMN model_safety;
