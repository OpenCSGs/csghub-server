package config

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAgentichubServerEnvironmentAlias(t *testing.T) {
	const current = "OPENCSG_AGENTICHUB_SERVER_URL"
	const legacy = "OPENCSG_AGENT_CONTROL_PLANE_URL"
	t.Setenv(legacy, "https://legacy.example")
	t.Setenv(current, "")
	if err := os.Unsetenv(current); err != nil {
		t.Fatal(err)
	}
	lookup := agentichubServerLookuper{}
	if value, ok := lookup.Lookup(current); !ok || value != "https://legacy.example" {
		t.Fatalf("expected legacy fallback, got %q (%v)", value, ok)
	}
	t.Setenv(current, "https://agentichub.example")
	if value, ok := lookup.Lookup(current); !ok || value != "https://agentichub.example" {
		t.Fatalf("expected canonical setting, got %q (%v)", value, ok)
	}
}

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

// TestConfigAllowPrivateModerationEndpoints verifies the permissive default and
// the explicit opt-out for custom moderation connections.
func TestConfigAllowPrivateModerationEndpoints(t *testing.T) {
	previousFile := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previousFile) })
	for _, tc := range []struct {
		name, value string
		want        bool
	}{
		{name: "default", want: true},
		{name: "enabled", value: "true", want: true},
		{name: "disabled", value: "false", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const key = "STARHUB_SERVER_SENSITIVE_CHECK_ALLOW_PRIVATE_ENDPOINTS"
			t.Setenv(key, tc.value)
			if tc.value == "" {
				require.NoError(t, os.Unsetenv(key))
			}
			cfg, err := loadConfig()
			require.NoError(t, err)
			require.Equal(t, tc.want, cfg.SensitiveCheck.AllowPrivateEndpoints)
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
		"OPENCSG_CREDENTIAL_MASTER_KEY_ID",
		"OPENCSG_CREDENTIAL_MASTER_KEY_BASE64",
		"OPENCSG_CREDENTIAL_PREVIOUS_MASTER_KEYS",
		"OPENCSG_CREDENTIAL_HASH_KEY_BASE64",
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

func TestRouterCacheScopeDefaultsAndOverrides(t *testing.T) {
	SetConfigFile("")
	for _, key := range []string{"OPENCSG_AIGATEWAY_ROUTER_CACHE_ENVIRONMENT", "OPENCSG_AIGATEWAY_ROUTER_CACHE_NAMESPACE"} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.Equal(t, "default", cfg.AIGateway.SemanticRouter.CacheEnvironment)
	require.Equal(t, "csghub", cfg.AIGateway.SemanticRouter.CacheNamespace)
	t.Setenv("OPENCSG_AIGATEWAY_ROUTER_CACHE_ENVIRONMENT", "stg")
	t.Setenv("OPENCSG_AIGATEWAY_ROUTER_CACHE_NAMESPACE", "isolated")
	cfg, err = loadConfig()
	require.NoError(t, err)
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
		"OPENCSG_CREDENTIAL_MASTER_KEY_ID=caller-v9",
		"OPENCSG_CREDENTIAL_MASTER_KEY_BASE64=MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=",
		"OPENCSG_CREDENTIAL_PREVIOUS_MASTER_KEYS=v1:MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=",
		"OPENCSG_CREDENTIAL_HASH_KEY_BASE64=MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=",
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

func testMasterKeyBase64(fill byte) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(fill), MinCredentialMasterKeyBytes)))
}

