package gitaly

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func expectPullRequestRepo(tester *gitalyTester) {
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").
		Return(&database.Repository{ID: 1, Hashed: false}, nil)
}

func TestGitalyPullRequest_FindMergeBase(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	tester.mocks.repoClient.EXPECT().FindMergeBase(mock.Anything, &gitalypb.FindMergeBaseRequest{
		Repository: &gitalypb.Repository{StorageName: "st", RelativePath: "models_ns/n.git"},
		Revisions:  [][]byte{[]byte("left"), []byte("right")},
	}).Return(&gitalypb.FindMergeBaseResponse{Base: "base"}, nil)

	base, err := tester.FindMergeBase(context.Background(), gitserver.GetMergeBaseReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo,
		LeftCommitID: "left", RightCommitID: "right",
	})
	require.NoError(t, err)
	require.Equal(t, "base", base)
}

func TestGitalyPullRequest_DiffStats(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	tester.mocks.diffClient.EXPECT().DiffStats(mock.Anything, &gitalypb.DiffStatsRequest{
		Repository:    &gitalypb.Repository{StorageName: "st", RelativePath: "models_ns/n.git"},
		LeftCommitId:  "left",
		RightCommitId: "right",
	}).Return(&MockGrpcStreamClient[*gitalypb.DiffStatsResponse]{
		data: []*gitalypb.DiffStatsResponse{{
			Stats: []*gitalypb.DiffStats{
				{Path: []byte("a.go"), Additions: 3, Deletions: 1},
				{Path: []byte("b.go"), OldPath: []byte("old.go"), Additions: 1},
			},
		}},
	}, nil)

	stats, err := tester.GetDiffStatsBetweenTwoCommits(context.Background(), gitserver.GetDiffStatsReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo,
		LeftCommitID: "left", RightCommitID: "right",
	})
	require.NoError(t, err)
	require.Equal(t, []gitserver.DiffStat{
		{Path: "a.go", Additions: 3, Deletions: 1},
		{Path: "b.go", OldPath: "old.go", Additions: 1},
	}, stats)
}

func TestGitalyPullRequest_MergeBranch(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	stream := &MockGrpcStreamClientFull[*gitalypb.UserMergeBranchRequest, *gitalypb.UserMergeBranchResponse]{
		data: []*gitalypb.UserMergeBranchResponse{
			{CommitId: "merge"},
			{BranchUpdate: &gitalypb.OperationBranchUpdate{CommitId: "merge"}},
		},
	}
	tester.mocks.operationClient.EXPECT().UserMergeBranch(mock.Anything).Return(stream, nil)

	sha, err := tester.MergeBranch(context.Background(), gitserver.MergeBranchReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo,
		SourceCommitID: "source", TargetBranch: "main", ExpectedOldOID: "old",
		Message: "merge", Username: "alice", Email: "alice@example.com",
		BeforeApply: func(commitSHA string) error {
			require.Equal(t, "merge", commitSHA)
			require.Len(t, stream.sends, 1)
			return nil
		},
	})
	require.NoError(t, err)
	require.Equal(t, "merge", sha)
	require.Len(t, stream.sends, 2)
	require.Equal(t, "models/ns/n", stream.sends[0].GetRepository().GetGlRepository())
	require.Equal(t, "user-000", stream.sends[0].GetUser().GetGlId())
	require.False(t, stream.sends[0].GetApply())
	require.True(t, stream.sends[1].GetApply())
}

func TestGitalyPullRequest_MergeDoesNotApplyBeforeAttemptIsSaved(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	stream := &MockGrpcStreamClientFull[*gitalypb.UserMergeBranchRequest, *gitalypb.UserMergeBranchResponse]{
		data: []*gitalypb.UserMergeBranchResponse{{CommitId: "merge"}},
	}
	tester.mocks.operationClient.EXPECT().UserMergeBranch(mock.Anything).Return(stream, nil)
	storeErr := errors.New("could not save attempt")
	_, err := tester.MergeBranch(context.Background(), gitserver.MergeBranchReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo, SourceCommitID: "source",
		TargetBranch: "main", ExpectedOldOID: "old", Message: "merge",
		BeforeApply: func(string) error { return storeErr },
	})
	require.ErrorIs(t, err, storeErr)
	require.Len(t, stream.sends, 1)
}

type mergeFailureStream struct {
	MockGrpcStreamClientFull[*gitalypb.UserMergeBranchRequest, *gitalypb.UserMergeBranchResponse]
	err error
}

func (s *mergeFailureStream) Recv() (*gitalypb.UserMergeBranchResponse, error) {
	if s.index < len(s.data) {
		return s.MockGrpcStreamClientFull.Recv()
	}
	return nil, s.err
}

