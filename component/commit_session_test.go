package component

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/commitsession"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func initializeCommitSessionTestComponent(ctx context.Context, t *testing.T) *testRepoWithMocks {
	repo := initializeTestRepoComponent(ctx, t)
	repo.config.Git.CommitSessionSigningKey = strings.Repeat("k", 32)
	return repo
}

func TestCommitSessionRequiresConfiguredKey(t *testing.T) {
	repo := initializeCommitSessionTestComponent(context.Background(), t)
	token := testSessionToken(t, repo, testSessionPayload())
	for _, key := range []string{"", "git-secret", strings.Repeat(" ", 32)} {
		repo.config.Git.CommitSessionSigningKey = key
		_, err := repo.newCommitSessionToken(testSessionPayload())
		require.Error(t, err)
		_, err = repo.parseCommitSessionToken(token)
		require.Error(t, err)
	}
}

func testSessionPayload() commitSessionPayload {
	return commitSessionPayload{
		RepoType:      types.ModelRepo,
		Namespace:     "user_name",
		Name:          "repo_name",
		Revision:      "main",
		StagingBranch: "__staging_1700000000_uuid",
		BaseSha:       "base-sha",
		Username:      "user_name",
		ExpiresAt:     time.Now().Add(time.Hour).Unix(),
	}
}

func testSessionToken(t *testing.T, repoComp *testRepoWithMocks, payload commitSessionPayload) string {
	t.Helper()
	token, err := repoComp.newCommitSessionToken(payload)
	require.NoError(t, err)
	return token
}

func TestCommitSessionToken_RoundTrip(t *testing.T) {
	repoComp := initializeCommitSessionTestComponent(context.TODO(), t)
	payload := testSessionPayload()

	token := testSessionToken(t, repoComp, payload)
	got, err := repoComp.parseCommitSessionToken(token)
	require.NoError(t, err)
	require.Equal(t, payload, *got)
}

func TestCommitSessionToken_RejectsTamperedToken(t *testing.T) {
	repoComp := initializeCommitSessionTestComponent(context.TODO(), t)
	token := testSessionToken(t, repoComp, testSessionPayload())

	tampered := token[:len(token)-1] + "x"
	if strings.HasSuffix(token, "x") {
		tampered = token[:len(token)-1] + "y"
	}
	_, err := repoComp.parseCommitSessionToken(tampered)
	require.ErrorIs(t, err, ErrCommitSessionInvalid)
}

func TestCommitSessionToken_RejectsExpiredToken(t *testing.T) {
	repoComp := initializeCommitSessionTestComponent(context.TODO(), t)
	payload := testSessionPayload()
	payload.ExpiresAt = time.Now().Add(-time.Minute).Unix()

	_, err := repoComp.parseCommitSessionToken(testSessionToken(t, repoComp, payload))
	require.ErrorIs(t, err, ErrCommitSessionExpired)
}

func TestRepoComponent_CreateCommitSession(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeCommitSessionTestComponent(ctx, t)

	user := database.User{Username: "user_name", UUID: "user-uuid"}
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Once()
	expectReBACCheck(repoComp, true)

	repo := &database.Repository{ID: 1, Path: "user_name/repo_name", Private: true}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, "user_name", "repo_name").Return(repo, nil)
	repoComp.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(mock.Anything, repo.ID).Return(nil, nil).Once()
	repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{ExpectedRepoID: repo.ID,
		Namespace: "user_name",
		Name:      "repo_name",
		Ref:       "main",
		RepoType:  types.ModelRepo,
	}).Return(&types.Branch{Name: "main", Commit: types.RepoBranchCommit{ID: "base-sha"}}, nil)

	repoComp.mocks.gitServer.EXPECT().CreateBranch(mock.Anything, mock.MatchedBy(func(r gitserver.CreateBranchReq) bool { return r.ExpectedRepoID == repo.ID && r.CommitID == "base-sha" })).Return(nil).Once()
	resp, err := repoComp.CreateCommitSession(ctx, types.CreateCommitSessionReq{
		Namespace:   "user_name",
		Name:        "repo_name",
		RepoType:    types.ModelRepo,
		Revision:    "main",
		CurrentUser: user.Username,
	})
	require.NoError(t, err)
	require.Equal(t, "base-sha", resp.BaseSha)
	require.NotEmpty(t, resp.SessionID)
	require.True(t, strings.HasPrefix(resp.StagingBranch, types.CommitSessionStagingBranchPrefix))

	payload, err := repoComp.parseCommitSessionToken(resp.SessionID)
	require.NoError(t, err)
	require.Equal(t, repo.ID, payload.RepoID)
	require.True(t, commitsession.IsRepositoryStagingBranch(repoComp.config.Git.CommitSessionSigningKey, types.ModelRepo, repo.ID, "transferred/new-name", resp.StagingBranch))
	require.Equal(t, resp.StagingBranch, payload.StagingBranch)
	require.Equal(t, "base-sha", payload.BaseSha)
}

