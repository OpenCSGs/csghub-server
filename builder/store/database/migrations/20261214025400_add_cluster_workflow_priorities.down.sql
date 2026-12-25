SET statement_timeout = 0;

--bun:split

DROP INDEX IF EXISTS idx_argo_workflows_cluster_status_priority;

--bun:split

ALTER TABLE argo_workflows DROP COLUMN IF EXISTS priority;

--bun:split

DROP TABLE IF EXISTS cluster_workflow_priorities;
