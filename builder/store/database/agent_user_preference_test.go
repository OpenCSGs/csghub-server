package database_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
)

// TestAgentUserPreferenceStore_CRUD checks insert, scoped lookup, deletion, and missing-row translation.
func TestAgentUserPreferenceStore_CRUD(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAgentUserPreferenceStoreWithDB(db)
	ctx := context.Background()
	pref := &database.AgentUserPreference{UserUUID: "user-a", EntityType: "agent_instance", EntityID: "42", Action: "pin"}
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "agent_user_preferences"`,
		`VALUES (DEFAULT, 'user-a', 'agent_instance', '42', 'pin'`,
		`ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING`,
		`"updated_at"`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	require.NoError(t, store.Create(ctx, pref))
	require.Equal(t, int64(7), pref.ID)
	lookup := mockSQLPattern(
		"SELECT",
		`FROM "agent_user_preferences" AS "agent_user_preference" WHERE (user_uuid = 'user-a') AND (action = 'pin') AND (entity_type = 'agent_instance') AND (entity_id = '42')`,
	)
	mock.ExpectQuery(lookup).WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "entity_id", "value"}).AddRow(7, "user-a", "42", `{"enabled":true}`))
	got, err := store.FindByUserAndEntity(ctx, "user-a", "agent_instance", "42", "pin")
	require.NoError(t, err)
	require.Equal(t, int64(7), got.ID)
	require.Equal(t, "user-a", got.UserUUID)
	require.Equal(t, true, got.Value["enabled"])
	mock.ExpectExec(mockSQLPattern(`DELETE FROM "agent_user_preferences" AS "agent_user_preference" WHERE (user_uuid = 'user-a') AND (action = 'pin') AND (entity_type = 'agent_instance') AND (entity_id = '42')`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.Delete(ctx, "user-a", "agent_instance", "42", "pin"))
	mock.ExpectQuery(lookup).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	got, err = store.FindByUserAndEntity(ctx, "user-a", "agent_instance", "42", "pin")
	require.ErrorIs(t, err, errorx.ErrNotFound)
	require.Nil(t, got)
}

// TestAgentUserPreferenceStore_Create_Idempotent checks that repeated writes use the same conflict key and update the JSON value.
func TestAgentUserPreferenceStore_Create_Idempotent(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAgentUserPreferenceStoreWithDB(db)
	for _, enabled := range []bool{true, false} {
		value := `{"enabled":false}`
		if enabled {
			value = `{"enabled":true}`
		}
		mock.ExpectQuery(mockSQLPattern(
			`INSERT INTO "agent_user_preferences"`,
			`VALUES (DEFAULT, 'user-a', 'agent_instance', '42', 'pin', '`+value+`'`,
			`ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING`,
			`"updated_at"`,
		)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
		pref := &database.AgentUserPreference{UserUUID: "user-a", EntityType: "agent_instance", EntityID: "42", Action: "pin", Value: map[string]any{"enabled": enabled}}
		require.NoError(t, store.Create(context.Background(), pref))
		require.Equal(t, int64(7), pref.ID)
	}
}

// TestAgentUserPreferenceStore_Delete_Idempotent accepts a deletion that affects no rows.
func TestAgentUserPreferenceStore_Delete_Idempotent(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectExec(mockSQLPattern(`DELETE FROM "agent_user_preferences" AS "agent_user_preference" WHERE (user_uuid = 'user-a') AND (action = 'pin') AND (entity_type = 'agent_instance') AND (entity_id = '42')`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, database.NewAgentUserPreferenceStoreWithDB(db).Delete(context.Background(), "user-a", "agent_instance", "042", "pin"))
}

// TestAgentUserPreferenceStore_NormalizeEntityID checks entity-ID normalization on writes and reads.
func TestAgentUserPreferenceStore_NormalizeEntityID(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"042", " 42 ", "+42"} {
		t.Run(id, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			store := database.NewAgentUserPreferenceStoreWithDB(db)
			mock.ExpectQuery(mockSQLPattern(
				`INSERT INTO "agent_user_preferences"`,
				`VALUES (DEFAULT, 'user-a', 'agent_instance', '42', 'pin'`,
				`ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING`,
				`"updated_at"`,
			)).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
			pref := &database.AgentUserPreference{UserUUID: "user-a", EntityType: "agent_instance", EntityID: id, Action: "pin"}
			require.NoError(t, store.Create(context.Background(), pref))
			require.Equal(t, "42", pref.EntityID)
			mock.ExpectQuery(mockSQLPattern(
				"SELECT",
				`FROM "agent_user_preferences" AS "agent_user_preference" WHERE (user_uuid = 'user-a') AND (action = 'pin') AND (entity_type = 'agent_instance') AND (entity_id = '42')`,
			)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "entity_id"}).AddRow(7, "42"))
			got, err := store.FindByUserAndEntity(context.Background(), "user-a", "agent_instance", id, "pin")
			require.NoError(t, err)
			require.Equal(t, "42", got.EntityID)
		})
	}
}

// TestAgentUserPreferenceStore_StringEntityID checks entity-ID normalization on writes and reads.
func TestAgentUserPreferenceStore_StringEntityID(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"builtin:1", " builtin:1 "} {
		t.Run(id, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			store := database.NewAgentUserPreferenceStoreWithDB(db)
			mock.ExpectQuery(mockSQLPattern(
				`INSERT INTO "agent_user_preferences"`,
				`VALUES (DEFAULT, 'user-a', 'agent_mcp_server', 'builtin:1', 'pin'`,
				`ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING`,
				`"updated_at"`,
			)).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
			pref := &database.AgentUserPreference{UserUUID: "user-a", EntityType: "agent_mcp_server", EntityID: id, Action: "pin"}
			require.NoError(t, store.Create(context.Background(), pref))
			require.Equal(t, "builtin:1", pref.EntityID)
			mock.ExpectQuery(mockSQLPattern(
				"SELECT",
				`FROM "agent_user_preferences" AS "agent_user_preference" WHERE (user_uuid = 'user-a') AND (action = 'pin') AND (entity_type = 'agent_mcp_server') AND (entity_id = 'builtin:1')`,
			)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "entity_id"}).AddRow(7, "builtin:1"))
			got, err := store.FindByUserAndEntity(context.Background(), "user-a", "agent_mcp_server", id, "pin")
			require.NoError(t, err)
			require.Equal(t, "builtin:1", got.EntityID)
		})
	}
}

// TestAgentUserPreferenceStore_CountByUserAndType checks owner, action, and entity filters independently.
func TestAgentUserPreferenceStore_CountByUserAndType(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		user, entity, action string
		count                int
	}{{"user-a", "agent_instance", "pin", 3}, {"user-b", "agent_instance", "pin", 2}, {"user-a", "agent_template", "pin", 1}, {"user-a", "agent_instance", "config-instance", 0}} {
		t.Run(tc.user+"/"+tc.entity+"/"+tc.action, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			mock.ExpectQuery(mockSQLPattern(`SELECT count(*) FROM "agent_user_preferences" AS "agent_user_preference" WHERE (user_uuid = '` + tc.user + `') AND (action = '` + tc.action + `') AND (entity_type = '` + tc.entity + `')`)).
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(tc.count))
			count, err := database.NewAgentUserPreferenceStoreWithDB(db).CountByUserAndType(context.Background(), tc.user, tc.entity, tc.action)
			require.NoError(t, err)
			require.Equal(t, tc.count, count)
		})
	}
}

// TestAgentUserPreferenceStore_DeleteByEntity checks cleanup spans users but remains scoped to one normalized entity.
func TestAgentUserPreferenceStore_DeleteByEntity(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectExec(mockSQLPattern(`DELETE FROM "agent_user_preferences" AS "agent_user_preference" WHERE (entity_type = 'agent_instance') AND (entity_id = '42')`)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	require.NoError(t, database.NewAgentUserPreferenceStoreWithDB(db).DeleteByEntity(context.Background(), "agent_instance", " 042 "))
}
