package gitaly

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/sjson"
	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	gitalypb_mock "opencsg.com/csghub-server/_mocks/gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	database_mock "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type MockGrpcStreamClient[T any] struct {
	grpc.ClientStream
	data  []T
	index int
	// err is returned once data is exhausted, to simulate a stream-level failure.
	err error
}

func (m *MockGrpcStreamClient[T]) Recv() (T, error) {
	var t T
	if m.index >= len(m.data) {
		if m.err != nil {
			return t, m.err
		}
		return t, io.EOF
	}
	t = m.data[m.index]
	m.index += 1
	return t, nil
}

func (m *MockGrpcStreamClient[T]) CloseAndRecv() (T, error) {
	var t T
	if m.index >= len(m.data) {
		return t, io.EOF
	}
	t = m.data[m.index]
	m.index += 1
	return t, nil
}

// R request type, T response type
type MockGrpcStreamClientFull[R any, T any] struct {
	grpc.ClientStream
	data  []T
	index int
	sends []R
}

func (m *MockGrpcStreamClientFull[R, T]) Recv() (T, error) {
	var t T
	if m.index >= len(m.data) {
		return t, io.EOF
	}
	t = m.data[m.index]
	m.index += 1
	return t, nil
}

func (m *MockGrpcStreamClientFull[R, T]) Send(data R) error {
	m.sends = append(m.sends, data)
	return nil
}

func (m *MockGrpcStreamClientFull[R, T]) CloseAndRecv() (T, error) {
	var t T
	if m.index >= len(m.data) {
		return t, io.EOF
	}
	t = m.data[m.index]
	m.index += 1
	return t, nil
}

type gitalyTester struct {
	*Client
	mocks struct {
		repoClient      *gitalypb_mock.MockRepositoryServiceClient
		commitClient    *gitalypb_mock.MockCommitServiceClient
		blobClient      *gitalypb_mock.MockBlobServiceClient
		refClient       *gitalypb_mock.MockRefServiceClient
		diffClient      *gitalypb_mock.MockDiffServiceClient
		operationClient *gitalypb_mock.MockOperationServiceClient
		smartHttpClient *gitalypb_mock.MockSmartHTTPServiceClient
		remoteClient    *gitalypb_mock.MockRemoteServiceClient
		repoStore       *database_mock.MockRepoStore
	}
}

func newGitalyTester(t *testing.T) *gitalyTester {
	tester := &gitalyTester{}
	tester.mocks.repoClient = gitalypb_mock.NewMockRepositoryServiceClient(t)
	tester.mocks.commitClient = gitalypb_mock.NewMockCommitServiceClient(t)
	tester.mocks.blobClient = gitalypb_mock.NewMockBlobServiceClient(t)
	tester.mocks.refClient = gitalypb_mock.NewMockRefServiceClient(t)
	tester.mocks.diffClient = gitalypb_mock.NewMockDiffServiceClient(t)
	tester.mocks.operationClient = gitalypb_mock.NewMockOperationServiceClient(t)
	tester.mocks.smartHttpClient = gitalypb_mock.NewMockSmartHTTPServiceClient(t)
	tester.mocks.remoteClient = gitalypb_mock.NewMockRemoteServiceClient(t)
	tester.mocks.repoStore = database_mock.NewMockRepoStore(t)
	cfg := &config.Config{}
	cfg.Git.MaxArchiveSizeMB = 50
	tester.Client = &Client{
		config:          cfg,
		repoClient:      tester.mocks.repoClient,
		commitClient:    tester.mocks.commitClient,
		blobClient:      tester.mocks.blobClient,
		refClient:       tester.mocks.refClient,
		diffClient:      tester.mocks.diffClient,
		operationClient: tester.mocks.operationClient,
		smartHttpClient: tester.mocks.smartHttpClient,
		remoteClient:    tester.mocks.remoteClient,
		repoStore:       tester.mocks.repoStore,
	}
	tester.config.GitalyServer.Storage = "st"
	return tester
}

func TestGitalyFile_GetRepoFileRaw(t *testing.T) {
	tester := newGitalyTester(t)
	ctx := context.TODO()

	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:     1,
		Hashed: false,
	}, nil)
	tester.mocks.commitClient.EXPECT().TreeEntry(mock.Anything, &gitalypb.TreeEntryRequest{
		Repository: &gitalypb.Repository{
			StorageName:  "st",
			RelativePath: "models_ns/n.git",
		},
		Revision: []byte("main"),
		Path:     []byte("foo"),
	}).Return(&MockGrpcStreamClient[*gitalypb.TreeEntryResponse]{
		data: []*gitalypb.TreeEntryResponse{
			{Data: []byte("go")},
			{Data: []byte("od")},
		},
	}, nil)
	data, err := tester.GetRepoFileRaw(ctx, gitserver.GetRepoInfoByPathReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      "foo",
		RepoType:  types.ModelRepo,
	})
	require.NoError(t, err)
	require.Equal(t, "good", data)
}

func TestGitalyFile_GetRepoFileReader(t *testing.T) {
	tester := newGitalyTester(t)
	ctx := context.TODO()

	mockedStream := &MockGrpcStreamClient[*gitalypb.TreeEntryResponse]{
		data: []*gitalypb.TreeEntryResponse{
			{Data: []byte("go"), Size: 2},
		},
	}
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:     1,
		Hashed: false,
	}, nil)
	tester.mocks.commitClient.EXPECT().TreeEntry(mock.Anything, &gitalypb.TreeEntryRequest{
		Repository: &gitalypb.Repository{
			StorageName:  "st",
			RelativePath: "models_ns/n.git",
		},
		Revision: []byte("main"),
		Path:     []byte("foo"),
		Limit:    6,
	}).Return(mockedStream, nil)
	r, size, err := tester.GetRepoFileReader(ctx, gitserver.GetRepoInfoByPathReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      "foo",
		RepoType:  types.ModelRepo,
		Limit:     6,
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), size)
	p := make([]byte, 2)
	_, err = r.Read(p)
	require.NoError(t, err)
	require.Equal(t, "go", string(p))
}

