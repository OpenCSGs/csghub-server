package config

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestAccountClosureRetentionConfig verifies defaults, overrides, and invalid retention periods.
func TestAccountClosureRetentionConfig(t *testing.T) {
	previousFile := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previousFile) })
	const key = "OPENCSG_USER_SERVER_ACCOUNT_CLOSURE_RETENTION_DAYS"
	t.Setenv(key, "")
	require.NoError(t, os.Unsetenv(key))
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.EqualValues(t, 90, cfg.User.AccountClosureRetentionDays)

	path := filepath.Join(t.TempDir(), "retention.toml")
	require.NoError(t, os.WriteFile(path, []byte("[user]\naccount_closure_retention_days = 30\n"), 0o600))
	SetConfigFile(path)
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.EqualValues(t, 30, cfg.User.AccountClosureRetentionDays)

	t.Setenv(key, "7")
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.EqualValues(t, 7, cfg.User.AccountClosureRetentionDays)
	for _, invalid := range []string{"0", "-1"} {
		t.Setenv(key, invalid)
		_, err = loadConfig()
		require.Error(t, err)
	}
}

func TestInvitationCreditScheduleConfig(t *testing.T) {
	previousFile := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previousFile) })
	const key = "STARHUB_SERVER_CRON_JOB_RELEASE_INVITATION_CREDIT_CRON_EXPRESSION"
	t.Setenv(key, "")
	require.NoError(t, os.Unsetenv(key))
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.Equal(t, "0 0 * * *", cfg.CronJob.ReleaseInvitationCreditCronExpression)
	t.Setenv(key, "30 2 * * *")
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.Equal(t, "30 2 * * *", cfg.CronJob.ReleaseInvitationCreditCronExpression)
}

func TestInvitationAwardEligibilityWindowConfig(t *testing.T) {
	previousFile := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previousFile) })
	const key = "OPENCSG_USER_SERVER_INVITATION_AWARD_ELIGIBILITY_WINDOW"
	t.Setenv(key, "")
	require.NoError(t, os.Unsetenv(key))
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.Equal(t, 2280*time.Hour, cfg.User.InvitationAwardEligibilityWindow)
	t.Setenv(key, "168h")
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.Equal(t, 168*time.Hour, cfg.User.InvitationAwardEligibilityWindow)
}

// TestConfigRealNameVerification covers the default and explicit settings across editions.
func TestConfigRealNameVerification(t *testing.T) {
	previousFile := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previousFile) })
	for _, tc := range []struct {
		name, value string
		want        bool
	}{
		{name: "default", want: true},
		{name: "enabled", value: "true", want: true},
		{name: "disabled", value: "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const key = "OPENCSG_USER_SERVER_ENABLE_REAL_NAME_VERIFICATION"
			t.Setenv(key, tc.value)
			if tc.value == "" {
				require.NoError(t, os.Unsetenv(key))
			}
			cfg, err := loadConfig()
			require.NoError(t, err)
			require.Equal(t, tc.want, cfg.User.EnableRealNameVerification)
			require.Equal(t, Edition != "saas" || tc.want, cfg.RealNameVerificationEnabled())
		})
	}
}

