package gitaly

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
)

func TestGitalyFile_CommitFilesInitialCommitHookActor(t *testing.T) {
	tester := newGitalyTester(t)
	ctx := context.Background()
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").
		Return(&database.Repository{ID: 1}, nil)
	stream := &MockGrpcStreamClientFull[*gitalypb.UserCommitFilesRequest, *gitalypb.UserCommitFilesResponse]{
		data: []*gitalypb.UserCommitFilesResponse{{BranchUpdate: &gitalypb.OperationBranchUpdate{CommitId: "result"}}},
	}
	tester.mocks.operationClient.EXPECT().UserCommitFiles(mock.Anything).Return(stream, nil)

	err := tester.CommitFiles(ctx, gitserver.CommitFilesReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo, Revision: "main",
	})
	require.NoError(t, err)
	require.Equal(t, "user-000", stream.sends[0].GetHeader().GetUser().GetGlId())
}

func TestGitalyFile_CommitFilesSetsStartSha(t *testing.T) {
	tester := newGitalyTester(t)
	ctx := context.Background()

	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").
		Return(&database.Repository{ID: 1, Hashed: false}, nil)

	stream := &MockGrpcStreamClientFull[*gitalypb.UserCommitFilesRequest, *gitalypb.UserCommitFilesResponse]{
		data: []*gitalypb.UserCommitFilesResponse{{BranchUpdate: &gitalypb.OperationBranchUpdate{CommitId: "result"}}},
	}
	tester.mocks.operationClient.EXPECT().UserCommitFiles(mock.Anything).Return(stream, nil)

	sha, err := tester.CommitFilesWithResult(ctx, gitserver.CommitFilesReq{
		Namespace:     "ns",
		Name:          "n",
		RepoType:      types.ModelRepo,
		Revision:      "__staging_1_x",
		StartSha:      "abc123",
		CommitSession: true,
		Username:      "u",
		Email:         "u@example.com",
		Message:       "msg",
		Files: []gitserver.CommitFile{
			{Path: "a.txt", Content: "YQ==", Action: gitserver.CommitActionCreate},
		},
	})
	require.NoError(t, err)
	require.Equal(t, "result", sha)
	require.NotEmpty(t, stream.sends)

	header := stream.sends[0].GetHeader()
	require.NotNil(t, header)
	require.Equal(t, "user-0", header.GetUser().GetGlId())
	require.Equal(t, "abc123", header.StartSha)
	require.Equal(t, "abc123", header.ExpectedOldOid)
	require.False(t, header.Force)
	require.Equal(t, []byte("__staging_1_x"), header.BranchName)
}

type commitFilesFailureStream struct {
	MockGrpcStreamClientFull[*gitalypb.UserCommitFilesRequest, *gitalypb.UserCommitFilesResponse]
	err error
}

func (s *commitFilesFailureStream) CloseAndRecv() (*gitalypb.UserCommitFilesResponse, error) {
	return nil, s.err
}

func TestCommitFilesWithResultFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		code     codes.Code
		conflict bool
	}{
		{"reference moved", codes.FailedPrecondition, true},
		{"hook rejected", codes.PermissionDenied, false},
		{"index rejected", codes.AlreadyExists, false},
		{"missing commit ID", codes.OK, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := newGitalyTester(t)
			tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{ID: 1}, nil)
			stream := &commitFilesFailureStream{err: status.Error(tc.code, tc.name)}
			tester.mocks.operationClient.EXPECT().UserCommitFiles(mock.Anything).Return(stream, nil)
			sha, err := tester.CommitFilesWithResult(context.Background(), gitserver.CommitFilesReq{Namespace: "ns", Name: "n", RepoType: types.ModelRepo, StartSha: "parent"})
			require.Error(t, err)
			require.Empty(t, sha)
			require.Equal(t, tc.conflict, errors.Is(err, gitserver.ErrBranchUpdateConflict))
		})
	}
}

