//go:build !ee && !saas

package component

import (
	"testing"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func TestSpaceBuildAndRunCEKeepsBranchAndTag(t *testing.T) {
	build := types.ImageBuilderRequest{GitRef: "main", SpaceName: "sample", LastCommitID: "1234567"}
	require.NoError(t, validateSpaceBuild(build))
	wf, err := wfTemplateForImageBuilder(&config.Config{}, build, "", "test")
	require.NoError(t, err)
	require.Empty(t, wf.Spec.Templates[1].Outputs.Parameters)
	wf.Status.Phase = v1alpha1.WorkflowSucceeded
	wf.Status.Message = "succeeded"
	event := buildResult(wf, &buildIdentity{OrgName: "Acme", SpaceName: "Sample", RepoID: 1, CommitSHA: build.LastCommitID})
	require.Equal(t, "acme-sample-1:1234567", event.ImagetPath)
	require.Equal(t, "succeeded", event.Message)
	require.Empty(t, event.ImageDigest)
	req := types.SVCRequest{RepoType: string(types.SpaceRepo), ImageID: "example:latest", Env: map[string]string{"REVISION": "main", "PIP_INDEX_URL": "legacy"}}
	require.NoError(t, prepareSpaceRun(&req))
	require.Equal(t, "main", req.Env["REVISION"])
	require.NotContains(t, req.Env, "CSGHUB_PINNED_SPACE")
	require.Equal(t, "legacy", req.Env["PIP_INDEX_URL"])
}
