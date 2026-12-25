package database

import (
	"context"
	"time"

	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type PullRequestActivity struct {
	BaseSHA       string                        `bun:",nullzero"`
	HeadSHA       string                        `bun:",nullzero"`
	ID            int64                         `bun:",pk,autoincrement"`
	PullRequestID int64                         `bun:",notnull"`
	UserID        int64                         `bun:",notnull"`
	Kind          types.PullRequestActivityKind `bun:",notnull"`
	Body          string                        `bun:",notnull"`
	CreatedAt     time.Time                     `bun:",notnull"`
}

func (s *pullRequestStoreImpl) ListActivities(ctx context.Context, pullRequestID int64, per, page int) ([]PullRequestActivity, int, error) {
	var activities []PullRequestActivity
	total, err := s.db.Core.NewSelect().Model(&activities).
		Where("pull_request_id = ?", pullRequestID).
		Order("id DESC").Limit(per).Offset((page - 1) * per).ScanAndCount(ctx)
	return activities, total, errorx.HandleDBError(err, nil)
}

func (s *pullRequestStoreImpl) CreateActivity(ctx context.Context, activity PullRequestActivity) (*PullRequestActivity, error) {
	activity.CreatedAt = time.Now()
	_, err := s.db.Core.NewInsert().Model(&activity).Exec(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return &activity, nil
}
