package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestArgoWorkflowStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesArgoWorkflow)

	ctx := context.TODO()

	store := database.NewArgoWorkFlowStoreWithDB(db)

	dt := time.Date(2022, 1, 1, 1, 1, 0, 0, time.UTC)
	_, err := store.CreateWorkFlow(ctx, database.ArgoWorkflow{
		Username:   "user",
		Namespace:  "ns",
		TaskName:   "task",
		TaskId:     "tid",
		TaskType:   types.TaskTypeEvaluation,
		SubmitTime: dt,
	})
	require.Nil(t, err)

	dbflow := &database.ArgoWorkflow{}
	err = db.Core.NewSelect().Model(dbflow).Where("task_name=?", "task").Scan(ctx)
	require.Nil(t, err)

	require.Equal(t, "ns", dbflow.Namespace)
	require.Equal(t, "task", dbflow.TaskName)

	dbflow.TaskName = "task-new"
	_, err = store.UpdateWorkFlow(ctx, *dbflow)
	require.Nil(t, err)

	dbflow = &database.ArgoWorkflow{}
	err = db.Core.NewSelect().Model(dbflow).Where("task_id=?", "tid").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "task-new", dbflow.TaskName)

	flowfind, err := store.FindByID(ctx, dbflow.ID)
	require.Nil(t, err)
	require.Equal(t, "task-new", flowfind.TaskName)

	flowfind2, err := store.FindByTaskID(ctx, "tid")
	require.Nil(t, err)
	require.Equal(t, "task-new", flowfind2.TaskName)

	_, err = store.CreateWorkFlow(ctx, database.ArgoWorkflow{
		Username:   "user",
		Namespace:  "ns",
		TaskName:   "task2",
		TaskId:     "tid2",
		TaskType:   types.TaskTypeEvaluation,
		SubmitTime: dt.Add(-5 * time.Hour),
	})
	require.Nil(t, err)
	flows, total, err := store.FindByUsername(ctx, "user", types.TaskTypeEvaluation, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	names := []string{}
	for _, f := range flows {
		names = append(names, f.TaskName)
	}
	require.Equal(t, []string{"task-new", "task2"}, names)

	err = store.DeleteWorkFlow(ctx, dbflow.ID)
	require.Nil(t, err)
	_, err = store.FindByID(ctx, dbflow.ID)
	require.Nil(t, err)

	_, err = store.CreateWorkFlow(ctx, database.ArgoWorkflow{
		Username:   "user",
		Namespace:  "ns",
		TaskName:   "claw-task",
		TaskId:     "claw-tid",
		TaskType:   types.TaskTypeClawEval,
		SubmitTime: dt.Add(-1 * time.Hour),
	})
	require.Nil(t, err)

	flows, total, err = store.FindByUsernameWithTaskTypes(ctx, "user", []types.TaskType{
		types.TaskTypeEvaluation,
		types.TaskTypeClawEval,
	}, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	names = []string{}
	for _, f := range flows {
		names = append(names, f.TaskName)
	}
	require.Equal(t, []string{"claw-task", "task2"}, names)

}

func TestArgoWorkflowStore_CreateWorkFlow_Conflict(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesArgoWorkflow)
	ctx := context.TODO()

	store := database.NewArgoWorkFlowStoreWithDB(db)
	existing := database.ArgoWorkflow{
		Username:   "user",
		Namespace:  "ns",
		TaskName:   "task",
		TaskId:     "conflict-tid",
		TaskType:   types.TaskTypeEvaluation,
		SubmitTime: time.Date(2022, 1, 1, 1, 1, 0, 0, time.UTC),
	}
	_, err := db.Core.NewInsert().Model(&existing).Exec(ctx, &existing)
	require.Nil(t, err)

	duplicate := existing
	duplicate.TaskName = "duplicate-task"
	result, err := store.CreateWorkFlow(ctx, duplicate)
	require.Nil(t, err)
	require.Equal(t, existing.ID, result.ID)
	require.Equal(t, existing.TaskName, result.TaskName)

	flows := []database.ArgoWorkflow{}
	err = db.Core.NewSelect().Model(&flows).Where("task_id = ?", existing.TaskId).Scan(ctx)
	require.Nil(t, err)
	require.Len(t, flows, 1)
	require.Equal(t, existing.TaskName, flows[0].TaskName)
}

func TestArgoWorkflowStore_GetClusterWorkflows(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesArgoWorkflow)
	ctx := context.TODO()

	store := database.NewArgoWorkFlowStoreWithDB(db)
	dt := time.Date(2022, 1, 1, 1, 1, 0, 0, time.UTC)

	// Create test workflows with different cluster IDs, nodes, statuses, and resource names
	workflows := []database.ArgoWorkflow{
		{
			Username:     "user1",
			UserUUID:     "uuid1",
			Namespace:    "ns1",
			TaskName:     "task-alpha",
			TaskId:       "tid-001",
			TaskType:     types.TaskTypeEvaluation,
			ClusterID:    "cluster-1",
			ClusterNode:  "node-1,node-2",
			Status:       "Running",
			ResourceName: "gpu-small",
			Image:        "image1",
			RepoIds:      []string{"repo1"},
			RepoType:     "model",
			SubmitTime:   dt,
		},
		{
			Username:     "user2",
			UserUUID:     "uuid2",
			Namespace:    "ns2",
			TaskName:     "task-beta",
			TaskId:       "tid-002",
			TaskType:     types.TaskTypeTraining,
			ClusterID:    "cluster-1",
			ClusterNode:  "node-2,node-3",
			Status:       "Succeeded",
			ResourceName: "gpu-large",
			Image:        "image2",
			RepoIds:      []string{"repo2"},
			RepoType:     "dataset",
			SubmitTime:   dt.Add(time.Hour),
		},
		{
			Username:     "test-user",
			UserUUID:     "uuid3",
			Namespace:    "ns3",
			TaskName:     "task-gamma",
			TaskId:       "tid-003",
			TaskType:     types.TaskTypeFinetune,
			ClusterID:    "cluster-2",
			ClusterNode:  "node-1",
			Status:       "Running",
			ResourceName: "gpu-small",
			Image:        "image3",
			RepoIds:      []string{"repo3"},
			RepoType:     "model",
			SubmitTime:   dt.Add(2 * time.Hour),
		},
		{
			Username:     "user1",
			UserUUID:     "uuid4",
			Namespace:    "ns4",
			TaskName:     "search-task",
			TaskId:       "tid-004",
			TaskType:     types.TaskTypeComparison,
			ClusterID:    "cluster-1",
			ClusterNode:  "",
			Status:       "Failed",
			ResourceName: "cpu-small",
			Image:        "image4",
			RepoIds:      []string{"repo4"},
			RepoType:     "space",
			SubmitTime:   dt.Add(3 * time.Hour),
		},
	}

	for _, wf := range workflows {
		_, err := store.CreateWorkFlow(ctx, wf)
		require.Nil(t, err)
	}

	// Test 1: Get all workflows with pagination
	req := types.ClusterWFReq{
		Per:  10,
		Page: 1,
	}
	result, total, err := store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 4, total)
	require.Equal(t, 4, len(result))

	// Test 2: Filter by ClusterID
	req = types.ClusterWFReq{
		ClusterID: "cluster-1",
		Per:       10,
		Page:      1,
	}
	result, total, err = store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, 3, len(result))

	// Test 3: Filter by ClusterNode
	req = types.ClusterWFReq{
		ClusterNode: "node-1",
		Per:         10,
		Page:        1,
	}
	result, total, err = store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Equal(t, 2, len(result))

	// Test 4: Filter by Status
	req = types.ClusterWFReq{
		Status: "Running",
		Per:    10,
		Page:   1,
	}
	result, total, err = store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Equal(t, 2, len(result))
	for _, wf := range result {
		require.Equal(t, "Running", string(wf.Status))
	}

	// Test 5: Filter by ResourceName is not supported by GetClusterWorkflows,
	// it returns all workflows when only ResourceName is provided.
	req = types.ClusterWFReq{
		ResourceName: "gpu-small",
		Per:          10,
		Page:         1,
	}
	result, total, err = store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 4, total)
	require.Equal(t, 4, len(result))

	// Test 6: Search by task name
	req = types.ClusterWFReq{
		Search: "alpha",
		Per:    10,
		Page:   1,
	}
	result, total, err = store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, 1, len(result))
	require.Equal(t, "task-alpha", result[0].TaskName)

	// Test 7: Search by username
	req = types.ClusterWFReq{
		Search: "user1",
		Per:    10,
		Page:   1,
	}
	result, total, err = store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Equal(t, 2, len(result))

	// Test 8: Combined filters (ClusterID + Status)
	req = types.ClusterWFReq{
		ClusterID: "cluster-1",
		Status:    "Running",
		Per:       10,
		Page:      1,
	}
	result, total, err = store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, 1, len(result))
	require.Equal(t, "cluster-1", result[0].ClusterID)
	require.Equal(t, "Running", string(result[0].Status))

	// Test 9: Pagination - Page 1 with Per=2
	req = types.ClusterWFReq{
		Per:  2,
		Page: 1,
	}
	result, total, err = store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 4, total)
	require.Equal(t, 2, len(result))

	// Test 10: Pagination - Page 2 with Per=2
	req = types.ClusterWFReq{
		Per:  2,
		Page: 2,
	}
	result, total, err = store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 4, total)
	require.Equal(t, 2, len(result))

	// Test 11: No results for non-existent cluster
	req = types.ClusterWFReq{
		ClusterID: "non-existent-cluster",
		Per:       10,
		Page:      1,
	}
	result, total, err = store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 0, total)
	require.Equal(t, 0, len(result))

	// Test 12: Order by ID DESC (default)
	req = types.ClusterWFReq{
		Per:  10,
		Page: 1,
	}
	result, total, err = store.GetClusterWorkflows(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 4, total)
	// Results should be in descending order by ID
	require.True(t, result[0].ID > result[1].ID)
	require.True(t, result[1].ID > result[2].ID)
	require.True(t, result[2].ID > result[3].ID)
}