func TestRepoComponent_CreateCommitSessionRejectsEmptyRepository(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeCommitSessionTestComponent(ctx, t)

	user := database.User{Username: "user_name", UUID: "user-uuid"}
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Once()
	expectReBACCheck(repoComp, true)

	repo := &database.Repository{ID: 1, Path: "user_name/repo_name"}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, "user_name", "repo_name").Return(repo, nil)
	repoComp.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(mock.Anything, repo.ID).Return(nil, nil).Once()
	repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(nil, nil)

	_, err := repoComp.CreateCommitSession(ctx, types.CreateCommitSessionReq{
		Namespace:   "user_name",
		Name:        "repo_name",
		RepoType:    types.ModelRepo,
		Revision:    "main",
		CurrentUser: user.Username,
	})
	require.ErrorIs(t, err, ErrCommitSessionEmptyRepo)
}

func TestRepoComponent_CreateCommitSessionRejectsProtectedBranch(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeCommitSessionTestComponent(ctx, t)

	user := database.User{Username: "user_name", UUID: "user-uuid"}
	repo := &database.Repository{ID: 1, Path: "user_name/repo_name", Private: true}
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Maybe()
	expectReBACCheck(repoComp, true)
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, "user_name", "repo_name").Return(repo, nil)
	repoComp.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(mock.Anything, repo.ID).
		Return([]database.ProtectedBranch{{ID: 1, RepositoryID: repo.ID, Pattern: "main"}}, nil).Once()
	_, err := repoComp.CreateCommitSession(ctx, types.CreateCommitSessionReq{
		Namespace:   "user_name",
		Name:        "repo_name",
		RepoType:    types.ModelRepo,
		Revision:    "main",
		CurrentUser: user.Username,
	})
	require.ErrorIs(t, err, errorx.ErrForbidden)
}

func TestRepoComponent_CommitSessionBatchFirstBatch(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeCommitSessionTestComponent(ctx, t)

	user := database.User{Username: "user_name", UUID: "user-uuid", Email: "user@example.com"}
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Twice()
	expectReBACCheck(repoComp, true)

	repo := &database.Repository{ID: 1, Path: "user_name/repo_name"}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, "user_name", "repo_name").Return(repo, nil)
	repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{ExpectedRepoID: repo.ID, Namespace: "user_name", Name: "repo_name", Ref: "main", RepoType: types.ModelRepo}).Return(&types.Branch{Commit: types.RepoBranchCommit{ID: "base-sha"}}, nil).Once()
	// The session starts with staging at the base commit.
	repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{ExpectedRepoID: repo.ID,
		Namespace: "user_name",
		Name:      "repo_name",
		Ref:       "__staging_1700000000_uuid",
		RepoType:  types.ModelRepo,
	}).Return(&types.Branch{Commit: types.RepoBranchCommit{ID: "base-sha"}}, nil).Once()
	repoComp.mocks.gitServer.EXPECT().GetFilesByRevisionAndPaths(mock.Anything, gitserver.GetFilesByRevisionAndPathsReq{
		PathsOnly: true, Paths: []string{"a.txt"},
		Namespace: "user_name",
		Name:      "repo_name",
		Revision:  "base-sha",
		RepoType:  types.ModelRepo,
	}).Return([]*types.File{}, nil)
	repoComp.mocks.gitServer.EXPECT().CommitFilesWithResult(mock.Anything, gitserver.CommitFilesReq{
		CommitSession: true,
		Namespace:     "user_name",
		Name:          "repo_name",
		RepoType:      types.ModelRepo,
		Revision:      "__staging_1700000000_uuid",
		StartSha:      "base-sha",
		Username:      user.Username,
		Email:         user.Email,
		Message:       "batch",
		Files: []gitserver.CommitFile{
			{Path: "a.txt", Content: "YQ==", Action: gitserver.CommitActionCreate},
		},
	}).Return("batch-sha", nil)

	payload := testSessionPayload()
	payload.Username = user.Username
	resp, err := repoComp.CommitSessionBatch(ctx, types.CommitSessionBatchReq{
		Namespace:      "user_name",
		Name:           "repo_name",
		RepoType:       types.ModelRepo,
		Revision:       "main",
		CurrentUser:    user.Username,
		SessionID:      testSessionToken(t, repoComp, payload),
		ExpectedOldSha: "base-sha",
		Message:        "batch",
		Files: []types.CommitFileReq{
			{Path: "a.txt", Action: types.CommitActionCreate, Content: "YQ=="},
		},
	})
	require.NoError(t, err)
	require.Equal(t, "batch-sha", resp.CommitSha)
}

