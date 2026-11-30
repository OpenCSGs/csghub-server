SET statement_timeout = 0;

--bun:split

DROP INDEX IF EXISTS idx_agent_templates_repository_id;

--bun:split

ALTER TABLE agent_templates DROP COLUMN repository_id;
