package component

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/minio/minio-go/v7"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestCommitFilesOnNewBranch(t *testing.T) {
	for _, tc := range []struct {
		name                                       string
		protected, conflict, exists, xnet, missing bool
	}{
		{name: "protected base and mixed batch"},
		{name: "XNet upload already available", xnet: true},
		{name: "missing XNet upload fails before creating branch", xnet: true, missing: true},
		{name: "protected destination", protected: true},
		{name: "existing branch is never reused", exists: true},
		{name: "cleanup checks original tip", conflict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := types.WithAdminAuthorization(context.Background())
			tester := initializeTestRepoComponent(ctx, t)
			tester.config.Git.MaxUnLfsFileSize = 100
			repo := &database.Repository{ID: 7, DefaultBranch: "main", XnetEnabled: tc.xnet}
			user := database.User{ID: 1, Username: "alice", Email: "alice@example.com"}
			req := types.CommitFilesReq{
				RepoType: types.ModelRepo, Namespace: "ns", Name: "r", CurrentUser: user.Username, Revision: "main", NewBranch: "pr/files", Message: "batch",
				Files: []types.CommitFileReq{{Action: types.CommitActionCreate, Path: "a", Content: "YQ=="}, {Action: types.CommitActionCreate, Path: "b.bin", Content: "AP8="}},
			}
			tester.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(repo, nil).Once()
			tester.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil)
			rules := []database.ProtectedBranch{{Pattern: "main"}}
			if tc.protected {
				rules = append(rules, database.ProtectedBranch{Pattern: "pr/files"})
			}
			tester.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, repo.ID).Return(rules, nil).Once()
			if tc.protected {
				require.ErrorIs(t, tester.CommitFiles(ctx, req), errorx.ErrForbidden)
				return
			}
			git := tester.mocks.gitServer.EXPECT()
			git.GetRepoBranchByName(ctx, gitserver.GetBranchReq{ExpectedRepoID: 7, RepoType: req.RepoType, Namespace: "ns", Name: "r", Ref: "main"}).Return(testBranch("main", "base"), nil).Once()
			git.GetFilesByRevisionAndPaths(ctx, gitserver.GetFilesByRevisionAndPathsReq{
				RepoType: req.RepoType, Namespace: "ns", Name: "r", Revision: "base", Paths: []string{"a", "b.bin"}, PathsOnly: true,
			}).Return([]*types.File{{Path: "a"}}, nil).Once()
			git.GetRepoFileContents(ctx, gitserver.GetRepoInfoByPathReq{ExpectedRepoID: 7, RepoType: req.RepoType, Namespace: "ns", Name: "r", Ref: "base", Path: GitAttributesFileName}).Return(&types.File{Content: base64.StdEncoding.EncodeToString([]byte("*.bin filter=lfs"))}, nil).Once()
			pointer, encoded := generateLFSPointerFromContent([]byte{0, 255})
			if tc.xnet {
				tester.mocks.stores.LfsMetaObjectMock().EXPECT().FindByOID(ctx, repo.ID, pointer.Oid).Return(nil, nil).Once()
				tester.mocks.xnetClient.EXPECT().FileExists(ctx, &types.XetFileExistsReq{RepoID: "7", ObjectKey: pointer.Oid}).Return(!tc.missing, nil).Once()
				if tc.missing {
					err := tester.CommitFiles(ctx, req)
					require.ErrorIs(t, err, errorx.ErrBadRequest)
					require.ErrorContains(t, err, "XNet")
					return
				}
			} else {
				tester.mocks.s3Client.EXPECT().PutObject(ctx, mock.Anything, mock.Anything, mock.Anything, int64(2), minio.PutObjectOptions{}).Return(minio.UploadInfo{Size: 2}, nil).Once()
			}
			tester.mocks.stores.LfsMetaObjectMock().EXPECT().UpdateOrCreate(ctx, database.LfsMetaObject{RepositoryID: 7, Oid: pointer.Oid, Size: 2, Existing: true}).Return(nil, nil).Once()
			var createErr, commitErr error
			if tc.exists {
				createErr = gitserver.ErrBranchUpdateConflict
			}
			git.CreateBranch(ctx, gitserver.CreateBranchReq{ExpectedRepoID: 7, RepoType: req.RepoType, Namespace: "ns", Name: "r", BranchName: "pr/files", CommitID: "base", OnlyIfAbsent: true}).Return(createErr).Once()
			if tc.exists {
				require.ErrorIs(t, tester.CommitFiles(ctx, req), createErr)
				return
			}
			if tc.conflict {
				commitErr = gitserver.ErrBranchUpdateConflict
				git.DeleteRepoBranch(mock.Anything, gitserver.DeleteBranchReq{ExpectedRepoID: 7, RepoType: req.RepoType, Namespace: "ns", Name: "r", Ref: "pr/files", ExpectedOldOID: "base", Username: user.Username, Email: user.Email}).Return(gitserver.ErrBranchUpdateConflict).Once()
			}
			git.CommitFiles(ctx, gitserver.CommitFilesReq{
				ExpectedRepoID: 7, RepoType: req.RepoType, Namespace: "ns", Name: "r", Revision: "pr/files", StartSha: "base", Username: user.Username, UserId: user.ID, Email: user.Email, Message: "batch",
				Files: []gitserver.CommitFile{{Action: gitserver.CommitActionUpdate, Path: "a", Content: "YQ=="}, {Action: gitserver.CommitActionCreate, Path: "b.bin", Content: encoded}},
			}).Return(commitErr).Once()
			require.ErrorIs(t, tester.CommitFiles(ctx, req), commitErr)
		})
	}
}
