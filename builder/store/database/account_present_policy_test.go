package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

// TestNewUserPresentSubscriptionActionFor pins the registration present's
// stacking policy: any free subscription whose period has not ended is extended
// from its current end, regardless of its status; a free subscription whose
// period has ended is reactivated; and a paid subscription is protected. This is
// what makes the invite reward (1003) and the registration present (1005)
// order-independent: whichever creates the free subscription first, the other
// adds its month instead of skipping it, and a closed subscription keeps the
// time it already owns.
func TestNewUserPresentSubscriptionActionFor(t *testing.T) {
	now := time.Now()

	freeActive := &AccountSubscription{
		Status:        types.SubscriptionStatusActive,
		LastPeriodEnd: now.AddDate(0, 1, 0),
	}
	freeExpired := &AccountSubscription{
		Status:        types.SubscriptionStatusExpired,
		LastPeriodEnd: now.AddDate(0, -1, 0),
	}
	freeCanceled := &AccountSubscription{
		Status:        types.SubscriptionStatusCanceled,
		LastPeriodEnd: now.AddDate(0, -2, 0),
	}
	freeClosedUnexpired := &AccountSubscription{
		Status:        types.SubscriptionStatusClosed,
		LastPeriodEnd: now.AddDate(0, 2, 0),
	}
	freeClosedExpired := &AccountSubscription{
		Status:        types.SubscriptionStatusClosed,
		LastPeriodEnd: now.AddDate(0, -1, 0),
	}
	freeCanceledUnexpired := &AccountSubscription{
		Status:        types.SubscriptionStatusCanceled,
		LastPeriodEnd: now.AddDate(0, 1, 0),
	}
	paidActive := &AccountSubscription{
		Status:          types.SubscriptionStatusActive,
		LastPeriodEnd:   now.AddDate(0, 1, 0),
		AmountPaidTotal: 3900,
	}
	paidExpired := &AccountSubscription{
		Status:          types.SubscriptionStatusExpired,
		LastPeriodEnd:   now.AddDate(0, -1, 0),
		AmountPaidTotal: 3900,
	}
	paidClosed := &AccountSubscription{
		Status:          types.SubscriptionStatusClosed,
		LastPeriodEnd:   now.AddDate(0, 2, 0),
		AmountPaidTotal: 3900,
	}

	cases := []struct {
		name     string
		existing *AccountSubscription
		want     newUserPresentSubscriptionAction
	}{
		{name: "no subscription creates one", existing: nil, want: newUserPresentCreate},
		{name: "free active subscription is extended", existing: freeActive, want: newUserPresentExtend},
		{name: "free closed unexpired subscription is extended", existing: freeClosedUnexpired, want: newUserPresentExtend},
		{name: "free canceled unexpired subscription is extended", existing: freeCanceledUnexpired, want: newUserPresentExtend},
		{name: "free expired subscription is reactivated", existing: freeExpired, want: newUserPresentReactivate},
		{name: "free closed expired subscription is reactivated", existing: freeClosedExpired, want: newUserPresentReactivate},
		{name: "free canceled subscription is reactivated", existing: freeCanceled, want: newUserPresentReactivate},
		{name: "paid active subscription is protected", existing: paidActive, want: newUserPresentSkipPaid},
		{name: "paid closed subscription is protected", existing: paidClosed, want: newUserPresentSkipPaid},
		{name: "paid expired subscription is protected", existing: paidExpired, want: newUserPresentSkipPaid},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, newUserPresentSubscriptionActionFor(tc.existing, now))
		})
	}
}

// TestResolveNewUserPresentSubscriptionMonths pins the month configuration of
// the registration present: csglite_month below one grants no subscription,
// one or more grants exactly that many months. The rule is data-driven, so it
// applies to every activity instead of a single hard-coded activity ID.
func TestResolveNewUserPresentSubscriptionMonths(t *testing.T) {
	cases := []struct {
		name string
		act  *AccountActivity
		want int
	}{
		{name: "missing activity grants nothing", act: nil, want: 0},
		{name: "1005 with zero months grants nothing", act: &AccountActivity{ActID: types.CSGHubNewUser.ID, CsgliteMonth: 0}, want: 0},
		{name: "1005 with negative months grants nothing", act: &AccountActivity{ActID: types.CSGHubNewUser.ID, CsgliteMonth: -1}, want: 0},
		{name: "1005 with one month grants one", act: &AccountActivity{ActID: types.CSGHubNewUser.ID, CsgliteMonth: 1}, want: 1},
		{name: "1005 with multiple months grants them", act: &AccountActivity{ActID: types.CSGHubNewUser.ID, CsgliteMonth: 3}, want: 3},
		{name: "other activity with zero months grants nothing", act: &AccountActivity{ActID: 9101, CsgliteMonth: 0}, want: 0},
		{name: "other activity honours a configured value", act: &AccountActivity{ActID: 9101, CsgliteMonth: 2}, want: 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, resolveNewUserPresentSubscriptionMonths(tc.act))
		})
	}
}
