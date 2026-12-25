ALTER TABLE moderation_policy_rows DROP COLUMN IF EXISTS credential_version;

--bun:split

ALTER TABLE moderation_policy_rows DROP COLUMN IF EXISTS encrypted_aliyun_secrets;

--bun:split

ALTER TABLE moderation_policy_rows DROP COLUMN IF EXISTS settings_version;
