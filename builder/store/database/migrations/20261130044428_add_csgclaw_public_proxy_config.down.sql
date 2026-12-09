SET statement_timeout = 0;

--bun:split

DELETE FROM agent_configs WHERE name = 'public_proxy.csgclaw';
