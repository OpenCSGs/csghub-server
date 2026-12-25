SET statement_timeout = 0;

--bun:split

ALTER TABLE agent_substrate_actors DROP COLUMN IF EXISTS cleanup_claimed_at;
