package workflow

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
	"opencsg.com/csghub-server/common/types"
)

// EnqueuePublication is called by both post-receive and finalize, including receipt retries.
func EnqueuePublication(ctx context.Context, tc client.Client, kind types.RepositoryType, pub types.PublishedPackage) error {
	enqueue := func(name string, wf any, reuse enumspb.WorkflowIdReusePolicy) error {
		_, err := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
			ID:                                       fmt.Sprintf("published-%s-%d-%x-%s", name, pub.RepoID, sha256.Sum256([]byte(pub.Branch)), pub.CommitSHA),
			TaskQueue:                                HandlePushQueueName,
			WorkflowIDReusePolicy:                    reuse,
			WorkflowExecutionErrorWhenAlreadyStarted: true,
		}, wf, pub)
		if temporal.IsWorkflowExecutionAlreadyStartedError(err) {
			return nil
		}
		return err
	}
	// A new push run would repeat completed activities, including Space deployment.
	err := enqueue("push", HandlePublishedPushWorkflow, enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE)
	if kind == types.CodeRepo || kind == types.SkillRepo {
		err = errors.Join(err, enqueue("package", SyncPublishedPackageWorkflow, enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY))
	}
	return err
}

func HandlePublishedPushWorkflow(ctx workflow.Context, pub types.PublishedPackage) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Hour,
		RetryPolicy:         &temporal.RetryPolicy{MaximumInterval: time.Minute},
	})
	var push types.GiteaCallbackPushReq
	if err := workflow.ExecuteActivity(ctx, activities.PublishedPushHeader, pub).Get(ctx, &push); err != nil {
		return err
	}
	viewerCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute,
		RetryPolicy:         &temporal.RetryPolicy{MaximumInterval: time.Minute},
	})
	viewer := workflow.ExecuteActivity(viewerCtx, activities.TriggerPublishedViewer, &push)
	err := handlePushActivities(ctx, &push)
	return errors.Join(err, viewer.Get(ctx, nil))
}

// SyncPublishedPackageWorkflow retries transient storage failures outside the finalize request.
func SyncPublishedPackageWorkflow(ctx workflow.Context, pub types.PublishedPackage) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Hour,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3},
	})
	if err := workflow.ExecuteActivity(ctx, activities.ReconcilePublishedAgent, pub).Get(ctx, nil); err != nil {
		return err
	}
	return workflow.ExecuteActivity(ctx, activities.SyncPublishedPackage, pub).Get(ctx, nil)
}
