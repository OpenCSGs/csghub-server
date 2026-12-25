package gitaly

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func TestCreateBranchOnlyIfAbsent(t *testing.T) {
	ctx := context.Background()
	tester := newGitalyTester(t)
	req := gitserver.CreateBranchReq{
		ExpectedRepoID: 7, OnlyIfAbsent: true, RepoType: types.ModelRepo,
		Namespace: "ns", Name: "r", BranchName: "pr/new-file", CommitID: strings.Repeat("1", 40),
	}
	tester.mocks.repoStore.EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).
		Return(&database.Repository{ID: 7}, nil).Twice()
	stream := &MockGrpcStreamClientFull[*gitalypb.UpdateReferencesRequest, *gitalypb.UpdateReferencesResponse]{
		data: []*gitalypb.UpdateReferencesResponse{{}},
	}
	tester.mocks.refClient.EXPECT().UpdateReferences(ctx).Return(stream, nil).Once()
	tester.mocks.refClient.EXPECT().UpdateReferences(ctx).
		Return(&updateRefErrorStream{receiveErr: status.Error(codes.Aborted, "reference already exists")}, nil).Once()

	require.NoError(t, tester.CreateBranch(ctx, req))
	require.Len(t, stream.sends, 1)
	update := stream.sends[0].GetUpdates()[0]
	require.Equal(t, "refs/heads/pr/new-file", string(update.GetReference()))
	require.Equal(t, strings.Repeat("0", 40), string(update.GetOldObjectId()))
	require.Equal(t, req.CommitID, string(update.GetNewObjectId()))

	err := tester.CreateBranch(ctx, req)
	require.ErrorIs(t, err, gitserver.ErrBranchUpdateConflict)
}

// updateRefErrorStream injects typed send and receive failures without losing their identity.
type updateRefErrorStream struct {
	grpc.ClientStream
	sendErr       error
	receiveErr    error
	receiveCalled bool
}

// Send returns the configured request-write error.
func (s *updateRefErrorStream) Send(*gitalypb.UpdateReferencesRequest) error {
	return s.sendErr
}

// CloseAndRecv records whether the response was read and returns the configured error.
func (s *updateRefErrorStream) CloseAndRecv() (*gitalypb.UpdateReferencesResponse, error) {
	s.receiveCalled = true
	return nil, s.receiveErr
}

// TestUpdateRefPreservesErrorChain keeps RPC codes and original errors observable across both stream phases.
func TestUpdateRefPreservesErrorChain(t *testing.T) {
	for _, cause := range []error{
		context.Canceled,
		status.Error(codes.Canceled, "request canceled"),
		status.Error(codes.Unavailable, "Gitaly unavailable"),
		status.Error(codes.PermissionDenied, "access denied"),
		errors.New("reference update failed"),
	} {
		for _, phase := range []string{"send", "recv"} {
			t.Run(phase+"/"+cause.Error(), func(t *testing.T) {
				tester := newGitalyTester(t)
				tester.timeout = time.Second
				stream := &updateRefErrorStream{}
				if phase == "send" {
					stream.sendErr = cause
				} else {
					stream.receiveErr = cause
				}
				tester.mocks.refClient.EXPECT().UpdateReferences(mock.Anything).Return(stream, nil)

				err := tester.UpdateRef(context.Background(), gitserver.UpdateRefReq{
					RepoType: types.ModelRepo, RelativePath: "models_ns/repo.git", Ref: "refs/heads/main", NewObjectId: "commit",
				})

				require.ErrorIs(t, err, cause)
				require.Equal(t, status.Code(cause), status.Code(err))
				require.ErrorContains(t, err, "UpdateReferences "+phase)
				require.Equal(t, phase == "recv", stream.receiveCalled)
			})
		}
	}
}
