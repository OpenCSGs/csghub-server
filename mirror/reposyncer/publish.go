package reposyncer

import (
	"context"
	"fmt"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"opencsg.com/csghub-server/api/workflow"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/git/gitserver/gitaly"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/temporal"
	"opencsg.com/csghub-server/common/modelmirror"
	"opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/mirror/admission"
)

// WithCurrentMirrorTask guards the short Git publication step against task replacement.
type WithCurrentMirrorTask func(context.Context, database.MirrorPublication, func(context.Context, bool) error) error

type PublicationInput struct {
	Task *database.MirrorTask
	// ApprovedMetadata is the digest verified against the commit-specific allowlist.
	ApprovedMetadata string
	// PreviousPayload is supplied only after the repo worker has verified there are no LFS objects.
	PreviousPayload *string
}

// PublishCommitAndTriggerCallback publishes the synchronized refs and starts the push callback.
func PublishCommitAndTriggerCallback(
	ctx context.Context,
	git gitserver.GitServer,
	workflowClient temporal.Client,
	input PublicationInput,
	withCurrentTask WithCurrentMirrorTask,
) error {
	task := input.Task
	repo := task.Mirror.Repository
	namespace, name, err := common.GetNamespaceAndNameFromPath(repo.Path)
	if err != nil {
		return err
	}
	relativePath := repo.GitalyPath()
	newCommitID := task.AfterLastCommitID
	branch := repo.DefaultBranch
	private := repo.Private
	var snapshot *modelmirror.Snapshot
	if admission.Applies(repo.RepositoryType) {
		snapshot, err = modelmirror.ReadSnapshot(newCommitID, task.Payload)
		if err != nil {
			return err
		}
		branch = snapshot.Branch
	}

	// Point HEAD to the new commit so users can clone the changes.
	update := gitserver.UpdateRefReq{
		ModelSnapshot: snapshot,
		Namespace:     namespace,
		Name:          name,
		Ref:           fmt.Sprintf("refs/heads/%s", branch),
		RepoType:      repo.RepositoryType,
		NewObjectId:   newCommitID,
		RelativePath:  relativePath,
	}
	if snapshot != nil {
		plan := database.MirrorPublication{
			RepositoryID: repo.ID, Description: repo.Description, Path: repo.Path, SourceURL: task.Mirror.SourceUrl,
			TaskID: task.ID, Status: task.Status, Commit: newCommitID,
			Branch: branch, Payload: task.Payload, PreviousPayload: input.PreviousPayload,
		}
		if input.PreviousPayload != nil {
			plan.Payload = admission.NoLFSCheckpoint(task.Payload)
		}
		// Only a scan of the current metadata can refresh the receipt. The
		// locked task must still have the original payload and identical inputs.
		digest := admission.MetadataDigest(task.Mirror.SourceUrl, repo.Path, repo.Description)
		if snapshot.MetadataDigest == "" || (input.ApprovedMetadata != "" && input.ApprovedMetadata != digest) {
			return modelmirror.ErrApprovalRequired
		}
		if digest != snapshot.MetadataDigest {
			snapshot.MetadataDigest = digest
			plan.RefreshedPayload = snapshot.Receipt()
			if input.PreviousPayload != nil {
				plan.RefreshedPayload = admission.NoLFSCheckpoint(plan.RefreshedPayload)
			}
		}
		err = withCurrentTask(ctx, plan, func(lockedCtx context.Context, lockedPrivate bool) error {
			// The upload guard can privatize a previously public repository.
			// The downstream callback must use the locked visibility.
			private = lockedPrivate
			return git.UpdateRef(lockedCtx, update)
		})
		if err == nil && plan.RefreshedPayload != "" {
			task.Payload = snapshot.Receipt()
		}
	} else {
		err = git.UpdateRef(ctx, update)
	}
	if err != nil {
		return fmt.Errorf("failed to point HEAD to new commit: %w", err)
	}

	callback, err := git.GetDiffBetweenTwoCommits(ctx, gitserver.GetDiffBetweenTwoCommitsReq{
		Namespace:     namespace,
		Name:          name,
		RepoType:      repo.RepositoryType,
		Ref:           branch,
		LeftCommitId:  gitaly.SHA1EmptyTreeID,
		RightCommitId: newCommitID,
		Private:       private,
		DefaultBranch: branch,
		RelativePath:  relativePath,
	})
	if err != nil {
		return fmt.Errorf("failed to get diff between two commits: %w", err)
	}
	callback.Ref = branch

	workflowOptions := client.StartWorkflowOptions{
		TaskQueue: workflow.HandlePushQueueName,
		ID:        fmt.Sprintf("mirror-%s-%s-%s-%s", repo.RepositoryType, namespace, name, newCommitID),
	}
	if snapshot != nil {
		// A replay can follow a successful callback start and a failed task-state commit.
		workflowOptions.ID = fmt.Sprintf("mirror-task-%d-%s", task.ID, newCommitID)
		workflowOptions.WorkflowIDReusePolicy = enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY
	}
	if _, err := workflowClient.ExecuteWorkflow(
		ctx, workflowOptions, workflow.HandlePushWorkflow, callback,
	); err != nil {
		return fmt.Errorf("failed to handle git push callback: %w", err)
	}
	return nil
}