func TestGitalyFile_GetRepoFileContents(t *testing.T) {
	tester := newGitalyTester(t)
	ctx := context.TODO()

	repo := &gitalypb.Repository{
		StorageName:  "st",
		RelativePath: "models_ns/n.git",
	}
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:     1,
		Hashed: false,
	}, nil)
	tester.mocks.commitClient.EXPECT().TreeEntry(mock.Anything, &gitalypb.TreeEntryRequest{
		Repository: repo,
		Revision:   []byte("main"),
		Path:       []byte("foo"),
	}).Return(&MockGrpcStreamClient[*gitalypb.TreeEntryResponse]{
		data: []*gitalypb.TreeEntryResponse{
			{Data: []byte("go")},
		},
	}, nil)

	tester.mocks.commitClient.EXPECT().ListLastCommitsForTree(mock.Anything, &gitalypb.ListLastCommitsForTreeRequest{
		Repository: repo,
		Revision:   "main",
		Path:       []byte("foo"),
		Limit:      1000,
	}).Return(&MockGrpcStreamClient[*gitalypb.ListLastCommitsForTreeResponse]{
		data: []*gitalypb.ListLastCommitsForTreeResponse{
			{Commits: []*gitalypb.ListLastCommitsForTreeResponse_CommitForTree{
				{PathBytes: []byte("foo"), Commit: &gitalypb.GitCommit{
					Author: &gitalypb.CommitAuthor{
						Name: []byte("user1"),
					},
					Committer: &gitalypb.CommitAuthor{
						Name: []byte("user2"),
					},
					Subject: []byte("foo"),
				}},
			}},
		},
	}, nil)
	tester.mocks.blobClient.EXPECT().GetBlobs(mock.Anything, &gitalypb.GetBlobsRequest{
		Repository: repo,
		RevisionPaths: []*gitalypb.GetBlobsRequest_RevisionPath{
			{Revision: "main", Path: []byte("foo")},
		},
		Limit: 1024,
	}).Return(&MockGrpcStreamClient[*gitalypb.GetBlobsResponse]{
		data: []*gitalypb.GetBlobsResponse{
			{Path: []byte("foo"), Mode: 1, Oid: "o1"},
		},
	}, nil)

	file, err := tester.GetRepoFileContents(ctx, gitserver.GetRepoInfoByPathReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      "foo",
		RepoType:  types.ModelRepo,
	})
	require.NoError(t, err)
	require.Equal(t, &types.File{
		Name: "foo",
		Type: "dir",
		Commit: types.Commit{
			CommitterName: "user2",
			AuthorName:    "user1",
			Message:       "foo",
			AuthoredDate:  "1970-01-01T00:00:00Z",
			CommitterDate: "1970-01-01T00:00:00Z",
			CreatedAt:     "1970-01-01T00:00:00Z",
		},
		Path:    "foo",
		Mode:    "1",
		SHA:     "o1",
		Content: "Z28=",
	}, file)
}

func TestGitalyFile_CreateRepoFilePreReceiveError(t *testing.T) {
	tester := newGitalyTester(t)
	stream := &MockGrpcStreamClientFull[*gitalypb.UserCommitFilesRequest, *gitalypb.UserCommitFilesResponse]{
		data: []*gitalypb.UserCommitFilesResponse{{PreReceiveError: "model upload rejected"}},
	}
	tester.mocks.operationClient.EXPECT().UserCommitFiles(mock.Anything).Return(stream, nil).Once()
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{ID: 1}, nil).Once()
	err := tester.CreateRepoFile(&types.CreateFileReq{Namespace: "ns", Name: "n", Username: "name", Branch: "main", Message: "new", FilePath: "README.md", Content: "YWJj", RepoType: types.ModelRepo, UserId: 1})
	require.ErrorIs(t, err, gitserver.ErrPreReceiveRejected)
	require.ErrorContains(t, err, "model upload rejected")
}

func TestGitalyFile_CreateRepoFile(t *testing.T) {
	tester := newGitalyTester(t)

	m := &MockGrpcStreamClientFull[
		*gitalypb.UserCommitFilesRequest, *gitalypb.UserCommitFilesResponse,
	]{data: []*gitalypb.UserCommitFilesResponse{{}}}
	tester.mocks.operationClient.EXPECT().UserCommitFiles(mock.Anything).Return(
		m, nil,
	)
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:     1,
		Hashed: false,
	}, nil)
	err := tester.CreateRepoFile(&types.CreateFileReq{
		Namespace: "ns",
		Name:      "n",
		Username:  "name",
		Branch:    "main",
		Message:   "new",
		FilePath:  "foo",
		Content:   "bar",
		RepoType:  types.ModelRepo,
		UserId:    1,
	})
	require.NoError(t, err)
	repository := &gitalypb.Repository{
		StorageName:  "st",
		RelativePath: "models_ns/n.git",
		GlRepository: "models/ns/n",
	}

	header := &gitalypb.UserCommitFilesRequestHeader{
		Repository: repository,
		User: &gitalypb.User{
			GlId:       "user-1",
			Name:       []byte("name"),
			GlUsername: "name",
		},
		BranchName:       []byte("main"),
		CommitMessage:    []byte("new"),
		CommitAuthorName: []byte("name"),
		StartBranchName:  []byte("main"),
		Timestamp:        timestamppb.New(time.Now()),
	}

	actions := []*gitalypb.UserCommitFilesRequest{
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Header{
				Header: header,
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Header{
						Header: &gitalypb.UserCommitFilesActionHeader{
							Action:        gitalypb.UserCommitFilesActionHeader_CREATE,
							Base64Content: true,
							FilePath:      []byte("foo"),
						},
					},
				},
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Content{
						Content: []byte("bar"),
					},
				},
			},
		},
	}

	expectedHeader, err := json.Marshal(actions[0])
	require.NoError(t, err)
	eh, err := sjson.Delete(string(expectedHeader), "UserCommitFilesRequestPayload.Header.timestamp")
	require.NoError(t, err)
	actualHeader, err := json.Marshal(m.sends[0])
	require.NoError(t, err)
	ah, err := sjson.Delete(string(actualHeader), "UserCommitFilesRequestPayload.Header.timestamp")
	require.NoError(t, err)
	require.JSONEq(t, eh, ah)
	require.Equal(t, actions[1], m.sends[1])
	require.Equal(t, actions[2], m.sends[2])
}

