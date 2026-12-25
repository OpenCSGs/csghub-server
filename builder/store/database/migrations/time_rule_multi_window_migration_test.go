package migrations

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestTimeRuleMultiWindowMigrationStatements pins the forward and rollback
// statements of the shared schema migration. Every rule gets one window before
// the rule columns exist, and rollback drops the windows table last so the
// legacy start_minute/end_minute columns keep a rule's first window.
func TestTimeRuleMultiWindowMigrationStatements(t *testing.T) {
	t.Parallel()
	statements := func(direction string) []string {
		content, err := os.ReadFile("20261209090635_add_time_rule_windows_and_holiday_calendars." + direction + ".sql")
		require.NoError(t, err)
		var result []string
		for _, statement := range strings.Split(string(content), "--bun:split") {
			if statement = strings.TrimSpace(statement); statement != "" {
				result = append(result, statement)
			}
		}
		return result
	}

	up := statements("up")
	require.Len(t, up, 6)
	require.Equal(t, "SET statement_timeout = 0;", up[0])
	require.Contains(t, up[1], "CREATE TABLE IF NOT EXISTS account_price_time_rule_windows")
	require.Contains(t, up[1], "REFERENCES account_price_time_rules(id) ON DELETE CASCADE")
	require.Contains(t, up[2], "CREATE INDEX IF NOT EXISTS idx_account_price_time_rule_windows_rule_id")
	require.Contains(t, up[3], "INSERT INTO account_price_time_rule_windows (rule_id, start_minute, end_minute)")
	require.Contains(t, up[3], "SELECT r.id, r.start_minute, r.end_minute")
	require.Contains(t, up[4], "ADD COLUMN IF NOT EXISTS exclude_holidays BOOLEAN NOT NULL DEFAULT false")
	require.Contains(t, up[4], "ADD COLUMN IF NOT EXISTS holiday_region VARCHAR(32) NOT NULL DEFAULT ''")
	require.Contains(t, up[5], "CREATE TABLE IF NOT EXISTS account_holiday_calendars")
	require.Contains(t, up[5], "UNIQUE (region, holiday_date)")

	down := statements("down")
	require.Len(t, down, 4)
	require.Equal(t, "SET statement_timeout = 0;", down[0])
	require.Contains(t, down[1], "DROP TABLE IF EXISTS account_holiday_calendars")
	require.Contains(t, down[2], "DROP COLUMN IF EXISTS holiday_region")
	require.Contains(t, down[2], "DROP COLUMN IF EXISTS exclude_holidays")
	require.Contains(t, down[3], "DROP TABLE IF EXISTS account_price_time_rule_windows")
}
