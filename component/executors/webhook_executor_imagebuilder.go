package executors

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/securityscan"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"

	v1alpha1 "github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
)

type ImageBuilderExecutor interface {
}

type imagebuilderExecutorImpl struct {
	cfg   *config.Config
	store database.DeployTaskStore
}

var _ WebHookExecutor = (*imagebuilderExecutorImpl)(nil)

func NewImageBuilderExecutor(config *config.Config) (ImageBuilderExecutor, error) {
	executor := &imagebuilderExecutorImpl{
		cfg:   config,
		store: database.NewDeployTaskStore(),
	}
	// register the heartbeat executor for webhook callback func ProcessEvent
	err := RegisterWebHookExecutor(types.RunnerBuilderCreate, executor)
	if err != nil {
		return nil, fmt.Errorf("failed to register heartbeat executor: %w", err)
	}

	err = RegisterWebHookExecutor(types.RunnerBuilderChange, executor)
	if err != nil {
		return nil, fmt.Errorf("failed to register heartbeat executor: %w", err)
	}
	return executor, nil

}

func (h *imagebuilderExecutorImpl) ProcessEvent(ctx context.Context, event *types.WebHookRecvEvent) error {
	slog.InfoContext(ctx, "image_builder_event_received", "event_type", event.EventType)
	var data types.ImageBuilderEvent
	err := json.Unmarshal(event.Data, &data)
	if err != nil {
		return fmt.Errorf("failed to unmarshal event data: %w", err)
	}

	switch event.EventType {
	case types.RunnerBuilderChange:
		task, err := h.store.GetDeployTask(ctx, data.TaskId)
		if err != nil {
			return fmt.Errorf("failed to get deploy task by task id %d to update builder deploy status, error: %w", data.TaskId, err)
		}

		if task.Deploy == nil {
			slog.Warn("deploy does not exist and system will skip updating builder deploy status", slog.Any("task_id", data.TaskId))
			return nil
		}

		if securityscan.Enforced && task.Deploy.SpaceID > 0 {
			return h.spaceBuildEvent(ctx, task, data)
		}
		lastTask, err := h.store.GetLastTaskByType(ctx, task.Deploy.ID, task.TaskType)
		if err != nil {
			return fmt.Errorf("failed to get last build task by deploy id %d to update builder deploy status, error: %w", task.Deploy.ID, err)
		}

		if lastTask.ID != task.ID {
			slog.Warn("last task is not the same as current task, skip updating builder deploy status",
				slog.Int64("last_task_id", lastTask.ID),
				slog.Any("current_task_id", task.ID),
				slog.Any("task_id", data.TaskId))
			return nil
		}

		var status int
		var message = data.Message
		switch data.Status {
		case string(v1alpha1.WorkflowRunning):
			if task.Deploy.Status != common.BuildInQueue {
				return nil
			}
			status = common.TaskStatusBuildInProgress
			message = "build in progress"
			task.Deploy.Status = common.Building
			task.Deploy.StatusUpdateAt = time.Now()
		case string(v1alpha1.WorkflowSucceeded):
			if task.Deploy.Status != common.Building {
				return nil
			}
			status = common.TaskStatusBuildSucceed
			message = fmt.Sprintf("build success, image path: %s", data.ImagetPath)
			task.Deploy.ImageID = data.ImagetPath
			task.Deploy.Status = common.BuildSuccess
			task.Deploy.StatusUpdateAt = time.Now()
		case string(v1alpha1.WorkflowFailed):
			if task.Deploy.Status != common.Building {
				return nil
			}
			status = common.TaskStatusBuildFailed
			task.Deploy.Status = common.BuildFailed
		case string(v1alpha1.WorkflowError):
			if task.Deploy.Status != common.Building {
				return nil
			}
			status = common.TaskStatusBuildFailed
			task.Deploy.Status = common.BuildFailed
		default:
			return nil
		}

		if task.Status == common.TaskStatusCancelled {
			return nil
		}

		if task.Status == common.TaskStatusBuildFailed {
			return nil
		}

		if task.Status != common.TaskStatusBuildInQueue && status <= task.Status {
			return nil
		}

		task.Message = message
		task.Status = status

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := h.store.UpdateInTx(ctx, []string{"status", "image_id"}, []string{"status", "message"}, task.Deploy, task); err != nil {
			slog.Error("failed to change deploy status to `BuildSuccess`", "error", err)
			return err
		}

	}
	return nil
}
