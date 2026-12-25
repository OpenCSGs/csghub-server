package database_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// TestUpdateSubscriptionUsage_AccumulatesSavingsByBill pins that the charge
// accumulates into used while the subscription savings accumulate into savings,
// both on the row of the subscription bill that granted them.
func TestUpdateSubscriptionUsage_AccumulatesSavingsByBill(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	ctx := context.Background()

	mock.ExpectBegin()
	mock.ExpectQuery(`^SELECT .* FROM "account_subscription_usages" .*bill_id = 1.*$`).
		WithoutArgs().
		WillReturnRows(sqlmock.NewRows([]string{"id", "used", "savings"}).AddRow(1, float64(2), float64(1)))
	mock.ExpectExec(`^UPDATE "account_subscription_usages" AS "account_subscription_usage" SET .*"used" = 7.*"savings" = 6.*WHERE \("account_subscription_usage"\."id" = 1\)$`).
		WithoutArgs().
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return database.UpdateSubscriptionUsage(ctx, tx, database.AccountStatement{
			UserUUID:   "sub-user",
			SubBillID:  1,
			ResourceID: "res",
			ValueType:  types.TokenNumberType,
			Value:      5,
		}, types.SKUCSGHub, 5)
	})
	require.NoError(t, err)
}

// TestUpdateSubscriptionUsage_InsertsSavingsForNewBill pins that the first
// charge of a subscription bill creates its usage row with the charge as used
// and the subscription savings in their own column, keyed by the bill id.
func TestUpdateSubscriptionUsage_InsertsSavingsForNewBill(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	ctx := context.Background()

	mock.ExpectBegin()
	mock.ExpectQuery(`^SELECT .* FROM "account_subscription_usages" .*bill_id = 2.*$`).
		WithoutArgs().
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`^INSERT INTO "account_subscription_usages" .*VALUES \(DEFAULT, 'sub-user', 'res', '', '', 5, 1000, 5, 2, DEFAULT, 1, 1`).
		WithoutArgs().
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	mock.ExpectCommit()

	err := db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return database.UpdateSubscriptionUsage(ctx, tx, database.AccountStatement{
			UserUUID:   "sub-user",
			SubBillID:  2,
			ResourceID: "res",
			ValueType:  types.TokenNumberType,
			Quota:      1000,
			Value:      5,
		}, types.SKUCSGHub, 5)
	})
	require.NoError(t, err)
}

func TestAccountSubscriptionUsageStore_Create(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	ctx := context.Background()

	usageStore := database.NewAccountSubscriptionUsageWithDB(db)
	input := &database.AccountSubscriptionUsage{
		UserUUID:     "test-user",
		ResourceID:   "rid",
		ResourceName: "rname",
		CustomerID:   "cid",
		Used:         1,
		Quota:        10,
	}

	mock.ExpectQuery(`^INSERT INTO "account_subscription_usages"`).
		WithoutArgs().
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))

	res, err := usageStore.Create(ctx, input)
	require.NoError(t, err)
	require.NotNil(t, res)
}
