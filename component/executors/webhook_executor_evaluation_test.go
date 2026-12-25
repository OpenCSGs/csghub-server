package executors

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func workflowEvent(t *testing.T, eventType types.WebHookEventType, wf database.ArgoWorkflow) *types.WebHookRecvEvent {
	t.Helper()
	data, err := json.Marshal(wf)
	require.NoError(t, err)
	return &types.WebHookRecvEvent{
		WebHookHeader: types.WebHookHeader{EventType: eventType},
		Data:          data,
	}
}

func workflowChangeEvent(t *testing.T, wf database.ArgoWorkflow) *types.WebHookRecvEvent {
	t.Helper()
	return workflowEvent(t, types.RunnerWorkflowChange, wf)
}

func TestArgoWorkflowExecutorProcessChangeEvent(t *testing.T) {
	ctx := context.Background()
	eventTime := time.Now().UTC()

	t.Run("updates a newer event", func(t *testing.T) {
		store := mockdb.NewMockArgoWorkFlowStore(t)
		executor := &argoWorkflowExecutorImpl{store: store}
		incoming := database.ArgoWorkflow{
			TaskId:         "task",
			Status:         v1alpha1.WorkflowRunning,
			StatusUpdateAt: eventTime,
		}
		store.EXPECT().FindByTaskID(ctx, "task").Return(&database.ArgoWorkflow{
			TaskId:         "task",
			Status:         v1alpha1.WorkflowPending,
			StatusUpdateAt: eventTime.Add(-time.Minute),
		}, nil)
		store.EXPECT().UpdateWorkFlowByTaskID(ctx, mock.MatchedBy(func(wf database.ArgoWorkflow) bool {
			return wf.Status == v1alpha1.WorkflowRunning && wf.StatusUpdateAt.Equal(eventTime)
		})).Return(&incoming, nil)

		require.NoError(t, executor.ProcessEvent(ctx, workflowChangeEvent(t, incoming)))
	})

	t.Run("ignores an older event", func(t *testing.T) {
		store := mockdb.NewMockArgoWorkFlowStore(t)
		executor := &argoWorkflowExecutorImpl{store: store}
		incoming := database.ArgoWorkflow{
			TaskId:         "task",
			Status:         v1alpha1.WorkflowRunning,
			StatusUpdateAt: eventTime,
		}
		store.EXPECT().FindByTaskID(ctx, "task").Return(&database.ArgoWorkflow{
			TaskId:         "task",
			Status:         v1alpha1.WorkflowSucceeded,
			StatusUpdateAt: eventTime.Add(time.Minute),
		}, nil)

		require.NoError(t, executor.ProcessEvent(ctx, workflowChangeEvent(t, incoming)))
	})

	t.Run("creates a missing workflow before applying the change", func(t *testing.T) {
		store := mockdb.NewMockArgoWorkFlowStore(t)
		executor := &argoWorkflowExecutorImpl{store: store}
		incoming := database.ArgoWorkflow{
			TaskId:         "task",
			Status:         v1alpha1.WorkflowRunning,
			Priority:       80,
			StatusUpdateAt: eventTime,
		}
		store.EXPECT().FindByTaskID(ctx, "task").Return(nil, sql.ErrNoRows)
		store.EXPECT().CreateWorkFlow(ctx, incoming).Return(&database.ArgoWorkflow{ID: 9, TaskId: "task"}, nil)
		store.EXPECT().UpdatePriority(ctx, int64(9), int32(80)).Return(nil)
		store.EXPECT().UpdateWorkFlowByTaskID(ctx, incoming).Return(&incoming, nil)

		require.NoError(t, executor.ProcessEvent(ctx, workflowChangeEvent(t, incoming)))
	})

	t.Run("ignores an existing workflow on create event", func(t *testing.T) {
		store := mockdb.NewMockArgoWorkFlowStore(t)
		executor := &argoWorkflowExecutorImpl{store: store}
		store.EXPECT().FindByTaskID(ctx, "task").Return(&database.ArgoWorkflow{ID: 9, TaskId: "task"}, nil)

		require.NoError(t, executor.ProcessEvent(ctx, workflowEvent(t, types.RunnerWorkflowCreate, database.ArgoWorkflow{
			TaskId: "task", Priority: 80,
		})))
	})

	t.Run("persists priority when creating from a create event", func(t *testing.T) {
		store := mockdb.NewMockArgoWorkFlowStore(t)
		executor := &argoWorkflowExecutorImpl{store: store}
		incoming := database.ArgoWorkflow{
			TaskId:   "task",
			Status:   v1alpha1.WorkflowPending,
			Priority: 80,
		}
		store.EXPECT().FindByTaskID(ctx, "task").Return(nil, sql.ErrNoRows)
		store.EXPECT().CreateWorkFlow(ctx, incoming).Return(&database.ArgoWorkflow{ID: 9, TaskId: "task"}, nil)
		store.EXPECT().UpdatePriority(ctx, int64(9), int32(80)).Return(nil)

		require.NoError(t, executor.ProcessEvent(ctx, workflowEvent(t, types.RunnerWorkflowCreate, incoming)))
	})
}
