package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func newPullRequestTestDB(t *testing.T) *database.DB {
	t.Helper()
	ctx := context.Background()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := database.NewDB(ctx, database.DBConfig{Dialect: database.DialectSQLite, DSN: dsn, DisableAuditHook: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	for _, statement := range []string{
		`CREATE TABLE pull_requests (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			repository_id INTEGER NOT NULL,
			number INTEGER NOT NULL,
			user_id INTEGER NOT NULL,
			title TEXT NOT NULL,
			description TEXT NULL,
			source_branch TEXT NOT NULL,
			target_branch TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'open',
			merge_commit_sha TEXT NULL,
			merge_base_sha TEXT NULL,
			merged_by_user_id INTEGER NULL,
			merged_at TIMESTAMP NULL,
			merge_strategy TEXT NULL,
			merge_attempt TEXT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE (repository_id, number)
		)`,
		`CREATE UNIQUE INDEX idx_pull_request_open_source ON pull_requests (repository_id, source_branch) WHERE status = 'open'`,
		`CREATE INDEX idx_pull_request_repo_status ON pull_requests (repository_id, status, created_at)`,
		`CREATE TABLE pull_request_activities (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			pull_request_id INTEGER NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
			user_id INTEGER NOT NULL, kind TEXT NOT NULL, body TEXT NOT NULL, base_sha TEXT, head_sha TEXT,
			created_at TIMESTAMP NOT NULL
		)`,
		`CREATE TABLE pull_request_reviews (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			pull_request_id INTEGER NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
			user_id INTEGER NOT NULL, kind TEXT NOT NULL, body TEXT NOT NULL DEFAULT '',
			base_sha TEXT NULL, head_sha TEXT NULL, created_at TIMESTAMP NOT NULL
		)`,
		`CREATE TABLE pull_request_review_comments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			review_id INTEGER NOT NULL REFERENCES pull_request_reviews(id) ON DELETE CASCADE,
			pull_request_id INTEGER NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
			file_path TEXT NOT NULL, side TEXT NOT NULL, line INTEGER NOT NULL,
			body TEXT NOT NULL, code_snippet TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL, created_at TIMESTAMP NOT NULL
		)`,
	} {
		_, err = db.BunDB.ExecContext(ctx, statement)
		require.NoError(t, err)
	}
	return db
}

func TestPullRequestStore_ActivitiesAreScopedAndPaginated(t *testing.T) {
	ctx := context.Background()
	store := database.NewPullRequestStoreWithDB(newPullRequestTestDB(t))
	first, err := store.Create(ctx, database.PullRequest{
		RepositoryID: 7, UserID: 1, Title: "first", SourceBranch: "a", TargetBranch: "main",
	})
	require.NoError(t, err)
	second, err := store.Create(ctx, database.PullRequest{
		RepositoryID: 7, UserID: 1, Title: "second", SourceBranch: "b", TargetBranch: "main",
	})
	require.NoError(t, err)
	for _, entry := range []database.PullRequestActivity{
		{PullRequestID: first.ID, UserID: 1, Kind: types.PullRequestComment, Body: "comment"},
		{PullRequestID: second.ID, UserID: 1, Kind: types.PullRequestComment, Body: "another PR"},
		{PullRequestID: first.ID, UserID: 2, Kind: types.PullRequestApprove},
	} {
		saved, err := store.CreateActivity(ctx, entry)
		require.NoError(t, err)
		require.Positive(t, saved.ID)
	}
	entries, total, err := store.ListActivities(ctx, first.ID, 1, 2)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, entries, 1)
	require.Equal(t, "comment", entries[0].Body)
}

func TestPullRequestStore_CreateNumbersAndOpenUniqueness(t *testing.T) {
	ctx := context.Background()
	store := database.NewPullRequestStoreWithDB(newPullRequestTestDB(t))

	first, err := store.Create(ctx, database.PullRequest{
		RepositoryID: 7, UserID: 1, Title: "first", SourceBranch: "feature/a", TargetBranch: "main",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), first.Number)

	second, err := store.Create(ctx, database.PullRequest{
		RepositoryID: 7, UserID: 1, Title: "second", SourceBranch: "feature/b", TargetBranch: "main",
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), second.Number)

	otherRepo, err := store.Create(ctx, database.PullRequest{
		RepositoryID: 8, UserID: 1, Title: "other", SourceBranch: "feature/a", TargetBranch: "main",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), otherRepo.Number)

	_, err = store.Create(ctx, database.PullRequest{
		RepositoryID: 7, UserID: 1, Title: "duplicate source", SourceBranch: "feature/a", TargetBranch: "dev",
	})
	require.Error(t, err)
}

func TestPullRequestStore_ListAndUpdateMerged(t *testing.T) {
	ctx := context.Background()
	store := database.NewPullRequestStoreWithDB(newPullRequestTestDB(t))

	created, err := store.Create(ctx, database.PullRequest{
		RepositoryID: 7, UserID: 1, Title: "first", SourceBranch: "feature/a", TargetBranch: "main",
	})
	require.NoError(t, err)
	_, err = store.Create(ctx, database.PullRequest{
		RepositoryID: 7, UserID: 1, Title: "second", SourceBranch: "feature/b", TargetBranch: "main",
	})
	require.NoError(t, err)

	list, total, err := store.ListByRepoID(ctx, 7, "", 10, 1)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, list, 2)
	require.Equal(t, int64(2), list[0].Number)

	mergedAt := time.Now().UTC().Truncate(time.Second)
	attempt := &database.PullRequestMergeAttempt{ID: "first", CommitSHA: "sha", BaseSHA: "base", StartedAt: mergedAt}
	saved, err := store.SetMergeAttempt(ctx, created.ID, "", attempt)
	require.NoError(t, err)
	require.True(t, saved)
	saved, err = store.SetMergeAttempt(ctx, created.ID, "", &database.PullRequestMergeAttempt{ID: "other"})
	require.NoError(t, err)
	require.False(t, saved)
	pending, err := store.FindByRepoIDAndNumber(ctx, 7, created.Number)
	require.NoError(t, err)
	require.Equal(t, attempt, pending.MergeAttempt)
	require.Equal(t, database.PullRequestStatusOpen, pending.Status)
	require.Error(t, store.UpdateMerged(ctx, database.PullRequestMergeUpdate{
		ID: created.ID, AttemptID: "other", CommitSHA: "wrong",
	}))
	require.Error(t, store.UpdateMerged(ctx, database.PullRequestMergeUpdate{ID: created.ID, AttemptID: attempt.ID}))
	attempt.AppliedAt = &mergedAt
	saved, err = store.SetMergeAttempt(ctx, created.ID, attempt.ID, attempt)
	require.NoError(t, err)
	require.True(t, saved)
	saved, err = store.SetMergeAttempt(ctx, created.ID, attempt.ID, nil)
	require.NoError(t, err)
	require.False(t, saved)
	require.NoError(t, store.UpdateMerged(ctx, database.PullRequestMergeUpdate{
		ID: created.ID, AttemptID: attempt.ID, CommitSHA: "sha", BaseSHA: "base", UserID: 9, MergedAt: mergedAt, Strategy: "squash",
	}))

	got, err := store.FindByRepoIDAndNumber(ctx, 7, created.Number)
	require.NoError(t, err)
	require.Equal(t, database.PullRequestStatusMerged, got.Status)
	require.Equal(t, "sha", got.MergeCommitSHA)
	require.Equal(t, "base", got.MergeBaseSHA)
	require.Equal(t, int64(9), got.MergedByUserID)
	require.Equal(t, "squash", got.MergeStrategy)
	require.Nil(t, got.MergeAttempt)
	require.True(t, mergedAt.Equal(got.MergedAt))

	open, err := store.FindOpenByRepoIDAndSourceBranch(ctx, 7, "feature/a")
	require.Error(t, err)
	require.Nil(t, open)

	reopened, err := store.Create(ctx, database.PullRequest{
		RepositoryID: 7, UserID: 1, Title: "again", SourceBranch: "feature/a", TargetBranch: "main",
	})
	require.NoError(t, err)
	require.Equal(t, int64(3), reopened.Number)
}