func TestGitalyFile_UpdateRepoFile(t *testing.T) {
	tester := newGitalyTester(t)

	m := &MockGrpcStreamClientFull[
		*gitalypb.UserCommitFilesRequest, *gitalypb.UserCommitFilesResponse,
	]{data: []*gitalypb.UserCommitFilesResponse{{}}}
	tester.mocks.operationClient.EXPECT().UserCommitFiles(mock.Anything).Return(
		m, nil,
	)
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:     1,
		Hashed: false,
	}, nil)
	err := tester.UpdateRepoFile(&types.UpdateFileReq{
		Namespace: "ns",
		Name:      "n",
		Branch:    "main",
		Message:   "new",
		FilePath:  "foo",
		Content:   "bar",
		Username:  "user-1",
		RepoType:  types.ModelRepo,
		UserId:    1,
	})
	require.NoError(t, err)
	repository := &gitalypb.Repository{
		StorageName:  "st",
		RelativePath: "models_ns/n.git",
		GlRepository: "models/ns/n",
	}

	header := &gitalypb.UserCommitFilesRequestHeader{
		Repository: repository,
		User: &gitalypb.User{
			GlId:       "user-1",
			Name:       []byte("user-1"),
			GlUsername: "user-1",
		},
		BranchName:       []byte("main"),
		CommitMessage:    []byte("new"),
		CommitAuthorName: []byte("user-1"),
		StartRepository:  repository,
		StartBranchName:  []byte("main"),
		Timestamp:        timestamppb.New(time.Now()),
	}

	actions := []*gitalypb.UserCommitFilesRequest{
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Header{
				Header: header,
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Header{
						Header: &gitalypb.UserCommitFilesActionHeader{
							Action:        gitalypb.UserCommitFilesActionHeader_UPDATE,
							Base64Content: true,
							FilePath:      []byte("foo"),
						},
					},
				},
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Content{
						Content: []byte("bar"),
					},
				},
			},
		},
	}

	expectedHeader, err := json.Marshal(actions[0])
	require.NoError(t, err)
	eh, err := sjson.Delete(string(expectedHeader), "UserCommitFilesRequestPayload.Header.timestamp")
	require.NoError(t, err)
	actualHeader, err := json.Marshal(m.sends[0])
	require.NoError(t, err)
	ah, err := sjson.Delete(string(actualHeader), "UserCommitFilesRequestPayload.Header.timestamp")
	require.NoError(t, err)
	require.JSONEq(t, eh, ah)
	require.Equal(t, actions[1], m.sends[1])
	require.Equal(t, actions[2], m.sends[2])
}

func TestGitalyFile_DeleteRepoFile(t *testing.T) {
	tester := newGitalyTester(t)

	m := &MockGrpcStreamClientFull[
		*gitalypb.UserCommitFilesRequest, *gitalypb.UserCommitFilesResponse,
	]{data: []*gitalypb.UserCommitFilesResponse{{}}}
	tester.mocks.operationClient.EXPECT().UserCommitFiles(mock.Anything).Return(
		m, nil,
	)
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:     1,
		Hashed: false,
	}, nil)
	err := tester.DeleteRepoFile(&types.DeleteFileReq{
		Namespace: "ns",
		Name:      "n",
		Branch:    "main",
		Message:   "new",
		FilePath:  "foo",
		Content:   "bar",
		Username:  "user-1",
		RepoType:  types.ModelRepo,
		UserId:    1,
	})
	require.NoError(t, err)
	repository := &gitalypb.Repository{
		StorageName:  "st",
		RelativePath: "models_ns/n.git",
		GlRepository: "models/ns/n",
	}

	header := &gitalypb.UserCommitFilesRequestHeader{
		Repository: repository,
		User: &gitalypb.User{
			GlId:       "user-1",
			Name:       []byte("n"),
			GlUsername: "user-1",
		},
		BranchName:       []byte("main"),
		CommitMessage:    []byte("new"),
		CommitAuthorName: []byte("user-1"),
		StartRepository:  repository,
		StartBranchName:  []byte("main"),
		Timestamp:        timestamppb.New(time.Now()),
	}

	actions := []*gitalypb.UserCommitFilesRequest{
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Header{
				Header: header,
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Header{
						Header: &gitalypb.UserCommitFilesActionHeader{
							Action:        gitalypb.UserCommitFilesActionHeader_DELETE,
							Base64Content: true,
							FilePath:      []byte("foo"),
						},
					},
				},
			},
		},
	}

	expectedHeader, err := json.Marshal(actions[0])
	require.NoError(t, err)
	eh, err := sjson.Delete(string(expectedHeader), "UserCommitFilesRequestPayload.Header.timestamp")
	require.NoError(t, err)
	actualHeader, err := json.Marshal(m.sends[0])
	require.NoError(t, err)
	ah, err := sjson.Delete(string(actualHeader), "UserCommitFilesRequestPayload.Header.timestamp")
	require.NoError(t, err)
	require.JSONEq(t, eh, ah)
	require.Equal(t, actions[1], m.sends[1])
}

// A missing path yields an empty commit stream and is reported as git-file-not-found
// here, instead of relying on gitaly rejecting the following empty GetBlobs request with
// InvalidArgument. A missing revision surfaces as a stream error and is classified by
// TestGitalyFile_GetRepoFileTreeStreamError.
func TestGitalyFile_GetRepoFileTreeNoEntries(t *testing.T) {
	tester := newGitalyTester(t)
	ctx := context.TODO()

	repo := &gitalypb.Repository{
		StorageName:  "st",
		RelativePath: "models_ns/n.git",
	}

	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:     1,
		Hashed: false,
	}, nil)

	tester.mocks.commitClient.EXPECT().ListLastCommitsForTree(mock.Anything, &gitalypb.ListLastCommitsForTreeRequest{
		Repository: repo,
		Revision:   "dev",
		Path:       []byte("foo/"),
		Limit:      1000,
	}).Return(&MockGrpcStreamClient[*gitalypb.ListLastCommitsForTreeResponse]{}, nil)

	files, err := tester.GetRepoFileTree(ctx, gitserver.GetRepoInfoByPathReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "dev",
		Path:      "foo",
		RepoType:  types.ModelRepo,
	})
	require.Nil(t, files)
	require.Error(t, err)
	require.True(t, errors.Is(err, errorx.ErrGitFileNotFound))
}

