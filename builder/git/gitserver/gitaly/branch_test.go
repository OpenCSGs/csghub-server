package gitaly

import (
	"context"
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
		BranchName: "feature/upload", CommitID: strings.Repeat("a", 40), ExpectedRepoID: 17, CreateOnly: true,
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

func TestCreateBranchGitalyExistingReference(t *testing.T) {
	// Gitaly v16.10.10 wraps ReferenceAlreadyExistsError without RPC details.
	updateErr := status.Error(codes.Unknown, "committing update: reference already exists")
	for _, tc := range []struct {
		name     string
		response *gitalypb.FindBranchResponse
		readErr  error
		want     error
	}{
		{
			name: "branch exists",
			response: &gitalypb.FindBranchResponse{Branch: &gitalypb.Branch{
				Name:         []byte("feature/upload"),
				TargetCommit: &gitalypb.GitCommit{Id: strings.Repeat("b", 40)},
			}},
			want: errorx.ErrAlreadyExists,
		},
		{name: "branch absent", response: &gitalypb.FindBranchResponse{}, want: updateErr},
		{name: "lookup failed", readErr: status.Error(codes.Unavailable, "lookup unavailable"), want: updateErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			c := newGitalyTester(t)
			c.timeout = time.Second
			req := gitserver.CreateBranchReq{
				RepoType: types.ModelRepo, Namespace: "org", Name: "repo",
				BranchName: "feature/upload", CommitID: strings.Repeat("a", 40), ExpectedRepoID: 17, CreateOnly: true,
			}
			c.mocks.repoStore.EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).
				Return(&database.Repository{ID: req.ExpectedRepoID}, nil).Once()
			stream := &createBranchStream{err: updateErr}
			update := c.mocks.refClient.EXPECT().UpdateReferences(mock.Anything).Return(stream, nil).Once()
			c.mocks.refClient.On("FindBranch", mock.Anything, mock.MatchedBy(func(r *gitalypb.FindBranchRequest) bool {
				return r.GetRepository().GetStorageName() == "st" &&
					r.GetRepository().GetRelativePath() == "models_org/repo.git" &&
					string(r.GetName()) == "feature/upload"
			})).NotBefore(update).Return(tc.response, tc.readErr).Once()

			require.ErrorIs(t, c.CreateBranch(ctx, req), tc.want)
			require.Equal(t, strings.Repeat("0", 40), string(stream.request.Updates[0].OldObjectId))
		})
	}
}
