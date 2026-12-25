package component

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockgit "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/git/gitserver"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/types"
)

type pullRequestTester struct {
	*pullRequestComponentImpl
	stores *tests.MockStores
	repo   *mockcomponent.MockRepoComponent
	git    *mockgit.MockGitServer
}

func newPullRequestTester(t *testing.T) *pullRequestTester {
	stores := tests.NewMockStores(t)
	repoComponent := mockcomponent.NewMockRepoComponent(t)
	gitServer := mockgit.NewMockGitServer(t)
	return &pullRequestTester{
		pullRequestComponentImpl: &pullRequestComponentImpl{
			pullRequestStore:     stores.PullRequest,
			protectedBranchStore: stores.ProtectedBranch,
			repoStore:            stores.Repo,
			userStore:            stores.User,
			gitServer:            gitServer,
			repoComponent:        repoComponent,
		},
		stores: stores,
		repo:   repoComponent,
		git:    gitServer,
	}
}

func testPullRequestRepo() *database.Repository {
	return &database.Repository{ID: 7, Path: "ns/n", RepositoryType: types.ModelRepo}
}

func testPullRequestUser() database.User {
	return database.User{ID: 1, Username: "alice", NickName: "Alice", Avatar: "a.png"}
}

func testBranch(name, sha string) *types.Branch {
	return &types.Branch{Name: name, Commit: types.RepoBranchCommit{ID: sha}}
}

func TestPullRequestComponent_Create(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	user := testPullRequestUser()

	tester.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(repo, nil)
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, "alice", repo, rebac.RepositoryCanWrite).Return(true, nil)
	tester.git.EXPECT().GetRepoBranchByName(ctx, mock.Anything).Return(testBranch("feature", "source"), nil).Twice()
	tester.stores.PullRequestMock().EXPECT().FindOpenByRepoIDAndSourceBranch(ctx, int64(7), "feature").Return(nil, sql.ErrNoRows)
	tester.stores.UserMock().EXPECT().FindByUsername(ctx, "alice").Return(user, nil)
	tester.stores.PullRequestMock().EXPECT().Create(ctx, mock.Anything).Return(&database.PullRequest{
		ID: 1, RepositoryID: 7, Number: 1, UserID: 1, Title: "t", SourceBranch: "feature", TargetBranch: "main",
		Status: database.PullRequestStatusOpen, CreatedAt: time.Now(),
	}, nil)
	tester.stores.UserMock().EXPECT().FindByIDs(ctx, mock.Anything).Return([]database.User{user}, nil)

	pr, err := tester.CreatePullRequest(ctx, types.CreatePullRequestReq{
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice",
		Title: "t", SourceBranch: "feature", TargetBranch: "main",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), pr.Number)
	require.Equal(t, types.PullRequestStatusOpen, pr.Status)
	require.Equal(t, "alice", pr.Author.Username)
}

func TestPullRequestComponent_CreateRejectsDuplicateOpen(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()

	tester.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(repo, nil)
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, "alice", repo, rebac.RepositoryCanWrite).Return(true, nil)
	tester.git.EXPECT().GetRepoBranchByName(ctx, mock.Anything).Return(testBranch("feature", "source"), nil).Twice()
	tester.stores.PullRequestMock().EXPECT().FindOpenByRepoIDAndSourceBranch(ctx, int64(7), "feature").
		Return(&database.PullRequest{ID: 1}, nil)

	_, err := tester.CreatePullRequest(ctx, types.CreatePullRequestReq{
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice",
		Title: "t", SourceBranch: "feature", TargetBranch: "main",
	})
	require.ErrorIs(t, err, ErrPullRequestAlreadyOpen)
}