// TestConfig_loadConfig isolates configuration sources and restores the caller's file selection.
func TestConfig_loadConfig(t *testing.T) {
	previousFile := configFile
	t.Cleanup(func() { SetConfigFile(previousFile) })
	// Isolate every configuration input asserted by these file, default, and environment scenarios.
	for _, key := range []string{
		"STARHUB_SERVER_FRONTEND_URL",
		"STARHUB_SERVER_INSTANCE_ID",
		"STARHUB_SERVER_SERVER_PORT",
		"STARHUB_SERVER_SSH_DOMAIN",
		"STARHUB_SERVER_SENSITIVE_CHECK_ENABLE_SSL",
		"STARHUB_SERVER_POSTHOG_ENABLED",
		"STARHUB_SERVER_POSTHOG_PROJECT_TOKEN",
		"STARHUB_SERVER_POSTHOG_API_HOST",
		"STARHUB_SERVER_POSTHOG_ENVIRONMENT",
		"STARHUB_SERVER_ORGANIZATION_ENABLE_UNIT",
		"OPENCSG_AIGATEWAY_HEALTH_CHECK_PROBE_WORKERS",
		"OPENCSG_AIGATEWAY_HEALTH_CHECK_PERSISTENCE_WORKERS",
		"STARHUB_SERVER_REBAC_OPENFGA_LIST_OBJECT_MAX_RESULT",
		"STARHUB_SERVER_REPOSITORY_ACCESS_LIST_CACHE_TTL",
		"STARHUB_SERVER_FEDERATION_ADAPTER_ENDPOINT",
		"STARHUB_SERVER_FEDERATION_ADAPTER_PORT",
		"OPENCSG_CREDENTIAL_MASTER_KEY_BASE64",
	} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}

	t.Run("frontend URL has no default", func(t *testing.T) {
		SetConfigFile("")

		cfg, err := loadConfig()
		require.NoError(t, err)
		require.Empty(t, cfg.Frontend.URL)
	})

	t.Run("config env", func(t *testing.T) {
		SetConfigFile("")
		t.Setenv("STARHUB_SERVER_INSTANCE_ID", "foo")
		t.Setenv("STARHUB_SERVER_SERVER_PORT", "6789")
		t.Setenv("STARHUB_SERVER_POSTHOG_ENABLED", "true")
		t.Setenv("STARHUB_SERVER_POSTHOG_PROJECT_TOKEN", "phc_test")
		t.Setenv("STARHUB_SERVER_POSTHOG_API_HOST", "https://example.posthog.test")
		t.Setenv("STARHUB_SERVER_POSTHOG_ENVIRONMENT", "staging")
		cfg, err := loadConfig()
		require.Nil(t, err)

		require.Equal(t, "foo", cfg.InstanceID)
		require.Equal(t, 6789, cfg.APIServer.Port)
		require.True(t, cfg.PostHog.Enabled)
		require.Equal(t, "phc_test", cfg.PostHog.ProjectToken)
		require.Equal(t, "https://example.posthog.test", cfg.PostHog.APIHost)
		require.Equal(t, "staging", cfg.PostHog.Environment)
		require.False(t, cfg.Organization.EnableUnit)
		require.Equal(t, 32, cfg.AIGateway.HealthCheckProbeWorkers)
		require.Equal(t, 4, cfg.AIGateway.HealthCheckPersistenceWorkers)
		require.Equal(t, 1000, cfg.Rebac.OpenFGAListObjectMaxResult)
		require.Equal(t, 60, cfg.Search.RepositoryAccessListCacheTTL)
	})

	t.Run("repository access cache TTL env", func(t *testing.T) {
		SetConfigFile("")
		t.Setenv("STARHUB_SERVER_REPOSITORY_ACCESS_LIST_CACHE_TTL", "90")
		cfg, err := loadConfig()
		require.NoError(t, err)
		require.Equal(t, 90, cfg.Search.RepositoryAccessListCacheTTL)
	})

	t.Run("config file", func(t *testing.T) {
		SetConfigFile("test.toml")
		cfg, err := loadConfig()
		require.Nil(t, err)

		require.Equal(t, "bar", cfg.InstanceID)
		require.Equal(t, 4321, cfg.APIServer.Port)
		require.Equal(t, "ssh://git@localhost:2222", cfg.APIServer.SSHDomain)
	})

	t.Run("rebac list objects limit env", func(t *testing.T) {
		SetConfigFile("")
		t.Setenv("STARHUB_SERVER_REBAC_OPENFGA_LIST_OBJECT_MAX_RESULT", "1200")
		cfg, err := loadConfig()
		require.NoError(t, err)
		require.Equal(t, 1200, cfg.Rebac.OpenFGAListObjectMaxResult)
	})

	t.Run("file and env", func(t *testing.T) {
		SetConfigFile("test.toml")
		t.Setenv("STARHUB_SERVER_INSTANCE_ID", "foobar")
		cfg, err := loadConfig()
		require.Nil(t, err)

		require.Equal(t, "foobar", cfg.InstanceID)
		require.Equal(t, 4321, cfg.APIServer.Port)
		require.Equal(t, "ssh://git@localhost:2222", cfg.APIServer.SSHDomain)
		require.Equal(t, true, cfg.SensitiveCheck.EnableSSL)
	})

	t.Run("federation adapter env", func(t *testing.T) {
		SetConfigFile("")
		t.Setenv("STARHUB_SERVER_FEDERATION_ADAPTER_ENDPOINT", "https://10.10.3.100")
		t.Setenv("STARHUB_SERVER_FEDERATION_ADAPTER_PORT", "9101")
		t.Setenv("OPENCSG_CREDENTIAL_MASTER_KEY_BASE64", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")

		cfg, err := loadConfig()
		require.Nil(t, err)

		require.Equal(t, "https://10.10.3.100", cfg.FederationAdapter.Host)
		require.Equal(t, 9101, cfg.FederationAdapter.Port)
		require.Equal(t, "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", cfg.Credential.MasterKeyBase64)
	})
}

