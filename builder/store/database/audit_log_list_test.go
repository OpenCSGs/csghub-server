package database_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAuditLogStore_List(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAuditLogList)
	ctx := context.Background()

	store := database.NewAuditLogStoreWithDB(db)
	require.NoError(t, store.Create(ctx, &database.AuditLog{
		TableName:   "models",
		Action:      "update",
		OperatorID:  "u1",
		UserName:    "alice",
		BearerToken: "t1",
		AuthType:    "jwt",
		Before:      json.RawMessage(`{"id":1}`),
		After:       json.RawMessage(`{"id":1,"name":"m1"}`),
	}))
	require.NoError(t, store.Create(ctx, &database.AuditLog{
		TableName:   "repositories",
		Action:      "deletion",
		OperatorID:  "u2",
		UserName:    "bob",
		BearerToken: "t2",
		AuthType:    "apikey",
		Before:      json.RawMessage(`{"id":2}`),
		After:       json.RawMessage(`null`),
	}))

	req := types.QueryAuditLogReq{
		UserName:  "ali",
		Action:    "update",
		TableName: "models",
		AuthType:  "jwt",
		Page:      1,
		Per:       10,
	}
	logs, total, err := store.List(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, logs, 1)
	require.Equal(t, "alice", logs[0].UserName)

	start := time.Now().AddDate(0, 0, 1)
	req = types.QueryAuditLogReq{
		StartDate: &start,
		Page:      1,
		Per:       10,
	}
	logs, total, err = store.List(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 0, total)
	require.Len(t, logs, 0)
}

// sqlFixturesAuditLogList shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAuditLogList = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Columns: map[string][]string{
		"auditLogsFields_18fe979": {"id", "table_name", "action", "operator_id", "before", "after", "user_name", "bearer_token", "ip_address", "auth_type", "resource_id", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAuditLogStore_List": {
			"default": `[
{"sql":"INSERT INTO \"audit_logs\" (\"id\", \"table_name\", \"action\", \"operator_id\", \"before\", \"after\", \"user_name\", \"bearer_token\", \"ip_address\", \"auth_type\", \"resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'models', 'update', 'u1', '{\"id\":1}', '{\"id\":1,\"name\":\"m1\"}', 'alice', DEFAULT, DEFAULT, 'jwt', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"bearer_token\", \"ip_address\", \"resource_id\", \"created_at\", \"updated_at\"","columns":["id","bearer_token","ip_address","resource_id","created_at","updated_at"],"rows":[[1,null,null,null,{"time":"2026-11-04T17:18:40.983672Z"},{"time":"2026-11-04T17:18:40.983672Z"}]]},
{"sql":"INSERT INTO \"audit_logs\" (\"id\", \"table_name\", \"action\", \"operator_id\", \"before\", \"after\", \"user_name\", \"bearer_token\", \"ip_address\", \"auth_type\", \"resource_id\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'repositories', 'deletion', 'u2', '{\"id\":2}', 'null', 'bob', DEFAULT, DEFAULT, 'apikey', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"bearer_token\", \"ip_address\", \"resource_id\", \"created_at\", \"updated_at\"","columns":["id","bearer_token","ip_address","resource_id","created_at","updated_at"],"rows":[[2,null,null,null,{"time":"2026-11-04T17:18:40.983672Z"},{"time":"2026-11-04T17:18:40.983672Z"}]]},
{"sql":"SELECT count(*) FROM \"audit_logs\" AS \"audit_log\" WHERE (lower(user_name) LIKE lower('%ali%')) AND (action = 'update') AND (table_name = 'models') AND (auth_type = 'jwt')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"audit_log\".\"id\", \"audit_log\".\"table_name\", \"audit_log\".\"action\", \"audit_log\".\"operator_id\", \"audit_log\".\"before\", \"audit_log\".\"after\", \"audit_log\".\"user_name\", \"audit_log\".\"bearer_token\", \"audit_log\".\"ip_address\", \"audit_log\".\"auth_type\", \"audit_log\".\"resource_id\", \"audit_log\".\"created_at\", \"audit_log\".\"updated_at\" FROM \"audit_logs\" AS \"audit_log\" WHERE (lower(user_name) LIKE lower('%ali%')) AND (action = 'update') AND (table_name = 'models') AND (auth_type = 'jwt') ORDER BY \"id\" DESC LIMIT 10","rows":[[1,"models","update","u1",{"text":"{\"id\": 1}"},{"text":"{\"id\": 1, \"name\": \"m1\"}"},"alice",null,null,"jwt",null,{"time":"2026-11-04T17:18:40.983672Z"},{"time":"2026-11-04T17:18:40.983672Z"}]],"columns_ref":"auditLogsFields_18fe979"},
{"sql":"SELECT count(*) FROM \"audit_logs\" AS \"audit_log\" WHERE (created_at >= '{{timestamp}}')","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"audit_log\".\"id\", \"audit_log\".\"table_name\", \"audit_log\".\"action\", \"audit_log\".\"operator_id\", \"audit_log\".\"before\", \"audit_log\".\"after\", \"audit_log\".\"user_name\", \"audit_log\".\"bearer_token\", \"audit_log\".\"ip_address\", \"audit_log\".\"auth_type\", \"audit_log\".\"resource_id\", \"audit_log\".\"created_at\", \"audit_log\".\"updated_at\" FROM \"audit_logs\" AS \"audit_log\" WHERE (created_at >= '{{timestamp}}') ORDER BY \"id\" DESC LIMIT 10","columns_ref":"auditLogsFields_18fe979"}
]`,
		},
	},
})
