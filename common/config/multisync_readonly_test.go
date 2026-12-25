package config

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMultiSyncReadOnlyAccountsConfig(t *testing.T) {
	previous := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previous) })

	const key = "STARHUB_SERVER_MULTI_SYNC_READONLY_ACCOUNTS"
	t.Setenv(key, "")
	require.NoError(t, os.Unsetenv(key))

	cfg, err := loadConfig()
	require.NoError(t, err)
	require.Equal(t, []string{DefaultMultiSyncReadOnlyAccount}, cfg.MultiSync.ReadOnlyAccounts)
	require.True(t, cfg.IsMultiSyncReadOnlyAccount("multisync"))
	require.True(t, cfg.IsMultiSyncReadOnlyAccount("MultiSync"))
	require.True(t, cfg.IsMultiSyncReadOnlyAccount("  MULTISYNC  "))
	require.False(t, cfg.IsMultiSyncReadOnlyAccount("alice"))

	t.Setenv(key, "syncbot, sync-ro")
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.True(t, cfg.IsMultiSyncReadOnlyAccount("multisync"), "canonical multisync account must remain fail-closed even when omitted from env")
	require.True(t, cfg.IsMultiSyncReadOnlyAccount("syncbot"))
	require.True(t, cfg.IsMultiSyncReadOnlyAccount("SyncBot"))
	require.True(t, cfg.IsMultiSyncReadOnlyAccount("  SYNC-RO "))
	require.False(t, cfg.IsMultiSyncReadOnlyAccount("syncbot2"))
	require.False(t, cfg.IsMultiSyncReadOnlyAccount(""))
	require.False(t, cfg.IsMultiSyncReadOnlyAccount("   "))
}

func TestIsMultiSyncReadOnlyAccountFailClosed(t *testing.T) {
	var nilCfg *Config
	require.True(t, nilCfg.IsMultiSyncReadOnlyAccount("multisync"))
	require.True(t, nilCfg.IsMultiSyncReadOnlyAccount("MULTISYNC"))
	require.True(t, nilCfg.IsMultiSyncReadOnlyAccount(" MultiSync "))
	require.False(t, nilCfg.IsMultiSyncReadOnlyAccount("alice"))
	require.False(t, nilCfg.IsMultiSyncReadOnlyAccount(""))

	emptyCfg := &Config{}
	require.True(t, emptyCfg.IsMultiSyncReadOnlyAccount("multisync"))
	require.False(t, emptyCfg.IsMultiSyncReadOnlyAccount("custom-sync"))

	commaCfg := &Config{}
	commaCfg.MultiSync.ReadOnlyAccounts = []string{"custom-a, custom-b"}
	require.True(t, commaCfg.IsMultiSyncReadOnlyAccount("CUSTOM-A"))
	require.True(t, commaCfg.IsMultiSyncReadOnlyAccount("custom-b"))
	require.True(t, commaCfg.IsMultiSyncReadOnlyAccount("multisync"))
}
