package executors

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

type ArgoWorkflowExecutor interface {
}

type argoWorkflowExecutorImpl struct {
	store database.ArgoWorkFlowStore
}

func NewArgoWorkflowExecutor(config *config.Config) (ArgoWorkflowExecutor, error) {
	executor := &argoWorkflowExecutorImpl{
		store: database.NewArgoWorkFlowStore(),
	}

	err := RegisterWebHookExecutor(types.RunnerWorkflowCreate, executor)
	if err != nil {
		return nil, fmt.Errorf("failed to register argo workflow create executor: %w", err)
	}

	err = RegisterWebHookExecutor(types.RunnerWorkflowChange, executor)
	if err != nil {
		return nil, fmt.Errorf("failed to register argo workflow failure executor: %w", err)
	}

	return executor, nil
}

func (h *argoWorkflowExecutorImpl) ProcessEvent(ctx context.Context, event *types.WebHookRecvEvent) error {
	var wf database.ArgoWorkflow
	err := json.Unmarshal(event.Data, &wf)
	if err != nil {
		return fmt.Errorf("failed to unmarshal event data: %w", err)
	}
	slog.Info("webhook_workflow_event", slog.Any("event-type", event.EventType), slog.Any("clusterid", wf.ClusterID),
		slog.Any("TaskId", wf.TaskId), slog.Any("status", wf.Status),
		slog.Any("username", wf.Username), slog.Any("useruuid", wf.UserUUID),
		slog.Any("ResultURL", wf.ResultURL))
	switch event.EventType {
	case types.RunnerWorkflowCreate:
		oldwf, err := h.store.FindByTaskID(ctx, wf.TaskId)
		if err == nil && oldwf.ID != 0 {
			// already exists
			return nil
		}
		if err := h.createWorkflow(ctx, wf); err != nil {
			return fmt.Errorf("failed to create argo workflow: %w", err)
		}
	case types.RunnerWorkflowChange:
		if wf.Status == v1alpha1.WorkflowError {
			// unify error
			wf.Status = v1alpha1.WorkflowFailed
		}
		if wf.StatusUpdateAt.IsZero() {
			wf.StatusUpdateAt = time.Now().UTC()
		}
		oldwf, findErr := h.store.FindByTaskID(ctx, wf.TaskId)
		if errors.Is(findErr, sql.ErrNoRows) {
			if err = h.createWorkflow(ctx, wf); err != nil {
				return fmt.Errorf("failed to create missing argo workflow from change event: %w", err)
			}
		} else if findErr != nil {
			return fmt.Errorf("failed to find argo workflow before update: %w", findErr)
		} else if oldwf.StatusUpdateAt.After(wf.StatusUpdateAt) {
			slog.WarnContext(ctx, "ignore stale workflow event",
				slog.String("task_id", wf.TaskId),
				slog.Time("event_time", wf.StatusUpdateAt),
				slog.Time("stored_time", oldwf.StatusUpdateAt))
			return nil
		}
		_, err := h.store.UpdateWorkFlowByTaskID(ctx, wf)
		if err != nil {
			return fmt.Errorf("failed to update argo workflow: %w", err)
		}

	default:
		return fmt.Errorf("unknown event type: %s", event.EventType)
	}

	return nil
}

// createWorkflow inserts a workflow row from a runner event and records the
// priority the runner created the Argo object with. Priority is not a database
// column of the bun model, so it must be written explicitly after the insert.
func (h *argoWorkflowExecutorImpl) createWorkflow(ctx context.Context, wf database.ArgoWorkflow) error {
	created, err := h.store.CreateWorkFlow(ctx, wf)
	if err != nil {
		return err
	}
	if wf.Priority > 0 {
		if err := h.store.UpdatePriority(ctx, created.ID, wf.Priority); err != nil {
			return fmt.Errorf("failed to persist argo workflow priority: %w", err)
		}
	}
	return nil
}