func TestCredentialConfigMasterKeyRingValidation(t *testing.T) {
	const leakedDefaultBase64 = "b3BlbmNzZy1jcmVkZW50aWFsLWRldi1rZXktMDAwMDE="
	validV2 := testMasterKeyBase64('2')
	validV0 := testMasterKeyBase64('0')
	shortKey := base64.StdEncoding.EncodeToString([]byte("too-short-secret-key"))

	t.Run("missing active key is rejected", func(t *testing.T) {
		_, err := (CredentialConfig{}).MasterKeyRing()
		require.ErrorIs(t, err, ErrCredentialMasterKeyRequired)
	})

	t.Run("leaked public default key is rejected as active key without echoing secret", func(t *testing.T) {
		_, err := (CredentialConfig{
			MasterKeyID:     "v1",
			MasterKeyBase64: leakedDefaultBase64,
		}).MasterKeyRing()
		require.ErrorIs(t, err, ErrCredentialMasterKeyInsecure)
		require.NotContains(t, err.Error(), leakedDefaultBase64)
		require.NotContains(t, err.Error(), "opencsg-credential-dev-key-00001")
	})

	t.Run("invalid base64 active key is rejected without echoing secret", func(t *testing.T) {
		badSecret := "super-secret-not-base64!!!"
		_, err := (CredentialConfig{
			MasterKeyID:     "v2",
			MasterKeyBase64: badSecret,
		}).MasterKeyRing()
		require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
		require.NotContains(t, err.Error(), badSecret)
	})

	t.Run("short active key is rejected", func(t *testing.T) {
		_, err := (CredentialConfig{
			MasterKeyID:     "v2",
			MasterKeyBase64: shortKey,
		}).MasterKeyRing()
		require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
		require.NotContains(t, err.Error(), shortKey)
	})

	t.Run("invalid key id is rejected without echoing input", func(t *testing.T) {
		for _, badID := range []string{"v2:bad", "v2,bad", "v2 bad", strings.Repeat("a", 65), validV2} {
			_, err := (CredentialConfig{
				MasterKeyID:     badID,
				MasterKeyBase64: validV2,
			}).MasterKeyRing()
			require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid, "id=%q", badID)
			require.NotContains(t, err.Error(), badID)
		}
	})

	t.Run("reversed previous key pair never echoes secret material", func(t *testing.T) {
		alnumSecret := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("A", 33))) // 44 pure alphanumeric chars, no '='
		for _, secretKey := range []string{validV2, alnumSecret} {
			_, err := (CredentialConfig{
				MasterKeyID:        "v2",
				MasterKeyBase64:    validV0,
				PreviousMasterKeys: map[string]string{secretKey: "v1"},
			}).MasterKeyRing()
			require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
			require.NotContains(t, err.Error(), secretKey)
		}
	})

	t.Run("valid active key defaults key id to v1", func(t *testing.T) {
		ring, err := (CredentialConfig{
			MasterKeyBase64: validV2,
		}).MasterKeyRing()
		require.NoError(t, err)
		require.Equal(t, DefaultCredentialMasterKeyID, ring.ActiveKeyID)
		require.Equal(t, []string{DefaultCredentialMasterKeyID}, ring.OrderedIDs)
		require.Len(t, ring.ActiveKey, MinCredentialMasterKeyBytes)
		require.Equal(t, ring.ActiveKey, ring.Keys[DefaultCredentialMasterKeyID])

		ring.Zero()
		require.Equal(t, make([]byte, MinCredentialMasterKeyBytes), ring.ActiveKey)
		require.Equal(t, make([]byte, MinCredentialMasterKeyBytes), ring.Keys[DefaultCredentialMasterKeyID])
	})

	t.Run("leaked default key is allowed in previous keys for rotation", func(t *testing.T) {
		ring, err := (CredentialConfig{
			MasterKeyID:     "v2",
			MasterKeyBase64: validV2,
			PreviousMasterKeys: map[string]string{
				"v1": leakedDefaultBase64,
				"v0": validV0,
			},
		}).MasterKeyRing()
		require.NoError(t, err)
		require.Equal(t, "v2", ring.ActiveKeyID)
		require.Equal(t, []string{"v2", "v0", "v1"}, ring.OrderedIDs)
		require.Equal(t, []byte("opencsg-credential-dev-key-00001"), ring.Keys["v1"])
		require.Equal(t, []byte(strings.Repeat("0", MinCredentialMasterKeyBytes)), ring.Keys["v0"])
		require.Equal(t, []byte(strings.Repeat("2", MinCredentialMasterKeyBytes)), ring.Keys["v2"])
	})

	t.Run("conflicting previous key id is rejected", func(t *testing.T) {
		_, err := (CredentialConfig{
			MasterKeyID:        "v2",
			MasterKeyBase64:    validV2,
			PreviousMasterKeys: map[string]string{"v2": validV0},
		}).MasterKeyRing()
		require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
	})

	t.Run("previous key matching active key bytes is rejected", func(t *testing.T) {
		_, err := (CredentialConfig{
			MasterKeyID:        "v2",
			MasterKeyBase64:    validV2,
			PreviousMasterKeys: map[string]string{"v1": validV2},
		}).MasterKeyRing()
		require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
	})

	t.Run("duplicate trimmed previous key ids are rejected", func(t *testing.T) {
		_, err := (CredentialConfig{
			MasterKeyID:     "v2",
			MasterKeyBase64: validV2,
			PreviousMasterKeys: map[string]string{
				"v1":   leakedDefaultBase64,
				" v1 ": validV0,
			},
		}).MasterKeyRing()
		require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
	})

	t.Run("valid base64 prefix with trailing illegal character is rejected for master, previous, and hash keys", func(t *testing.T) {
		partialSecret := validV2[:20] + "!"
		partialDecoded, decErr := base64.StdEncoding.DecodeString(partialSecret)
		require.Error(t, decErr)
		require.NotEmpty(t, partialDecoded, "fixture must exercise DecodeString partial-output path")
		clear(partialDecoded)

		_, err := (CredentialConfig{
			MasterKeyID:     "v2",
			MasterKeyBase64: partialSecret,
		}).MasterKeyRing()
		require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
		require.NotContains(t, err.Error(), partialSecret)

		_, err = (CredentialConfig{
			MasterKeyID:        "v2",
			MasterKeyBase64:    validV2,
			PreviousMasterKeys: map[string]string{"v1": partialSecret},
		}).MasterKeyRing()
		require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
		require.NotContains(t, err.Error(), partialSecret)

		_, err = (CredentialConfig{
			HashKeyBase64: partialSecret,
		}).HashKey()
		require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
		require.NotContains(t, err.Error(), partialSecret)
	})

	t.Run("empty or short previous key is rejected", func(t *testing.T) {
		for _, prevVal := range []string{"", "   ", shortKey, "not-base64"} {
			_, err := (CredentialConfig{
				MasterKeyID:        "v2",
				MasterKeyBase64:    validV2,
				PreviousMasterKeys: map[string]string{"v1": prevVal},
			}).MasterKeyRing()
			require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
		}
	})
}