func TestPullRequestComponent_ListFilesOpen(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	pr := &database.PullRequest{
		ID: 1, RepositoryID: 7, Number: 1, UserID: 1, Status: database.PullRequestStatusOpen,
		SourceBranch: "feature", TargetBranch: "main",
	}
	tester.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(repo, nil)
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, "alice", repo, rebac.RepositoryCanRead).Return(true, nil)
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(ctx, int64(7), int64(1)).Return(pr, nil)
	tester.git.EXPECT().GetRepoBranchByName(ctx, mock.Anything).Return(testBranch("feature", "source"), nil).Twice()
	tester.git.EXPECT().FindMergeBase(ctx, mock.Anything).Return("base", nil)
	tester.git.EXPECT().GetDiffBetweenTwoCommits(ctx, mock.Anything).Return(&types.GiteaCallbackPushReq{
		Commits: []types.GiteaCallbackPushReq_Commit{{Added: []string{"a.go", "b.go"}, Removed: []string{"old.go"}}},
	}, nil)
	tester.git.EXPECT().GetDiffStatsBetweenTwoCommits(ctx, mock.Anything).Return([]gitserver.DiffStat{
		{Path: "a.go", Additions: 3},
		{Path: "b.go", OldPath: "old.go", Additions: 1, Deletions: 2},
	}, nil)
	tester.git.EXPECT().GetFilePatches(ctx, gitserver.GetFilePatchesReq{
		GetDiffStatsReq: gitserver.GetDiffStatsReq{
			ExpectedRepoID: repo.ID, Namespace: "ns", Name: "n", RepoType: types.ModelRepo,
			LeftCommitID: "base", RightCommitID: "source",
		},
		Paths: []string{"a.go", "b.go", "old.go"},
	}).Return(map[string]gitserver.FilePatch{"a.go": {Text: "+line"}, "b.go": {Truncated: true}}, nil)

	resp, err := tester.ListPullRequestFiles(ctx, types.ListPullRequestFilesReq{
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice", Number: 1, Per: 10, Page: 1, IncludePatch: true,
	})
	require.NoError(t, err)
	require.Equal(t, 2, resp.Total)
	require.Equal(t, 4, resp.Additions)
	require.Equal(t, 2, resp.Deletions)
	require.Equal(t, types.PullRequestFileAdded, resp.Files[0].Status)
	require.Equal(t, types.PullRequestFileRenamed, resp.Files[1].Status)
	require.Equal(t, "old.go", resp.Files[1].OldPath)
	require.Equal(t, "+line", resp.Files[0].Patch)
	require.True(t, resp.Files[1].Truncated)
}

