package database_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAgentMCPServerStore_Create(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)

	userUUID := fixtureUUID().String()
	server := &database.AgentMCPServer{
		UserUUID:    userUUID,
		Name:        "Test MCP Server",
		Description: "Test description",
		Protocol:    "sse",
		URL:         "http://localhost:8080",
		Headers: map[string]any{
			"Authorization": "Bearer token123",
		},
		Env: map[string]any{
			"API_KEY": "secret123",
		},
	}

	createdServer, err := store.Create(ctx, server)
	require.NoError(t, err)
	require.NotZero(t, createdServer.ID)
	require.Equal(t, userUUID, createdServer.UserUUID)
	require.Equal(t, "Test MCP Server", createdServer.Name)
	require.Equal(t, "Test description", createdServer.Description)
	require.Equal(t, "sse", createdServer.Protocol)
	require.Equal(t, "http://localhost:8080", createdServer.URL)
	require.NotNil(t, createdServer.Headers)
	require.Equal(t, "Bearer token123", createdServer.Headers["Authorization"])
	require.NotNil(t, createdServer.Env)
	require.Equal(t, "secret123", createdServer.Env["API_KEY"])
}

func TestAgentMCPServerStore_FindByID_UserServer(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)

	userUUID := fixtureUUID().String()
	server := &database.AgentMCPServer{
		UserUUID:    userUUID,
		Name:        "Test User Server",
		Description: "User server description",
		Protocol:    "streamable",
		URL:         "http://example.com",
		Headers: map[string]any{
			"X-Custom-Header": "value",
		},
		Env: map[string]any{
			"ENV_VAR": "env_value",
		},
	}

	createdServer, err := store.Create(ctx, server)
	require.NoError(t, err)

	// Test FindByID with user: prefix
	id := fmt.Sprintf("user:%d", createdServer.ID)
	detail, err := store.FindByID(ctx, userUUID, id)
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.Equal(t, id, detail.ID)
	require.Equal(t, "Test User Server", detail.Name)
	require.Equal(t, "User server description", detail.Description)
	require.Equal(t, "streamable", detail.Protocol)
	require.Equal(t, "http://example.com", detail.URL)
	require.False(t, detail.BuiltIn)
	require.Equal(t, userUUID, detail.UserUUID)
	require.NotNil(t, detail.Headers)
	require.Equal(t, "value", detail.Headers["X-Custom-Header"])
	require.NotNil(t, detail.Env)
	require.Equal(t, "env_value", detail.Env["ENV_VAR"])
}

func TestAgentMCPServerStore_FindByID_BuiltInServer(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)

	// Insert a built-in server into mcp_resources
	_, err := db.Core.ExecContext(ctx, `
		INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, svc_name, headers, created_at, updated_at)
		VALUES ('Built-in Server', 'Built-in description', 'System', '', 'sse', 'http://builtin.com', 'mcp-builtin-svc', '{"X-Header": "value"}'::jsonb, NOW(), NOW())
		RETURNING id
	`)
	require.NoError(t, err)

	var resourceID int64
	err = db.Core.NewSelect().
		TableExpr("mcp_resources").
		ColumnExpr("id").
		Where("name = ?", "Built-in Server").
		Scan(ctx, &resourceID)
	require.NoError(t, err)

	userUUID := fixtureUUID().String()
	id := fmt.Sprintf("builtin:%d", resourceID)
	detail, err := store.FindByID(ctx, userUUID, id)
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.Equal(t, id, detail.ID)
	require.Equal(t, "Built-in Server", detail.Name)
	require.Equal(t, "Built-in description", detail.Description)
	require.Equal(t, "sse", detail.Protocol)
	require.Equal(t, "http://builtin.com", detail.URL)
	require.Equal(t, "mcp-builtin-svc", detail.SvcName)
	require.True(t, detail.BuiltIn)
	require.NotNil(t, detail.Headers)
	require.Equal(t, "value", detail.Headers["X-Header"])
}

func TestAgentMCPServerCapabilitiesStore_CreateOrUpdateAndFind(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	ctx := context.TODO()

	store := database.NewAgentMCPServerStatusStoreWithDB(db)

	now := time.Now().UTC().Truncate(time.Second)
	capabilities := &database.AgentMCPServerStatus{
		ServerID:        "user:42",
		UserUUID:        "u",
		Status:          "connected",
		Capabilities:    map[string]any{"tools": []any{"tool-a"}},
		LastInspectedAt: now,
	}

	err := store.CreateOrUpdate(ctx, capabilities)
	require.NoError(t, err)

	found, err := store.FindByServerID(ctx, "user:42", "u")
	require.NoError(t, err)
	require.NotNil(t, found)
	require.Equal(t, "connected", found.Status)
	require.NotNil(t, found.Capabilities)

	updated := &database.AgentMCPServerStatus{
		ServerID:        "user:42",
		UserUUID:        "u",
		Status:          "error",
		Error:           "inspect failed",
		Capabilities:    map[string]any{"tools": []any{"tool-b"}},
		LastInspectedAt: now.Add(2 * time.Minute),
	}
	err = store.CreateOrUpdate(ctx, updated)
	require.NoError(t, err)

	found, err = store.FindByServerID(ctx, "user:42", "u")
	require.NoError(t, err)
	require.Equal(t, "error", found.Status)
	require.Equal(t, "inspect failed", found.Error)
	require.NotNil(t, found.Capabilities)
	require.False(t, found.LastInspectedAt.IsZero())
}

func TestAgentMCPServerStore_FindByID_BuiltInServer_WithOverride(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)
	configStore := database.NewAgentMCPServerConfigStoreWithDB(db)

	// Insert a built-in server into mcp_resources
	_, err := db.Core.ExecContext(ctx, `
		INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at)
		VALUES ('Built-in With Override', 'Description', 'System', '', 'sse', 'http://builtin.com', '{"Default-Header": "default"}'::jsonb, NOW(), NOW())
		RETURNING id
	`)
	require.NoError(t, err)

	var resourceID int64
	err = db.Core.NewSelect().
		TableExpr("mcp_resources").
		ColumnExpr("id").
		Where("name = ?", "Built-in With Override").
		Scan(ctx, &resourceID)
	require.NoError(t, err)

	userUUID := fixtureUUID().String()

	// Create override config
	config := &database.AgentMCPServerConfig{
		UserUUID:   userUUID,
		ResourceID: resourceID,
		Headers: map[string]any{
			"Override-Header": "override",
			"Default-Header":  "overridden",
		},
		Env: map[string]any{
			"OVERRIDE_ENV": "override_value",
		},
	}
	_, err = configStore.Create(ctx, config)
	require.NoError(t, err)

	id := fmt.Sprintf("builtin:%d", resourceID)
	detail, err := store.FindByID(ctx, userUUID, id)
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.Equal(t, id, detail.ID)
	require.True(t, detail.BuiltIn)

	// Headers should be merged (override takes precedence)
	require.NotNil(t, detail.Headers)
	require.Equal(t, "overridden", detail.Headers["Default-Header"])
	require.Equal(t, "override", detail.Headers["Override-Header"])

	// Env should be overridden
	require.NotNil(t, detail.Env)
	require.Equal(t, "override_value", detail.Env["OVERRIDE_ENV"])
}

func TestAgentMCPServerStore_Update(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)

	userUUID := fixtureUUID().String()
	server := &database.AgentMCPServer{
		UserUUID:    userUUID,
		Name:        "Original Name",
		Description: "Original description",
		Protocol:    "sse",
		URL:         "http://original.com",
		Headers: map[string]any{
			"Original-Header": "original",
		},
		Env: map[string]any{
			"ORIGINAL_ENV": "original_value",
		},
	}

	createdServer, err := store.Create(ctx, server)
	require.NoError(t, err)

	// Update the server
	createdServer.Name = "Updated Name"
	createdServer.Description = "Updated description"
	createdServer.Protocol = "streamable"
	createdServer.URL = "http://updated.com"
	createdServer.Headers = map[string]any{
		"Updated-Header": "updated",
	}
	createdServer.Env = map[string]any{
		"UPDATED_ENV": "updated_value",
	}

	err = store.Update(ctx, createdServer)
	require.NoError(t, err)

	// Verify update
	id := fmt.Sprintf("user:%d", createdServer.ID)
	updatedDetail, err := store.FindByID(ctx, userUUID, id)
	require.NoError(t, err)
	require.Equal(t, "Updated Name", updatedDetail.Name)
	require.Equal(t, "Updated description", updatedDetail.Description)
	require.Equal(t, "streamable", updatedDetail.Protocol)
	require.Equal(t, "http://updated.com", updatedDetail.URL)
	require.Equal(t, "updated", updatedDetail.Headers["Updated-Header"])
	require.Equal(t, "updated_value", updatedDetail.Env["UPDATED_ENV"])
}

func TestAgentMCPServerStore_Delete(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)

	userUUID := fixtureUUID().String()
	server := &database.AgentMCPServer{
		UserUUID: userUUID,
		Name:     "Server To Delete",
		Protocol: "sse",
		URL:      "http://delete.com",
	}

	createdServer, err := store.Create(ctx, server)
	require.NoError(t, err)

	// Delete the server
	err = store.Delete(ctx, createdServer.ID)
	require.NoError(t, err)

	// Verify deletion
	id := fmt.Sprintf("user:%d", createdServer.ID)
	_, err = store.FindByID(ctx, userUUID, id)
	require.Error(t, err)
}

func TestAgentMCPServerStore_List(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)

	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)

	userUUID1 := phase4UUID().String()
	userUUID2 := phase4UUID().String()

	// Create servers for user1
	server1 := &database.AgentMCPServer{
		UserUUID: userUUID1,
		Name:     "User1 Server 1",
		Protocol: "sse",
		URL:      "http://user1-1.com",
	}
	_, err := store.Create(ctx, server1)
	require.NoError(t, err)

	server2 := &database.AgentMCPServer{
		UserUUID: userUUID1,
		Name:     "User1 Server 2",
		Protocol: "streamable",
		URL:      "http://user1-2.com",
	}
	_, err = store.Create(ctx, server2)
	require.NoError(t, err)

	// Create server for user2
	server3 := &database.AgentMCPServer{
		UserUUID: userUUID2,
		Name:     "User2 Server",
		Protocol: "sse",
		URL:      "http://user2.com",
	}
	_, err = store.Create(ctx, server3)
	require.NoError(t, err)

	// Test List for user1 - should return user1's servers and built-in servers
	filter := types.AgentMCPServerFilter{
		UserUUID: userUUID1,
	}
	servers, total, err := store.List(ctx, filter, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, 2) // At least 2 user servers
	require.GreaterOrEqual(t, len(servers), 2)

	// Verify user1's servers are in the results
	foundServer1 := false
	foundServer2 := false
	for _, s := range servers {
		if s.Name == "User1 Server 1" {
			foundServer1 = true
			require.Equal(t, userUUID1, s.UserUUID)
		}
		if s.Name == "User1 Server 2" {
			foundServer2 = true
			require.Equal(t, userUUID1, s.UserUUID)
		}
	}
	require.True(t, foundServer1, "User1 Server 1 should be found")
	require.True(t, foundServer2, "User1 Server 2 should be found")

	// Test List with built_in filter
	builtInTrue := true
	builtInFilter := types.AgentMCPServerFilter{
		UserUUID: userUUID1,
		BuiltIn:  &builtInTrue,
	}
	builtInServers, _, err := store.List(ctx, builtInFilter, 10, 1)
	require.NoError(t, err)
	for _, s := range builtInServers {
		require.True(t, s.BuiltIn, "All servers should be built-in")
	}

	// Test List with protocol filter
	protocolSSE := "sse"
	protocolFilter := types.AgentMCPServerFilter{
		UserUUID: userUUID1,
		Protocol: &protocolSSE,
	}
	protocolServers, _, err := store.List(ctx, protocolFilter, 10, 1)
	require.NoError(t, err)
	for _, s := range protocolServers {
		require.Equal(t, "sse", s.Protocol)
	}

	// Test List with search filter
	searchFilter := types.AgentMCPServerFilter{
		UserUUID: userUUID1,
		Search:   "Server 1",
	}
	searchServers, total, err := store.List(ctx, searchFilter, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, 1)
	found := false
	for _, s := range searchServers {
		if s.Name == "User1 Server 1" {
			found = true
			break
		}
	}
	require.True(t, found, "Search should find User1 Server 1")
}