func TestGitalyFile_GetRepoFileTreeStreamError(t *testing.T) {
	cases := []struct {
		name string
		code codes.Code
		want error
	}{
		// Transport failures must not look like a missing path, otherwise clients fall
		// back to another directory or data-file pattern and hide the outage.
		{name: "unavailable", code: codes.Unavailable, want: errorx.ErrListLastCommitsForTreeFailed},
		{name: "deadline exceeded", code: codes.DeadlineExceeded, want: errorx.ErrListLastCommitsForTreeFailed},
		{name: "canceled", code: codes.Canceled, want: errorx.ErrListLastCommitsForTreeFailed},
		{name: "resource exhausted", code: codes.ResourceExhausted, want: errorx.ErrListLastCommitsForTreeFailed},
		{name: "permission denied", code: codes.PermissionDenied, want: errorx.ErrListLastCommitsForTreeFailed},
		// gitaly reports an invalid repository or revision as InvalidArgument.
		// codes.Internal needs a probe to classify, see
		// TestGitalyFile_GetRepoFileTreeInternalProbe.
		{name: "invalid repository", code: codes.InvalidArgument, want: errorx.ErrGitCommitNotFound},
		{name: "not found", code: codes.NotFound, want: errorx.ErrGitCommitNotFound},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tester := newGitalyTester(t)
			ctx := context.TODO()

			repo := &gitalypb.Repository{
				StorageName:  "st",
				RelativePath: "models_ns/n.git",
			}

			tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
				ID:     1,
				Hashed: false,
			}, nil)

			tester.mocks.commitClient.EXPECT().ListLastCommitsForTree(mock.Anything, &gitalypb.ListLastCommitsForTreeRequest{
				Repository: repo,
				Revision:   "dev",
				Path:       []byte("foo/"),
				Limit:      1000,
			}).Return(&MockGrpcStreamClient[*gitalypb.ListLastCommitsForTreeResponse]{
				err: status.Error(c.code, "boom"),
			}, nil)

			files, err := tester.GetRepoFileTree(ctx, gitserver.GetRepoInfoByPathReq{
				Namespace: "ns",
				Name:      "n",
				Ref:       "dev",
				Path:      "foo",
				RepoType:  types.ModelRepo,
			})
			require.Nil(t, files)
			require.Error(t, err)
			require.True(t, errors.Is(err, c.want), "got %v, want %v", err, c.want)
		})
	}
}

// gitaly wraps both an unknown revision and a genuine infrastructure failure in
// codes.Internal, so GetRepoFileTree probes FindCommit to tell them apart: an unknown
// revision yields an empty response, a failure yields an error.
func TestGitalyFile_GetRepoFileTreeInternalProbe(t *testing.T) {
	cases := []struct {
		name      string
		probeResp *gitalypb.FindCommitResponse
		probeErr  error
		want      error
	}{
		{name: "unknown revision", probeResp: &gitalypb.FindCommitResponse{}, want: errorx.ErrGitCommitNotFound},
		// The revision exists, so the original Internal came from something else, such as
		// a truncated stream: that must stay a server error.
		{name: "truncated stream", probeResp: &gitalypb.FindCommitResponse{
			Commit: &gitalypb.GitCommit{Id: "abc"},
		}, want: errorx.ErrListLastCommitsForTreeFailed},
		// Everything else is an infrastructure failure and must stay a server error.
		{name: "storage failure", probeErr: status.Error(codes.Internal, "catfile: exit status 128"), want: errorx.ErrListLastCommitsForTreeFailed},
		// A missing repository is reported by gitaly as NotFound on the original call, so it
		// never reaches the probe; this case only guards the probe itself.
		{name: "probe reports not found", probeErr: status.Error(codes.NotFound, "repository not found"), want: errorx.ErrListLastCommitsForTreeFailed},
		{name: "gitaly unavailable", probeErr: status.Error(codes.Unavailable, "connection refused"), want: errorx.ErrListLastCommitsForTreeFailed},
		{name: "probe timed out", probeErr: status.Error(codes.DeadlineExceeded, "context deadline exceeded"), want: errorx.ErrListLastCommitsForTreeFailed},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tester := newGitalyTester(t)
			ctx := context.TODO()

			repo := &gitalypb.Repository{
				StorageName:  "st",
				RelativePath: "models_ns/n.git",
			}

			tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
				ID:     1,
				Hashed: false,
			}, nil)

			tester.mocks.commitClient.EXPECT().ListLastCommitsForTree(mock.Anything, &gitalypb.ListLastCommitsForTreeRequest{
				Repository: repo,
				Revision:   "dev",
				Path:       []byte("foo/"),
				Limit:      1000,
			}).Return(&MockGrpcStreamClient[*gitalypb.ListLastCommitsForTreeResponse]{
				err: status.Error(codes.Internal, "boom"),
			}, nil)

			tester.mocks.commitClient.EXPECT().FindCommit(mock.Anything, &gitalypb.FindCommitRequest{
				Repository: repo,
				Revision:   []byte("dev"),
			}).Return(c.probeResp, c.probeErr)

			files, err := tester.GetRepoFileTree(ctx, gitserver.GetRepoInfoByPathReq{
				Namespace: "ns",
				Name:      "n",
				Ref:       "dev",
				Path:      "foo",
				RepoType:  types.ModelRepo,
			})
			require.Nil(t, files)
			require.Error(t, err)
			require.True(t, errors.Is(err, c.want), "got %v, want %v", err, c.want)
		})
	}
}

