package log

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRedactCredentialURLPath_MixedEncodingAndSafeRoutes(t *testing.T) {
	redactedCases := []struct {
		name      string
		path      string
		secrets   []string
		wantSub   string
		keepQuota bool
	}{
		{
			name:      "plain token quotas",
			path:      "/api/v1/token/secret-tok/quotas",
			secrets:   []string{"secret-tok"},
			keepQuota: true,
		},
		{
			name:      "mixed encoded token keyword with %2F in secret",
			path:      "/api/v1/t%6Fken/secret%2Fslash/quotas",
			secrets:   []string{"secret", "slash"},
			keepQuota: true,
		},
		{
			name:      "token keyword merged with %2F secret and trailing quotas",
			path:      "/api/v1/token%2Fsecret%2Fslash/quotas",
			secrets:   []string{"secret", "slash"},
			keepQuota: true,
		},
		{
			name:      "mixed encoded token keyword merged with %2F secret",
			path:      "/api/v1/t%6Fken%2Fsecret%2Fslash/quotas",
			secrets:   []string{"secret", "slash"},
			keepQuota: true,
		},
		{
			name:    "fully encoded relative path",
			path:    "%2Fapi%2Fv1%2Ftoken%2Fenc-secret%2Fquotas",
			secrets: []string{"enc-secret"},
		},
		{
			name:    "mixed encoded jwt keyword with %2F in secret",
			path:    "/api/v1/j%77t/jwt-secret%2Fslash/extra",
			secrets: []string{"jwt-secret", "slash", "extra"},
		},
		{
			name:    "jwt merged with %2F secret",
			path:    "/api/v1/jwt%2Fjwt-secret%2Fpart",
			secrets: []string{"jwt-secret", "part"},
		},
		{
			name:    "token followed by two segments with ambiguous %2F",
			path:    "/api/v1/token/secret%2Fslash/extra",
			secrets: []string{"secret", "slash", "extra"},
		},
		{
			name:      "decoded multi-segment token before quotas",
			path:      "/api/v1/token/secret/slash/quotas",
			secrets:   []string{"secret", "slash"},
			keepQuota: true,
		},
	}

	for _, tc := range redactedCases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := RedactCredentialURLPath(tc.path)
			require.True(t, changed, "expected redaction for %s", tc.path)
			require.Contains(t, got, redactedPathPlaceholder)
			for _, s := range tc.secrets {
				require.NotContains(t, got, s)
			}
			if tc.keepQuota {
				require.True(t, strings.HasSuffix(got, "/quotas"), "expected /quotas suffix in %s", got)
			}
		})
	}

	safeCases := []string{
		"/api/v1/internal/token/verify",
		"/api/v1/internal/t%6Fken/verify",
		"/api/v1/internal/token/quotas",
		"/api/v1/internal/jwt/verify",
		"/api/v1/jwt/token",
		"/api/v1/j%77t/t%6Fken",
		"/api/v1/token/git/my-token",
		"/api/v1/docs/a%2Fb",
		"/api/v1/models/qwen",
	}
	for _, p := range safeCases {
		t.Run("safe/"+p, func(t *testing.T) {
			got, changed := RedactCredentialURLPath(p)
			require.False(t, changed, "unexpected redaction for %s -> %s", p, got)
			require.Equal(t, p, got)
		})
	}
}

func TestRedactCredentialURLPath_LinearOnRepeatedTokenSegments(t *testing.T) {
	// Path with thousands of repeated "token" segments must run in O(N) time and
	// O(1) allocation count (independent of segment count).
	smallPath := "/" + strings.Repeat("token/", 20) + "secret-tail"
	largePath := "/" + strings.Repeat("token/", 2000) + "secret-tail"

	gotSmall, changedSmall := RedactCredentialURLPath(smallPath)
	require.True(t, changedSmall)
	require.NotContains(t, gotSmall, "secret-tail")

	gotLarge, changedLarge := RedactCredentialURLPath(largePath)
	require.True(t, changedLarge)
	require.NotContains(t, gotLarge, "secret-tail")

	// Allocation count per call should be constant O(1) regardless of N (no per-segment slice allocation).
	smallAllocs := testing.AllocsPerRun(50, func() {
		_, _ = RedactCredentialURLPath(smallPath)
	})
	largeAllocs := testing.AllocsPerRun(50, func() {
		_, _ = RedactCredentialURLPath(largePath)
	})
	require.LessOrEqual(t, largeAllocs, smallAllocs+5, "allocations must stay O(1) count (small=%.1f large=%.1f)", smallAllocs, largeAllocs)
}
