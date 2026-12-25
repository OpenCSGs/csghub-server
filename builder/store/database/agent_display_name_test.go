package database_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

func TestAgentDisplayNameStoreFindLiveDisplayNameByContentID(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAgentDisplayNameStoreWithDB(db)
	query := mockSQLPattern(
		`SELECT`,
		`name`,
		`FROM agent_instances`,
		`content_id = 'box'`,
		`user_uuid = 'user-1'`,
		`kind = 'runtime'`,
		`deleted_at IS NULL`,
		`deletion_started_at IS NULL`,
		`publication_state <> 'deleting'`,
		`name IS NOT NULL`,
		`BTRIM(name) <> ''`,
		`ORDER BY id DESC LIMIT 1`,
	)
	mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("My Agent"))
	got, err := store.FindLiveDisplayNameByContentID(context.Background(), "box", "user-1")
	require.NoError(t, err)
	require.Equal(t, "My Agent", got)

	mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"name"}))
	_, err = store.FindLiveDisplayNameByContentID(context.Background(), "box", "user-1")
	require.Error(t, err)

	_, err = store.FindLiveDisplayNameByContentID(context.Background(), "", "user-1")
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
