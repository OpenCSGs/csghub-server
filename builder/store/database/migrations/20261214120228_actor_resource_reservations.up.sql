CREATE TABLE actor_resource_reservations (
    token uuid PRIMARY KEY,
    resource_id bigint NOT NULL REFERENCES space_resources(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);
--bun:split
CREATE INDEX actor_resource_reservations_resource_expiry ON actor_resource_reservations (resource_id, expires_at);