// TestConfigRebacTOML verifies the documented key and nonpositive values survive loading.
func TestConfigRebacTOML(t *testing.T) {
	previous := configFile
	t.Cleanup(func() { SetConfigFile(previous) })
	for _, value := range []string{"1200", "0", "-1"} {
		t.Run(value, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rebac.toml")
			require.NoError(t, os.WriteFile(path, []byte("[rebac]\nopenfga_list_object_max_result = "+value+"\n"), 0600))
			SetConfigFile(path)
			cfg, err := loadConfig()
			require.NoError(t, err)
			require.Equal(t, value, fmt.Sprint(cfg.Rebac.OpenFGAListObjectMaxResult))
		})
	}
}

// TestConfigRepositoryAccessCacheTTLTOML verifies the documented search cache key is loaded.
func TestConfigRepositoryAccessCacheTTLTOML(t *testing.T) {
	previous := configFile
	t.Cleanup(func() { SetConfigFile(previous) })
	path := filepath.Join(t.TempDir(), "search.toml")
	require.NoError(t, os.WriteFile(path, []byte("[search]\nrepository_access_list_cache_ttl = 75\n"), 0600))
	SetConfigFile(path)
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.Equal(t, 75, cfg.Search.RepositoryAccessListCacheTTL)
}

func TestConfigCasdoorInvitationQuota(t *testing.T) {
	previous := configFile
	t.Cleanup(func() { SetConfigFile(previous) })
	const key = "STARHUB_SERVER_CASDOOR_INVITATION_QUOTA"
	t.Setenv(key, "")
	require.NoError(t, os.Unsetenv(key))
	SetConfigFile("")
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.Equal(t, 50, cfg.Casdoor.InvitationQuota)

	path := filepath.Join(t.TempDir(), "casdoor.toml")
	require.NoError(t, os.WriteFile(path, []byte("[casdoor]\ninvitation_quota = 75\n"), 0600))
	SetConfigFile(path)
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.Equal(t, 75, cfg.Casdoor.InvitationQuota)

	t.Setenv(key, "100")
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.Equal(t, 100, cfg.Casdoor.InvitationQuota)
}

