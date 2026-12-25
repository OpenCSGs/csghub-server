SET statement_timeout = 0;

--bun:split

ALTER TABLE argo_workflow_priority_reservations DROP COLUMN IF EXISTS needs_confirmation;

--bun:split

ALTER TABLE argo_workflow_priority_reservations DROP COLUMN IF EXISTS is_creation;
