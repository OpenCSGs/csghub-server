package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/types"
)

type AccountActivity struct {
	ID                     int64                `bun:",pk,autoincrement" json:"id"`
	ActID                  int64                `bun:",notnull,unique" json:"act_id"`
	ActCode                string               `bun:",notnull,unique" json:"act_code"`
	ActName                string               `bun:",notnull" json:"act_name"`
	Status                 types.ActivityStatus `bun:",notnull,default:'active'" json:"status"` // active, expired
	BeginAt                time.Time            `bun:",nullzero" json:"begin_at"`
	EndAt                  time.Time            `bun:",nullzero" json:"end_at"`
	Description            string               `bun:",nullzero" json:"description"`
	VoucherValue           int64                `bun:",notnull,default:0" json:"voucher_value"`              // total voucher value in cents
	ValidDuration          int64                `bun:",nullzero" json:"valid_duration"`                      // valid duration in seconds
	VoucherTokenValue      int64                `bun:",notnull,default:0" json:"voucher_token_value"`        // voucher token value in cents
	VoucherComputeValue    int64                `bun:",notnull,default:0" json:"voucher_compute_value"`      // voucher compute value in cents
	ValidDurationMonth     int64                `bun:",notnull,default:0" json:"valid_duration_month"`       // valid duration in months
	CsgliteMonth           int64                `bun:",notnull,default:0" json:"csglite_month"`              // csglite month
	MaxRewardsCountPerUser int64                `bun:",notnull,default:0" json:"max_rewards_count_per_user"` // max rewards count per user
	RewardReleaseDay       int64                `bun:",notnull,default:0" json:"reward_release_day"`         // reward release day
}

// ErrActivityNotGrantable reports that the activity cannot grant a present at
// the requested moment: it does not exist, is not active, or now is outside
// its configured [begin_at, end_at] window.
var ErrActivityNotGrantable = errors.New("activity is not grantable")

// findActivity loads the activity by its business id. It returns nil when no
// row exists, so callers can distinguish a missing configuration from a query
// failure without matching error texts.
func findActivity(ctx context.Context, db bun.IDB, activityID int64) (*AccountActivity, error) {
	var activity AccountActivity
	err := db.NewSelect().Model(&activity).Where("act_id = ?", activityID).Scan(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("find activity %d, error:%w", activityID, err)
	}
	return &activity, nil
}

// IsActivityGrantable reports why an activity must not create a new reward at
// now. It returns nil when the activity is active and now is inside its
// configured window; a zero begin_at or end_at is an open bound. A missing
// activity (nil) is not grantable because its gift cannot be derived.
//
// Only callers that decide whether a new reward may be created use this. A
// reward obligation created earlier must still be paid after the activity
// closes, so the payout path deliberately skips this check.
func IsActivityGrantable(activity *AccountActivity, now time.Time) error {
	if activity == nil {
		return fmt.Errorf("%w: activity not found", ErrActivityNotGrantable)
	}
	if activity.Status != types.ActivityStatusActive {
		return fmt.Errorf("%w: activity %d is %s", ErrActivityNotGrantable, activity.ActID, activity.Status)
	}

	if !activity.BeginAt.IsZero() && now.Before(activity.BeginAt) {
		return fmt.Errorf("%w: activity %d begins at %s",
			ErrActivityNotGrantable, activity.ActID, activity.BeginAt.Format(time.RFC3339))
	}

	if !activity.EndAt.IsZero() && activity.EndAt.Before(now) {
		return fmt.Errorf("%w: activity %d ended at %s",
			ErrActivityNotGrantable, activity.ActID, activity.EndAt.Format(time.RFC3339))
	}
	return nil
}

// findGrantableActivity loads the activity by its business id and verifies it
// may grant a present at now.
func findGrantableActivity(ctx context.Context, db bun.IDB, activityID int64, now time.Time) (*AccountActivity, error) {
	activity, err := findActivity(ctx, db, activityID)
	if err != nil {
		return nil, err
	}
	if activity == nil {
		return nil, fmt.Errorf("%w: activity %d not found", ErrActivityNotGrantable, activityID)
	}
	if err := IsActivityGrantable(activity, now); err != nil {
		return nil, err
	}
	return activity, nil
}

// AccountActivityStore reads activity configurations. The invitation reward
// policy (amount, valid period, release day, per-user limit) lives in
// account_activities, so both the user and the accounting services read it
// through this store.
type AccountActivityStore interface {
	GetByActID(ctx context.Context, actID int64) (*AccountActivity, error)
}

type accountActivityStoreImpl struct {
	db *DB
}

func NewAccountActivityStore() AccountActivityStore {
	return &accountActivityStoreImpl{db: defaultDB}
}

func NewAccountActivityStoreWithDB(db *DB) AccountActivityStore {
	return &accountActivityStoreImpl{db: db}
}

// GetByActID returns the configured activity, or nil when no row exists for
// the business activity id. The caller decides whether a missing configuration
// is an error or a fallback to its built-in default.
func (s *accountActivityStoreImpl) GetByActID(ctx context.Context, actID int64) (*AccountActivity, error) {
	return findActivity(ctx, s.db.Core, actID)
}
