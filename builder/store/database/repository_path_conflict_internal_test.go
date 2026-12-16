package database

import (
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// TestIsRepositoryPathConflict verifies pgx unique violations on repository path
// indexes are recognized, so callers can return a domain error instead of raw SQL.
func TestIsRepositoryPathConflict(t *testing.T) {
	for _, constraint := range []string{
		"idx_repositories_git_path",
		"idx_repositories_lower_git_path_unique",
		"idx_repositories_repository_type_lower_path",
		"idx_repositories_repository_type_path",
	} {
		t.Run(constraint, func(t *testing.T) {
			err := &pgconn.PgError{Code: "23505", TableName: "repositories", ConstraintName: constraint}
			require.True(t, isRepositoryPathConflict(err))
		})
	}

	require.False(t, isRepositoryPathConflict(&pgconn.PgError{
		Code: "23505", TableName: "repositories", ConstraintName: "other_unique_index",
	}))
	require.False(t, isRepositoryPathConflict(&pgconn.PgError{
		Code: "23503", TableName: "repositories", ConstraintName: "idx_repositories_lower_git_path_unique",
	}))
	require.False(t, isRepositoryPathConflict(&pgconn.PgError{
		Code: "23505", TableName: "other_table", ConstraintName: "idx_repositories_lower_git_path_unique",
	}))
	require.False(t, isRepositoryPathConflict(nil))
}
