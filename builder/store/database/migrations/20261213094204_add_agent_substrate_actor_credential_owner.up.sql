SET statement_timeout = 0;

--bun:split

ALTER TABLE agent_substrate_actors
    ADD COLUMN IF NOT EXISTS credential_owner varchar NOT NULL DEFAULT '';

--bun:split

-- Backfill publisher-credentialed logical agent allocations first:
-- when the logical agent's credential_mode is not 'user', EgressPolicy URIs
-- reference the publisher's user_uuid rather than the caller's owner UUID.
-- Match both runtime_ref (accepted allocations) and live resource_key
-- (in-flight allocations where the actor row exists before runtime_ref is recorded).
UPDATE agent_substrate_actors AS a
SET credential_owner = li.user_uuid
FROM agent_allocations AS alloc
JOIN agent_instances AS li ON li.id = alloc.logical_instance_id
WHERE a.credential_owner = ''
  AND (
      alloc.runtime_ref = a.actor_uid
      OR (a.deleted_at IS NULL AND alloc.resource_key = a.actor_name AND alloc.resource_released_at IS NULL)
  )
  AND COALESCE(li.metadata->>'credential_mode', '') <> 'user'
  AND COALESCE(li.user_uuid, '') <> '';

--bun:split

-- Backfill all remaining rows (standalone actors, user-mode allocations, generic actors) from owner.
UPDATE agent_substrate_actors
SET credential_owner = owner
WHERE credential_owner = '';
