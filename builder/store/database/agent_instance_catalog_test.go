package database_test

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func TestAgentInstanceStore_CatalogWindow(t *testing.T) {
	db, mock := newMockDatabase(t)
	store := database.NewAgentInstanceStoreWithDB(db)
	offset := 300
	editable := true
	f := types.AgentInstanceFilter{Editable: &editable, MergeByUpdated: true, CatalogKeysOffset: &offset, ExcludeImportedIDs: []int64{41}}
	mock.ExpectQuery(`SELECT count\(\*\) FROM agent_instances AS ai .*ai.user_uuid = 'owner'.*ai.id NOT IN \(41\)`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(500))
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT ai.id, ai.updated_at, \(pin_pref.id IS NOT NULL\) AS is_pinned, COALESCE\(cur.recommended, false\) AS recommended FROM agent_instances AS ai .*ai.id NOT IN \(41\).*ai.updated_at DESC, ai.id DESC LIMIT 101 OFFSET 300`).WillReturnRows(sqlmock.NewRows([]string{"id", "updated_at", "is_pinned", "recommended"}).AddRow(3, stamp, false, true))
	rows, total, err := store.ListByUserUUID(t.Context(), "owner", f, 101, 1)
	require.NoError(t, err)
	require.Equal(t, 500, total)
	require.Len(t, rows, 1)
	require.True(t, rows[0].Recommended)
	require.True(t, stamp.Equal(rows[0].UpdatedAt))
	f.CatalogKeysOffset = nil
	f.CatalogPageIDs = []int64{3}
	mock.ExpectQuery(`SELECT ai.\*, .*config_pref.value AS config.*ai.deleted_at IS NULL.*ai.user_uuid = 'owner'.*ai.id NOT IN \(41\).*ai.id IN \(3\).*LIMIT 1`).WillReturnRows(sqlmock.NewRows([]string{"id", "name"}).AddRow(3, "selected"))
	rows, _, err = store.ListByUserUUID(t.Context(), "owner", f, 1, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "selected", rows[0].Name)
	require.NoError(t, mock.ExpectationsWereMet())
}
