-- Remove the rollout guards while leaving previously revoked keys revoked.
DROP TRIGGER IF EXISTS revoke_organization_api_keys_on_ban ON users;
DROP TRIGGER IF EXISTS reject_organization_api_key_binding_to_banned_user ON access_tokens;
DROP FUNCTION IF EXISTS revoke_organization_api_keys_on_ban();
DROP FUNCTION IF EXISTS reject_organization_api_key_binding_to_banned_user();