func TestGitalyPullRequest_MergeBranchConflict(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	tester.mocks.operationClient.EXPECT().UserMergeBranch(mock.Anything).
		Return(&mergeFailureStream{err: status.Error(codes.FailedPrecondition, "conflict")}, nil)

	_, err := tester.MergeBranch(context.Background(), gitserver.MergeBranchReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo,
		SourceCommitID: "source", TargetBranch: "main",
	})
	require.ErrorIs(t, err, gitserver.ErrMergeConflict)
}

func TestGitalyPullRequest_MergeApplyHookFailure(t *testing.T) {
	customHook := func(stage gitalypb.CustomHookError_HookType) *gitalypb.UserMergeBranchError {
		return &gitalypb.UserMergeBranchError{Error: &gitalypb.UserMergeBranchError_CustomHook{
			CustomHook: &gitalypb.CustomHookError{HookType: stage},
		}}
	}
	accessCheck := &gitalypb.UserMergeBranchError{Error: &gitalypb.UserMergeBranchError_AccessCheck{
		AccessCheck: &gitalypb.AccessCheckError{ErrorMessage: "denied"},
	}}
	for _, tc := range []struct {
		name     string
		code     codes.Code
		detail   *gitalypb.UserMergeBranchError
		rejected bool
	}{
		{"access check", codes.PermissionDenied, accessCheck, true},
		{"pre-receive", codes.PermissionDenied, customHook(gitalypb.CustomHookError_HOOK_TYPE_PRERECEIVE), true},
		{"update", codes.PermissionDenied, customHook(gitalypb.CustomHookError_HOOK_TYPE_UPDATE), true},
		{"post-receive", codes.PermissionDenied, customHook(gitalypb.CustomHookError_HOOK_TYPE_POSTRECEIVE), false},
		{"unknown stage", codes.PermissionDenied, customHook(gitalypb.CustomHookError_HOOK_TYPE_UNSPECIFIED), false},
		{"no details", codes.PermissionDenied, nil, false},
		{"unexpected status", codes.Internal, accessCheck, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := newGitalyTester(t)
			expectPullRequestRepo(tester)
			st := status.New(tc.code, "hook failed")
			if tc.detail != nil {
				var err error
				st, err = st.WithDetails(tc.detail)
				require.NoError(t, err)
			}
			stream := &mergeFailureStream{err: st.Err()}
			stream.data = []*gitalypb.UserMergeBranchResponse{{CommitId: "prepared"}}
			tester.mocks.operationClient.EXPECT().UserMergeBranch(mock.Anything).Return(stream, nil).Once()
			_, err := tester.MergeBranch(context.Background(), gitserver.MergeBranchReq{
				Namespace: "ns", Name: "n", RepoType: types.ModelRepo, TargetBranch: "main", SourceCommitID: "source",
			})
			require.Error(t, err)
			require.Equal(t, tc.rejected, errors.Is(err, gitserver.ErrPreReceiveRejected))
			require.ErrorIs(t, err, stream.err)
			require.Len(t, stream.sends, 2)
			require.True(t, stream.sends[1].GetApply())
		})
	}
}

func TestGitalyPullRequest_MergeApplyReferenceUpdate(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		want          error
	}{
		{"expected old OID mismatch", "reference update: reference does not point to expected object", gitserver.ErrBranchUpdateConflict},
		{"lost commit acknowledgement", `reference update: state update to "commit" failed: EOF`, gitserver.ErrBranchUpdateUnconfirmed},
		{"unspecified phase", "reference update failed", gitserver.ErrBranchUpdateUnconfirmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := newGitalyTester(t)
			expectPullRequestRepo(tester)
			update := &gitalypb.ReferenceUpdateError{ReferenceName: []byte("refs/heads/main"), OldOid: "target", NewOid: "prepared"}
			st, err := status.New(codes.FailedPrecondition, tc.message).WithDetails(&gitalypb.UserMergeBranchError{
				Error: &gitalypb.UserMergeBranchError_ReferenceUpdate{ReferenceUpdate: update},
			})
			require.NoError(t, err)
			stream := &mergeFailureStream{err: st.Err()}
			stream.data = []*gitalypb.UserMergeBranchResponse{{CommitId: "prepared"}}
			tester.mocks.operationClient.EXPECT().UserMergeBranch(mock.Anything).Return(stream, nil).Once()
			_, err = tester.MergeBranch(context.Background(), gitserver.MergeBranchReq{
				Namespace: "ns", Name: "n", RepoType: types.ModelRepo, TargetBranch: "main", SourceCommitID: "source", ExpectedOldOID: "target",
			})
			require.ErrorIs(t, err, tc.want)
			require.Len(t, stream.sends, 2)
			require.True(t, stream.sends[1].GetApply())
		})
	}
}

