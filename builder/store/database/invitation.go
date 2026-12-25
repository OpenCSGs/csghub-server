package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type InvitationStore interface {
	CreateInvitation(ctx context.Context, userUUID string, inviteCode string) error
	GetInvitationByUserUUID(ctx context.Context, userUUID string) (*Invitation, error)
	GetInvitationByInviteCode(ctx context.Context, inviteCode string) (*Invitation, error)
	GetInvitationActivityByID(ctx context.Context, activityID int64) (*InvitationActivity, error)
	ListInvitationActivities(ctx context.Context, req types.InvitationActivityFilter) ([]InvitationActivity, int, error)
	GetInvitationActivityByInviteeUUID(ctx context.Context, inviteeUUID string) (*InvitationActivity, error)
	CreateInvitationActivity(ctx context.Context, req types.CreateInvitationActivityReq) (types.CreateInvitationActivityResult, error)
	// EnsureInvitationActivity records an invitation at registration time,
	// before the invitee is reward-eligible. The row uses the 'invited' status,
	// which is excluded from reward-slot counting and the inviter reward sweep.
	// It is idempotent on the unique invitee_uuid and does not touch counters.
	EnsureInvitationActivity(ctx context.Context, req types.CreateInvitationActivityReq) error
	// ActivateInvitationActivity promotes a row previously recorded as 'invited'
	// into the reward flow. It applies the same slot/activity decisions as
	// CreateInvitationActivity and increments the inviter counters exactly once.
	ActivateInvitationActivity(ctx context.Context, req types.CreateInvitationActivityReq) (types.CreateInvitationActivityResult, error)
	UpdateInviteeStatus(ctx context.Context, inviteeUUID string, status types.InvitationActivityStatus) (bool, error)
	AwardCreditToInviter(ctx context.Context, activityID int64) error
	ExpireStaleInviterAward(ctx context.Context, activityID int64) error
}

type InvitationStoreImpl struct {
	db *DB
}

func NewInvitationStore() InvitationStore {
	return &InvitationStoreImpl{db: defaultDB}
}

func NewInvitationStoreWithDB(db *DB) InvitationStore {
	return &InvitationStoreImpl{db: db}
}

type Invitation struct {
	ID            int64   `bun:",pk,autoincrement" json:"id"`
	InviteCode    string  `bun:",notnull,unique" json:"invite_code"`
	UserUUID      string  `bun:",notnull,unique" json:"user_uuid"`
	Invites       int64   `bun:",default:0" json:"invites"`
	TotalCredit   float64 `bun:",default:0" json:"total_credit"`
	PendingCredit float64 `bun:",default:0" json:"pending_credit"`
	times
}

type InvitationActivity struct {
	ID                  int64                          `bun:",pk,autoincrement" json:"id"`
	InviteCode          string                         `bun:",notnull" json:"invite_code"`
	InviterUUID         string                         `bun:",notnull" json:"inviter_uuid"`
	InviterName         string                         `bun:",notnull" json:"inviter_name"`
	InviteeUUID         string                         `bun:",notnull,unique" json:"invitee_uuid"`
	InviteeName         string                         `bun:",notnull" json:"invitee_name"`
	RegisterAt          time.Time                      `bun:",notnull" json:"register_at"`
	InviterCreditAmount float64                        `bun:",notnull" json:"inviter_credit_amount"`
	InviteeCreditAmount float64                        `bun:",notnull" json:"invitee_credit_amount"`
	InviterStatus       types.InvitationActivityStatus `bun:",type:invitation_activity_status,default:'pending'" json:"inviter_status"`
	InviteeStatus       types.InvitationActivityStatus `bun:",type:invitation_activity_status,default:'pending'" json:"invitee_status"`
	AwardAt             time.Time                      `bun:"," json:"award_at"`
	times
}

func (s *InvitationStoreImpl) CreateInvitation(ctx context.Context, userUUID string, inviteCode string) error {
	res, err := s.db.Core.NewInsert().Model(&Invitation{
		UserUUID:   userUUID,
		InviteCode: inviteCode,
	}).Exec(ctx)
	return assertAffectedOneRow(res, err)
}

