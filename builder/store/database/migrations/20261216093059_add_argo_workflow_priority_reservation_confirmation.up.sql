SET statement_timeout = 0;

--bun:split

-- is_creation marks reservations of job creation; needs_confirmation marks a
-- creation whose outcome is unknown. Such a reservation stays counted in the
-- tier delete guard even when the workflow row is terminal, until Argo reports
-- the workflow exists (which confirms creation) or an operator resolves it.
ALTER TABLE argo_workflow_priority_reservations ADD COLUMN IF NOT EXISTS is_creation BOOLEAN NOT NULL DEFAULT FALSE;

--bun:split

ALTER TABLE argo_workflow_priority_reservations ADD COLUMN IF NOT EXISTS needs_confirmation BOOLEAN NOT NULL DEFAULT FALSE;