// TestConfigCORSAllowedOrigins verifies the CORS whitelist default, env and toml parsing.
func TestConfigCORSAllowedOrigins(t *testing.T) {
	t.Run("env list", func(t *testing.T) {
		SetConfigFile("")
		t.Setenv("STARHUB_SERVER_CORS_ALLOWED_ORIGINS", "https://hub.opencsg.com,https://*.opencsg.com")
		cfg, err := loadConfig()
		require.NoError(t, err)
		require.Equal(t, []string{"https://hub.opencsg.com", "https://*.opencsg.com"}, cfg.CORS.AllowedOrigins)
	})

	t.Run("toml list", func(t *testing.T) {
		previous := configFile
		t.Cleanup(func() { SetConfigFile(previous) })
		path := filepath.Join(t.TempDir(), "cors.toml")
		require.NoError(t, os.WriteFile(path, []byte("[cors]\nallowed_origins = [\"https://example.com\"]\n"), 0600))
		SetConfigFile(path)
		cfg, err := loadConfig()
		require.NoError(t, err)
		require.Equal(t, []string{"https://example.com"}, cfg.CORS.AllowedOrigins)
	})

	t.Run("default list is empty and falls back to derivation", func(t *testing.T) {
		SetConfigFile("")
		previous, wasSet := os.LookupEnv("STARHUB_SERVER_CORS_ALLOWED_ORIGINS")
		require.NoError(t, os.Unsetenv("STARHUB_SERVER_CORS_ALLOWED_ORIGINS"))
		t.Cleanup(func() {
			if wasSet {
				_ = os.Setenv("STARHUB_SERVER_CORS_ALLOWED_ORIGINS", previous)
			}
		})
		cfg, err := loadConfig()
		require.NoError(t, err)
		require.Empty(t, cfg.CORS.AllowedOrigins)
	})
}

func TestRouterGenerationDefaultsAndOverrides(t *testing.T) {
	SetConfigFile("")
	for _, key := range []string{"OPENCSG_AIGATEWAY_ROUTER_GENERATION_ENABLED", "OPENCSG_AIGATEWAY_ROUTER_CACHE_ENVIRONMENT", "OPENCSG_AIGATEWAY_ROUTER_CACHE_NAMESPACE"} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.True(t, cfg.AIGateway.SemanticRouter.GenerationEnabled)
	require.Equal(t, "default", cfg.AIGateway.SemanticRouter.CacheEnvironment)
	require.Equal(t, "csghub", cfg.AIGateway.SemanticRouter.CacheNamespace)
	t.Setenv("OPENCSG_AIGATEWAY_ROUTER_GENERATION_ENABLED", "false")
	t.Setenv("OPENCSG_AIGATEWAY_ROUTER_CACHE_ENVIRONMENT", "stg")
	t.Setenv("OPENCSG_AIGATEWAY_ROUTER_CACHE_NAMESPACE", "isolated")
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.False(t, cfg.AIGateway.SemanticRouter.GenerationEnabled)
	require.Equal(t, "stg", cfg.AIGateway.SemanticRouter.CacheEnvironment)
	require.Equal(t, "isolated", cfg.AIGateway.SemanticRouter.CacheNamespace)
}

// TestPersonalAccessTokenLimitConfiguration verifies the default cap and environment override.
func TestPersonalAccessTokenLimitConfiguration(t *testing.T) {
	previous := configFile
	t.Cleanup(func() { SetConfigFile(previous) })
	SetConfigFile("")
	const key = "OPENCSG_USER_SERVER_PERSONAL_ACCESS_TOKEN_LIMIT"
	t.Setenv(key, "")
	require.NoError(t, os.Unsetenv(key))
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.EqualValues(t, 10, cfg.User.PersonalAccessTokenLimit)

	t.Setenv(key, "4")
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.EqualValues(t, 4, cfg.User.PersonalAccessTokenLimit)
}

// TestAPIKeyLimitConfiguration verifies defaults, environment overrides, and zero/negative handling.
func TestAPIKeyLimitConfiguration(t *testing.T) {
	previous := configFile
	t.Cleanup(func() { SetConfigFile(previous) })
	SetConfigFile("")
	for _, key := range []string{"OPENCSG_USER_SERVER_PERSONAL_API_KEY_LIMIT", "OPENCSG_USER_SERVER_ORGANIZATION_API_KEY_LIMIT"} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.EqualValues(t, 3, cfg.User.PersonalAPIKeyLimit)
	require.EqualValues(t, 10, cfg.User.OrganizationAPIKeyLimit)
	t.Setenv("OPENCSG_USER_SERVER_PERSONAL_API_KEY_LIMIT", "0")
	t.Setenv("OPENCSG_USER_SERVER_ORGANIZATION_API_KEY_LIMIT", "25")
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.Zero(t, cfg.User.PersonalAPIKeyLimit)
	require.EqualValues(t, 25, cfg.User.OrganizationAPIKeyLimit)
	t.Setenv("OPENCSG_USER_SERVER_PERSONAL_API_KEY_LIMIT", "-1")
	_, err = loadConfig()
	require.Error(t, err)
}