func (s *InvitationStoreImpl) GetInvitationByUserUUID(ctx context.Context, userUUID string) (*Invitation, error) {
	var invitation Invitation
	err := s.db.Core.NewSelect().Model(&invitation).Where("user_uuid = ?", userUUID).Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, errorx.HandleDBError(err, nil)
	}

	return &invitation, nil
}

func (s *InvitationStoreImpl) GetInvitationByInviteCode(ctx context.Context, inviteCode string) (*Invitation, error) {
	var invitation Invitation
	err := s.db.Core.NewSelect().Model(&invitation).Where("invite_code = ?", inviteCode).Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, errorx.HandleDBError(err, nil)
	}

	return &invitation, nil
}

func (s *InvitationStoreImpl) GetInvitationActivityByID(ctx context.Context, activityID int64) (*InvitationActivity, error) {
	var activity InvitationActivity
	err := s.db.Core.NewSelect().Model(&activity).Where("id = ?", activityID).Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, errorx.HandleDBError(err, nil)
	}
	return &activity, err
}

func (s *InvitationStoreImpl) ListInvitationActivities(ctx context.Context, req types.InvitationActivityFilter) ([]InvitationActivity, int, error) {
	var activities []InvitationActivity
	q := s.db.Core.NewSelect().Model(&activities)
	if req.OrderByID {
		q = q.Order("id DESC")
	} else {
		q = q.Order("created_at DESC")
	}

	q = s.applyInvitationActivitiesFilters(q, req)

	total, err := q.Count(ctx)
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}

	if err := q.Limit(req.Per).Offset((req.Page - 1) * req.Per).Scan(ctx); err != nil {
		return nil, 0, errorx.HandleDBError(err, nil)
	}
	return activities, total, nil
}

func (s *InvitationStoreImpl) applyInvitationActivitiesFilters(q *bun.SelectQuery, req types.InvitationActivityFilter) *bun.SelectQuery {
	if req.BeforeID > 0 {
		q = q.Where("id < ?", req.BeforeID)
	}
	if req.InviterUUID != "" {
		q = q.Where("inviter_uuid = ?", req.InviterUUID)
	}

	if req.InviterStatus != "" {
		q = q.Where("inviter_status = ?", req.InviterStatus)
	}

	if req.InviteeStatus != "" {
		q = q.Where("invitee_status = ?", req.InviteeStatus)
	}

	if req.StartDate != "" {
		q = q.Where("created_at >= ?", req.StartDate)
	}

	if req.EndDate != "" {
		q = q.Where("created_at <= ?", req.EndDate)
	}

	return q
}

func (s *InvitationStoreImpl) GetInvitationActivityByInviteeUUID(ctx context.Context, inviteeUUID string) (*InvitationActivity, error) {
	var activity InvitationActivity
	err := s.db.Core.NewSelect().Model(&activity).Where("invitee_uuid = ?", inviteeUUID).Limit(1).Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, errorx.HandleDBError(err, nil)
	}
	return &activity, nil
}

