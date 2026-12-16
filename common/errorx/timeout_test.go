package errorx

import (
	stdcontext "context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestIsDependencyTimeout(t *testing.T) {
	require.True(t, IsDependencyTimeout(fmt.Errorf("lookup: %w", stdcontext.DeadlineExceeded)))
	require.True(t, IsDependencyTimeout(fmt.Errorf("lookup: %w", &pgconn.PgError{
		Code: "57014", Message: "canceling statement due to statement timeout",
	})))
	require.False(t, IsDependencyTimeout(&pgconn.PgError{Code: "57014", Message: "canceling statement due to user request"}))
	require.False(t, IsDependencyTimeout(stdcontext.Canceled))
}
