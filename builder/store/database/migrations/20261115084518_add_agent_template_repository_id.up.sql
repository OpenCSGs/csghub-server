SET statement_timeout = 0;

--bun:split

ALTER TABLE agent_templates ADD COLUMN repository_id BIGINT REFERENCES repositories(id) ON DELETE CASCADE;

--bun:split

CREATE INDEX idx_agent_templates_repository_id ON agent_templates (repository_id);
