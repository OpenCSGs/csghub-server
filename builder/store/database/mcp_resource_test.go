package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestMCPResource_CURD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesMcpResource)
	ctx := context.TODO()

	store := database.NewMCPResourceStoreWithDB(db)

	res := &database.MCPResource{
		Name:        "test-name",
		Description: "test-desc",
		Owner:       "OpenCSG",
		Avatar:      "test-avatar",
		Url:         "https://test.com",
		SvcName:     "mcp-test-svc",
		Protocol:    "sse",
		Headers: map[string]any{
			"key1": "value1",
		},
	}

	res, err := store.Create(ctx, res)
	require.Nil(t, err)
	require.Equal(t, res.Name, "test-name")

	filter := &types.MCPFilter{
		Per:  10,
		Page: 1,
	}

	resList, total, err := store.List(ctx, filter)
	require.Nil(t, err)
	require.Equal(t, total, 1)
	require.Equal(t, resList[0].Name, "test-name")
	require.Equal(t, resList[0].SvcName, "mcp-test-svc")

	res.Name = "updated-name"
	newRes, err := store.Update(ctx, res)
	require.Nil(t, err)
	require.Equal(t, newRes.Name, "updated-name")

	err = store.Delete(ctx, res)
	require.Nil(t, err)

}

// sqlFixturesMcpResource shares exact SQL and columns and decodes only the selected test.
var sqlFixturesMcpResource = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Tests: map[string]map[string]string{
		"TestMCPResource_CURD": {
			"default": `[
{"sql":"INSERT INTO \"mcp_resources\" (\"id\", \"name\", \"description\", \"owner\", \"avatar\", \"url\", \"svc_name\", \"protocol\", \"headers\", \"need_install\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'test-name', 'test-desc', 'OpenCSG', 'test-avatar', 'https://test.com', 'mcp-test-svc', 'sse', '{\"key1\":\"value1\"}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"need_install\", \"created_at\", \"updated_at\"","columns":["id","need_install","created_at","updated_at"],"rows":[[11,false,{"time":"2026-11-04T17:18:44.236821Z"},{"time":"2026-11-04T17:18:44.236821Z"}]]},
{"sql":"SELECT count(*) FROM \"mcp_resources\" AS \"mcp_resource\"","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"mcp_resource\".\"id\", \"mcp_resource\".\"name\", \"mcp_resource\".\"description\", \"mcp_resource\".\"owner\", \"mcp_resource\".\"avatar\", \"mcp_resource\".\"url\", \"mcp_resource\".\"svc_name\", \"mcp_resource\".\"protocol\", \"mcp_resource\".\"headers\", \"mcp_resource\".\"need_install\", \"mcp_resource\".\"created_at\", \"mcp_resource\".\"updated_at\" FROM \"mcp_resources\" AS \"mcp_resource\" ORDER BY \"id\" DESC LIMIT 10","columns":["id","name","description","owner","avatar","url","svc_name","protocol","headers","need_install","created_at","updated_at"],"rows":[[11,"test-name","test-desc","OpenCSG","test-avatar","https://test.com","mcp-test-svc","sse",{"text":"{\"key1\": \"value1\"}"},false,{"time":"2026-11-04T17:18:44.236821Z"},{"time":"2026-11-04T17:18:44.236821Z"}]]},
{"sql":"UPDATE \"mcp_resources\" AS \"mcp_resource\" SET \"name\" = 'updated-name', \"description\" = 'test-desc', \"owner\" = 'OpenCSG', \"avatar\" = 'test-avatar', \"url\" = 'https://test.com', \"svc_name\" = 'mcp-test-svc', \"protocol\" = 'sse', \"headers\" = '{\"key1\":\"value1\"}', \"need_install\" = FALSE, \"updated_at\" = '{{timestamp}}' WHERE (\"mcp_resource\".\"id\" = 11)","affected":1},
{"sql":"DELETE FROM \"mcp_resources\" AS \"mcp_resource\" WHERE (\"mcp_resource\".\"id\" = 11)","affected":1}
]`,
		},
	},
})
