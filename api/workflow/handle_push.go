package workflow

import (
	"errors"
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
	if req == nil {
		return errors.New("missing push request")
	}
	logger := workflow.GetLogger(ctx)
	logger.Info("[git_callback] handle push workflow started", "repository", req.Repository.FullName)
	// Keep existing Temporal histories replayable. A resource, billing or
	// deployment failure must not suppress the scan of an incoming Space.
	earlyScan := scanSpaceFirst(ctx, req)
	if earlyScan {
		if err := submitSecurityScanFromPush(ctx, req); err != nil {
			return err
		}
	}
	// Watch space change
	err := workflow.ExecuteActivity(ctx, activities.WatchSpaceChange, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to watch space change", "error", err, "repository", req.Repository.FullName)
		return err
	}

	// Watch agent change: agent deploy failure should not block other callback activities
	bestEffort := workflow.WithRetryPolicy(ctx, temporal.RetryPolicy{MaximumAttempts: 3})
	err = workflow.ExecuteActivity(bestEffort, activities.WatchAgentChange, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to watch agent change", "error", err, "repository", req.Repository.FullName)
	}

	err = workflow.ExecuteActivity(bestEffort, activities.SyncRepositoryPackage, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to sync repository package", "error", err, "repository", req.Repository.FullName)
	}

	// Watch repo relation
	err = workflow.ExecuteActivity(ctx, activities.WatchRepoRelation, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to watch repo relation", "error", err, "repository", req.Repository.FullName)
		return err
	}

	// Generate sync versions
	err = workflow.ExecuteActivity(ctx, activities.GenSyncVersion, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to generate sync versions", "error", err, "repository", req.Repository.FullName)
		return err
	}

	// Set repo update time
	err = workflow.ExecuteActivity(ctx, activities.SetRepoUpdateTime, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to set repo update time", "error", err, "repository", req.Repository.FullName)
		return err
	}

	// Sensitive check
	err = workflow.ExecuteActivity(ctx, activities.SensitiveCheck, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to sensitive check", "error", err, "repository", req.Repository.FullName)
		return err
	}

	// Model tree ingestion
	err = workflow.ExecuteActivity(ctx, activities.UpdateModelTree, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to update model tree", "error", err, "repository", req.Repository.FullName)
		return err
	}

	// MCP scan
	err = workflow.ExecuteActivity(ctx, activities.MCPScan, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to do mcp scan", "error", err, "repository", req.Repository.FullName)
		return err
	}

	// Update repo infos
	err = workflow.ExecuteActivity(ctx, activities.UpdateRepoInfos, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to update repo infos", "error", err, "repository", req.Repository.FullName)
		return err
	}

	// Calculate repo size
	err = workflow.ExecuteActivity(ctx, activities.CalculateRepoSize, req).Get(ctx, nil)
	if err != nil {
		logger.Error("[git_callback] failed to calculate repo size", "error", err, "repository", req.Repository.FullName)
		return err
	}
	if !earlyScan {
		if err := submitSecurityScanFromPush(ctx, req); err != nil {
			logger.Error("[git_callback] failed to submit security scan", "error", err)
			return err
		}
	}

	logger.Info("[git_callback] handle push workflow ended", "repository", req.Repository.FullName)

	return nil
}
