package workflow

import (
	"log/slog"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"opencsg.com/csghub-server/common/types"
)

func HandlePushWorkflow(ctx workflow.Context, req *types.GiteaCallbackPushReq) error {
	return handlePushActivities(workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Hour,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3},
	}), req)
}

// The caller selects how long required activities retry. Publication recovery retries
// the failed activity in this run, keeping earlier successes in its history.
func handlePushActivities(ctx workflow.Context, req *types.GiteaCallbackPushReq) error {
	logger := workflow.GetLogger(ctx)
	logger.Info("[git_callback] handle push workflow started", slog.Any("req.Repository.FullName", req.Repository.FullName))
	// Watch space change
	err := workflow.ExecuteActivity(ctx, activities.WatchSpaceChange, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to watch space change", slog.Any("error", err), slog.Any("req", req))
		return err
	}

	// Watch agent change: agent deploy failure should not block other callback activities
	bestEffort := workflow.WithRetryPolicy(ctx, temporal.RetryPolicy{MaximumAttempts: 3})
	err = workflow.ExecuteActivity(bestEffort, activities.WatchAgentChange, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to watch agent change", slog.Any("error", err), slog.Any("req", req))
	}

	err = workflow.ExecuteActivity(bestEffort, activities.SyncRepositoryPackage, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to sync repository package", slog.Any("error", err), slog.Any("req", req))
	}

	// Watch repo relation
	err = workflow.ExecuteActivity(ctx, activities.WatchRepoRelation, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to watch repo relation", slog.Any("error", err), slog.Any("req", req))
		return err
	}

	// Generate sync versions
	err = workflow.ExecuteActivity(ctx, activities.GenSyncVersion, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to generate sync versions", slog.Any("error", err), slog.Any("req", req))
		return err
	}

	// Set repo update time
	err = workflow.ExecuteActivity(ctx, activities.SetRepoUpdateTime, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to set repo update time", slog.Any("error", err), slog.Any("req", req))
		return err
	}

	// Sensitive check
	err = workflow.ExecuteActivity(ctx, activities.SensitiveCheck, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to sensitive check", slog.Any("error", err), slog.Any("req", req))
		return err
	}

	// Model tree ingestion
	err = workflow.ExecuteActivity(ctx, activities.UpdateModelTree, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to update model tree", slog.Any("error", err), slog.Any("req", req))
		return err
	}

	// MCP scan
	err = workflow.ExecuteActivity(ctx, activities.MCPScan, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to do mcp scan", slog.Any("error", err), slog.Any("req", req))
		return err
	}

	// Update repo infos
	err = workflow.ExecuteActivity(ctx, activities.UpdateRepoInfos, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to update repo infos", slog.Any("error", err), slog.Any("req", req))
		return err
	}

	// Calculate repo size
	err = workflow.ExecuteActivity(ctx, activities.CalculateRepoSize, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to calculate repo size", slog.Any("error", err), slog.Any("req", req))
		return err
	}
	if err := submitSecurityScanFromPush(ctx, req); err != nil {
		logger.Error("[git_callback] failed to submit security scan", slog.Any("error", err))
		return err
	}

	logger.Info("[git_callback] handle push workflow ended", slog.Any("req.Repository.FullName", req.Repository.FullName))

	return nil
}
