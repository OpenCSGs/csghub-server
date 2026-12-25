package database

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPageLimitOffset(t *testing.T) {
	cases := []struct {
		name       string
		per        int
		page       int
		skipCount  bool
		wantLimit  int
		wantOffset int
	}{
		{"exact first page", 16, 1, false, 16, 0},
		{"exact second page", 16, 2, false, 16, 16},
		{"skip count first page", 16, 1, true, 17, 0},
		{"skip count second page", 16, 2, true, 17, 16},
		{"skip count single row pages", 1, 202, true, 2, 201},
		{"exact at max offset", 50, 41, false, 50, 2000},
		{"skip count at max offset", 50, 41, true, 51, 2000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			limit, offset := pageLimitOffset(tc.per, tc.page, tc.skipCount)
			require.Equal(t, tc.wantLimit, limit)
			require.Equal(t, tc.wantOffset, offset)
		})
	}
}
