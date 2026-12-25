SET statement_timeout = 0;

--bun:split

DROP INDEX IF EXISTS idx_argo_workflow_priority_reservations_workflow;

--bun:split

DROP INDEX IF EXISTS idx_argo_workflow_priority_reservations_value;

--bun:split

DROP TABLE IF EXISTS argo_workflow_priority_reservations;
