SET statement_timeout = 0;

--bun:split

ALTER TABLE cluster_nodes DROP COLUMN IF EXISTS schedulable;
