package database

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
)

const (
	PullRequestStatusOpen   = "open"
	PullRequestStatusMerged = "merged"
)

// PullRequest is a proposed change from one branch into another.
type PullRequest struct {
	ID             int64                    `bun:",pk,autoincrement" json:"id"`
	RepositoryID   int64                    `bun:",notnull" json:"repository_id"`
	Number         int64                    `bun:",notnull" json:"number"`
	UserID         int64                    `bun:",notnull" json:"user_id"`
	Title          string                   `bun:",notnull" json:"title"`
	Description    string                   `bun:",nullzero" json:"description"`
	SourceBranch   string                   `bun:",notnull" json:"source_branch"`
	TargetBranch   string                   `bun:",notnull" json:"target_branch"`
	Status         string                   `bun:",notnull,default:'open'" json:"status"`
	MergeCommitSHA string                   `bun:",nullzero" json:"merge_commit_sha"`
	MergeBaseSHA   string                   `bun:",nullzero" json:"merge_base_sha"`
	MergedByUserID int64                    `bun:",nullzero" json:"merged_by_user_id"`
	MergedAt       time.Time                `bun:",nullzero" json:"merged_at"`
	MergeStrategy  string                   `bun:",nullzero" json:"merge_strategy"`
	MergeAttempt   *PullRequestMergeAttempt `bun:"type:jsonb" json:"-"`
	times
}

type PullRequestStore interface {
	Create(ctx context.Context, pr PullRequest) (*PullRequest, error)
	FindByRepoIDAndNumber(ctx context.Context, repoID, number int64) (*PullRequest, error)
	ListByRepoID(ctx context.Context, repoID int64, status string, per, page int) ([]PullRequest, int, error)
	UpdateMerged(ctx context.Context, update PullRequestMergeUpdate) error
	SetMergeAttempt(ctx context.Context, id int64, previousID string, attempt *PullRequestMergeAttempt) (bool, error)
	FindOpenByRepoIDAndSourceBranch(ctx context.Context, repoID int64, sourceBranch string) (*PullRequest, error)
	ListActivities(ctx context.Context, pullRequestID int64, per, page int) ([]PullRequestActivity, int, error)
	CreateActivity(ctx context.Context, activity PullRequestActivity) (*PullRequestActivity, error)
	CreateReview(ctx context.Context, review PullRequestReview, comments []PullRequestReviewComment) (*PullRequestReview, []PullRequestReviewComment, error)
	ListReviewComments(ctx context.Context, pullRequestID int64, per, page int) ([]PullRequestReviewComment, int, error)
}

type PullRequestMergeUpdate struct {
	ID        int64
	AttemptID string
	CommitSHA string
	BaseSHA   string
	UserID    int64
	MergedAt  time.Time
	Strategy  string
}

type PullRequestMergeAttempt struct {
	AppliedAt          *time.Time `json:"applied_at,omitempty"`
	ID                 string     `json:"id"`
	CommitSHA          string     `json:"commit_sha"`
	BaseSHA            string     `json:"base_sha"`
	SourceSHA          string     `json:"source_sha"`
	UserID             int64      `json:"user_id"`
	StartedAt          time.Time  `json:"started_at"`
	Strategy           string     `json:"strategy"`
	DeleteSourceBranch bool       `json:"delete_source_branch"`
}

// LeaseExpired reports when an operator may reconcile an unacknowledged Git write.
func (a PullRequestMergeAttempt) LeaseExpired(now time.Time) bool {
	return !now.Before(a.StartedAt.Add(2 * time.Minute))
}

// MergedUpdate builds the guarded status update for an acknowledged attempt.
func (a PullRequestMergeAttempt) MergedUpdate(prID int64) PullRequestMergeUpdate {
	return PullRequestMergeUpdate{ID: prID, AttemptID: a.ID, CommitSHA: a.CommitSHA, BaseSHA: a.BaseSHA, UserID: a.UserID, MergedAt: *a.AppliedAt, Strategy: a.Strategy}
}

type pullRequestStoreImpl struct {
	db *DB
}

func NewPullRequestStore() PullRequestStore {
	return &pullRequestStoreImpl{db: defaultDB}
}

func NewPullRequestStoreWithDB(db *DB) PullRequestStore {
	return &pullRequestStoreImpl{db: db}
}

