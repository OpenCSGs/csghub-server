package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestGatewayMCPServersStore_Create_FindByID_Update_Delete(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesGatewayMcpServers)

	ctx := context.TODO()

	store := database.NewGatewayMCPServersStoreWithDB(db)

	backend := &database.GatewayMCPServers{
		Name:        "test-server-unique-1",
		Description: "desc",
		Protocol:    "streamable",
		URL:         "http://localhost/mcp",
		Headers:     map[string]any{"X-Token": "secret"},
		ConfigHash:  "hash-test-server-1",
	}

	created, err := store.Create(ctx, backend)
	require.NoError(t, err)
	require.NotZero(t, created.ID)
	require.Equal(t, backend.Name, created.Name)
	require.Equal(t, backend.URL, created.URL)

	found, err := store.FindByID(ctx, created.ID)
	require.NoError(t, err)
	require.NotNil(t, found)
	require.Equal(t, created.ID, found.ID)

	// Update: use GetMCPServer to get table model for Update
	toUpdate, err := store.GetMCPServer(ctx, created.ID)
	require.NoError(t, err)
	require.NotNil(t, toUpdate)
	toUpdate.Description = "updated-desc"
	toUpdate.URL = "http://other/mcp"
	err = store.Update(ctx, toUpdate)
	require.NoError(t, err)

	found2, err := store.FindByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, "updated-desc", found2.Description)
	require.Equal(t, "http://other/mcp", found2.URL)

	// Delete
	err = store.Delete(ctx, created.ID)
	require.NoError(t, err)

	notFound, err := store.FindByID(ctx, created.ID)
	require.NoError(t, err)
	require.Nil(t, notFound)
}

func TestGatewayMCPServersStore_List_ListAll_IsNameExists(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesGatewayMcpServers)

	ctx := context.TODO()

	store := database.NewGatewayMCPServersStoreWithDB(db)

	b1 := &database.GatewayMCPServers{
		Name: "server-a-unique", Protocol: "streamable", URL: "http://a/mcp", ConfigHash: "hash-a",
	}
	b2 := &database.GatewayMCPServers{
		Name: "server-b-unique", Protocol: "streamable", URL: "http://b/mcp", ConfigHash: "hash-b",
	}
	created1, err := store.Create(ctx, b1)
	require.NoError(t, err)
	created2, err := store.Create(ctx, b2)
	require.NoError(t, err)
	defer func() {
		_ = store.Delete(ctx, created1.ID)
		_ = store.Delete(ctx, created2.ID)
	}()

	// List with pagination
	list, total, err := store.List(ctx, types.GatewayMCPServerFilter{}, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, 2)
	require.GreaterOrEqual(t, len(list), 2)

	// GetMCPServers
	avail, err := store.GetMCPServers(ctx)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(avail), 2)

	// IsNameExists
	exists, err := store.IsNameExists(ctx, "server-a-unique")
	require.NoError(t, err)
	require.True(t, exists)
	exists, err = store.IsNameExists(ctx, "nonexistent-name-xyz")
	require.NoError(t, err)
	require.False(t, exists)
}

func TestGatewayMCPServersStore_GetMCPServer(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesGatewayMcpServers)

	ctx := context.TODO()

	store := database.NewGatewayMCPServersStoreWithDB(db)

	backend := &database.GatewayMCPServers{
		Name:       "get-test-server-unique",
		Protocol:   "streamable",
		URL:        "http://get-test/mcp",
		ConfigHash: "hash-get-test",
	}
	created, err := store.Create(ctx, backend)
	require.NoError(t, err)
	defer func() { _ = store.Delete(ctx, created.ID) }()

	// GetMCPServer returns table model (not view)
	got, err := store.GetMCPServer(ctx, created.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, created.ID, got.ID)
	require.Equal(t, "get-test-server-unique", got.Name)
	require.Equal(t, "http://get-test/mcp", got.URL)

	// Not found
	got, err = store.GetMCPServer(ctx, 999999)
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestGatewayMCPServersStore_GetMCPServers(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesGatewayMcpServers)
	ctx := context.TODO()

	store := database.NewGatewayMCPServersStoreWithDB(db)

	all, err := store.GetMCPServers(ctx)
	require.NoError(t, err)
	// Returns a slice (may be empty)
	require.GreaterOrEqual(t, len(all), 0)
}