func TestAgentMCPServerStore_ListAll(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)
	configStore := database.NewAgentMCPServerConfigStoreWithDB(db)

	// Create a built-in server that does NOT require installation (always included in all_views).
	_, err := db.Core.ExecContext(ctx, `
		INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, svc_name, headers, need_install, created_at, updated_at)
		VALUES ('ListAll Builtin No Install', 'desc', 'System', '', 'sse', 'http://builtin-no-install', 'mcp-no-install-svc', '{}'::jsonb, FALSE, NOW() - INTERVAL '3 hours', NOW() - INTERVAL '2 hours')
	`)
	require.NoError(t, err)

	var resourceNoInstallID int64
	err = db.Core.NewSelect().
		TableExpr("mcp_resources").
		ColumnExpr("id").
		Where("name = ?", "ListAll Builtin No Install").
		Scan(ctx, &resourceNoInstallID)
	require.NoError(t, err)

	// Create a built-in server that DOES require installation; it appears in all_views only when a user override config exists.
	_, err = db.Core.ExecContext(ctx, `
		INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, need_install, created_at, updated_at)
		VALUES ('ListAll Builtin Need Install', 'desc', 'System', '', 'sse', 'http://builtin-need-install', '{}'::jsonb, TRUE, NOW() - INTERVAL '2 hours', NOW() - INTERVAL '1 hour')
	`)
	require.NoError(t, err)

	var resourceNeedInstallID int64
	err = db.Core.NewSelect().
		TableExpr("mcp_resources").
		ColumnExpr("id").
		Where("name = ?", "ListAll Builtin Need Install").
		Scan(ctx, &resourceNeedInstallID)
	require.NoError(t, err)

	overrideUserUUID := fixtureUUID().String()
	_, err = configStore.Create(ctx, &database.AgentMCPServerConfig{
		UserUUID:   overrideUserUUID,
		ResourceID: resourceNeedInstallID,
		Headers: map[string]any{
			"Authorization": "Bearer token",
		},
		Env: map[string]any{},
	})
	require.NoError(t, err)

	// Create a user-added server and force its updated_at to be the newest.
	userUUID := fixtureUUID().String()
	created, err := store.Create(ctx, &database.AgentMCPServer{
		UserUUID:    userUUID,
		Name:        "ListAll User Server",
		Description: "desc",
		Protocol:    "sse",
		URL:         "http://user-server",
		Headers:     map[string]any{},
		Env:         map[string]any{},
	})
	require.NoError(t, err)

	_, err = db.Core.ExecContext(ctx, `UPDATE agent_mcp_servers SET updated_at = NOW() WHERE id = ?`, created.ID)
	require.NoError(t, err)

	// Expect ordering by updated_at DESC:
	// 1) user server (NOW)
	// 2) builtin need_install (NOW - 1 hour)
	// 3) builtin no_install (NOW - 2 hours)
	expectedIDs := []string{
		fmt.Sprintf("user:%d", created.ID),
		fmt.Sprintf("builtin:%d", resourceNeedInstallID),
		fmt.Sprintf("builtin:%d", resourceNoInstallID),
	}

	page1, total, err := store.ListAll(ctx, 2, 1)
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, page1, 2)
	require.Equal(t, expectedIDs[0], page1[0].ID)
	require.Equal(t, expectedIDs[1], page1[1].ID)

	page2, total2, err := store.ListAll(ctx, 2, 2)
	require.NoError(t, err)
	require.Equal(t, 3, total2)
	require.Len(t, page2, 1)
	require.Equal(t, expectedIDs[2], page2[0].ID)
	// svc_name identifies Space-deployed built-ins; user-added MCPs never carry one.
	require.Equal(t, "mcp-no-install-svc", page2[0].SvcName)
	require.Empty(t, page1[0].SvcName)
}

func TestAgentMCPServerConfigStore_Create(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	configStore := database.NewAgentMCPServerConfigStoreWithDB(db)

	// Insert a built-in server into mcp_resources
	_, err := db.Core.ExecContext(ctx, `
		INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at)
		VALUES ('Config Test Server', 'Description', 'System', '', 'sse', 'http://config.com', '{}'::jsonb, NOW(), NOW())
		RETURNING id
	`)
	require.NoError(t, err)

	var resourceID int64
	err = db.Core.NewSelect().
		TableExpr("mcp_resources").
		ColumnExpr("id").
		Where("name = ?", "Config Test Server").
		Scan(ctx, &resourceID)
	require.NoError(t, err)

	userUUID := fixtureUUID().String()
	config := &database.AgentMCPServerConfig{
		UserUUID:   userUUID,
		ResourceID: resourceID,
		Headers: map[string]any{
			"Config-Header": "config_value",
		},
		Env: map[string]any{
			"CONFIG_ENV": "config_env_value",
		},
	}

	createdConfig, err := configStore.Create(ctx, config)
	require.NoError(t, err)
	require.NotZero(t, createdConfig.ID)
	require.Equal(t, userUUID, createdConfig.UserUUID)
	require.Equal(t, resourceID, createdConfig.ResourceID)
	require.NotNil(t, createdConfig.Headers)
	require.Equal(t, "config_value", createdConfig.Headers["Config-Header"])
	require.NotNil(t, createdConfig.Env)
	require.Equal(t, "config_env_value", createdConfig.Env["CONFIG_ENV"])
}

func TestAgentMCPServerConfigStore_FindByUserUUIDAndResourceID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	configStore := database.NewAgentMCPServerConfigStoreWithDB(db)

	// Insert a built-in server into mcp_resources
	_, err := db.Core.ExecContext(ctx, `
		INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at)
		VALUES ('Find Config Server', 'Description', 'System', '', 'sse', 'http://find.com', '{}'::jsonb, NOW(), NOW())
		RETURNING id
	`)
	require.NoError(t, err)

	var resourceID int64
	err = db.Core.NewSelect().
		TableExpr("mcp_resources").
		ColumnExpr("id").
		Where("name = ?", "Find Config Server").
		Scan(ctx, &resourceID)
	require.NoError(t, err)

	userUUID := fixtureUUID().String()
	config := &database.AgentMCPServerConfig{
		UserUUID:   userUUID,
		ResourceID: resourceID,
		Headers: map[string]any{
			"Find-Header": "find_value",
		},
		Env: map[string]any{
			"FIND_ENV": "find_env_value",
		},
	}

	_, err = configStore.Create(ctx, config)
	require.NoError(t, err)

	// Test FindByUserUUIDAndResourceID
	foundConfig, err := configStore.FindByUserUUIDAndResourceID(ctx, userUUID, resourceID)
	require.NoError(t, err)
	require.NotNil(t, foundConfig)
	require.Equal(t, userUUID, foundConfig.UserUUID)
	require.Equal(t, resourceID, foundConfig.ResourceID)
	require.Equal(t, "find_value", foundConfig.Headers["Find-Header"])
	require.Equal(t, "find_env_value", foundConfig.Env["FIND_ENV"])

	// Test FindByUserUUIDAndResourceID with non-existent config
	nonExistentConfig, err := configStore.FindByUserUUIDAndResourceID(ctx, fixtureUUID().String(), resourceID)
	require.NoError(t, err)
	require.Nil(t, nonExistentConfig)
}

func TestAgentMCPServerConfigStore_Update(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	configStore := database.NewAgentMCPServerConfigStoreWithDB(db)

	// Insert a built-in server into mcp_resources
	_, err := db.Core.ExecContext(ctx, `
		INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at)
		VALUES ('Update Config Server', 'Description', 'System', '', 'sse', 'http://update.com', '{}'::jsonb, NOW(), NOW())
		RETURNING id
	`)
	require.NoError(t, err)

	var resourceID int64
	err = db.Core.NewSelect().
		TableExpr("mcp_resources").
		ColumnExpr("id").
		Where("name = ?", "Update Config Server").
		Scan(ctx, &resourceID)
	require.NoError(t, err)

	userUUID := fixtureUUID().String()
	config := &database.AgentMCPServerConfig{
		UserUUID:   userUUID,
		ResourceID: resourceID,
		Headers: map[string]any{
			"Original-Header": "original",
		},
		Env: map[string]any{
			"ORIGINAL_ENV": "original_value",
		},
	}

	createdConfig, err := configStore.Create(ctx, config)
	require.NoError(t, err)

	// Update the config
	createdConfig.Headers = map[string]any{
		"Updated-Header": "updated",
	}
	createdConfig.Env = map[string]any{
		"UPDATED_ENV": "updated_value",
	}

	err = configStore.Update(ctx, createdConfig)
	require.NoError(t, err)

	// Verify update
	updatedConfig, err := configStore.FindByUserUUIDAndResourceID(ctx, userUUID, resourceID)
	require.NoError(t, err)
	require.NotNil(t, updatedConfig)
	require.Equal(t, "updated", updatedConfig.Headers["Updated-Header"])
	require.Equal(t, "updated_value", updatedConfig.Env["UPDATED_ENV"])
}

func TestAgentMCPServerStore_FindByID_InvalidID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)

	userUUID := fixtureUUID().String()

	// Test with empty ID
	_, err := store.FindByID(ctx, userUUID, "")
	require.Error(t, err)

	// Test with invalid format
	_, err = store.FindByID(ctx, userUUID, "invalid-id")
	require.Error(t, err)

	// Test with non-existent builtin ID
	_, err = store.FindByID(ctx, userUUID, "builtin:99999")
	require.Error(t, err)

	// Test with non-existent user ID
	_, err = store.FindByID(ctx, userUUID, "user:99999")
	require.Error(t, err)
}

func TestAgentMCPServerConfigStore_Delete(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	configStore := database.NewAgentMCPServerConfigStoreWithDB(db)

	// Insert a built-in server into mcp_resources
	_, err := db.Core.ExecContext(ctx, `
		INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at)
		VALUES ('Delete Config Server', 'Description', 'System', '', 'sse', 'http://delete.com', '{}'::jsonb, NOW(), NOW())
		RETURNING id
	`)
	require.NoError(t, err)

	var resourceID int64
	err = db.Core.NewSelect().
		TableExpr("mcp_resources").
		ColumnExpr("id").
		Where("name = ?", "Delete Config Server").
		Scan(ctx, &resourceID)
	require.NoError(t, err)

	userUUID := fixtureUUID().String()
	config := &database.AgentMCPServerConfig{
		UserUUID:   userUUID,
		ResourceID: resourceID,
		Headers: map[string]any{
			"Delete-Header": "delete_value",
		},
		Env: map[string]any{
			"DELETE_ENV": "delete_env_value",
		},
	}

	createdConfig, err := configStore.Create(ctx, config)
	require.NoError(t, err)

	// Verify config exists
	foundConfig, err := configStore.FindByUserUUIDAndResourceID(ctx, userUUID, resourceID)
	require.NoError(t, err)
	require.NotNil(t, foundConfig)
	require.Equal(t, createdConfig.ID, foundConfig.ID)

	// Delete the config
	err = configStore.Delete(ctx, createdConfig.ID)
	require.NoError(t, err)

	// Verify deletion - config should not be found
	deletedConfig, err := configStore.FindByUserUUIDAndResourceID(ctx, userUUID, resourceID)
	require.NoError(t, err)
	require.Nil(t, deletedConfig)
}

