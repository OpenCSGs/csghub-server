package testutil

import (
	"os"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestSQLFixtureMatcherParityWithRegexp(t *testing.T) {
	require.Equal(t, "SELECT 1", normalizeSQLWhitespace("SELECT 1"))
	require.Equal(t, "SELECT a, b FROM t", normalizeSQLWhitespace("  SELECT\ta,\n  b\r\nFROM   t  "))

	exact := &sqlFixtureMatcher{
		exact:    "SELECT * FROM users WHERE id = 1",
		hasExact: true,
		rawExpr:  `^(?P<fixture0>)(?:SELECT \* FROM users WHERE id = 1)$`,
	}
	require.NoError(t, exact.match(normalizeSQLWhitespace("SELECT * FROM users\n  WHERE id = 1")))
	err := exact.match(normalizeSQLWhitespace("SELECT * FROM users WHERE id = 2"))
	require.ErrorContains(t, err, "could not match actual sql")

	dynamic := &sqlFixtureMatcher{
		rawExpr: `^(?P<fixture0>)(?:` + sqlFixturePattern("SELECT '{{date}}'") + `)$`,
	}
	require.NoError(t, dynamic.match(normalizeSQLWhitespace("SELECT '2026-12-08'")))
	err = dynamic.match(normalizeSQLWhitespace("SELECT 'not-a-date'"))
	require.ErrorContains(t, err, "could not match actual sql")

	// Leading/trailing whitespace in recorded SQL must fall back to regexp matching
	// so behavior remains identical to sqlmock.QueryMatcherRegexp.
	paddedStep := storeSQLFixtureStep{SQL: " SELECT 1 ", Columns: []string{"v"}}
	contract := newSQLFixtureContract(t, []storeSQLFixtureStep{paddedStep})
	pattern := "^(?P<fixture0>)(?:" + sqlFixturePattern(paddedStep.SQL) + ")$"
	matcher := &sqlFixtureMatcher{rawExpr: normalizeSQLWhitespace(pattern)}
	if paddedStep.Group == "" && len(paddedStep.Alternates) == 0 && !strings.Contains(paddedStep.SQL, "{{") && strings.TrimSpace(paddedStep.SQL) == paddedStep.SQL {
		matcher.exact = normalizeSQLWhitespace(paddedStep.SQL)
		matcher.hasExact = true
	}
	contract.matchers[pattern] = matcher
	require.False(t, matcher.hasExact, "padded SQL must not take the exact-match fast path")
	require.ErrorContains(t, contract.Match(pattern, "SELECT 1"), "could not match actual sql")
	require.ErrorContains(t, sqlmock.QueryMatcherRegexp.Match(pattern, "SELECT 1"), "could not match actual sql")
}

func TestUseSQLFixtureCredentialsParallelWhenAlreadyPinned(t *testing.T) {
	prev, hadPrev := os.LookupEnv(sqlFixtureCredentialMasterKeyEnv)
	require.NoError(t, os.Setenv(sqlFixtureCredentialMasterKeyEnv, SQLFixtureCredentialMasterKey))
	t.Cleanup(func() {
		if hadPrev {
			_ = os.Setenv(sqlFixtureCredentialMasterKeyEnv, prev)
		} else {
			_ = os.Unsetenv(sqlFixtureCredentialMasterKeyEnv)
		}
	})

	for _, name := range []string{"a", "b"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			UseSQLFixtureCredentials(t)
			require.True(t, strings.EqualFold(SQLFixtureCredentialMasterKey, os.Getenv(sqlFixtureCredentialMasterKeyEnv)))
		})
	}
}
