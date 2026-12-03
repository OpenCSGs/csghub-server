package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	mocktemporal "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/temporal"
	"opencsg.com/csghub-server/api/workflow"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func TestWorkflow_SyncPublishedPackageRetriesActivity(t *testing.T) {
	tester, err := newWorkflowTester(t)
	require.NoError(t, err)
	pub := types.PublishedPackage{RepoID: 7, BaseSHA: "base", CommitSHA: "published", Branch: "main"}
	reconcile := tester.mocks.callback.EXPECT().ReconcilePublishedAgent(mock.Anything, pub).Return(nil).Once()
	tester.mocks.callback.EXPECT().SyncPublishedPackage(mock.Anything, pub).Return(errors.New("S3 unavailable")).Once().NotBefore(reconcile)
	tester.mocks.callback.EXPECT().SyncPublishedPackage(mock.Anything, pub).Return(nil).Once()
	tester.env.ExecuteWorkflow(workflow.SyncPublishedPackageWorkflow, pub)
	require.NoError(t, tester.env.GetWorkflowError())
}

// A publication with a diff larger than a Temporal payload must still reach
// both the ordinary push activities and the Dataset viewer.
func TestPublishedDatasetPushKeepsFilesInsideActivities(t *testing.T) {
	tester, err := newWorkflowTester(t)
	require.NoError(t, err)
	pub := types.PublishedPackage{RepoID: 7, Branch: "release/dataset", BaseSHA: "base", CommitSHA: "published"}
	head := pub
	head.BaseSHA = pub.CommitSHA
	header := types.GiteaCallbackPushReq{Ref: "refs/heads/" + pub.Branch, Repository: types.GiteaCallbackPushReq_Repository{FullName: "datasets_ns/repo"}}
	tester.mocks.callback.EXPECT().PublishedPush(mock.Anything, head).Return(&header, nil).Once()
	full := header
	path := strings.Repeat("a", 200)
	files := make([]string, 12000)
	for i := range files {
		files[i] = path
	}
	full.Commits = []types.GiteaCallbackPushReq_Commit{{Added: files}}
	payload, err := json.Marshal(full)
	require.NoError(t, err)
	require.Greater(t, len(payload), 2<<20)
	tester.mocks.callback.EXPECT().PublishedPush(mock.Anything, pub).Return(&full, nil).Twice()
	compact := mock.MatchedBy(func(p *types.GiteaCallbackPushReq) bool {
		return p != nil && p.Publication != nil && *p.Publication == pub && len(p.Commits) == 0
	})
	tester.env.OnActivity("TriggerPublishedViewer", mock.Anything, compact).Return(errors.New("viewer unavailable")).Once()
	tester.env.OnActivity("TriggerPublishedViewer", mock.Anything, compact).Return(nil).Once()
	cb := tester.mocks.callback.EXPECT()
	cb.SetRepoVisibility(true).Return()
	cb.WatchAgentChange(mock.Anything, compact).Return(nil)
	cb.SyncRepositoryPackage(mock.Anything, compact).Return(nil)
	cb.WatchRepoRelation(mock.Anything, &full).Return(nil).Once()
	cb.UpdateRepoInfos(mock.Anything, &full).Return(nil).Once()
	cb.GenSyncVersion(mock.Anything, compact).Return(nil)
	cb.SetRepoUpdateTime(mock.Anything, compact).Return(nil)
	cb.SensitiveCheck(mock.Anything, compact).Return(nil)
	cb.MCPScan(mock.Anything, compact).Return(nil)
	cb.CalculateRepoSize(mock.Anything, compact).Return(nil)
	tester.env.ExecuteWorkflow(workflow.HandlePublishedPushWorkflow, pub)
	require.NoError(t, tester.env.GetWorkflowError())
	tester.env.AssertExpectations(t)
}