func TestArgoWorkflowStore_ListWorkflowsByTimeRange(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesArgoWorkflow)
	ctx := context.TODO()

	store := database.NewArgoWorkFlowStoreWithDB(db)

	// Create workflows with different submit times
	baseTime := time.Date(2024, 1, 15, 10, 0, 0, 0, time.UTC)

	workflows := []database.ArgoWorkflow{
		{
			Username:   "user1",
			Namespace:  "ns1",
			TaskName:   "task-1",
			TaskId:     "tid-time-001",
			TaskType:   types.TaskTypeEvaluation,
			ClusterID:  "cluster-1",
			SubmitTime: baseTime.Add(-48 * time.Hour), // 2024-01-13 10:00:00
		},
		{
			Username:   "user2",
			Namespace:  "ns2",
			TaskName:   "task-2",
			TaskId:     "tid-time-002",
			TaskType:   types.TaskTypeTraining,
			ClusterID:  "cluster-1",
			SubmitTime: baseTime.Add(-24 * time.Hour), // 2024-01-14 10:00:00
		},
		{
			Username:   "user1",
			Namespace:  "ns3",
			TaskName:   "task-3",
			TaskId:     "tid-time-003",
			TaskType:   types.TaskTypeEvaluation,
			ClusterID:  "cluster-2",
			SubmitTime: baseTime, // 2024-01-15 10:00:00
		},
		{
			Username:   "user3",
			Namespace:  "ns4",
			TaskName:   "task-4",
			TaskId:     "tid-time-004",
			TaskType:   types.TaskTypeFinetune,
			ClusterID:  "cluster-1",
			SubmitTime: baseTime.Add(24 * time.Hour), // 2024-01-16 10:00:00
		},
		{
			Username:   "user2",
			Namespace:  "ns5",
			TaskName:   "task-5",
			TaskId:     "tid-time-005",
			TaskType:   types.TaskTypeComparison,
			ClusterID:  "cluster-2",
			SubmitTime: baseTime.Add(48 * time.Hour), // 2024-01-17 10:00:00
		},
	}

	for _, wf := range workflows {
		_, err := store.CreateWorkFlow(ctx, wf)
		require.Nil(t, err)
	}

	// Test 1: Get all workflows with no time filter (should return all)
	req := types.WorkflowTimeRangeReq{
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	}
	result, total, err := store.ListWorkflowsByTimeRange(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 5, total)
	require.Equal(t, 5, len(result))

	// Test 2: Filter by start time only
	startTime := baseTime.Add(-12 * time.Hour) // 2024-01-15 22:00:00
	req = types.WorkflowTimeRangeReq{
		StartTime: &startTime,
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	}
	result, total, err = store.ListWorkflowsByTimeRange(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 3, total) // task-3, task-4, task-5
	require.Equal(t, 3, len(result))

	// Test 3: Filter by end time only
	endTime := baseTime.Add(12 * time.Hour) // 2024-01-15 22:00:00
	req = types.WorkflowTimeRangeReq{
		EndTime: &endTime,
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	}
	result, total, err = store.ListWorkflowsByTimeRange(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 3, total) // task-1, task-2, task-3
	require.Equal(t, 3, len(result))

	// Test 4: Filter by both start and end time (middle range)
	startTime = baseTime.Add(-12 * time.Hour)
	endTime = baseTime.Add(36 * time.Hour)
	req = types.WorkflowTimeRangeReq{
		StartTime: &startTime,
		EndTime:   &endTime,
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	}
	result, total, err = store.ListWorkflowsByTimeRange(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 2, total) // task-3, task-4
	require.Equal(t, 2, len(result))

	// Test 5: No results - outside time range
	startTime = baseTime.Add(100 * time.Hour)
	endTime = baseTime.Add(200 * time.Hour)
	req = types.WorkflowTimeRangeReq{
		StartTime: &startTime,
		EndTime:   &endTime,
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	}
	result, total, err = store.ListWorkflowsByTimeRange(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 0, total)
	require.Equal(t, 0, len(result))

	// Test 6: Pagination - Page 1 with PageSize=2
	req = types.WorkflowTimeRangeReq{
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 2,
		},
	}
	result, total, err = store.ListWorkflowsByTimeRange(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 5, total)
	require.Equal(t, 2, len(result))

	// Test 7: Pagination - Page 2 with PageSize=2
	req = types.WorkflowTimeRangeReq{
		PageOpts: types.PageOpts{
			Page:     2,
			PageSize: 2,
		},
	}
	result, total, err = store.ListWorkflowsByTimeRange(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 5, total)
	require.Equal(t, 2, len(result))

	// Test 8: Pagination - Page 3 with PageSize=2 (last page)
	req = types.WorkflowTimeRangeReq{
		PageOpts: types.PageOpts{
			Page:     3,
			PageSize: 2,
		},
	}
	result, total, err = store.ListWorkflowsByTimeRange(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 5, total)
	require.Equal(t, 1, len(result))

	// Test 9: Order by submit_time DESC (default)
	req = types.WorkflowTimeRangeReq{
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	}
	result, total, err = store.ListWorkflowsByTimeRange(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 5, total)
	// Results should be in descending order by submit_time
	require.True(t, result[0].SubmitTime.After(result[1].SubmitTime) || result[0].SubmitTime.Equal(result[1].SubmitTime))
	require.True(t, result[1].SubmitTime.After(result[2].SubmitTime) || result[1].SubmitTime.Equal(result[2].SubmitTime))
	require.True(t, result[2].SubmitTime.After(result[3].SubmitTime) || result[2].SubmitTime.Equal(result[3].SubmitTime))
	require.True(t, result[3].SubmitTime.After(result[4].SubmitTime) || result[3].SubmitTime.Equal(result[4].SubmitTime))

	// Test 10: Exact time boundary - start time equals workflow submit time
	startTime = baseTime.Add(-24 * time.Hour) // Exactly when task-2 was submitted
	req = types.WorkflowTimeRangeReq{
		StartTime: &startTime,
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	}
	_, total, err = store.ListWorkflowsByTimeRange(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 4, total) // task-2, task-3, task-4, task-5 (not task-1)

	// Test 11: Exact time boundary - end time equals workflow submit time
	endTime = baseTime.Add(24 * time.Hour) // Exactly when task-4 was submitted
	req = types.WorkflowTimeRangeReq{
		EndTime: &endTime,
		PageOpts: types.PageOpts{
			Page:     1,
			PageSize: 10,
		},
	}
	_, total, err = store.ListWorkflowsByTimeRange(ctx, req)
	require.Nil(t, err)
	require.Equal(t, 4, total) // task-1, task-2, task-3, task-4 (not task-5)
}

