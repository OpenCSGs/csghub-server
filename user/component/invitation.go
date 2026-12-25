package component

import (
	"context"
	"time"

	"opencsg.com/csghub-server/common/types"
)

type InvitationComponent interface {
	CreateInvitation(ctx context.Context, userUUID string) (string, error)
	GetInvitationByUserUUID(ctx context.Context, userUUID string) (*types.Invitation, error)
	GetInvitationByInviteCode(ctx context.Context, invitationCode string) (*types.Invitation, error)
	ListInvitationActivities(ctx context.Context, req types.InvitationActivityFilter) ([]types.InvitationActivity, int, error)
	ListInviterActivities(ctx context.Context, inviterUUID string, req types.InvitationActivityFilter) ([]types.InvitationActivity, int, error)
	AwardCreditToInvitee(ctx context.Context, req types.AwardCreditToInviteeReq) error
	// RequestInviteeAward records the award request for the invitee durably,
	// then attempts it with the user as stored at that time; a failed attempt
	// stays pending and is retried by RetryDueInviteeAwards.
	RequestInviteeAward(ctx context.Context, inviteeUUID string) error
	// RequestInviteeAwardOnLogin backfills the invitation record of a login
	// user who was invited at registration before invitation rows were
	// recorded at registration time. It is a no-op when the user's invitation
	// row already exists; otherwise it records the award request durably like
	// any other trigger. Reward eligibility is unchanged: the attempt still
	// requires the SSO invitation code, the eligibility window and the reward
	// gates, so a login never grants a reward by itself.
	RequestInviteeAwardOnLogin(ctx context.Context, inviteeUUID string) error
	// RetryDueInviteeAwards attempts one page of pending invitee awards whose
	// next attempt is due.
	RetryDueInviteeAwards(ctx context.Context, req types.RetryInviteeAwardsReq) (types.RetryInviteeAwardsResult, error)
	AwardCreditToInviter(ctx context.Context, activityID int64) error
	IsInvitationRewardReleaseDay(ctx context.Context, now time.Time) (bool, error)
	GetInvitationCode(ctx context.Context, userUUID string) (string, error)
}
