SET statement_timeout = 0;

--bun:split

ALTER TABLE cluster_nodes ADD COLUMN IF NOT EXISTS schedulable BOOLEAN NOT NULL DEFAULT TRUE;
