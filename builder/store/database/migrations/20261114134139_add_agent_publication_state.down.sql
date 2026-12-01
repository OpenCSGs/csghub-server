SET statement_timeout = 0;

--bun:split

-- Rollback requires all undeployed/deleting draft rows, including tombstones, to be removed first.
ALTER TABLE agent_instances
    DROP CONSTRAINT agent_instances_kind_shape_check,
    DROP CONSTRAINT agent_instances_publication_state_check,
    DROP CONSTRAINT agent_instances_unpublished_private_check,
    ADD CONSTRAINT agent_instances_kind_shape_check CHECK (
        (kind = 'logical' AND effective_mode IS NOT NULL AND storage_policy IS NOT NULL AND blueprint IS NOT NULL AND blueprint_sha256 IS NOT NULL) OR
        (kind = 'runtime' AND deletion_started_at IS NULL AND blueprint IS NULL AND blueprint_sha256 IS NULL AND
            ((effective_mode IS NULL AND storage_policy IS NULL) OR (effective_mode IS NOT NULL AND storage_policy IS NOT NULL)))
    );

--bun:split

ALTER TABLE agent_instances DROP COLUMN draft_public, DROP COLUMN publication_state;
