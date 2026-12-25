package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestCredentialStore_CreateFindListAndDuplicate(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCredential)

	ctx := context.Background()
	store := database.NewCredentialStoreWithDB(db)

	credential := &database.Credential{
		NamespaceUUID:  "user-1",
		CredentialName: "gitlab-devops",
		Provider:       "generic",
		AuthType:       "bearer_token",
		Description:    "",
		SecretBackend:  "postgres_encrypted",
		SecretRef:      "pgp://credential_secrets/1",
		Status:         "active",
	}
	created, err := store.Create(ctx, credential)
	require.NoError(t, err)
	require.NotZero(t, created.ID)

	found, err := store.FindByName(ctx, "user-1", "gitlab-devops")
	require.NoError(t, err)
	require.Equal(t, created.ID, found.ID)
	require.Empty(t, found.Description)

	_, err = store.Create(ctx, &database.Credential{
		NamespaceUUID:  "user-2",
		CredentialName: "gitlab-devops",
		Provider:       "generic",
		AuthType:       "bearer_token",
		Description:    "Other user",
		SecretBackend:  "postgres_encrypted",
		SecretRef:      "pgp://credential_secrets/3",
		Status:         "active",
	})
	require.NoError(t, err)

	_, err = store.Create(ctx, &database.Credential{
		NamespaceUUID:  "user-1",
		CredentialName: "revoked-token",
		Provider:       "generic",
		AuthType:       "bearer_token",
		Description:    "Revoked",
		SecretBackend:  "postgres_encrypted",
		SecretRef:      "pgp://credential_secrets/4",
		Status:         "revoked",
	})
	require.NoError(t, err)

	credentials, total, err := store.ListByUser(ctx, "user-1", types.CredentialFilter{}, 20, 1)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, credentials, 1)
	require.Equal(t, "gitlab-devops", credentials[0].CredentialName)

	credentials, total, err = store.ListByUser(ctx, "user-1", types.CredentialFilter{Search: "DEVOPS"}, 20, 1)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, credentials, 1)
	require.Equal(t, "gitlab-devops", credentials[0].CredentialName)

	credentials, total, err = store.ListByUser(ctx, "user-1", types.CredentialFilter{Search: "missing"}, 20, 1)
	require.NoError(t, err)
	require.Equal(t, 0, total)
	require.Empty(t, credentials)

	_, err = store.Create(ctx, &database.Credential{
		NamespaceUUID:  "user-1",
		CredentialName: "gitlab-devops",
		Provider:       "generic",
		AuthType:       "bearer_token",
		Description:    "Duplicate",
		SecretBackend:  "postgres_encrypted",
		SecretRef:      "pgp://credential_secrets/2",
		Status:         "active",
	})
	require.ErrorIs(t, err, errorx.ErrDatabaseDuplicateKey)
}

func TestCredentialSecretStore_CreateUpdateDelete(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCredential)
	ctx := context.Background()
	store := database.NewCredentialSecretStoreWithDB(db)

	created, err := store.Create(ctx, &database.CredentialSecret{
		SecretCiphertext: []byte("cipher-v1"),
		SecretNonce:      []byte("nonce-v1"),
		SecretVersion:    1,
		KMSKeyID:         "local-master-key-v1",
	})
	require.NoError(t, err)
	require.NotZero(t, created.ID)

	err = store.UpdateCipher(ctx, created.ID, []byte("cipher-v2"), []byte("nonce-v2"), 2, "local-master-key-v2")
	require.NoError(t, err)

	found, err := store.FindByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, []byte("cipher-v2"), found.SecretCiphertext)
	require.Equal(t, []byte("nonce-v2"), found.SecretNonce)
	require.Equal(t, 2, found.SecretVersion)
	require.Equal(t, "local-master-key-v2", found.KMSKeyID)

	require.NoError(t, store.Delete(ctx, created.ID))
	_, err = store.FindByID(ctx, created.ID)
	require.ErrorIs(t, err, errorx.ErrNotFound)
}