func TestGitalyClient_SquashCommit(t *testing.T) {
	tester := newGitalyTester(t)
	ctx := context.Background()

	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").
		Return(&database.Repository{ID: 1, Hashed: false}, nil)
	tester.mocks.operationClient.EXPECT().UserSquash(mock.Anything, mock.MatchedBy(func(req *gitalypb.UserSquashRequest) bool {
		return req.GetStartSha() == "start-sha" &&
			req.GetEndSha() == "end-sha" &&
			string(req.GetCommitMessage()) == "squash message" &&
			req.GetRepository().GetRelativePath() == "models_ns/n.git" &&
			req.GetRepository().GetGlRepository() == "models/ns/n" &&
			req.GetUser().GetGlUsername() == "u" &&
			string(req.GetAuthor().GetName()) == "u" &&
			string(req.GetAuthor().GetEmail()) == "u@example.com"
	})).Return(&gitalypb.UserSquashResponse{SquashSha: "squash-sha"}, nil)

	sha, err := tester.SquashCommit(ctx, gitserver.SquashCommitReq{
		Namespace: "ns",
		Name:      "n",
		RepoType:  types.ModelRepo,
		Username:  "u",
		Email:     "u@example.com",
		StartSha:  "start-sha",
		EndSha:    "end-sha",
		Message:   "squash message",
	})
	require.NoError(t, err)
	require.Equal(t, "squash-sha", sha)
}

func TestGitalyClient_FFBranch(t *testing.T) {
	newRequest := func() gitserver.FFBranchReq {
		return gitserver.FFBranchReq{
			Namespace:      "ns",
			Name:           "n",
			RepoType:       types.ModelRepo,
			Username:       "u",
			Email:          "u@example.com",
			Branch:         "main",
			CommitID:       "new-sha",
			ExpectedOldOid: "old-sha",
		}
	}

	t.Run("success", func(t *testing.T) {
		tester := newGitalyTester(t)
		tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").
			Return(&database.Repository{ID: 1, Hashed: false}, nil)
		tester.mocks.operationClient.EXPECT().UserFFBranch(mock.Anything, mock.MatchedBy(func(req *gitalypb.UserFFBranchRequest) bool {
			return string(req.GetBranch()) == "main" &&
				req.GetCommitId() == "new-sha" &&
				req.GetExpectedOldOid() == "old-sha" &&
				req.GetRepository().GetRelativePath() == "models_ns/n.git"
		})).Return(&gitalypb.UserFFBranchResponse{
			BranchUpdate: &gitalypb.OperationBranchUpdate{CommitId: "new-sha"},
		}, nil)

		require.NoError(t, tester.FFBranch(context.Background(), newRequest()))
	})

	t.Run("pre receive rejection", func(t *testing.T) {
		tester := newGitalyTester(t)
		tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").
			Return(&database.Repository{ID: 1, Hashed: false}, nil)
		tester.mocks.operationClient.EXPECT().UserFFBranch(mock.Anything, mock.Anything).
			Return(&gitalypb.UserFFBranchResponse{PreReceiveError: "denied"}, nil)

		err := tester.FFBranch(context.Background(), newRequest())
		require.ErrorIs(t, err, gitserver.ErrPreReceiveRejected)
	})

	t.Run("concurrent update", func(t *testing.T) {
		tester := newGitalyTester(t)
		tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").
			Return(&database.Repository{ID: 1, Hashed: false}, nil)
		// Gitaly swallows ref update races and returns an empty response.
		tester.mocks.operationClient.EXPECT().UserFFBranch(mock.Anything, mock.Anything).
			Return(&gitalypb.UserFFBranchResponse{}, nil)

		err := tester.FFBranch(context.Background(), newRequest())
		require.ErrorIs(t, err, gitserver.ErrBranchUpdateConflict)
	})
}

