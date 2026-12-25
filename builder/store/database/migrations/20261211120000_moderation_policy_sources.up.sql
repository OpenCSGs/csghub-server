SET statement_timeout = 0;

--bun:split

ALTER TABLE moderation_policy_rows ADD COLUMN IF NOT EXISTS settings_version integer NOT NULL DEFAULT 0;

--bun:split

ALTER TABLE moderation_policy_rows ADD COLUMN IF NOT EXISTS encrypted_aliyun_secrets text NOT NULL DEFAULT '';

--bun:split

ALTER TABLE moderation_policy_rows ADD COLUMN IF NOT EXISTS credential_version integer NOT NULL DEFAULT 0;