func TestPullRequestStore_ReviewsAreScopedAndPaginated(t *testing.T) {
	ctx := context.Background()
	store := database.NewPullRequestStoreWithDB(newPullRequestTestDB(t))
	first, err := store.Create(ctx, database.PullRequest{
		RepositoryID: 7, UserID: 1, Title: "first", SourceBranch: "a", TargetBranch: "main",
	})
	require.NoError(t, err)
	second, err := store.Create(ctx, database.PullRequest{
		RepositoryID: 7, UserID: 1, Title: "second", SourceBranch: "b", TargetBranch: "main",
	})
	require.NoError(t, err)

	review, comments, err := store.CreateReview(ctx, database.PullRequestReview{
		PullRequestID: first.ID, UserID: 1, Kind: types.PullRequestReviewKindComment, Body: "summary", BaseSHA: "base", HeadSHA: "source",
	}, []database.PullRequestReviewComment{
		{PullRequestID: first.ID, FilePath: "a.go", Side: types.PullRequestCommentSideNew, Line: 2, Body: "one", CodeSnippet: "line one"},
		{PullRequestID: first.ID, FilePath: "a.go", Side: types.PullRequestCommentSideOld, Line: 3, Body: "two"},
	})
	require.NoError(t, err)
	require.Positive(t, review.ID)
	require.Len(t, comments, 2)
	require.Positive(t, comments[0].ID)
	require.Equal(t, review.ID, comments[0].ReviewID)
	require.Equal(t, int64(1), comments[0].UserID)

	_, _, err = store.CreateReview(ctx, database.PullRequestReview{
		PullRequestID: second.ID, UserID: 2, Kind: types.PullRequestReviewKindComment,
	}, []database.PullRequestReviewComment{
		{PullRequestID: second.ID, FilePath: "b.go", Side: types.PullRequestCommentSideNew, Line: 1, Body: "other"},
	})
	require.NoError(t, err)

	listed, total, err := store.ListReviewComments(ctx, first.ID, 1, 1)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, listed, 1)
	require.Equal(t, "one", listed[0].Body)
	require.Equal(t, "base", listed[0].BaseSHA)
	require.Equal(t, "source", listed[0].HeadSHA)
	require.Equal(t, "line one", listed[0].CodeSnippet)
	require.Equal(t, first.ID, listed[0].PullRequestID)
}