func TestGitalyFile_GetRepoFileTree(t *testing.T) {
	tester := newGitalyTester(t)
	ctx := context.TODO()

	repo := &gitalypb.Repository{
		StorageName:  "st",
		RelativePath: "models_ns/n.git",
	}

	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:     1,
		Hashed: false,
	}, nil)

	tester.mocks.commitClient.EXPECT().ListLastCommitsForTree(mock.Anything, &gitalypb.ListLastCommitsForTreeRequest{
		Repository: repo,
		Revision:   "main",
		Path:       []byte("foo/"),
		Limit:      1000,
	}).Return(&MockGrpcStreamClient[*gitalypb.ListLastCommitsForTreeResponse]{
		data: []*gitalypb.ListLastCommitsForTreeResponse{
			{Commits: []*gitalypb.ListLastCommitsForTreeResponse_CommitForTree{
				{PathBytes: []byte("foo"), Commit: &gitalypb.GitCommit{
					Author: &gitalypb.CommitAuthor{
						Name: []byte("user1"),
					},
					Committer: &gitalypb.CommitAuthor{
						Name: []byte("user2"),
					},
					Subject: []byte("foo"),
				}},
			}},
		},
	}, nil)
	tester.mocks.blobClient.EXPECT().GetBlobs(mock.Anything, &gitalypb.GetBlobsRequest{
		Repository: repo,
		RevisionPaths: []*gitalypb.GetBlobsRequest_RevisionPath{
			{Revision: "main", Path: []byte("foo")},
		},
		Limit: 1024,
	}).Return(&MockGrpcStreamClient[*gitalypb.GetBlobsResponse]{
		data: []*gitalypb.GetBlobsResponse{
			{Path: []byte("foo"), Mode: 1, Oid: "o1"},
		},
	}, nil)

	files, err := tester.GetRepoFileTree(ctx, gitserver.GetRepoInfoByPathReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		Path:      "foo",
		RepoType:  types.ModelRepo,
	})
	require.NoError(t, err)
	require.Equal(t, []*types.File{{
		Name: "foo",
		Type: "dir",
		Commit: types.Commit{
			CommitterName: "user2",
			AuthorName:    "user1",
			Message:       "foo",
			AuthoredDate:  "1970-01-01T00:00:00Z",
			CommitterDate: "1970-01-01T00:00:00Z",
			CreatedAt:     "1970-01-01T00:00:00Z",
		},
		Path:    "foo",
		Mode:    "1",
		SHA:     "o1",
		Content: "",
	}}, files)
}

func TestGitalyFile_GetTree(t *testing.T) {

	cases := []struct {
		path       string
		gitalyPath string
	}{
		{path: "", gitalyPath: "."},
		{path: "foo", gitalyPath: "foo"},
	}

	for _, c := range cases {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {

			tester := newGitalyTester(t)
			ctx := context.TODO()
			prefix := ""
			if c.path != "" {
				prefix = c.path + "/"
			}

			repo := &gitalypb.Repository{
				StorageName:  "st",
				RelativePath: "models_ns/n.git",
			}
			tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
				ID:     1,
				Hashed: false,
			}, nil)
			tester.mocks.commitClient.EXPECT().GetTreeEntries(mock.Anything, &gitalypb.GetTreeEntriesRequest{
				Repository: repo,
				Sort:       gitalypb.GetTreeEntriesRequest_TREES_FIRST,
				Revision:   []byte("main"),
				Path:       []byte(c.gitalyPath),
				PaginationParams: &gitalypb.PaginationParameter{
					PageToken: "c",
					Limit:     int32(500),
				},
			}).Return(&MockGrpcStreamClient[*gitalypb.GetTreeEntriesResponse]{
				data: []*gitalypb.GetTreeEntriesResponse{
					{Entries: []*gitalypb.TreeEntry{
						{Path: []byte(prefix + "a")},
						{Path: []byte(prefix + "b")},
						{Path: []byte(prefix + "c")},
					}, PaginationCursor: &gitalypb.PaginationCursor{NextCursor: "nc"}},
				},
			}, nil)
			tester.mocks.blobClient.EXPECT().GetBlobs(mock.Anything, &gitalypb.GetBlobsRequest{
				Repository: repo,
				RevisionPaths: []*gitalypb.GetBlobsRequest_RevisionPath{
					{Revision: "main", Path: []byte(prefix + "a")},
					{Revision: "main", Path: []byte(prefix + "b")},
					{Revision: "main", Path: []byte(prefix + "c")},
				},
				Limit: 0,
			}).Return(&MockGrpcStreamClient[*gitalypb.GetBlobsResponse]{
				data: []*gitalypb.GetBlobsResponse{
					{Path: []byte(prefix + "a"), Mode: 1, Type: gitalypb.ObjectType_BLOB, Oid: "o1"},
					{Path: []byte(prefix + "b"), Mode: 1, Type: gitalypb.ObjectType_BLOB, Oid: "o2"},
					{Path: []byte(prefix + "c"), Mode: 1, Type: gitalypb.ObjectType_BLOB, Oid: "o1"},
				},
			}, nil)

			pointer := `version https://git-lfs.github.com/spec/v1
oid sha256:a4f0e7e96b4f6af4a1b597c2fc4a42ec9a997c64ab7da96760c40582a0ac27a5
size 507607173`

			tester.mocks.blobClient.EXPECT().GetLFSPointers(
				mock.Anything, &gitalypb.GetLFSPointersRequest{
					BlobIds:    []string{"o1", "o2"},
					Repository: repo,
				}).Return(&MockGrpcStreamClient[*gitalypb.GetLFSPointersResponse]{
				data: []*gitalypb.GetLFSPointersResponse{
					{LfsPointers: []*gitalypb.LFSPointer{
						{
							Size: 1234, Oid: "o1", FileOid: []byte("o11"),
							Data: []byte(pointer),
						},
					}},
				},
			}, nil)

			tree, err := tester.GetTree(ctx, types.GetTreeRequest{
				Namespace: "ns",
				Name:      "n",
				Ref:       "main",
				Path:      c.path,
				Limit:     500,
				Cursor:    "c",
				RepoType:  types.ModelRepo,
			})
			require.NoError(t, err)
			require.Equal(t, []*types.File{
				{Name: "a", Path: prefix + "a", Type: "file", Mode: "1",
					SHA:       "o1",
					LfsSHA256: "a4f0e7e96b4f6af4a1b597c2fc4a42ec9a997c64ab7da96760c40582a0ac27a5",
					Lfs:       true, Size: 507607173,
					LfsRelativePath: "a4/f0/e7e96b4f6af4a1b597c2fc4a42ec9a997c64ab7da96760c40582a0ac27a5",
					LfsPointerSize:  1234,
				},
				{Name: "b", Path: prefix + "b", Type: "file", Mode: "1", SHA: "o2"},
				{Name: "c", Path: prefix + "c", Type: "file", Mode: "1",
					SHA:       "o1",
					LfsSHA256: "a4f0e7e96b4f6af4a1b597c2fc4a42ec9a997c64ab7da96760c40582a0ac27a5",
					Lfs:       true, Size: 507607173,
					LfsRelativePath: "a4/f0/e7e96b4f6af4a1b597c2fc4a42ec9a997c64ab7da96760c40582a0ac27a5",
					LfsPointerSize:  1234,
				},
			}, tree.Files)
			require.Equal(t, "nc", tree.Cursor)
		})
	}
}