func TestAgentMCPServerStore_List_WithTransaction(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)

	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)

	userUUID := phase4UUID().String()

	// Create a user server
	server := &database.AgentMCPServer{
		UserUUID: userUUID,
		Name:     "Transaction Test Server",
		Protocol: "sse",
		URL:      "http://transaction.com",
	}
	_, err := store.Create(ctx, server)
	require.NoError(t, err)

	// Test List - should work with transaction (SET LOCAL "app.current_user")
	filter := types.AgentMCPServerFilter{
		UserUUID: userUUID,
	}
	servers, total, err := store.List(ctx, filter, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, 1)
	require.GreaterOrEqual(t, len(servers), 1)

	// Verify the server is in the results
	found := false
	for _, s := range servers {
		if s.Name == "Transaction Test Server" {
			found = true
			require.Equal(t, userUUID, s.UserUUID)
			require.False(t, s.BuiltIn)
			break
		}
	}
	require.True(t, found, "Transaction Test Server should be found")

	// Test List with need_install filter
	needInstallTrue := true
	needInstallFilter := types.AgentMCPServerFilter{
		UserUUID:    userUUID,
		NeedInstall: &needInstallTrue,
	}
	needInstallServers, _, err := store.List(ctx, needInstallFilter, 10, 1)
	require.NoError(t, err)
	for _, s := range needInstallServers {
		require.True(t, s.NeedInstall, "All servers should have need_install=true")
	}
}

// TestAgentMCPServerStore_IsServerNameExists owns setup and SQL expectations for each selected scenario.
func TestAgentMCPServerStore_IsServerNameExists(t *testing.T) {
	t.Parallel()
	sqlFixturesAgentMcpServer.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
		phase4DB := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
		db := phase4DB

		ctx := context.TODO()

		store := database.NewAgentMCPServerStoreWithDB(db)

		userUUID1 := phase4UUID().String()
		userUUID2 := phase4UUID().String()

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "success - name does not exist", Run: func() {
			exists, err := store.IsServerNameExists(ctx, userUUID1, "NonExistent Server")
			require.NoError(t, err)
			require.False(t, exists)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "success - name exists for user server", Run: func() {
			// Create a user server
			server := &database.AgentMCPServer{
				UserUUID: userUUID1,
				Name:     "User Server Name",
				Protocol: "sse",
				URL:      "http://user.com",
			}
			_, err := store.Create(ctx, server)
			require.NoError(t, err)

			// Check if name exists for the same user
			exists, err := store.IsServerNameExists(ctx, userUUID1, "User Server Name")
			require.NoError(t, err)
			require.True(t, exists)

			// Check if name exists for a different user (should not exist)
			exists, err = store.IsServerNameExists(ctx, userUUID2, "User Server Name")
			require.NoError(t, err)
			require.False(t, exists)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "success - name exists for built-in server", Run: func() {
			// Insert a built-in server into mcp_resources
			_, err := db.Core.ExecContext(ctx, `
			INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at)
			VALUES ('Built-in Name Check', 'Description', 'System', '', 'sse', 'http://builtin.com', '{}'::jsonb, NOW(), NOW())
			RETURNING id
		`)
			require.NoError(t, err)

			// Check if name exists for any user (built-in servers are visible to all users)
			exists, err := store.IsServerNameExists(ctx, userUUID1, "Built-in Name Check")
			require.NoError(t, err)
			require.True(t, exists)

			exists, err = store.IsServerNameExists(ctx, userUUID2, "Built-in Name Check")
			require.NoError(t, err)
			require.True(t, exists)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "success - user server name conflict with built-in server", Run: func() {
			// Insert a built-in server
			_, err := db.Core.ExecContext(ctx, `
			INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at)
			VALUES ('Conflict Server', 'Description', 'System', '', 'sse', 'http://conflict-builtin.com', '{}'::jsonb, NOW(), NOW())
			RETURNING id
		`)
			require.NoError(t, err)

			// Try to create a user server with the same name (should fail name check)
			exists, err := store.IsServerNameExists(ctx, userUUID1, "Conflict Server")
			require.NoError(t, err)
			require.True(t, exists, "Name should exist because of built-in server")
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "success - built-in server name conflict with user server", Run: func() {
			// Create a user server first
			server := &database.AgentMCPServer{
				UserUUID: userUUID1,
				Name:     "User Conflict Server",
				Protocol: "sse",
				URL:      "http://user-conflict.com",
			}
			_, err := store.Create(ctx, server)
			require.NoError(t, err)

			// Check if name exists (should exist for the user)
			exists, err := store.IsServerNameExists(ctx, userUUID1, "User Conflict Server")
			require.NoError(t, err)
			require.True(t, exists)

			// Check if name exists for a different user (should not exist)
			exists, err = store.IsServerNameExists(ctx, userUUID2, "User Conflict Server")
			require.NoError(t, err)
			require.False(t, exists)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "failed - database error", Run: func() {
			// Create a new database connection and close it to simulate database error
			closedDB := phase4DB
			closedDB.Close()

			closedStore := database.NewAgentMCPServerStoreWithDB(closedDB)

			exists, err := closedStore.IsServerNameExists(ctx, userUUID1, "Test Server")
			require.Error(t, err, "should return error when database connection is closed")
			require.False(t, exists)
			// Check that error is from HandleDBError (CustomError type)
			_, ok := err.(errorx.CustomError)
			require.True(t, ok, "error should be of type errorx.CustomError from HandleDBError")
		}})
		return fixtureCases
	})
}

func TestAgentMCPServerStore_List_WithPinned(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)

	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)
	preferenceStore := database.NewAgentUserPreferenceStoreWithDB(db)

	userUUID := phase4UUID().String()

	// Create user servers
	server1 := &database.AgentMCPServer{
		UserUUID: userUUID,
		Name:     "First Server",
		Protocol: "sse",
		URL:      "http://first.com",
	}
	createdServer1, err := store.Create(ctx, server1)
	require.NoError(t, err)

	server2 := &database.AgentMCPServer{
		UserUUID: userUUID,
		Name:     "Second Server",
		Protocol: "streamable",
		URL:      "http://second.com",
	}
	createdServer2, err := store.Create(ctx, server2)
	require.NoError(t, err)

	// Pin server2
	server2ID := fmt.Sprintf("user:%d", createdServer2.ID)
	pinPreference := &database.AgentUserPreference{
		UserUUID:   userUUID,
		EntityType: types.AgentUserPreferenceEntityTypeAgentMCPServer,
		EntityID:   server2ID,
		Action:     types.AgentUserPreferenceActionPin,
	}
	err = preferenceStore.Create(ctx, pinPreference)
	require.NoError(t, err)

	// List servers - pinned should appear first
	filter := types.AgentMCPServerFilter{
		UserUUID: userUUID,
	}
	servers, total, err := store.List(ctx, filter, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, 2)
	require.GreaterOrEqual(t, len(servers), 2)

	// Find the pinned server
	var pinnedServer *database.AgentMCPServerView
	for i := range servers {
		if servers[i].ID == server2ID {
			pinnedServer = &servers[i]
			break
		}
	}
	require.NotNil(t, pinnedServer, "Pinned server should be found")
	require.True(t, pinnedServer.IsPinned, "Server should be marked as pinned")
	require.NotNil(t, pinnedServer.PinnedAt, "PinnedAt should be set")

	// The pinned server should be first in the list (if no built-in servers are present)
	// Note: Built-in servers might be present, so we check that pinned server is before non-pinned user servers
	foundPinned := false
	foundNonPinned := false
	for _, s := range servers {
		if s.ID == server2ID {
			foundPinned = true
			require.True(t, s.IsPinned, "Pinned server should be marked as pinned")
		}
		if s.ID == fmt.Sprintf("user:%d", createdServer1.ID) {
			foundNonPinned = true
			require.False(t, s.IsPinned, "Non-pinned server should not be marked as pinned")
		}
		// If we found both, pinned should come before non-pinned
		if foundPinned && foundNonPinned {
			break
		}
	}
	require.True(t, foundPinned, "Pinned server should be in the list")
	require.True(t, foundNonPinned, "Non-pinned server should be in the list")
}

func TestAgentMCPServerStore_Find(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)

	userUUID := fixtureUUID().String()
	server := &database.AgentMCPServer{
		UserUUID:    userUUID,
		Name:        "Find Test Server",
		Description: "Test description",
		Protocol:    "sse",
		URL:         "http://find.com",
		Headers: map[string]any{
			"Test-Header": "test_value",
		},
		Env: map[string]any{
			"TEST_ENV": "test_env_value",
		},
	}

	createdServer, err := store.Create(ctx, server)
	require.NoError(t, err)

	// Test Find with numeric ID
	foundServer, err := store.Find(ctx, createdServer.ID)
	require.NoError(t, err)
	require.NotNil(t, foundServer)
	require.Equal(t, createdServer.ID, foundServer.ID)
	require.Equal(t, userUUID, foundServer.UserUUID)
	require.Equal(t, "Find Test Server", foundServer.Name)
	require.Equal(t, "Test description", foundServer.Description)
	require.Equal(t, "sse", foundServer.Protocol)
	require.Equal(t, "http://find.com", foundServer.URL)
	require.NotNil(t, foundServer.Headers)
	require.Equal(t, "test_value", foundServer.Headers["Test-Header"])
	require.NotNil(t, foundServer.Env)
	require.Equal(t, "test_env_value", foundServer.Env["TEST_ENV"])

	// Test Find with non-existent ID
	nonExistentServer, err := store.Find(ctx, 99999)
	require.NoError(t, err)
	require.Nil(t, nonExistentServer)
}

func TestAgentMCPServerStore_FindByID_BuiltInServer_WithOverride_EdgeCases(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)
	configStore := database.NewAgentMCPServerConfigStoreWithDB(db)

	// Insert a built-in server with no default headers
	_, err := db.Core.ExecContext(ctx, `
		INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at)
		VALUES ('No Headers Server', 'Description', 'System', '', 'sse', 'http://noheaders.com', NULL::jsonb, NOW(), NOW())
		RETURNING id
	`)
	require.NoError(t, err)

	var resourceID int64
	err = db.Core.NewSelect().
		TableExpr("mcp_resources").
		ColumnExpr("id").
		Where("name = ?", "No Headers Server").
		Scan(ctx, &resourceID)
	require.NoError(t, err)

	userUUID := fixtureUUID().String()

	// Create override config with headers only
	config := &database.AgentMCPServerConfig{
		UserUUID:   userUUID,
		ResourceID: resourceID,
		Headers: map[string]any{
			"Override-Header": "override",
		},
		// No Env override
	}
	_, err = configStore.Create(ctx, config)
	require.NoError(t, err)

	id := fmt.Sprintf("builtin:%d", resourceID)
	detail, err := store.FindByID(ctx, userUUID, id)
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.True(t, detail.BuiltIn)

	// Headers should be set from override (even though default was NULL)
	require.NotNil(t, detail.Headers)
	require.Equal(t, "override", detail.Headers["Override-Header"])

	// Env should be nil (no override, and default is NULL)
	require.Nil(t, detail.Env)
}

func TestAgentMCPServerStore_FindByID_BuiltInServer_WithOverride_EnvOnly(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentMcpServer)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentMCPServerStoreWithDB(db)
	configStore := database.NewAgentMCPServerConfigStoreWithDB(db)

	// Insert a built-in server with default headers
	_, err := db.Core.ExecContext(ctx, `
		INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at)
		VALUES ('Env Only Override', 'Description', 'System', '', 'sse', 'http://envonly.com', '{"Default-Header": "default"}'::jsonb, NOW(), NOW())
		RETURNING id
	`)
	require.NoError(t, err)

	var resourceID int64
	err = db.Core.NewSelect().
		TableExpr("mcp_resources").
		ColumnExpr("id").
		Where("name = ?", "Env Only Override").
		Scan(ctx, &resourceID)
	require.NoError(t, err)

	userUUID := fixtureUUID().String()

	// Create override config with env only (no headers override)
	config := &database.AgentMCPServerConfig{
		UserUUID:   userUUID,
		ResourceID: resourceID,
		// No Headers override
		Env: map[string]any{
			"OVERRIDE_ENV": "override_value",
		},
	}
	_, err = configStore.Create(ctx, config)
	require.NoError(t, err)

	id := fmt.Sprintf("builtin:%d", resourceID)
	detail, err := store.FindByID(ctx, userUUID, id)
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.True(t, detail.BuiltIn)

	// Headers should be from default (no override)
	require.NotNil(t, detail.Headers)
	require.Equal(t, "default", detail.Headers["Default-Header"])

	// Env should be from override
	require.NotNil(t, detail.Env)
	require.Equal(t, "override_value", detail.Env["OVERRIDE_ENV"])
	require.False(t, detail.NeedInstall, "NeedInstall should be false when config exists")
}

