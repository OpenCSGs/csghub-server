SET statement_timeout = 0;

--bun:split

-- The reservation of the change that last wrote argo_workflows.priority. A
-- rejected change reverts only while it still owns the row, so reverting an
-- old request cannot overwrite a later successful change that happens to
-- store the same value.
ALTER TABLE argo_workflow_priority_reservations ADD COLUMN IF NOT EXISTS is_current BOOLEAN NOT NULL DEFAULT FALSE;
