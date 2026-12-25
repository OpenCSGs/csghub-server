ALTER TABLE repository_files DROP COLUMN upload_commit;

--bun:split

ALTER TABLE repository_upload_reviews DROP COLUMN needs_check;

--bun:split

DROP TABLE repository_upload_pushes;