func TestArgoWorkflowStore_DeleteWorkFlow(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesArgoWorkflow)

	ctx := context.TODO()

	store := database.NewArgoWorkFlowStoreWithDB(db)
	dt := time.Date(2022, 1, 1, 1, 1, 0, 0, time.UTC)

	// Case 1: Delete a Running workflow — status should be updated to Canceled before soft delete
	runningWF := database.ArgoWorkflow{
		Username:   "user-del-1",
		Namespace:  "ns-del",
		TaskName:   "task-running",
		TaskId:     "tid-del-001",
		TaskType:   types.TaskTypeEvaluation,
		Status:     "Running",
		ClusterID:  "cluster-1",
		SubmitTime: dt,
	}
	_, err := store.CreateWorkFlow(ctx, runningWF)
	require.Nil(t, err)

	runningWFFromDB := &database.ArgoWorkflow{}
	err = db.Core.NewSelect().Model(runningWFFromDB).Where("task_id=?", "tid-del-001").Scan(ctx)
	require.Nil(t, err)

	err = store.DeleteWorkFlow(ctx, runningWFFromDB.ID)
	require.Nil(t, err)

	// FindByID uses WhereAllWithDeleted, so the soft-deleted record is still accessible
	deletedWF, err := store.FindByID(ctx, runningWFFromDB.ID)
	require.Nil(t, err)
	require.Equal(t, "Canceled", string(deletedWF.Status))
	require.NotZero(t, deletedWF.DeletedAt)

	// Verify the record is not visible in normal queries (without WhereAllWithDeleted)
	var normalResults []database.ArgoWorkflow
	err = db.Core.NewSelect().Model(&normalResults).Where("task_id=?", "tid-del-001").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, 0, len(normalResults))

	// Case 2: Delete a Pending workflow — status should be updated to Canceled
	pendingWF := database.ArgoWorkflow{
		Username:   "user-del-2",
		Namespace:  "ns-del",
		TaskName:   "task-pending",
		TaskId:     "tid-del-002",
		TaskType:   types.TaskTypeEvaluation,
		Status:     "Pending",
		ClusterID:  "cluster-1",
		SubmitTime: dt,
	}
	_, err = store.CreateWorkFlow(ctx, pendingWF)
	require.Nil(t, err)

	pendingWFFromDB := &database.ArgoWorkflow{}
	err = db.Core.NewSelect().Model(pendingWFFromDB).Where("task_id=?", "tid-del-002").Scan(ctx)
	require.Nil(t, err)

	err = store.DeleteWorkFlow(ctx, pendingWFFromDB.ID)
	require.Nil(t, err)

	deletedPendingWF, err := store.FindByID(ctx, pendingWFFromDB.ID)
	require.Nil(t, err)
	require.Equal(t, "Canceled", string(deletedPendingWF.Status))
	require.NotZero(t, deletedPendingWF.DeletedAt)

	// Case 3: Delete a Succeeded workflow — status should NOT be changed (not in Unknown/Running/Pending)
	succeededWF := database.ArgoWorkflow{
		Username:   "user-del-3",
		Namespace:  "ns-del",
		TaskName:   "task-succeeded",
		TaskId:     "tid-del-003",
		TaskType:   types.TaskTypeEvaluation,
		Status:     "Succeeded",
		ClusterID:  "cluster-1",
		SubmitTime: dt,
	}
	_, err = store.CreateWorkFlow(ctx, succeededWF)
	require.Nil(t, err)

	succeededWFFromDB := &database.ArgoWorkflow{}
	err = db.Core.NewSelect().Model(succeededWFFromDB).Where("task_id=?", "tid-del-003").Scan(ctx)
	require.Nil(t, err)

	err = store.DeleteWorkFlow(ctx, succeededWFFromDB.ID)
	require.Nil(t, err)

	deletedSucceededWF, err := store.FindByID(ctx, succeededWFFromDB.ID)
	require.Nil(t, err)
	require.Equal(t, "Succeeded", string(deletedSucceededWF.Status))
	require.NotZero(t, deletedSucceededWF.DeletedAt)

	// Case 4: Delete a Failed workflow — status should NOT be changed
	failedWF := database.ArgoWorkflow{
		Username:   "user-del-4",
		Namespace:  "ns-del",
		TaskName:   "task-failed",
		TaskId:     "tid-del-004",
		TaskType:   types.TaskTypeEvaluation,
		Status:     "Failed",
		ClusterID:  "cluster-1",
		SubmitTime: dt,
	}
	_, err = store.CreateWorkFlow(ctx, failedWF)
	require.Nil(t, err)

	failedWFFromDB := &database.ArgoWorkflow{}
	err = db.Core.NewSelect().Model(failedWFFromDB).Where("task_id=?", "tid-del-004").Scan(ctx)
	require.Nil(t, err)

	err = store.DeleteWorkFlow(ctx, failedWFFromDB.ID)
	require.Nil(t, err)

	deletedFailedWF, err := store.FindByID(ctx, failedWFFromDB.ID)
	require.Nil(t, err)
	require.Equal(t, "Failed", string(deletedFailedWF.Status))
	require.NotZero(t, deletedFailedWF.DeletedAt)

	// Case 5: Delete a non-existent workflow ID — should return no error (bun delete with no matching row)
	err = store.DeleteWorkFlow(ctx, 99999)
	require.Nil(t, err)
}

func TestArgoWorkflowStore_ListRunningWorkflowsByUserUUID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesArgoWorkflow)
	ctx := context.TODO()

	store := database.NewArgoWorkFlowStoreWithDB(db)
	dt := time.Date(2022, 1, 1, 1, 1, 0, 0, time.UTC)

	workflows := []database.ArgoWorkflow{
		{
			Username:   "user1",
			UserUUID:   "uuid-user-1",
			Namespace:  "ns1",
			TaskName:   "task-eval-1",
			TaskId:     "tid-run-001",
			TaskType:   types.TaskTypeEvaluation,
			ClusterID:  "cluster-1",
			Status:     "Running",
			Image:      "image1",
			RepoIds:    []string{"repo1"},
			RepoType:   "model",
			SubmitTime: dt,
		},
		{
			Username:   "user1",
			UserUUID:   "uuid-user-1",
			Namespace:  "ns2",
			TaskName:   "task-train-1",
			TaskId:     "tid-run-002",
			TaskType:   types.TaskTypeTraining,
			ClusterID:  "cluster-1",
			Status:     "Running",
			Image:      "image2",
			RepoIds:    []string{"repo2"},
			RepoType:   "dataset",
			SubmitTime: dt.Add(time.Hour),
		},
		{
			Username:   "user1",
			UserUUID:   "uuid-user-1",
			Namespace:  "ns3",
			TaskName:   "task-eval-stopped",
			TaskId:     "tid-stop-001",
			TaskType:   types.TaskTypeEvaluation,
			ClusterID:  "cluster-2",
			Status:     "Succeeded",
			Image:      "image3",
			RepoIds:    []string{"repo3"},
			RepoType:   "model",
			SubmitTime: dt.Add(2 * time.Hour),
		},
		{
			Username:   "user2",
			UserUUID:   "uuid-user-2",
			Namespace:  "ns4",
			TaskName:   "task-finetune-1",
			TaskId:     "tid-run-003",
			TaskType:   types.TaskTypeFinetune,
			ClusterID:  "cluster-1",
			Status:     "Running",
			Image:      "image4",
			RepoIds:    []string{"repo4"},
			RepoType:   "model",
			SubmitTime: dt.Add(3 * time.Hour),
		},
		{
			Username:   "user2",
			UserUUID:   "uuid-user-2",
			Namespace:  "ns5",
			TaskName:   "task-eval-2",
			TaskId:     "tid-fail-001",
			TaskType:   types.TaskTypeEvaluation,
			ClusterID:  "cluster-2",
			Status:     "Failed",
			Image:      "image5",
			RepoIds:    []string{"repo5"},
			RepoType:   "space",
			SubmitTime: dt.Add(4 * time.Hour),
		},
	}

	for _, wf := range workflows {
		_, err := store.CreateWorkFlow(ctx, wf)
		require.Nil(t, err)
	}

	result, err := store.ListRunningWorkflowsByUserUUID(ctx, "uuid-user-1")
	require.Nil(t, err)
	require.Equal(t, 2, len(result))

	result, err = store.ListRunningWorkflowsByUserUUID(ctx, "uuid-user-2")
	require.Nil(t, err)
	require.Equal(t, 1, len(result))
	require.Equal(t, "task-finetune-1", result[0].TaskName)

	result, err = store.ListRunningWorkflowsByUserUUID(ctx, "non-existent-user")
	require.Nil(t, err)
	require.Equal(t, 0, len(result))

	result, err = store.ListRunningWorkflowsByUserUUID(ctx, "uuid-user-1")
	require.Nil(t, err)
	for _, wf := range result {
		require.Equal(t, "Running", string(wf.Status))
	}
}