func (s *InvitationStoreImpl) CreateInvitationActivity(ctx context.Context, req types.CreateInvitationActivityReq) (types.CreateInvitationActivityResult, error) {
	var result types.CreateInvitationActivityResult
	err := s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		var inv Invitation
		if err := tx.Core.NewSelect().Model(&inv).
			Where("user_uuid = ?", req.InviterUUID).
			For("UPDATE NOWAIT").
			Scan(ctx); err != nil {
			return err
		}

		inviterStatus := types.InvitationActivityStatusPending
		pendingCredit := req.InviterCreditAmount
		// The invitee reward is confirmed by the caller after accounting grants
		// it; until then the row stays pending so a retry can resume it.
		inviteeStatus := types.InvitationActivityStatusPending

		// A closed inviter activity creates no reward obligation, so the reward
		// limit it protects does not apply and the invitation is still recorded.
		// The limit only caps the inviter reward: the invitation and the
		// invitee reward are still recorded when the inviter already holds the
		// maximum number of rewards.
		skipInviterReward := req.SkipInviterReward
		if skipInviterReward {
			inviterStatus = types.InvitationActivityStatusNoActivity
			pendingCredit = 0
		} else {
			allowed, err := inviterRewardSlotAvailable(ctx, tx.Core, req.InviterUUID)
			if err != nil {
				return err
			}
			if !allowed {
				slog.InfoContext(ctx, "inviter reward limit reached, record the invitation without the inviter reward",
					slog.String("inviter_uuid", req.InviterUUID),
					slog.String("invitee_uuid", req.InviteeUUID))
				// Report the capped inviter reward so the caller does not
				// announce an inviter award that was not recorded.
				result.InviterRewardLimitReached = true
				inviterStatus = types.InvitationActivityStatusLimitReached
				pendingCredit = 0
			}
		}

		if req.SkipInviteeReward {
			inviteeStatus = types.InvitationActivityStatusNoActivity
		}

		if err := assertAffectedOneRow(tx.Core.NewInsert().Model(&InvitationActivity{
			InviterUUID:         req.InviterUUID,
			InviteCode:          req.InviteCode,
			InviteeUUID:         req.InviteeUUID,
			InviteeName:         req.InviteeName,
			RegisterAt:          req.RegisterAt,
			InviterCreditAmount: pendingCredit,
			InviteeCreditAmount: req.InviteeCreditAmount,
			InviterStatus:       inviterStatus,
			InviteeStatus:       inviteeStatus,
			AwardAt:             req.AwardAt,
		}).Exec(ctx)); err != nil {
			return err
		}

		if err := assertAffectedOneRow(tx.Core.NewUpdate().Model((*Invitation)(nil)).
			Where("id = ?", inv.ID).
			Set("invites = invites + 1").
			Set("pending_credit = pending_credit + ?", pendingCredit).
			Set("updated_at = now()").
			Exec(ctx)); err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return types.CreateInvitationActivityResult{}, err
	}
	result.Activated = true
	return result, nil
}

// EnsureInvitationActivity records the invitee at registration time, before
// real-name eligibility is known. It inserts one row (unique on invitee_uuid)
// with inviter_status='invited' — excluded from reward-slot counting and the
// inviter reward sweep — and invitee_status='pending' so the invitee reward can
// move straight to awarded once granted. It never touches invitation counters.
// Repeated calls are no-ops, so registration and verification callbacks can
// both call it safely.
func (s *InvitationStoreImpl) EnsureInvitationActivity(ctx context.Context, req types.CreateInvitationActivityReq) error {
	_, err := s.db.Core.NewInsert().Model(&InvitationActivity{
		InviterUUID:         req.InviterUUID,
		InviteCode:          req.InviteCode,
		InviteeUUID:         req.InviteeUUID,
		InviteeName:         req.InviteeName,
		RegisterAt:          req.RegisterAt,
		InviterCreditAmount: req.InviterCreditAmount,
		InviteeCreditAmount: req.InviteeCreditAmount,
		InviterStatus:       types.InvitationActivityStatusInvited,
		InviteeStatus:       types.InvitationActivityStatusPending,
		AwardAt:             req.AwardAt,
	}).On("CONFLICT (invitee_uuid) DO NOTHING").Exec(ctx)
	if err != nil {
		return errorx.HandleDBError(err, nil)
	}
	return nil
}

