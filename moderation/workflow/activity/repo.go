package activity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	servercomponent "opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/moderation/component"
	"opencsg.com/csghub-server/moderation/workflow/common"
)

// GenRepoFileList generates repository file records for a given repository.
// This function is an activity that can be used in a workflow.
func GenRepoFileList(ctx context.Context, repo *database.Repository, config *config.Config) error {
	logger := activity.GetLogger(ctx)
	logger.Info("gen repo files start", "repo_path", repo.Path)
	rfc, err := component.NewRepoFileComponentForCheck(config, repo)
	if err != nil {
		return fmt.Errorf("failed to create repo file component, error: %w", err)
	}
	return rfc.GenRepoFileRecords(ctx, repo)
}

func CheckRepoFiles(ctx context.Context, repo *database.Repository, config *config.Config) error {
	logger := activity.GetLogger(ctx)
	logger.Info("check repo files start", "repo_path", repo.Path, "is_private", repo.Private)

	rc, err := component.NewRepoComponentForCheck(config, repo)
	if err != nil {
		return fmt.Errorf("failed to create repo component, error: %w", err)
	}
	err = rc.CheckRepoFiles(ctx, repo.ID, component.CheckOption{})
	if err != nil {
		logger.Error("check repo files failed", "error", err, "repo_path", repo.Path)
		return err
	}
	logger.Info("check repo files complete", "repo_path", repo.Path)
	return nil
}

const StaleUploadAttempt = "StaleUploadAttempt"

// RepoSensitiveCheckPending updates the sensitive check status of a repository to pending.
// This function is an activity that can be used in a workflow.
func RepoSensitiveCheckPending(ctx context.Context, repo *database.Repository, config *config.Config) error {
	logger := activity.GetLogger(ctx)
	logger.Info("set repo sensitive check status to pending start", "path", repo.Path)
	rc, err := component.NewRepoComponentForCheck(config, repo)
	if err != nil {
		return fmt.Errorf("failed to create repo component, error: %w", err)
	}
	if err := rc.UpdateRepoSensitiveCheckStatus(ctx, repo.ID, types.SensitiveCheckPending); err != nil {
		if errors.Is(err, database.ErrUploadAttemptStale) {
			return temporal.NewNonRetryableApplicationError(err.Error(), StaleUploadAttempt, nil)
		}
		return err
	}
	repo.SensitiveCheckStatus = types.SensitiveCheckPending
	if err := servercomponent.SyncAgentTemplateSensitiveCheckResult(ctx, repo, database.NewAgentTemplateStore(), database.NewRepoFileCheckStore()); err != nil {
		slog.WarnContext(ctx, "failed to sync agent template sensitive check pending status", "error", err, "repo_path", repo.Path)
	}
	return nil
}

func DetectRepoSensitiveCheckStatus(ctx context.Context, repo *database.Repository, config *config.Config) error {
	logger := activity.GetLogger(ctx)
	logger.Info("detect repo sensitive check status start", "repo_path", repo.Path)
	rfc, err := component.NewRepoFileComponentForCheck(config, repo)
	if err != nil {
		return fmt.Errorf("failed to create repo file component, error: %w", err)
	}
	// TODO: handle other branches
	status, err := rfc.DetectRepoSensitiveCheckStatus(ctx, repo.ID, repo.DefaultBranch)
	if err != nil {
		return err
	}
	repo.SensitiveCheckStatus = status
	if err := servercomponent.SyncAgentTemplateSensitiveCheckResult(ctx, repo, database.NewAgentTemplateStore(), database.NewRepoFileCheckStore()); err != nil {
		slog.WarnContext(ctx, "failed to sync agent template sensitive check result", "error", err, "repo_path", repo.Path)
	}
	return nil
}

// RevisionActivities keeps the worker configuration out of workflow history.
type RevisionActivities struct{ Config *config.Config }

const CheckRepoRevisionName = "CheckRepoRevision"

func (a *RevisionActivities) CheckRepoRevision(ctx context.Context, req common.RepoRevision) error {
	return component.CheckRepoRevision(ctx, req, a.Config)
}
