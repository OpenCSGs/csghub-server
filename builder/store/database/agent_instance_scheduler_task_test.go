package database_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// TestAgentInstanceSchedulerTaskStore_Create checks task ownership, scheduler fields, and generated ID.
func TestAgentInstanceSchedulerTaskStore_Create(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAgentInstanceSchedulerTaskStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "agent_instance_scheduler_tasks"`,
		`VALUES (DEFAULT, 3, 5, 'user-a', 'test-task', 'wf-123'`,
		`'running'`,
		`RETURNING`,
		`"updated_at"`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	input := &database.AgentInstanceSchedulerTask{SchedulerID: 3, InstanceID: 5, UserUUID: "user-a", Name: "test-task", WorkflowID: "wf-123", Status: types.AgentSchedulerTaskStatusRunning}
	got, err := store.Create(context.Background(), input)
	require.NoError(t, err)
	require.Same(t, input, got)
	require.Equal(t, int64(7), got.ID)
}

// TestAgentInstanceSchedulerTaskStore_FindByID checks lookup mapping and a missing task.
func TestAgentInstanceSchedulerTaskStore_FindByID(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAgentInstanceSchedulerTaskStoreWithDB(db)
	query := mockSQLPattern("SELECT", `FROM "agent_instance_scheduler_tasks" AS "agent_instance_scheduler_task" WHERE (id = 7)`)
	mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"id", "name", "status"}).AddRow(7, "find-me", "success"))
	got, err := store.FindByID(context.Background(), 7)
	require.NoError(t, err)
	require.Equal(t, "find-me", got.Name)
	require.Equal(t, "success", got.Status)
	mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	got, err = store.FindByID(context.Background(), 7)
	require.Error(t, err)
	require.Nil(t, got)
}

// TestAgentInstanceSchedulerTaskStore_Update checks completion status/time and affected-row handling.
func TestAgentInstanceSchedulerTaskStore_Update(t *testing.T) {
	t.Parallel()
	for _, affected := range []int64{1, 0} {
		t.Run(fmt.Sprint(affected), func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			store := database.NewAgentInstanceSchedulerTaskStoreWithDB(db)
			completed := time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC)
			mock.ExpectExec(mockSQLPattern(
				`UPDATE "agent_instance_scheduler_tasks"`,
				`"status" = 'success'`,
				`"completed_at" = '2026-01-01 02:00:00`,
				`WHERE (id = 7)`,
			)).
				WillReturnResult(sqlmock.NewResult(0, affected))
			err := store.Update(context.Background(), &database.AgentInstanceSchedulerTask{ID: 7, Status: types.AgentSchedulerTaskStatusSuccess, CompletedAt: &completed})
			if affected == 0 {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestAgentInstanceSchedulerTaskStore_ListByInstanceID checks ownership, optional filters, and pagination on both queries.
func TestAgentInstanceSchedulerTaskStore_ListByInstanceID(t *testing.T) {
	t.Parallel()
	schedulerID := int64(3)
	for _, tc := range []struct {
		name   string
		filter types.AgentSchedulerTaskFilter
		extra  string
	}{
		{name: "all"},
		{name: "status", filter: types.AgentSchedulerTaskFilter{Status: "running"}, extra: " AND (status = 'running')"},
		{name: "scheduler", filter: types.AgentSchedulerTaskFilter{SchedulerID: &schedulerID}, extra: " AND (scheduler_id = 3)"},
		{name: "search", filter: types.AgentSchedulerTaskFilter{Search: "  Alpha  "}, extra: " AND (LOWER(name) LIKE LOWER('%Alpha%'))"},
		{name: "blank search", filter: types.AgentSchedulerTaskFilter{Search: "   "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			store := database.NewAgentInstanceSchedulerTaskStoreWithDB(db)
			from := `FROM "agent_instance_scheduler_tasks" AS "agent_instance_scheduler_task" WHERE (instance_id = 5) AND (user_uuid = 'user-a')` + tc.extra
			mock.ExpectQuery(mockSQLPattern("SELECT count(*)", from)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
			mock.ExpectQuery(mockSQLPattern(
				"SELECT",
				from+` ORDER BY "updated_at" DESC LIMIT 2 OFFSET 2`,
			)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "instance_id", "user_uuid", "scheduler_id", "name", "status"}).AddRow(7, 5, "user-a", 3, "Alpha Task", "running"))
			got, total, err := store.ListByInstanceID(context.Background(), "user-a", 5, tc.filter, 2, 2)
			require.NoError(t, err)
			require.Equal(t, 3, total)
			require.Len(t, got, 1)
			require.Equal(t, "user-a", got[0].UserUUID)
			require.Equal(t, int64(5), got[0].InstanceID)
			require.Equal(t, int64(3), got[0].SchedulerID)
		})
	}
}
