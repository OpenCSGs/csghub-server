package types

import (
	"fmt"
	"time"
)

type CreateInvitationResp struct {
	InviteCode string `json:"invite_code"`
}

type Invitation struct {
	ID            int64   `json:"id"`
	InviteCode    string  `json:"invite_code"`
	UserUUID      string  `json:"user_uuid"`
	Invites       int64   `json:"invites"`
	TotalCredit   float64 `json:"total_credit"`
	PendingCredit float64 `json:"pending_credit"`
}

type CreateInvitationActivityReq struct {
	InviterUUID         string    `json:"inviter_uuid"`
	InviteCode          string    `json:"invite_code"`
	InviteeUUID         string    `json:"invitee_uuid"`
	InviteeName         string    `json:"invitee_name"`
	RegisterAt          time.Time `json:"register_at"`
	InviterCreditAmount float64   `json:"inviter_credit_amount"`
	InviteeCreditAmount float64   `json:"invitee_credit_amount"`
	AwardAt             time.Time `json:"award_at"`
	// SkipInviterReward records the invitation without creating the deferred
	// inviter reward. It is set when the inviter activity no longer grants, so
	// the invitation still counts for stats and duplicate detection while no
	// reward obligation is created. The zero value keeps the reward.
	SkipInviterReward bool `json:"-"`
	// SkipInviteeReward marks the immediate invitee reward as not granted. It
	// is set when the invitee activity no longer grants.
	SkipInviteeReward bool `json:"-"`
}

// CreateInvitationActivityResult reports the outcome of
// InvitationStore.CreateInvitationActivity and
// InvitationStore.ActivateInvitationActivity.
type CreateInvitationActivityResult struct {
	// InviterRewardLimitReached reports that the inviter already holds
	// account_activities.max_rewards_count_per_user rewards, so no inviter
	// reward was created for this invitation. The invitation and the invitee
	// reward are still recorded; the caller must only skip the inviter award
	// announcement, not the invitee reward.
	InviterRewardLimitReached bool
	// Activated reports that this call promoted a pre-recorded 'invited' row
	// into the reward flow. It is always true for CreateInvitationActivity,
	// which creates the row; for ActivateInvitationActivity a false value
	// means a concurrent attempt already activated the row, or the row no
	// longer exists. The caller must not treat such a miss as a newly created
	// reward.
	Activated bool
}

type InvitationActivityStatus string

const (
	InvitationActivityStatusPending InvitationActivityStatus = "pending"
	InvitationActivityStatusAwarded InvitationActivityStatus = "awarded"
	InvitationActivityStatusFailed  InvitationActivityStatus = "failed"
	// InvitationActivityStatusExpired marks a pending inviter award whose
	// eligibility checks did not pass within the eligibility window.
	InvitationActivityStatusExpired InvitationActivityStatus = "expired"
	// InvitationActivityStatusLimitReached marks an invitation kept without an
	// inviter reward because the inviter already holds the maximum number of
	// rewards.
	InvitationActivityStatusLimitReached InvitationActivityStatus = "limit_reached"
	// InvitationActivityStatusNoActivity marks a reward skipped because its
	// account activity was not grantable.
	InvitationActivityStatusNoActivity InvitationActivityStatus = "no_activity"
	// InvitationActivityStatusInvited marks an invitation recorded at invitee
	// registration, before the invitee becomes reward-eligible. It is not a
	// reward obligation: it is excluded from reward-slot counting and from the
	// inviter reward sweep, and is activated into pending/failed/expired by
	// the reward flow once eligibility is met.
	InvitationActivityStatusInvited InvitationActivityStatus = "invited"
)

func (s InvitationActivityStatus) String() string {
	return string(s)
}

func (s InvitationActivityStatus) Validate() error {
	switch s {
	case InvitationActivityStatusPending,
		InvitationActivityStatusAwarded,
		InvitationActivityStatusFailed,
		InvitationActivityStatusExpired,
		InvitationActivityStatusLimitReached,
		InvitationActivityStatusNoActivity,
		InvitationActivityStatusInvited:
		return nil
	default:
		return fmt.Errorf("invalid invitation activity status: %s", s)
	}
}

type InvitationActivityFilter struct {
	InviterUUID   string                   `json:"inviter_uuid"`
	InviterStatus InvitationActivityStatus `json:"inviter_status" binding:"omitempty,oneof=pending awarded failed expired limit_reached no_activity invited"`
	InviteeStatus InvitationActivityStatus `json:"invitee_status" binding:"omitempty,oneof=pending awarded failed expired limit_reached no_activity invited"`
	StartDate     string                   `json:"start_date"`
	EndDate       string                   `json:"end_date"`
	Per           int                      `json:"per"`
	Page          int                      `json:"page"`
	BeforeID      int64                    `json:"-"`
	OrderByID     bool                     `json:"-"`
}

type InvitationActivity struct {
	ID                  int64                    `json:"id"`
	InviterUUID         string                   `json:"inviter_uuid"`
	InviteCode          string                   `json:"invite_code"`
	InviteeUUID         string                   `json:"invitee_uuid"`
	InviteeName         string                   `json:"invitee_name"`
	RegisterAt          time.Time                `json:"register_at"`
	InviterCreditAmount float64                  `json:"inviter_credit_amount"`
	InviteeCreditAmount float64                  `json:"invitee_credit_amount"`
	InviterStatus       InvitationActivityStatus `json:"inviter_status"`
	InviteeStatus       InvitationActivityStatus `json:"invitee_status"`
	// InviteeVerifyStatus is the invitee's current real-name verification
	// status, read from users.verify_status (none/pending/approved/rejected).
	// It is display-only and enriched per page, not stored on the activity.
	InviteeVerifyStatus VerifyStatus `json:"invitee_verify_status"`
	AwardAt             time.Time    `json:"award_at"`
}

type AwardCreditToInviteeReq struct {
	InviteeUUID string    `json:"invitee_uuid" binding:"required"`
	InviteeName string    `json:"invitee_name" binding:"required"`
	RegisterAt  time.Time `json:"register_at" binding:"required"`
}

// RetryInviteeAwardsReq selects one page of due invitee award tasks: tasks
// with an id above AfterID, at most Limit of them.
type RetryInviteeAwardsReq struct {
	AfterID int64
	Limit   int
}

// RetryInviteeAwardsResult reports one page of retried invitee award tasks.
// NextAfterID continues the scan while MorePages is true.
type RetryInviteeAwardsResult struct {
	NextAfterID int64
	MorePages   bool
	Succeeded   int
	Failed      int
}

type AwardCreditToInviterReq struct {
	ActivityID int64 `json:"activity_id" binding:"required"`
}
