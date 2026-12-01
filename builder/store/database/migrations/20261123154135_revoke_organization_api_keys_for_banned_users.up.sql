-- Keep this file in a single PostgreSQL query so the guards and backfill commit together.
-- Drain transactions that already locked user rows before taking the key table DDL lock.
LOCK TABLE users IN EXCLUSIVE MODE;

CREATE FUNCTION revoke_organization_api_keys_on_ban() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE access_tokens
    SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP
    WHERE bound_user_uuid = NEW.uuid
      AND app = 'aigateway'
      AND deleted_at IS NULL;
    RETURN NEW;
END;
$$;

CREATE TRIGGER revoke_organization_api_keys_on_ban
AFTER UPDATE OF account_status ON users
FOR EACH ROW
WHEN (OLD.account_status IS DISTINCT FROM NEW.account_status AND NEW.account_status = 'banned')
EXECUTE FUNCTION revoke_organization_api_keys_on_ban();

CREATE FUNCTION reject_organization_api_key_binding_to_banned_user() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    bound_status users.account_status%TYPE;
BEGIN
    -- Lock the user even when active so a concurrent ban waits for the insert to commit.
    SELECT account_status INTO bound_status
    FROM users
    WHERE uuid = NEW.bound_user_uuid
    FOR SHARE;

    IF bound_status = 'banned' THEN
        RAISE EXCEPTION 'cannot bind an organization API key to a banned user'
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER reject_organization_api_key_binding_to_banned_user
BEFORE INSERT ON access_tokens
FOR EACH ROW
WHEN (NEW.bound_user_uuid IS NOT NULL AND NEW.app = 'aigateway')
EXECUTE FUNCTION reject_organization_api_key_binding_to_banned_user();

-- Apply the same revocation policy to accounts banned before the guards were installed.
UPDATE access_tokens AS token
SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP
FROM users AS bound_user
WHERE token.bound_user_uuid = bound_user.uuid
  AND token.app = 'aigateway'
  AND token.deleted_at IS NULL
  AND bound_user.account_status = 'banned';