func TestArgoWorkflowStore_CountByRepoPath(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesArgoWorkflow)
	ctx := context.TODO()

	store := database.NewArgoWorkFlowStoreWithDB(db)

	_, err := store.CreateWorkFlow(ctx, database.ArgoWorkflow{
		Username:   "user",
		UserUUID:   "uuid-1",
		Namespace:  "ns",
		TaskName:   "task1",
		TaskId:     "tid-1",
		TaskType:   types.TaskTypeEvaluation,
		RepoIds:    []string{"models_ns/model1", "models_ns/model2"},
		RepoType:   "model",
		Image:      "img",
		SubmitTime: time.Now(),
	})
	require.Nil(t, err)

	_, err = store.CreateWorkFlow(ctx, database.ArgoWorkflow{
		Username:   "user",
		UserUUID:   "uuid-1",
		Namespace:  "ns",
		TaskName:   "task2",
		TaskId:     "tid-2",
		TaskType:   types.TaskTypeEvaluation,
		RepoIds:    []string{"models_ns/model1"},
		RepoType:   "model",
		Image:      "img",
		SubmitTime: time.Now(),
	})
	require.Nil(t, err)

	_, err = store.CreateWorkFlow(ctx, database.ArgoWorkflow{
		Username:   "user",
		UserUUID:   "uuid-1",
		Namespace:  "ns",
		TaskName:   "task3",
		TaskId:     "tid-3",
		TaskType:   types.TaskTypeEvaluation,
		RepoIds:    []string{"datasets_ns/ds1"},
		RepoType:   "dataset",
		Image:      "img",
		SubmitTime: time.Now(),
	})
	require.Nil(t, err)

	// model1 appears in 2 workflows
	count, err := store.CountByRepoPath(ctx, "models_ns/model1")
	require.Nil(t, err)
	require.Equal(t, 2, count)

	// model2 appears in 1 workflow
	count, err = store.CountByRepoPath(ctx, "models_ns/model2")
	require.Nil(t, err)
	require.Equal(t, 1, count)

	// ds1 appears in 1 workflow
	count, err = store.CountByRepoPath(ctx, "datasets_ns/ds1")
	require.Nil(t, err)
	require.Equal(t, 1, count)

	// non-existent path
	count, err = store.CountByRepoPath(ctx, "nonexistent/path")
	require.Nil(t, err)
	require.Equal(t, 0, count)
}

