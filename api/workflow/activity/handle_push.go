package activity

import (
	"context"
	"fmt"
	"log/slog"
	"opencsg.com/csghub-server/builder/dataviewer"
	"opencsg.com/csghub-server/builder/rpc"
	dvCom "opencsg.com/csghub-server/dataviewer/common"
	"strings"

	"go.temporal.io/sdk/activity"
	"opencsg.com/csghub-server/common/types"
)

// Push payloads include author details, commit messages and changed paths.
// Log the repository name only, even for malformed callbacks.
func pushRepositoryName(req *types.GiteaCallbackPushReq) string {
	if req == nil {
		return ""
	}
	return req.Repository.FullName
}

// PublishedPushHeader leaves the file list in Git. Only a receipt and bounded
// callback metadata cross the workflow/activity boundary.
func (a *Activities) PublishedPushHeader(ctx context.Context, pub types.PublishedPackage) (*types.GiteaCallbackPushReq, error) {
	// Comparing the commit to itself fetches its metadata without enumerating changed paths.
	head := pub
	head.BaseSHA = head.CommitSHA
	push, err := a.callback.PublishedPush(ctx, head)
	if err != nil {
		return nil, err
	}
	push.Commits = nil
	push.Publication = &pub
	return push, nil
}

// File-dependent activities re-read the immutable diff in their own worker.
func (a *Activities) withPushFiles(ctx context.Context, req *types.GiteaCallbackPushReq, run func(context.Context, *types.GiteaCallbackPushReq) error) error {
	if req.Publication != nil {
		full, err := a.callback.PublishedPush(ctx, *req.Publication)
		if err != nil {
			return err
		}
		return run(ctx, full)
	}
	return run(ctx, req)
}

func (a *Activities) TriggerPublishedViewer(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	path, dataset := strings.CutPrefix(req.Repository.FullName, "datasets_")
	if !dataset {
		return nil
	}
	pub := req.Publication
	if pub.Branch == dvCom.ParquetBranch || pub.Branch == dvCom.DuckdbBranch {
		return nil
	}
	namespace, name, valid := strings.Cut(path, "/")
	if !valid {
		return fmt.Errorf("invalid dataset path %q", path)
	}
	_, err := dataviewer.NewDataviewerClient(a.config, rpc.AuthWithApiKey(a.config.APIToken)).TriggerWorkflow(ctx, types.UpdateViewerReq{
		Namespace: namespace, Name: name, RepoType: types.DatasetRepo, Branch: pub.Branch, RepoID: pub.RepoID, PublicationSHA: pub.CommitSHA,
	})
	return err
}

func (a *Activities) WatchSpaceChange(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	logger := activity.GetLogger(ctx)
	logger.Info("[git_callback] watch space change start", "repository", pushRepositoryName(req))
	a.callback.SetRepoVisibility(true)
	if req.Publication != nil && !strings.HasPrefix(req.Repository.FullName, "spaces_") {
		return nil
	}
	return a.withPushFiles(ctx, req, a.callback.WatchSpaceChange)
}

func (a *Activities) WatchAgentChange(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	logger := activity.GetLogger(ctx)
	logger.Info("[git_callback] watch agent change start", "repository", pushRepositoryName(req))
	return a.callback.WatchAgentChange(ctx, req)
}

func (a *Activities) WatchRepoRelation(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	logger := activity.GetLogger(ctx)
	logger.Info("[git_callback] watch repo relation start", "repository", pushRepositoryName(req))
	a.callback.SetRepoVisibility(true)
	return a.withPushFiles(ctx, req, a.callback.WatchRepoRelation)
}

func (a *Activities) GenSyncVersion(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	logger := activity.GetLogger(ctx)
	logger.Info("[git_callback] generate sync version start", "repository", pushRepositoryName(req))
	a.callback.SetRepoVisibility(true)
	return a.callback.GenSyncVersion(ctx, req)
}

func (a *Activities) SetRepoUpdateTime(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	logger := activity.GetLogger(ctx)
	logger.Info("[git_callback] set repo update time start", "repository", pushRepositoryName(req))
	a.callback.SetRepoVisibility(true)
	return a.callback.SetRepoUpdateTime(ctx, req)
}

func (a *Activities) UpdateRepoInfos(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	logger := activity.GetLogger(ctx)
	logger.Info("[git_callback] update repo infos start", "repository", pushRepositoryName(req))
	a.callback.SetRepoVisibility(true)
	err := a.withPushFiles(ctx, req, a.callback.UpdateRepoInfos)
	if err != nil {
		logger.Error("[git_callback] failed to update repo infos", slog.Any("error", err))
		return err
	}
	return nil
}

// ReconcilePublishedAgent makes a newly published repository-managed template available to packaging.
func (a *Activities) ReconcilePublishedAgent(ctx context.Context, pub types.PublishedPackage) error {
	return a.callback.ReconcilePublishedAgent(ctx, pub)
}

// SyncPublishedPackage archives the commit named by the publication receipt.
func (a *Activities) SyncPublishedPackage(ctx context.Context, pub types.PublishedPackage) error {
	return a.callback.SyncPublishedPackage(ctx, pub)
}

func (a *Activities) SyncRepositoryPackage(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	logger := activity.GetLogger(ctx)
	logger.Info("[git_callback] sync repository package start", "repository", pushRepositoryName(req))
	return a.callback.SyncRepositoryPackage(ctx, req)
}

func (a *Activities) SensitiveCheck(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	logger := activity.GetLogger(ctx)
	logger.Info("[git_callback] sensitive check start", "repository", pushRepositoryName(req))
	a.callback.SetRepoVisibility(true)
	return a.callback.SensitiveCheck(ctx, req)
}

func (a *Activities) MCPScan(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	logger := activity.GetLogger(ctx)
	logger.Info("[git_callback] mcp scan start", "repository", pushRepositoryName(req))
	return a.callback.MCPScan(ctx, req)
}

func (a *Activities) CalculateRepoSize(ctx context.Context, req *types.GiteaCallbackPushReq) error {
	logger := activity.GetLogger(ctx)
	logger.Info("[git_callback] calculate repo size start", "repository", pushRepositoryName(req))
	return a.callback.CalculateRepoSize(ctx, req)
}