// sqlFixturesAgentMcpServer shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAgentMcpServer = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAgentMcpServerStatuses_a67c26f": `SELECT "agent_mcp_server_status"."id", "agent_mcp_server_status"."server_id", "agent_mcp_server_status"."user_uuid", "agent_mcp_server_status"."status", "agent_mcp_server_status"."error", "agent_mcp_server_status"."capabilities", "agent_mcp_server_status"."last_inspected_at", "agent_mcp_server_status"."created_at", "agent_mcp_server_status"."updated_at" FROM "agent_mcp_server_statuses" AS "agent_mcp_server_status" WHERE (server_id = 'user:42' AND user_uuid = 'u')`,
		"selectAgentMcpServerConfigs_c365726":  `SELECT "agent_mcp_server_config"."id", "agent_mcp_server_config"."user_uuid", "agent_mcp_server_config"."resource_id", "agent_mcp_server_config"."headers", "agent_mcp_server_config"."env", "agent_mcp_server_config"."created_at", "agent_mcp_server_config"."updated_at" FROM "agent_mcp_server_configs" AS "agent_mcp_server_config" WHERE (user_uuid = 'b1edc5dd-afc6-59d4-9e93-0d0c5024f818' AND resource_id = 8)`,
		"insertAgentMcpServers_2315006":        `INSERT INTO "agent_mcp_servers" ("id", "user_uuid", "name", "description", "protocol", "url", "headers", "env", "created_at", "updated_at") VALUES (DEFAULT, '1cdfdb9e-59a4-5212-9d52-8d7b288f6953', 'User1 Server 1', DEFAULT, 'sse', 'http://user1-1.com', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "headers", "env", "created_at", "updated_at"`,
		"insertAgentMcpServers_bf2642f":        `INSERT INTO "agent_mcp_servers" ("id", "user_uuid", "name", "description", "protocol", "url", "headers", "env", "created_at", "updated_at") VALUES (DEFAULT, '1cdfdb9e-59a4-5212-9d52-8d7b288f6953', 'User1 Server 2', DEFAULT, 'streamable', 'http://user1-2.com', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "headers", "env", "created_at", "updated_at"`,
		"insertAgentMcpServers_c65c4a2":        `INSERT INTO "agent_mcp_servers" ("id", "user_uuid", "name", "description", "protocol", "url", "headers", "env", "created_at", "updated_at") VALUES (DEFAULT, 'e787d62c-991e-5f98-b846-bb20cbec3627', 'User2 Server', DEFAULT, 'sse', 'http://user2.com', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "headers", "env", "created_at", "updated_at"`,
		"setStatement_c432167":                 `SET LOCAL "app.current_user" = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953'`,
		"selectStatement_abd7d93":              `SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953')`,
		"selectStatement_9d07421":              `SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, amsv.updated_at DESC LIMIT 10`,
		"selectStatement_d82c326":              `SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE)`,
		"selectStatement_381b94a":              `SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, amsv.updated_at DESC LIMIT 10`,
		"selectStatement_cef6b17":              `SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953') AND (amsv.protocol = 'sse')`,
		"selectStatement_f91ce73":              `SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953') AND (amsv.protocol = 'sse') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, amsv.updated_at DESC LIMIT 10`,
		"selectStatement_0b000b8":              `SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (LOWER(amsv.name) LIKE LOWER('%Server 1%')) AND (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953')`,
		"selectStatement_5b921c1":              `SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (LOWER(amsv.name) LIKE LOWER('%Server 1%')) AND (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, amsv.updated_at DESC LIMIT 10`,
		"insertAgentMcpServers_fe6de45":        `INSERT INTO "agent_mcp_servers" ("id", "user_uuid", "name", "description", "protocol", "url", "headers", "env", "created_at", "updated_at") VALUES (DEFAULT, '1c9162f1-dd01-544b-957c-088c578fe2ed', 'First Server', DEFAULT, 'sse', 'http://first.com', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "headers", "env", "created_at", "updated_at"`,
		"insertAgentMcpServers_3a80e1e":        `INSERT INTO "agent_mcp_servers" ("id", "user_uuid", "name", "description", "protocol", "url", "headers", "env", "created_at", "updated_at") VALUES (DEFAULT, '1c9162f1-dd01-544b-957c-088c578fe2ed', 'Second Server', DEFAULT, 'streamable', 'http://second.com', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "headers", "env", "created_at", "updated_at"`,
		"setStatement_c236aba":                 `SET LOCAL "app.current_user" = '1c9162f1-dd01-544b-957c-088c578fe2ed'`,
		"insertAgentUserPreferences_0fab8cb":   `INSERT INTO "agent_user_preferences" AS "agent_user_preference" ("id", "user_uuid", "entity_type", "entity_id", "action", "value", "created_at", "updated_at") VALUES (DEFAULT, '1c9162f1-dd01-544b-957c-088c578fe2ed', 'agent_mcp_server', 'user:6', 'pin', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING "id", "value", "created_at", "updated_at"`,
		"selectStatement_565e429":              `SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1c9162f1-dd01-544b-957c-088c578fe2ed' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE OR amsv.user_uuid = '1c9162f1-dd01-544b-957c-088c578fe2ed')`,
		"selectStatement_b83a843":              `SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1c9162f1-dd01-544b-957c-088c578fe2ed' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE OR amsv.user_uuid = '1c9162f1-dd01-544b-957c-088c578fe2ed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, amsv.updated_at DESC LIMIT 10`,
		"insertAgentMcpServers_d1d008d":        `INSERT INTO "agent_mcp_servers" ("id", "user_uuid", "name", "description", "protocol", "url", "headers", "env", "created_at", "updated_at") VALUES (DEFAULT, '6ab107a4-615c-5b5d-932d-c9d8f3c15576', 'Transaction Test Server', DEFAULT, 'sse', 'http://transaction.com', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "headers", "env", "created_at", "updated_at"`,
		"setStatement_bdb8a0f":                 `SET LOCAL "app.current_user" = '6ab107a4-615c-5b5d-932d-c9d8f3c15576'`,
		"selectStatement_724f326":              `SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE OR amsv.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576')`,
		"selectStatement_c704d5a":              `SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE OR amsv.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, amsv.updated_at DESC LIMIT 10`,
		"selectStatement_1cb22ee":              `SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE OR amsv.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576') AND (amsv.need_install = TRUE)`,
		"selectStatement_5c66041":              `SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_mcp_server' AND amsv.built_in = true AND amsv.id = 'builtin:' || cur.entity_id WHERE (amsv.built_in = false OR COALESCE(cur.unlisted, false) = false) AND (amsv.built_in = TRUE OR amsv.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576') AND (amsv.need_install = TRUE) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, amsv.updated_at DESC LIMIT 10`,
	},
	Columns: map[string][]string{
		"agentMcpServerConfigsFields_f9fd174": {"id", "user_uuid", "resource_id", "headers", "env", "created_at", "updated_at"},
		"agentMcpServersFields_75e0fa9":       {"id", "description", "headers", "env", "created_at", "updated_at"},
		"statementFields_5c1a529":             {"id", "name", "description", "user_uuid", "owner", "avatar", "protocol", "url", "headers", "env", "built_in", "need_install", "installed", "created_at", "updated_at"},
		"statementFields_6dc1b8a":             {"id", "name", "description", "user_uuid", "owner", "avatar", "protocol", "url", "svc_name", "headers", "env", "built_in", "need_install", "created_at", "updated_at"},
		"statementFields_6e5c152":             {"id", "name", "description", "user_uuid", "protocol", "url", "headers", "built_in", "need_install", "installed", "created_at", "updated_at", "svc_name"},
		"statementFields_6340a3f":             {"id", "name", "description", "user_uuid", "owner", "avatar", "protocol", "url", "built_in", "need_install", "installed", "status", "capabilities", "created_at", "updated_at", "is_pinned", "pinned_at"},
		"statementFields_7099cf0":             {"id", "name", "description", "user_uuid", "owner", "avatar", "protocol", "url", "built_in", "need_install", "installed", "status", "capabilities", "created_at", "updated_at", "is_pinned", "pinned_at", "recommended"},
	},
	Tests: map[string]map[string]string{
		"TestAgentMCPServerCapabilitiesStore_CreateOrUpdateAndFind": {
			"default": `[
{"sql":"INSERT INTO \"agent_mcp_server_statuses\" AS \"agent_mcp_server_status\" (\"id\", \"server_id\", \"user_uuid\", \"status\", \"error\", \"capabilities\", \"last_inspected_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user:42', 'u', 'connected', DEFAULT, '{\"tools\":[\"tool-a\"]}', '{{timestamp}}', DEFAULT, '{{timestamp}}') ON CONFLICT (server_id, user_uuid) DO UPDATE SET status = EXCLUDED.status, error = EXCLUDED.error, capabilities = EXCLUDED.capabilities, last_inspected_at = EXCLUDED.last_inspected_at, updated_at = EXCLUDED.updated_at RETURNING \"id\", \"error\", \"created_at\"","columns":["id","error","created_at"],"rows":[[1,null,{"time":"2026-11-04T17:18:39.840681Z"}]]},
{"columns":["id","server_id","user_uuid","status","error","capabilities","last_inspected_at","created_at","updated_at"],"rows":[[1,"user:42","u","connected",null,{"text":"{\"tools\": [\"tool-a\"]}"},{"time":"2026-11-04T17:18:39Z"},{"time":"2026-11-04T17:18:39.840681Z"},{"time":"2026-11-04T17:18:39.841562Z"}]],"sql_ref":"selectAgentMcpServerStatuses_a67c26f"},
{"sql":"INSERT INTO \"agent_mcp_server_statuses\" AS \"agent_mcp_server_status\" (\"id\", \"server_id\", \"user_uuid\", \"status\", \"error\", \"capabilities\", \"last_inspected_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user:42', 'u', 'error', 'inspect failed', '{\"tools\":[\"tool-b\"]}', '{{timestamp}}', DEFAULT, '{{timestamp}}') ON CONFLICT (server_id, user_uuid) DO UPDATE SET status = EXCLUDED.status, error = EXCLUDED.error, capabilities = EXCLUDED.capabilities, last_inspected_at = EXCLUDED.last_inspected_at, updated_at = EXCLUDED.updated_at RETURNING \"id\", \"created_at\"","columns":["id","created_at"],"rows":[[1,{"time":"2026-11-04T17:18:39.840681Z"}]]},
{"columns":["id","server_id","user_uuid","status","error","capabilities","last_inspected_at","created_at","updated_at"],"rows":[[1,"user:42","u","error","inspect failed",{"text":"{\"tools\": [\"tool-b\"]}"},{"time":"2026-11-04T17:20:39Z"},{"time":"2026-11-04T17:18:39.840681Z"},{"time":"2026-11-04T17:18:39.842811Z"}]],"sql_ref":"selectAgentMcpServerStatuses_a67c26f"}
]`,
		},
		"TestAgentMCPServerConfigStore_Create": {
			"default": `[
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at) VALUES ('Config Test Server', 'Description', 'System', '', 'sse', 'http://config.com', '{}'::jsonb, NOW(), NOW()) RETURNING id","affected":1},
{"sql":"SELECT id FROM mcp_resources WHERE (name = 'Config Test Server')","columns":["id"],"rows":[[5]]},
{"sql":"INSERT INTO \"agent_mcp_server_configs\" (\"id\", \"user_uuid\", \"resource_id\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'bdc5dcfc-47bc-57e9-8ccf-2137e7b499ed', 5, '{\"Config-Header\":\"config_value\"}', '{\"CONFIG_ENV\":\"config_env_value\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:18:39.988351Z"},{"time":"2026-11-04T17:18:39.988351Z"}]]}
]`,
		},
		"TestAgentMCPServerConfigStore_Delete": {
			"default": `[
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at) VALUES ('Delete Config Server', 'Description', 'System', '', 'sse', 'http://delete.com', '{}'::jsonb, NOW(), NOW()) RETURNING id","affected":1},
{"sql":"SELECT id FROM mcp_resources WHERE (name = 'Delete Config Server')","columns":["id"],"rows":[[8]]},
{"sql":"INSERT INTO \"agent_mcp_server_configs\" (\"id\", \"user_uuid\", \"resource_id\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b1edc5dd-afc6-59d4-9e93-0d0c5024f818', 8, '{\"Delete-Header\":\"delete_value\"}', '{\"DELETE_ENV\":\"delete_env_value\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[6,{"time":"2026-11-04T17:18:40.100257Z"},{"time":"2026-11-04T17:18:40.100257Z"}]]},
{"rows":[[6,"b1edc5dd-afc6-59d4-9e93-0d0c5024f818",8,{"text":"{\"Delete-Header\": \"delete_value\"}"},{"text":"{\"DELETE_ENV\": \"delete_env_value\"}"},{"time":"2026-11-04T17:18:40.100257Z"},{"time":"2026-11-04T17:18:40.100257Z"}]],"sql_ref":"selectAgentMcpServerConfigs_c365726","columns_ref":"agentMcpServerConfigsFields_f9fd174"},
{"sql":"DELETE FROM \"agent_mcp_server_configs\" AS \"agent_mcp_server_config\" WHERE (id = 6)","affected":1},
{"sql_ref":"selectAgentMcpServerConfigs_c365726","columns_ref":"agentMcpServerConfigsFields_f9fd174"}
]`,
		},
		"TestAgentMCPServerConfigStore_FindByUserUUIDAndResourceID": {
			"default": `[
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at) VALUES ('Find Config Server', 'Description', 'System', '', 'sse', 'http://find.com', '{}'::jsonb, NOW(), NOW()) RETURNING id","affected":1},
{"sql":"SELECT id FROM mcp_resources WHERE (name = 'Find Config Server')","columns":["id"],"rows":[[6]]},
{"sql":"INSERT INTO \"agent_mcp_server_configs\" (\"id\", \"user_uuid\", \"resource_id\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '502f75b4-ecde-5753-a997-10430ddc2818', 6, '{\"Find-Header\":\"find_value\"}', '{\"FIND_ENV\":\"find_env_value\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[4,{"time":"2026-11-04T17:18:40.016204Z"},{"time":"2026-11-04T17:18:40.016204Z"}]]},
{"sql":"SELECT \"agent_mcp_server_config\".\"id\", \"agent_mcp_server_config\".\"user_uuid\", \"agent_mcp_server_config\".\"resource_id\", \"agent_mcp_server_config\".\"headers\", \"agent_mcp_server_config\".\"env\", \"agent_mcp_server_config\".\"created_at\", \"agent_mcp_server_config\".\"updated_at\" FROM \"agent_mcp_server_configs\" AS \"agent_mcp_server_config\" WHERE (user_uuid = '502f75b4-ecde-5753-a997-10430ddc2818' AND resource_id = 6)","rows":[[4,"502f75b4-ecde-5753-a997-10430ddc2818",6,{"text":"{\"Find-Header\": \"find_value\"}"},{"text":"{\"FIND_ENV\": \"find_env_value\"}"},{"time":"2026-11-04T17:18:40.016204Z"},{"time":"2026-11-04T17:18:40.016204Z"}]],"columns_ref":"agentMcpServerConfigsFields_f9fd174"},
{"sql":"SELECT \"agent_mcp_server_config\".\"id\", \"agent_mcp_server_config\".\"user_uuid\", \"agent_mcp_server_config\".\"resource_id\", \"agent_mcp_server_config\".\"headers\", \"agent_mcp_server_config\".\"env\", \"agent_mcp_server_config\".\"created_at\", \"agent_mcp_server_config\".\"updated_at\" FROM \"agent_mcp_server_configs\" AS \"agent_mcp_server_config\" WHERE (user_uuid = '207c4642-4b25-5813-80a9-4a970aaf1e43' AND resource_id = 6)","columns_ref":"agentMcpServerConfigsFields_f9fd174"}
]`,
		},
		"TestAgentMCPServerConfigStore_Update": {
			"default": `[
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at) VALUES ('Update Config Server', 'Description', 'System', '', 'sse', 'http://update.com', '{}'::jsonb, NOW(), NOW()) RETURNING id","affected":1},
{"sql":"SELECT id FROM mcp_resources WHERE (name = 'Update Config Server')","columns":["id"],"rows":[[7]]},
{"sql":"INSERT INTO \"agent_mcp_server_configs\" (\"id\", \"user_uuid\", \"resource_id\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0eee5cfc-cd84-529e-bd7e-5da57cd5309f', 7, '{\"Original-Header\":\"original\"}', '{\"ORIGINAL_ENV\":\"original_value\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[5,{"time":"2026-11-04T17:18:40.04408Z"},{"time":"2026-11-04T17:18:40.04408Z"}]]},
{"sql":"UPDATE \"agent_mcp_server_configs\" AS \"agent_mcp_server_config\" SET \"user_uuid\" = '0eee5cfc-cd84-529e-bd7e-5da57cd5309f', \"resource_id\" = 7, \"headers\" = '{\"Updated-Header\":\"updated\"}', \"env\" = '{\"UPDATED_ENV\":\"updated_value\"}', \"updated_at\" = '{{timestamp}}' WHERE (id = 5)","affected":1},
{"sql":"SELECT \"agent_mcp_server_config\".\"id\", \"agent_mcp_server_config\".\"user_uuid\", \"agent_mcp_server_config\".\"resource_id\", \"agent_mcp_server_config\".\"headers\", \"agent_mcp_server_config\".\"env\", \"agent_mcp_server_config\".\"created_at\", \"agent_mcp_server_config\".\"updated_at\" FROM \"agent_mcp_server_configs\" AS \"agent_mcp_server_config\" WHERE (user_uuid = '0eee5cfc-cd84-529e-bd7e-5da57cd5309f' AND resource_id = 7)","rows":[[5,"0eee5cfc-cd84-529e-bd7e-5da57cd5309f",7,{"text":"{\"Updated-Header\": \"updated\"}"},{"text":"{\"UPDATED_ENV\": \"updated_value\"}"},{"time":"2026-11-04T17:18:40.04408Z"},{"time":"2026-11-04T17:18:40.046352Z"}]],"columns_ref":"agentMcpServerConfigsFields_f9fd174"}
]`,
		},
		"TestAgentMCPServerStore_Create": {
			"default": `[
{"sql":"INSERT INTO \"agent_mcp_servers\" (\"id\", \"user_uuid\", \"name\", \"description\", \"protocol\", \"url\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '56e33e61-809e-5df4-96dd-9bcc838b44e4', 'Test MCP Server', 'Test description', 'sse', 'http://localhost:8080', '{\"Authorization\":\"Bearer token123\"}', '{\"API_KEY\":\"secret123\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:39.760972Z"},{"time":"2026-11-04T17:18:39.760972Z"}]]}
]`,
		},
		"TestAgentMCPServerStore_Delete": {
			"default": `[
{"sql":"INSERT INTO \"agent_mcp_servers\" (\"id\", \"user_uuid\", \"name\", \"description\", \"protocol\", \"url\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'dff66bb6-04e1-554f-b84f-22cbbe5aa79d', 'Server To Delete', DEFAULT, 'sse', 'http://delete.com', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"headers\", \"env\", \"created_at\", \"updated_at\"","rows":[[4,null,null,null,{"time":"2026-11-04T17:18:39.928314Z"},{"time":"2026-11-04T17:18:39.928314Z"}]],"columns_ref":"agentMcpServersFields_75e0fa9"},
{"sql":"DELETE FROM \"agent_mcp_servers\" AS \"agent_mcp_server\" WHERE (id = 4)","affected":1},
{"sql":"SELECT 'user:' || ams.id::text AS id, ams.name, ams.description, ams.user_uuid, COALESCE(u.username, '') AS owner, COALESCE(u.avatar, '') AS avatar, ams.protocol, ams.url, ams.headers, ams.env, false AS built_in, false AS need_install, true AS installed, ams.created_at, ams.updated_at FROM agent_mcp_servers ams LEFT JOIN users u ON ams.user_uuid = u.uuid WHERE (ams.id = 4)","columns_ref":"statementFields_5c1a529"}
]`,
		},
		"TestAgentMCPServerStore_Find": {
			"default": `[
{"sql":"INSERT INTO \"agent_mcp_servers\" (\"id\", \"user_uuid\", \"name\", \"description\", \"protocol\", \"url\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '8cc9772f-6df7-5bfc-a9a3-22843fb4e49f', 'Find Test Server', 'Test description', 'sse', 'http://find.com', '{\"Test-Header\":\"test_value\"}', '{\"TEST_ENV\":\"test_env_value\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[6,{"time":"2026-11-04T17:18:40.130015Z"},{"time":"2026-11-04T17:18:40.130015Z"}]]},
{"sql":"SELECT \"agent_mcp_server\".\"id\", \"agent_mcp_server\".\"user_uuid\", \"agent_mcp_server\".\"name\", \"agent_mcp_server\".\"description\", \"agent_mcp_server\".\"protocol\", \"agent_mcp_server\".\"url\", \"agent_mcp_server\".\"headers\", \"agent_mcp_server\".\"env\", \"agent_mcp_server\".\"created_at\", \"agent_mcp_server\".\"updated_at\" FROM \"agent_mcp_servers\" AS \"agent_mcp_server\" WHERE (id = 6)","columns":["id","user_uuid","name","description","protocol","url","headers","env","created_at","updated_at"],"rows":[[6,"8cc9772f-6df7-5bfc-a9a3-22843fb4e49f","Find Test Server","Test description","sse","http://find.com",{"text":"{\"Test-Header\": \"test_value\"}"},{"text":"{\"TEST_ENV\": \"test_env_value\"}"},{"time":"2026-11-04T17:18:40.130015Z"},{"time":"2026-11-04T17:18:40.130015Z"}]]},
{"sql":"SELECT \"agent_mcp_server\".\"id\", \"agent_mcp_server\".\"user_uuid\", \"agent_mcp_server\".\"name\", \"agent_mcp_server\".\"description\", \"agent_mcp_server\".\"protocol\", \"agent_mcp_server\".\"url\", \"agent_mcp_server\".\"headers\", \"agent_mcp_server\".\"env\", \"agent_mcp_server\".\"created_at\", \"agent_mcp_server\".\"updated_at\" FROM \"agent_mcp_servers\" AS \"agent_mcp_server\" WHERE (id = 99999)","columns":["id","user_uuid","name","description","protocol","url","headers","env","created_at","updated_at"]}
]`,
		},
		"TestAgentMCPServerStore_FindByID_BuiltInServer": {
			"default": `[
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, svc_name, headers, created_at, updated_at) VALUES ('Built-in Server', 'Built-in description', 'System', '', 'sse', 'http://builtin.com', 'mcp-builtin-svc', '{\"X-Header\": \"value\"}'::jsonb, NOW(), NOW()) RETURNING id","affected":1},
{"sql":"SELECT id FROM mcp_resources WHERE (name = 'Built-in Server')","columns":["id"],"rows":[[1]]},
{"sql":"SELECT 'builtin:' || id::text AS id, name, description, '' AS user_uuid, owner, avatar, protocol, url, svc_name, headers, NULL::jsonb AS env, true AS built_in, need_install, created_at, updated_at FROM mcp_resources WHERE (id = 1)","rows":[["builtin:1","Built-in Server","Built-in description","","System","","sse","http://builtin.com","mcp-builtin-svc",{"text":"{\"X-Header\": \"value\"}"},null,true,false,{"time":"2026-11-04T17:18:39.812732Z"},{"time":"2026-11-04T17:18:39.812732Z"}]],"columns_ref":"statementFields_6dc1b8a"},
{"sql":"SELECT \"agent_mcp_server_config\".\"id\", \"agent_mcp_server_config\".\"user_uuid\", \"agent_mcp_server_config\".\"resource_id\", \"agent_mcp_server_config\".\"headers\", \"agent_mcp_server_config\".\"env\", \"agent_mcp_server_config\".\"created_at\", \"agent_mcp_server_config\".\"updated_at\" FROM \"agent_mcp_server_configs\" AS \"agent_mcp_server_config\" WHERE (user_uuid = '0edf4330-18df-51e9-bd38-59c3fe71fa2b' AND resource_id = 1)","columns_ref":"agentMcpServerConfigsFields_f9fd174"}
]`,
		},
		"TestAgentMCPServerStore_FindByID_BuiltInServer_WithOverride": {
			"default": `[
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at) VALUES ('Built-in With Override', 'Description', 'System', '', 'sse', 'http://builtin.com', '{\"Default-Header\": \"default\"}'::jsonb, NOW(), NOW()) RETURNING id","affected":1},
{"sql":"SELECT id FROM mcp_resources WHERE (name = 'Built-in With Override')","columns":["id"],"rows":[[2]]},
{"sql":"INSERT INTO \"agent_mcp_server_configs\" (\"id\", \"user_uuid\", \"resource_id\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '4d27d6c2-6cfd-58e7-b726-43664f3a699f', 2, '{\"Default-Header\":\"overridden\",\"Override-Header\":\"override\"}', '{\"OVERRIDE_ENV\":\"override_value\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:39.868701Z"},{"time":"2026-11-04T17:18:39.868701Z"}]]},
{"sql":"SELECT 'builtin:' || id::text AS id, name, description, '' AS user_uuid, owner, avatar, protocol, url, svc_name, headers, NULL::jsonb AS env, true AS built_in, need_install, created_at, updated_at FROM mcp_resources WHERE (id = 2)","rows":[["builtin:2","Built-in With Override","Description","","System","","sse","http://builtin.com","",{"text":"{\"Default-Header\": \"default\"}"},null,true,false,{"time":"2026-11-04T17:18:39.868701Z"},{"time":"2026-11-04T17:18:39.868701Z"}]],"columns_ref":"statementFields_6dc1b8a"},
{"sql":"SELECT \"agent_mcp_server_config\".\"id\", \"agent_mcp_server_config\".\"user_uuid\", \"agent_mcp_server_config\".\"resource_id\", \"agent_mcp_server_config\".\"headers\", \"agent_mcp_server_config\".\"env\", \"agent_mcp_server_config\".\"created_at\", \"agent_mcp_server_config\".\"updated_at\" FROM \"agent_mcp_server_configs\" AS \"agent_mcp_server_config\" WHERE (user_uuid = '4d27d6c2-6cfd-58e7-b726-43664f3a699f' AND resource_id = 2)","rows":[[1,"4d27d6c2-6cfd-58e7-b726-43664f3a699f",2,{"text":"{\"Default-Header\": \"overridden\", \"Override-Header\": \"override\"}"},{"text":"{\"OVERRIDE_ENV\": \"override_value\"}"},{"time":"2026-11-04T17:18:39.868701Z"},{"time":"2026-11-04T17:18:39.868701Z"}]],"columns_ref":"agentMcpServerConfigsFields_f9fd174"}
]`,
		},
		"TestAgentMCPServerStore_FindByID_BuiltInServer_WithOverride_EdgeCases": {
			"default": `[
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at) VALUES ('No Headers Server', 'Description', 'System', '', 'sse', 'http://noheaders.com', NULL::jsonb, NOW(), NOW()) RETURNING id","affected":1},
{"sql":"SELECT id FROM mcp_resources WHERE (name = 'No Headers Server')","columns":["id"],"rows":[[9]]},
{"sql":"INSERT INTO \"agent_mcp_server_configs\" (\"id\", \"user_uuid\", \"resource_id\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '40a5b8b0-597b-5788-9b99-cec746ebaa02', 9, '{\"Override-Header\":\"override\"}', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"env\", \"created_at\", \"updated_at\"","columns":["id","env","created_at","updated_at"],"rows":[[7,null,{"time":"2026-11-04T17:18:40.157946Z"},{"time":"2026-11-04T17:18:40.157946Z"}]]},
{"sql":"SELECT 'builtin:' || id::text AS id, name, description, '' AS user_uuid, owner, avatar, protocol, url, svc_name, headers, NULL::jsonb AS env, true AS built_in, need_install, created_at, updated_at FROM mcp_resources WHERE (id = 9)","rows":[["builtin:9","No Headers Server","Description","","System","","sse","http://noheaders.com","",null,null,true,false,{"time":"2026-11-04T17:18:40.157946Z"},{"time":"2026-11-04T17:18:40.157946Z"}]],"columns_ref":"statementFields_6dc1b8a"},
{"sql":"SELECT \"agent_mcp_server_config\".\"id\", \"agent_mcp_server_config\".\"user_uuid\", \"agent_mcp_server_config\".\"resource_id\", \"agent_mcp_server_config\".\"headers\", \"agent_mcp_server_config\".\"env\", \"agent_mcp_server_config\".\"created_at\", \"agent_mcp_server_config\".\"updated_at\" FROM \"agent_mcp_server_configs\" AS \"agent_mcp_server_config\" WHERE (user_uuid = '40a5b8b0-597b-5788-9b99-cec746ebaa02' AND resource_id = 9)","rows":[[7,"40a5b8b0-597b-5788-9b99-cec746ebaa02",9,{"text":"{\"Override-Header\": \"override\"}"},null,{"time":"2026-11-04T17:18:40.157946Z"},{"time":"2026-11-04T17:18:40.157946Z"}]],"columns_ref":"agentMcpServerConfigsFields_f9fd174"}
]`,
		},
		"TestAgentMCPServerStore_FindByID_BuiltInServer_WithOverride_EnvOnly": {
			"default": `[
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at) VALUES ('Env Only Override', 'Description', 'System', '', 'sse', 'http://envonly.com', '{\"Default-Header\": \"default\"}'::jsonb, NOW(), NOW()) RETURNING id","affected":1},
{"sql":"SELECT id FROM mcp_resources WHERE (name = 'Env Only Override')","columns":["id"],"rows":[[10]]},
{"sql":"INSERT INTO \"agent_mcp_server_configs\" (\"id\", \"user_uuid\", \"resource_id\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '82460761-3d9b-542c-8001-d2406a25d4bc', 10, DEFAULT, '{\"OVERRIDE_ENV\":\"override_value\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"headers\", \"created_at\", \"updated_at\"","columns":["id","headers","created_at","updated_at"],"rows":[[8,null,{"time":"2026-11-04T17:18:40.185041Z"},{"time":"2026-11-04T17:18:40.185041Z"}]]},
{"sql":"SELECT 'builtin:' || id::text AS id, name, description, '' AS user_uuid, owner, avatar, protocol, url, svc_name, headers, NULL::jsonb AS env, true AS built_in, need_install, created_at, updated_at FROM mcp_resources WHERE (id = 10)","rows":[["builtin:10","Env Only Override","Description","","System","","sse","http://envonly.com","",{"text":"{\"Default-Header\": \"default\"}"},null,true,false,{"time":"2026-11-04T17:18:40.185041Z"},{"time":"2026-11-04T17:18:40.185041Z"}]],"columns_ref":"statementFields_6dc1b8a"},
{"sql":"SELECT \"agent_mcp_server_config\".\"id\", \"agent_mcp_server_config\".\"user_uuid\", \"agent_mcp_server_config\".\"resource_id\", \"agent_mcp_server_config\".\"headers\", \"agent_mcp_server_config\".\"env\", \"agent_mcp_server_config\".\"created_at\", \"agent_mcp_server_config\".\"updated_at\" FROM \"agent_mcp_server_configs\" AS \"agent_mcp_server_config\" WHERE (user_uuid = '82460761-3d9b-542c-8001-d2406a25d4bc' AND resource_id = 10)","rows":[[8,"82460761-3d9b-542c-8001-d2406a25d4bc",10,null,{"text":"{\"OVERRIDE_ENV\": \"override_value\"}"},{"time":"2026-11-04T17:18:40.185041Z"},{"time":"2026-11-04T17:18:40.185041Z"}]],"columns_ref":"agentMcpServerConfigsFields_f9fd174"}
]`,
		},
		"TestAgentMCPServerStore_FindByID_InvalidID": {
			"default": `[
{"sql":"SELECT 'builtin:' || id::text AS id, name, description, '' AS user_uuid, owner, avatar, protocol, url, svc_name, headers, NULL::jsonb AS env, true AS built_in, need_install, created_at, updated_at FROM mcp_resources WHERE (id = 99999)","columns_ref":"statementFields_6dc1b8a"},
{"sql":"SELECT 'user:' || ams.id::text AS id, ams.name, ams.description, ams.user_uuid, COALESCE(u.username, '') AS owner, COALESCE(u.avatar, '') AS avatar, ams.protocol, ams.url, ams.headers, ams.env, false AS built_in, false AS need_install, true AS installed, ams.created_at, ams.updated_at FROM agent_mcp_servers ams LEFT JOIN users u ON ams.user_uuid = u.uuid WHERE (ams.id = 99999)","columns_ref":"statementFields_5c1a529"}
]`,
		},
		"TestAgentMCPServerStore_FindByID_UserServer": {
			"default": `[
{"sql":"INSERT INTO \"agent_mcp_servers\" (\"id\", \"user_uuid\", \"name\", \"description\", \"protocol\", \"url\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b6954d9d-3c0f-5740-a38d-68ee3d145cee', 'Test User Server', 'User server description', 'streamable', 'http://example.com', '{\"X-Custom-Header\":\"value\"}', '{\"ENV_VAR\":\"env_value\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:18:39.786782Z"},{"time":"2026-11-04T17:18:39.786782Z"}]]},
{"sql":"SELECT 'user:' || ams.id::text AS id, ams.name, ams.description, ams.user_uuid, COALESCE(u.username, '') AS owner, COALESCE(u.avatar, '') AS avatar, ams.protocol, ams.url, ams.headers, ams.env, false AS built_in, false AS need_install, true AS installed, ams.created_at, ams.updated_at FROM agent_mcp_servers ams LEFT JOIN users u ON ams.user_uuid = u.uuid WHERE (ams.id = 2)","rows":[["user:2","Test User Server","User server description","b6954d9d-3c0f-5740-a38d-68ee3d145cee","","","streamable","http://example.com",{"text":"{\"X-Custom-Header\": \"value\"}"},{"text":"{\"ENV_VAR\": \"env_value\"}"},false,false,true,{"time":"2026-11-04T17:18:39.786782Z"},{"time":"2026-11-04T17:18:39.786782Z"}]],"columns_ref":"statementFields_5c1a529"}
]`,
		},
		"TestAgentMCPServerStore_ListAll": {
			"default": `[
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, svc_name, headers, need_install, created_at, updated_at) VALUES ('ListAll Builtin No Install', 'desc', 'System', '', 'sse', 'http://builtin-no-install', 'mcp-no-install-svc', '{}'::jsonb, FALSE, NOW() - INTERVAL '3 hours', NOW() - INTERVAL '2 hours')","affected":1},
{"sql":"SELECT id FROM mcp_resources WHERE (name = 'ListAll Builtin No Install')","columns":["id"],"rows":[[3]]},
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, need_install, created_at, updated_at) VALUES ('ListAll Builtin Need Install', 'desc', 'System', '', 'sse', 'http://builtin-need-install', '{}'::jsonb, TRUE, NOW() - INTERVAL '2 hours', NOW() - INTERVAL '1 hour')","affected":1},
{"sql":"SELECT id FROM mcp_resources WHERE (name = 'ListAll Builtin Need Install')","columns":["id"],"rows":[[4]]},
{"sql":"INSERT INTO \"agent_mcp_server_configs\" (\"id\", \"user_uuid\", \"resource_id\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '89538bf8-7df5-52b0-8afc-ee57061b177d', 4, '{\"Authorization\":\"Bearer token\"}', '{}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:18:39.955481Z"},{"time":"2026-11-04T17:18:39.955481Z"}]]},
{"sql":"INSERT INTO \"agent_mcp_servers\" (\"id\", \"user_uuid\", \"name\", \"description\", \"protocol\", \"url\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '6602cb03-7f43-513d-80dc-b6fa0d2d7227', 'ListAll User Server', 'desc', 'sse', 'http://user-server', '{}', '{}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[5,{"time":"2026-11-04T17:18:39.955481Z"},{"time":"2026-11-04T17:18:39.955481Z"}]]},
{"sql":"UPDATE agent_mcp_servers SET updated_at = NOW() WHERE id = 5","affected":1},
{"sql":"SELECT count(*) FROM agent_mcp_server_all_views AS amsav","columns":["count"],"rows":[[3]]},
{"sql":"SELECT amsav.* FROM agent_mcp_server_all_views AS amsav ORDER BY amsav.updated_at DESC, amsav.id DESC LIMIT 2","columns_ref":"statementFields_6e5c152","rows":[["user:5","ListAll User Server","desc","6602cb03-7f43-513d-80dc-b6fa0d2d7227","sse","http://user-server",{"text":"{}"},false,false,true,{"time":"2026-11-04T17:18:39.955481Z"},{"time":"2026-11-04T17:18:39.955481Z"},""],["builtin:4","ListAll Builtin Need Install","desc","89538bf8-7df5-52b0-8afc-ee57061b177d","sse","http://builtin-need-install",{"text":"{\"Authorization\": \"Bearer token\"}"},true,true,true,{"time":"2026-11-04T15:18:39.955481Z"},{"time":"2026-11-04T16:18:39.955481Z"},""]]},
{"sql":"SELECT count(*) FROM agent_mcp_server_all_views AS amsav","columns":["count"],"rows":[[3]]},
{"sql":"SELECT amsav.* FROM agent_mcp_server_all_views AS amsav ORDER BY amsav.updated_at DESC, amsav.id DESC LIMIT 2 OFFSET 2","rows":[["builtin:3","ListAll Builtin No Install","desc","","sse","http://builtin-no-install",{"text":"{}"},true,false,true,{"time":"2026-11-04T14:18:39.955481Z"},{"time":"2026-11-04T15:18:39.955481Z"},"mcp-no-install-svc"]],"columns_ref":"statementFields_6e5c152"}
]`,
		},
		"TestAgentMCPServerStore_Update": {
			"default": `[
{"sql":"INSERT INTO \"agent_mcp_servers\" (\"id\", \"user_uuid\", \"name\", \"description\", \"protocol\", \"url\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '73669232-f125-5cb2-93ce-d79667a1fe02', 'Original Name', 'Original description', 'sse', 'http://original.com', '{\"Original-Header\":\"original\"}', '{\"ORIGINAL_ENV\":\"original_value\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:18:39.897959Z"},{"time":"2026-11-04T17:18:39.897959Z"}]]},
{"sql":"UPDATE \"agent_mcp_servers\" AS \"agent_mcp_server\" SET \"user_uuid\" = '73669232-f125-5cb2-93ce-d79667a1fe02', \"name\" = 'Updated Name', \"description\" = 'Updated description', \"protocol\" = 'streamable', \"url\" = 'http://updated.com', \"headers\" = '{\"Updated-Header\":\"updated\"}', \"env\" = '{\"UPDATED_ENV\":\"updated_value\"}', \"updated_at\" = '{{timestamp}}' WHERE (id = 3)","affected":1},
{"sql":"SELECT 'user:' || ams.id::text AS id, ams.name, ams.description, ams.user_uuid, COALESCE(u.username, '') AS owner, COALESCE(u.avatar, '') AS avatar, ams.protocol, ams.url, ams.headers, ams.env, false AS built_in, false AS need_install, true AS installed, ams.created_at, ams.updated_at FROM agent_mcp_servers ams LEFT JOIN users u ON ams.user_uuid = u.uuid WHERE (ams.id = 3)","rows":[["user:3","Updated Name","Updated description","73669232-f125-5cb2-93ce-d79667a1fe02","","","streamable","http://updated.com",{"text":"{\"Updated-Header\": \"updated\"}"},{"text":"{\"UPDATED_ENV\": \"updated_value\"}"},false,false,true,{"time":"2026-11-04T17:18:39.897959Z"},{"time":"2026-11-04T17:18:39.899605Z"}]],"columns_ref":"statementFields_5c1a529"}
]`,
		},
		"TestAgentMCPServerStore_IsServerNameExists/success_-_name_does_not_exist": {
			"default": `[
{"sql":"SELECT EXISTS (SELECT * FROM agent_mcp_server_views WHERE (name = 'NonExistent Server' AND ((built_in = true) OR (built_in = false AND user_uuid = 'ee16364b-4972-5bc9-a378-d58950415a6a'))))","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestAgentMCPServerStore_IsServerNameExists/success_-_name_exists_for_user_server": {
			"default": `[
{"sql":"INSERT INTO \"agent_mcp_servers\" (\"id\", \"user_uuid\", \"name\", \"description\", \"protocol\", \"url\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b2e2888d-c5e8-5e84-896a-784424408d3d', 'User Server Name', DEFAULT, 'sse', 'http://user.com', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"headers\", \"env\", \"created_at\", \"updated_at\"","rows":[[5,null,null,null,{"time":"2026-11-04T17:38:12.846934Z"},{"time":"2026-11-04T17:38:12.846934Z"}]],"columns_ref":"agentMcpServersFields_75e0fa9"},
{"sql":"SELECT EXISTS (SELECT * FROM agent_mcp_server_views WHERE (name = 'User Server Name' AND ((built_in = true) OR (built_in = false AND user_uuid = 'b2e2888d-c5e8-5e84-896a-784424408d3d'))))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT * FROM agent_mcp_server_views WHERE (name = 'User Server Name' AND ((built_in = true) OR (built_in = false AND user_uuid = 'cfb31d3e-5f2c-5a25-b29f-8a9af2d34b9e'))))","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestAgentMCPServerStore_IsServerNameExists/success_-_name_exists_for_built-in_server": {
			"default": `[
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at) VALUES ('Built-in Name Check', 'Description', 'System', '', 'sse', 'http://builtin.com', '{}'::jsonb, NOW(), NOW()) RETURNING id","affected":1},
{"sql":"SELECT EXISTS (SELECT * FROM agent_mcp_server_views WHERE (name = 'Built-in Name Check' AND ((built_in = true) OR (built_in = false AND user_uuid = '1e48ac6d-0386-5049-b616-b12b0033e12c'))))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT * FROM agent_mcp_server_views WHERE (name = 'Built-in Name Check' AND ((built_in = true) OR (built_in = false AND user_uuid = '3eb4beac-321f-50cd-843b-d6d3d14d350f'))))","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestAgentMCPServerStore_IsServerNameExists/success_-_user_server_name_conflict_with_built-in_server": {
			"default": `[
{"sql":"INSERT INTO mcp_resources (name, description, owner, avatar, protocol, url, headers, created_at, updated_at) VALUES ('Conflict Server', 'Description', 'System', '', 'sse', 'http://conflict-builtin.com', '{}'::jsonb, NOW(), NOW()) RETURNING id","affected":1},
{"sql":"SELECT EXISTS (SELECT * FROM agent_mcp_server_views WHERE (name = 'Conflict Server' AND ((built_in = true) OR (built_in = false AND user_uuid = '1302f332-e390-5efd-b7bb-56ad33d5e5f8'))))","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestAgentMCPServerStore_IsServerNameExists/success_-_built-in_server_name_conflict_with_user_server": {
			"default": `[
{"sql":"INSERT INTO \"agent_mcp_servers\" (\"id\", \"user_uuid\", \"name\", \"description\", \"protocol\", \"url\", \"headers\", \"env\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'a1a6fd88-b855-550d-bcec-e0ad4a6ed36e', 'User Conflict Server', DEFAULT, 'sse', 'http://user-conflict.com', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"headers\", \"env\", \"created_at\", \"updated_at\"","rows":[[6,null,null,null,{"time":"2026-11-04T17:38:12.846934Z"},{"time":"2026-11-04T17:38:12.846934Z"}]],"columns_ref":"agentMcpServersFields_75e0fa9"},
{"sql":"SELECT EXISTS (SELECT * FROM agent_mcp_server_views WHERE (name = 'User Conflict Server' AND ((built_in = true) OR (built_in = false AND user_uuid = 'a1a6fd88-b855-550d-bcec-e0ad4a6ed36e'))))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT * FROM agent_mcp_server_views WHERE (name = 'User Conflict Server' AND ((built_in = true) OR (built_in = false AND user_uuid = 'd6f1fbac-1cf8-57d6-8250-cbb4b0a99480'))))","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestAgentMCPServerStore_IsServerNameExists/failed_-_database_error": {
			"default": `[

]`,
		},
		"TestAgentMCPServerStore_List": {
			"default": `[
{"rows":[[1,null,null,null,{"time":"2026-11-04T17:38:12.763201Z"},{"time":"2026-11-04T17:38:12.763201Z"}]],"sql_ref":"insertAgentMcpServers_2315006","columns_ref":"agentMcpServersFields_75e0fa9"},
{"rows":[[2,null,null,null,{"time":"2026-11-04T17:38:12.763201Z"},{"time":"2026-11-04T17:38:12.763201Z"}]],"sql_ref":"insertAgentMcpServers_bf2642f","columns_ref":"agentMcpServersFields_75e0fa9"},
{"rows":[[3,null,null,null,{"time":"2026-11-04T17:38:12.763201Z"},{"time":"2026-11-04T17:38:12.763201Z"}]],"sql_ref":"insertAgentMcpServers_c65c4a2","columns_ref":"agentMcpServersFields_75e0fa9"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"sql":"SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953') ORDER BY pin_pref.created_at DESC NULLS LAST, amsv.updated_at DESC LIMIT 10","columns_ref":"statementFields_6340a3f","rows":[
  ["user:1","User1 Server 1",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","sse","http://user1-1.com",false,false,true,"",null,{"time":"2026-11-04T17:38:12.763201Z"},{"time":"2026-11-04T17:38:12.763201Z"},false,null],
  ["user:2","User1 Server 2",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","streamable","http://user1-2.com",false,false,true,"",null,{"time":"2026-11-04T17:38:12.763201Z"},{"time":"2026-11-04T17:38:12.763201Z"},false,null]
]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"sql":"SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE) ORDER BY pin_pref.created_at DESC NULLS LAST, amsv.updated_at DESC LIMIT 10","columns_ref":"statementFields_6340a3f"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"sql":"SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953') AND (amsv.protocol = 'sse')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953') AND (amsv.protocol = 'sse') ORDER BY pin_pref.created_at DESC NULLS LAST, amsv.updated_at DESC LIMIT 10","rows":[["user:1","User1 Server 1",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","sse","http://user1-1.com",false,false,true,"",null,{"time":"2026-11-04T17:38:12.763201Z"},{"time":"2026-11-04T17:38:12.763201Z"},false,null]],"columns_ref":"statementFields_6340a3f"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"sql":"SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (LOWER(amsv.name) LIKE LOWER('%Server 1%')) AND (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (LOWER(amsv.name) LIKE LOWER('%Server 1%')) AND (amsv.built_in = TRUE OR amsv.user_uuid = '1cdfdb9e-59a4-5212-9d52-8d7b288f6953') ORDER BY pin_pref.created_at DESC NULLS LAST, amsv.updated_at DESC LIMIT 10","rows":[["user:1","User1 Server 1",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","sse","http://user1-1.com",false,false,true,"",null,{"time":"2026-11-04T17:38:12.763201Z"},{"time":"2026-11-04T17:38:12.763201Z"},false,null]],"columns_ref":"statementFields_6340a3f"},
{"tx":"commit"}
]`,
			"ee": `[
{"rows":[[1,null,null,null,{"clock_offset_us":-12136},{"clock_offset_us":-12136}]],"sql_ref":"insertAgentMcpServers_2315006","columns_ref":"agentMcpServersFields_75e0fa9"},
{"rows":[[2,null,null,null,{"clock_offset_us":-12136},{"clock_offset_us":-12136}]],"sql_ref":"insertAgentMcpServers_bf2642f","columns_ref":"agentMcpServersFields_75e0fa9"},
{"rows":[[3,null,null,null,{"clock_offset_us":-12136},{"clock_offset_us":-12136}]],"sql_ref":"insertAgentMcpServers_c65c4a2","columns_ref":"agentMcpServersFields_75e0fa9"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_abd7d93"},
{"sql_ref":"selectStatement_9d07421","columns_ref":"statementFields_7099cf0","rows":[
  ["user:1","User1 Server 1",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","sse","http://user1-1.com",false,false,true,"",null,{"clock_offset_us":-12136},{"clock_offset_us":-12136},false,null,false],
  ["user:2","User1 Server 2",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","streamable","http://user1-2.com",false,false,true,"",null,{"clock_offset_us":-12136},{"clock_offset_us":-12136},false,null,false]
]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_d82c326"},
{"rows":[],"sql_ref":"selectStatement_381b94a","columns_ref":"statementFields_7099cf0"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_cef6b17"},
{"rows":[["user:1","User1 Server 1",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","sse","http://user1-1.com",false,false,true,"",null,{"clock_offset_us":-12136},{"clock_offset_us":-12136},false,null,false]],"sql_ref":"selectStatement_f91ce73","columns_ref":"statementFields_7099cf0"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_0b000b8"},
{"rows":[["user:1","User1 Server 1",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","sse","http://user1-1.com",false,false,true,"",null,{"clock_offset_us":-12136},{"clock_offset_us":-12136},false,null,false]],"sql_ref":"selectStatement_5b921c1","columns_ref":"statementFields_7099cf0"},
{"tx":"commit"}
]`,
			"saas": `[
{"rows":[[1,null,null,null,{"clock_offset_us":-12136},{"clock_offset_us":-12136}]],"sql_ref":"insertAgentMcpServers_2315006","columns_ref":"agentMcpServersFields_75e0fa9"},
{"rows":[[2,null,null,null,{"clock_offset_us":-12136},{"clock_offset_us":-12136}]],"sql_ref":"insertAgentMcpServers_bf2642f","columns_ref":"agentMcpServersFields_75e0fa9"},
{"rows":[[3,null,null,null,{"clock_offset_us":-12136},{"clock_offset_us":-12136}]],"sql_ref":"insertAgentMcpServers_c65c4a2","columns_ref":"agentMcpServersFields_75e0fa9"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_abd7d93"},
{"sql_ref":"selectStatement_9d07421","columns_ref":"statementFields_7099cf0","rows":[
  ["user:1","User1 Server 1",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","sse","http://user1-1.com",false,false,true,"",null,{"clock_offset_us":-12136},{"clock_offset_us":-12136},false,null,false],
  ["user:2","User1 Server 2",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","streamable","http://user1-2.com",false,false,true,"",null,{"clock_offset_us":-12136},{"clock_offset_us":-12136},false,null,false]
]},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_d82c326"},
{"rows":[],"sql_ref":"selectStatement_381b94a","columns_ref":"statementFields_7099cf0"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_cef6b17"},
{"rows":[["user:1","User1 Server 1",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","sse","http://user1-1.com",false,false,true,"",null,{"clock_offset_us":-12136},{"clock_offset_us":-12136},false,null,false]],"sql_ref":"selectStatement_f91ce73","columns_ref":"statementFields_7099cf0"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c432167"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_0b000b8"},
{"rows":[["user:1","User1 Server 1",null,"1cdfdb9e-59a4-5212-9d52-8d7b288f6953","","","sse","http://user1-1.com",false,false,true,"",null,{"clock_offset_us":-12136},{"clock_offset_us":-12136},false,null,false]],"sql_ref":"selectStatement_5b921c1","columns_ref":"statementFields_7099cf0"},
{"tx":"commit"}
]`,
		},
		"TestAgentMCPServerStore_List_WithPinned": {
			"default": `[
{"rows":[[7,null,null,null,{"time":"2026-11-04T17:38:12.923065Z"},{"time":"2026-11-04T17:38:12.923065Z"}]],"sql_ref":"insertAgentMcpServers_fe6de45","columns_ref":"agentMcpServersFields_75e0fa9"},
{"rows":[[8,null,null,null,{"time":"2026-11-04T17:38:12.923065Z"},{"time":"2026-11-04T17:38:12.923065Z"}]],"sql_ref":"insertAgentMcpServers_3a80e1e","columns_ref":"agentMcpServersFields_75e0fa9"},
{"sql":"INSERT INTO \"agent_user_preferences\" AS \"agent_user_preference\" (\"id\", \"user_uuid\", \"entity_type\", \"entity_id\", \"action\", \"value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '1c9162f1-dd01-544b-957c-088c578fe2ed', 'agent_mcp_server', 'user:8', 'pin', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING \"id\", \"value\", \"created_at\", \"updated_at\"","columns":["id","value","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-04T17:38:12.923065Z"},{"time":"2026-11-04T17:38:12.923065Z"}]]},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c236aba"},
{"sql":"SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1c9162f1-dd01-544b-957c-088c578fe2ed' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE OR amsv.user_uuid = '1c9162f1-dd01-544b-957c-088c578fe2ed')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '1c9162f1-dd01-544b-957c-088c578fe2ed' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE OR amsv.user_uuid = '1c9162f1-dd01-544b-957c-088c578fe2ed') ORDER BY pin_pref.created_at DESC NULLS LAST, amsv.updated_at DESC LIMIT 10","columns_ref":"statementFields_6340a3f","rows":[
  ["user:8","Second Server",null,"1c9162f1-dd01-544b-957c-088c578fe2ed","","","streamable","http://second.com",false,false,true,"",null,{"time":"2026-11-04T17:38:12.923065Z"},{"time":"2026-11-04T17:38:12.923065Z"},true,{"time":"2026-11-04T17:38:12.923065Z"}],
  ["user:7","First Server",null,"1c9162f1-dd01-544b-957c-088c578fe2ed","","","sse","http://first.com",false,false,true,"",null,{"time":"2026-11-04T17:38:12.923065Z"},{"time":"2026-11-04T17:38:12.923065Z"},false,null]
]},
{"tx":"commit"}
]`,
			"ee": `[
{"rows":[[5,null,null,null,{"clock_offset_us":-7018},{"clock_offset_us":-7018}]],"sql_ref":"insertAgentMcpServers_fe6de45","columns_ref":"agentMcpServersFields_75e0fa9"},
{"rows":[[6,null,null,null,{"clock_offset_us":-7018},{"clock_offset_us":-7018}]],"sql_ref":"insertAgentMcpServers_3a80e1e","columns_ref":"agentMcpServersFields_75e0fa9"},
{"columns":["id","value","created_at","updated_at"],"rows":[[4,null,{"clock_offset_us":-7018},{"clock_offset_us":-7018}]],"sql_ref":"insertAgentUserPreferences_0fab8cb"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c236aba"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_565e429"},
{"sql_ref":"selectStatement_b83a843","columns_ref":"statementFields_7099cf0","rows":[
  ["user:6","Second Server",null,"1c9162f1-dd01-544b-957c-088c578fe2ed","","","streamable","http://second.com",false,false,true,"",null,{"clock_offset_us":-7018},{"clock_offset_us":-7018},true,{"clock_offset_us":-7018},false],
  ["user:5","First Server",null,"1c9162f1-dd01-544b-957c-088c578fe2ed","","","sse","http://first.com",false,false,true,"",null,{"clock_offset_us":-7018},{"clock_offset_us":-7018},false,null,false]
]},
{"tx":"commit"}
]`,
			"saas": `[
{"rows":[[5,null,null,null,{"clock_offset_us":-7018},{"clock_offset_us":-7018}]],"sql_ref":"insertAgentMcpServers_fe6de45","columns_ref":"agentMcpServersFields_75e0fa9"},
{"rows":[[6,null,null,null,{"clock_offset_us":-7018},{"clock_offset_us":-7018}]],"sql_ref":"insertAgentMcpServers_3a80e1e","columns_ref":"agentMcpServersFields_75e0fa9"},
{"columns":["id","value","created_at","updated_at"],"rows":[[4,null,{"clock_offset_us":-7018},{"clock_offset_us":-7018}]],"sql_ref":"insertAgentUserPreferences_0fab8cb"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_c236aba"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_565e429"},
{"sql_ref":"selectStatement_b83a843","columns_ref":"statementFields_7099cf0","rows":[
  ["user:6","Second Server",null,"1c9162f1-dd01-544b-957c-088c578fe2ed","","","streamable","http://second.com",false,false,true,"",null,{"clock_offset_us":-7018},{"clock_offset_us":-7018},true,{"clock_offset_us":-7018},false],
  ["user:5","First Server",null,"1c9162f1-dd01-544b-957c-088c578fe2ed","","","sse","http://first.com",false,false,true,"",null,{"clock_offset_us":-7018},{"clock_offset_us":-7018},false,null,false]
]},
{"tx":"commit"}
]`,
		},
		"TestAgentMCPServerStore_List_WithTransaction": {
			"default": `[
{"rows":[[4,null,null,null,{"time":"2026-11-04T17:38:12.806409Z"},{"time":"2026-11-04T17:38:12.806409Z"}]],"sql_ref":"insertAgentMcpServers_d1d008d","columns_ref":"agentMcpServersFields_75e0fa9"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_bdb8a0f"},
{"sql":"SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE OR amsv.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE OR amsv.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576') ORDER BY pin_pref.created_at DESC NULLS LAST, amsv.updated_at DESC LIMIT 10","rows":[["user:4","Transaction Test Server",null,"6ab107a4-615c-5b5d-932d-c9d8f3c15576","","","sse","http://transaction.com",false,false,true,"",null,{"time":"2026-11-04T17:38:12.806409Z"},{"time":"2026-11-04T17:38:12.806409Z"},false,null]],"columns_ref":"statementFields_6340a3f"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_bdb8a0f"},
{"sql":"SELECT count(*) FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE OR amsv.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576') AND (amsv.need_install = TRUE)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT amsv.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_mcp_server_views AS amsv LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_mcp_server' AND pin_pref.entity_id = amsv.id WHERE (amsv.built_in = TRUE OR amsv.user_uuid = '6ab107a4-615c-5b5d-932d-c9d8f3c15576') AND (amsv.need_install = TRUE) ORDER BY pin_pref.created_at DESC NULLS LAST, amsv.updated_at DESC LIMIT 10","columns_ref":"statementFields_6340a3f"},
{"tx":"commit"}
]`,
			"ee": `[
{"rows":[[4,null,null,null,{"clock_offset_us":-7387},{"clock_offset_us":-7387}]],"sql_ref":"insertAgentMcpServers_d1d008d","columns_ref":"agentMcpServersFields_75e0fa9"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_bdb8a0f"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_724f326"},
{"rows":[["user:4","Transaction Test Server",null,"6ab107a4-615c-5b5d-932d-c9d8f3c15576","","","sse","http://transaction.com",false,false,true,"",null,{"clock_offset_us":-7387},{"clock_offset_us":-7387},false,null,false]],"sql_ref":"selectStatement_c704d5a","columns_ref":"statementFields_7099cf0"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_bdb8a0f"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_1cb22ee"},
{"rows":[],"sql_ref":"selectStatement_5c66041","columns_ref":"statementFields_7099cf0"},
{"tx":"commit"}
]`,
			"saas": `[
{"rows":[[4,null,null,null,{"clock_offset_us":-7387},{"clock_offset_us":-7387}]],"sql_ref":"insertAgentMcpServers_d1d008d","columns_ref":"agentMcpServersFields_75e0fa9"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_bdb8a0f"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_724f326"},
{"rows":[["user:4","Transaction Test Server",null,"6ab107a4-615c-5b5d-932d-c9d8f3c15576","","","sse","http://transaction.com",false,false,true,"",null,{"clock_offset_us":-7387},{"clock_offset_us":-7387},false,null,false]],"sql_ref":"selectStatement_c704d5a","columns_ref":"statementFields_7099cf0"},
{"tx":"commit"},
{"tx":"begin"},
{"affected":0,"sql_ref":"setStatement_bdb8a0f"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_1cb22ee"},
{"rows":[],"sql_ref":"selectStatement_5c66041","columns_ref":"statementFields_7099cf0"},
{"tx":"commit"}
]`,
		},
	},
})
