package component

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func reviewTestTarget(user database.User) types.GetPullRequestReq {
	return types.GetPullRequestReq{
		RepoType: types.ModelRepo, Namespace: "ns", Name: "n", Number: 1, CurrentUser: user.Username,
	}
}

func expectReviewDiff(t *testing.T, tester *pullRequestTester, repo *database.Repository, pr *database.PullRequest, patch string) {
	t.Helper()
	ctx := context.Background()
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(ctx, repo.ID, pr.Number).Return(pr, nil).Once()
	tester.git.EXPECT().GetRepoBranchByName(ctx, mock.Anything).Return(testBranch("feature", "source"), nil).Once()
	tester.git.EXPECT().GetRepoBranchByName(ctx, mock.Anything).Return(testBranch("main", "target"), nil).Once()
	tester.git.EXPECT().FindMergeBase(ctx, mock.Anything).Return("base", nil).Once()
	tester.git.EXPECT().GetFilePatches(ctx, mock.Anything).Return(map[string]gitserver.FilePatch{
		"docs/readme.md": {Text: patch},
	}, nil).Once()
}

func TestPullRequestComponent_CreateReview(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	user := testPullRequestUser()
	pr := &database.PullRequest{
		ID: 31, RepositoryID: repo.ID, Number: 1, UserID: user.ID, Status: database.PullRequestStatusOpen,
		SourceBranch: "feature", TargetBranch: "main",
	}
	target := reviewTestTarget(user)
	tester.stores.RepoMock().EXPECT().FindByPath(ctx, target.RepoType, target.Namespace, target.Name).Return(repo, nil).Once()
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, user.Username, repo, rebac.RepositoryCanRead).Return(true, nil).Once()
	expectReviewDiff(t, tester, repo, pr, "@@ -1,2 +1,3 @@\n line one\n+line two\n line three\n")
	tester.stores.UserMock().EXPECT().FindByUsername(ctx, user.Username).Return(user, nil).Once()
	now := time.Now()
	tester.stores.PullRequestMock().EXPECT().CreateReview(ctx, mock.Anything, mock.MatchedBy(func(comments []database.PullRequestReviewComment) bool {
		return len(comments) == 1 && comments[0].FilePath == "docs/readme.md" &&
			comments[0].Side == types.PullRequestCommentSideNew && comments[0].Line == 2
	})).Return(&database.PullRequestReview{
		ID: 9, PullRequestID: pr.ID, UserID: user.ID, Kind: types.PullRequestReviewKindComment, Body: "summary", CreatedAt: now,
	}, []database.PullRequestReviewComment{{
		ID: 41, ReviewID: 9, PullRequestID: pr.ID, FilePath: "docs/readme.md",
		Side: types.PullRequestCommentSideNew, Line: 2, Body: "please clarify", UserID: user.ID, CreatedAt: now,
	}}, nil).Once()

	review, err := tester.CreatePullRequestReview(ctx, types.CreatePullRequestReviewReq{
		GetPullRequestReq: target, Version: types.PullRequestVersion{HeadSHA: "source", BaseSHA: "base"},
		Body: " summary ",
		Comments: []types.CreatePullRequestReviewCommentReq{{
			FilePath: " docs/readme.md ", Side: types.PullRequestCommentSideNew, Line: 2, Body: " please clarify ",
		}},
	})
	require.NoError(t, err)
	require.Equal(t, int64(9), review.ID)
	require.Equal(t, "summary", review.Body)
	require.Len(t, review.Comments, 1)
	require.Equal(t, int64(41), review.Comments[0].ID)
	require.Equal(t, "please clarify", review.Comments[0].Body)
	require.Equal(t, "line two", review.Comments[0].CodeSnippet)
	require.Len(t, review.Comments[0].CodeSnippetLines, 3)
	require.Equal(t, "line two", review.Comments[0].CodeSnippetLines[1].Content)
	require.True(t, review.Comments[0].CodeSnippetLines[1].Anchor)
	require.Equal(t, user.Username, review.Comments[0].Author.Username)
}

