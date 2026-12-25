package database_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

func TestAuditLogStore_Create(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAuditLog)
	ctx := context.TODO()

	store := database.NewAuditLogStoreWithDB(db)
	user := database.User{
		UUID: "123e4567-e89b-12d3-a456-426614174000",
	}

	err := store.Create(ctx, &database.AuditLog{
		TableName:  "users",
		Action:     "soft_delete",
		OperatorID: user.UUID,
		Before:     json.RawMessage(`{"id": 1}`),
		After:      json.RawMessage(`{"id": 1, "deleted_at": "2020-01-01T00:00:00Z"}`),
	})
	require.Nil(t, err)
}

// sqlFixturesAuditLog shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAuditLog = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Tests: map[string]map[string]string{
		"TestAuditLogStore_Create": {
			"default": `[
{"sql":"INSERT INTO \"audit_logs\" (\"id\", \"table_name\", \"action\", \"operator_id\", \"before\", \"after\", \"user_name\", \"bearer_token\", \"ip_address\", \"auth_type\", \"resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'users', 'soft_delete', '123e4567-e89b-12d3-a456-426614174000', '{\"id\":1}', '{\"id\":1,\"deleted_at\":\"2020-01-01T00:00:00Z\"}', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"user_name\", \"bearer_token\", \"ip_address\", \"auth_type\", \"resource_id\", \"created_at\", \"updated_at\"","columns":["id","user_name","bearer_token","ip_address","auth_type","resource_id","created_at","updated_at"],"rows":[[3,null,null,null,null,null,{"time":"2026-11-04T17:18:41.010962Z"},{"time":"2026-11-04T17:18:41.010962Z"}]]}
]`,
		},
	},
})
