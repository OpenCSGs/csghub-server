package database

import (
	"context"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// PullRequestReview is one batch of line comments submitted together.
type PullRequestReview struct {
	BaseSHA       string                      `bun:",nullzero"`
	ID            int64                       `bun:",pk,autoincrement"`
	PullRequestID int64                       `bun:",notnull"`
	UserID        int64                       `bun:",notnull"`
	Kind          types.PullRequestReviewKind `bun:",notnull"`
	Body          string                      `bun:",notnull"`
	HeadSHA       string                      `bun:",nullzero"`
	CreatedAt     time.Time                   `bun:",notnull"`
}

// PullRequestReviewComment is a comment anchored to one side of a changed file.
type PullRequestReviewComment struct {
	BaseSHA       string                       `bun:",scanonly"`
	HeadSHA       string                       `bun:",scanonly"`
	ID            int64                        `bun:",pk,autoincrement"`
	ReviewID      int64                        `bun:",notnull"`
	PullRequestID int64                        `bun:",notnull"`
	FilePath      string                       `bun:",notnull"`
	Side          types.PullRequestCommentSide `bun:",notnull"`
	Line          int                          `bun:",notnull"`
	Body          string                       `bun:",notnull"`
	CodeSnippet   string                       `bun:",notnull"`
	UserID        int64                        `bun:",notnull"`
	CreatedAt     time.Time                    `bun:",notnull"`
}

func (s *pullRequestStoreImpl) CreateReview(ctx context.Context, review PullRequestReview, comments []PullRequestReviewComment) (*PullRequestReview, []PullRequestReviewComment, error) {
	now := time.Now()
	review.CreatedAt = now
	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().Model(&review).Exec(ctx); err != nil {
			return err
		}
		for i := range comments {
			comments[i].ReviewID = review.ID
			comments[i].PullRequestID = review.PullRequestID
			comments[i].UserID = review.UserID
			comments[i].CreatedAt = now
			if _, err := tx.NewInsert().Model(&comments[i]).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, errorx.HandleDBError(err, nil)
	}
	return &review, comments, nil
}

func (s *pullRequestStoreImpl) ListReviewComments(ctx context.Context, pullRequestID int64, per, page int) ([]PullRequestReviewComment, int, error) {
	var comments []PullRequestReviewComment
	total, err := s.db.Core.NewSelect().Model(&comments).
		ColumnExpr("pull_request_review_comment.*, review.base_sha, review.head_sha").
		Join("JOIN pull_request_reviews AS review ON review.id = pull_request_review_comment.review_id").
		Where("pull_request_review_comment.pull_request_id = ?", pullRequestID).
		OrderExpr("pull_request_review_comment.id ASC").Limit(per).Offset((page - 1) * per).ScanAndCount(ctx)
	return comments, total, errorx.HandleDBError(err, nil)
}
