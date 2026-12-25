package testutil

import "fmt"

// CredentialRevocationSQL embeds the five ordered revocation statements in
// lifecycle fixtures. The caller supplies the locked subject and verified actor.
func CredentialRevocationSQL(id int64, subject, actor, event string) string {
	return fmt.Sprintf(`
{"columns":["tokens_valid_after"],"rows":[[{"time":"2026-12-01T00:00:00Z"}]],"sql":"UPDATE \"users\" AS \"user\" SET tokens_valid_after = GREATEST(tokens_valid_after, clock_timestamp()) WHERE (id = %[1]d) AND \"user\".\"deleted_at\" IS NULL RETURNING tokens_valid_after"},
{"affected":0,"sql":"UPDATE \"access_tokens\" AS \"access_token\" SET is_active = FALSE, deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (((app <> 'aigateway' OR COALESCE(ns_uuid, '') = '') AND user_id = %[1]d) OR (app = 'aigateway' AND ns_uuid IN (SELECT \"uuid\" FROM namespaces WHERE (namespace_type = 'user' AND user_id = %[1]d)))) AND \"access_token\".\"deleted_at\" IS NULL"},
{"columns":["id"],"rows":[],"sql":"UPDATE \"oauth_sessions\" AS \"o_auth_session\" SET status = 'revoked', revoked_reason = '%[4]s', updated_at = CURRENT_TIMESTAMP WHERE (user_uuid = '%[2]s' AND status = 'active') RETURNING id"},
{"affected":0,"sql":"INSERT INTO audit_logs (table_name, action, operator_id, resource_id, \"after\", created_at, updated_at) SELECT 'access_tokens', 'update', '%[3]s', CAST(t.id AS TEXT), jsonb_build_object ('event', CAST('%[4]s' AS TEXT), 'user_uuid', CAST('%[2]s' AS TEXT), 'namespace_uuid', t.ns_uuid, 'kind', t.token_type, 'creator', t.user_id = %[1]d, 'bound', COALESCE(t.bound_user_uuid = '%[2]s', false)), CURRENT_TIMESTAMP, CURRENT_TIMESTAMP FROM access_tokens t JOIN namespaces n ON n.uuid = t.ns_uuid WHERE n.namespace_type = 'organization' AND t.app = 'aigateway' AND t.deleted_at IS NULL AND (t.user_id = %[1]d OR t.bound_user_uuid = '%[2]s')"},
{"affected":1,"sql":"INSERT INTO \"audit_logs\" (\"table_name\", \"action\", \"operator_id\", \"resource_id\", \"after\") VALUES ('user_credentials', 'update', '%[3]s', '%[2]s', '{\"event\":\"%[4]s\",\"user_uuid\":\"%[2]s\",\"tokens_valid_after\":\"2026-12-01T00:00:00Z\",\"revoked_personal_tokens\":0,\"affected_organization_keys\":0}')"},
`, id, subject, actor, event)
}