func (s *pullRequestStoreImpl) Create(ctx context.Context, pr PullRequest) (*PullRequest, error) {
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		lastErr = s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			var next int64
			err := tx.NewSelect().
				ColumnExpr("COALESCE(MAX(number), 0) + 1").
				Model((*PullRequest)(nil)).
				Where("repository_id = ?", pr.RepositoryID).
				Scan(ctx, &next)
			if err != nil {
				return err
			}
			now := time.Now()
			pr.Number = next
			pr.Status = PullRequestStatusOpen
			pr.CreatedAt = now
			pr.UpdatedAt = now
			_, err = tx.NewInsert().Model(&pr).Exec(ctx)
			return err
		})
		if lastErr == nil {
			return &pr, nil
		}
		if !isPullRequestDuplicate(lastErr) {
			return nil, errorx.HandleDBError(lastErr, nil)
		}
	}
	if isPullRequestDuplicate(lastErr) {
		return nil, errorx.ErrAlreadyExists
	}
	return nil, errorx.HandleDBError(lastErr, nil)
}

func (s *pullRequestStoreImpl) FindByRepoIDAndNumber(ctx context.Context, repoID, number int64) (*PullRequest, error) {
	var pr PullRequest
	err := s.db.Core.NewSelect().Model(&pr).
		Where("repository_id = ? AND number = ?", repoID, number).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &pr, nil
}

func (s *pullRequestStoreImpl) ListByRepoID(ctx context.Context, repoID int64, status string, per, page int) ([]PullRequest, int, error) {
	countQuery := s.db.Core.NewSelect().Model((*PullRequest)(nil)).Where("repository_id = ?", repoID)
	if status != "" {
		countQuery = countQuery.Where("status = ?", status)
	}
	total, err := countQuery.Count(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("count pull requests: %w", err)
	}

	var prs []PullRequest
	query := s.db.Core.NewSelect().Model(&prs).Where("repository_id = ?", repoID)
	if status != "" {
		query = query.Where("status = ?", status)
	}
	err = query.Order("number DESC").Limit(per).Offset((page - 1) * per).Scan(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("list pull requests: %w", err)
	}
	return prs, total, nil
}

func (s *pullRequestStoreImpl) UpdateMerged(ctx context.Context, update PullRequestMergeUpdate) error {
	result, err := s.db.Core.NewUpdate().
		Model((*PullRequest)(nil)).
		Set("status = ?", PullRequestStatusMerged).
		Set("merge_commit_sha = ?", update.CommitSHA).
		Set("merge_base_sha = ?", update.BaseSHA).
		Set("merged_by_user_id = ?", update.UserID).
		Set("merged_at = ?", update.MergedAt).
		Set("merge_strategy = ?", update.Strategy).
		Set("merge_attempt = NULL").
		Set("updated_at = ?", time.Now()).
		Where("id = ? AND status = ?", update.ID, PullRequestStatusOpen).
		Where("merge_attempt->>'id' = ?", update.AttemptID).
		Where("merge_attempt->>'applied_at' IS NOT NULL").
		Exec(ctx)
	if err == nil {
		var n int64
		n, err = result.RowsAffected()
		if err == nil && n == 0 {
			return errorx.ErrAlreadyExists
		}
	}
	return errorx.HandleDBError(err, nil)
}

func (s *pullRequestStoreImpl) SetMergeAttempt(ctx context.Context, id int64, previousID string, attempt *PullRequestMergeAttempt) (bool, error) {
	query := s.db.Core.NewUpdate().Model((*PullRequest)(nil)).
		Where("id = ? AND status = ?", id, PullRequestStatusOpen)
	if previousID == "" {
		query.Where("merge_attempt IS NULL")
	} else {
		query.Where("merge_attempt->>'id' = ?", previousID).Where("merge_attempt->>'applied_at' IS NULL")
	}
	if attempt == nil {
		query.Set("merge_attempt = NULL")
	} else {
		data, err := json.Marshal(attempt)
		if err != nil {
			return false, err
		}
		query.Set("merge_attempt = ?", string(data))
	}
	result, err := query.Exec(ctx)
	if err != nil {
		return false, errorx.HandleDBError(err, nil)
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *pullRequestStoreImpl) FindOpenByRepoIDAndSourceBranch(ctx context.Context, repoID int64, sourceBranch string) (*PullRequest, error) {
	var pr PullRequest
	err := s.db.Core.NewSelect().Model(&pr).
		Where("repository_id = ? AND source_branch = ? AND status = ?", repoID, sourceBranch, PullRequestStatusOpen).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &pr, nil
}

func isPullRequestDuplicate(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errorx.ErrDatabaseDuplicateKey) {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique constraint") || strings.Contains(message, "duplicate key")
}
