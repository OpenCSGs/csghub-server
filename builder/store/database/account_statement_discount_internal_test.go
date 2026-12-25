package database

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

// TestDiscountSavingsOf_UsesNamespaceRateOnly pins the savings split: only the
// account-level rate accumulates on account_discounts.used_amount, computed on
// the regular price before the subscription discount applies.
func TestDiscountSavingsOf_UsesNamespaceRateOnly(t *testing.T) {
	cases := []struct {
		name  string
		input AccountStatement
		want  float64
	}{
		{
			name:  "stacked discounts count only the namespace share",
			input: AccountStatement{RegularValue: -100, NamespaceDiscount: .8, Discount: .9},
			want:  100 * (1 - .8),
		},
		{
			name:  "namespace discount without a subscription discount",
			input: AccountStatement{RegularValue: -100, NamespaceDiscount: .8},
			want:  100 * (1 - .8),
		},
		{
			name:  "subscription discount alone grants no namespace savings",
			input: AccountStatement{RegularValue: -100, Discount: .8},
			want:  0,
		},
		{
			name:  "full price rate is not a discount",
			input: AccountStatement{RegularValue: -100, NamespaceDiscount: 1},
			want:  0,
		},
		{
			name:  "no discount columns",
			input: AccountStatement{RegularValue: -100},
			want:  0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.InDelta(t, tc.want, discountSavingsOf(tc.input), 1e-12)
		})
	}
}

// TestUpdateSubscription_SkipsChargesWithoutSubscriptionBill pins the guard that
// runs before any SQL: no subscription bill means the subscription did not
// participate in the charge. The scene does not matter.
func TestUpdateSubscription_SkipsChargesWithoutSubscriptionBill(t *testing.T) {
	cases := []struct {
		name  string
		input AccountStatement
	}{
		{
			name:  "token scene without a subscription bill",
			input: AccountStatement{Scene: types.SceneModelServerless, SubBillID: 0, Discount: .8, RegularValue: -100},
		},
		{
			name:  "compute scene without a subscription bill",
			input: AccountStatement{Scene: types.SceneSpace, SubBillID: 0, Discount: .8, RegularValue: -100},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// A zero bun.Tx panics if the guard lets any SQL run.
			err := updateSubscription(context.Background(), bun.Tx{}, tc.input)
			require.NoError(t, err)
		})
	}
}

// TestUpdateSubscription_RecordsConsumptionWithoutPriceDiscount pins that a
// charge on a subscription bill still accumulates its paid amount into used
// when the subscription grants no price discount; savings stay zero.
func TestUpdateSubscription_RecordsConsumptionWithoutPriceDiscount(t *testing.T) {
	bunDB, mock := testutil.NewMockBunDB(t)

	mock.ExpectBegin()
	mock.ExpectQuery(`^SELECT .* FROM "account_subscription_usages" .*bill_id = 3.*$`).
		WithoutArgs().
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`^INSERT INTO "account_subscription_usages" .*VALUES \(DEFAULT, 'plain-user', 'res', '', '', -30, 0, 0, 3, DEFAULT, 1, 1`).
		WithoutArgs().
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2))
	mock.ExpectCommit()

	err := bunDB.RunInTx(context.Background(), nil, func(ctx context.Context, tx bun.Tx) error {
		return updateSubscription(ctx, tx, AccountStatement{
			UserUUID:     "plain-user",
			SubBillID:    3,
			ResourceID:   "res",
			ValueType:    types.TokenNumberType,
			Value:        -30,
			RegularValue: -30,
		})
	})
	require.NoError(t, err)
}

// TestUpdateSubscription_RecordsSavingsOnSubscriptionBill pins that a charge
// carrying a subscription bill with a price discount writes the subscription
// savings on that bill's usage row.
func TestUpdateSubscription_RecordsSavingsOnSubscriptionBill(t *testing.T) {
	bunDB, mock := testutil.NewMockBunDB(t)

	mock.ExpectBegin()
	mock.ExpectQuery(`^SELECT .* FROM "account_subscription_usages" .*bill_id = 7.*$`).
		WithoutArgs().
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`^INSERT INTO "account_subscription_usages" .*VALUES \(DEFAULT, 'stacked-user', 'res', '', '', 0, 0, 17\.9\d*, 7, DEFAULT, 1, 1`).
		WithoutArgs().
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectCommit()

	err := bunDB.RunInTx(context.Background(), nil, func(ctx context.Context, tx bun.Tx) error {
		return updateSubscription(ctx, tx, AccountStatement{
			UserUUID:          "stacked-user",
			SubBillID:         7,
			ResourceID:        "res",
			ValueType:         types.TokenNumberType,
			RegularValue:      -100,
			NamespaceDiscount: .9,
			Discount:          .8,
		})
	})
	require.NoError(t, err)
}

// TestSubscriptionSavingsOf_AppliesSubscriptionRateAfterNamespace pins the
// recorded subscription savings: the account-level rate applies to the regular
// price first, then the subscription rate reduces that amount. Only the
// subscription share is recorded.
func TestSubscriptionSavingsOf_AppliesSubscriptionRateAfterNamespace(t *testing.T) {
	cases := []struct {
		name  string
		input AccountStatement
		want  float64
	}{
		{
			name:  "subscription discount alone",
			input: AccountStatement{RegularValue: -100, Discount: .8},
			want:  20,
		},
		{
			name:  "stacked discounts save on the account-discounted price",
			input: AccountStatement{RegularValue: -100, NamespaceDiscount: .9, Discount: .8},
			want:  100 * .9 * (1 - .8),
		},
		{
			name:  "no subscription discount",
			input: AccountStatement{RegularValue: -100, NamespaceDiscount: .9},
			want:  0,
		},
		{
			name:  "full price rate is not a discount",
			input: AccountStatement{RegularValue: -100, Discount: 1},
			want:  0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.InDelta(t, tc.want, subscriptionSavingsOf(tc.input), 1e-12)
		})
	}
}