func TestRepoComponent_CommitSessionBatchRejectsStaleExpectedSha(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeCommitSessionTestComponent(ctx, t)

	user := database.User{Username: "user_name", UUID: "user-uuid", Email: "user@example.com"}
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Twice()
	expectReBACCheck(repoComp, true)

	repo := &database.Repository{ID: 1, Path: "user_name/repo_name"}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, "user_name", "repo_name").Return(repo, nil)
	repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).
		Return(&types.Branch{Name: "__staging_1700000000_uuid", Commit: types.RepoBranchCommit{ID: "newer-sha"}}, nil)

	payload := testSessionPayload()
	payload.Username = user.Username
	_, err := repoComp.CommitSessionBatch(ctx, types.CommitSessionBatchReq{
		Namespace:      "user_name",
		Name:           "repo_name",
		RepoType:       types.ModelRepo,
		Revision:       "main",
		CurrentUser:    user.Username,
		SessionID:      testSessionToken(t, repoComp, payload),
		ExpectedOldSha: "base-sha",
		Message:        "batch",
		Files:          []types.CommitFileReq{{Path: "a.txt", Action: types.CommitActionCreate, Content: "YQ=="}},
	})
	require.ErrorIs(t, err, ErrCommitSessionConflict)
}

func TestRepoComponent_FinalizeCommitSession(t *testing.T) {
	for _, tc := range []struct {
		name       string
		publishErr error
		published  bool
		wantErr    error
	}{
		{"acknowledged", nil, true, nil},
		{"reply lost after publication", context.DeadlineExceeded, true, nil},
		{"concurrent finalizer won", gitserver.ErrBranchUpdateConflict, true, nil},
		{"target moved", gitserver.ErrBranchUpdateConflict, false, ErrCommitSessionConflict},
		{"hook rejected", gitserver.ErrPreReceiveRejected, false, gitserver.ErrPreReceiveRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			c := initializeCommitSessionTestComponent(ctx, t)
			p := testSessionPayload()
			user := database.User{ID: 42, Username: p.Username, Email: "user@example.com"}
			repo := &database.Repository{ID: 1, Path: p.Namespace + "/" + p.Name}
			p.RepoID = repo.ID
			p.StagingBranch = commitsession.NewRepositoryBranch(c.config.Git.CommitSessionSigningKey, p.RepoType, repo.ID, time.Now())
			receipt := commitsession.ResultBranch(c.config.Git.CommitSessionSigningKey, p.RepoType, repo.ID, repo.Path, p.StagingBranch)
			calls := 1
			if tc.published {
				calls++
			}
			expectReBACCheckTimes(c, true, calls)
			c.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, p.RepoType, p.Namespace, p.Name).Return(repo, nil).Times(calls * 2)
			c.mocks.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, repo.ID).Return(nil, nil).Times(calls)
			c.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, p.Username).Return(user, nil).Times(calls + 1)
			staging := gitserver.GetBranchReq{ExpectedRepoID: repo.ID, Namespace: p.Namespace, Name: p.Name, RepoType: p.RepoType, Ref: p.StagingBranch}
			result := staging
			result.Ref = receipt
			c.mocks.gitServer.EXPECT().GetRepoBranchByName(ctx, staging).Return(&types.Branch{Commit: types.RepoBranchCommit{ID: "tip"}}, nil).Once()
			c.mocks.gitServer.EXPECT().SquashCommit(ctx, gitserver.SquashCommitReq{
				Namespace: p.Namespace, Name: p.Name, RepoType: p.RepoType, Username: p.Username, Email: user.Email, StartSha: p.BaseSha, EndSha: "tip", Message: "release",
			}).Return("ours", nil).Once()
			c.mocks.gitServer.EXPECT().FFBranch(ctx, gitserver.FFBranchReq{
				UserID:    user.ID,
				Namespace: p.Namespace, Name: p.Name, RepoType: p.RepoType, Username: p.Username, Email: user.Email,
				Branch: p.Revision, ExpectedOldOid: p.BaseSha, CommitID: "ours", StagingBranch: p.StagingBranch, StagingTip: "tip", ResultBranch: receipt,
			}).Return(tc.publishErr).Once()
			sha := "ours"
			if tc.publishErr == gitserver.ErrBranchUpdateConflict && tc.published {
				sha = "winner"
			}
			var branch *types.Branch
			if tc.published {
				branch = &types.Branch{Commit: types.RepoBranchCommit{ID: sha}}
				c.mocks.gitServer.EXPECT().GetRepoBranchByName(ctx, staging).Return(nil, nil).Once()
			}
			c.mocks.gitServer.EXPECT().GetRepoBranchByName(ctx, result).Return(branch, nil)
			req := types.FinalizeCommitSessionReq{Namespace: p.Namespace, Name: p.Name, RepoType: p.RepoType, Revision: p.Revision, CurrentUser: p.Username, SessionID: testSessionToken(t, c, p), Message: "release"}
			for range calls {
				got, err := c.FinalizeCommitSession(ctx, req)
				require.ErrorIs(t, err, tc.wantErr)
				if tc.published {
					require.Equal(t, sha, got.CommitSha)
					require.Equal(t, repo.ID, got.RepoID)
					require.Equal(t, p.BaseSha, got.BaseSHA)
				}
			}
		})
	}
}