func TestTaskCredentialGrantStore_CreateBatchListAndRevoke(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCredential)

	ctx := context.Background()
	credentialStore := database.NewCredentialStoreWithDB(db)
	grantStore := database.NewTaskCredentialGrantStoreWithDB(db)

	credential, err := credentialStore.Create(ctx, &database.Credential{
		NamespaceUUID:  "user-1",
		CredentialName: "gitlab-devops",
		Provider:       "generic",
		AuthType:       "bearer_token",
		Description:    "GitLab",
		SecretBackend:  "postgres_encrypted",
		SecretRef:      "pgp://credential_secrets/1",
		Status:         "active",
	})
	require.NoError(t, err)

	expiresAt := time.Now().UTC().Add(time.Hour)
	created, err := grantStore.CreateBatchWithAuditLogs(ctx, []*database.TaskCredentialGrant{
		{
			TaskID:       "task-1",
			SessionID:    "session-1",
			AgentID:      "agent-1",
			CredentialID: credential.ID,
			ExpiresAt:    expiresAt,
		},
	}, []*database.CredentialAuditLog{
		{
			NamespaceUUID: "user-1",
			AgentID:       "agent-1",
			TaskID:        "task-1",
			SessionID:     "session-1",
			CredentialID:  credential.ID,
			Provider:      "generic",
			Action:        "credential_grant_create",
			Result:        "success",
		},
	})
	require.NoError(t, err)
	require.Len(t, created, 1)
	require.NotZero(t, created[0].ID)

	grants, err := grantStore.ListBySessionID(ctx, "session-1")
	require.NoError(t, err)
	require.Len(t, grants, 1)
	require.Equal(t, credential.ID, grants[0].CredentialID)

	validGrant, validCredential, err := grantStore.FindValidBySessionAndCredentialID(ctx, "session-1", credential.ID)
	require.NoError(t, err)
	require.Equal(t, grants[0].ID, validGrant.ID)
	require.Equal(t, credential.ID, validCredential.ID)

	require.NoError(t, credentialStore.MarkRevoked(ctx, credential.ID))
	_, _, err = grantStore.FindValidBySessionAndCredentialID(ctx, "session-1", credential.ID)
	require.True(t, errors.Is(err, errorx.ErrNotFound), "expected ErrNotFound for revoked credential, got %v", err)

	revoked, err := grantStore.RevokeBySessionID(ctx, "session-1")
	require.NoError(t, err)
	require.Equal(t, int64(1), revoked)

	_, _, err = grantStore.FindValidBySessionAndCredentialID(ctx, "session-1", credential.ID)
	require.True(t, errors.Is(err, errorx.ErrNotFound), "expected ErrNotFound, got %v", err)
}