func TestGatewayMCPServersStore_List_WithFilters(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesGatewayMcpServers)
	ctx := context.TODO()

	store := database.NewGatewayMCPServersStoreWithDB(db)

	// List with empty filter
	list, total, err := store.List(ctx, types.GatewayMCPServerFilter{}, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, 0)
	require.GreaterOrEqual(t, len(list), 0)

	// List with search filter (fuzzy)
	filter := types.GatewayMCPServerFilter{Search: "server-a"}
	list, total, err = store.List(ctx, filter, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, 0)
	require.GreaterOrEqual(t, len(list), 0)

	// List with status filter
	status := "connected"
	filter = types.GatewayMCPServerFilter{Status: &status}
	list, total, err = store.List(ctx, filter, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, 0)
	require.GreaterOrEqual(t, len(list), 0)

	// List with ExactMatch filter
	filter = types.GatewayMCPServerFilter{Search: "server-a-unique", ExactMatch: true}
	list, total, err = store.List(ctx, filter, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, 0)
	require.GreaterOrEqual(t, len(list), 0)
}

// sqlFixturesGatewayMcpServers shares exact SQL and columns and decodes only the selected test.
var sqlFixturesGatewayMcpServers = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectGatewayMcpServers_72803f9":     `SELECT "gateway_mcp_servers"."id", "gateway_mcp_servers"."name", "gateway_mcp_servers"."description", "gateway_mcp_servers"."protocol", "gateway_mcp_servers"."url", "gateway_mcp_servers"."svc_name", "gateway_mcp_servers"."headers", "gateway_mcp_servers"."env", "gateway_mcp_servers"."metadata", "gateway_mcp_servers"."config_hash", "gateway_mcp_servers"."created_at", "gateway_mcp_servers"."updated_at" FROM "gateway_mcp_servers" ORDER BY id ASC`,
		"selectGatewayMcpServersView_4fb27a3": `SELECT "gateway_mcp_server_view"."id", "gateway_mcp_server_view"."name", "gateway_mcp_server_view"."description", "gateway_mcp_server_view"."protocol", "gateway_mcp_server_view"."url", "gateway_mcp_server_view"."svc_name", "gateway_mcp_server_view"."repo_path", "gateway_mcp_server_view"."headers", "gateway_mcp_server_view"."env", "gateway_mcp_server_view"."metadata", "gateway_mcp_server_view"."capabilities", "gateway_mcp_server_view"."status", "gateway_mcp_server_view"."error", "gateway_mcp_server_view"."protocol_version", "gateway_mcp_server_view"."refreshed_at", "gateway_mcp_server_view"."created_at", "gateway_mcp_server_view"."updated_at" FROM "gateway_mcp_servers_view" AS "gateway_mcp_server_view" WHERE (id = 1)`,
	},
	Columns: map[string][]string{
		"gatewayMcpServersFields_551679b":     {"id", "name", "description", "protocol", "url", "svc_name", "headers", "env", "metadata", "config_hash", "created_at", "updated_at"},
		"gatewayMcpServersViewFields_eb09eba": {"id", "name", "description", "protocol", "url", "svc_name", "repo_path", "headers", "env", "metadata", "created_at", "updated_at", "capabilities", "status", "error", "refreshed_at", "protocol_version"},
		"gatewayMcpServersViewFields_602b86e": {"id", "name", "description", "protocol", "url", "svc_name", "repo_path", "headers", "env", "metadata", "capabilities", "status", "error", "protocol_version", "refreshed_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestGatewayMCPServersStore_GetMCPServer": {
			"default": `[
{"sql":"INSERT INTO \"gateway_mcp_servers\" (\"id\", \"name\", \"description\", \"protocol\", \"url\", \"svc_name\", \"headers\", \"env\", \"metadata\", \"config_hash\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'get-test-server-unique', DEFAULT, 'streamable', 'http://get-test/mcp', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'hash-get-test', DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"svc_name\", \"headers\", \"env\", \"metadata\", \"created_at\", \"updated_at\"","columns":["id","description","svc_name","headers","env","metadata","created_at","updated_at"],"rows":[[3,null,null,null,null,null,{"time":"2026-11-04T17:38:15.371329Z"},{"time":"2026-11-04T17:38:15.371329Z"}]]},
{"sql":"SELECT \"gateway_mcp_servers\".\"id\", \"gateway_mcp_servers\".\"name\", \"gateway_mcp_servers\".\"description\", \"gateway_mcp_servers\".\"protocol\", \"gateway_mcp_servers\".\"url\", \"gateway_mcp_servers\".\"svc_name\", \"gateway_mcp_servers\".\"headers\", \"gateway_mcp_servers\".\"env\", \"gateway_mcp_servers\".\"metadata\", \"gateway_mcp_servers\".\"config_hash\", \"gateway_mcp_servers\".\"created_at\", \"gateway_mcp_servers\".\"updated_at\" FROM \"gateway_mcp_servers\" WHERE (id = 3)","rows":[[3,"get-test-server-unique",null,"streamable","http://get-test/mcp",null,null,null,null,"hash-get-test",{"time":"2026-11-04T17:38:15.371329Z"},{"time":"2026-11-04T17:38:15.371329Z"}]],"columns_ref":"gatewayMcpServersFields_551679b"},
{"sql":"SELECT \"gateway_mcp_servers\".\"id\", \"gateway_mcp_servers\".\"name\", \"gateway_mcp_servers\".\"description\", \"gateway_mcp_servers\".\"protocol\", \"gateway_mcp_servers\".\"url\", \"gateway_mcp_servers\".\"svc_name\", \"gateway_mcp_servers\".\"headers\", \"gateway_mcp_servers\".\"env\", \"gateway_mcp_servers\".\"metadata\", \"gateway_mcp_servers\".\"config_hash\", \"gateway_mcp_servers\".\"created_at\", \"gateway_mcp_servers\".\"updated_at\" FROM \"gateway_mcp_servers\" WHERE (id = 999999)","columns_ref":"gatewayMcpServersFields_551679b"},
{"tx":"begin"},
{"sql":"DELETE FROM \"gateway_mcp_server_capabilities\" AS \"gateway_mcp_server_capability\" WHERE (mcp_server_id = 3)","affected":0},
{"sql":"DELETE FROM \"gateway_mcp_servers\" AS \"gateway_mcp_servers\" WHERE (id = 3)","affected":1},
{"tx":"commit"}
]`,
		},
		"TestGatewayMCPServersStore_List_ListAll_IsNameExists": {
			"default": `[
{"sql":"INSERT INTO \"gateway_mcp_servers\" (\"id\", \"name\", \"description\", \"protocol\", \"url\", \"svc_name\", \"headers\", \"env\", \"metadata\", \"config_hash\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'server-a-unique', DEFAULT, 'streamable', 'http://a/mcp', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'hash-a', DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"svc_name\", \"headers\", \"env\", \"metadata\", \"created_at\", \"updated_at\"","columns":["id","description","svc_name","headers","env","metadata","created_at","updated_at"],"rows":[[1,null,null,null,null,null,{"time":"2026-11-04T17:38:15.335505Z"},{"time":"2026-11-04T17:38:15.335505Z"}]]},
{"sql":"INSERT INTO \"gateway_mcp_servers\" (\"id\", \"name\", \"description\", \"protocol\", \"url\", \"svc_name\", \"headers\", \"env\", \"metadata\", \"config_hash\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'server-b-unique', DEFAULT, 'streamable', 'http://b/mcp', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'hash-b', DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"svc_name\", \"headers\", \"env\", \"metadata\", \"created_at\", \"updated_at\"","columns":["id","description","svc_name","headers","env","metadata","created_at","updated_at"],"rows":[[2,null,null,null,null,null,{"time":"2026-11-04T17:38:15.335505Z"},{"time":"2026-11-04T17:38:15.335505Z"}]]},
{"sql":"SELECT count(*) FROM \"gateway_mcp_servers_view\"","columns":["count"],"rows":[[2]]},
{"sql":"SELECT * FROM \"gateway_mcp_servers_view\" ORDER BY updated_at DESC LIMIT 10","columns_ref":"gatewayMcpServersViewFields_eb09eba","rows":[
  [2,"server-b-unique",null,"streamable","http://b/mcp",null,null,null,null,null,{"time":"2026-11-04T17:38:15.335505Z"},{"time":"2026-11-04T17:38:15.335505Z"},null,null,null,null,null],
  [1,"server-a-unique",null,"streamable","http://a/mcp",null,null,null,null,null,{"time":"2026-11-04T17:38:15.335505Z"},{"time":"2026-11-04T17:38:15.335505Z"},null,null,null,null,null]
]},
{"sql_ref":"selectGatewayMcpServers_72803f9","columns_ref":"gatewayMcpServersFields_551679b","rows":[
  [1,"server-a-unique",null,"streamable","http://a/mcp",null,null,null,null,"hash-a",{"time":"2026-11-04T17:38:15.335505Z"},{"time":"2026-11-04T17:38:15.335505Z"}],
  [2,"server-b-unique",null,"streamable","http://b/mcp",null,null,null,null,"hash-b",{"time":"2026-11-04T17:38:15.335505Z"},{"time":"2026-11-04T17:38:15.335505Z"}]
]},
{"sql":"SELECT EXISTS (SELECT \"gateway_mcp_servers\".\"id\", \"gateway_mcp_servers\".\"name\", \"gateway_mcp_servers\".\"description\", \"gateway_mcp_servers\".\"protocol\", \"gateway_mcp_servers\".\"url\", \"gateway_mcp_servers\".\"svc_name\", \"gateway_mcp_servers\".\"headers\", \"gateway_mcp_servers\".\"env\", \"gateway_mcp_servers\".\"metadata\", \"gateway_mcp_servers\".\"config_hash\", \"gateway_mcp_servers\".\"created_at\", \"gateway_mcp_servers\".\"updated_at\" FROM \"gateway_mcp_servers\" WHERE (name = 'server-a-unique'))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"gateway_mcp_servers\".\"id\", \"gateway_mcp_servers\".\"name\", \"gateway_mcp_servers\".\"description\", \"gateway_mcp_servers\".\"protocol\", \"gateway_mcp_servers\".\"url\", \"gateway_mcp_servers\".\"svc_name\", \"gateway_mcp_servers\".\"headers\", \"gateway_mcp_servers\".\"env\", \"gateway_mcp_servers\".\"metadata\", \"gateway_mcp_servers\".\"config_hash\", \"gateway_mcp_servers\".\"created_at\", \"gateway_mcp_servers\".\"updated_at\" FROM \"gateway_mcp_servers\" WHERE (name = 'nonexistent-name-xyz'))","columns":["exists"],"rows":[[false]]},
{"tx":"begin"},
{"sql":"DELETE FROM \"gateway_mcp_server_capabilities\" AS \"gateway_mcp_server_capability\" WHERE (mcp_server_id = 1)","affected":0},
{"sql":"DELETE FROM \"gateway_mcp_servers\" AS \"gateway_mcp_servers\" WHERE (id = 1)","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"DELETE FROM \"gateway_mcp_server_capabilities\" AS \"gateway_mcp_server_capability\" WHERE (mcp_server_id = 2)","affected":0},
{"sql":"DELETE FROM \"gateway_mcp_servers\" AS \"gateway_mcp_servers\" WHERE (id = 2)","affected":1},
{"tx":"commit"}
]`,
		},
		"TestGatewayMCPServersStore_GetMCPServers": {
			"default": `[
{"sql_ref":"selectGatewayMcpServers_72803f9","columns_ref":"gatewayMcpServersFields_551679b"}
]`,
		},
		"TestGatewayMCPServersStore_List_WithFilters": {
			"default": `[
{"sql":"SELECT count(*) FROM \"gateway_mcp_servers_view\"","columns":["count"],"rows":[[0]]},
{"sql":"SELECT * FROM \"gateway_mcp_servers_view\" ORDER BY updated_at DESC LIMIT 10","columns_ref":"gatewayMcpServersViewFields_eb09eba"},
{"sql":"SELECT count(*) FROM \"gateway_mcp_servers_view\" WHERE (LOWER(name) LIKE LOWER('%server-a%') OR LOWER(description) LIKE LOWER('%server-a%') OR LOWER(svc_name) LIKE LOWER('%server-a%'))","columns":["count"],"rows":[[0]]},
{"sql":"SELECT * FROM \"gateway_mcp_servers_view\" WHERE (LOWER(name) LIKE LOWER('%server-a%') OR LOWER(description) LIKE LOWER('%server-a%') OR LOWER(svc_name) LIKE LOWER('%server-a%')) ORDER BY updated_at DESC LIMIT 10","columns_ref":"gatewayMcpServersViewFields_eb09eba"},
{"sql":"SELECT count(*) FROM \"gateway_mcp_servers_view\" WHERE (status = 'connected')","columns":["count"],"rows":[[0]]},
{"sql":"SELECT * FROM \"gateway_mcp_servers_view\" WHERE (status = 'connected') ORDER BY updated_at DESC LIMIT 10","columns_ref":"gatewayMcpServersViewFields_eb09eba"},
{"sql":"SELECT count(*) FROM \"gateway_mcp_servers_view\" WHERE (LOWER(name) = LOWER('server-a-unique') OR LOWER(description) = LOWER('server-a-unique') OR LOWER(svc_name) = LOWER('server-a-unique'))","columns":["count"],"rows":[[0]]},
{"sql":"SELECT * FROM \"gateway_mcp_servers_view\" WHERE (LOWER(name) = LOWER('server-a-unique') OR LOWER(description) = LOWER('server-a-unique') OR LOWER(svc_name) = LOWER('server-a-unique')) ORDER BY updated_at DESC LIMIT 10","columns_ref":"gatewayMcpServersViewFields_eb09eba"}
]`,
		},
		"TestGatewayMCPServersStore_Create_FindByID_Update_Delete": {
			"default": `[
{"sql":"INSERT INTO \"gateway_mcp_servers\" (\"id\", \"name\", \"description\", \"protocol\", \"url\", \"svc_name\", \"headers\", \"env\", \"metadata\", \"config_hash\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-server-unique-1', 'desc', 'streamable', 'http://localhost/mcp', DEFAULT, '{\"X-Token\":\"secret\"}', DEFAULT, DEFAULT, 'hash-test-server-1', DEFAULT, DEFAULT) RETURNING \"id\", \"svc_name\", \"env\", \"metadata\", \"created_at\", \"updated_at\"","columns":["id","svc_name","env","metadata","created_at","updated_at"],"rows":[[1,null,null,null,{"time":"2026-11-05T13:58:20.800094Z"},{"time":"2026-11-05T13:58:20.800094Z"}]]},
{"rows":[[1,"test-server-unique-1","desc","streamable","http://localhost/mcp",null,null,{"text":"{\"X-Token\": \"secret\"}"},null,null,null,null,null,null,null,{"time":"2026-11-05T13:58:20.800094Z"},{"time":"2026-11-05T13:58:20.800094Z"}]],"sql_ref":"selectGatewayMcpServersView_4fb27a3","columns_ref":"gatewayMcpServersViewFields_602b86e"},
{"sql":"SELECT \"gateway_mcp_servers\".\"id\", \"gateway_mcp_servers\".\"name\", \"gateway_mcp_servers\".\"description\", \"gateway_mcp_servers\".\"protocol\", \"gateway_mcp_servers\".\"url\", \"gateway_mcp_servers\".\"svc_name\", \"gateway_mcp_servers\".\"headers\", \"gateway_mcp_servers\".\"env\", \"gateway_mcp_servers\".\"metadata\", \"gateway_mcp_servers\".\"config_hash\", \"gateway_mcp_servers\".\"created_at\", \"gateway_mcp_servers\".\"updated_at\" FROM \"gateway_mcp_servers\" WHERE (id = 1)","rows":[[1,"test-server-unique-1","desc","streamable","http://localhost/mcp",null,{"text":"{\"X-Token\": \"secret\"}"},null,null,"hash-test-server-1",{"time":"2026-11-05T13:58:20.800094Z"},{"time":"2026-11-05T13:58:20.800094Z"}]],"columns_ref":"gatewayMcpServersFields_551679b"},
{"sql":"UPDATE \"gateway_mcp_servers\" AS \"gateway_mcp_servers\" SET \"name\" = 'test-server-unique-1', \"description\" = 'updated-desc', \"protocol\" = 'streamable', \"url\" = 'http://other/mcp', \"svc_name\" = NULL, \"headers\" = '{\"X-Token\":\"secret\"}', \"env\" = NULL, \"metadata\" = NULL, \"config_hash\" = 'hash-test-server-1', \"updated_at\" = '{{timestamp}}' WHERE (\"gateway_mcp_servers\".\"id\" = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:20.803683+00:00"}],"affected":1},
{"rows":[[1,"test-server-unique-1","updated-desc","streamable","http://other/mcp",null,null,{"text":"{\"X-Token\": \"secret\"}"},null,null,null,null,null,null,null,{"time":"2026-11-05T13:58:20.800094Z"},{"time":"2026-11-05T13:58:20.803683Z"}]],"sql_ref":"selectGatewayMcpServersView_4fb27a3","columns_ref":"gatewayMcpServersViewFields_602b86e"},
{"tx":"begin"},
{"sql":"DELETE FROM \"gateway_mcp_server_capabilities\" AS \"gateway_mcp_server_capability\" WHERE (mcp_server_id = 1)","affected":0},
{"sql":"DELETE FROM \"gateway_mcp_servers\" AS \"gateway_mcp_servers\" WHERE (id = 1)","affected":1},
{"tx":"commit"},
{"sql_ref":"selectGatewayMcpServersView_4fb27a3","columns_ref":"gatewayMcpServersViewFields_602b86e"}
]`,
		},
	},
})