func TestRepoComponent_AbortCommitSession(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeCommitSessionTestComponent(ctx, t)

	user := database.User{Username: "user_name", UUID: "user-uuid", Email: "user@example.com"}
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Twice()
	expectReBACCheck(repoComp, true)

	repo := &database.Repository{ID: 1, Path: "user_name/repo_name"}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, "user_name", "repo_name").Return(repo, nil)
	repoComp.mocks.gitServer.EXPECT().GetRepoBranchByName(mock.Anything, gitserver.GetBranchReq{ExpectedRepoID: repo.ID,
		Namespace: "user_name",
		Name:      "repo_name",
		Ref:       "__staging_1700000000_uuid",
		RepoType:  types.ModelRepo,
	}).Return(&types.Branch{Name: "__staging_1700000000_uuid", Commit: types.RepoBranchCommit{ID: "staging-sha"}}, nil)
	repoComp.mocks.gitServer.EXPECT().DeleteRepoBranch(mock.Anything, gitserver.DeleteBranchReq{
		ExpectedRepoID: repo.ID, ExpectedOldOID: "staging-sha",
		CommitSession: true,
		Namespace:     "user_name",
		Name:          "repo_name",
		RepoType:      types.ModelRepo,
		Ref:           "__staging_1700000000_uuid",
		Username:      user.Username,
		Email:         user.Email,
	}).Return(nil)

	payload := testSessionPayload()
	payload.Username = user.Username
	err := repoComp.AbortCommitSession(ctx, types.AbortCommitSessionReq{
		Namespace:   "user_name",
		Name:        "repo_name",
		RepoType:    types.ModelRepo,
		Revision:    "main",
		CurrentUser: user.Username,
		SessionID:   testSessionToken(t, repoComp, payload),
	})
	require.NoError(t, err)
}

func TestRepoComponent_BranchesHidesStagingBranches(t *testing.T) {
	ctx := context.TODO()
	repoComp := initializeCommitSessionTestComponent(ctx, t)

	user := database.User{Username: "user_name", UUID: "user-uuid"}
	repoComp.mocks.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Once()
	expectReBACCheck(repoComp, true)

	repo := &database.Repository{ID: 1, Path: "user_name/repo_name", DefaultBranch: "main"}
	repoComp.mocks.stores.RepoMock().EXPECT().FindByPath(mock.Anything, types.ModelRepo, "user_name", "repo_name").Return(repo, nil)
	repoComp.mocks.gitServer.EXPECT().GetRepoBranches(mock.Anything, gitserver.GetBranchesReq{
		Namespace: "user_name",
		Name:      "repo_name",
		RepoType:  types.ModelRepo,
	}).Return([]types.Branch{
		{Name: "main"},
		{Name: "__staging_release"},
		{Name: commitsession.NewBranch(repoComp.config.Git.CommitSessionSigningKey, types.ModelRepo, repo.Path, time.Now())},
	}, nil)

	branches, err := repoComp.Branches(ctx, &types.GetBranchesReq{
		Namespace:   "user_name",
		Name:        "repo_name",
		RepoType:    types.ModelRepo,
		CurrentUser: user.Username,
	})
	require.NoError(t, err)
	require.Len(t, branches, 2)
	require.Equal(t, "__staging_release", branches[1].Name)
	require.Equal(t, "main", branches[0].Name)
}