// TestConfig_loadConfig_UserRateLimit pins the two config-driven off
// switches of the gateway-global per-user rate limit through the REAL
// loader pipeline (defaults.SetDefaults -> TOML -> envconfig):
//   - the dedicated enabled field (enabled = false), and
//   - explicit per-dimension 0 values (0 = unlimited; both 0 = off).
//
// The reviewer's concern was that envconfig's DefaultOverwrite could reset
// an explicitly configured 0 back to the 20 / 2,400,000 defaults. It does
// not: the defaults come from the `default` struct tags applied by
// defaults.SetDefaults BEFORE the TOML decode, and the TOML decoder assigns
// explicit zero values over them.
func TestConfig_loadConfig_UserRateLimit(t *testing.T) {
	writeConfig := func(t *testing.T, body string) {
		t.Helper()
		dir := t.TempDir()
		path := filepath.Join(dir, "config.toml")
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		SetConfigFile(path)
	}

	cases := []struct {
		name        string
		toml        string
		wantEnabled bool
		wantRPM     int64
		wantTPM     int64
	}{
		{
			name:        "section absent -> defaults, global limit enabled",
			toml:        "",
			wantEnabled: true,
			wantRPM:     20,
			wantTPM:     2400000,
		},
		{
			name:        "explicit zeros are preserved and disable both dimensions",
			toml:        "[aigateway.user_rate_limit]\nmax_rpm = 0\nmax_tpm = 0\n",
			wantEnabled: true, // the enabled flag itself stays default-true...
			wantRPM:     0,    // ...but explicit zeros are NOT clobbered by the defaults
			wantTPM:     0,
		},
		{
			name:        "explicit values survive the loader",
			toml:        "[aigateway.user_rate_limit]\nmax_rpm = 7\nmax_tpm = 123\n",
			wantEnabled: true,
			wantRPM:     7,
			wantTPM:     123,
		},
		{
			name:        "enabled = false survives the loader",
			toml:        "[aigateway.user_rate_limit]\nenabled = false\nmax_rpm = 5\nmax_tpm = 1000\n",
			wantEnabled: false,
			wantRPM:     5,
			wantTPM:     1000,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeConfig(t, tc.toml)
			t.Cleanup(func() { SetConfigFile("") })
			for _, key := range []string{
				"OPENCSG_AIGATEWAY_USER_RATE_LIMIT_ENABLED",
				"OPENCSG_AIGATEWAY_USER_RATE_LIMIT_MAX_RPM",
				"OPENCSG_AIGATEWAY_USER_RATE_LIMIT_MAX_TPM",
			} {
				t.Setenv(key, "")
				require.NoError(t, os.Unsetenv(key))
			}

			cfg, err := loadConfig()
			require.NoError(t, err)
			require.Equal(t, tc.wantEnabled, cfg.AIGateway.UserRateLimit.Enabled)
			require.Equal(t, tc.wantRPM, cfg.AIGateway.UserRateLimit.MaxRPM)
			require.Equal(t, tc.wantTPM, cfg.AIGateway.UserRateLimit.MaxTPM)
		})
	}
}

func TestModelRequestTimeoutConfig(t *testing.T) {
	previousFile := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previousFile) })
	for _, tc := range []struct {
		name, value string
		want        int64
	}{
		{"default", "", 3600}, {"override", "1800", 1800},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const key = "STARHUB_SERVER_MODEL_REQUEST_TIMEOUT_SECONDS"
			t.Setenv(key, tc.value)
			if tc.value == "" {
				require.NoError(t, os.Unsetenv(key))
			}
			cfg, err := loadConfig()
			require.NoError(t, err)
			require.Equal(t, tc.want, cfg.Model.RequestTimeoutSeconds)
		})
	}
}

