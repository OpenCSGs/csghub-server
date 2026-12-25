CREATE TABLE actor_restart_leases (
    instance_id bigint PRIMARY KEY REFERENCES agent_instances(id) ON DELETE CASCADE,
    token uuid NOT NULL,
    expires_at timestamptz NOT NULL
);