func TestPullRequestComponent_MergeFastForward(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	user := testPullRequestUser()
	openPR := &database.PullRequest{
		ID: 1, RepositoryID: 7, Number: 1, UserID: 1, Status: database.PullRequestStatusOpen,
		SourceBranch: "feature", TargetBranch: "main", Title: "t",
	}
	mergedPR := &database.PullRequest{
		ID: 1, RepositoryID: 7, Number: 1, UserID: 1, Status: database.PullRequestStatusMerged,
		SourceBranch: "feature", TargetBranch: "main", Title: "t",
		MergeCommitSHA: "source", MergedByUserID: 1, MergedAt: time.Now(), MergeStrategy: "fast_forward",
	}
	tester.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(repo, nil)
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, "alice", repo, rebac.RepositoryCanAdmin).Return(true, nil)
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(ctx, int64(7), int64(1)).Return(openPR, nil).Once()
	tester.git.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("feature", "source"), nil).Once()
	tester.git.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("main", "target"), nil).Once()
	tester.git.EXPECT().FindMergeBase(mock.Anything, mock.Anything).Return("target", nil)
	tester.stores.PullRequestMock().EXPECT().SetMergeAttempt(mock.Anything, int64(1), "", mock.Anything).Return(true, nil).Once()
	tester.stores.PullRequestMock().EXPECT().SetMergeAttempt(mock.Anything, int64(1), mock.Anything, mock.MatchedBy(confirmedAttempt)).Return(true, nil).Once()
	tester.git.EXPECT().FastForwardBranch(mock.Anything, mock.Anything).Return(nil).Once()
	tester.stores.UserMock().EXPECT().FindByUsername(mock.Anything, "alice").Return(user, nil)
	tester.stores.PullRequestMock().EXPECT().UpdateMerged(mock.Anything, mock.MatchedBy(func(update database.PullRequestMergeUpdate) bool {
		return update.ID == 1 && update.CommitSHA == "source" && update.BaseSHA == "target" && update.UserID == 1 && update.Strategy == "fast_forward"
	})).Return(nil)
	tester.stores.ProtectedBranchMock().EXPECT().ListByRepoID(mock.Anything, repo.ID).Return(nil, nil).Once()
	tester.stores.UserMock().EXPECT().FindByID(mock.Anything, user.ID).Return(user, nil).Once()
	tester.git.EXPECT().DeleteRepoBranch(mock.Anything, gitserver.DeleteBranchReq{
		ExpectedRepoID: repo.ID, ExpectedOldOID: "source", UserID: user.ID,
		Namespace: "ns", Name: "n", RepoType: types.ModelRepo, Ref: "feature",
		Username: user.Username, Email: user.Email,
	}).Return(nil).Once()
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(mock.Anything, int64(7), int64(1)).Return(mergedPR, nil).Once()
	tester.stores.UserMock().EXPECT().FindByIDs(mock.Anything, mock.Anything).Return([]database.User{user}, nil)

	resp, err := tester.MergePullRequest(ctx, types.MergePullRequestReq{ExpectedBaseSHA: "target", ExpectedHeadSHA: "source",
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice",
		Number: 1, Strategy: types.MergeStrategyFastForward, DeleteSourceBranch: true,
	})
	require.NoError(t, err)
	require.Equal(t, "source", resp.PullRequest.MergeCommitSHA)
	require.Equal(t, types.PullRequestStatusMerged, resp.PullRequest.Status)
	require.True(t, resp.SourceBranchDeleted)
}

func TestPullRequestComponent_MergeTargetAdvanced(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	openPR := &database.PullRequest{
		ID: 1, RepositoryID: 7, Number: 1, UserID: 1, Status: database.PullRequestStatusOpen,
		SourceBranch: "feature", TargetBranch: "main",
	}
	tester.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(repo, nil)
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, "alice", repo, rebac.RepositoryCanAdmin).Return(true, nil)
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(ctx, int64(7), int64(1)).Return(openPR, nil)
	tester.git.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("feature", "source"), nil).Once()
	tester.git.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("main", "target"), nil).Once()
	tester.git.EXPECT().FindMergeBase(mock.Anything, mock.Anything).Return("older", nil)

	_, err := tester.MergePullRequest(ctx, types.MergePullRequestReq{ExpectedBaseSHA: "older", ExpectedHeadSHA: "source",
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice",
		Number: 1, Strategy: types.MergeStrategyFastForward,
	})
	require.ErrorIs(t, err, ErrPullRequestTargetAdvanced)
}