// ActivateInvitationActivity promotes a previously recorded 'invited' row into
// the reward flow. It applies the same inviter slot/activity decisions as
// CreateInvitationActivity and increments invitations.invites/pending_credit
// exactly once. If there is no 'invited' row (e.g. the invitee was recorded by
// the legacy direct-create path), it is a no-op and CreateInvitationActivity
// remains the creator.
func (s *InvitationStoreImpl) ActivateInvitationActivity(ctx context.Context, req types.CreateInvitationActivityReq) (types.CreateInvitationActivityResult, error) {
	var result types.CreateInvitationActivityResult
	err := s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		var inv Invitation
		if err := tx.Core.NewSelect().Model(&inv).
			Where("user_uuid = ?", req.InviterUUID).
			For("UPDATE NOWAIT").
			Scan(ctx); err != nil {
			return err
		}

		// Only an existing 'invited' row is activated. Use FOR UPDATE to
		// serialize with a concurrent activation of the same invitee.
		var activity InvitationActivity
		if err := tx.Core.NewSelect().Model(&activity).
			Where("invitee_uuid = ?", req.InviteeUUID).
			Where("inviter_status = ?", types.InvitationActivityStatusInvited).
			For("UPDATE NOWAIT").
			Scan(ctx); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}

		inviterStatus := types.InvitationActivityStatusPending
		pendingCredit := req.InviterCreditAmount
		inviteeStatus := types.InvitationActivityStatusPending
		if req.SkipInviterReward {
			inviterStatus = types.InvitationActivityStatusNoActivity
			pendingCredit = 0
		} else {
			allowed, err := inviterRewardSlotAvailable(ctx, tx.Core, req.InviterUUID)
			if err != nil {
				return err
			}
			if !allowed {
				result.InviterRewardLimitReached = true
				inviterStatus = types.InvitationActivityStatusLimitReached
				pendingCredit = 0
			}
		}
		if req.SkipInviteeReward {
			inviteeStatus = types.InvitationActivityStatusNoActivity
		}

		if err := assertAffectedOneRow(tx.Core.NewUpdate().Model((*InvitationActivity)(nil)).
			Where("id = ?", activity.ID).
			Set("invite_code = ?", req.InviteCode).
			Set("invitee_name = ?", req.InviteeName).
			Set("register_at = ?", req.RegisterAt).
			Set("inviter_credit_amount = ?", pendingCredit).
			Set("invitee_credit_amount = ?", req.InviteeCreditAmount).
			Set("inviter_status = ?", inviterStatus).
			Set("invitee_status = ?", inviteeStatus).
			Set("award_at = ?", req.AwardAt).
			Set("updated_at = now()").
			Exec(ctx)); err != nil {
			return err
		}
		result.Activated = true

		if err := assertAffectedOneRow(tx.Core.NewUpdate().Model((*Invitation)(nil)).
			Where("id = ?", inv.ID).
			Set("invites = invites + 1").
			Set("pending_credit = pending_credit + ?", pendingCredit).
			Set("updated_at = now()").
			Exec(ctx)); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return types.CreateInvitationActivityResult{}, err
	}
	return result, nil
}

// inviterRewardSlotAvailable reports whether the inviter may still earn the
// reward of one more invitation. The limit is the inviter activity's
// account_activities.max_rewards_count_per_user; zero (or a missing activity
// row) means unlimited, which keeps the historical behavior. Only pending and
// awarded invitations hold a slot, so an expired or failed award releases it
// again. Callers must hold the inviter's invitations row lock: that lock
// serializes concurrent invitations of the same inviter, so the count and the
// following insert cannot interleave.
func inviterRewardSlotAvailable(ctx context.Context, db bun.IDB, inviterUUID string) (bool, error) {
	var activity AccountActivity
	err := db.NewSelect().Model(&activity).Where("act_id = ?", types.InviterCredit.ID).Scan(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		slog.WarnContext(ctx, "inviter activity is missing, inviter reward limit is disabled",
			slog.Int64("activity_id", types.InviterCredit.ID))
		return false, fmt.Errorf("inviter activity %d is missing", types.InviterCredit.ID)
	case err != nil:
		return false, fmt.Errorf("load inviter activity %d for reward limit, error: %w", types.InviterCredit.ID, err)
	}
	if activity.MaxRewardsCountPerUser <= 0 {
		return true, nil
	}

	count, err := db.NewSelect().Model((*InvitationActivity)(nil)).
		Where("inviter_uuid = ?", inviterUUID).
		Where("inviter_status IN (?)", bun.In([]string{
			string(types.InvitationActivityStatusPending),
			string(types.InvitationActivityStatusAwarded),
		})).
		Count(ctx)
	if err != nil {
		return false, fmt.Errorf("count inviter rewards, inviter_uuid: %s, error: %w", inviterUUID, err)
	}
	if int64(count) >= activity.MaxRewardsCountPerUser {
		slog.WarnContext(ctx, "inviter reward limit reached",
			slog.Any("inviter_uuid", inviterUUID),
			slog.Any("max_rewards_count_per_user", activity.MaxRewardsCountPerUser),
			slog.Any("inviter_reward.count", count))
		return false, nil
	}
	return true, nil
}