func TestGitalyFile_GetLogsTree(t *testing.T) {
	cases := []struct {
		path       string
		gitalyPath string
	}{
		{path: "", gitalyPath: "/"},
		{path: "foo", gitalyPath: "foo/"},
	}

	for _, c := range cases {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {

			tester := newGitalyTester(t)
			ctx := context.TODO()
			prefix := ""
			if c.path != "" {
				prefix = c.path + "/"
			}

			repo := &gitalypb.Repository{
				StorageName:  "st",
				RelativePath: "models_ns/n.git",
			}

			tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
				ID:     1,
				Hashed: false,
			}, nil)
			tester.mocks.commitClient.EXPECT().ListLastCommitsForTree(mock.Anything, &gitalypb.ListLastCommitsForTreeRequest{
				Repository: repo,
				Revision:   "main",
				Path:       []byte(c.gitalyPath),
				Offset:     50,
				Limit:      10,
			}).Return(&MockGrpcStreamClient[*gitalypb.ListLastCommitsForTreeResponse]{
				data: []*gitalypb.ListLastCommitsForTreeResponse{
					{Commits: []*gitalypb.ListLastCommitsForTreeResponse_CommitForTree{
						{
							PathBytes: []byte(prefix + "a"),
							Commit: &gitalypb.GitCommit{
								Subject: []byte("foo"),
								Id:      "c",
								Committer: &gitalypb.CommitAuthor{
									Name: []byte("u"),
								},
								Author: &gitalypb.CommitAuthor{
									Name: []byte("v"),
								},
							},
						},
					}},
				},
			}, nil)

			tree, err := tester.GetLogsTree(ctx, types.GetLogsTreeRequest{
				Namespace: "ns",
				Name:      "n",
				Ref:       "main",
				Path:      c.path,
				Limit:     10,
				Offset:    50,
				RepoType:  types.ModelRepo,
			})
			require.NoError(t, err)
			require.Equal(t, []*types.CommitForTree{
				{
					ID:   "c",
					Name: "a", Path: prefix + "a",
					CommitterName: "u",
					AuthorName:    "v",
					Message:       "foo",
					CommitterDate: "1970-01-01T00:00:00Z",
					AuthoredDate:  "1970-01-01T00:00:00Z",
					CreatedAt:     "1970-01-01T00:00:00Z",
				},
			}, tree.Commits)
		})
	}

}

func TestGitalyFile_GetRepoAllFiles(t *testing.T) {
	tester := newGitalyTester(t)
	ctx := context.TODO()

	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:     1,
		Hashed: false,
	}, nil)
	tester.mocks.commitClient.EXPECT().ListFiles(mock.Anything, &gitalypb.ListFilesRequest{
		Repository: &gitalypb.Repository{
			StorageName:  "st",
			RelativePath: "models_ns/n.git",
		},
		Revision: []byte("main"),
	}).Return(&MockGrpcStreamClient[*gitalypb.ListFilesResponse]{
		data: []*gitalypb.ListFilesResponse{
			{Paths: [][]byte{[]byte("foo/a")}},
		},
	}, nil)
	data, err := tester.GetRepoAllFiles(ctx, gitserver.GetRepoAllFilesReq{
		Namespace: "ns",
		Name:      "n",
		Ref:       "main",
		RepoType:  types.ModelRepo,
	})
	require.NoError(t, err)
	require.Equal(t, []*types.File{
		{Name: "a", Path: "foo/a"},
	}, data)
}

func TestGitalyFile_GetRepoAllLfsPointers(t *testing.T) {
	tester := newGitalyTester(t)
	ctx := context.TODO()

	tester.mocks.blobClient.EXPECT().ListAllLFSPointers(mock.Anything, &gitalypb.ListAllLFSPointersRequest{
		Repository: &gitalypb.Repository{
			StorageName:  "st",
			RelativePath: "models_ns/n.git",
		},
	}).Return(&MockGrpcStreamClient[*gitalypb.ListAllLFSPointersResponse]{
		data: []*gitalypb.ListAllLFSPointersResponse{
			{LfsPointers: []*gitalypb.LFSPointer{
				{Oid: "o1", Size: 5, Data: []byte("go")},
			}},
		},
	}, nil)
	data, err := tester.GetRepoAllLfsPointers(ctx, gitserver.GetRepoAllFilesReq{
		Namespace:    "ns",
		Name:         "n",
		Ref:          "main",
		RepoType:     types.ModelRepo,
		RelativePath: "models_ns/n.git",
	})
	require.NoError(t, err)
	require.Equal(t, []*types.LFSPointer{
		{Oid: "o1", Size: 5, Data: "go"},
	}, data)
}

func TestGetRepoAllLfsPointersUsesAdmittedRevisions(t *testing.T) {
	tester := newGitalyTester(t)
	commit := strings.Repeat("a", 40)
	pointer := types.Pointer{Oid: strings.Repeat("b", 64), Size: 123}
	tester.mocks.blobClient.EXPECT().ListLFSPointers(mock.Anything, &gitalypb.ListLFSPointersRequest{
		Repository: &gitalypb.Repository{StorageName: "st", RelativePath: "models_ns/n.git"},
		Revisions:  []string{commit, strings.Repeat("c", 40)},
		Limit:      1,
	}).Return(&MockGrpcStreamClient[*gitalypb.ListLFSPointersResponse]{
		data: []*gitalypb.ListLFSPointersResponse{{LfsPointers: []*gitalypb.LFSPointer{
			{Oid: "pointer-blob", Data: []byte(pointer.StringContent())},
		}}},
	}, nil).Once()

	result, err := tester.GetRepoAllLfsPointers(context.Background(), gitserver.GetRepoAllFilesReq{
		RelativePath: "models_ns/n.git",
		LFSRevisions: []string{commit, strings.Repeat("c", 40)},
		Limit:        1,
	})

	require.NoError(t, err)
	require.Len(t, result, 1)
	require.Equal(t, pointer.Oid, result[0].FileOid)
	require.Equal(t, pointer.Size, result[0].FileSize)
}