func TestPullRequestComponent_MergeRejectsNewSourceBeforeWriting(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	openPR := &database.PullRequest{
		ID: 1, RepositoryID: 7, Number: 1, UserID: 1, Status: database.PullRequestStatusOpen,
		SourceBranch: "feature", TargetBranch: "main",
	}
	tester.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(repo, nil)
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, "alice", repo, rebac.RepositoryCanAdmin).Return(true, nil)
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(ctx, int64(7), int64(1)).Return(openPR, nil)
	tester.git.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("feature", "source"), nil).Once()
	_, err := tester.MergePullRequest(ctx, types.MergePullRequestReq{ExpectedBaseSHA: "target", ExpectedHeadSHA: "reviewed", RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice", Number: 1, Strategy: types.MergeStrategyMergeCommit})
	require.ErrorIs(t, err, ErrPullRequestVersionChanged)
}

func TestPullRequestComponent_MergeRejectsChangedBaseBeforeWriting(t *testing.T) {
	for _, strategy := range []types.MergeStrategy{types.MergeStrategyFastForward, types.MergeStrategySquash, types.MergeStrategyMergeCommit} {
		t.Run(string(strategy), func(t *testing.T) {
			tester := newPullRequestTester(t)
			repo := testPullRequestRepo()
			pr := &database.PullRequest{SourceBranch: "feature", TargetBranch: "main"}
			git := tester.git.EXPECT()
			git.GetRepoBranchByName(mock.Anything, mock.MatchedBy(func(req gitserver.GetBranchReq) bool { return req.Ref == "feature" })).
				Return(testBranch("feature", "reviewed-head"), nil).Once()
			git.GetRepoBranchByName(mock.Anything, mock.MatchedBy(func(req gitserver.GetBranchReq) bool { return req.Ref == "main" })).
				Return(testBranch("main", "rewound"), nil).Once()
			git.FindMergeBase(mock.Anything, gitserver.GetMergeBaseReq{
				ExpectedRepoID: repo.ID, Namespace: "ns", Name: "n", RepoType: types.ModelRepo, LeftCommitID: "rewound", RightCommitID: "reviewed-head",
			}).Return("rewound", nil).Once()

			_, err := tester.startMerge(context.Background(), repo, pr, types.MergePullRequestReq{
				Strategy: strategy, ExpectedHeadSHA: "reviewed-head", ExpectedBaseSHA: "previous-base",
			})
			require.ErrorIs(t, err, ErrPullRequestVersionChanged)
		})
	}
}

func confirmedAttempt(attempt *database.PullRequestMergeAttempt) bool {
	return attempt != nil && attempt.AppliedAt != nil
}

func TestPullRequestComponent_RecoversMergeAfterDatabaseFailure(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo, user := testPullRequestRepo(), testPullRequestUser()
	open := database.PullRequest{
		ID: 1, RepositoryID: repo.ID, Number: 1, UserID: user.ID, Status: database.PullRequestStatusOpen,
		SourceBranch: "feature", TargetBranch: "main",
	}
	pending := open
	merged := open
	merged.Status, merged.MergeCommitSHA = database.PullRequestStatusMerged, "squashed"
	tester.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(repo, nil).Twice()
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, user.Username, repo, rebac.RepositoryCanAdmin).Return(true, nil).Twice()
	store := tester.stores.PullRequestMock().EXPECT()
	store.FindByRepoIDAndNumber(ctx, repo.ID, int64(1)).Return(&open, nil).Once()
	git := tester.git.EXPECT()
	git.GetRepoBranchByName(mock.Anything, mock.MatchedBy(func(req gitserver.GetBranchReq) bool { return req.Ref == "feature" })).
		Return(testBranch("feature", "source"), nil).Once()
	git.GetRepoBranchByName(mock.Anything, mock.MatchedBy(func(req gitserver.GetBranchReq) bool { return req.Ref == "main" })).
		Return(testBranch("main", "base"), nil).Once()
	git.FindMergeBase(mock.Anything, mock.Anything).Return("base", nil).Once()
	tester.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Once()
	tester.stores.UserMock().EXPECT().FindByID(mock.Anything, user.ID).Return(user, nil).Once()
	git.SquashCommits(mock.Anything, mock.Anything).Return("squashed", nil).Once()
	reserve := store.SetMergeAttempt(mock.Anything, open.ID, "", mock.Anything).
		Run(func(_ context.Context, _ int64, _ string, attempt *database.PullRequestMergeAttempt) {
			saved := *attempt
			pending.MergeAttempt = &saved
		}).Return(true, nil).Once()
	git.FastForwardBranch(mock.Anything, mock.Anything).Return(nil).NotBefore(reserve).Once()
	persist := mock.MatchedBy(func(update database.PullRequestMergeUpdate) bool {
		return pending.MergeAttempt != nil && update.AttemptID == pending.MergeAttempt.ID &&
			update.CommitSHA == "squashed" && update.BaseSHA == "base" && update.Strategy == "squash"
	})
	dbError := errors.New("database unavailable")
	store.SetMergeAttempt(mock.Anything, open.ID, mock.Anything, mock.MatchedBy(confirmedAttempt)).
		Run(func(_ context.Context, _ int64, id string, attempt *database.PullRequestMergeAttempt) {
			require.Equal(t, pending.MergeAttempt.ID, id)
			saved := *attempt
			pending.MergeAttempt = &saved
		}).Return(true, nil).Once()
	store.UpdateMerged(mock.Anything, persist).Return(dbError).Once()
	req := types.MergePullRequestReq{ExpectedBaseSHA: "base", ExpectedHeadSHA: "source", RepoType: types.ModelRepo, Namespace: "ns", Name: "n",
		CurrentUser: user.Username, Number: 1, Strategy: types.MergeStrategySquash}

	_, err := tester.MergePullRequest(ctx, req)
	require.ErrorIs(t, err, dbError)

	// Recovery uses the acknowledged attempt even if the target subsequently moves.
	store.FindByRepoIDAndNumber(ctx, repo.ID, int64(1)).Return(&pending, nil).Once()
	store.UpdateMerged(mock.Anything, persist).Return(nil).Once()
	store.FindByRepoIDAndNumber(mock.Anything, repo.ID, int64(1)).Return(&merged, nil).Once()
	tester.stores.UserMock().EXPECT().FindByIDs(mock.Anything, mock.Anything).Return([]database.User{user}, nil).Once()

	resp, err := tester.MergePullRequest(ctx, req)
	require.NoError(t, err)
	require.Equal(t, types.PullRequestStatusMerged, resp.PullRequest.Status)
	require.Equal(t, "squashed", resp.PullRequest.MergeCommitSHA)
}