// UpdateInviteeStatus records the outcome of the immediate invitee reward and
// reports whether this call changed the row. An unsettled reward (pending or
// failed) can move to any outcome, so a late failure of a concurrent attempt
// cannot reopen a settled reward and only one attempt wins the move to
// awarded. A gift confirmed by accounting is authoritative: awarded may also
// replace no_activity or expired, which a concurrent attempt can write while
// the grant is still in flight. The outcome is independent of the deferred
// inviter reward, so the row is not filtered on inviter_status. invitee_uuid
// is unique, so it identifies the row on its own.
func (s *InvitationStoreImpl) UpdateInviteeStatus(ctx context.Context, inviteeUUID string, status types.InvitationActivityStatus) (bool, error) {
	from := []types.InvitationActivityStatus{
		types.InvitationActivityStatusPending,
		types.InvitationActivityStatusFailed,
	}
	if status == types.InvitationActivityStatusAwarded {
		from = append(from, types.InvitationActivityStatusNoActivity, types.InvitationActivityStatusExpired)
	}
	res, err := s.db.Core.NewUpdate().Model((*InvitationActivity)(nil)).
		Where("invitee_uuid = ?", inviteeUUID).
		Where("invitee_status IN (?)", bun.In(from)).
		Set("invitee_status = ?", status).
		Set("updated_at = now()").
		Exec(ctx)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

func (s *InvitationStoreImpl) AwardCreditToInviter(ctx context.Context, activityID int64) error {
	return s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		var activity InvitationActivity
		err := tx.Core.NewSelect().Model(&activity).
			Where("id = ?", activityID).
			Where("inviter_status = ?", types.InvitationActivityStatusPending).
			Where("award_at IS NULL or award_at = '0001-01-01 00:00:00'").
			For("UPDATE NOWAIT").
			Scan(ctx)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}

		now := time.Now()
		err = assertAffectedOneRow(tx.Core.NewUpdate().Model((*InvitationActivity)(nil)).
			Where("id = ?", activityID).
			Set("inviter_status = ?", types.InvitationActivityStatusAwarded).
			Set("award_at = ?", now).
			Set("updated_at = now()").
			Exec(ctx))
		if err != nil {
			return err
		}

		var inv Invitation
		if err := tx.Core.NewSelect().Model(&inv).
			Where("user_uuid = ?", activity.InviterUUID).
			For("UPDATE NOWAIT").
			Scan(ctx); err != nil {
			return err
		}

		err = assertAffectedOneRow(tx.Core.NewUpdate().Model(&inv).
			Where("id = ?", inv.ID).
			Set("pending_credit = pending_credit - ?", activity.InviterCreditAmount).
			Set("total_credit = total_credit + ?", activity.InviterCreditAmount).
			Set("updated_at = now()").
			Exec(ctx))
		if err != nil {
			return err
		}

		return nil
	})
}

// ExpireStaleInviterAward terminally expires a pending inviter award and
// releases its pending credit. It is a no-op when the activity is no longer
// pending, so a concurrent award always wins.
func (s *InvitationStoreImpl) ExpireStaleInviterAward(ctx context.Context, activityID int64) error {
	return s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		var activity InvitationActivity
		err := tx.Core.NewSelect().Model(&activity).
			Where("id = ?", activityID).
			Where("inviter_status = ?", types.InvitationActivityStatusPending).
			Where("award_at IS NULL or award_at = '0001-01-01 00:00:00'").
			For("UPDATE NOWAIT").
			Scan(ctx)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if err := assertAffectedOneRow(tx.Core.NewUpdate().Model((*InvitationActivity)(nil)).
			Where("id = ?", activity.ID).
			Set("inviter_status = ?", types.InvitationActivityStatusExpired).
			Set("updated_at = now()").
			Exec(ctx)); err != nil {
			return err
		}

		var inv Invitation
		if err := tx.Core.NewSelect().Model(&inv).
			Where("user_uuid = ?", activity.InviterUUID).
			For("UPDATE NOWAIT").
			Scan(ctx); err != nil {
			return err
		}

		err = assertAffectedOneRow(tx.Core.NewUpdate().Model(&inv).
			Where("id = ?", inv.ID).
			Set("pending_credit = pending_credit - ?", activity.InviterCreditAmount).
			Set("updated_at = now()").
			Exec(ctx))
		if err != nil {
			return err
		}
		return nil
	})
}