func TestConfigLoadCredentialKeyRing(t *testing.T) {
	previousFile := configFile
	t.Cleanup(func() { SetConfigFile(previousFile) })

	clearEnv := func(t *testing.T) {
		t.Helper()
		for _, env := range []string{
			"OPENCSG_CREDENTIAL_MASTER_KEY_ID",
			"OPENCSG_CREDENTIAL_MASTER_KEY_BASE64",
			"OPENCSG_CREDENTIAL_PREVIOUS_MASTER_KEYS",
		} {
			t.Setenv(env, "")
			require.NoError(t, os.Unsetenv(env))
		}
	}

	const leakedDefaultBase64 = "b3BlbmNzZy1jcmVkZW50aWFsLWRldi1rZXktMDAwMDE="
	validV2 := testMasterKeyBase64('2')
	validV3 := testMasterKeyBase64('3')

	t.Run("default config has no hardcoded master key", func(t *testing.T) {
		clearEnv(t)
		SetConfigFile("")

		cfg, err := loadConfig()
		require.NoError(t, err)
		require.Equal(t, DefaultCredentialMasterKeyID, cfg.Credential.MasterKeyID)
		require.Empty(t, cfg.Credential.MasterKeyBase64)
		require.Empty(t, cfg.Credential.PreviousMasterKeys)

		_, err = cfg.Credential.MasterKeyRing()
		require.ErrorIs(t, err, ErrCredentialMasterKeyRequired)
	})

	t.Run("toml subtable loads keyring", func(t *testing.T) {
		clearEnv(t)
		path := filepath.Join(t.TempDir(), "cred-subtable.toml")
		body := "[credential]\n" +
			"master_key_id = \"v2\"\n" +
			"master_key_base64 = \"" + validV2 + "\"\n\n" +
			"[credential.previous_master_keys]\n" +
			"v1 = \"" + leakedDefaultBase64 + "\"\n"
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		SetConfigFile(path)

		cfg, err := loadConfig()
		require.NoError(t, err)
		ring, err := cfg.Credential.MasterKeyRing()
		require.NoError(t, err)
		require.Equal(t, "v2", ring.ActiveKeyID)
		require.Equal(t, []string{"v2", "v1"}, ring.OrderedIDs)
		require.Equal(t, []byte("opencsg-credential-dev-key-00001"), ring.Keys["v1"])
	})

	t.Run("toml inline table loads keyring", func(t *testing.T) {
		clearEnv(t)
		path := filepath.Join(t.TempDir(), "cred-inline.toml")
		body := "[credential]\n" +
			"master_key_id = \"v2\"\n" +
			"master_key_base64 = \"" + validV2 + "\"\n" +
			"previous_master_keys = { v1 = \"" + leakedDefaultBase64 + "\" }\n"
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		SetConfigFile(path)

		cfg, err := loadConfig()
		require.NoError(t, err)
		ring, err := cfg.Credential.MasterKeyRing()
		require.NoError(t, err)
		require.Equal(t, "v2", ring.ActiveKeyID)
		require.Equal(t, []string{"v2", "v1"}, ring.OrderedIDs)
	})

	t.Run("env vars load and override toml keyring", func(t *testing.T) {
		clearEnv(t)
		path := filepath.Join(t.TempDir(), "cred-override.toml")
		body := "[credential]\n" +
			"master_key_id = \"v2\"\n" +
			"master_key_base64 = \"" + validV2 + "\"\n" +
			"previous_master_keys = { v1 = \"" + leakedDefaultBase64 + "\" }\n"
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		SetConfigFile(path)

		t.Setenv("OPENCSG_CREDENTIAL_MASTER_KEY_ID", "v3")
		t.Setenv("OPENCSG_CREDENTIAL_MASTER_KEY_BASE64", validV3)
		t.Setenv("OPENCSG_CREDENTIAL_PREVIOUS_MASTER_KEYS", "v2:"+validV2+",v1:"+leakedDefaultBase64)

		cfg, err := loadConfig()
		require.NoError(t, err)
		ring, err := cfg.Credential.MasterKeyRing()
		require.NoError(t, err)
		require.Equal(t, "v3", ring.ActiveKeyID)
		require.Equal(t, []string{"v3", "v1", "v2"}, ring.OrderedIDs)
	})

	t.Run("empty env var overrides and clears toml previous_master_keys", func(t *testing.T) {
		clearEnv(t)
		path := filepath.Join(t.TempDir(), "cred-empty-env.toml")
		body := "[credential]\n" +
			"master_key_id = \"v2\"\n" +
			"master_key_base64 = \"" + validV2 + "\"\n" +
			"previous_master_keys = { v1 = \"" + leakedDefaultBase64 + "\" }\n"
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		SetConfigFile(path)

		// Explicit empty env takes priority over TOML so operators can retire previous keys via env.
		t.Setenv("OPENCSG_CREDENTIAL_PREVIOUS_MASTER_KEYS", "")

		cfg, err := loadConfig()
		require.NoError(t, err)
		require.Nil(t, cfg.Credential.PreviousMasterKeys)
		ring, err := cfg.Credential.MasterKeyRing()
		require.NoError(t, err)
		require.Equal(t, []string{"v2"}, ring.OrderedIDs)
	})

	t.Run("malformed previous master keys env never echoes secret material", func(t *testing.T) {
		secretSentinel := "SUPER_SECRET_BASE64_SENTINEL_VALUE"
		malformedValues := []string{
			"v1=" + secretSentinel,
			secretSentinel,
			"v1:" + secretSentinel + ",",
			"v1:" + secretSentinel + ":extra",
			"v1:" + secretSentinel + ",v1:" + validV2,
		}
		for _, badVal := range malformedValues {
			clearEnv(t)
			SetConfigFile("")
			t.Setenv("OPENCSG_CREDENTIAL_PREVIOUS_MASTER_KEYS", badVal)
			_, err := loadConfig()
			require.Error(t, err)
			require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
			require.NotContains(t, err.Error(), secretSentinel)
			require.NotContains(t, err.Error(), validV2)
		}
	})

	t.Run("malformed toml config redacts secret material across duplicate key, reversed key, and syntax errors", func(t *testing.T) {
		secretSentinel := "SUPER_SECRET_TOML_KEY_MATERIAL_987654321"
		cases := []struct {
			name         string
			body         string
			expectedLine string
		}{
			{
				name: "duplicate key with secret as key name",
				body: "[credential.previous_master_keys]\n" +
					"\"" + secretSentinel + "\" = \"v1\"\n" +
					"\"" + secretSentinel + "\" = \"v0\"\n",
				expectedLine: "line 3",
			},
			{
				name: "reversed unquoted base64 key in previous_master_keys",
				body: "[credential.previous_master_keys]\n" +
					secretSentinel + "== = \"v1\"\n",
				expectedLine: "line 2",
			},
			{
				name: "syntax error on line containing secret value",
				body: "[credential]\n" +
					"master_key_base64 = \"" + secretSentinel + "\n",
				expectedLine: "line 3",
			},
			{
				name: "type mismatch containing secret value",
				body: "[credential]\n" +
					"previous_master_keys = \"v1:" + secretSentinel + "\"\n",
				expectedLine: "line 2",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				clearEnv(t)
				path := filepath.Join(t.TempDir(), "bad.toml")
				require.NoError(t, os.WriteFile(path, []byte(tc.body), 0o600))
				SetConfigFile(path)

				_, err := loadConfig()
				require.Error(t, err)
				require.ErrorIs(t, err, ErrConfigTOMLDecode)
				require.Contains(t, err.Error(), tc.expectedLine)
				require.NotContains(t, err.Error(), secretSentinel)
			})
		}

		t.Run("quoted reversed key in toml is rejected by MasterKeyRing without echoing secret", func(t *testing.T) {
			clearEnv(t)
			path := filepath.Join(t.TempDir(), "reversed.toml")
			body := "[credential]\n" +
				"master_key_id = \"v2\"\n" +
				"master_key_base64 = \"" + validV2 + "\"\n\n" +
				"[credential.previous_master_keys]\n" +
				"\"" + secretSentinel + "==\" = \"v1\"\n"
			require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			SetConfigFile(path)

			cfg, err := loadConfig()
			require.NoError(t, err)
			_, err = cfg.Credential.MasterKeyRing()
			require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
			require.NotContains(t, err.Error(), secretSentinel)
		})
	})

	t.Run("hash key loads from toml and env independently of master key", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("OPENCSG_CREDENTIAL_HASH_KEY_BASE64", "")
		require.NoError(t, os.Unsetenv("OPENCSG_CREDENTIAL_HASH_KEY_BASE64"))

		path := filepath.Join(t.TempDir(), "cred-hash-key.toml")
		body := "[credential]\n" +
			"master_key_id = \"v2\"\n" +
			"master_key_base64 = \"" + validV2 + "\"\n" +
			"hash_key_base64 = \"" + leakedDefaultBase64 + "\"\n"
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		SetConfigFile(path)

		cfg, err := loadConfig()
		require.NoError(t, err)
		hk, err := cfg.Credential.HashKey()
		require.NoError(t, err)
		require.Equal(t, []byte("opencsg-credential-dev-key-00001"), hk)

		t.Setenv("OPENCSG_CREDENTIAL_HASH_KEY_BASE64", validV3)
		cfg, err = loadConfig()
		require.NoError(t, err)
		hk, err = cfg.Credential.HashKey()
		require.NoError(t, err)
		require.Equal(t, []byte(strings.Repeat("3", MinCredentialMasterKeyBytes)), hk)

		_, err = (CredentialConfig{}).HashKey()
		require.ErrorIs(t, err, ErrCredentialMasterKeyRequired)
		_, err = (CredentialConfig{HashKeyBase64: "not-base64"}).HashKey()
		require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
		_, err = (CredentialConfig{HashKeyBase64: base64.StdEncoding.EncodeToString([]byte("short"))}).HashKey()
		require.ErrorIs(t, err, ErrCredentialMasterKeyInvalid)
	})
}

