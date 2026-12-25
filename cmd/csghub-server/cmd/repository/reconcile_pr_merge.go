package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/spf13/cobra"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
)

var reconcilePRMergeCmd = &cobra.Command{
	Use:   "reconcile-pr-merge REPOSITORY_ID PR_NUMBER [confirm|release ATTEMPT_ID]",
	Short: "Inspect or reconcile a pull request with an unknown Git merge outcome",
	Long: `Inspect the stored merge attempt before making a decision. Correlate Gitaly and API logs with this attempt's repository, time, actor, target, and expected update. A matching commit or ancestry alone cannot establish which operation updated the branch.
Use confirm only with independent evidence that this attempt applied. Use release only after verifying this operation has stopped and did not apply. With inconclusive evidence leave the record pending. Reconciliation never deletes the source branch.`,
	Args: func(_ *cobra.Command, args []string) error {
		if len(args) != 2 && len(args) != 4 {
			return errors.New("expected REPOSITORY_ID PR_NUMBER [confirm|release ATTEMPT_ID]")
		}
		return nil
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		repoID, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil || repoID <= 0 {
			return errors.New("expected positive repository ID")
		}
		number, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || number <= 0 {
			return errors.New("expected positive pull request number")
		}
		cfg, err := config.LoadConfig()
		if err != nil {
			return err
		}
		if err := database.InitDB(database.DBConfig{Dialect: database.DatabaseDialect(cfg.Database.Driver), DSN: cfg.Database.DSN}); err != nil {
			return err
		}
		store := database.NewPullRequestStore()
		pr, err := store.FindByRepoIDAndNumber(cmd.Context(), repoID, number)
		if err != nil {
			return err
		}
		if pr.MergeAttempt == nil {
			return fmt.Errorf("PR is %s and has no pending attempt", pr.Status)
		}
		if len(args) == 2 {
			return printMergeAttempt(cmd.OutOrStdout(), pr)
		}
		return reconcileAttempt(cmd.Context(), store, pr, args[2], args[3])
	},
}

func printMergeAttempt(w io.Writer, pr *database.PullRequest) error {
	return json.NewEncoder(w).Encode(struct {
		Source string `json:"source_branch"`
		Target string `json:"target_branch"`
		*database.PullRequestMergeAttempt
	}{pr.SourceBranch, pr.TargetBranch, pr.MergeAttempt})
}

func reconcileAttempt(ctx context.Context, store database.PullRequestStore, pr *database.PullRequest, decision, id string) error {
	attempt := *pr.MergeAttempt
	if id == "" || id != attempt.ID || pr.Status != database.PullRequestStatusOpen {
		return errors.New("pull request or attempt changed; inspect it again")
	}
	if attempt.AppliedAt != nil {
		return errors.New("attempt already acknowledged; retry the normal merge to finish")
	}
	now := time.Now()
	if !attempt.LeaseExpired(now) {
		return errors.New("merge attempt is still active")
	}
	var next *database.PullRequestMergeAttempt
	switch decision {
	case "confirm":
		attempt.AppliedAt = &now
		attempt.DeleteSourceBranch = false
		next = &attempt
	case "release":
		// Leave the PR open so a subsequent merge will recheck the reviewed version.
	default:
		return errors.New("decision must be confirm or release")
	}
	saved, err := store.SetMergeAttempt(ctx, pr.ID, id, next)
	if err != nil {
		return err
	}
	if !saved {
		return errors.New("attempt changed; inspect it again")
	}
	if next == nil {
		return nil
	}
	return store.UpdateMerged(ctx, attempt.MergedUpdate(pr.ID))
}
