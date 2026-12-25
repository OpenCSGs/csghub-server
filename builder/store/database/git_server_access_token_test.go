package database_test

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

// TestGitServerAccessTokenStore_Create checks token/type serialization and returned fields.
func TestGitServerAccessTokenStore_Create(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewGitServerAccessTokenStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "git_server_access_tokens"`,
		`VALUES (DEFAULT, 'test-token', 'mirror'`,
		`RETURNING "id", "created_at", "updated_at"`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "token", "server_type"}).AddRow(7, "test-token", "mirror"))
	got, err := store.Create(context.Background(), &database.GitServerAccessToken{Token: "test-token", ServerType: database.MirrorServer})
	require.NoError(t, err)
	require.Equal(t, int64(7), got.ID)
	require.Equal(t, "test-token", got.Token)
	require.Equal(t, database.MirrorServer, got.ServerType)
}

// TestGitServerAccessTokenStore_Index checks listing and query failure propagation.
func TestGitServerAccessTokenStore_Index(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewGitServerAccessTokenStoreWithDB(db)
	query := mockSQLPattern("SELECT", `FROM "git_server_access_tokens" AS "git_server_access_token"`)
	mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"token", "server_type"}).AddRow("token1", "mirror").AddRow("token2", "git"))
	got, err := store.Index(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, database.MirrorServer, got[0].ServerType)
	require.Equal(t, "token2", got[1].Token)
	failure := errors.New("query failed")
	mock.ExpectQuery(query).WillReturnError(failure)
	got, err = store.Index(context.Background())
	require.ErrorIs(t, err, failure)
	require.Nil(t, got)
}

// TestGitServerAccessTokenStore_FindByType checks type predicates and empty results.
func TestGitServerAccessTokenStore_FindByType(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewGitServerAccessTokenStoreWithDB(db)
	for _, serverType := range []string{"mirror", "git", "unknown"} {
		rows := sqlmock.NewRows([]string{"token", "server_type"})
		if serverType != "unknown" {
			rows.AddRow("token-"+serverType, serverType)
		}
		mock.ExpectQuery(mockSQLPattern(
			"SELECT",
			`FROM "git_server_access_tokens" AS "git_server_access_token" WHERE (server_type = '`+serverType+`')`,
		)).
			WillReturnRows(rows)
		got, err := store.FindByType(context.Background(), serverType)
		require.NoError(t, err)
		if serverType == "unknown" {
			require.Empty(t, got)
		} else {
			require.Len(t, got, 1)
			require.Equal(t, "token-"+serverType, got[0].Token)
		}
	}
}
