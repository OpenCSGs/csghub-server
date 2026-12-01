SET statement_timeout = 0;

--bun:split

ALTER TABLE agent_instances
    ADD COLUMN IF NOT EXISTS sandbox_provider text;

--bun:split

UPDATE agent_instances
SET sandbox_provider = 'agent_sandbox'
WHERE type IN ('csgclaw', 'csgclaw-workspace')
    AND source = 'platform'
    AND sandbox_provider IS NULL;
