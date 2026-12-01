SET statement_timeout = 0;

--bun:split

ALTER TABLE agent_instances
    DROP CONSTRAINT agent_instances_publication_state_check,
    DROP CONSTRAINT agent_instances_kind_shape_check,
    ADD CONSTRAINT agent_instances_publication_state_check CHECK (publication_state IN ('deployed', 'undeployed', 'deploying', 'needs_reconciliation', 'deleting')),
    ADD CONSTRAINT agent_instances_kind_shape_check CHECK (
        (kind = 'logical' AND effective_mode IS NOT NULL AND storage_policy IS NOT NULL AND (
            (publication_state = 'deployed' AND blueprint IS NOT NULL AND blueprint_sha256 IS NOT NULL) OR
            (publication_state IN ('undeployed', 'deleting') AND blueprint IS NULL AND blueprint_sha256 IS NULL)
        )) OR
        (kind = 'runtime' AND deletion_started_at IS NULL AND blueprint IS NULL AND blueprint_sha256 IS NULL AND
            ((effective_mode IS NULL AND storage_policy IS NULL) OR (effective_mode IS NOT NULL AND storage_policy IS NOT NULL)))
    );
