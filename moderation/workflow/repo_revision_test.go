package workflow

import (
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/moderation/workflow/activity"
	"opencsg.com/csghub-server/moderation/workflow/common"
)

func TestRepoRevisionWorkflow(t *testing.T) {
	suite := testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	req := common.RepoRevision{Generation: 1, Request: types.RepoModerationRequest{Namespace: "ns", Name: "model", Mode: "incremental", Branch: "main", CommitSHA: "head"}}
	env.RegisterActivity(&activity.RevisionActivities{})
	env.OnActivity(activity.CheckRepoRevisionName, mock.Anything, req).Return(nil).Once()
	env.ExecuteWorkflow(RepoRevisionWorkflow, req)
	require.NoError(t, env.GetWorkflowError())
	env.AssertExpectations(t)
}
