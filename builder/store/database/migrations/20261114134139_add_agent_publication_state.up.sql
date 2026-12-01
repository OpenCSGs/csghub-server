SET statement_timeout = 0;

--bun:split

ALTER TABLE agent_instances
    ADD COLUMN publication_state text NOT NULL DEFAULT 'deployed',
    ADD COLUMN draft_public boolean NOT NULL DEFAULT false;

--bun:split

ALTER TABLE agent_instances
    DROP CONSTRAINT agent_instances_kind_shape_check,
    ADD CONSTRAINT agent_instances_publication_state_check CHECK (publication_state IN ('deployed', 'undeployed', 'deleting')),
    ADD CONSTRAINT agent_instances_unpublished_private_check CHECK (publication_state = 'deployed' OR public = false),
    ADD CONSTRAINT agent_instances_kind_shape_check CHECK (
        (kind = 'logical' AND effective_mode IS NOT NULL AND storage_policy IS NOT NULL AND (
            (publication_state = 'deployed' AND blueprint IS NOT NULL AND blueprint_sha256 IS NOT NULL) OR
            (publication_state IN ('undeployed', 'deleting') AND blueprint IS NULL AND blueprint_sha256 IS NULL)
        )) OR
        (kind = 'runtime' AND publication_state = 'deployed' AND deletion_started_at IS NULL AND
            blueprint IS NULL AND blueprint_sha256 IS NULL AND
            ((effective_mode IS NULL AND storage_policy IS NULL) OR (effective_mode IS NOT NULL AND storage_policy IS NOT NULL)))
    );