func TestPullRequestComponent_RetainsProtectedAndDefaultSourceBranches(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name, branch string
	}{
		{name: "default", branch: "main"},
		{name: "protected", branch: "release/v1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			tester := newPullRequestTester(t)
			repo := testPullRequestRepo()
			repo.DefaultBranch = "main"
			if test.branch != repo.DefaultBranch {
				tester.stores.ProtectedBranchMock().EXPECT().ListByRepoID(ctx, repo.ID).
					Return([]database.ProtectedBranch{{Pattern: "release/*", AllowOwnerPush: true}}, nil).Once()
			}
			require.False(t, tester.deleteSourceBranch(ctx, repo, &database.PullRequest{SourceBranch: test.branch},
				database.PullRequestMergeAttempt{SourceSHA: "old", UserID: 1, DeleteSourceBranch: true}))
		})
	}
}

func TestPullRequestComponent_MergeDoesNotReplaceAnActiveAttempt(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	tester.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(repo, nil).Once()
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, "alice", repo, rebac.RepositoryCanAdmin).Return(true, nil).Once()
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(ctx, repo.ID, int64(1)).Return(&database.PullRequest{
		ID: 1, RepositoryID: repo.ID, Number: 1, Status: database.PullRequestStatusOpen,
		SourceBranch: "feature", TargetBranch: "main",
		MergeAttempt: &database.PullRequestMergeAttempt{ID: "active", BaseSHA: "base", CommitSHA: "prepared", StartedAt: time.Now()},
	}, nil).Once()
	_, err := tester.MergePullRequest(ctx, types.MergePullRequestReq{ExpectedBaseSHA: "target", ExpectedHeadSHA: "source",
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice", Number: 1, Strategy: types.MergeStrategyMergeCommit,
	})
	require.ErrorIs(t, err, ErrPullRequestMergeInProgress)
}