// sqlFixturesCredential shares exact SQL and columns and decodes only the selected test.
var sqlFixturesCredential = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertCredentials_0119b9d":          `INSERT INTO "credentials" ("id", "namespace_uuid", "credential_name", "provider", "auth_type", "description", "secret_backend", "secret_ref", "metadata", "status", "expires_at", "last_used_at", "archived_at", "created_at", "updated_at") VALUES (DEFAULT, 'user-1', 'gitlab-devops', 'generic', 'bearer_token', DEFAULT, 'postgres_encrypted', 'pgp://credential_secrets/1', DEFAULT, 'active', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "metadata", "expires_at", "last_used_at", "archived_at", "created_at", "updated_at"`,
		"selectCredentials_0e9a536":          `SELECT "credential"."id", "credential"."namespace_uuid", "credential"."credential_name", "credential"."provider", "credential"."auth_type", "credential"."description", "credential"."secret_backend", "credential"."secret_ref", "credential"."metadata", "credential"."status", "credential"."expires_at", "credential"."last_used_at", "credential"."archived_at", "credential"."created_at", "credential"."updated_at" FROM "credentials" AS "credential" WHERE (namespace_uuid = 'user-1') AND (credential_name = 'gitlab-devops')`,
		"insertCredentials_7b672a3":          `INSERT INTO "credentials" ("id", "namespace_uuid", "credential_name", "provider", "auth_type", "description", "secret_backend", "secret_ref", "metadata", "status", "expires_at", "last_used_at", "archived_at", "created_at", "updated_at") VALUES (DEFAULT, 'user-2', 'gitlab-devops', 'generic', 'bearer_token', 'Other user', 'postgres_encrypted', 'pgp://credential_secrets/3', DEFAULT, 'active', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "metadata", "expires_at", "last_used_at", "archived_at", "created_at", "updated_at"`,
		"insertCredentials_c2b9634":          `INSERT INTO "credentials" ("id", "namespace_uuid", "credential_name", "provider", "auth_type", "description", "secret_backend", "secret_ref", "metadata", "status", "expires_at", "last_used_at", "archived_at", "created_at", "updated_at") VALUES (DEFAULT, 'user-1', 'revoked-token', 'generic', 'bearer_token', 'Revoked', 'postgres_encrypted', 'pgp://credential_secrets/4', DEFAULT, 'revoked', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "metadata", "expires_at", "last_used_at", "archived_at", "created_at", "updated_at"`,
		"selectCredentials_7e6cab9":          `SELECT count(*) FROM "credentials" AS "credential" WHERE (namespace_uuid = 'user-1') AND (status = 'active')`,
		"selectCredentials_6f35841":          `SELECT "credential"."id", "credential"."namespace_uuid", "credential"."credential_name", "credential"."provider", "credential"."auth_type", "credential"."description", "credential"."secret_backend", "credential"."secret_ref", "credential"."metadata", "credential"."status", "credential"."expires_at", "credential"."last_used_at", "credential"."archived_at", "credential"."created_at", "credential"."updated_at" FROM "credentials" AS "credential" WHERE (namespace_uuid = 'user-1') AND (status = 'active') ORDER BY "id" DESC LIMIT 20`,
		"selectCredentials_4915ded":          `SELECT count(*) FROM "credentials" AS "credential" WHERE (namespace_uuid = 'user-1') AND (status = 'active') AND (LOWER(credential_name) LIKE LOWER('%DEVOPS%'))`,
		"selectCredentials_7eebc5e":          `SELECT "credential"."id", "credential"."namespace_uuid", "credential"."credential_name", "credential"."provider", "credential"."auth_type", "credential"."description", "credential"."secret_backend", "credential"."secret_ref", "credential"."metadata", "credential"."status", "credential"."expires_at", "credential"."last_used_at", "credential"."archived_at", "credential"."created_at", "credential"."updated_at" FROM "credentials" AS "credential" WHERE (namespace_uuid = 'user-1') AND (status = 'active') AND (LOWER(credential_name) LIKE LOWER('%DEVOPS%')) ORDER BY "id" DESC LIMIT 20`,
		"selectCredentials_1dadf49":          `SELECT count(*) FROM "credentials" AS "credential" WHERE (namespace_uuid = 'user-1') AND (status = 'active') AND (LOWER(credential_name) LIKE LOWER('%missing%'))`,
		"selectCredentials_70e1ce4":          `SELECT "credential"."id", "credential"."namespace_uuid", "credential"."credential_name", "credential"."provider", "credential"."auth_type", "credential"."description", "credential"."secret_backend", "credential"."secret_ref", "credential"."metadata", "credential"."status", "credential"."expires_at", "credential"."last_used_at", "credential"."archived_at", "credential"."created_at", "credential"."updated_at" FROM "credentials" AS "credential" WHERE (namespace_uuid = 'user-1') AND (status = 'active') AND (LOWER(credential_name) LIKE LOWER('%missing%')) ORDER BY "id" DESC LIMIT 20`,
		"insertCredentials_1060e7d":          `INSERT INTO "credentials" ("id", "namespace_uuid", "credential_name", "provider", "auth_type", "description", "secret_backend", "secret_ref", "metadata", "status", "expires_at", "last_used_at", "archived_at", "created_at", "updated_at") VALUES (DEFAULT, 'user-1', 'gitlab-devops', 'generic', 'bearer_token', 'Duplicate', 'postgres_encrypted', 'pgp://credential_secrets/2', DEFAULT, 'active', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "metadata", "expires_at", "last_used_at", "archived_at", "created_at", "updated_at"`,
		"selectTaskCredentialGrants_6fee315": `SELECT "task_credential_grant"."id", "task_credential_grant"."task_id", "task_credential_grant"."session_id", "task_credential_grant"."agent_id", "task_credential_grant"."credential_id", "task_credential_grant"."expires_at", "task_credential_grant"."created_at", "task_credential_grant"."updated_at" FROM "task_credential_grants" AS "task_credential_grant" WHERE (session_id = 'session-1') AND (expires_at > NOW()) ORDER BY "id" DESC`,
		"selectCredentials_7c62c63":          `SELECT "credential"."id", "credential"."namespace_uuid", "credential"."credential_name", "credential"."provider", "credential"."auth_type", "credential"."description", "credential"."secret_backend", "credential"."secret_ref", "credential"."metadata", "credential"."status", "credential"."expires_at", "credential"."last_used_at", "credential"."archived_at", "credential"."created_at", "credential"."updated_at" FROM "credentials" AS "credential" WHERE (id = 5)`,
		"selectCredentialSecrets_ad83272":    `SELECT "credential_secret"."id", "credential_secret"."secret_ciphertext", "credential_secret"."secret_nonce", "credential_secret"."secret_version", "credential_secret"."kms_key_id", "credential_secret"."created_at", "credential_secret"."updated_at" FROM "credential_secrets" AS "credential_secret" WHERE (id = 1)`,
	},
	Columns: map[string][]string{
		"credentialsFields_09edd10":          {"id", "namespace_uuid", "credential_name", "provider", "auth_type", "description", "secret_backend", "secret_ref", "metadata", "status", "expires_at", "last_used_at", "archived_at", "created_at", "updated_at"},
		"credentialsFields_2ea47f0":          {"id", "metadata", "expires_at", "last_used_at", "archived_at", "created_at", "updated_at"},
		"taskCredentialGrantsFields_7bf8a85": {"id", "task_id", "session_id", "agent_id", "credential_id", "expires_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestCredentialStore_CreateFindListAndDuplicate": {
			"default": `[
{"columns":["id","description","metadata","expires_at","last_used_at","archived_at","created_at","updated_at"],"rows":[[1,null,null,null,null,null,{"time":"2026-11-04T17:38:14.48966Z"},{"time":"2026-11-04T17:38:14.48966Z"}]],"unordered":true,"sql_ref":"insertCredentials_0119b9d"},
{"rows":[[1,"user-1","gitlab-devops","generic","bearer_token",null,"postgres_encrypted","pgp://credential_secrets/1",null,"active",null,null,null,{"time":"2026-11-04T17:38:14.48966Z"},{"time":"2026-11-04T17:38:14.48966Z"}]],"sql_ref":"selectCredentials_0e9a536","columns_ref":"credentialsFields_09edd10"},
{"rows":[[2,null,null,null,null,{"time":"2026-11-04T17:38:14.48966Z"},{"time":"2026-11-04T17:38:14.48966Z"}]],"sql_ref":"insertCredentials_7b672a3","columns_ref":"credentialsFields_2ea47f0"},
{"rows":[[3,null,null,null,null,{"time":"2026-11-04T17:38:14.48966Z"},{"time":"2026-11-04T17:38:14.48966Z"}]],"sql_ref":"insertCredentials_c2b9634","columns_ref":"credentialsFields_2ea47f0"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectCredentials_7e6cab9"},
{"rows":[[1,"user-1","gitlab-devops","generic","bearer_token",null,"postgres_encrypted","pgp://credential_secrets/1",null,"active",null,null,null,{"time":"2026-11-04T17:38:14.48966Z"},{"time":"2026-11-04T17:38:14.48966Z"}]],"sql_ref":"selectCredentials_6f35841","columns_ref":"credentialsFields_09edd10"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectCredentials_4915ded"},
{"rows":[[1,"user-1","gitlab-devops","generic","bearer_token",null,"postgres_encrypted","pgp://credential_secrets/1",null,"active",null,null,null,{"time":"2026-11-04T17:38:14.48966Z"},{"time":"2026-11-04T17:38:14.48966Z"}]],"sql_ref":"selectCredentials_7eebc5e","columns_ref":"credentialsFields_09edd10"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectCredentials_1dadf49"},
{"sql_ref":"selectCredentials_70e1ce4","columns_ref":"credentialsFields_09edd10"},
{"error":"ERROR: duplicate key value violates unique constraint \"idx_credentials_namespace_name_unique\" (SQLSTATE=23505)","sql_ref":"insertCredentials_1060e7d"}
]`,
			"saas": `[
{"columns":["id","description","metadata","expires_at","last_used_at","archived_at","created_at","updated_at"],"rows":[[1,null,null,null,null,null,{"time":"2026-11-04T17:39:09.675493Z"},{"time":"2026-11-04T17:39:09.675493Z"}]],"unordered":true,"sql_ref":"insertCredentials_0119b9d"},
{"rows":[[1,"user-1","gitlab-devops","generic","bearer_token",null,"postgres_encrypted","pgp://credential_secrets/1",null,"active",null,null,null,{"time":"2026-11-04T17:39:09.675493Z"},{"time":"2026-11-04T17:39:09.675493Z"}]],"sql_ref":"selectCredentials_0e9a536","columns_ref":"credentialsFields_09edd10"},
{"rows":[[2,null,null,null,null,{"time":"2026-11-04T17:39:09.675493Z"},{"time":"2026-11-04T17:39:09.675493Z"}]],"sql_ref":"insertCredentials_7b672a3","columns_ref":"credentialsFields_2ea47f0"},
{"rows":[[3,null,null,null,null,{"time":"2026-11-04T17:39:09.675493Z"},{"time":"2026-11-04T17:39:09.675493Z"}]],"sql_ref":"insertCredentials_c2b9634","columns_ref":"credentialsFields_2ea47f0"},
{"rows":[[1,"user-1","gitlab-devops","generic","bearer_token",null,"postgres_encrypted","pgp://credential_secrets/1",null,"active",null,null,null,{"time":"2026-11-04T17:39:09.675493Z"},{"time":"2026-11-04T17:39:09.675493Z"}]],"sql_ref":"selectCredentials_6f35841","columns_ref":"credentialsFields_09edd10"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectCredentials_7e6cab9"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectCredentials_4915ded"},
{"rows":[[1,"user-1","gitlab-devops","generic","bearer_token",null,"postgres_encrypted","pgp://credential_secrets/1",null,"active",null,null,null,{"time":"2026-11-04T17:39:09.675493Z"},{"time":"2026-11-04T17:39:09.675493Z"}]],"sql_ref":"selectCredentials_7eebc5e","columns_ref":"credentialsFields_09edd10"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectCredentials_1dadf49"},
{"sql_ref":"selectCredentials_70e1ce4","columns_ref":"credentialsFields_09edd10"},
{"error":"ERROR: duplicate key value violates unique constraint \"idx_credentials_namespace_name_unique\" (SQLSTATE=23505)","sql_ref":"insertCredentials_1060e7d"}
]`,
		},
		"TestTaskCredentialGrantStore_CreateBatchListAndRevoke": {
			"default": `[
{"sql":"INSERT INTO \"credentials\" (\"id\", \"namespace_uuid\", \"credential_name\", \"provider\", \"auth_type\", \"description\", \"secret_backend\", \"secret_ref\", \"metadata\", \"status\", \"expires_at\", \"last_used_at\", \"archived_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-1', 'gitlab-devops', 'generic', 'bearer_token', 'GitLab', 'postgres_encrypted', 'pgp://credential_secrets/1', DEFAULT, 'active', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"metadata\", \"expires_at\", \"last_used_at\", \"archived_at\", \"created_at\", \"updated_at\"","rows":[[5,null,null,null,null,{"time":"2026-11-04T17:38:14.529448Z"},{"time":"2026-11-04T17:38:14.529448Z"}]],"columns_ref":"credentialsFields_2ea47f0"},
{"tx":"begin"},
{"sql":"INSERT INTO \"task_credential_grants\" (\"id\", \"task_id\", \"session_id\", \"agent_id\", \"credential_id\", \"expires_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'task-1', 'session-1', 'agent-1', 5, '{{timestamp}}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:38:14.529448Z"},{"time":"2026-11-04T17:38:14.529448Z"}]]},
{"sql":"INSERT INTO \"credential_audit_logs\" (\"id\", \"namespace_uuid\", \"agent_id\", \"task_id\", \"session_id\", \"credential_id\", \"provider\", \"action\", \"result\", \"reason\", \"trace_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user-1', 'agent-1', 'task-1', 'session-1', 5, 'generic', 'credential_grant_create', 'success', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"reason\", \"trace_id\", \"created_at\", \"updated_at\"","columns":["id","reason","trace_id","created_at","updated_at"],"rows":[[1,null,null,{"time":"2026-11-04T17:38:14.529448Z"},{"time":"2026-11-04T17:38:14.529448Z"}]]},
{"tx":"commit"},
{"sql":"SELECT \"task_credential_grant\".\"id\", \"task_credential_grant\".\"task_id\", \"task_credential_grant\".\"session_id\", \"task_credential_grant\".\"agent_id\", \"task_credential_grant\".\"credential_id\", \"task_credential_grant\".\"expires_at\", \"task_credential_grant\".\"created_at\", \"task_credential_grant\".\"updated_at\" FROM \"task_credential_grants\" AS \"task_credential_grant\" WHERE (session_id = 'session-1') ORDER BY \"id\" DESC","rows":[[1,"task-1","session-1","agent-1",5,{"time":"2026-11-04T18:38:14.531059Z"},{"time":"2026-11-04T17:38:14.529448Z"},{"time":"2026-11-04T17:38:14.529448Z"}]],"columns_ref":"taskCredentialGrantsFields_7bf8a85"},
{"rows":[[1,"task-1","session-1","agent-1",5,{"time":"2026-11-04T18:38:14.531059Z"},{"time":"2026-11-04T17:38:14.529448Z"},{"time":"2026-11-04T17:38:14.529448Z"}]],"sql_ref":"selectTaskCredentialGrants_6fee315","columns_ref":"taskCredentialGrantsFields_7bf8a85"},
{"rows":[[5,"user-1","gitlab-devops","generic","bearer_token","GitLab","postgres_encrypted","pgp://credential_secrets/1",null,"active",null,null,null,{"time":"2026-11-04T17:38:14.529448Z"},{"time":"2026-11-04T17:38:14.529448Z"}]],"sql_ref":"selectCredentials_7c62c63","columns_ref":"credentialsFields_09edd10"},
{"sql":"UPDATE \"credentials\" AS \"credential\" SET status = 'revoked', updated_at = NOW() WHERE (id = 5)","affected":1},
{"rows":[[1,"task-1","session-1","agent-1",5,{"time":"2026-11-04T18:38:14.531059Z"},{"time":"2026-11-04T17:38:14.529448Z"},{"time":"2026-11-04T17:38:14.529448Z"}]],"sql_ref":"selectTaskCredentialGrants_6fee315","columns_ref":"taskCredentialGrantsFields_7bf8a85"},
{"rows":[[5,"user-1","gitlab-devops","generic","bearer_token","GitLab","postgres_encrypted","pgp://credential_secrets/1",null,"revoked",null,null,null,{"time":"2026-11-04T17:38:14.529448Z"},{"time":"2026-11-04T17:38:14.529448Z"}]],"sql_ref":"selectCredentials_7c62c63","columns_ref":"credentialsFields_09edd10"},
{"sql":"UPDATE \"task_credential_grants\" AS \"task_credential_grant\" SET expires_at = NOW() WHERE (session_id = 'session-1') AND (expires_at > NOW())","affected":1},
{"sql_ref":"selectTaskCredentialGrants_6fee315","columns_ref":"taskCredentialGrantsFields_7bf8a85"}
]`,
		},
		"TestCredentialSecretStore_CreateUpdateDelete": {
			"default": `[
{"sql":"INSERT INTO \"credential_secrets\" (\"id\", \"secret_ciphertext\", \"secret_nonce\", \"secret_version\", \"kms_key_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '\\x6369706865722d7631', '\\x6e6f6e63652d7631', 1, 'local-master-key-v1', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:41.478182Z"},{"time":"2026-11-04T17:18:41.478182Z"}]]},
{"sql":"UPDATE \"credential_secrets\" AS \"credential_secret\" SET secret_ciphertext = '\\x6369706865722d7632', secret_nonce = '\\x6e6f6e63652d7632', secret_version = 2, kms_key_id = 'local-master-key-v2', updated_at = NOW() WHERE (id = 1)","affected":1},
{"columns":["id","secret_ciphertext","secret_nonce","secret_version","kms_key_id","created_at","updated_at"],"rows":[[1,{"text":"cipher-v2"},{"text":"nonce-v2"},2,"local-master-key-v2",{"time":"2026-11-04T17:18:41.478182Z"},{"time":"2026-11-04T17:18:41.478182Z"}]],"sql_ref":"selectCredentialSecrets_ad83272"},
{"sql":"DELETE FROM \"credential_secrets\" AS \"credential_secret\" WHERE (id = 1)","affected":1},
{"columns":["id","secret_ciphertext","secret_nonce","secret_version","kms_key_id","created_at","updated_at"],"sql_ref":"selectCredentialSecrets_ad83272"}
]`,
		},
	},
})
