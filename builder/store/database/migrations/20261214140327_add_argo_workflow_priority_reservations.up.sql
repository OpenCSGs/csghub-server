SET statement_timeout = 0;

--bun:split

-- One row per priority change that has reserved its target value in
-- argo_workflows.priority but has not settled its Argo request yet. While a
-- row exists, the target value counts as in use even if a later change has
-- already moved the stored value on, so a tier that a pending patch may still
-- apply cannot be deleted.
CREATE TABLE IF NOT EXISTS argo_workflow_priority_reservations (
    id BIGSERIAL PRIMARY KEY,
    change_id VARCHAR(64) NOT NULL,
    workflow_id BIGINT NOT NULL,
    priority_value INTEGER NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uniq_argo_workflow_priority_reservations_change UNIQUE (change_id)
);

--bun:split

CREATE INDEX IF NOT EXISTS idx_argo_workflow_priority_reservations_value ON argo_workflow_priority_reservations (priority_value);

--bun:split

CREATE INDEX IF NOT EXISTS idx_argo_workflow_priority_reservations_workflow ON argo_workflow_priority_reservations (workflow_id);