// A downstream outage outlasting the ordinary three attempts must resume in
// the same history, after the successful deployment and sync-version writes.
func TestPublishedSpacePushRetriesOnlyFailedActivity(t *testing.T) {
	tester, err := newWorkflowTester(t)
	require.NoError(t, err)
	pub := types.PublishedPackage{RepoID: 17, Branch: "main", CommitSHA: "published", BaseSHA: "base"}
	push := &types.GiteaCallbackPushReq{
		Publication: &pub,
		Repository:  types.GiteaCallbackPushReq_Repository{FullName: "spaces_ns/repo"},
	}
	tester.env.OnActivity("PublishedPushHeader", mock.Anything, pub).Return(push, nil).Once()
	for _, name := range []string{
		"WatchSpaceChange", "GenSyncVersion", "WatchAgentChange", "SyncRepositoryPackage",
		"WatchRepoRelation", "SetRepoUpdateTime", "SensitiveCheck", "MCPScan",
		"TriggerPublishedViewer", "UpdateModelTree", "CalculateRepoSize",
	} {
		tester.env.OnActivity(name, mock.Anything, push).Return(nil).Once()
	}
	tester.env.OnActivity("UpdateRepoInfos", mock.Anything, push).Return(errors.New("database unavailable")).Times(3)
	tester.env.OnActivity("UpdateRepoInfos", mock.Anything, push).Return(nil).Once()

	tester.env.ExecuteWorkflow(workflow.HandlePublishedPushWorkflow, pub)
	require.NoError(t, tester.env.GetWorkflowError())
	tester.env.AssertExpectations(t)
}

func TestWorkflow_HandlePushWorkflow(t *testing.T) {
	tester, err := newWorkflowTester(t)
	require.NoError(t, err)

	tester.mocks.callback.EXPECT().SetRepoVisibility(true).Return()
	tester.mocks.callback.EXPECT().WatchSpaceChange(mock.Anything, &types.GiteaCallbackPushReq{}).Return(nil)
	tester.mocks.callback.EXPECT().WatchAgentChange(mock.Anything, &types.GiteaCallbackPushReq{}).Return(nil)
	tester.mocks.callback.EXPECT().SyncRepositoryPackage(mock.Anything, &types.GiteaCallbackPushReq{}).Return(nil)
	tester.mocks.callback.EXPECT().WatchRepoRelation(mock.Anything, &types.GiteaCallbackPushReq{}).Return(nil)
	tester.mocks.callback.EXPECT().GenSyncVersion(mock.Anything, &types.GiteaCallbackPushReq{}).Return(nil)
	tester.mocks.callback.EXPECT().SetRepoUpdateTime(mock.Anything, &types.GiteaCallbackPushReq{}).Return(nil)
	tester.mocks.callback.EXPECT().UpdateRepoInfos(mock.Anything, &types.GiteaCallbackPushReq{}).Return(nil)
	tester.mocks.callback.EXPECT().SensitiveCheck(mock.Anything, &types.GiteaCallbackPushReq{}).Return(nil)
	tester.mocks.callback.EXPECT().MCPScan(mock.Anything, &types.GiteaCallbackPushReq{}).Return(nil)
	tester.mocks.callback.EXPECT().CalculateRepoSize(mock.Anything, &types.GiteaCallbackPushReq{}).Return(nil)

	tester.env.ExecuteWorkflow(workflow.HandlePushWorkflow, &types.GiteaCallbackPushReq{})
	require.True(t, tester.env.IsWorkflowCompleted())
	require.NoError(t, tester.env.GetWorkflowError())

}

