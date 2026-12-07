package gitaly

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type createBranchStream struct {
	grpc.ClientStream
	request *gitalypb.UpdateReferencesRequest
	err     error
}

func (s *createBranchStream) Send(req *gitalypb.UpdateReferencesRequest) error {
	s.request = req
	return nil
}

func (s *createBranchStream) CloseAndRecv() (*gitalypb.UpdateReferencesResponse, error) {
	return &gitalypb.UpdateReferencesResponse{}, s.err
}

func TestCreateBranchDoesNotReplaceAnExistingRef(t *testing.T) {
	ctx := context.Background()
	c := newGitalyTester(t)
	req := gitserver.CreateBranchReq{
		RepoType: types.ModelRepo, Namespace: "org", Name: "repo",
		BranchName: "feature/upload", CommitID: strings.Repeat("a", 40), ExpectedRepoID: 17,
	}
	c.mocks.repoStore.EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).
		Return(&database.Repository{ID: req.ExpectedRepoID}, nil).Once()
	mismatch, err := status.New(codes.Aborted, "reference state mismatch").WithDetails(&gitalypb.UpdateReferencesError{
		Error: &gitalypb.UpdateReferencesError_ReferenceStateMismatch{
			ReferenceStateMismatch: &gitalypb.ReferenceStateMismatchError{ReferenceName: []byte("refs/heads/feature/upload")},
		},
	})
	require.NoError(t, err)
	stream := &createBranchStream{err: mismatch.Err()}
	c.mocks.refClient.EXPECT().UpdateReferences(mock.Anything).Return(stream, nil).Once()

	require.ErrorIs(t, c.CreateBranch(ctx, req), errorx.ErrAlreadyExists)
	require.Len(t, stream.request.Updates, 1)
	update := stream.request.Updates[0]
	require.Equal(t, "refs/heads/feature/upload", string(update.Reference))
	require.Equal(t, strings.Repeat("0", 40), string(update.OldObjectId))
	require.Equal(t, req.CommitID, string(update.NewObjectId))
}
