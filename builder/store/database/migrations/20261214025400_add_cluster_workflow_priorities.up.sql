SET statement_timeout = 0;

--bun:split

-- Priority tiers an admin defines per cluster. A tier's priority_value is the
-- Argo spec.priority of the workflows that select it.
CREATE TABLE IF NOT EXISTS cluster_workflow_priorities (
    id BIGSERIAL PRIMARY KEY,
    cluster_id VARCHAR(255) NOT NULL,
    level_name VARCHAR(64) NOT NULL,
    priority_value INTEGER NOT NULL,
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_cluster_workflow_priorities_value CHECK (priority_value BETWEEN 1 AND 1000000),
    CONSTRAINT uniq_cluster_workflow_priorities_level UNIQUE (cluster_id, level_name),
    CONSTRAINT uniq_cluster_workflow_priorities_value UNIQUE (cluster_id, priority_value)
);

--bun:split

ALTER TABLE argo_workflows ADD COLUMN IF NOT EXISTS priority INTEGER NOT NULL DEFAULT 0;

--bun:split

CREATE INDEX IF NOT EXISTS idx_argo_workflows_cluster_status_priority ON argo_workflows (cluster_id, status, priority, submit_time);
