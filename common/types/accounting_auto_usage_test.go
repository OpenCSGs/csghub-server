package types

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateAutoUsageRange(t *testing.T) {
	cases := []struct {
		name    string
		start   string
		end     string
		wantErr string
	}{
		{name: "single day", start: "2026-11-19", end: "2026-11-19"},
		{name: "one year", start: "2026-01-01", end: "2026-12-31"},
		{name: "leap-year upper bound", start: "2024-01-01", end: "2025-01-01"},
		{name: "invalid start", start: "2026/11/01", end: "2026-11-02", wantErr: "invalid start_date format, expected YYYY-MM-DD"},
		{name: "invalid end", start: "2026-11-01", end: "2026-11-32", wantErr: "invalid end_date format, expected YYYY-MM-DD"},
		{name: "end before start", start: "2026-11-03", end: "2026-11-02", wantErr: "end_date must not be earlier than start_date"},
		{name: "range too large", start: "2024-01-01", end: "2025-01-02", wantErr: "date range is too large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateAutoUsageRange(tc.start, tc.end)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tc.wantErr)
		})
	}
}
