SET statement_timeout = 0;

--bun:split

-- Sandbox proxy policy for non-owners of public csgclaw runtime instances:
-- non-update requests (GET, HEAD, OPTIONS) are allowed by default, and
-- update requests need an explicit {"method", "path"} rule. The rules are the
-- update calls the public agent page already makes: send a message, answer a
-- pending confirmation, and stop generation.
INSERT INTO agent_configs (name, config)
VALUES ('public_proxy.csgclaw', '{"allow_read_methods": true, "rules": [{"method": "POST", "path": "/api/v1/agents/*/sessions/*/responses"}, {"method": "POST", "path": "/api/v1/agents/*/sessions/*/interactions/*/respond"}, {"method": "POST", "path": "/api/v1/agents/*/sessions/*/responses/cancel"}]}'::jsonb)
ON CONFLICT (name) DO NOTHING;