func TestPullRequestComponent_AcknowledgementFailureRetainsAttempt(t *testing.T) {
	tester := newPullRequestTester(t)
	ctx := context.Background()
	repo := testPullRequestRepo()
	pr := &database.PullRequest{ID: 1, Number: 2, SourceBranch: "feature", TargetBranch: "main"}
	// Only the pre-Git reservation reached storage. Simulate losing the subsequent DB write.
	prepared := database.PullRequestMergeAttempt{ID: "prepared", BaseSHA: "base", SourceSHA: "source", CommitSHA: "source",
		Strategy: "fast_forward", UserID: 1, StartedAt: time.Now().Add(-time.Hour), DeleteSourceBranch: true}
	pr.MergeAttempt = &prepared
	inMemory := prepared
	dbErr := errors.New("database unavailable")
	tester.stores.PullRequestMock().EXPECT().SetMergeAttempt(mock.Anything, pr.ID, prepared.ID, mock.MatchedBy(confirmedAttempt)).Return(false, dbErr).Once()
	require.ErrorIs(t, tester.acknowledgeMerge(ctx, pr.ID, &inMemory), dbErr)
	for range 2 {
		resp, err := tester.recoverMerge(ctx, repo, pr)
		require.Nil(t, resp)
		require.ErrorIs(t, err, ErrPullRequestMergeUnconfirmed)
		require.Contains(t, err.Error(), "reconcile-pr-merge")
	}
}

func TestPullRequestComponent_AlreadyIntegratedSource(t *testing.T) {
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	pr := &database.PullRequest{SourceBranch: "feature", TargetBranch: "main"}
	tester.git.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("feature", "source"), nil).Once()
	tester.git.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("main", "descendant"), nil).Once()
	tester.git.EXPECT().FindMergeBase(mock.Anything, mock.Anything).Return("source", nil).Once()
	_, err := tester.startMerge(context.Background(), repo, pr, types.MergePullRequestReq{
		Strategy: types.MergeStrategyMergeCommit, ExpectedBaseSHA: "source", ExpectedHeadSHA: "source", DeleteSourceBranch: true,
	})
	require.ErrorIs(t, err, ErrPullRequestNoChanges)
}

func TestPullRequestComponent_MergeConflict(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	user := testPullRequestUser()
	openPR := &database.PullRequest{
		ID: 1, RepositoryID: 7, Number: 1, UserID: 1, Status: database.PullRequestStatusOpen,
		SourceBranch: "feature", TargetBranch: "main", Title: "t",
	}
	tester.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(repo, nil)
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, "alice", repo, rebac.RepositoryCanAdmin).Return(true, nil)
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(ctx, int64(7), int64(1)).Return(openPR, nil)
	tester.git.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("feature", "source"), nil).Once()
	tester.git.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("main", "target"), nil).Once()
	tester.stores.UserMock().EXPECT().FindByUsername(mock.Anything, "alice").Return(user, nil)
	tester.git.EXPECT().FindMergeBase(mock.Anything, gitserver.GetMergeBaseReq{
		ExpectedRepoID: repo.ID, Namespace: "ns", Name: "n", RepoType: types.ModelRepo, LeftCommitID: "target", RightCommitID: "source",
	}).Return("common", nil).Once()
	// The target advanced independently of the source. A stable base permits a merge commit.
	tester.git.EXPECT().MergeBranch(mock.Anything, mock.MatchedBy(func(req gitserver.MergeBranchReq) bool {
		return req.ExpectedOldOID == "target" && req.SourceCommitID == "source"
	})).Return("", gitserver.ErrMergeConflict)

	_, err := tester.MergePullRequest(ctx, types.MergePullRequestReq{ExpectedBaseSHA: "common", ExpectedHeadSHA: "source",
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice",
		Number: 1, Strategy: types.MergeStrategyMergeCommit,
	})
	require.ErrorIs(t, err, ErrPullRequestMergeConflict)
}