// TestUserGrpcInsecureConfiguration verifies CredentialProvider gRPC defaults to
// insecure=true for local/pre-mTLS compatibility and honors explicit false for mTLS.
func TestUserGrpcInsecureConfiguration(t *testing.T) {
	previousFile := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previousFile) })
	const key = "OPENCSG_USER_SERVER_GRPC_INSECURE"
	t.Setenv(key, "")
	require.NoError(t, os.Unsetenv(key))
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.True(t, cfg.User.GrpcInsecure)
	t.Setenv(key, "false")
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.False(t, cfg.User.GrpcInsecure)
}

func TestRemovedServiceSettingsIgnored(t *testing.T) {
	previous := configFile
	SetConfigFile("")
	t.Cleanup(func() { SetConfigFile(previous) })
	before, err := loadConfig()
	require.NoError(t, err)
	for _, key := range []string{
		"OPENCSG_USER_SERVER_EMAIL_VERIFICATION_TRUSTED_PROXIES",
		"OPENCSG_SECURITY_SCAN_SANDBOX_CATALOG_PATH",
		"STARHUB_SERVER_SYSTEM_IDENTITY_TRUSTED_PEERS",
		"STARHUB_SERVER_ACCESS_TOKEN_MAX_TTL_DAYS",
	} {
		t.Setenv(key, "obsolete-value")
	}
	after, err := loadConfig()
	require.NoError(t, err)
	require.True(t, reflect.DeepEqual(before, after), "obsolete environment settings changed configuration")
}