func TestSessionCleanupBindsRepositoryAndTip(t *testing.T) {
	ctx := context.Background()
	list := gitserver.GetBranchesReq{RepoType: types.ModelRepo, Namespace: "ns", Name: "r", ExpectedRepoID: 12}
	del := gitserver.DeleteBranchReq{RepoType: list.RepoType, Namespace: list.Namespace, Name: list.Name, ExpectedRepoID: list.ExpectedRepoID, ExpectedOldOID: "expected", Ref: "stage", CommitSession: true}
	t.Run("path reassigned", func(t *testing.T) {
		tester := newGitalyTester(t)
		tester.mocks.repoStore.EXPECT().FindByPath(ctx, list.RepoType, list.Namespace, list.Name).Return(&database.Repository{ID: 13, Hashed: true}, nil).Times(3)
		_, err := tester.GetRepoBranches(ctx, list)
		require.ErrorContains(t, err, "expected ID 12")
		require.ErrorContains(t, tester.DeleteRepoBranch(ctx, del), "expected ID 12")
		require.ErrorContains(t, tester.CreateBranch(ctx, gitserver.CreateBranchReq{RepoType: list.RepoType, Namespace: list.Namespace, Name: list.Name, ExpectedRepoID: list.ExpectedRepoID}), "expected ID 12")
	})
	t.Run("same repository", func(t *testing.T) {
		tester := newGitalyTester(t)
		tester.mocks.repoStore.EXPECT().FindByPath(ctx, list.RepoType, list.Namespace, list.Name).Return(&database.Repository{ID: 12, Hashed: true}, nil).Once()
		tester.mocks.operationClient.EXPECT().UserDeleteBranch(ctx, mock.MatchedBy(func(req *gitalypb.UserDeleteBranchRequest) bool {
			return req.ExpectedOldOid == del.ExpectedOldOID &&
				req.Repository.RelativePath == common.BuildHashedRelativePath(12) &&
				req.GetUser().GetGlId() == "user-0"
		})).Return(&gitalypb.UserDeleteBranchResponse{}, nil).Once()
		require.NoError(t, tester.DeleteRepoBranch(ctx, del))
	})
}

func TestCommitPathLookupOnlyReadsRequestedBlobMetadata(t *testing.T) {
	tester := newGitalyTester(t)
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{ID: 1}, nil)
	names := []string{"existing", "dir", "missing"}
	tester.mocks.blobClient.EXPECT().GetBlobs(mock.Anything, mock.MatchedBy(func(req *gitalypb.GetBlobsRequest) bool {
		require.Zero(t, req.Limit)
		require.Len(t, req.RevisionPaths, len(names))
		for i, p := range req.RevisionPaths {
			require.Equal(t, "tip", p.Revision)
			require.Equal(t, names[i], string(p.Path))
		}
		return true
	})).Return(&MockGrpcStreamClient[*gitalypb.GetBlobsResponse]{data: []*gitalypb.GetBlobsResponse{
		{Path: []byte("existing"), Type: gitalypb.ObjectType_BLOB, Oid: "existing-oid"},
		{Path: []byte("dir"), Type: gitalypb.ObjectType_TREE, Oid: "tree-oid"},
		{Path: []byte("missing")},
	}}, nil)
	files, err := tester.GetFilesByRevisionAndPaths(context.Background(), gitserver.GetFilesByRevisionAndPathsReq{
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo, Revision: "tip", Paths: names, PathsOnly: true,
	})
	require.NoError(t, err)
	require.Equal(t, []*types.File{{Path: "existing"}}, files)
}

func TestUploadPathReplacement(t *testing.T) {
	ctx := context.Background()
	c := newGitalyTester(t)
	c.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "model").Return(&database.Repository{ID: 13, Hashed: true}, nil).Times(3)
	_, err := c.GetTree(ctx, types.GetTreeRequest{RepoType: types.ModelRepo, Namespace: "ns", Name: "model", Ref: "sha", ExpectedRepoID: 12})
	require.ErrorContains(t, err, "expected ID 12")
	_, _, err = c.GetRepoFileReader(ctx, gitserver.GetRepoInfoByPathReq{RepoType: types.ModelRepo, Namespace: "ns", Name: "model", Ref: "sha", ExpectedRepoID: 12})
	require.ErrorContains(t, err, "expected ID 12")
	err = c.SetDefaultBranch(ctx, gitserver.SetDefaultBranchReq{RepoType: types.ModelRepo, Namespace: "ns", Name: "model", BranchName: "dev", ExpectedRepoID: 12, RelativePath: "locked.git"})
	require.ErrorContains(t, err, "expected ID 12")
}
