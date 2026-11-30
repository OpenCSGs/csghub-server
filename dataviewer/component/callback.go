package component

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/temporal"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	dvCom "opencsg.com/csghub-server/dataviewer/common"
	"opencsg.com/csghub-server/dataviewer/workflows"
)

type CallbackComponent interface {
	TriggerDataviewUpdateWorkflow(ctx context.Context, req types.UpdateViewerReq) (*types.WorkFlowInfo, error)
}

type callbackComponentImpl struct {
	cfg             *config.Config
	workflowClient  temporal.Client
	gitServer       gitserver.GitServer
	repoStore       database.RepoStore
	dataviewerStore database.DataviewerStore
}

func NewCallbackComponent(cfg *config.Config, tc temporal.Client, gs gitserver.GitServer) (CallbackComponent, error) {
	return &callbackComponentImpl{
		cfg:             cfg,
		workflowClient:  tc,
		gitServer:       gs,
		repoStore:       database.NewRepoStore(),
		dataviewerStore: database.NewDataviewerStore(),
	}, nil
}

func (c *callbackComponentImpl) TriggerDataviewUpdateWorkflow(ctx context.Context, req types.UpdateViewerReq) (*types.WorkFlowInfo, error) {
	if req.Branch == dvCom.ParquetBranch || req.Branch == dvCom.DuckdbBranch {
		return nil, fmt.Errorf("skip update dataviewer for repo %s/%s branch %s changes", req.Namespace, req.Name, req.Branch)
	}
	repo, err := c.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to find dataset, error: %w", err)
	}
	newWorkflowID := workflows.GenerateWorkFlowID(req)
	if req.PublicationSHA != "" {
		if req.RepoID != repo.ID {
			return nil, fmt.Errorf("publication repository no longer matches %s/%s", req.Namespace, req.Name)
		}
		newWorkflowID = fmt.Sprintf("dv-publication-%d-%x", repo.ID, sha256.Sum256([]byte(req.Branch+"\x00"+req.PublicationSHA)))
	}
	req.Branch = repo.DefaultBranch
	req.RepoID = repo.ID
	req.Migrated = repo.Migrated

	if err := c.prepareViewerJob(ctx, req, newWorkflowID); err != nil {
		return nil, err
	}

	executeTimeOut := time.Duration(c.cfg.WorkFLow.ExecutionTimeout) * time.Second
	taskTimeout := time.Duration(c.cfg.WorkFLow.TaskTimeout) * time.Second
	options := client.StartWorkflowOptions{
		ID:                       newWorkflowID,
		TaskQueue:                dvCom.TaskQueueDataViewerDatasetUpdate,
		WorkflowIDReusePolicy:    enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY,
		WorkflowExecutionTimeout: executeTimeOut,
		WorkflowTaskTimeout:      taskTimeout,
	}
	// Once the job is recorded, finish dispatch even if the HTTP client disconnects.
	wfRun, err := c.workflowClient.ExecuteWorkflow(
		context.Background(), options, workflows.DataViewerUpdateWorkflow,
		dvCom.WorkflowUpdateParams{Req: req, Config: c.cfg},
	)
	if err != nil {
		return nil, fmt.Errorf("fail to execute workflow, error: %w", err)
	}

	slog.Info("submit workflow", slog.Any("WorkflowID", wfRun.GetID()), slog.Any("RunID", wfRun.GetRunID()), slog.Any("req", req))

	workFlowInfo := types.WorkFlowInfo{
		Namespace:     req.Namespace,
		Name:          req.Name,
		Branch:        req.Branch,
		RepoType:      req.RepoType,
		WorkFlowID:    wfRun.GetID(),
		WorkFlowRunID: wfRun.GetRunID(),
	}

	return &workFlowInfo, nil
}

// The job may already exist if Temporal was unavailable after the DB write,
// or if the callback response was lost. Reuse its ID to finish dispatch.
func (c *callbackComponentImpl) prepareViewerJob(ctx context.Context, req types.UpdateViewerReq, newWorkflowID string) error {
	if req.PublicationSHA != "" {
		job, err := c.dataviewerStore.GetJob(ctx, newWorkflowID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if job != nil {
			return nil
		}
	}
	jobs, err := c.dataviewerStore.GetRunningJobsByRepoID(ctx, req.RepoID)
	if err != nil {
		return fmt.Errorf("failed to get running jobs by repo_id %d, error: %w", req.RepoID, err)
	}
	if len(jobs) > 0 {
		slog.Debug("there are still running jobs for this dataset", slog.Any("req", req), slog.Any("running jobs count", len(jobs)))
		return fmt.Errorf("there are still running jobs for this dataset %s/%s branch %s", req.Namespace, req.Name, req.Branch)
	}

	dv, err := c.dataviewerStore.GetViewerByRepoID(ctx, req.RepoID)
	if err != nil {
		return fmt.Errorf("failed to get dataviewer by repo_id %d, error: %w", req.RepoID, err)
	}

	if dv == nil {
		dataviewer := database.Dataviewer{
			RepoID:     req.RepoID,
			RepoPath:   fmt.Sprintf("%s/%s", req.Namespace, req.Name),
			RepoBranch: req.Branch,
			WorkflowID: newWorkflowID,
		}
		err = c.dataviewerStore.CreateViewer(ctx, dataviewer)
		if err != nil {
			return fmt.Errorf("fail to create dataviewer, error: %w", err)
		}
	} else {
		job := database.DataviewerJob{
			RepoID:     req.RepoID,
			WorkflowID: newWorkflowID,
			Status:     types.WorkflowPending,
			AutoCard:   true,
			Logs:       types.WorkflowMsgPending,
		}
		err := c.dataviewerStore.CreateJob(ctx, job)
		if err != nil {
			return fmt.Errorf("fail to create dataviewer job, error: %w", err)
		}
	}

	return nil
}
