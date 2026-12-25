SET statement_timeout = 0;

--bun:split

ALTER TABLE agent_allocations DROP CONSTRAINT IF EXISTS agent_allocations_one_runtime_check;

--bun:split

DROP INDEX IF EXISTS agent_allocations_runtime_ref_idx;

--bun:split

ALTER TABLE agent_allocations DROP COLUMN IF EXISTS runtime_ref;

--bun:split

DROP TABLE IF EXISTS agent_substrate_actors;