func TestGitalyPullRequest_MergeMissingAcknowledgement(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	stream := &MockGrpcStreamClientFull[*gitalypb.UserMergeBranchRequest, *gitalypb.UserMergeBranchResponse]{
		data: []*gitalypb.UserMergeBranchResponse{{CommitId: "prepared"}, {}},
	}
	tester.mocks.operationClient.EXPECT().UserMergeBranch(mock.Anything).Return(stream, nil).Once()
	_, err := tester.MergeBranch(context.Background(), gitserver.MergeBranchReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo, TargetBranch: "main", SourceCommitID: "source",
	})
	require.ErrorContains(t, err, "did not acknowledge")
	require.NotErrorIs(t, err, gitserver.ErrBranchUpdateConflict)
}

func TestGitalyPullRequest_FastForwardBranch(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	tester.mocks.operationClient.EXPECT().UserFFBranch(mock.Anything, mock.MatchedBy(func(req *gitalypb.UserFFBranchRequest) bool {
		return req.GetRepository().GetGlRepository() == "models/ns/n"
	})).
		Return(&gitalypb.UserFFBranchResponse{BranchUpdate: &gitalypb.OperationBranchUpdate{CommitId: "source"}}, nil)

	err := tester.FastForwardBranch(context.Background(), gitserver.FastForwardBranchReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo,
		SourceCommitID: "source", TargetBranch: "main",
	})
	require.NoError(t, err)
}

func TestGitalyPullRequest_RejectsMismatchedAcknowledgement(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	tester.mocks.operationClient.EXPECT().UserFFBranch(mock.Anything, mock.Anything).
		Return(&gitalypb.UserFFBranchResponse{BranchUpdate: &gitalypb.OperationBranchUpdate{CommitId: "other"}}, nil)
	err := tester.FastForwardBranch(context.Background(), gitserver.FastForwardBranchReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo, SourceCommitID: "source", TargetBranch: "main",
	})
	require.ErrorContains(t, err, "did not acknowledge")
}

func TestGitalyPullRequest_FastForwardEmptyTransactionResult(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	tester.mocks.operationClient.EXPECT().UserFFBranch(mock.Anything, mock.Anything).Return(&gitalypb.UserFFBranchResponse{}, nil).Once()
	err := tester.FastForwardBranch(context.Background(), gitserver.FastForwardBranchReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo, SourceCommitID: "source", TargetBranch: "main",
	})
	require.ErrorIs(t, err, gitserver.ErrBranchUpdateUnconfirmed)
}

func TestGitalyPullRequest_FastForwardBranchRejectsNonFastForward(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	tester.mocks.operationClient.EXPECT().UserFFBranch(mock.Anything, mock.Anything).
		Return(nil, status.Error(codes.FailedPrecondition, "not fast forward"))

	err := tester.FastForwardBranch(context.Background(), gitserver.FastForwardBranchReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo,
		SourceCommitID: "source", TargetBranch: "main",
	})
	require.ErrorIs(t, err, gitserver.ErrNotFastForward)
}

func TestGitalyPullRequest_SquashCommits(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	tester.mocks.operationClient.EXPECT().UserSquash(mock.Anything, mock.MatchedBy(func(req *gitalypb.UserSquashRequest) bool {
		return req.GetStartSha() == "start" && req.GetEndSha() == "end" &&
			string(req.GetAuthor().GetName()) == "alice" &&
			req.GetUser().GetGlId() == "user-000"
	})).Return(&gitalypb.UserSquashResponse{SquashSha: "squash"}, nil)

	sha, err := tester.SquashCommits(context.Background(), gitserver.SquashCommitsReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo,
		StartSHA: "start", EndSHA: "end", Message: "squash",
		AuthorName: "alice", AuthorEmail: "alice@example.com",
		Username: "bob", Email: "bob@example.com",
	})
	require.NoError(t, err)
	require.Equal(t, "squash", sha)
}

func TestGitalyPullRequest_DiffStatsError(t *testing.T) {
	tester := newGitalyTester(t)
	expectPullRequestRepo(tester)
	tester.mocks.diffClient.EXPECT().DiffStats(mock.Anything, mock.Anything).
		Return(nil, errors.New("boom"))

	_, err := tester.GetDiffStatsBetweenTwoCommits(context.Background(), gitserver.GetDiffStatsReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo,
	})
	require.ErrorContains(t, err, "boom")
}
