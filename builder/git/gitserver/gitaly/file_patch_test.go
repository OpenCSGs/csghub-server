package gitaly

import (
	"context"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func TestGetFilePatches(t *testing.T) {
	tester := newGitalyTester(t)
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").
		Return(&database.Repository{ID: 1}, nil).Once()
	stream := &MockGrpcStreamClient[*gitalypb.CommitDiffResponse]{
		data: []*gitalypb.CommitDiffResponse{
			{ToPath: []byte("file[1]"), RawPatchData: []byte("-before\n")},
			{RawPatchData: []byte("+after\n"), EndOfPatch: true},
			{FromPath: []byte("binary"), Binary: true, EndOfPatch: true},
			{ToPath: []byte("large"), OverflowMarker: true, EndOfPatch: true},
		},
	}
	tester.mocks.diffClient.EXPECT().CommitDiff(mock.Anything, mock.MatchedBy(func(req *gitalypb.CommitDiffRequest) bool {
		return req.LeftCommitId == "base" && req.RightCommitId == "head" && req.EnforceLimits &&
			string(req.Paths[0]) == ":(literal)file[1]"
	})).Return(stream, nil).Once()

	patches, err := tester.GetFilePatches(context.Background(), gitserver.GetFilePatchesReq{
		GetDiffStatsReq: gitserver.GetDiffStatsReq{
			ExpectedRepoID: 1, RepoType: types.ModelRepo, Namespace: "ns", Name: "n", LeftCommitID: "base", RightCommitID: "head",
		},
		Paths: []string{"file[1]", "binary", "large"},
	})
	require.NoError(t, err)
	require.Equal(t, "-before\n+after\n", patches["file[1]"].Text)
	require.True(t, patches["binary"].Binary)
	require.True(t, patches["large"].Truncated)
}