func TestPullRequestComponent_MergeApplyFailureAfterReservation(t *testing.T) {
	lostReply := errors.New("connection closed before acknowledgement")
	for _, tc := range []struct {
		name          string
		failure, want error
		release       bool
	}{
		{"reference update rejected", gitserver.ErrBranchUpdateConflict, ErrPullRequestTargetAdvanced, true},
		{"pre-update hook rejected", gitserver.ErrPreReceiveRejected, gitserver.ErrPreReceiveRejected, true},
		{"commit acknowledgement lost", gitserver.ErrBranchUpdateUnconfirmed, ErrPullRequestMergeUnconfirmed, false},
		{"reply lost", lostReply, lostReply, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tester := newPullRequestTester(t)
			repo, user := testPullRequestRepo(), testPullRequestUser()
			pr := &database.PullRequest{ID: 17, SourceBranch: "feature", TargetBranch: "main"}
			git := tester.git.EXPECT()
			git.GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("feature", "head"), nil).Once()
			git.GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("main", "target"), nil).Once()
			git.FindMergeBase(mock.Anything, mock.Anything).Return("base", nil).Once()
			tester.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Once()
			store := tester.stores.PullRequestMock().EXPECT()
			var reservedID string
			store.SetMergeAttempt(mock.Anything, pr.ID, "", mock.Anything).Run(func(_ context.Context, _ int64, _ string, attempt *database.PullRequestMergeAttempt) {
				reservedID = attempt.ID
				require.NotEmpty(t, reservedID)
				require.Equal(t, "prepared", attempt.CommitSHA)
			}).Return(true, nil).Once()
			if tc.release {
				store.SetMergeAttempt(mock.MatchedBy(func(ctx context.Context) bool { return ctx.Err() == nil }), pr.ID,
					mock.MatchedBy(func(id string) bool { return id != "" && id == reservedID }), (*database.PullRequestMergeAttempt)(nil)).Return(true, nil).Once()
			}
			git.MergeBranch(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, req gitserver.MergeBranchReq) (string, error) {
				require.NoError(t, req.BeforeApply("prepared"))
				cancel()
				return "", tc.failure
			}).Once()
			_, err := tester.startMerge(ctx, repo, pr, types.MergePullRequestReq{
				CurrentUser: user.Username, Strategy: types.MergeStrategyMergeCommit, ExpectedHeadSHA: "head", ExpectedBaseSHA: "base", DeleteSourceBranch: true,
			})
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestPullRequestComponent_MergeCommitAfterIndependentTargetAdvance(t *testing.T) {
	tester := newPullRequestTester(t)
	repo, user := testPullRequestRepo(), testPullRequestUser()
	pr := &database.PullRequest{ID: 1, Number: 2, UserID: user.ID, SourceBranch: "feature", TargetBranch: "main"}
	git := tester.git.EXPECT()
	git.GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("feature", "head"), nil).Once()
	git.GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("main", "advanced"), nil).Once()
	git.FindMergeBase(mock.Anything, gitserver.GetMergeBaseReq{
		ExpectedRepoID: repo.ID, Namespace: "ns", Name: "n", RepoType: types.ModelRepo, LeftCommitID: "advanced", RightCommitID: "head",
	}).Return("reviewed-base", nil).Once()
	tester.stores.UserMock().EXPECT().FindByUsername(mock.Anything, user.Username).Return(user, nil).Once()
	store := tester.stores.PullRequestMock().EXPECT()
	store.SetMergeAttempt(mock.Anything, pr.ID, "", mock.Anything).Return(true, nil).Once()
	store.SetMergeAttempt(mock.Anything, pr.ID, mock.Anything, mock.MatchedBy(confirmedAttempt)).Return(true, nil).Once()
	git.MergeBranch(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, req gitserver.MergeBranchReq) (string, error) {
		require.Equal(t, "advanced", req.ExpectedOldOID)
		require.Equal(t, "head", req.SourceCommitID)
		return "merged", req.BeforeApply("merged")
	}).Once()
	store.UpdateMerged(mock.Anything, mock.MatchedBy(func(update database.PullRequestMergeUpdate) bool {
		return update.BaseSHA == "advanced" && update.CommitSHA == "merged"
	})).Return(nil).Once()
	merged := *pr
	merged.Status, merged.MergeCommitSHA = database.PullRequestStatusMerged, "merged"
	store.FindByRepoIDAndNumber(mock.Anything, repo.ID, pr.Number).Return(&merged, nil).Once()
	tester.stores.UserMock().EXPECT().FindByIDs(mock.Anything, mock.Anything).Return([]database.User{user}, nil).Once()

	resp, err := tester.startMerge(context.Background(), repo, pr, types.MergePullRequestReq{
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: user.Username,
		Strategy: types.MergeStrategyMergeCommit, ExpectedHeadSHA: "head", ExpectedBaseSHA: "reviewed-base",
	})
	require.NoError(t, err)
	require.Equal(t, "merged", resp.PullRequest.MergeCommitSHA)
}

