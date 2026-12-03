package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFormatHistoryArchiveStatementTimeout(t *testing.T) {
	t.Run("non-positive keeps the long-query default", func(t *testing.T) {
		require.Equal(t, defaultHistoryArchiveStatementTimeout, formatHistoryArchiveStatementTimeout(0))
		require.Equal(t, defaultHistoryArchiveStatementTimeout, formatHistoryArchiveStatementTimeout(-time.Minute))
	})

	t.Run("renders integer milliseconds", func(t *testing.T) {
		require.Equal(t, "600000", formatHistoryArchiveStatementTimeout(10*time.Minute))
		require.Equal(t, "7200000", formatHistoryArchiveStatementTimeout(2*time.Hour))
		require.Equal(t, "1500", formatHistoryArchiveStatementTimeout(1500*time.Millisecond))
	})
}
