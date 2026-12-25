package config

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAgentTokenTTLConfiguration(t *testing.T) {
	previousFile := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previousFile) })

	const key = "STARHUB_JWT_AGENT_TOKEN_TTL"
	t.Setenv(key, "")
	require.NoError(t, os.Unsetenv(key))

	cfg, err := loadConfig()
	require.NoError(t, err)
	require.Equal(t, 15*time.Minute, cfg.JWT.AgentTokenTTL)

	t.Setenv(key, "30m")
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.Equal(t, 30*time.Minute, cfg.JWT.AgentTokenTTL)
}
