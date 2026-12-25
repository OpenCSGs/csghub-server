package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAdminJWTTimeoutConfiguration(t *testing.T) {
	previousFile := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previousFile) })

	envKeys := []string{
		"STARHUB_JWT_VALIDATE_HOUR",
		"OPENCSG_USER_SERVER_SUPER_ADMIN_IDLE_TIMEOUT_MINUTES",
		"OPENCSG_USER_SERVER_SUPER_ADMIN_VALID_TIMEOUT_MINUTES",
		"OPENCSG_USER_SERVER_ADMIN_IDLE_TIMEOUT_MINUTES",
		"OPENCSG_USER_SERVER_ADMIN_VALID_TIMEOUT_MINUTES",
	}
	for _, key := range envKeys {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}

	cfg, err := loadConfig()
	require.NoError(t, err)
	require.Equal(t, 30, cfg.User.SuperAdminIdleTimeoutMinutes)
	require.Equal(t, 240, cfg.User.SuperAdminValidTimeoutMinutes)
	require.Equal(t, 60, cfg.User.AdminIdleTimeoutMinutes)
	require.Equal(t, 480, cfg.User.AdminValidTimeoutMinutes)

	policy := cfg.EffectiveAdminJWTTimeoutPolicy()
	require.Equal(t, AdminJWTTimeoutPolicy{
		SuperAdminIdle:  30 * time.Minute,
		SuperAdminValid: 4 * time.Hour,
		AdminIdle:       time.Hour,
		AdminValid:      8 * time.Hour,
	}, policy)

	// TOML configuration loads integer minute values cleanly.
	tomlPath := filepath.Join(t.TempDir(), "admin_jwt_timeout.toml")
	require.NoError(t, os.WriteFile(tomlPath, []byte(`
[user]
super_admin_idle_timeout_minutes = 15
super_admin_valid_timeout_minutes = 120
admin_idle_timeout_minutes = 25
admin_valid_timeout_minutes = 360
`), 0o600))
	SetConfigFile(tomlPath)

	cfg, err = loadConfig()
	require.NoError(t, err)
	require.Equal(t, AdminJWTTimeoutPolicy{
		SuperAdminIdle:  15 * time.Minute,
		SuperAdminValid: 2 * time.Hour,
		AdminIdle:       25 * time.Minute,
		AdminValid:      6 * time.Hour,
	}, cfg.EffectiveAdminJWTTimeoutPolicy())

	// Environment variables override TOML configuration.
	t.Setenv("OPENCSG_USER_SERVER_SUPER_ADMIN_IDLE_TIMEOUT_MINUTES", "10")
	t.Setenv("OPENCSG_USER_SERVER_SUPER_ADMIN_VALID_TIMEOUT_MINUTES", "90")
	t.Setenv("OPENCSG_USER_SERVER_ADMIN_IDLE_TIMEOUT_MINUTES", "20")
	t.Setenv("OPENCSG_USER_SERVER_ADMIN_VALID_TIMEOUT_MINUTES", "300")

	cfg, err = loadConfig()
	require.NoError(t, err)
	require.Equal(t, AdminJWTTimeoutPolicy{
		SuperAdminIdle:  10 * time.Minute,
		SuperAdminValid: 90 * time.Minute,
		AdminIdle:       20 * time.Minute,
		AdminValid:      5 * time.Hour,
	}, cfg.EffectiveAdminJWTTimeoutPolicy())
}

func TestAdminJWTTimeoutPolicyNormalize(t *testing.T) {
	t.Run("nil config falls back to defaults", func(t *testing.T) {
		var cfg *Config
		require.Equal(t, AdminJWTTimeoutPolicy{
			SuperAdminIdle:  30 * time.Minute,
			SuperAdminValid: 4 * time.Hour,
			AdminIdle:       time.Hour,
			AdminValid:      8 * time.Hour,
		}, cfg.EffectiveAdminJWTTimeoutPolicy())
	})

	t.Run("non-positive durations fall back to defaults", func(t *testing.T) {
		policy := (AdminJWTTimeoutPolicy{
			SuperAdminIdle:  -5 * time.Minute,
			SuperAdminValid: 0,
			AdminIdle:       0,
			AdminValid:      -time.Hour,
		}).Normalize(24 * time.Hour)
		require.Equal(t, AdminJWTTimeoutPolicy{
			SuperAdminIdle:  30 * time.Minute,
			SuperAdminValid: 4 * time.Hour,
			AdminIdle:       time.Hour,
			AdminValid:      8 * time.Hour,
		}, policy)
	})

	t.Run("absolute timeouts capped by jwt valid duration and idle capped by absolute", func(t *testing.T) {
		policy := (AdminJWTTimeoutPolicy{
			SuperAdminIdle:  5 * time.Hour,
			SuperAdminValid: 4 * time.Hour,
			AdminIdle:       2 * time.Hour,
			AdminValid:      8 * time.Hour,
		}).Normalize(2 * time.Hour)
		require.Equal(t, AdminJWTTimeoutPolicy{
			SuperAdminIdle:  2 * time.Hour,
			SuperAdminValid: 2 * time.Hour,
			AdminIdle:       2 * time.Hour,
			AdminValid:      2 * time.Hour,
		}, policy)
	})

	t.Run("idle exceeds configured valid is clamped to valid", func(t *testing.T) {
		policy := (AdminJWTTimeoutPolicy{
			SuperAdminIdle:  3 * time.Hour,
			SuperAdminValid: 2 * time.Hour,
			AdminIdle:       5 * time.Hour,
			AdminValid:      4 * time.Hour,
		}).Normalize(24 * time.Hour)

		superValid, superIdle := policy.TimeoutsFor(true)
		require.Equal(t, 2*time.Hour, superValid)
		require.Equal(t, 2*time.Hour, superIdle)

		adminValid, adminIdle := policy.TimeoutsFor(false)
		require.Equal(t, 4*time.Hour, adminValid)
		require.Equal(t, 4*time.Hour, adminIdle)
	})
}