func TestWorkflow_HandlePushWorkflowContinuesWhenPackageSyncFails(t *testing.T) {
	tester, err := newWorkflowTester(t)
	require.NoError(t, err)

	req := &types.GiteaCallbackPushReq{}
	tester.mocks.callback.EXPECT().SetRepoVisibility(true).Return()
	tester.mocks.callback.EXPECT().WatchSpaceChange(mock.Anything, req).Return(nil)
	tester.mocks.callback.EXPECT().WatchAgentChange(mock.Anything, req).Return(nil)
	tester.mocks.callback.EXPECT().SyncRepositoryPackage(mock.Anything, req).Return(errors.New("package sync failed"))
	tester.mocks.callback.EXPECT().WatchRepoRelation(mock.Anything, req).Return(nil)
	tester.mocks.callback.EXPECT().GenSyncVersion(mock.Anything, req).Return(nil)
	tester.mocks.callback.EXPECT().SetRepoUpdateTime(mock.Anything, req).Return(nil)
	tester.mocks.callback.EXPECT().UpdateRepoInfos(mock.Anything, req).Return(nil)
	tester.mocks.callback.EXPECT().SensitiveCheck(mock.Anything, req).Return(nil)
	tester.mocks.callback.EXPECT().MCPScan(mock.Anything, req).Return(nil)
	tester.mocks.callback.EXPECT().CalculateRepoSize(mock.Anything, req).Return(nil)

	tester.env.ExecuteWorkflow(workflow.HandlePushWorkflow, req)
	require.True(t, tester.env.IsWorkflowCompleted())
	require.NoError(t, tester.env.GetWorkflowError())
}

// publicationScheduleRecorder captures schedule registration in every edition.
type publicationScheduleRecorder struct{ options []client.ScheduleOptions }

// Create records schedule options without contacting a Temporal server.
func (s *publicationScheduleRecorder) Create(_ context.Context, options client.ScheduleOptions) (client.ScheduleHandle, error) {
	s.options = append(s.options, options)
	return nil, nil
}

// testPendingModelPublicationSchedule verifies the edition's original publication scope.
func testPendingModelPublicationSchedule(t *testing.T, wantRegistered bool) {
	t.Helper()
	recorder := &publicationScheduleRecorder{}
	temporalClient := mocktemporal.NewMockClient(t)
	temporalClient.EXPECT().GetScheduleClient().Return(recorder)
	cfg := &config.Config{}
	cfg.CronJob.PublicModelRepoCronExpression = "* * * * *"
	require.NoError(t, workflow.RegisterCronJobs(cfg, temporalClient))
	for _, options := range recorder.options {
		if options.ID != "public-model-repo-schedule" {
			continue
		}
		require.True(t, wantRegistered, "non-SaaS editions must not register automatic model publication")
		require.Equal(t, []string{"* * * * *"}, options.Spec.CronExpressions)
		action, ok := options.Action.(*client.ScheduleWorkflowAction)
		require.True(t, ok)
		require.Equal(t, "public-model-repo-workflow", action.ID)
		require.Equal(t, workflow.CronJobQueueName, action.TaskQueue)
		return
	}
	require.False(t, wantRegistered, "SaaS model publication schedule is missing")
}

// publicationWorkflowRecorder records publication registration while retaining Temporal's test registry.
type publicationWorkflowRecorder struct {
	*testsuite.TestWorkflowEnvironment
	publicationRegistered         bool
	publicationActivityRegistered bool
}

// RegisterActivity verifies that publication activities remain restricted to SaaS.
func (r *publicationWorkflowRecorder) RegisterActivity(a interface{}) {
	if _, ok := reflect.TypeOf(a).MethodByName("PublicModelRepo"); ok {
		r.publicationActivityRegistered = true
	}
	r.TestWorkflowEnvironment.RegisterActivity(a)
}

// RegisterWorkflow observes the real worker registration calls without running workflows.
func (r *publicationWorkflowRecorder) RegisterWorkflow(w interface{}) {
	if strings.HasSuffix(runtime.FuncForPC(reflect.ValueOf(w).Pointer()).Name(), ".PublicModelRepoWorkflow") {
		r.publicationRegistered = true
	}
	r.TestWorkflowEnvironment.RegisterWorkflow(w)
}

func (s *publicationScheduleRecorder) GetHandle(context.Context, string) client.ScheduleHandle {
	panic("unexpected GetHandle")
}