func TestGitalyFile_CreateRepoLarge(t *testing.T) {
	tester := newGitalyTester(t)

	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{
		ID:     1,
		Hashed: false,
	}, nil)
	m := &MockGrpcStreamClientFull[
		*gitalypb.UserCommitFilesRequest, *gitalypb.UserCommitFilesResponse,
	]{data: []*gitalypb.UserCommitFilesResponse{{}}}
	tester.mocks.operationClient.EXPECT().UserCommitFiles(mock.Anything).Return(
		m, nil,
	)
	body := bytes.Repeat([]byte{1}, 3<<20)
	body = append(body, bytes.Repeat([]byte{0}, 1<<10)...)
	err := tester.CreateRepoFile(&types.CreateFileReq{
		Username:  "user-1",
		Namespace: "ns",
		Name:      "n",
		Branch:    "main",
		Message:   "new",
		FilePath:  "foo",
		Content:   string(body),
		RepoType:  types.ModelRepo,
		UserId:    1,
	})
	require.NoError(t, err)
	repository := &gitalypb.Repository{
		StorageName:  "st",
		RelativePath: "models_ns/n.git",
		GlRepository: "models/ns/n",
	}

	header := &gitalypb.UserCommitFilesRequestHeader{
		Repository: repository,
		User: &gitalypb.User{
			GlId:       "user-1",
			Name:       []byte("user-1"),
			GlUsername: "user-1",
		},
		BranchName:       []byte("main"),
		CommitMessage:    []byte("new"),
		CommitAuthorName: []byte("user-1"),
		StartBranchName:  []byte("main"),
		Timestamp:        timestamppb.New(time.Now()),
	}

	actions := []*gitalypb.UserCommitFilesRequest{
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Header{
				Header: header,
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Header{
						Header: &gitalypb.UserCommitFilesActionHeader{
							Action:        gitalypb.UserCommitFilesActionHeader_CREATE,
							Base64Content: true,
							FilePath:      []byte("foo"),
						},
					},
				},
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Content{
						Content: bytes.Repeat([]byte{1}, 3<<20),
					},
				},
			},
		},
		{
			UserCommitFilesRequestPayload: &gitalypb.UserCommitFilesRequest_Action{
				Action: &gitalypb.UserCommitFilesAction{
					UserCommitFilesActionPayload: &gitalypb.UserCommitFilesAction_Content{
						Content: bytes.Repeat([]byte{0}, 1<<10),
					},
				},
			},
		},
	}

	expectedHeader, err := json.Marshal(actions[0])
	require.NoError(t, err)
	eh, err := sjson.Delete(string(expectedHeader), "UserCommitFilesRequestPayload.Header.timestamp")
	require.NoError(t, err)
	actualHeader, err := json.Marshal(m.sends[0])
	require.NoError(t, err)
	ah, err := sjson.Delete(string(actualHeader), "UserCommitFilesRequestPayload.Header.timestamp")
	require.NoError(t, err)
	require.JSONEq(t, eh, ah)
	require.Equal(t, actions[1], m.sends[1])
	require.Equal(t, actions[2], m.sends[2])
}

func TestGetBlobInfoExcludesSubmoduleFromLFSCandidates(t *testing.T) {
	tester := newGitalyTester(t)
	repo := &gitalypb.Repository{StorageName: "st", RelativePath: "repo.git"}
	paths := []*gitalypb.GetBlobsRequest_RevisionPath{{Revision: "head", Path: []byte("weights")}, {Revision: "head", Path: []byte("submodule")}}
	tester.mocks.blobClient.EXPECT().GetBlobs(mock.Anything, mock.Anything).Return(&MockGrpcStreamClient[*gitalypb.GetBlobsResponse]{data: []*gitalypb.GetBlobsResponse{
		{Path: []byte("weights"), Type: gitalypb.ObjectType_BLOB, Oid: "blob", Size: 100},
		{Path: []byte("submodule"), Type: gitalypb.ObjectType_COMMIT, Oid: "missing-submodule-commit", Size: 0},
	}}, nil)
	pointer := "version https://git-lfs.github.com/spec/v1\noid sha256:a4f0e7e96b4f6af4a1b597c2fc4a42ec9a997c64ab7da96760c40582a0ac27a5\nsize 42\n"
	tester.mocks.blobClient.EXPECT().GetLFSPointers(mock.Anything, &gitalypb.GetLFSPointersRequest{Repository: repo, BlobIds: []string{"blob"}}).Return(
		&MockGrpcStreamClient[*gitalypb.GetLFSPointersResponse]{data: []*gitalypb.GetLFSPointersResponse{{LfsPointers: []*gitalypb.LFSPointer{{Oid: "blob", Data: []byte(pointer)}}}}}, nil)
	files, err := tester.getBlobInfo(context.Background(), repo, paths)
	require.NoError(t, err)
	require.Len(t, files, 2)
	require.True(t, files[0].Lfs)
	require.Equal(t, int64(42), files[0].Size)
	require.False(t, files[1].Lfs)
	require.Equal(t, "missing-submodule-commit", files[1].SHA)
}

