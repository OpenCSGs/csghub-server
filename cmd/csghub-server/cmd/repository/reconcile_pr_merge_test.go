package repository

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	dbmock "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database"
)

func TestReconcilePRMerge(t *testing.T) {
	ctx := context.Background()
	pr := &database.PullRequest{ID: 12, Status: database.PullRequestStatusOpen, SourceBranch: "feature", TargetBranch: "main",
		MergeAttempt: &database.PullRequestMergeAttempt{ID: "a", CommitSHA: "tip", BaseSHA: "base", UserID: 2, Strategy: "fast_forward", DeleteSourceBranch: true, StartedAt: time.Now().Add(-time.Hour)}}
	t.Run("inspect", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, printMergeAttempt(&buf, pr))
		require.Contains(t, buf.String(), `"id":"a"`)
		require.Contains(t, buf.String(), `"target_branch":"main"`)
	})
	t.Run("confirm retains source even when finish must be retried", func(t *testing.T) {
		store := dbmock.NewMockPullRequestStore(t)
		var acknowledged *database.PullRequestMergeAttempt
		store.EXPECT().SetMergeAttempt(ctx, pr.ID, "a", mock.Anything).Run(func(_ context.Context, _ int64, _ string, a *database.PullRequestMergeAttempt) { acknowledged = a }).Return(true, nil).Once()
		dbErr := errors.New("unavailable")
		store.EXPECT().UpdateMerged(ctx, mock.MatchedBy(func(update database.PullRequestMergeUpdate) bool {
			return acknowledged != nil && acknowledged.AppliedAt != nil && !acknowledged.DeleteSourceBranch && update == acknowledged.MergedUpdate(pr.ID) && update.CommitSHA == "tip" && update.UserID == 2
		})).Return(dbErr).Once()
		require.ErrorIs(t, reconcileAttempt(ctx, store, pr, "confirm", "a"), dbErr)
	})
	t.Run("release", func(t *testing.T) {
		store := dbmock.NewMockPullRequestStore(t)
		store.EXPECT().SetMergeAttempt(ctx, pr.ID, "a", (*database.PullRequestMergeAttempt)(nil)).Return(true, nil).Once()
		require.NoError(t, reconcileAttempt(ctx, store, pr, "release", "a"))
	})
	t.Run("changed during confirmation", func(t *testing.T) {
		store := dbmock.NewMockPullRequestStore(t)
		store.EXPECT().SetMergeAttempt(ctx, pr.ID, "a", mock.Anything).Return(false, nil).Once()
		require.ErrorContains(t, reconcileAttempt(ctx, store, pr, "confirm", "a"), "changed")
	})
	t.Run("reject stale or active attempts", func(t *testing.T) {
		store := dbmock.NewMockPullRequestStore(t)
		require.ErrorContains(t, reconcileAttempt(ctx, store, pr, "release", "old"), "changed")
		active := *pr.MergeAttempt
		active.StartedAt = time.Now()
		current := *pr
		current.MergeAttempt = &active
		require.ErrorContains(t, reconcileAttempt(ctx, store, &current, "confirm", "a"), "active")
	})
}