func TestPullRequestComponent_CreateReviewRejectsStaleAnchor(t *testing.T) {
	for _, tc := range []struct {
		name, patch, base, head string
		want                    error
	}{
		{"line removed", "@@ -1 +1 @@\n-old\n+new", "base", "source", ErrPullRequestReviewAnchorStale},
		{"patch unavailable", "", "base", "source", ErrPullRequestReviewAnchorStale},
		{"new source at same position", "@@ -1 +1 @@\n-old\n+new", "base", "previous", ErrPullRequestVersionChanged},
		{"new merge base", "@@ -1 +1 @@\n-old\n+new", "previous", "source", ErrPullRequestVersionChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tester := newPullRequestTester(t)
			repo := testPullRequestRepo()
			user := testPullRequestUser()
			pr := &database.PullRequest{
				ID: 31, RepositoryID: repo.ID, Number: 1, UserID: user.ID, Status: database.PullRequestStatusOpen,
				SourceBranch: "feature", TargetBranch: "main",
			}
			target := reviewTestTarget(user)
			tester.stores.RepoMock().EXPECT().FindByPath(ctx, target.RepoType, target.Namespace, target.Name).Return(repo, nil).Once()
			tester.repo.EXPECT().CheckUserRepoPermission(ctx, user.Username, repo, rebac.RepositoryCanRead).Return(true, nil).Once()
			expectReviewDiff(t, tester, repo, pr, tc.patch)

			_, err := tester.CreatePullRequestReview(ctx, types.CreatePullRequestReviewReq{
				GetPullRequestReq: target, Version: types.PullRequestVersion{HeadSHA: tc.head, BaseSHA: tc.base},
				Comments: []types.CreatePullRequestReviewCommentReq{{
					FilePath: "docs/readme.md", Side: types.PullRequestCommentSideNew, Line: 99, Body: "gone",
				}},
			})
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestPullRequestComponent_CreateReviewRequiresCommentBody(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)

	_, err := tester.CreatePullRequestReview(ctx, types.CreatePullRequestReviewReq{
		GetPullRequestReq: reviewTestTarget(testPullRequestUser()),
		Comments: []types.CreatePullRequestReviewCommentReq{{
			FilePath: "docs/readme.md", Side: types.PullRequestCommentSideNew, Line: 1, Body: "  ",
		}},
	})
	require.Error(t, err)
}

func TestPullRequestComponent_ListReviewCommentsMarksOutdated(t *testing.T) {
	ctx := context.Background()
	tester := newPullRequestTester(t)
	repo := testPullRequestRepo()
	user := testPullRequestUser()
	pr := &database.PullRequest{
		ID: 31, RepositoryID: repo.ID, Number: 1, UserID: user.ID, Status: database.PullRequestStatusOpen,
		SourceBranch: "feature", TargetBranch: "main",
	}
	target := reviewTestTarget(user)
	tester.stores.RepoMock().EXPECT().FindByPath(ctx, target.RepoType, target.Namespace, target.Name).Return(repo, nil).Once()
	tester.repo.EXPECT().CheckUserRepoPermission(ctx, user.Username, repo, rebac.RepositoryCanRead).Return(true, nil).Once()
	tester.stores.PullRequestMock().EXPECT().FindByRepoIDAndNumber(ctx, repo.ID, pr.Number).Return(pr, nil).Once()
	tester.stores.PullRequestMock().EXPECT().ListReviewComments(ctx, pr.ID, 20, 1).Return([]database.PullRequestReviewComment{
		{ID: 1, HeadSHA: "source", BaseSHA: "base", PullRequestID: pr.ID, FilePath: "docs/readme.md", Side: types.PullRequestCommentSideNew, Line: 2, Body: "current", UserID: user.ID},
		{ID: 2, PullRequestID: pr.ID, FilePath: "docs/readme.md", Side: types.PullRequestCommentSideNew, Line: 99, Body: "old", UserID: user.ID},
	}, 2, nil).Once()
	tester.stores.UserMock().EXPECT().FindByIDs(ctx, []int64{user.ID}).Return([]database.User{user}, nil).Once()
	tester.git.EXPECT().GetRepoBranchByName(ctx, mock.Anything).Return(testBranch("feature", "source"), nil).Once()
	tester.git.EXPECT().GetRepoBranchByName(ctx, mock.Anything).Return(testBranch("main", "target"), nil).Once()
	tester.git.EXPECT().FindMergeBase(ctx, mock.Anything).Return("base", nil).Once()
	tester.git.EXPECT().GetFilePatches(ctx, mock.Anything).Return(map[string]gitserver.FilePatch{
		"docs/readme.md": {Text: "@@ -1,2 +1,3 @@\n line one\n+line two\n line three\n"},
	}, nil).Once()

	comments, total, err := tester.ListPullRequestReviewComments(ctx, types.ListPullRequestReviewCommentsReq{
		GetPullRequestReq: target,
	})
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, comments, 2)
	require.False(t, comments[0].Outdated)
	require.Equal(t, "line two", comments[0].CodeSnippet)
	require.Len(t, comments[0].CodeSnippetLines, 3)
	require.True(t, comments[0].CodeSnippetLines[1].Anchor)
	require.True(t, comments[1].Outdated)
	require.Empty(t, comments[1].CodeSnippet)
	require.Empty(t, comments[1].CodeSnippetLines)
	require.Equal(t, user.Username, comments[0].Author.Username)
}
