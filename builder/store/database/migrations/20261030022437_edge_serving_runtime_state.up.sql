SET statement_timeout = 0;

--bun:split

-- runtime_state is the live state of an application's model on its node:
-- loaded (in memory), loading, sleeping (served, loaded by the first
-- request), unavailable (node online, model not runnable) or offline. It is
-- written only when it changes; query APIs over it come later.
ALTER TABLE edge_serving_applications
    ADD COLUMN IF NOT EXISTS runtime_state VARCHAR(20) NOT NULL DEFAULT 'offline';

--bun:split

ALTER TABLE edge_serving_applications
    ADD COLUMN IF NOT EXISTS runtime_state_at TIMESTAMPTZ DEFAULT NULL;