func TestPullRequestComponent_MergeSquash(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	user := testPullRequestUser()
	openPR := &database.PullRequest{
		ID: 1, RepositoryID: 7, Number: 1, UserID: 1, Status: database.PullRequestStatusOpen,
		SourceBranch: "feature", TargetBranch: "main", Title: "t",
	}
	mergedPR := &database.PullRequest{
		ID: 1, RepositoryID: 7, Number: 1, UserID: 1, Status: database.PullRequestStatusMerged,
		SourceBranch: "feature", TargetBranch: "main", Title: "t",
		MergeCommitSHA: "squash", MergedByUserID: 1, MergedAt: time.Now(), MergeStrategy: "squash",
	}
	tester.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(repo, nil)
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, "alice", repo, rebac.RepositoryCanAdmin).Return(true, nil)
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(ctx, int64(7), int64(1)).Return(openPR, nil).Once()
	tester.git.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("feature", "source"), nil).Once()
	tester.git.EXPECT().GetRepoBranchByName(mock.Anything, mock.Anything).Return(testBranch("main", "target"), nil).Once()
	tester.git.EXPECT().FindMergeBase(mock.Anything, mock.Anything).Return("target", nil)
	tester.stores.UserMock().EXPECT().FindByUsername(mock.Anything, "alice").Return(user, nil)
	tester.stores.UserMock().EXPECT().FindByID(mock.Anything, int64(1)).Return(user, nil)
	tester.git.EXPECT().SquashCommits(mock.Anything, mock.Anything).Return("squash", nil)
	tester.stores.PullRequestMock().EXPECT().SetMergeAttempt(mock.Anything, int64(1), "", mock.Anything).Return(true, nil).Once()
	tester.stores.PullRequestMock().EXPECT().SetMergeAttempt(mock.Anything, int64(1), mock.Anything, mock.MatchedBy(confirmedAttempt)).Return(true, nil).Once()
	tester.git.EXPECT().FastForwardBranch(mock.Anything, mock.Anything).Return(nil).Once()
	tester.stores.PullRequestMock().EXPECT().UpdateMerged(mock.Anything, mock.MatchedBy(func(update database.PullRequestMergeUpdate) bool {
		return update.ID == 1 && update.CommitSHA == "squash" && update.BaseSHA == "target" && update.UserID == 1 && update.Strategy == "squash"
	})).Return(nil)
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(mock.Anything, int64(7), int64(1)).Return(mergedPR, nil).Once()
	tester.stores.UserMock().EXPECT().FindByIDs(mock.Anything, mock.Anything).Return([]database.User{user}, nil)

	resp, err := tester.MergePullRequest(ctx, types.MergePullRequestReq{ExpectedBaseSHA: "target", ExpectedHeadSHA: "source",
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice",
		Number: 1, Strategy: types.MergeStrategySquash,
	})
	require.NoError(t, err)
	require.Equal(t, "squash", resp.PullRequest.MergeCommitSHA)
}

func TestPullRequestComponent_MergeRejectsNonOpen(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	tester.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "ns", "n").Return(repo, nil)
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, "alice", repo, rebac.RepositoryCanAdmin).Return(true, nil)
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(ctx, int64(7), int64(1)).
		Return(&database.PullRequest{ID: 1, Status: database.PullRequestStatusMerged}, nil)

	_, err := tester.MergePullRequest(ctx, types.MergePullRequestReq{ExpectedBaseSHA: "target", ExpectedHeadSHA: "source",
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", CurrentUser: "alice",
		Number: 1, Strategy: types.MergeStrategyMergeCommit,
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, errorx.ErrBadRequest))
}
