package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

// TestGatewayMCPServerCapabilityStore_CreateOrUpdate_FindByServerAndConfig checks the conflict key, replaced fields, and JSON lookup mapping.
func TestGatewayMCPServerCapabilityStore_CreateOrUpdate_FindByServerAndConfig(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewGatewayMCPServerCapabilityStoreWithDB(db)
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tools := range []string{`[]`, `["read"]`} {
		payload := `{"tools":` + tools + `}`
		mock.ExpectQuery(mockSQLPattern(
			`INSERT INTO "gateway_mcp_server_capabilities"`,
			`VALUES (DEFAULT, 7, 'server-a', 'hash-a', '`+payload+`', 'connected'`,
			`ON CONFLICT (mcp_server_id, config_hash) DO UPDATE SET mcp_server_name = EXCLUDED.mcp_server_name, capabilities = EXCLUDED.capabilities, status = EXCLUDED.status, error = EXCLUDED.error, protocol_version = EXCLUDED.protocol_version, refreshed_at = EXCLUDED.refreshed_at, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at RETURNING`,
			`"created_at"`,
		)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
		values := []any{}
		if tools != `[]` {
			values = []any{"read"}
		}
		input := &database.GatewayMCPServerCapability{MCPServerID: 7, MCPServerName: "server-a", ConfigHash: "hash-a", Capabilities: map[string]any{"tools": values}, Status: "connected", ProtocolVersion: "2025-11-25", RefreshedAt: now, ExpiresAt: now.Add(time.Hour)}
		require.NoError(t, store.CreateOrUpdate(ctx, input))
		require.Equal(t, int64(9), input.ID)
		mock.ExpectQuery(mockSQLPattern(
			"SELECT",
			`FROM "gateway_mcp_server_capabilities" AS "gateway_mcp_server_capability" WHERE (mcp_server_id = 7 AND config_hash = 'hash-a')`,
		)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "mcp_server_id", "config_hash", "capabilities", "status", "protocol_version", "expires_at"}).AddRow(9, 7, "hash-a", payload, "connected", "2025-11-25", now.Add(time.Hour)))
		got, err := store.FindByServerAndConfig(ctx, 7, "hash-a")
		require.NoError(t, err)
		require.Equal(t, input.Capabilities, got.Capabilities)
		require.Equal(t, "2025-11-25", got.ProtocolVersion)
		require.Equal(t, input.ExpiresAt, got.ExpiresAt)
	}
}

// TestGatewayMCPServerCapabilityStore_UpsertErrorPreservesCatalog checks the error UPSERT excludes catalog/revision columns from its update clause.
func TestGatewayMCPServerCapabilityStore_UpsertErrorPreservesCatalog(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewGatewayMCPServerCapabilityStoreWithDB(db)
	for _, hash := range []string{"hash-a", "hash-b"} {
		// Match the entire update clause so catalog columns cannot be overwritten.
		mock.ExpectQuery(mockSQLPattern(
			`INSERT INTO "gateway_mcp_server_capabilities"`,
			`VALUES (DEFAULT, 7, 'server-a', '`+hash+`', DEFAULT, 'error', 'unreachable'`,
			`ON CONFLICT (mcp_server_id, config_hash) DO UPDATE SET mcp_server_name = EXCLUDED.mcp_server_name, status = EXCLUDED.status, error = EXCLUDED.error, refreshed_at = EXCLUDED.refreshed_at, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at RETURNING`,
			`"created_at"`,
		)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
		input := &database.GatewayMCPServerCapability{MCPServerID: 7, MCPServerName: "server-a", ConfigHash: hash, Error: "unreachable", Capabilities: map[string]any{"tools": []any{"discard"}}, ProtocolVersion: "discard"}
		require.NoError(t, store.UpsertError(context.Background(), input))
		require.Equal(t, "error", input.Status)
		require.Nil(t, input.Capabilities)
		require.Empty(t, input.ProtocolVersion)
	}
}

// TestGatewayMCPServerCapabilityStore_DeleteByServer checks server-scoped deletion, missing lookup, and database errors.
func TestGatewayMCPServerCapabilityStore_DeleteByServer(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewGatewayMCPServerCapabilityStoreWithDB(db)
	query := mockSQLPattern(`DELETE FROM "gateway_mcp_server_capabilities" AS "gateway_mcp_server_capability" WHERE (mcp_server_id = 7)`)
	mock.ExpectExec(query).WillReturnResult(sqlmock.NewResult(0, 2))
	require.NoError(t, store.DeleteByServer(context.Background(), 7))
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "gateway_mcp_server_capabilities" AS "gateway_mcp_server_capability" WHERE (mcp_server_id = 7 AND config_hash = 'hash-a')`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	got, err := store.FindByServerAndConfig(context.Background(), 7, "hash-a")
	require.NoError(t, err)
	require.Nil(t, got)
	mock.ExpectExec(query).WillReturnError(errors.New("delete failed"))
	require.Error(t, store.DeleteByServer(context.Background(), 7))
}

// TestGatewayMCPServerCapabilityStore_DeleteExpired_DeleteAllForUserBackend checks expiry cutoff and backend-scoped cleanup.
func TestGatewayMCPServerCapabilityStore_DeleteExpired_DeleteAllForUserBackend(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewGatewayMCPServerCapabilityStoreWithDB(db)
	mock.ExpectExec(mockSQLPattern(
		`DELETE FROM "gateway_mcp_server_capabilities" AS "gateway_mcp_server_capability" WHERE (expires_at < `,
		`)`,
	)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	require.NoError(t, store.DeleteExpired(context.Background()))
	mock.ExpectExec(mockSQLPattern(`DELETE FROM "gateway_mcp_server_capabilities" AS "gateway_mcp_server_capability" WHERE (mcp_server_id = 7)`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.DeleteAllForUserBackend(context.Background(), 7))
}
