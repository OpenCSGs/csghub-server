package database_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

// TestAgentPromptStore_ListAccessibleAssetRegression checks that repository access is applied
// to both the count and the page query, so scoped results are filtered before pagination.
func TestAgentPromptStore_ListAccessibleAssetRegression(t *testing.T) {
	t.Parallel()
	ctx := context.TODO()
	const userUUID = "prompt-access-user"
	promptColumns := []string{"id", "repository_id", "recommended", "is_pinned", "path", "name", "description", "private"}

	t.Run("public scope", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern(
			"SELECT count(*)",
			"FROM prompts AS p",
			"JOIN repositories AS r ON p.repository_id = r.id",
			"r.repository_type = 'prompt'",
			"r.deleted_at IS NULL",
			"r.private = FALSE",
			"",
		)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
		mock.ExpectQuery(mockSQLPattern(
			"",
			"FROM prompts AS p",
			"r.private = FALSE",
			"ORDER BY",
			"LIMIT 1",
			"",
		)).WillReturnRows(sqlmock.NewRows(promptColumns).AddRow(1, 11, false, false, "owner/prompt1", "prompt1", "First prompt", false))

		scope := database.NewRepositoryAccessScope(database.RepositoryAccessPublic, nil)
		items, total, err := database.NewAgentPromptStoreWithDB(db).ListAccessible(ctx, userUUID, database.AgentPromptFilter{}, scope, 1, 1)
		require.NoError(t, err)
		require.Equal(t, 2, total)
		require.Len(t, items, 1)
		require.Equal(t, "owner/prompt1", items[0].Path)
	})

	t.Run("readable scope with search", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern(
			"SELECT count(*)",
			"r.private = FALSE",
			"r.id = ANY('{22}'::bigint[])",
			"LOWER(r.path) LIKE LOWER('%prompt2%')",
			"",
		)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(mockSQLPattern(
			"",
			"r.id = ANY('{22}'::bigint[])",
			"LOWER(r.path) LIKE LOWER('%prompt2%')",
			"LIMIT 1",
			"",
		)).WillReturnRows(sqlmock.NewRows(promptColumns).AddRow(2, 22, true, false, "owner/prompt2", "prompt2", "Second prompt", true))

		scope := database.NewRepositoryAccessScope(database.RepositoryAccessReadable, []int64{22})
		items, total, err := database.NewAgentPromptStoreWithDB(db).ListAccessible(ctx, userUUID, database.AgentPromptFilter{Search: "prompt2"}, scope, 1, 1)
		require.NoError(t, err)
		require.Equal(t, 1, total)
		require.Len(t, items, 1)
		require.Equal(t, int64(2), items[0].ID)
		require.True(t, items[0].Private)
		require.True(t, items[0].Recommended)
	})
}