func TestGitalyFile_GetTreeUnpagedBatchesMetadata(t *testing.T) {
	tester := newGitalyTester(t)
	tester.timeout = 5 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	repo := &gitalypb.Repository{StorageName: "st", RelativePath: "datasets_ns/n.git"}
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.DatasetRepo, "ns", "n").
		Return(&database.Repository{ID: 1}, nil)

	const batchSize = 256
	entries := make([]*gitalypb.TreeEntry, 8*batchSize+1)
	for i := range entries {
		entries[i] = &gitalypb.TreeEntry{Path: []byte(fmt.Sprintf("file-%03d", i))}
	}
	tester.mocks.commitClient.EXPECT().GetTreeEntries(mock.Anything, &gitalypb.GetTreeEntriesRequest{
		Repository: repo, Revision: []byte("snapshot"), Path: []byte("."),
		Sort: gitalypb.GetTreeEntriesRequest_TREES_FIRST, Recursive: true,
	}).RunAndReturn(func(ctx context.Context, _ *gitalypb.GetTreeEntriesRequest, _ ...grpc.CallOption) (gitalypb.CommitService_GetTreeEntriesClient, error) {
		got, ok := ctx.Deadline()
		require.True(t, ok)
		require.Equal(t, deadline, got)
		return &MockGrpcStreamClient[*gitalypb.GetTreeEntriesResponse]{
			data: []*gitalypb.GetTreeEntriesResponse{{Entries: entries}},
		}, nil
	}).Once()

	secondBatchReturned := make(chan struct{})
	for start := 0; start < len(entries); start += batchSize {
		batch := entries[start:min(start+batchSize, len(entries))]
		var paths []*gitalypb.GetBlobsRequest_RevisionPath
		var blobs []*gitalypb.GetBlobsResponse
		for i, entry := range batch {
			paths = append(paths, &gitalypb.GetBlobsRequest_RevisionPath{Revision: "snapshot", Path: entry.Path})
			blob := &gitalypb.GetBlobsResponse{Path: entry.Path, Type: gitalypb.ObjectType_BLOB, Size: 1024}
			if i == 0 {
				blob.Oid, blob.Size = fmt.Sprint(start), 128
			}
			blobs = append(blobs, blob)
		}
		tester.mocks.blobClient.EXPECT().GetLFSPointers(mock.Anything, &gitalypb.GetLFSPointersRequest{
			Repository: repo, BlobIds: []string{fmt.Sprint(start)},
		}).Return(&MockGrpcStreamClient[*gitalypb.GetLFSPointersResponse]{
			data: []*gitalypb.GetLFSPointersResponse{{LfsPointers: []*gitalypb.LFSPointer{{
				Oid:  fmt.Sprint(start),
				Data: []byte("version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\nsize 9000\n"),
			}}}},
		}, nil).Once()
		tester.mocks.blobClient.EXPECT().GetBlobs(mock.Anything, &gitalypb.GetBlobsRequest{
			Repository: repo, RevisionPaths: paths,
		}).RunAndReturn(func(ctx context.Context, _ *gitalypb.GetBlobsRequest, _ ...grpc.CallOption) (gitalypb.BlobService_GetBlobsClient, error) {
			switch start {
			case 0:
				select {
				case <-secondBatchReturned:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			case batchSize:
				close(secondBatchReturned)
			}
			return &MockGrpcStreamClient[*gitalypb.GetBlobsResponse]{data: blobs}, nil
		}).Once()
	}

	result, err := tester.GetTree(ctx, types.GetTreeRequest{
		RepoType: types.DatasetRepo, Namespace: "ns", Name: "n", Ref: "snapshot", Recursive: true, Unpaged: true,
	})
	require.NoError(t, err)
	require.Len(t, result.Files, len(entries))
	for i, file := range result.Files {
		require.Equal(t, string(entries[i].Path), file.Path)
		if i%batchSize == 0 {
			require.True(t, file.Lfs)
			require.Equal(t, strings.Repeat("a", 64), file.LfsSHA256)
			require.EqualValues(t, 9000, file.Size)
		}
	}
}

func TestGitalyFile_GetTreeIncompleteMetadata(t *testing.T) {
	tester := newGitalyTester(t)
	tester.mocks.repoStore.EXPECT().FindByPath(mock.Anything, types.ModelRepo, "ns", "n").Return(&database.Repository{ID: 1}, nil)
	entries := []*gitalypb.TreeEntry{{Type: gitalypb.TreeEntry_TREE, Path: []byte("dir")}, {Type: gitalypb.TreeEntry_BLOB, Path: []byte("dir/a")}}
	tester.mocks.commitClient.EXPECT().GetTreeEntries(mock.Anything, mock.Anything).Return(&MockGrpcStreamClient[*gitalypb.GetTreeEntriesResponse]{data: []*gitalypb.GetTreeEntriesResponse{{Entries: entries}}}, nil)
	tester.mocks.blobClient.EXPECT().GetBlobs(mock.Anything, mock.MatchedBy(func(req *gitalypb.GetBlobsRequest) bool {
		return len(req.RevisionPaths) == 1 && string(req.RevisionPaths[0].Path) == "dir/a" && req.RevisionPaths[0].Revision == "head"
	})).Return(&MockGrpcStreamClient[*gitalypb.GetBlobsResponse]{}, nil)
	_, err := tester.GetTree(t.Context(), types.GetTreeRequest{Namespace: "ns", Name: "n", RepoType: types.ModelRepo, Ref: "head", Recursive: true, RequireComplete: true})
	require.ErrorContains(t, err, "incomplete tree metadata")
}

func TestFileCommitRejection(t *testing.T) {
	const msg = "ref update denied"
	access, err := status.New(codes.PermissionDenied, "denied").WithDetails(&gitalypb.UserCommitFilesError{
		Error: &gitalypb.UserCommitFilesError_AccessCheck{AccessCheck: &gitalypb.AccessCheckError{ErrorMessage: msg}},
	})
	require.NoError(t, err)
	for _, reject := range []error{
		fileCommitRejection(&gitalypb.UserCommitFilesResponse{PreReceiveError: "GitLab: " + msg}, nil),
		fileCommitRejection(nil, access.Err()),
		fileCommitRejection(nil, status.Error(codes.Unknown, "update reference: running pre-receive hooks: GitLab: "+msg)),
	} {
		var details *gitserver.PreReceiveRejection
		require.ErrorIs(t, reject, gitserver.ErrPreReceiveRejected)
		require.ErrorAs(t, reject, &details)
		require.Equal(t, msg, details.Message)
	}
	hook, err := status.New(codes.PermissionDenied, "denied").WithDetails(&gitalypb.UserCommitFilesError{
		Error: &gitalypb.UserCommitFilesError_CustomHook{CustomHook: &gitalypb.CustomHookError{HookType: gitalypb.CustomHookError_HOOK_TYPE_PRERECEIVE, Stderr: []byte(msg)}},
	})
	require.NoError(t, err)
	require.Equal(t, gitserver.ErrPreReceiveRejected, fileCommitRejection(nil, hook.Err()))
	require.NoError(t, fileCommitRejection(nil, status.Error(codes.PermissionDenied, msg)))
	require.NoError(t, fileCommitRejection(nil, status.Error(codes.Unavailable, "update reference: running pre-receive hooks: GitLab: "+msg)))
}