func TestSpaceRequestTimeoutConfig(t *testing.T) {
	previousFile := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previousFile) })
	for _, tc := range []struct {
		name, model, space   string
		wantModel, wantSpace int64
	}{
		{"defaults", "", "", 3600, 3600},
		{"independent overrides", "1800", "7200", 1800, 7200},
		{"space only", "", "1800", 3600, 1800},
		{"model only", "7200", "", 7200, 3600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for key, value := range map[string]string{
				"STARHUB_SERVER_MODEL_REQUEST_TIMEOUT_SECONDS": tc.model,
				"STARHUB_SERVER_SPACE_REQUEST_TIMEOUT_SECONDS": tc.space,
			} {
				t.Setenv(key, value)
				if value == "" {
					require.NoError(t, os.Unsetenv(key))
				}
			}
			cfg, err := loadConfig()
			require.NoError(t, err)
			require.Equal(t, tc.wantModel, cfg.Model.RequestTimeoutSeconds)
			require.Equal(t, tc.wantSpace, cfg.Space.RequestTimeoutSeconds)
		})
	}
}

// TestConfigDefaultsIgnoreInheritedEnvironment reruns the actual default assertions under non-default caller configuration.
func TestConfigDefaultsIgnoreInheritedEnvironment(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestConfig_loadConfig$", "-test.count=2", "-test.v", "-test.timeout=20s")
	cmd.Env = append(os.Environ(),
		"STARHUB_SERVER_FRONTEND_URL=https://caller.example.test",
		"STARHUB_SERVER_INSTANCE_ID=caller-instance",
		"STARHUB_SERVER_SERVER_PORT=9001",
		"STARHUB_SERVER_SSH_DOMAIN=ssh://caller.example.test:2223",
		"STARHUB_SERVER_SENSITIVE_CHECK_ENABLE_SSL=false",
		"STARHUB_SERVER_POSTHOG_ENABLED=false",
		"STARHUB_SERVER_POSTHOG_PROJECT_TOKEN=caller-test-project",
		"STARHUB_SERVER_POSTHOG_API_HOST=https://caller.posthog.test",
		"STARHUB_SERVER_POSTHOG_ENVIRONMENT=caller",
		"STARHUB_SERVER_FEDERATION_ADAPTER_ENDPOINT=https://caller.fedap.test",
		"STARHUB_SERVER_FEDERATION_ADAPTER_PORT=9999",
		"OPENCSG_CREDENTIAL_MASTER_KEY_BASE64=MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=",
		"STARHUB_SERVER_ORGANIZATION_ENABLE_UNIT=true",
		"OPENCSG_AIGATEWAY_HEALTH_CHECK_PROBE_WORKERS=7",
		"OPENCSG_AIGATEWAY_HEALTH_CHECK_PERSISTENCE_WORKERS=2",
		"STARHUB_SERVER_REBAC_OPENFGA_LIST_OBJECT_MAX_RESULT=37",
		"STARHUB_SERVER_REPOSITORY_ACCESS_LIST_CACHE_TTL=17",
	)
	output, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "%s", output)
	require.Contains(t, string(output), "--- PASS: TestConfig_loadConfig/config_env")
}

// TestJWTValidityConfiguration verifies the login JWT 24-hour default and explicit overrides.
func TestJWTValidityConfiguration(t *testing.T) {
	previousFile := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previousFile) })
	const key = "STARHUB_JWT_VALIDATE_HOUR"
	t.Setenv(key, "")
	require.NoError(t, os.Unsetenv(key))
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.Equal(t, 24, cfg.JWT.ValidHour)
	t.Setenv(key, "12")
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.Equal(t, 12, cfg.JWT.ValidHour)
}