// sqlFixturesArgoWorkflow shares exact SQL and columns and decodes only the selected test.
var sqlFixturesArgoWorkflow = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectArgoWorkflows_b200057": `SELECT "argo_workflow"."id", "argo_workflow"."username", "argo_workflow"."user_uuid", "argo_workflow"."task_name", "argo_workflow"."task_id", "argo_workflow"."task_type", "argo_workflow"."cluster_id", "argo_workflow"."namespace", "argo_workflow"."repo_ids", "argo_workflow"."repo_type", "argo_workflow"."task_desc", "argo_workflow"."status", "argo_workflow"."reason", "argo_workflow"."image", "argo_workflow"."datasets", "argo_workflow"."resource_id", "argo_workflow"."resource_name", "argo_workflow"."status_update_at", "argo_workflow"."submit_time", "argo_workflow"."start_time", "argo_workflow"."end_time", "argo_workflow"."result_url", "argo_workflow"."download_url", "argo_workflow"."failures_url", "argo_workflow"."cluster_node", "argo_workflow"."queue_name", "argo_workflow"."dag_tasks", "argo_workflow"."deleted_at", "argo_workflow"."repo_revisions", "argo_workflow"."dataset_revisions", "argo_workflow"."framework_config", "argo_workflow"."hardware" FROM "argo_workflows" AS "argo_workflow" WHERE (id = 1)`,
		"selectArgoWorkflows_9a90198": `SELECT "argo_workflow"."id", "argo_workflow"."username", "argo_workflow"."user_uuid", "argo_workflow"."task_name", "argo_workflow"."task_id", "argo_workflow"."task_type", "argo_workflow"."cluster_id", "argo_workflow"."namespace", "argo_workflow"."repo_ids", "argo_workflow"."repo_type", "argo_workflow"."task_desc", "argo_workflow"."status", "argo_workflow"."reason", "argo_workflow"."image", "argo_workflow"."datasets", "argo_workflow"."resource_id", "argo_workflow"."resource_name", "argo_workflow"."status_update_at", "argo_workflow"."submit_time", "argo_workflow"."start_time", "argo_workflow"."end_time", "argo_workflow"."result_url", "argo_workflow"."download_url", "argo_workflow"."failures_url", "argo_workflow"."cluster_node", "argo_workflow"."queue_name", "argo_workflow"."dag_tasks", "argo_workflow"."deleted_at", "argo_workflow"."repo_revisions", "argo_workflow"."dataset_revisions", "argo_workflow"."framework_config", "argo_workflow"."hardware" FROM "argo_workflows" AS "argo_workflow" WHERE (task_id='tid-del-001') AND "argo_workflow"."deleted_at" IS NULL`,
		"selectArgoWorkflows_3983098": `SELECT count(*) FROM "argo_workflows" AS "argo_workflow"`,
		"selectArgoWorkflows_ffd8475": `SELECT "argo_workflow"."id", "argo_workflow"."username", "argo_workflow"."user_uuid", "argo_workflow"."task_name", "argo_workflow"."task_id", "argo_workflow"."task_type", "argo_workflow"."cluster_id", "argo_workflow"."namespace", "argo_workflow"."repo_ids", "argo_workflow"."repo_type", "argo_workflow"."task_desc", "argo_workflow"."status", "argo_workflow"."reason", "argo_workflow"."image", "argo_workflow"."datasets", "argo_workflow"."resource_id", "argo_workflow"."resource_name", "argo_workflow"."status_update_at", "argo_workflow"."submit_time", "argo_workflow"."start_time", "argo_workflow"."end_time", "argo_workflow"."result_url", "argo_workflow"."download_url", "argo_workflow"."failures_url", "argo_workflow"."cluster_node", "argo_workflow"."queue_name", "argo_workflow"."dag_tasks", "argo_workflow"."deleted_at", "argo_workflow"."repo_revisions", "argo_workflow"."dataset_revisions", "argo_workflow"."framework_config", "argo_workflow"."hardware" FROM "argo_workflows" AS "argo_workflow" ORDER BY "id" DESC LIMIT 10`,
		"selectArgoWorkflows_a983671": `SELECT "argo_workflow"."id", "argo_workflow"."username", "argo_workflow"."user_uuid", "argo_workflow"."task_name", "argo_workflow"."task_id", "argo_workflow"."task_type", "argo_workflow"."cluster_id", "argo_workflow"."namespace", "argo_workflow"."repo_ids", "argo_workflow"."repo_type", "argo_workflow"."task_desc", "argo_workflow"."status", "argo_workflow"."reason", "argo_workflow"."image", "argo_workflow"."datasets", "argo_workflow"."resource_id", "argo_workflow"."resource_name", "argo_workflow"."status_update_at", "argo_workflow"."submit_time", "argo_workflow"."start_time", "argo_workflow"."end_time", "argo_workflow"."result_url", "argo_workflow"."download_url", "argo_workflow"."failures_url", "argo_workflow"."cluster_node", "argo_workflow"."queue_name", "argo_workflow"."dag_tasks", "argo_workflow"."deleted_at", "argo_workflow"."repo_revisions", "argo_workflow"."dataset_revisions", "argo_workflow"."framework_config", "argo_workflow"."hardware" FROM "argo_workflows" AS "argo_workflow" WHERE (user_uuid = 'uuid-user-1') AND (status in ('Running', 'Pending')) AND "argo_workflow"."deleted_at" IS NULL`,
		"selectArgoWorkflows_0038502": `SELECT "argo_workflow"."id", "argo_workflow"."username", "argo_workflow"."user_uuid", "argo_workflow"."task_name", "argo_workflow"."task_id", "argo_workflow"."task_type", "argo_workflow"."cluster_id", "argo_workflow"."namespace", "argo_workflow"."repo_ids", "argo_workflow"."repo_type", "argo_workflow"."task_desc", "argo_workflow"."status", "argo_workflow"."reason", "argo_workflow"."image", "argo_workflow"."datasets", "argo_workflow"."resource_id", "argo_workflow"."resource_name", "argo_workflow"."status_update_at", "argo_workflow"."submit_time", "argo_workflow"."start_time", "argo_workflow"."end_time", "argo_workflow"."result_url", "argo_workflow"."download_url", "argo_workflow"."failures_url", "argo_workflow"."cluster_node", "argo_workflow"."queue_name", "argo_workflow"."dag_tasks", "argo_workflow"."deleted_at", "argo_workflow"."repo_revisions", "argo_workflow"."dataset_revisions", "argo_workflow"."framework_config", "argo_workflow"."hardware" FROM "argo_workflows" AS "argo_workflow" ORDER BY "submit_time" DESC LIMIT 10`,
	},
	Columns: map[string][]string{
		"argoWorkflowsFields_fe19eb1": {"id", "resource_id", "status_update_at", "start_time", "end_time", "deleted_at", "repo_revisions", "dataset_revisions", "framework_config", "hardware"},
		"argoWorkflowsFields_7ad1e1b": {"id", "username", "user_uuid", "task_name", "task_id", "task_type", "cluster_id", "namespace", "repo_ids", "repo_type", "task_desc", "status", "reason", "image", "datasets", "resource_id", "resource_name", "status_update_at", "submit_time", "start_time", "end_time", "result_url", "download_url", "failures_url", "cluster_node", "queue_name", "dag_tasks", "deleted_at", "repo_revisions", "dataset_revisions", "framework_config", "hardware"},
		"argoWorkflowsFields_ec871f3": {"id", "username", "user_uuid", "task_name", "task_id", "task_type", "cluster_id", "namespace", "repo_ids", "repo_type", "task_desc", "status", "image", "datasets", "resource_id", "resource_name", "status_update_at", "submit_time", "start_time", "end_time", "result_url", "download_url", "failures_url", "cluster_node", "queue_name", "dag_tasks", "deleted_at", "repo_revisions", "dataset_revisions", "framework_config", "hardware"},
	},
	Tests: map[string]map[string]string{
		"TestArgoWorkflowStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user', '', 'task', 'tid', 'evaluation', '', 'ns', 'null', '', '', '', '', '', 'null', DEFAULT, '', DEFAULT, '2022-01-01 01:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[1,null,{"time":"2026-11-04T17:38:13.751616Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_name='task') AND \"argo_workflow\".\"deleted_at\" IS NULL","rows":[[1,"user","","task","tid","evaluation","","ns",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.751616Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"tx":"begin"},
{"sql":"UPDATE \"argo_workflows\" AS \"argo_workflow\" SET \"username\" = 'user', \"user_uuid\" = '', \"task_name\" = 'task-new', \"task_id\" = 'tid', \"task_type\" = 'evaluation', \"cluster_id\" = '', \"namespace\" = 'ns', \"repo_ids\" = 'null', \"repo_type\" = '', \"task_desc\" = '', \"status\" = '', \"reason\" = '', \"image\" = '', \"datasets\" = 'null', \"resource_id\" = NULL, \"resource_name\" = '', \"status_update_at\" = '{{timestamp}}', \"submit_time\" = '2022-01-01 01:01:00+00:00', \"start_time\" = NULL, \"end_time\" = NULL, \"result_url\" = '', \"download_url\" = '', \"failures_url\" = '', \"cluster_node\" = '', \"queue_name\" = '', \"dag_tasks\" = '', \"deleted_at\" = NULL, \"repo_revisions\" = NULL, \"dataset_revisions\" = NULL, \"framework_config\" = NULL, \"hardware\" = NULL WHERE \"argo_workflow\".\"deleted_at\" IS NULL AND (\"argo_workflow\".\"id\" = 1)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_id='tid') AND \"argo_workflow\".\"deleted_at\" IS NULL","rows":[[1,"user","","task-new","tid","evaluation","","ns",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.751616Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"rows":[[1,"user","","task-new","tid","evaluation","","ns",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.751616Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null]],"sql_ref":"selectArgoWorkflows_b200057","columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_id = 'tid')","rows":[[1,"user","","task-new","tid","evaluation","","ns",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.751616Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user', '', 'task2', 'tid2', 'evaluation', '', 'ns', 'null', '', '', '', '', '', 'null', DEFAULT, '', DEFAULT, '2021-12-31 20:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[2,null,{"time":"2026-11-04T17:38:13.751616Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (username = 'user') AND (task_type = 'evaluation') AND \"argo_workflow\".\"deleted_at\" IS NULL ORDER BY \"submit_time\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_ec871f3","rows":[
  [1,"user","","task-new","tid","evaluation","","ns",{"text":"null"},"","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.751616Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [2,"user","","task2","tid2","evaluation","","ns",{"text":"null"},"","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.751616Z"},{"time":"2021-12-31T20:01:00Z"},null,null,"","","","","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (username = 'user') AND (task_type = 'evaluation') AND \"argo_workflow\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[2]]},
{"tx":"begin"},
{"sql":"update argo_workflows set status='Canceled' where id=1 and status in ('', 'Running', 'Pending')","affected":1},
{"sql":"UPDATE \"argo_workflows\" AS \"argo_workflow\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 1) AND \"argo_workflow\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"rows":[[1,"user","","task-new","tid","evaluation","","ns",{"text":"null"},"","","Canceled","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.751616Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",{"time":"2026-11-04T17:38:13.756541Z"},null,null,null,null]],"sql_ref":"selectArgoWorkflows_b200057","columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user', '', 'claw-task', 'claw-tid', 'claw_eval', '', 'ns', 'null', '', '', '', '', '', 'null', DEFAULT, '', DEFAULT, '2022-01-01 00:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[3,null,{"time":"2026-11-04T17:38:13.751616Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (username = 'user') AND (task_type IN ('evaluation', 'claw_eval')) AND \"argo_workflow\".\"deleted_at\" IS NULL ORDER BY \"submit_time\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_ec871f3","rows":[
  [3,"user","","claw-task","claw-tid","claw_eval","","ns",{"text":"null"},"","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.751616Z"},{"time":"2022-01-01T00:01:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [2,"user","","task2","tid2","evaluation","","ns",{"text":"null"},"","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.751616Z"},{"time":"2021-12-31T20:01:00Z"},null,null,"","","","","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (username = 'user') AND (task_type IN ('evaluation', 'claw_eval')) AND \"argo_workflow\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[2]]}
]`,
		},
		"TestArgoWorkflowStore_DeleteWorkFlow": {
			"default": `[
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user-del-1', '', 'task-running', 'tid-del-001', 'evaluation', 'cluster-1', 'ns-del', 'null', '', '', 'Running', '', '', 'null', DEFAULT, '', DEFAULT, '2022-01-01 01:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[4,null,{"time":"2026-11-04T17:38:13.7897Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"rows":[[4,"user-del-1","","task-running","tid-del-001","evaluation","cluster-1","ns-del",{"text":"null"},"","","Running","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.7897Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null]],"sql_ref":"selectArgoWorkflows_9a90198","columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"tx":"begin"},
{"sql":"update argo_workflows set status='Canceled' where id=4 and status in ('', 'Running', 'Pending')","affected":1},
{"sql":"UPDATE \"argo_workflows\" AS \"argo_workflow\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 4) AND \"argo_workflow\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (id = 4)","rows":[[4,"user-del-1","","task-running","tid-del-001","evaluation","cluster-1","ns-del",{"text":"null"},"","","Canceled","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.7897Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",{"time":"2026-11-04T17:38:13.792293Z"},null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"sql_ref":"selectArgoWorkflows_9a90198","columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user-del-2', '', 'task-pending', 'tid-del-002', 'evaluation', 'cluster-1', 'ns-del', 'null', '', '', 'Pending', '', '', 'null', DEFAULT, '', DEFAULT, '2022-01-01 01:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[5,null,{"time":"2026-11-04T17:38:13.7897Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_id='tid-del-002') AND \"argo_workflow\".\"deleted_at\" IS NULL","rows":[[5,"user-del-2","","task-pending","tid-del-002","evaluation","cluster-1","ns-del",{"text":"null"},"","","Pending","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.7897Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"tx":"begin"},
{"sql":"update argo_workflows set status='Canceled' where id=5 and status in ('', 'Running', 'Pending')","affected":1},
{"sql":"UPDATE \"argo_workflows\" AS \"argo_workflow\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 5) AND \"argo_workflow\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (id = 5)","rows":[[5,"user-del-2","","task-pending","tid-del-002","evaluation","cluster-1","ns-del",{"text":"null"},"","","Canceled","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.7897Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",{"time":"2026-11-04T17:38:13.794052Z"},null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user-del-3', '', 'task-succeeded', 'tid-del-003', 'evaluation', 'cluster-1', 'ns-del', 'null', '', '', 'Succeeded', '', '', 'null', DEFAULT, '', DEFAULT, '2022-01-01 01:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[6,null,{"time":"2026-11-04T17:38:13.7897Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_id='tid-del-003') AND \"argo_workflow\".\"deleted_at\" IS NULL","rows":[[6,"user-del-3","","task-succeeded","tid-del-003","evaluation","cluster-1","ns-del",{"text":"null"},"","","Succeeded","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.7897Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"tx":"begin"},
{"sql":"update argo_workflows set status='Canceled' where id=6 and status in ('', 'Running', 'Pending')","affected":0},
{"sql":"UPDATE \"argo_workflows\" AS \"argo_workflow\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 6) AND \"argo_workflow\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (id = 6)","rows":[[6,"user-del-3","","task-succeeded","tid-del-003","evaluation","cluster-1","ns-del",{"text":"null"},"","","Succeeded","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.7897Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",{"time":"2026-11-04T17:38:13.795553Z"},null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user-del-4', '', 'task-failed', 'tid-del-004', 'evaluation', 'cluster-1', 'ns-del', 'null', '', '', 'Failed', '', '', 'null', DEFAULT, '', DEFAULT, '2022-01-01 01:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[7,null,{"time":"2026-11-04T17:38:13.7897Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_id='tid-del-004') AND \"argo_workflow\".\"deleted_at\" IS NULL","rows":[[7,"user-del-4","","task-failed","tid-del-004","evaluation","cluster-1","ns-del",{"text":"null"},"","","Failed","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.7897Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"tx":"begin"},
{"sql":"update argo_workflows set status='Canceled' where id=7 and status in ('', 'Running', 'Pending')","affected":0},
{"sql":"UPDATE \"argo_workflows\" AS \"argo_workflow\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 7) AND \"argo_workflow\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (id = 7)","rows":[[7,"user-del-4","","task-failed","tid-del-004","evaluation","cluster-1","ns-del",{"text":"null"},"","","Failed","","",{"text":"null"},null,"",{"time":"2026-11-04T17:38:13.7897Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",{"time":"2026-11-04T17:38:13.797079Z"},null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"tx":"begin"},
{"sql":"update argo_workflows set status='Canceled' where id=99999 and status in ('', 'Running', 'Pending')","affected":0},
{"sql":"UPDATE \"argo_workflows\" AS \"argo_workflow\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 99999) AND \"argo_workflow\".\"deleted_at\" IS NULL","affected":0},
{"tx":"commit"}
]`,
		},
		"TestArgoWorkflowStore_CountByRepoPath": {
			"default": `[
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user', 'uuid-1', 'task1', 'tid-1', 'evaluation', '', 'ns', '[\"models_ns/model1\",\"models_ns/model2\"]', 'model', '', '', '', 'img', 'null', DEFAULT, '', DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[16,null,{"time":"2026-11-04T17:18:40.956637Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user', 'uuid-1', 'task2', 'tid-2', 'evaluation', '', 'ns', '[\"models_ns/model1\"]', 'model', '', '', '', 'img', 'null', DEFAULT, '', DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[17,null,{"time":"2026-11-04T17:18:40.956637Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user', 'uuid-1', 'task3', 'tid-3', 'evaluation', '', 'ns', '[\"datasets_ns/ds1\"]', 'dataset', '', '', '', 'img', 'null', DEFAULT, '', DEFAULT, '{{timestamp}}', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[18,null,{"time":"2026-11-04T17:18:40.956637Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (repo_ids @> jsonb_build_array('models_ns/model1')) AND \"argo_workflow\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[2]]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (repo_ids @> jsonb_build_array('models_ns/model2')) AND \"argo_workflow\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (repo_ids @> jsonb_build_array('datasets_ns/ds1')) AND \"argo_workflow\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (repo_ids @> jsonb_build_array('nonexistent/path')) AND \"argo_workflow\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]}
]`,
		},
		"TestArgoWorkflowStore_CreateWorkFlow_Conflict": {
			"default": `[
{"sql":"INSERT INTO \"argo_workflows\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user', '', 'task', 'conflict-tid', 'evaluation', '', 'ns', 'null', '', '', '', '', '', 'null', DEFAULT, '', DEFAULT, '2022-01-01 01:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[1,null,{"time":"2026-11-04T17:18:40.835847Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (1, 'user', '', 'duplicate-task', 'conflict-tid', 'evaluation', '', 'ns', 'null', '', '', '', '', '', 'null', DEFAULT, '', '{{timestamp}}', '2022-01-01 01:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"resource_id\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","columns":["resource_id","start_time","end_time","deleted_at","repo_revisions","dataset_revisions","framework_config","hardware"]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_id = 'conflict-tid')","rows":[[1,"user","","task","conflict-tid","evaluation","","ns",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.835847Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_id = 'conflict-tid') AND \"argo_workflow\".\"deleted_at\" IS NULL","rows":[[1,"user","","task","conflict-tid","evaluation","","ns",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.835847Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"}
]`,
		},
		"TestArgoWorkflowStore_GetClusterWorkflows": {
			"default": `[
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user1', 'uuid1', 'task-alpha', 'tid-001', 'evaluation', 'cluster-1', 'ns1', '[\"repo1\"]', 'model', '', 'Running', '', 'image1', 'null', DEFAULT, 'gpu-small', DEFAULT, '2022-01-01 01:01:00+00:00', DEFAULT, DEFAULT, '', '', '', 'node-1,node-2', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[2,null,{"time":"2026-11-04T17:18:40.863884Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user2', 'uuid2', 'task-beta', 'tid-002', 'training', 'cluster-1', 'ns2', '[\"repo2\"]', 'dataset', '', 'Succeeded', '', 'image2', 'null', DEFAULT, 'gpu-large', DEFAULT, '2022-01-01 02:01:00+00:00', DEFAULT, DEFAULT, '', '', '', 'node-2,node-3', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[3,null,{"time":"2026-11-04T17:18:40.863884Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'test-user', 'uuid3', 'task-gamma', 'tid-003', 'finetune', 'cluster-2', 'ns3', '[\"repo3\"]', 'model', '', 'Running', '', 'image3', 'null', DEFAULT, 'gpu-small', DEFAULT, '2022-01-01 03:01:00+00:00', DEFAULT, DEFAULT, '', '', '', 'node-1', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[4,null,{"time":"2026-11-04T17:18:40.863884Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user1', 'uuid4', 'search-task', 'tid-004', 'comparison', 'cluster-1', 'ns4', '[\"repo4\"]', 'space', '', 'Failed', '', 'image4', 'null', DEFAULT, 'cpu-small', DEFAULT, '2022-01-01 04:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[5,null,{"time":"2026-11-04T17:18:40.863884Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectArgoWorkflows_3983098"},
{"sql_ref":"selectArgoWorkflows_ffd8475","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [5,"user1","uuid4","search-task","tid-004","comparison","cluster-1","ns4",{"text":"[\"repo4\"]"},"space","","Failed","","image4",{"text":"null"},null,"cpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T04:01:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [4,"test-user","uuid3","task-gamma","tid-003","finetune","cluster-2","ns3",{"text":"[\"repo3\"]"},"model","","Running","","image3",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T03:01:00Z"},null,null,"","","","node-1","","",null,null,null,null,null],
  [3,"user2","uuid2","task-beta","tid-002","training","cluster-1","ns2",{"text":"[\"repo2\"]"},"dataset","","Succeeded","","image2",{"text":"null"},null,"gpu-large",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T02:01:00Z"},null,null,"","","","node-2,node-3","","",null,null,null,null,null],
  [2,"user1","uuid1","task-alpha","tid-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","node-1,node-2","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (cluster_id = 'cluster-1')","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (cluster_id = 'cluster-1') ORDER BY \"id\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [5,"user1","uuid4","search-task","tid-004","comparison","cluster-1","ns4",{"text":"[\"repo4\"]"},"space","","Failed","","image4",{"text":"null"},null,"cpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T04:01:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [3,"user2","uuid2","task-beta","tid-002","training","cluster-1","ns2",{"text":"[\"repo2\"]"},"dataset","","Succeeded","","image2",{"text":"null"},null,"gpu-large",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T02:01:00Z"},null,null,"","","","node-2,node-3","","",null,null,null,null,null],
  [2,"user1","uuid1","task-alpha","tid-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","node-1,node-2","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE ('node-1' = ANY(STRING_TO_ARRAY(COALESCE(cluster_node, ''), ',')))","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE ('node-1' = ANY(STRING_TO_ARRAY(COALESCE(cluster_node, ''), ','))) ORDER BY \"id\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [4,"test-user","uuid3","task-gamma","tid-003","finetune","cluster-2","ns3",{"text":"[\"repo3\"]"},"model","","Running","","image3",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T03:01:00Z"},null,null,"","","","node-1","","",null,null,null,null,null],
  [2,"user1","uuid1","task-alpha","tid-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","node-1,node-2","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (status = 'Running')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (status = 'Running') ORDER BY \"id\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [4,"test-user","uuid3","task-gamma","tid-003","finetune","cluster-2","ns3",{"text":"[\"repo3\"]"},"model","","Running","","image3",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T03:01:00Z"},null,null,"","","","node-1","","",null,null,null,null,null],
  [2,"user1","uuid1","task-alpha","tid-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","node-1,node-2","","",null,null,null,null,null]
]},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectArgoWorkflows_3983098"},
{"sql_ref":"selectArgoWorkflows_ffd8475","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [5,"user1","uuid4","search-task","tid-004","comparison","cluster-1","ns4",{"text":"[\"repo4\"]"},"space","","Failed","","image4",{"text":"null"},null,"cpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T04:01:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [4,"test-user","uuid3","task-gamma","tid-003","finetune","cluster-2","ns3",{"text":"[\"repo3\"]"},"model","","Running","","image3",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T03:01:00Z"},null,null,"","","","node-1","","",null,null,null,null,null],
  [3,"user2","uuid2","task-beta","tid-002","training","cluster-1","ns2",{"text":"[\"repo2\"]"},"dataset","","Succeeded","","image2",{"text":"null"},null,"gpu-large",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T02:01:00Z"},null,null,"","","","node-2,node-3","","",null,null,null,null,null],
  [2,"user1","uuid1","task-alpha","tid-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","node-1,node-2","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_name LIKE '%alpha%' OR username LIKE '%alpha%')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_name LIKE '%alpha%' OR username LIKE '%alpha%') ORDER BY \"id\" DESC LIMIT 10","rows":[[2,"user1","uuid1","task-alpha","tid-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","node-1,node-2","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_name LIKE '%user1%' OR username LIKE '%user1%')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (task_name LIKE '%user1%' OR username LIKE '%user1%') ORDER BY \"id\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [5,"user1","uuid4","search-task","tid-004","comparison","cluster-1","ns4",{"text":"[\"repo4\"]"},"space","","Failed","","image4",{"text":"null"},null,"cpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T04:01:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [2,"user1","uuid1","task-alpha","tid-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","node-1,node-2","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (cluster_id = 'cluster-1') AND (status = 'Running')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (cluster_id = 'cluster-1') AND (status = 'Running') ORDER BY \"id\" DESC LIMIT 10","rows":[[2,"user1","uuid1","task-alpha","tid-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","node-1,node-2","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectArgoWorkflows_3983098"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" ORDER BY \"id\" DESC LIMIT 2","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [5,"user1","uuid4","search-task","tid-004","comparison","cluster-1","ns4",{"text":"[\"repo4\"]"},"space","","Failed","","image4",{"text":"null"},null,"cpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T04:01:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [4,"test-user","uuid3","task-gamma","tid-003","finetune","cluster-2","ns3",{"text":"[\"repo3\"]"},"model","","Running","","image3",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T03:01:00Z"},null,null,"","","","node-1","","",null,null,null,null,null]
]},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectArgoWorkflows_3983098"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" ORDER BY \"id\" DESC LIMIT 2 OFFSET 2","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [3,"user2","uuid2","task-beta","tid-002","training","cluster-1","ns2",{"text":"[\"repo2\"]"},"dataset","","Succeeded","","image2",{"text":"null"},null,"gpu-large",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T02:01:00Z"},null,null,"","","","node-2,node-3","","",null,null,null,null,null],
  [2,"user1","uuid1","task-alpha","tid-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","node-1,node-2","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (cluster_id = 'non-existent-cluster')","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (cluster_id = 'non-existent-cluster') ORDER BY \"id\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"columns":["count"],"rows":[[4]],"sql_ref":"selectArgoWorkflows_3983098"},
{"sql_ref":"selectArgoWorkflows_ffd8475","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [5,"user1","uuid4","search-task","tid-004","comparison","cluster-1","ns4",{"text":"[\"repo4\"]"},"space","","Failed","","image4",{"text":"null"},null,"cpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T04:01:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [4,"test-user","uuid3","task-gamma","tid-003","finetune","cluster-2","ns3",{"text":"[\"repo3\"]"},"model","","Running","","image3",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T03:01:00Z"},null,null,"","","","node-1","","",null,null,null,null,null],
  [3,"user2","uuid2","task-beta","tid-002","training","cluster-1","ns2",{"text":"[\"repo2\"]"},"dataset","","Succeeded","","image2",{"text":"null"},null,"gpu-large",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T02:01:00Z"},null,null,"","","","node-2,node-3","","",null,null,null,null,null],
  [2,"user1","uuid1","task-alpha","tid-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"gpu-small",{"time":"2026-11-04T17:18:40.863884Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","node-1,node-2","","",null,null,null,null,null]
]}
]`,
		},
		"TestArgoWorkflowStore_ListRunningWorkflowsByUserUUID": {
			"default": `[
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user1', 'uuid-user-1', 'task-eval-1', 'tid-run-001', 'evaluation', 'cluster-1', 'ns1', '[\"repo1\"]', 'model', '', 'Running', '', 'image1', 'null', DEFAULT, '', DEFAULT, '2022-01-01 01:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[11,null,{"time":"2026-11-04T17:18:40.926257Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user1', 'uuid-user-1', 'task-train-1', 'tid-run-002', 'training', 'cluster-1', 'ns2', '[\"repo2\"]', 'dataset', '', 'Running', '', 'image2', 'null', DEFAULT, '', DEFAULT, '2022-01-01 02:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[12,null,{"time":"2026-11-04T17:18:40.926257Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user1', 'uuid-user-1', 'task-eval-stopped', 'tid-stop-001', 'evaluation', 'cluster-2', 'ns3', '[\"repo3\"]', 'model', '', 'Succeeded', '', 'image3', 'null', DEFAULT, '', DEFAULT, '2022-01-01 03:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[13,null,{"time":"2026-11-04T17:18:40.926257Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user2', 'uuid-user-2', 'task-finetune-1', 'tid-run-003', 'finetune', 'cluster-1', 'ns4', '[\"repo4\"]', 'model', '', 'Running', '', 'image4', 'null', DEFAULT, '', DEFAULT, '2022-01-01 04:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[14,null,{"time":"2026-11-04T17:18:40.926257Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user2', 'uuid-user-2', 'task-eval-2', 'tid-fail-001', 'evaluation', 'cluster-2', 'ns5', '[\"repo5\"]', 'space', '', 'Failed', '', 'image5', 'null', DEFAULT, '', DEFAULT, '2022-01-01 05:01:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[15,null,{"time":"2026-11-04T17:18:40.926257Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql_ref":"selectArgoWorkflows_a983671","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [11,"user1","uuid-user-1","task-eval-1","tid-run-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.926257Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [12,"user1","uuid-user-1","task-train-1","tid-run-002","training","cluster-1","ns2",{"text":"[\"repo2\"]"},"dataset","","Running","","image2",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.926257Z"},{"time":"2022-01-01T02:01:00Z"},null,null,"","","","","","",null,null,null,null,null]
]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (user_uuid = 'uuid-user-2') AND (status in ('Running', 'Pending')) AND \"argo_workflow\".\"deleted_at\" IS NULL","rows":[[14,"user2","uuid-user-2","task-finetune-1","tid-run-003","finetune","cluster-1","ns4",{"text":"[\"repo4\"]"},"model","","Running","","image4",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.926257Z"},{"time":"2022-01-01T04:01:00Z"},null,null,"","","","","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (user_uuid = 'non-existent-user') AND (status in ('Running', 'Pending')) AND \"argo_workflow\".\"deleted_at\" IS NULL","columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"sql_ref":"selectArgoWorkflows_a983671","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [11,"user1","uuid-user-1","task-eval-1","tid-run-001","evaluation","cluster-1","ns1",{"text":"[\"repo1\"]"},"model","","Running","","image1",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.926257Z"},{"time":"2022-01-01T01:01:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [12,"user1","uuid-user-1","task-train-1","tid-run-002","training","cluster-1","ns2",{"text":"[\"repo2\"]"},"dataset","","Running","","image2",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.926257Z"},{"time":"2022-01-01T02:01:00Z"},null,null,"","","","","","",null,null,null,null,null]
]}
]`,
		},
		"TestArgoWorkflowStore_ListWorkflowsByTimeRange": {
			"default": `[
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user1', '', 'task-1', 'tid-time-001', 'evaluation', 'cluster-1', 'ns1', 'null', '', '', '', '', '', 'null', DEFAULT, '', DEFAULT, '2024-01-13 10:00:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[6,null,{"time":"2026-11-04T17:18:40.895263Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user2', '', 'task-2', 'tid-time-002', 'training', 'cluster-1', 'ns2', 'null', '', '', '', '', '', 'null', DEFAULT, '', DEFAULT, '2024-01-14 10:00:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[7,null,{"time":"2026-11-04T17:18:40.895263Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user1', '', 'task-3', 'tid-time-003', 'evaluation', 'cluster-2', 'ns3', 'null', '', '', '', '', '', 'null', DEFAULT, '', DEFAULT, '2024-01-15 10:00:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[8,null,{"time":"2026-11-04T17:18:40.895263Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user3', '', 'task-4', 'tid-time-004', 'finetune', 'cluster-1', 'ns4', 'null', '', '', '', '', '', 'null', DEFAULT, '', DEFAULT, '2024-01-16 10:00:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[9,null,{"time":"2026-11-04T17:18:40.895263Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"sql":"INSERT INTO \"argo_workflows\" AS \"argo_workflow\" (\"id\", \"username\", \"user_uuid\", \"task_name\", \"task_id\", \"task_type\", \"cluster_id\", \"namespace\", \"repo_ids\", \"repo_type\", \"task_desc\", \"status\", \"reason\", \"image\", \"datasets\", \"resource_id\", \"resource_name\", \"status_update_at\", \"submit_time\", \"start_time\", \"end_time\", \"result_url\", \"download_url\", \"failures_url\", \"cluster_node\", \"queue_name\", \"dag_tasks\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\") VALUES (DEFAULT, 'user2', '', 'task-5', 'tid-time-005', 'comparison', 'cluster-2', 'ns5', 'null', '', '', '', '', '', 'null', DEFAULT, '', DEFAULT, '2024-01-17 10:00:00+00:00', DEFAULT, DEFAULT, '', '', '', '', '', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (task_id) DO NOTHING RETURNING \"id\", \"resource_id\", \"status_update_at\", \"start_time\", \"end_time\", \"deleted_at\", \"repo_revisions\", \"dataset_revisions\", \"framework_config\", \"hardware\"","rows":[[10,null,{"time":"2026-11-04T17:18:40.895263Z"},null,null,null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_fe19eb1"},
{"columns":["count"],"rows":[[5]],"sql_ref":"selectArgoWorkflows_3983098"},
{"sql_ref":"selectArgoWorkflows_0038502","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [10,"user2","","task-5","tid-time-005","comparison","cluster-2","ns5",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-17T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [9,"user3","","task-4","tid-time-004","finetune","cluster-1","ns4",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-16T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [8,"user1","","task-3","tid-time-003","evaluation","cluster-2","ns3",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-15T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [7,"user2","","task-2","tid-time-002","training","cluster-1","ns2",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-14T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [6,"user1","","task-1","tid-time-001","evaluation","cluster-1","ns1",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-13T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time >= '2024-01-14 22:00:00+00:00')","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time >= '2024-01-14 22:00:00+00:00') ORDER BY \"submit_time\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [10,"user2","","task-5","tid-time-005","comparison","cluster-2","ns5",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-17T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [9,"user3","","task-4","tid-time-004","finetune","cluster-1","ns4",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-16T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [8,"user1","","task-3","tid-time-003","evaluation","cluster-2","ns3",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-15T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time <= '2024-01-15 22:00:00+00:00')","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time <= '2024-01-15 22:00:00+00:00') ORDER BY \"submit_time\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [8,"user1","","task-3","tid-time-003","evaluation","cluster-2","ns3",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-15T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [7,"user2","","task-2","tid-time-002","training","cluster-1","ns2",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-14T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [6,"user1","","task-1","tid-time-001","evaluation","cluster-1","ns1",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-13T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time >= '2024-01-14 22:00:00+00:00') AND (submit_time <= '2024-01-16 22:00:00+00:00')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time >= '2024-01-14 22:00:00+00:00') AND (submit_time <= '2024-01-16 22:00:00+00:00') ORDER BY \"submit_time\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [9,"user3","","task-4","tid-time-004","finetune","cluster-1","ns4",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-16T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [8,"user1","","task-3","tid-time-003","evaluation","cluster-2","ns3",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-15T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time >= '2024-01-19 14:00:00+00:00') AND (submit_time <= '2024-01-23 18:00:00+00:00')","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time >= '2024-01-19 14:00:00+00:00') AND (submit_time <= '2024-01-23 18:00:00+00:00') ORDER BY \"submit_time\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"columns":["count"],"rows":[[5]],"sql_ref":"selectArgoWorkflows_3983098"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" ORDER BY \"submit_time\" DESC LIMIT 2","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [10,"user2","","task-5","tid-time-005","comparison","cluster-2","ns5",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-17T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [9,"user3","","task-4","tid-time-004","finetune","cluster-1","ns4",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-16T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null]
]},
{"columns":["count"],"rows":[[5]],"sql_ref":"selectArgoWorkflows_3983098"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" ORDER BY \"submit_time\" DESC LIMIT 2 OFFSET 2","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [8,"user1","","task-3","tid-time-003","evaluation","cluster-2","ns3",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-15T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [7,"user2","","task-2","tid-time-002","training","cluster-1","ns2",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-14T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null]
]},
{"columns":["count"],"rows":[[5]],"sql_ref":"selectArgoWorkflows_3983098"},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" ORDER BY \"submit_time\" DESC LIMIT 2 OFFSET 4","rows":[[6,"user1","","task-1","tid-time-001","evaluation","cluster-1","ns1",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-13T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null]],"columns_ref":"argoWorkflowsFields_7ad1e1b"},
{"columns":["count"],"rows":[[5]],"sql_ref":"selectArgoWorkflows_3983098"},
{"sql_ref":"selectArgoWorkflows_0038502","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [10,"user2","","task-5","tid-time-005","comparison","cluster-2","ns5",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-17T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [9,"user3","","task-4","tid-time-004","finetune","cluster-1","ns4",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-16T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [8,"user1","","task-3","tid-time-003","evaluation","cluster-2","ns3",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-15T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [7,"user2","","task-2","tid-time-002","training","cluster-1","ns2",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-14T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [6,"user1","","task-1","tid-time-001","evaluation","cluster-1","ns1",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-13T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time >= '2024-01-14 10:00:00+00:00')","columns":["count"],"rows":[[4]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time >= '2024-01-14 10:00:00+00:00') ORDER BY \"submit_time\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [10,"user2","","task-5","tid-time-005","comparison","cluster-2","ns5",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-17T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [9,"user3","","task-4","tid-time-004","finetune","cluster-1","ns4",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-16T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [8,"user1","","task-3","tid-time-003","evaluation","cluster-2","ns3",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-15T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [7,"user2","","task-2","tid-time-002","training","cluster-1","ns2",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-14T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null]
]},
{"sql":"SELECT count(*) FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time <= '2024-01-16 10:00:00+00:00')","columns":["count"],"rows":[[4]]},
{"sql":"SELECT \"argo_workflow\".\"id\", \"argo_workflow\".\"username\", \"argo_workflow\".\"user_uuid\", \"argo_workflow\".\"task_name\", \"argo_workflow\".\"task_id\", \"argo_workflow\".\"task_type\", \"argo_workflow\".\"cluster_id\", \"argo_workflow\".\"namespace\", \"argo_workflow\".\"repo_ids\", \"argo_workflow\".\"repo_type\", \"argo_workflow\".\"task_desc\", \"argo_workflow\".\"status\", \"argo_workflow\".\"reason\", \"argo_workflow\".\"image\", \"argo_workflow\".\"datasets\", \"argo_workflow\".\"resource_id\", \"argo_workflow\".\"resource_name\", \"argo_workflow\".\"status_update_at\", \"argo_workflow\".\"submit_time\", \"argo_workflow\".\"start_time\", \"argo_workflow\".\"end_time\", \"argo_workflow\".\"result_url\", \"argo_workflow\".\"download_url\", \"argo_workflow\".\"failures_url\", \"argo_workflow\".\"cluster_node\", \"argo_workflow\".\"queue_name\", \"argo_workflow\".\"dag_tasks\", \"argo_workflow\".\"deleted_at\", \"argo_workflow\".\"repo_revisions\", \"argo_workflow\".\"dataset_revisions\", \"argo_workflow\".\"framework_config\", \"argo_workflow\".\"hardware\" FROM \"argo_workflows\" AS \"argo_workflow\" WHERE (submit_time <= '2024-01-16 10:00:00+00:00') ORDER BY \"submit_time\" DESC LIMIT 10","columns_ref":"argoWorkflowsFields_7ad1e1b","rows":[
  [9,"user3","","task-4","tid-time-004","finetune","cluster-1","ns4",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-16T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [8,"user1","","task-3","tid-time-003","evaluation","cluster-2","ns3",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-15T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [7,"user2","","task-2","tid-time-002","training","cluster-1","ns2",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-14T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null],
  [6,"user1","","task-1","tid-time-001","evaluation","cluster-1","ns1",{"text":"null"},"","","","","",{"text":"null"},null,"",{"time":"2026-11-04T17:18:40.895263Z"},{"time":"2024-01-13T10:00:00Z"},null,null,"","","","","","",null,null,null,null,null]
]}
]`,
		},
	},
})
