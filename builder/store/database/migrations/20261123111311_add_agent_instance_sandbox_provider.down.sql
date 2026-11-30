SET statement_timeout = 0;

--bun:split

ALTER TABLE agent_instances
    DROP COLUMN IF EXISTS sandbox_provider;
