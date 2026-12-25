package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSecurityScanPluginStoreVersionsAndEnablement(t *testing.T) {
	ctx := context.Background()
	db, err := NewDB(ctx, DBConfig{Dialect: DialectSQLite, DSN: "file:security-scan-plugin-test?mode=memory&cache=shared", DisableAuditHook: true})
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Core.NewCreateTable().Model((*SecurityScanPluginInstance)(nil)).Exec(ctx)
	require.NoError(t, err)
	store := NewSecurityScanPluginStoreWithDB(db)
	plugin := &SecurityScanPluginInstance{
		Name: "scanner", Version: "v1", PackageDigest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", InstallSource: "preinstalled", Verification: "not_verified", ConfigJSON: json.RawMessage(`{}`),
		ConfigVersion: 1, ProtocolVersion: "1", CapabilitiesJSON: json.RawMessage(`{"protocol_version":"1"}`),
	}
	require.NoError(t, store.Create(ctx, plugin))
	require.Positive(t, plugin.ID)
	scans := NewSecurityScanStoreWithDB(db)
	enabled, err := scans.PluginEnabled(ctx, plugin.Name)
	require.NoError(t, err)
	require.False(t, enabled)
	active, err := store.List(ctx, true)
	require.NoError(t, err)
	require.Empty(t, active)
	plugin.Enabled = true
	plugin.ConfigVersion = 2
	require.NoError(t, store.Update(ctx, plugin, 1))
	active, err = store.List(ctx, true)
	require.NoError(t, err)
	require.Len(t, active, 1)
	enabled, err = scans.PluginEnabled(ctx, plugin.Name)
	require.NoError(t, err)
	require.True(t, enabled)
	enabled, err = scans.PluginEnabled(ctx, "other")
	require.NoError(t, err)
	require.False(t, enabled)
	require.Equal(t, int64(2), active[0].ConfigVersion)
	var capabilities map[string]any
	require.NoError(t, json.Unmarshal(active[0].CapabilitiesJSON, &capabilities))
	require.Equal(t, "1", capabilities["protocol_version"])
	plugin.ConfigVersion = 3
	require.ErrorIs(t, store.Update(ctx, plugin, 1), sql.ErrNoRows)
	stored, err := store.Get(ctx, plugin.ID)
	require.NoError(t, err)
	require.Equal(t, int64(2), stored.ConfigVersion)
}
