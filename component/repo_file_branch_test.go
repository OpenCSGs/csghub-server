package component

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func TestUpdateFileThroughPullRequestBranch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		newMode bool
		stale   bool
	}{
		{name: "direct protected edit is forbidden"},
		{name: "protected base can be edited through a distinct branch", newMode: true},
		{name: "stale edit does not create a branch", newMode: true, stale: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := types.WithAdminAuthorization(context.Background())
			tester := initializeTestRepoComponent(ctx, t)
			repo := &database.Repository{ID: 7, DefaultBranch: "main"}
			user := database.User{ID: 1, Username: "alice", Email: "alice@example.com"}
			req := &types.UpdateFileReq{
				RepoType: types.ModelRepo, Namespace: "ns", Name: "r", Username: user.Username, CurrentUser: user.Username,
				Branch: "main", FilePath: "README.md", OriginPath: "docs.md", SHA: "editor-blob", RequireNewBranch: tc.newMode,
			}
			tester.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, req.RepoType, req.Namespace, req.Name).Return(repo, nil).Once()
			tester.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil)
			tester.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, repo.ID).
				Return([]database.ProtectedBranch{{Pattern: "main"}}, nil).Once()
			if !tc.newMode {
				_, err := tester.UpdateFile(ctx, req)
				require.ErrorIs(t, err, errorx.ErrForbidden)
				return
			}

			req.NewBranch = "pr/edit-docs"
			tester.mocks.stores.NamespaceMock().EXPECT().FindByPath(ctx, req.Namespace).Return(database.Namespace{}, nil).Once()
			tester.mocks.gitServer.EXPECT().GetRepoFileContents(ctx, gitserver.GetRepoInfoByPathReq{
				RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, Ref: "main", Path: GitAttributesFileName,
			}).Return(&types.File{}, nil).Once()
			tester.mocks.gitServer.EXPECT().GetRepoBranchByName(ctx, gitserver.GetBranchReq{
				ExpectedRepoID: repo.ID, RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, Ref: "main",
			}).Return(testBranch("main", "base"), nil).Once()
			blob := req.SHA
			if tc.stale {
				blob = "updated-blob"
			}
			tester.mocks.gitServer.EXPECT().GetRepoFileTree(ctx, gitserver.GetRepoInfoByPathReq{
				ExpectedRepoID: repo.ID, RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name,
				Ref: "base", Path: req.OriginPath, File: true,
			}).Return([]*types.File{{Path: req.OriginPath, SHA: blob}}, nil).Once()
			if tc.stale {
				_, err := tester.UpdateFile(ctx, req)
				require.ErrorIs(t, err, gitserver.ErrBranchUpdateConflict)
				return
			}
			tester.mocks.gitServer.EXPECT().CreateBranch(ctx, gitserver.CreateBranchReq{
				ExpectedRepoID: repo.ID, RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name,
				BranchName: req.NewBranch, CommitID: "base", OnlyIfAbsent: true,
			}).Return(nil).Once()
			edit := *req
			edit.Branch, edit.StartSha, edit.ExpectedOldOID = req.NewBranch, "base", "base"
			edit.ExpectedRepoID, edit.UserId, edit.Email = repo.ID, user.ID, user.Email
			tester.mocks.gitServer.EXPECT().UpdateRepoFile(&edit).Return(nil).Once()
			tester.mocks.stores.RepoMock().EXPECT().SetUpdateTimeByPath(mock.Anything, req.RepoType, req.Namespace, req.Name, mock.Anything).Return(nil).Once()

			_, err := tester.UpdateFile(ctx, req)
			require.NoError(t, err)
		})
	}
}

func TestCreateFileDeniesDirectProtectedBranchWriteForAdmin(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	tester := initializeTestRepoComponent(ctx, t)
	tester.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "r").
		Return(&database.Repository{ID: 7, DefaultBranch: "main"}, nil).Once()
	tester.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "admin").
		Return(database.User{ID: 1, Username: "admin"}, nil).Once()
	tester.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, int64(7)).
		Return([]database.ProtectedBranch{{Pattern: "main"}}, nil).Once()

	_, err := tester.CreateFile(ctx, &types.CreateFileReq{
		RepoType: types.ModelRepo, Namespace: "ns", Name: "r", CurrentUser: "admin", Username: "admin",
		Branch: "main", FilePath: "new.txt",
	})
	require.ErrorIs(t, err, errorx.ErrForbidden)
}

func TestCreateFileOnNewBranch(t *testing.T) {
	commitError := errors.New("commit failed")
	for _, tc := range []struct {
		name        string
		createError error
		commitError error
	}{
		{name: "commits only to the new branch"},
		{name: "existing branch is not written", createError: gitserver.ErrBranchUpdateConflict},
		{name: "commit failure cleans up only the reserved revision", commitError: commitError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tester := initializeTestRepoComponent(ctx, t)
			repo := &database.Repository{ID: 7, DefaultBranch: "main"}
			req := &types.CreateFileReq{
				RepoType: types.ModelRepo, Namespace: "ns", Name: "r", Username: "alice", UserId: 1,
				Branch: "main", NewBranch: "pr/new-file", FilePath: "README.md", RequireNewBranch: true,
			}
			tester.mocks.gitServer.EXPECT().GetRepoBranchByName(ctx, gitserver.GetBranchReq{
				ExpectedRepoID: repo.ID, RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name, Ref: "main",
			}).Return(testBranch("main", "base"), nil).Once()
			tester.mocks.gitServer.EXPECT().CreateBranch(ctx, gitserver.CreateBranchReq{
				ExpectedRepoID: repo.ID, RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name,
				BranchName: req.NewBranch, CommitID: "base", OnlyIfAbsent: true,
			}).Return(tc.createError).Once()
			if tc.createError == nil {
				commit := *req
				commit.ExpectedRepoID = repo.ID
				commit.Branch, commit.StartSha, commit.ExpectedOldOID = req.NewBranch, "base", "base"
				tester.mocks.gitServer.EXPECT().CreateRepoFile(&commit).Return(tc.commitError).Once()
			}
			if tc.commitError != nil {
				tester.mocks.gitServer.EXPECT().DeleteRepoBranch(mock.Anything, gitserver.DeleteBranchReq{
					ExpectedRepoID: repo.ID, RepoType: req.RepoType, Namespace: req.Namespace, Name: req.Name,
					Ref: req.NewBranch, ExpectedOldOID: "base", Username: req.Username,
				}).Return(nil).Once()
			}
			wantErr := tc.createError
			if wantErr == nil {
				wantErr = tc.commitError
			}
			require.ErrorIs(t, tester.createFileOnNewBranch(ctx, repo, req), wantErr)
		})
	}
}