func TestCommitSessionTokenRequiresOriginalPathAndRepository(t *testing.T) {
	c := initializeCommitSessionTestComponent(context.Background(), t)
	p := testSessionPayload()
	p.RepoID = 31
	token := testSessionToken(t, c, p)
	current := commitSessionIdentity{RepoType: p.RepoType, Namespace: "new-owner", Name: "renamed", Revision: p.Revision, CurrentUser: p.Username}
	_, err := c.validateCommitSession(token, current, 31)
	require.ErrorIs(t, err, ErrCommitSessionInvalid)
	current.Namespace, current.Name = p.Namespace, p.Name
	_, err = c.validateCommitSession(token, current, 31)
	require.NoError(t, err)
	_, err = c.validateCommitSession(token, current, 76)
	require.ErrorIs(t, err, ErrCommitSessionInvalid)
}

func TestPathChangeBlocksOnlyLegacySessionBranches(t *testing.T) {
	ctx := context.Background()
	c := initializeCommitSessionTestComponent(ctx, t)
	repo := &database.Repository{RepositoryType: types.ModelRepo, Path: "org/name", ID: 45}
	key := c.config.Git.CommitSessionSigningKey
	for _, tc := range []struct {
		branch  string
		blocked bool
	}{
		{commitsession.NewBranch(key, types.ModelRepo, "org/name", time.Now()), true},
		{commitsession.NewBranch(key, types.ModelRepo, "org/other", time.Now()), false},
		{commitsession.NewRepositoryBranch(key, types.ModelRepo, 45, time.Now()), false},
		{"__staging_release", false},
	} {
		c.mocks.gitServer.EXPECT().GetRepoBranches(ctx, gitserver.GetBranchesReq{RepoType: types.ModelRepo, Namespace: "org", Name: "name"}).Return([]types.Branch{{Name: tc.branch}}, nil).Once()
		blocked, err := c.hasLegacySessionBranch(ctx, repo)
		require.NoError(t, err)
		require.Equal(t, tc.blocked, blocked)
	}
}

func TestOrdinaryFileWritesRejectSessionBranchBeforeSideEffects(t *testing.T) {
	for _, op := range []string{"create", "create-new-branch", "update", "delete", "batch"} {
		t.Run(op, func(t *testing.T) {
			ctx := context.Background()
			c := initializeCommitSessionTestComponent(ctx, t)
			repo := &database.Repository{ID: 47, Path: "ns/r"}
			branch := commitsession.NewRepositoryBranch(c.config.Git.CommitSessionSigningKey, types.ModelRepo, repo.ID, time.Now())
			c.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "r").Return(repo, nil).Once()
			user := database.User{Username: "user", UUID: "user-uuid"}
			c.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Once()
			expectReBACCheck(c, true)
			var err error
			switch op {
			case "create", "create-new-branch":
				req := &types.CreateFileReq{Namespace: "ns", Name: "r", RepoType: types.ModelRepo, CurrentUser: user.Username, Branch: branch, FilePath: "weights.bin"}
				if op == "create-new-branch" {
					req.Branch, req.NewBranch = "main", branch
				}
				_, err = c.CreateFile(ctx, req)
			case "update":
				_, err = c.UpdateFile(ctx, &types.UpdateFileReq{Namespace: "ns", Name: "r", RepoType: types.ModelRepo, CurrentUser: user.Username, Branch: branch})
			case "delete":
				_, err = c.DeleteFile(ctx, &types.DeleteFileReq{Namespace: "ns", Name: "r", RepoType: types.ModelRepo, CurrentUser: user.Username, Branch: branch})
			case "batch":
				err = c.CommitFiles(ctx, types.CommitFilesReq{Namespace: "ns", Name: "r", RepoType: types.ModelRepo, CurrentUser: user.Username, Revision: branch})
			}
			require.ErrorContains(t, err, "commit session staging branch is read-only")
		})
	}
}
