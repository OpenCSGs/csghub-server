package callback

import (
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

func TestPrepareRepoCheck(t *testing.T) {
	push := &types.GiteaCallbackPushReq{Ref: "refs/heads/main", Repository: types.GiteaCallbackPushReq_Repository{DefaultBranch: "main"}, HeadCommit: types.GiteaCallbackPushReq_HeadCommit{Id: "abc"}}
	var check types.RepoModerationRequest
	require.True(t, prepareRepoCheck(push, &check))
	require.Equal(t, types.RepoModerationRequest{Mode: "incremental", Branch: "main", CommitSHA: "abc"}, check)
	for _, ref := range []string{"refs/heads/dev", "refs/tags/main"} {
		push.Ref = ref
		require.False(t, prepareRepoCheck(push, &check))
	}

	nested := &types.GiteaCallbackPushReq{
		Ref:        "refs/heads/refs/release",
		Repository: types.GiteaCallbackPushReq_Repository{DefaultBranch: "refs/release"},
		HeadCommit: types.GiteaCallbackPushReq_HeadCommit{Id: "def"},
	}
	var nestedCheck types.RepoModerationRequest
	require.True(t, prepareRepoCheck(nested, &nestedCheck))
	require.Equal(t, types.RepoModerationRequest{Mode: "incremental", Branch: "refs/release", CommitSHA: "def"}, nestedCheck)
	for _, ref := range []string{"refs/tags/refs/release", "refs/heads/refs/other", "refs/other"} {
		nested.Ref = ref
		require.False(t, prepareRepoCheck(nested, &nestedCheck))
	}

	// Mirror callbacks populate Ref with the unqualified default branch name, including refs/- and refs/heads/-prefixed branches,
	// without entering WatchRepoRelation (which only processes refs/heads/main).
	for _, branch := range []string{"main", "refs/release", "refs/heads/release"} {
		mirrorPush := &types.GiteaCallbackPushReq{
			Ref:        branch,
			Repository: types.GiteaCallbackPushReq_Repository{DefaultBranch: branch},
			HeadCommit: types.GiteaCallbackPushReq_HeadCommit{Id: "fed"},
			Commits:    []types.GiteaCallbackPushReq_Commit{{Added: []string{types.ReadmeFileName}}},
		}
		require.NoError(t, WatchRepoRelation(mirrorPush, nil, nil, nil).Run())
		var mirrorCheck types.RepoModerationRequest
		require.True(t, prepareRepoCheck(mirrorPush, &mirrorCheck))
		require.Equal(t, types.RepoModerationRequest{Mode: "incremental", Branch: branch, CommitSHA: "fed"}, mirrorCheck)
	}

	// Normal push to a refs/heads/-prefixed default branch and rejection of non-default/tag refs.
	headsPrefixed := &types.GiteaCallbackPushReq{
		Ref:        "refs/heads/refs/heads/release",
		Repository: types.GiteaCallbackPushReq_Repository{DefaultBranch: "refs/heads/release"},
		HeadCommit: types.GiteaCallbackPushReq_HeadCommit{Id: "123"},
	}
	var headsCheck types.RepoModerationRequest
	require.True(t, prepareRepoCheck(headsPrefixed, &headsCheck))
	require.Equal(t, types.RepoModerationRequest{Mode: "incremental", Branch: "refs/heads/release", CommitSHA: "123"}, headsCheck)
	for _, ref := range []string{"refs/heads/other", "refs/tags/refs/heads/release", "refs/other"} {
		headsPrefixed.Ref = ref
		require.False(t, prepareRepoCheck(headsPrefixed, &headsCheck))
	}
}
